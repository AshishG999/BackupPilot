// Package config loads runtime configuration from environment variables.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddr        string        // LISTEN_ADDR, default :8080
	DataDir           string        // DATA_DIR, default /data (app.db, secret.key)
	BackupRoot        string        // BACKUP_ROOT, default /backups; local destinations must live under it
	EncryptionKey     string        // ENCRYPTION_KEY (optional, 32 bytes base64/hex)
	AdminPassword     string        // ADMIN_PASSWORD (optional, first boot only)
	CookieSecure      bool          // COOKIE_SECURE, default false (set true behind HTTPS)
	SessionTTL        time.Duration // SESSION_TTL, default 12h idle timeout
	MaxConcurrent     int           // MAX_CONCURRENT_BACKUPS, default 2
	PGBinRoot         string        // PG_BIN_ROOT, default /usr/lib/postgresql
	TrustProxyHeaders bool          // TRUST_PROXY, use X-Forwarded-For for rate limiting
}

func Load() (*Config, error) {
	c := &Config{
		ListenAddr:        env("LISTEN_ADDR", ":8080"),
		DataDir:           env("DATA_DIR", "/data"),
		BackupRoot:        env("BACKUP_ROOT", "/backups"),
		EncryptionKey:     strings.TrimSpace(os.Getenv("ENCRYPTION_KEY")),
		AdminPassword:     os.Getenv("ADMIN_PASSWORD"),
		CookieSecure:      envBool("COOKIE_SECURE", false),
		MaxConcurrent:     envInt("MAX_CONCURRENT_BACKUPS", 2),
		PGBinRoot:         env("PG_BIN_ROOT", "/usr/lib/postgresql"),
		TrustProxyHeaders: envBool("TRUST_PROXY", false),
	}
	ttl, err := time.ParseDuration(env("SESSION_TTL", "12h"))
	if err != nil {
		return nil, fmt.Errorf("SESSION_TTL: %w", err)
	}
	c.SessionTTL = ttl
	if c.MaxConcurrent < 1 {
		c.MaxConcurrent = 1
	}
	if c.DataDir, err = filepath.Abs(c.DataDir); err != nil {
		return nil, err
	}
	if c.BackupRoot, err = filepath.Abs(c.BackupRoot); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(c.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	return c, nil
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(k)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(k))); err == nil {
		return v
	}
	return def
}
