package engine

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/jackc/pgx/v5"
)

type Postgres struct{ binRoot string }

func pgBin(root string, major int, tool string) string {
	return filepath.Join(root, strconv.Itoa(major), "bin", tool)
}

// pgVersionsAvailable lists installed client majors under root (e.g. /usr/lib/postgresql/17/bin/pg_dump).
func pgVersionsAvailable(root string) []int {
	entries, _ := os.ReadDir(root)
	var out []int
	for _, e := range entries {
		v, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if _, err := os.Stat(pgBin(root, v, "pg_dump")); err == nil {
			out = append(out, v)
		}
	}
	sort.Ints(out)
	return out
}

// pickPGTool returns the client binary matching the server major version.
// An exact match is preferred; otherwise the closest newer client (pg_dump can
// dump older servers, never newer ones).
func (p *Postgres) pickPGTool(serverMajor int, tool string) (string, error) {
	vers := pgVersionsAvailable(p.binRoot)
	if len(vers) == 0 { // dev environment: use whatever is on PATH
		bin, err := exec.LookPath(tool)
		if err != nil {
			return "", fmt.Errorf("%w: %s", ErrNoClient, tool)
		}
		return bin, nil
	}
	for _, v := range vers {
		if v >= serverMajor {
			return pgBin(p.binRoot, v, tool), nil
		}
	}
	return "", fmt.Errorf("server is PostgreSQL %d, which is newer than the bundled %s (max %d); please update the BackupPilot image", serverMajor, tool, vers[len(vers)-1])
}

func (p *Postgres) connURL(c *Conn) string {
	db := c.Database
	if db == "" {
		db = "postgres"
	}
	u := url.URL{Scheme: "postgres", Host: hostPort(c.Host, c.Port), Path: "/" + db}
	if c.Password != "" {
		u.User = url.UserPassword(c.Username, c.Password)
	} else {
		u.User = url.User(c.Username)
	}
	q := url.Values{}
	q.Set("sslmode", orDefault(c.SSLMode, "prefer"))
	q.Set("connect_timeout", "10")
	u.RawQuery = q.Encode()
	return u.String()
}

func (p *Postgres) serverVersion(ctx context.Context, c *Conn) (string, int, error) {
	conn, err := pgx.Connect(ctx, p.connURL(c))
	if err != nil {
		return "", 0, err
	}
	defer conn.Close(context.Background())
	var human string
	var num int
	if err := conn.QueryRow(ctx, "SELECT current_setting('server_version'), current_setting('server_version_num')::int").Scan(&human, &num); err != nil {
		return "", 0, err
	}
	major := num / 10000
	if num < 100000 { // 9.x
		major = num / 100
	}
	return human, major, nil
}

func (p *Postgres) Probe(ctx context.Context, c *Conn) (string, string, error) {
	human, major, err := p.serverVersion(ctx, c)
	if err != nil {
		return "", "", err
	}
	bin, err := p.pickPGTool(major, "pg_dump")
	if err != nil {
		return "PostgreSQL " + human, "", err
	}
	return "PostgreSQL " + human, toolVersion(bin), nil
}

func (p *Postgres) env(c *Conn) []string {
	db := c.Database
	if db == "" {
		db = "postgres"
	}
	return []string{
		"PGHOST=" + c.Host, "PGPORT=" + strconv.Itoa(c.Port), "PGUSER=" + c.Username,
		"PGPASSWORD=" + c.Password, "PGDATABASE=" + db,
		"PGSSLMODE=" + orDefault(c.SSLMode, "prefer"), "PGCONNECT_TIMEOUT=15",
		"PGAPPNAME=backuppilot",
	}
}

func (p *Postgres) Dump(ctx context.Context, c *Conn, w io.Writer, log io.Writer) (*DumpInfo, error) {
	human, major, err := p.serverVersion(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	bin, err := p.pickPGTool(major, "pg_dump")
	if err != nil {
		return nil, err
	}
	info := &DumpInfo{ServerVersion: "PostgreSQL " + human, ClientTool: toolVersion(bin), Ext: ".dump"}
	fmt.Fprintf(log, "using %s (%s) for server PostgreSQL %s\n", bin, info.ClientTool, human)
	// Custom format (restorable selectively with pg_restore); internal compression
	// disabled because we compress the stream ourselves with zstd/gzip.
	args := []string{"--format=custom", "--compress=0", "--no-password", "--lock-wait-timeout=300000"}
	return info, runTool(ctx, bin, args, p.env(c), nil, w, log)
}

func (p *Postgres) Restore(ctx context.Context, c *Conn, r io.Reader, log io.Writer) error {
	_, major, err := p.serverVersion(ctx, c)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	bin, err := p.pickPGTool(major, "pg_restore")
	if err != nil {
		return err
	}
	db := c.Database
	if db == "" {
		db = "postgres"
	}
	fmt.Fprintf(log, "restoring with %s into database %q\n", bin, db)
	args := []string{"--clean", "--if-exists", "--no-owner", "--no-privileges", "--single-transaction", "--exit-on-error", "--no-password", "--dbname=" + db}
	return runTool(ctx, bin, args, p.env(c), r, io.Discard, log)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
