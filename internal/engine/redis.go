package engine

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Redis backs up Redis and Valkey with our own RESP client: no external tools.
//
// Keys are read with SCAN and serialized with DUMP (the server's own RDB encoding of one key),
// and written back with RESTORE ... REPLACE. Unlike `redis-cli --rdb`, this works over a normal
// client connection, so it also works on managed services where replication (SYNC) is blocked,
// and it can be restored over the network without access to the server's data directory.
//
// The backup is not a point-in-time snapshot: keys written or deleted while it runs may or may
// not be included. TTLs are stored as the remaining time when each key was read.
type Redis struct{}

const redisClientTool = "BackupPilot built-in (SCAN/DUMP/RESTORE)"

// Stream format ("BPREDIS1"):
//
//	magic "BPREDIS1\n"
//	header: uvarint length + JSON {"server": "...", "created": "..."}
//	records: 'D' uvarint(db)                                    switch database
//	         'K' uvarint(len) key, varint(pttl ms, -1 = none), uvarint(len) payload
//	         'E' uvarint(key count)                             end; a missing 'E' means truncated
const redisMagic = "BPREDIS1\n"

const (
	recDB  = 'D'
	recKey = 'K'
	recEnd = 'E'

	redisBatch      = 500
	maxRedisKey     = 512 << 20
	maxRedisPayload = 4 << 30
)

// ---------------------------------------------------------------- connection

type respConn struct {
	nc   net.Conn
	r    *bufio.Reader
	w    *bufio.Writer
	stop func() bool
	db   int
}

type respError string

func (e respError) Error() string { return string(e) }

func redisDial(ctx context.Context, c *Conn) (*respConn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	addr := hostPort(c.Host, c.Port)
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(c.SSLMode) {
	case "require", "required":
		nc = tls.Client(nc, &tls.Config{ServerName: c.Host, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}) //nolint:gosec // user chose "TLS (no cert check)"
	case "verify", "verify-full", "true":
		nc = tls.Client(nc, &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12})
	}
	rc := &respConn{nc: nc, r: bufio.NewReaderSize(nc, 64<<10), w: bufio.NewWriterSize(nc, 64<<10)}
	// Cancelling ctx unblocks any read or write in progress.
	rc.stop = context.AfterFunc(ctx, func() { nc.SetDeadline(time.Unix(1, 0)) })
	if tc, ok := nc.(*tls.Conn); ok {
		nc.SetDeadline(time.Now().Add(10 * time.Second))
		if err := tc.HandshakeContext(ctx); err != nil {
			rc.Close()
			return nil, fmt.Errorf("TLS handshake: %w", err)
		}
		nc.SetDeadline(time.Time{})
	}
	if c.Password != "" {
		args := []string{"AUTH", c.Password}
		if c.Username != "" && c.Username != "default" {
			args = []string{"AUTH", c.Username, c.Password}
		}
		if _, err := rc.do(args...); err != nil {
			rc.Close()
			return nil, fmt.Errorf("authentication failed: %w", err)
		}
	}
	return rc, nil
}

func (rc *respConn) Close() error {
	rc.stop()
	return rc.nc.Close()
}

func (rc *respConn) send(args ...[]byte) {
	rc.w.WriteString("*" + strconv.Itoa(len(args)) + "\r\n")
	for _, a := range args {
		rc.w.WriteString("$" + strconv.Itoa(len(a)) + "\r\n")
		rc.w.Write(a)
		rc.w.WriteString("\r\n")
	}
}

func (rc *respConn) sendStr(args ...string) {
	b := make([][]byte, len(args))
	for i, a := range args {
		b[i] = []byte(a)
	}
	rc.send(b...)
}

// do sends one command and reads its reply. A server error reply is returned as error.
func (rc *respConn) do(args ...string) (any, error) {
	rc.sendStr(args...)
	if err := rc.w.Flush(); err != nil {
		return nil, err
	}
	v, err := rc.read()
	if err != nil {
		return nil, err
	}
	if e, ok := v.(respError); ok {
		return nil, e
	}
	return v, nil
}

func (rc *respConn) line() ([]byte, error) {
	l, err := rc.r.ReadSlice('\n')
	if err != nil {
		if errors.Is(err, bufio.ErrBufferFull) {
			return nil, errors.New("protocol error: line too long")
		}
		return nil, err
	}
	if len(l) < 3 || l[len(l)-2] != '\r' {
		return nil, errors.New("protocol error: malformed line")
	}
	return l[:len(l)-2], nil
}

