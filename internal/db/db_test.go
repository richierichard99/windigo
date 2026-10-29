package db_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"windigo/internal/db"
)

// openTempDB opens a fresh database on a per-test temp dir.
func openTempDB(t *testing.T, name string) *sql.DB {
	t.Helper()

	d, err := db.Open(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// gooseVersion reports the version goose recorded in its tracking table.
func gooseVersion(t *testing.T, d *sql.DB) int64 {
	t.Helper()

	var v int64
	if err := d.QueryRowContext(context.Background(),
		`SELECT max(version_id) FROM goose_db_version`).Scan(&v); err != nil {
		t.Fatalf("read goose_db_version: %v", err)
	}
	return v
}

// tableExists reports whether a named table exists in the main schema.
func tableExists(t *testing.T, d *sql.DB, name string) bool {
	t.Helper()

	var dump string
	err := d.QueryRowContext(context.Background(),
		`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&dump)
	switch {
	case err == sql.ErrNoRows:
		return false
	case err != nil:
		t.Fatalf("query sqlite_master: %v", err)
	}
	return true
}

func TestMigrateStations(t *testing.T) {
	d := openTempDB(t, "test.db")

	// Run twice: the second run must be a clean no-op (idempotency —
	// the API's pattern is migrate-at-open, hit on every start).
	for i := 0; i < 2; i++ {
		if err := db.Migrate(context.Background(), d); err != nil {
			t.Fatalf("migrate run %d: %v", i+1, err)
		}
	}

	if v := gooseVersion(t, d); v != 1 {
		t.Errorf("goose at version %d, want 1", v)
	}
	if !tableExists(t, d, "stations") {
		t.Error("stations not created")
	}
	if tableExists(t, d, "observations") {
		t.Error("observations exists — deliberately deferred to a later migration")
	}
}

func TestStationsSchema(t *testing.T) {
	d := openTempDB(t, "test.db")
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var schema string
	if err := d.QueryRowContext(context.Background(),
		`SELECT sql FROM sqlite_master WHERE type='table' AND name='stations'`).Scan(&schema); err != nil {
		t.Fatalf("read stations schema: %v", err)
	}
	// The DDL must stay verbatim against tdrs/01 §5 — drift here is a
	// silent schema change, not a migration.
	for _, frag := range []string{
		"id INTEGER PRIMARY KEY",
		"slug TEXT UNIQUE",
		"name TEXT",
		"source_url TEXT",
		"source_type TEXT",
		"lat REAL, lon REAL",
		"active INTEGER DEFAULT 1",
		"last_ok_at INTEGER",
	} {
		if !strings.Contains(schema, frag) {
			t.Errorf("stations DDL missing %q\ngot: %s", frag, schema)
		}
	}
}

func TestStationsUniqueSlug(t *testing.T) {
	d := openTempDB(t, "test.db")
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	insert := `INSERT INTO stations (slug, name) VALUES ('rcm', 'regata club monaco')`
	if _, err := d.Exec(insert); err != nil {
		t.Fatalf("first insert: %v", err)
	}
	if _, err := d.Exec(insert); err == nil {
		t.Error("duplicate slug accepted — UNIQUE constraint missing")
	}
}

func TestOpenDSNPragmas(t *testing.T) {
	d := openTempDB(t, "pragmas.db")

	// WAL is persistent (applied via the shared DSN contract at open);
	// busy_timeout is per-connection, so read both back live.
	for pragma, want := range map[string]string{
		"journal_mode": "wal",
		"busy_timeout": "5000",
	} {
		var got string
		if err := d.QueryRowContext(context.Background(), "PRAGMA "+pragma).Scan(&got); err != nil {
			t.Fatalf("PRAGMA %s: %v", pragma, err)
		}
		if got != want {
			t.Errorf("PRAGMA %s = %q, want %q", pragma, got, want)
		}
	}
}
