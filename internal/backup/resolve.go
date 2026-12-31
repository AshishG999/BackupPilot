// Package backup runs backups and restores: dump -> compress -> encrypt ->
// hash -> fan-out to all destinations, streamed without temp files.
package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"backuppilot/internal/engine"
	"backuppilot/internal/secure"
	"backuppilot/internal/storage"
	"backuppilot/internal/store"
)

// SourceConfig is the non-secret part of a source.
type SourceConfig struct {
	Mode       string `json:"mode"` // url | fields
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port,omitempty"`
	Username   string `json:"username,omitempty"`
	Database   string `json:"database,omitempty"`
	SSLMode    string `json:"sslmode,omitempty"`
	AuthSource string `json:"auth_source,omitempty"`
	// Database override used with URL mode (e.g. mongodump --db); optional
}

type SourceSecrets struct {
	Password string `json:"password,omitempty"`
	URL      string `json:"url,omitempty"`
}

type PlanSecrets struct {
	Passphrase string `json:"passphrase,omitempty"`
}

const (
	AADSource      = "backuppilot:source"
	AADDestination = "backuppilot:destination"
	AADPlan        = "backuppilot:plan"
	AADSettings    = "backuppilot:settings"
)

func DefaultPort(engine string) int {
	switch engine {
	case "postgres":
		return 5432
	case "mysql", "mariadb":
		return 3306
	case "mongodb":
		return 27017
	case "redis":
		return 6379
	}
	return 0
}

// SealJSON / OpenJSON encrypt a JSON value with the master key.
func SealJSON(box *secure.Box, v any, aad string) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return box.Seal(b, aad), nil
}

func OpenJSON(box *secure.Box, data []byte, aad string, v any) error {
	if len(data) == 0 {
		return nil
	}
	b, err := box.Open(data, aad)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// BuildConn merges config and secrets into an engine.Conn.
func BuildConn(engineName string, cfg SourceConfig, sec SourceSecrets) (*engine.Conn, error) {
	c := &engine.Conn{
		Engine: engineName, Mode: cfg.Mode, URL: strings.TrimSpace(sec.URL),
		Host: strings.TrimSpace(cfg.Host), Port: cfg.Port, Username: cfg.Username, Password: sec.Password,
		Database: strings.TrimSpace(cfg.Database), SSLMode: cfg.SSLMode, AuthSource: cfg.AuthSource,
	}
	if c.Mode == "" {
		c.Mode = "fields"
	}
	if c.Mode == "url" {
		if c.URL == "" {
			return nil, fmt.Errorf("connection URL is required")
		}
		dbOverride := c.Database
		if err := engine.ParseURL(c); err != nil {
			return nil, err
		}
		if dbOverride != "" {
			c.Database = dbOverride
		}
	} else {
		if c.Host == "" {
			return nil, fmt.Errorf("host is required")
		}
		if c.Port == 0 {
			c.Port = DefaultPort(engineName)
		}
	}
	if engineName == "postgres" && c.Username == "" {
		return nil, fmt.Errorf("username is required")
	}
	return c, nil
}

func (s *Service) sourceConn(src *store.Source) (*engine.Conn, error) {
	var cfg SourceConfig
	if err := json.Unmarshal(src.Config, &cfg); err != nil {
		return nil, err
	}
	var sec SourceSecrets
	if err := OpenJSON(s.Box, src.SecretEnc, AADSource, &sec); err != nil {
		return nil, fmt.Errorf("source %q: %w", src.Name, err)
	}
	return BuildConn(src.Engine, cfg, sec)
}

func (s *Service) SourceConn(src *store.Source) (*engine.Conn, error) { return s.sourceConn(src) }

func (s *Service) Driver(ctx context.Context, d *store.Destination) (storage.Driver, error) {
	var cfg storage.Config
	if err := json.Unmarshal(d.Config, &cfg); err != nil {
		return nil, err
	}
	var sec storage.Secrets
	if err := OpenJSON(s.Box, d.SecretEnc, AADDestination, &sec); err != nil {
		return nil, fmt.Errorf("destination %q: %w", d.Name, err)
	}
	return storage.New(ctx, d.Type, cfg, sec, storage.Options{BackupRoot: s.Cfg.BackupRoot, S3PartSize: s.S3PartSize})
}

func (s *Service) Engine(name string) (engine.Engine, error) {
	return engine.Get(name, engine.Options{PGBinRoot: s.Cfg.PGBinRoot})
}
