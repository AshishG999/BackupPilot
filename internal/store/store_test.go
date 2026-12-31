package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// TestMigrateV1ToLatest opens a database created by 1.0.x (schema v1) that has a plan
// referencing a source, and checks the sources rebuild keeps rows and foreign keys intact.
func TestMigrateV1ToLatest(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "bp.db")
	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`,
		migrations[0],
		`INSERT INTO schema_migrations VALUES (1, 0)`,
		`INSERT INTO sources(id,name,engine,created_at,updated_at) VALUES (7,'pg','postgres',0,0)`,
		`INSERT INTO plans(id,name,source_id,schedule_preset,cron_expr,created_at,updated_at) VALUES (3,'p',7,'daily','0 3 * * *',0,0)`,
	} {
		if _, err := raw.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO sources(name,engine,created_at,updated_at) VALUES ('r','redis',0,0)`); err == nil {
		t.Fatal("v1 schema unexpectedly accepted redis")
	}
	raw.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO sources(name,engine,created_at,updated_at) VALUES ('r','redis',0,0)`); err != nil {
		t.Fatalf("redis source after migration: %v", err)
	}
	p, err := s.GetPlan(ctx, 3)
	if err != nil || p.SourceID != 7 {
		t.Fatalf("plan after migration: %+v %v", p, err)
	}
	var fk int
	s.DB.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk)
	if fk != 1 {
		t.Fatal("foreign keys not re-enabled after migration")
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM sources WHERE id=7`); err == nil {
		t.Fatal("deleting a source used by a plan should still be refused")
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO sources(name,engine,created_at,updated_at) VALUES ('x','oracle',0,0)`); err == nil {
		t.Fatal("unknown engine accepted")
	}
}
