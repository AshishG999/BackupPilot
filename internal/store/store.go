// Package store is the SQLite persistence layer (pure Go driver, WAL mode).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"time"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("not found")

type Store struct {
	DB   *sql.DB
	Path string
}

func Open(path string) (*Store, error) {
	q := url.Values{}
	for _, p := range []string{"journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(ON)", "busy_timeout(5000)"} {
		q.Add("_pragma", p)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer; a single connection avoids SQLITE_BUSY entirely.
	// Load is tiny (config + run history), so this is not a bottleneck.
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(0)
	s := &Store{DB: db, Path: path}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.DB.Close() }

var migrations = []string{
	// v1
	`
CREATE TABLE users (
  id INTEGER PRIMARY KEY,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  must_change_password INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE sessions (
  token_hash TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL,
  last_seen_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  ip TEXT NOT NULL DEFAULT '',
  user_agent TEXT NOT NULL DEFAULT ''
);
CREATE TABLE sources (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  engine TEXT NOT NULL CHECK (engine IN ('postgres','mysql','mariadb','mongodb')),
  config_json TEXT NOT NULL DEFAULT '{}',
  secret_enc BLOB,
  server_version TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE destinations (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  type TEXT NOT NULL CHECK (type IN ('local','s3','gcs')),
  config_json TEXT NOT NULL DEFAULT '{}',
  secret_enc BLOB,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE plans (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  source_id INTEGER NOT NULL REFERENCES sources(id) ON DELETE RESTRICT,
  enabled INTEGER NOT NULL DEFAULT 1,
  schedule_preset TEXT NOT NULL,
  cron_expr TEXT NOT NULL,
  compression TEXT NOT NULL DEFAULT 'zstd',
  encrypt INTEGER NOT NULL DEFAULT 0,
  secret_enc BLOB,
  retention_json TEXT NOT NULL DEFAULT '{}',
  timeout_minutes INTEGER NOT NULL DEFAULT 360,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE plan_destinations (
  plan_id INTEGER NOT NULL REFERENCES plans(id) ON DELETE CASCADE,
  destination_id INTEGER NOT NULL REFERENCES destinations(id) ON DELETE RESTRICT,
  PRIMARY KEY (plan_id, destination_id)
);
CREATE TABLE runs (
  id INTEGER PRIMARY KEY,
  plan_id INTEGER REFERENCES plans(id) ON DELETE SET NULL,
  plan_name TEXT NOT NULL,
  kind TEXT NOT NULL DEFAULT 'backup',
  trigger TEXT NOT NULL,
  status TEXT NOT NULL,
  engine TEXT NOT NULL DEFAULT '',
  server_version TEXT NOT NULL DEFAULT '',
  client_tool TEXT NOT NULL DEFAULT '',
  filename TEXT NOT NULL DEFAULT '',
  size_bytes INTEGER NOT NULL DEFAULT 0,
  sha256 TEXT NOT NULL DEFAULT '',
  encrypted INTEGER NOT NULL DEFAULT 0,
  compression TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  log TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL,
  finished_at INTEGER
);
CREATE INDEX runs_plan_started ON runs(plan_id, started_at DESC);
CREATE INDEX runs_started ON runs(started_at DESC);
CREATE TABLE artifacts (
  id INTEGER PRIMARY KEY,
  run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  plan_id INTEGER REFERENCES plans(id) ON DELETE SET NULL,
  destination_id INTEGER REFERENCES destinations(id) ON DELETE SET NULL,
  destination_name TEXT NOT NULL,
  object_key TEXT NOT NULL,
  size_bytes INTEGER NOT NULL DEFAULT 0,
  storage_class TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  deleted_at INTEGER
);
CREATE INDEX artifacts_plan_dest ON artifacts(plan_id, destination_id, status, created_at DESC);
CREATE TABLE settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
`,
	// v2: allow the redis engine (Redis and Valkey). SQLite cannot alter a CHECK constraint,
	// so the table is rebuilt (foreign keys are switched off around migrations, see migrate).
	`
CREATE TABLE sources_new (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  engine TEXT NOT NULL CHECK (engine IN ('postgres','mysql','mariadb','mongodb','redis')),
  config_json TEXT NOT NULL DEFAULT '{}',
  secret_enc BLOB,
  server_version TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
INSERT INTO sources_new SELECT id,name,engine,config_json,secret_enc,server_version,created_at,updated_at FROM sources;
DROP TABLE sources;
ALTER TABLE sources_new RENAME TO sources;
`,
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}
	var cur int
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&cur); err != nil {
		return err
	}
	if cur >= len(migrations) {
		return nil
	}
	// Table rebuilds need foreign keys off; the pragma is ignored inside a transaction,
	// and the pool has a single connection, so it applies to the migration transactions.
	if _, err := s.DB.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		return err
	}
	defer s.DB.ExecContext(context.Background(), `PRAGMA foreign_keys=ON`)
	for i := cur; i < len(migrations); i++ {
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`, i+1, time.Now().Unix()); err != nil {
			tx.Rollback()
			return err
		}
		var bad int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&bad); err != nil {
			tx.Rollback()
			return err
		}
		if bad > 0 {
			tx.Rollback()
			return fmt.Errorf("migration %d: %d foreign key violations", i+1, bad)
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Snapshot writes a consistent copy of the database to dst (uses VACUUM INTO).
func (s *Store) Snapshot(ctx context.Context, dst string) error {
	_, err := s.DB.ExecContext(ctx, `VACUUM INTO ?`, dst)
	return err
}

func now() int64 { return time.Now().Unix() }

func nullTime(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.Unix(v.Int64, 0).UTC()
	return &t
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
