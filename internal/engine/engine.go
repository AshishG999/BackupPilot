// Package engine wraps the native dump/restore tools for each database engine.
package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Conn is the fully resolved connection info for a source (secrets included).
type Conn struct {
	Engine     string // postgres | mysql | mariadb | mongodb | redis
	Mode       string // url | fields
	URL        string
	Host       string
	Port       int
	Username   string
	Password   string
	Database   string // empty = all databases (mysql/mongo)
	SSLMode    string // postgres: disable|prefer|require|verify-full ; mysql: false|preferred|true|skip-verify
	AuthSource string // mongodb
}

type TestResult struct {
	OK            bool     `json:"ok"`
	ServerVersion string   `json:"server_version"`
	ClientTool    string   `json:"client_tool"`
	LatencyMs     int64    `json:"latency_ms"`
	Error         string   `json:"error,omitempty"`
	Hints         []string `json:"hints,omitempty"`
}

type DumpInfo struct {
	ServerVersion string
	ClientTool    string
	Ext           string // file extension before compression, e.g. ".dump"
}

type Engine interface {
	// Probe connects, returns the server version and the client tool that would be used.
	Probe(ctx context.Context, c *Conn) (serverVersion string, clientTool string, err error)
	// Dump writes the dump stream to w. log receives stderr.
	Dump(ctx context.Context, c *Conn, w io.Writer, log io.Writer) (*DumpInfo, error)
	// Restore reads a (decompressed, decrypted) dump stream from r into the target.
	Restore(ctx context.Context, c *Conn, r io.Reader, log io.Writer) error
}

type Options struct {
	PGBinRoot string
}

func Get(name string, o Options) (Engine, error) {
	switch name {
	case "postgres":
		return &Postgres{binRoot: o.PGBinRoot}, nil
	case "mysql", "mariadb":
		return &MySQL{}, nil
	case "mongodb":
		return &Mongo{}, nil
	case "redis":
		return &Redis{}, nil
	}
	return nil, fmt.Errorf("unsupported engine %q", name)
}

// Test runs Probe and converts failures into user-friendly hints.
func Test(ctx context.Context, e Engine, c *Conn) *TestResult {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	start := time.Now()
	ver, tool, err := e.Probe(ctx, c)
	r := &TestResult{LatencyMs: time.Since(start).Milliseconds(), ServerVersion: ver, ClientTool: tool}
	if err != nil {
		r.Error = err.Error()
		r.Hints = Hints(c, err)
		return r
	}
	r.OK = true
	return r
}

// Hints explains common connection problems, especially Docker networking.
func Hints(c *Conn, err error) []string {
	msg := strings.ToLower(err.Error())
	host := strings.ToLower(c.Host)
	var h []string
	isLocal := host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "0.0.0.0"
	if isLocal {
		h = append(h, "Inside the BackupPilot container, \"localhost\" means the container itself, not your machine or your database container.")
		h = append(h, "Database in another container on the same Docker network → use its service/container name as host (e.g. \"postgres\" or \"db\").")
		h = append(h, "Database running directly on the Docker host → use \"host.docker.internal\" (Linux: add `extra_hosts: [\"host.docker.internal:host-gateway\"]` to docker-compose) and make sure the DB listens on more than 127.0.0.1.")
	}
	switch {
	case strings.Contains(msg, "no such host") || strings.Contains(msg, "server misbehaving") || strings.Contains(msg, "lookup "):
		h = append(h, fmt.Sprintf("Hostname %q could not be resolved. If it is a container name, attach BackupPilot to the same Docker network (docker network connect <network> backuppilot).", c.Host))
	case strings.Contains(msg, "connection refused"):
		if !isLocal {
			h = append(h, fmt.Sprintf("Host reached, but nothing is listening on port %d. Check the port, and that the database listens on all interfaces (listen_addresses='*' / bind-address=0.0.0.0).", c.Port))
		}
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded") || strings.Contains(msg, "i/o timeout"):
		h = append(h, "Connection timed out: a firewall / security group / cloud network rule is probably blocking the BackupPilot host's IP.")
	case strings.Contains(msg, "wrongpass") || strings.Contains(msg, "noauth"):
		h = append(h, "Redis rejected the credentials. Use the password from requirepass, or an ACL username and password.")
	case strings.Contains(msg, "password authentication failed") || strings.Contains(msg, "access denied") || strings.Contains(msg, "authentication failed") || strings.Contains(msg, "auth error"):
		h = append(h, "The server rejected the credentials. Check username/password (and for MongoDB the auth database, usually \"admin\").")
	case strings.Contains(msg, "pg_hba.conf"):
		h = append(h, "PostgreSQL refused this client IP. Add a pg_hba.conf entry for the BackupPilot container network, or connect with sslmode=require if the server requires SSL.")
	case strings.Contains(msg, "ssl") || strings.Contains(msg, "tls") || strings.Contains(msg, "certificate"):
		h = append(h, "TLS problem. Try a different SSL mode (e.g. require instead of verify-full, or disable for a private network).")
	case strings.Contains(msg, "does not exist") || strings.Contains(msg, "unknown database"):
		h = append(h, "The database name does not exist on this server.")
	case strings.Contains(msg, "newer than the bundled"):
		h = append(h, "Pull the latest BackupPilot image, which ships newer client tools.")
	}
	return h
}

