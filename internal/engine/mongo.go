package engine

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type Mongo struct{}

// fullURI returns the URI including credentials (for the Go driver only).
func (m *Mongo) fullURI(c *Conn) string {
	if c.Mode == "url" && c.URL != "" {
		return c.URL
	}
	u := m.baseURL(c)
	if c.Username != "" {
		u.User = url.UserPassword(c.Username, c.Password)
	}
	return u.String()
}

func (m *Mongo) baseURL(c *Conn) *url.URL {
	u := &url.URL{Scheme: "mongodb", Host: hostPort(c.Host, c.Port), Path: "/"}
	q := url.Values{}
	if c.Username != "" {
		q.Set("authSource", orDefault(c.AuthSource, "admin"))
	}
	switch strings.ToLower(c.SSLMode) {
	case "require", "required":
		q.Set("tls", "true")
		q.Set("tlsInsecure", "true")
	case "verify", "verify-full", "true":
		q.Set("tls", "true")
	}
	q.Set("connectTimeoutMS", "15000")
	u.RawQuery = q.Encode()
	return u
}

// toolURIAndPassword returns a URI without the password plus the password,
// so the password can be passed via a 0600 config file instead of argv.
func (m *Mongo) toolURIAndPassword(c *Conn) (string, string, error) {
	if c.Mode == "url" && c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil {
			return "", "", fmt.Errorf("invalid MongoDB URL: %w", err)
		}
		pw := ""
		if u.User != nil {
			pw, _ = u.User.Password()
			u.User = url.User(u.User.Username())
		}
		return u.String(), pw, nil
	}
	u := m.baseURL(c)
	if c.Username != "" {
		u.User = url.User(c.Username)
	}
	return u.String(), c.Password, nil
}

func (m *Mongo) Probe(ctx context.Context, c *Conn) (string, string, error) {
	cli, err := mongo.Connect(options.Client().ApplyURI(m.fullURI(c)).SetServerSelectionTimeout(10e9))
	if err != nil {
		return "", "", err
	}
	defer cli.Disconnect(context.Background())
	var res bson.M
	if err := cli.Database("admin").RunCommand(ctx, bson.D{{Key: "buildInfo", Value: 1}}).Decode(&res); err != nil {
		return "", "", err
	}
	ver := fmt.Sprint(res["version"])
	bin, err := exec.LookPath("mongodump")
	if err != nil {
		return "MongoDB " + ver, "", fmt.Errorf("%w: mongodump", ErrNoClient)
	}
	return "MongoDB " + ver, toolVersion(bin), nil
}

func yamlQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

func (m *Mongo) toolArgs(c *Conn) (args []string, cleanup func(), err error) {
	uri, pw, err := m.toolURIAndPassword(c)
	if err != nil {
		return nil, nil, err
	}
	cleanup = func() {}
	args = []string{"--uri=" + uri}
	if pw != "" {
		path, cl, err := writeSecretFile("mongo.yaml", "password: "+yamlQuote(pw)+"\n")
		if err != nil {
			return nil, nil, err
		}
		cleanup = cl
		args = append(args, "--config="+path)
	}
	return args, cleanup, nil
}

func (m *Mongo) Dump(ctx context.Context, c *Conn, w io.Writer, log io.Writer) (*DumpInfo, error) {
	ver, tool, err := m.Probe(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	bin, _ := exec.LookPath("mongodump")
	args, cleanup, err := m.toolArgs(c)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	args = append(args, "--archive")
	if c.Database != "" {
		args = append(args, "--db="+c.Database)
	}
	fmt.Fprintf(log, "using %s for %s\n", tool, ver)
	return &DumpInfo{ServerVersion: ver, ClientTool: tool, Ext: ".archive"}, runTool(ctx, bin, args, nil, nil, w, log)
}

func (m *Mongo) Restore(ctx context.Context, c *Conn, r io.Reader, log io.Writer) error {
	bin, err := exec.LookPath("mongorestore")
	if err != nil {
		return fmt.Errorf("%w: mongorestore", ErrNoClient)
	}
	args, cleanup, err := m.toolArgs(c)
	if err != nil {
		return err
	}
	defer cleanup()
	args = append(args, "--archive", "--drop")
	if c.Database != "" {
		args = append(args, "--nsInclude="+c.Database+".*")
	}
	fmt.Fprintf(log, "restoring with %s\n", bin)
	return runTool(ctx, bin, args, nil, r, io.Discard, log)
}

// ParseURL fills host/port/user/password/database from a connection URL
// (postgres:// mysql:// mariadb://). MongoDB URLs are kept as-is.
func ParseURL(c *Conn) error {
	if c.Mode != "url" {
		return nil
	}
	if c.Engine == "mongodb" {
		if !strings.HasPrefix(c.URL, "mongodb://") && !strings.HasPrefix(c.URL, "mongodb+srv://") {
			return fmt.Errorf("MongoDB URL must start with mongodb:// or mongodb+srv://")
		}
		u, err := url.Parse(c.URL)
		if err != nil {
			return fmt.Errorf("invalid URL: %w", err)
		}
		c.Host = u.Hostname()
		if u.User != nil {
			c.Username = u.User.Username()
		}
		return nil
	}
	u, err := url.Parse(c.URL)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if c.Engine == "redis" {
		if u.Scheme != "redis" && u.Scheme != "rediss" {
			return fmt.Errorf("Redis URL must start with redis:// or rediss://")
		}
		return parseRedisURL(c, u)
	}
	switch u.Scheme {
	case "postgres", "postgresql":
		if c.Engine != "postgres" {
			return fmt.Errorf("URL scheme %q does not match engine %s", u.Scheme, c.Engine)
		}
		c.Port = 5432
	case "mysql", "mariadb":
		if c.Engine != "mysql" && c.Engine != "mariadb" {
			return fmt.Errorf("URL scheme %q does not match engine %s", u.Scheme, c.Engine)
		}
		c.Port = 3306
	default:
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	c.Host = u.Hostname()
	if p := u.Port(); p != "" {
		if c.Port, err = strconv.Atoi(p); err != nil {
			return fmt.Errorf("invalid port")
		}
	}
	if u.User != nil {
		c.Username = u.User.Username()
		c.Password, _ = u.User.Password()
	}
	c.Database = strings.TrimPrefix(u.Path, "/")
	q := u.Query()
	for _, k := range []string{"sslmode", "ssl-mode", "tls"} {
		if v := q.Get(k); v != "" {
			c.SSLMode = strings.ToLower(v)
		}
	}
	if c.SSLMode == "required" && c.Engine == "postgres" {
		c.SSLMode = "require"
	}
	return nil
}