// read returns string (simple), respError, int64, []byte or nil (bulk), []any (array).
func (rc *respConn) read() (any, error) {
	l, err := rc.line()
	if err != nil {
		return nil, err
	}
	body := string(l[1:])
	switch l[0] {
	case '+':
		return body, nil
	case '-':
		return respError(body), nil
	case ':':
		return strconv.ParseInt(body, 10, 64)
	case '$':
		n, err := strconv.Atoi(body)
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, nil
		}
		if n > maxRedisPayload {
			return nil, errors.New("protocol error: bulk reply too large")
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(rc.r, buf); err != nil {
			return nil, err
		}
		return buf[:n], nil
	case '*':
		n, err := strconv.Atoi(body)
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, nil
		}
		out := make([]any, n)
		for i := range out {
			if out[i], err = rc.read(); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("protocol error: unexpected reply type %q", l[0])
}

func (rc *respConn) selectDB(db int) error {
	if rc.db == db {
		return nil
	}
	if _, err := rc.do("SELECT", strconv.Itoa(db)); err != nil {
		return fmt.Errorf("SELECT %d: %w", db, err)
	}
	rc.db = db
	return nil
}

func (rc *respConn) info(section string) (map[string]string, error) {
	v, err := rc.do("INFO", section)
	if err != nil {
		return nil, err
	}
	b, _ := v.([]byte)
	out := map[string]string{}
	for _, ln := range strings.Split(string(b), "\n") {
		if k, val, ok := strings.Cut(strings.TrimSpace(ln), ":"); ok {
			out[k] = val
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- engine

func (e *Redis) serverInfo(rc *respConn) (string, error) {
	srv, err := rc.info("server")
	if err != nil {
		return "", fmt.Errorf("INFO: %w", err)
	}
	ver := "Redis " + srv["redis_version"]
	if v := srv["valkey_version"]; v != "" {
		ver = "Valkey " + v
	} else if srv["server_name"] == "valkey" {
		ver = "Valkey " + srv["redis_version"]
	}
	if cl, err := rc.info("cluster"); err == nil && cl["cluster_enabled"] == "1" {
		return ver, errors.New("Redis Cluster is not supported yet: back up each primary node as its own source")
	}
	return ver, nil
}

func (e *Redis) Probe(ctx context.Context, c *Conn) (string, string, error) {
	if _, err := redisDBNumber(c.Database); err != nil {
		return "", "", err
	}
	rc, err := redisDial(ctx, c)
	if err != nil {
		return "", "", err
	}
	defer rc.Close()
	ver, err := e.serverInfo(rc)
	if err != nil {
		return ver, redisClientTool, err
	}
	// Check the commands a backup needs, so ACL problems show up in "Test connection".
	if _, err := rc.do("SCAN", "0", "COUNT", "1"); err != nil {
		return ver, redisClientTool, fmt.Errorf("SCAN not permitted: %w (the user needs +scan +dump +pttl +info +select)", err)
	}
	if _, err := rc.do("DUMP", "backuppilot:probe:nonexistent"); err != nil {
		return ver, redisClientTool, fmt.Errorf("DUMP not permitted: %w (the user needs +scan +dump +pttl +info +select)", err)
	}
	return ver, redisClientTool, nil
}

func redisDBNumber(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return -1, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 10000 {
		return 0, fmt.Errorf("Redis database must be a number like 0 (got %q)", s)
	}
	return n, nil
}

// keyspaceDBs lists databases that contain keys, from INFO keyspace ("db3:keys=10,...").
func keyspaceDBs(rc *respConn) ([]int, error) {
	ks, err := rc.info("keyspace")
	if err != nil {
		return nil, err
	}
	var dbs []int
	for k := range ks {
		if n, err := strconv.Atoi(strings.TrimPrefix(k, "db")); err == nil && strings.HasPrefix(k, "db") {
			dbs = append(dbs, n)
		}
	}
	for i := 1; i < len(dbs); i++ { // tiny insertion sort, keeps the dump order stable
		for j := i; j > 0 && dbs[j] < dbs[j-1]; j-- {
			dbs[j], dbs[j-1] = dbs[j-1], dbs[j]
		}
	}
	return dbs, nil
}

type redisWriter struct {
	w   *bufio.Writer
	tmp [binary.MaxVarintLen64]byte
}

func (rw *redisWriter) uvarint(v uint64) { rw.w.Write(rw.tmp[:binary.PutUvarint(rw.tmp[:], v)]) }
func (rw *redisWriter) varint(v int64)   { rw.w.Write(rw.tmp[:binary.PutVarint(rw.tmp[:], v)]) }
func (rw *redisWriter) bytes(b []byte)   { rw.uvarint(uint64(len(b))); rw.w.Write(b) }

func (e *Redis) Dump(ctx context.Context, c *Conn, w io.Writer, log io.Writer) (*DumpInfo, error) {
	only, err := redisDBNumber(c.Database)
	if err != nil {
		return nil, err
	}
	rc, err := redisDial(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer rc.Close()
	ver, err := e.serverInfo(rc)
	if err != nil {
		return nil, err
	}
	info := &DumpInfo{ServerVersion: ver, ClientTool: redisClientTool, Ext: ".redis"}
	fmt.Fprintf(log, "using %s for %s\n", redisClientTool, ver)

	dbs := []int{only}
	if only < 0 {
		if dbs, err = keyspaceDBs(rc); err != nil {
			return nil, fmt.Errorf("INFO keyspace: %w", err)
		}
	}

	rw := &redisWriter{w: bufio.NewWriterSize(w, 256<<10)}
	rw.w.WriteString(redisMagic)
	hdr, _ := json.Marshal(map[string]string{"server": ver, "created": time.Now().UTC().Format(time.RFC3339)})
	rw.bytes(hdr)

	var total uint64
	for _, db := range dbs {
		if err := rc.selectDB(db); err != nil {
			return nil, err
		}
		rw.w.WriteByte(recDB)
		rw.uvarint(uint64(db))
		var n uint64
		cursor := "0"
		for {
			v, err := rc.do("SCAN", cursor, "COUNT", "1000")
			if err != nil {
				return nil, fmt.Errorf("SCAN: %w", err)
			}
			arr, ok := v.([]any)
			if !ok || len(arr) != 2 {
				return nil, errors.New("SCAN: unexpected reply")
			}
			cb, _ := arr[0].([]byte)
			keys, _ := arr[1].([]any)
			for start := 0; start < len(keys); start += redisBatch {
				batch := keys[start:min(start+redisBatch, len(keys))]
				for _, k := range batch {
					kb, _ := k.([]byte)
					rc.send([]byte("PTTL"), kb)
					rc.send([]byte("DUMP"), kb)
				}
				if err := rc.w.Flush(); err != nil {
					return nil, err
				}
				for _, k := range batch {
					kb, _ := k.([]byte)
					ttlV, err := rc.read()
					if err != nil {
						return nil, err
					}
					dumpV, err := rc.read()
					if err != nil {
						return nil, err
					}
					if e, ok := ttlV.(respError); ok {
						return nil, fmt.Errorf("PTTL: %w", e)
					}
					if e, ok := dumpV.(respError); ok {
						return nil, fmt.Errorf("DUMP: %w", e)
					}
					payload, _ := dumpV.([]byte)
					ttl, _ := ttlV.(int64)
					if payload == nil || ttl == -2 { // deleted or expired since SCAN
						continue
					}
					if ttl < 0 {
						ttl = -1
					}
					rw.w.WriteByte(recKey)
					rw.bytes(kb)
					rw.varint(ttl)
					rw.bytes(payload)
					n++
				}
			}
			cursor = string(cb)
			if cursor == "0" {
				break
			}
		}
		fmt.Fprintf(log, "db%d: %d keys\n", db, n)
		total += n
	}
	rw.w.WriteByte(recEnd)
	rw.uvarint(total)
	if err := rw.w.Flush(); err != nil {
		return nil, err
	}
	fmt.Fprintf(log, "dumped %d keys\n", total)
	return info, nil
}

type redisReader struct{ r *bufio.Reader }

func (rr redisReader) bytes(max uint64, what string) ([]byte, error) {
	n, err := binary.ReadUvarint(rr.r)
	if err != nil {
		return nil, err
	}
	if n > max {
		return nil, fmt.Errorf("corrupt backup: %s length %d", what, n)
	}
	b := make([]byte, n)
	_, err = io.ReadFull(rr.r, b)
	return b, err
}

func (e *Redis) Restore(ctx context.Context, c *Conn, r io.Reader, log io.Writer) error {
	into, err := redisDBNumber(c.Database)
	if err != nil {
		return err
	}
	br := redisReader{bufio.NewReaderSize(r, 256<<10)}
	magic := make([]byte, len(redisMagic))
	if _, err := io.ReadFull(br.r, magic); err != nil || string(magic) != redisMagic {
		return errors.New("not a BackupPilot Redis backup (missing BPREDIS1 header)")
	}
	hdrB, err := br.bytes(1<<20, "header")
	if err != nil {
		return fmt.Errorf("corrupt backup header: %w", err)
	}
	var hdr map[string]string
	_ = json.Unmarshal(hdrB, &hdr)

	rc, err := redisDial(ctx, c)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer rc.Close()
	target, err := e.serverInfo(rc)
	if err != nil {
		return err
	}
	fmt.Fprintf(log, "restoring backup of %s (taken %s) into %s\n", hdr["server"], hdr["created"], target)
	if into >= 0 {
		fmt.Fprintf(log, "all keys go to db%d\n", into)
	}

	var restored uint64
	pending := 0
	var firstKey []byte
	flush := func() error {
		if pending == 0 {
			return nil
		}
		if err := rc.w.Flush(); err != nil {
			return err
		}
		var firstErr error
		for i := 0; i < pending; i++ {
			v, err := rc.read()
			if err != nil {
				return err
			}
			if e, ok := v.(respError); ok && firstErr == nil {
				firstErr = e
			}
		}
		pending = 0
		if firstErr != nil {
			msg := firstErr.Error()
			if strings.Contains(msg, "payload version") || strings.Contains(msg, "checksum") {
				return fmt.Errorf("RESTORE failed (%s): the target server (%s) is older than the one the backup came from (%s); restore into the same or a newer version", msg, target, hdr["server"])
			}
			return fmt.Errorf("RESTORE %q: %w", firstKey, firstErr)
		}
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		t, err := br.r.ReadByte()
		if err != nil {
			return errors.New("backup file is truncated (no end marker)")
		}
		switch t {
		case recDB:
			db, err := binary.ReadUvarint(br.r)
			if err != nil {
				return err
			}
			if into >= 0 {
				continue
			}
			if err := flush(); err != nil {
				return err
			}
			if err := rc.selectDB(int(db)); err != nil {
				return err
			}
		case recKey:
			if into >= 0 && rc.db != into {
				if err := rc.selectDB(into); err != nil {
					return err
				}
			}
			key, err := br.bytes(maxRedisKey, "key")
			if err != nil {
				return err
			}
			ttl, err := binary.ReadVarint(br.r)
			if err != nil {
				return err
			}
			payload, err := br.bytes(maxRedisPayload, "value")
			if err != nil {
				return err
			}
			if ttl < 0 {
				ttl = 0
			}
			if pending == 0 {
				firstKey = key
			}
			rc.send([]byte("RESTORE"), key, []byte(strconv.FormatInt(ttl, 10)), payload, []byte("REPLACE"))
			pending++
			restored++
			if pending >= redisBatch {
				if err := flush(); err != nil {
					return err
				}
			}
		case recEnd:
			want, err := binary.ReadUvarint(br.r)
			if err != nil {
				return err
			}
			if err := flush(); err != nil {
				return err
			}
			if want != restored {
				return fmt.Errorf("backup says %d keys but %d were read: file is corrupt", want, restored)
			}
			fmt.Fprintf(log, "restored %d keys\n", restored)
			return nil
		default:
			return fmt.Errorf("corrupt backup: unknown record type %q", t)
		}
	}
}

// parseRedisURL fills c from redis://[user:password@]host[:port][/db] or rediss://.
func parseRedisURL(c *Conn, u *url.URL) error {
	c.Port = 6379
	c.Host = u.Hostname()
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return errors.New("invalid port")
		}
		c.Port = n
	}
	if u.User != nil {
		c.Username = u.User.Username()
		c.Password, _ = u.User.Password()
		if _, has := u.User.Password(); !has && c.Username != "" { // redis://password@host
			c.Password, c.Username = c.Username, ""
		}
	}
	c.Database = strings.TrimPrefix(u.Path, "/")
	if u.Scheme == "rediss" && c.SSLMode == "" {
		c.SSLMode = "verify"
		if q := u.Query().Get("ssl_cert_reqs"); strings.EqualFold(q, "none") {
			c.SSLMode = "require"
		}
	}
	if c.Host == "" {
		return errors.New("URL has no host")
	}
	return nil
}
