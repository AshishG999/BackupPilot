// BackupPilot — simple, secure, self-hosted database backups.
package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"

	"backuppilot/internal/api"
	"backuppilot/internal/auth"
	"backuppilot/internal/backup"
	"backuppilot/internal/config"
	"backuppilot/internal/configio"
	"backuppilot/internal/engine"
	"backuppilot/internal/notify"
	"backuppilot/internal/scheduler"
	"backuppilot/internal/secure"
	"backuppilot/internal/store"
	"backuppilot/web"
)

var version = "dev"

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "reset-password":
		err = resetPassword()
	case "decrypt":
		err = decrypt(os.Args[2:])
	case "redis-restore":
		err = redisRestore(os.Args[2:])
	case "healthcheck":
		err = healthcheck()
	case "version", "--version", "-v":
		fmt.Println("backuppilot", version)
	case "help", "--help", "-h":
		usage()
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Print(`BackupPilot ` + version + `

Usage:
  backuppilot [serve]          start the web server and scheduler (default)
  backuppilot reset-password   generate a new admin password (forces change on next login)
  backuppilot decrypt -in FILE -out FILE   decrypt an encrypted backup (passphrase from $BP_PASSPHRASE or prompt)
  backuppilot redis-restore -url redis://HOST:6379 [-in FILE] [-db N]
                               load a .redis backup into Redis/Valkey; .zst/.gz/.enc files are
                               handled directly (passphrase from $BP_PASSPHRASE)
                               (the URL can also come from $BP_REDIS_URL, to keep the password out of argv)
  backuppilot healthcheck      exit 0 if the server answers on /healthz
  backuppilot version
`)
}

type app struct {
	cfg   *config.Config
	store *store.Store
	box   *secure.Box
}

func open() (*app, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	key, keySrc, err := secure.LoadMasterKey(cfg.EncryptionKey, cfg.DataDir)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(cfg.DataDir + "/app.db")
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	fp := secure.KeyFingerprint(key)
	if cur, err := st.GetSetting(ctx, "key_fingerprint"); err == nil && cur != fp {
		st.Close()
		return nil, fmt.Errorf("the master encryption key (%s) does not match the key this database was created with.\n"+
			"Stored credentials cannot be decrypted. Restore the original ENCRYPTION_KEY or %s/secret.key.\n"+
			"(If you intentionally lost it: delete %s/app.db to start fresh, or import a config export.)", keySrc, cfg.DataDir, cfg.DataDir)
	} else if errors.Is(err, store.ErrNotFound) {
		st.SetSetting(ctx, "key_fingerprint", fp)
	}
	box, err := secure.NewBox(key)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(keySrc, "generated:") {
		slog.Warn("generated a new master encryption key: back up this file together with app.db", "path", strings.TrimPrefix(keySrc, "generated:"))
	} else {
		slog.Info("master key loaded", "source", keySrc)
	}
	return &app{cfg: cfg, store: st, box: box}, nil
}

func banner(user, pw string, fromEnv bool) {
	line := strings.Repeat("=", 64)
	fmt.Println(line)
	fmt.Println(" BackupPilot first start: admin account created")
	fmt.Println("   username: " + user)
	if fromEnv {
		fmt.Println("   password: (from ADMIN_PASSWORD env var)")
	} else {
		fmt.Println("   password: " + pw)
	}
	fmt.Println(" You will be asked to choose a new password at first login.")
	fmt.Println(line)
}

func serve() error {
	a, err := open()
	if err != nil {
		return err
	}
	defer a.store.Close()
	ctx := context.Background()

	if n, err := a.store.CountUsers(ctx); err != nil {
		return err
	} else if n == 0 {
		pw, fromEnv := a.cfg.AdminPassword, a.cfg.AdminPassword != ""
		if !fromEnv {
			pw = secure.RandomPassword(20)
		}
		if err := a.store.CreateUser(ctx, "admin", secure.HashPassword(pw), true); err != nil {
			return err
		}
		banner("admin", pw, fromEnv)
	}
	if n, _ := a.store.FailInterruptedRuns(ctx); n > 0 {
		slog.Warn("marked interrupted runs as failed", "count", n)
	}

	srv := &api.Server{Cfg: a.cfg, Store: a.store, Box: a.box, Version: version, WebFS: web.FS()}
	notifier := notify.New(func(ctx context.Context) (*notify.Settings, error) { return srv.LoadNotify(ctx) })
	svc := backup.NewService(a.store, a.box, a.cfg, notifier)
	if v := os.Getenv("STALL_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			svc.StallTimeout = d
		}
	}
	sched := scheduler.New(time.Local, func(planID int64) {
		if _, err := svc.Trigger(planID, "schedule"); err != nil {
			slog.Warn("scheduled backup not started", "plan_id", planID, "err", err)
		}
	})
	plans, err := a.store.ListPlans(ctx)
	if err != nil {
		return err
	}
	sched.Sync(plans)
	sched.Start()

	srv.Auth = &auth.Auth{Store: a.store, TTL: a.cfg.SessionTTL, CookieSecure: a.cfg.CookieSecure, TrustProxy: a.cfg.TrustProxyHeaders, Limiter: auth.NewLimiter()}
	srv.Backup, srv.Scheduler, srv.Notifier = svc, sched, notifier
	srv.ConfigIO = &configio.IO{Store: a.store, Box: a.box, LoadNotify: srv.LoadNotify, SaveNotify: srv.SaveNotify}

	// housekeeping
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for range t.C {
			a.store.PurgeExpiredSessions(context.Background())
			a.store.PruneRunHistory(context.Background(), 180)
		}
	}()

	hs := &http.Server{
		Addr:              a.cfg.ListenAddr,
		Handler:           srv.Router(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		// no WriteTimeout: backup downloads can be large
	}
	errCh := make(chan error, 1)
	go func() {
		slog.Info("BackupPilot listening", "addr", a.cfg.ListenAddr, "version", version, "tz", time.Local.String(), "plans", len(plans))
		errCh <- hs.ListenAndServe()
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-errCh:
		return err
	case s := <-sig:
		slog.Info("shutting down", "signal", s.String())
	}
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	<-sched.Stop().Done()
	hs.Shutdown(sctx)
	svc.Shutdown(15 * time.Second)
	return nil
}

