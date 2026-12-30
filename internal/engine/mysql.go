package engine

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"
)

// MySQL handles both MySQL and MariaDB using the MariaDB client tools,
// which are compatible with both server families.
type MySQL struct{}

func mysqlDumpBin() (string, error) {
	for _, t := range []string{"mariadb-dump", "mysqldump"} {
		if p, err := exec.LookPath(t); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w: mariadb-dump/mysqldump", ErrNoClient)
}

func mysqlClientBin() (string, error) {
	for _, t := range []string{"mariadb", "mysql"} {
		if p, err := exec.LookPath(t); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w: mariadb/mysql client", ErrNoClient)
}

func (m *MySQL) open(c *Conn) (*sql.DB, error) {
	cfg := mysql.NewConfig()
	cfg.User = c.Username
	cfg.Passwd = c.Password
	cfg.Net = "tcp"
	cfg.Addr = hostPort(c.Host, c.Port)
	cfg.DBName = c.Database
	cfg.Timeout = 10e9
	cfg.AllowNativePasswords = true
	switch strings.ToLower(c.SSLMode) {
	case "disable", "false":
		cfg.TLSConfig = "false"
	case "required", "require", "skip-verify":
		cfg.TLSConfig = "skip-verify"
	case "verify", "verify-full", "true":
		cfg.TLSConfig = "true"
	default:
		cfg.TLSConfig = "preferred"
	}
	return sql.Open("mysql", cfg.FormatDSN())
}

func (m *MySQL) Probe(ctx context.Context, c *Conn) (string, string, error) {
	db, err := m.open(c)
	if err != nil {
		return "", "", err
	}
	defer db.Close()
	var v string
	if err := db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&v); err != nil {
		return "", "", err
	}
	family := "MySQL"
	if strings.Contains(strings.ToLower(v), "mariadb") {
		family = "MariaDB"
	}
	bin, err := mysqlDumpBin()
	if err != nil {
		return family + " " + v, "", err
	}
	return family + " " + v, toolVersion(bin), nil
}

// optionFile builds a [client] option file so the password never appears in argv.
func (m *MySQL) optionFile(c *Conn) string {
	q := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
	}
	var b strings.Builder
	b.WriteString("[client]\n")
	b.WriteString("user=" + q(c.Username) + "\n")
	b.WriteString("password=" + q(c.Password) + "\n")
	b.WriteString("host=" + q(c.Host) + "\n")
	b.WriteString("port=" + strconv.Itoa(c.Port) + "\n")
	b.WriteString("protocol=TCP\n")
	switch strings.ToLower(c.SSLMode) {
	case "disable", "false":
		b.WriteString("skip-ssl\n")
	case "required", "require", "skip-verify":
		b.WriteString("ssl\nskip-ssl-verify-server-cert\n")
	case "verify", "verify-full", "true":
		b.WriteString("ssl\nssl-verify-server-cert\n")
	default:
		// "preferred": use TLS when the server offers it, without requiring a trusted
		// certificate (MySQL servers ship self-signed certs by default). MariaDB
		// client >= 11.4 verifies by default, which would break this mode.
		b.WriteString("skip-ssl-verify-server-cert\n")
	}
	return b.String()
}

func (m *MySQL) Dump(ctx context.Context, c *Conn, w io.Writer, log io.Writer) (*DumpInfo, error) {
	ver, _, err := m.Probe(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	bin, err := mysqlDumpBin()
	if err != nil {
		return nil, err
	}
	opt, cleanup, err := writeSecretFile("my.cnf", m.optionFile(c))
	if err != nil {
		return nil, err
	}
	defer cleanup()
	info := &DumpInfo{ServerVersion: ver, ClientTool: toolVersion(bin), Ext: ".sql"}
	fmt.Fprintf(log, "using %s for %s\n", info.ClientTool, ver)
	args := []string{"--defaults-extra-file=" + opt,
		"--single-transaction", "--quick", "--routines", "--triggers", "--events",
		"--hex-blob", "--default-character-set=utf8mb4", "--skip-lock-tables"}
	if c.Database == "" {
		args = append(args, "--all-databases")
	} else {
		args = append(args, "--", c.Database)
	}
	return info, runTool(ctx, bin, args, nil, nil, w, log)
}

func (m *MySQL) Restore(ctx context.Context, c *Conn, r io.Reader, log io.Writer) error {
	bin, err := mysqlClientBin()
	if err != nil {
		return err
	}
	opt, cleanup, err := writeSecretFile("my.cnf", m.optionFile(c))
	if err != nil {
		return err
	}
	defer cleanup()
	args := []string{"--defaults-extra-file=" + opt, "--default-character-set=utf8mb4", "--binary-mode"}
	if c.Database != "" {
		args = append(args, "--", c.Database)
	}
	fmt.Fprintf(log, "restoring with %s into %q\n", bin, c.Database)
	return runTool(ctx, bin, args, nil, r, io.Discard, log)
}