// ---- process helpers ----

// limitedBuffer keeps the last N bytes of stderr for logs.
type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Write(p)
	if b.buf.Len() > b.max {
		data := b.buf.Bytes()
		keep := append([]byte(nil), data[len(data)-b.max:]...)
		b.buf.Reset()
		b.buf.Write(keep)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.buf.String() }

// runTool runs a CLI tool with a clean environment (plus extra env), streaming stdin/stdout.
// The process group is killed when ctx is cancelled.
func runTool(ctx context.Context, bin string, args []string, env []string, stdin io.Reader, stdout io.Writer, log io.Writer) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=/tmp", "LANG=C.UTF-8", "TZ=UTC"}, env...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	errBuf := &limitedBuffer{max: 16 * 1024}
	if log != nil {
		cmd.Stderr = io.MultiWriter(errBuf, log)
	} else {
		cmd.Stderr = errBuf
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s aborted: %w", bin, ctx.Err())
		}
		tail := strings.TrimSpace(errBuf.String())
		if len(tail) > 2000 {
			tail = "…" + tail[len(tail)-2000:]
		}
		if tail != "" {
			return fmt.Errorf("%s failed: %v: %s", baseName(bin), err, tail)
		}
		return fmt.Errorf("%s failed: %w", baseName(bin), err)
	}
	return nil
}

func toolVersion(bin string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if len(args) == 0 {
		args = []string{"--version"}
	}
	out, err := exec.CommandContext(ctx, bin, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
}

func baseName(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// writeSecretFile creates a 0600 file in a fresh 0700 temp dir. Call cleanup when done.
func writeSecretFile(name, content string) (path string, cleanup func(), err error) {
	dir, err := os.MkdirTemp("", "bp-cred-")
	if err != nil {
		return "", nil, err
	}
	path = dir + "/" + name
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	return path, func() { os.RemoveAll(dir) }, nil
}

func hostPort(host string, port int) string { return net.JoinHostPort(host, fmt.Sprint(port)) }

var ErrNoClient = errors.New("no suitable client tool found")

// ToolVersions lists bundled client tools (for the System page).
func ToolVersions(pgRoot string) map[string]string {
	out := map[string]string{}
	for _, v := range pgVersionsAvailable(pgRoot) {
		out[fmt.Sprintf("pg_dump %d", v)] = toolVersion(pgBin(pgRoot, v, "pg_dump"))
	}
	if len(out) == 0 {
		if p, err := exec.LookPath("pg_dump"); err == nil {
			out["pg_dump"] = toolVersion(p)
		}
	}
	if p, err := mysqlDumpBin(); err == nil {
		out[baseName(p)] = toolVersion(p)
	}
	if p, err := exec.LookPath("mongodump"); err == nil {
		out["mongodump"] = toolVersion(p)
	}
	return out
}