func resetPassword() error {
	a, err := open()
	if err != nil {
		return err
	}
	defer a.store.Close()
	ctx := context.Background()
	u, err := a.store.FirstUser(ctx)
	if err != nil {
		return fmt.Errorf("no admin user yet: start the server once")
	}
	pw := secure.RandomPassword(20)
	if err := a.store.SetPassword(ctx, u.ID, secure.HashPassword(pw), true); err != nil {
		return err
	}
	a.store.DeleteUserSessions(ctx, u.ID, "")
	fixDataOwnership(a.cfg.DataDir)
	fmt.Printf("Password for %q reset to: %s\nAll sessions were logged out; you must change it at next login.\n", u.Username, pw)
	return nil
}

// fixDataOwnership: when an admin command runs as root via `docker exec`, files it
// creates in the data dir must stay owned by the service user (the dir's owner).
func fixDataOwnership(dir string) {
	if os.Geteuid() != 0 {
		return
	}
	st, err := os.Stat(dir)
	if err != nil {
		return
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || sys.Uid == 0 {
		return
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		os.Lchown(dir+"/"+e.Name(), int(sys.Uid), int(sys.Gid))
	}
}

func decrypt(args []string) error {
	fs := flag.NewFlagSet("decrypt", flag.ExitOnError)
	in := fs.String("in", "", "encrypted input file (default stdin)")
	out := fs.String("out", "", "output file (default stdout)")
	fs.Parse(args)
	pass := os.Getenv("BP_PASSPHRASE")
	if pass == "" {
		return errors.New("set the passphrase in the BP_PASSPHRASE environment variable")
	}
	var r io.Reader = os.Stdin
	if *in != "" {
		f, err := os.Open(*in)
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}
	var w io.Writer = os.Stdout
	if *out != "" {
		f, err := os.OpenFile(*out, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	dr, err := secure.NewDecryptReader(r, pass)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, dr)
	return err
}

func redisRestore(args []string) error {
	fs := flag.NewFlagSet("redis-restore", flag.ExitOnError)
	u := fs.String("url", os.Getenv("BP_REDIS_URL"), "redis:// or rediss:// URL of the target server")
	in := fs.String("in", "", "backup file as stored, e.g. x.redis.zst.enc (default stdin)")
	db := fs.String("db", "", "put every key into this database number (default: the original ones)")
	fs.Parse(args)
	if *u == "" {
		return errors.New("set -url or $BP_REDIS_URL")
	}
	c := &engine.Conn{Engine: "redis", Mode: "url", URL: *u}
	if err := engine.ParseURL(c); err != nil {
		return err
	}
	if *db != "" {
		c.Database = *db
	}
	var src io.Reader = os.Stdin
	if *in != "" {
		f, err := os.Open(*in)
		if err != nil {
			return err
		}
		defer f.Close()
		src = f
	}
	r, err := openBackupStream(src)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return (&engine.Redis{}).Restore(ctx, c, r, os.Stderr)
}

// openBackupStream undoes BackupPilot encryption (passphrase from $BP_PASSPHRASE) and
// zstd/gzip compression, detected from the stream's first bytes, so a stored file can be
// used as is.
func openBackupStream(src io.Reader) (io.Reader, error) {
	br := bufio.NewReader(src)
	if head, _ := br.Peek(6); string(head) == "BPENC1" {
		pass := os.Getenv("BP_PASSPHRASE")
		if pass == "" {
			return nil, errors.New("the backup is encrypted: set the passphrase in $BP_PASSPHRASE")
		}
		dr, err := secure.NewDecryptReader(br, pass)
		if err != nil {
			return nil, err
		}
		br = bufio.NewReader(dr)
	}
	head, _ := br.Peek(4)
	switch {
	case bytes.Equal(head, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		zr, err := zstd.NewReader(br)
		if err != nil {
			return nil, err
		}
		return zr.IOReadCloser(), nil
	case len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b:
		return gzip.NewReader(br)
	}
	return br, nil
}

func healthcheck() error {
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}
