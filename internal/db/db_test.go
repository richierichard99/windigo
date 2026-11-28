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

func TestMigrate(t *testing.T) {
	d := openTempDB(t, "test.db")

	// Run twice: the second run must be a clean no-op (idempotency —
	// the API's pattern is migrate-at-open, hit on every start).
	for i := 0; i < 2; i++ {
		if err := db.Migrate(context.Background(), d); err != nil {
			t.Fatalf("migrate run %d: %v", i+1, err)
		}
	}

	if v := gooseVersion(t, d); v != 2 {
		t.Errorf("goose at version %d, want 2", v)
	}
	if !tableExists(t, d, "stations") {
		t.Error("stations not created")
	}
	if !tableExists(t, d, "observations") {
		t.Error("observations not created")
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
	// The DDL must stay verbatim — drift here is a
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

func TestObservationsSchema(t *testing.T) {
	d := openTempDB(t, "test.db")
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var schema string
	if err := d.QueryRowContext(context.Background(),
		`SELECT sql FROM sqlite_master WHERE type='table' AND name='observations'`).Scan(&schema); err != nil {
		t.Fatalf("read observations schema: %v", err)
	}
	// The DDL must stay verbatim — drift here is a
	// silent schema change, not a migration.
	for _, frag := range []string{
		"station_id INTEGER NOT NULL REFERENCES stations(id)",
		"epoch INTEGER NOT NULL",
		"wind_dir REAL, wind_speed REAL, wind_gust REAL",
		"temp REAL, pressure REAL, humidity REAL, precip REAL",
		"raw TEXT",
		"PRIMARY KEY (station_id, epoch)",
	} {
		if !strings.Contains(schema, frag) {
			t.Errorf("observations DDL missing %q\ngot: %s", frag, schema)
		}
	}
}

func TestObservationsCompositePK(t *testing.T) {
	d := openTempDB(t, "test.db")
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// FK enforcement makes the stations row mandatory, not just realistic.
	if _, err := d.Exec(`INSERT INTO stations (slug, name) VALUES ('rcm', 'regata club monaco')`); err != nil {
		t.Fatalf("seed station: %v", err)
	}
	var stationID int64
	if err := d.QueryRowContext(context.Background(),
		`SELECT id FROM stations WHERE slug='rcm'`).Scan(&stationID); err != nil {
		t.Fatalf("read station id: %v", err)
	}

	insert := `INSERT INTO observations (station_id, epoch) VALUES (?, ?)`
	if _, err := d.Exec(insert, stationID, 100); err != nil {
		t.Fatalf("first insert: %v", err)
	}
	if _, err := d.Exec(insert, stationID, 100); err == nil {
		t.Error("duplicate (station_id, epoch) accepted — composite PK missing")
	}

	// The composite key, not a single column, is what's under test:
	// same station at a different epoch, and the same epoch at a
	// different station, must both succeed.
	if _, err := d.Exec(insert, stationID, 105); err != nil {
		t.Errorf("same station, different epoch rejected: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO stations (slug, name) VALUES ('pp', 'punta piedras')`); err != nil {
		t.Fatalf("seed second station: %v", err)
	}
	var otherID int64
	if err := d.QueryRowContext(context.Background(),
		`SELECT id FROM stations WHERE slug='pp'`).Scan(&otherID); err != nil {
		t.Fatalf("read second station id: %v", err)
	}
	if _, err := d.Exec(insert, otherID, 100); err != nil {
		t.Errorf("same epoch, different station rejected: %v", err)
	}
}

func TestObservationsStationReference(t *testing.T) {
	d := openTempDB(t, "test.db")
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// The reference is enforced by the connection, not merely declared
	// by the DDL — this is the test that fails if the pragma ever
	// drops off the DSN.
	insert := `INSERT INTO observations (station_id, epoch) VALUES (4242, 100)`
	if _, err := d.Exec(insert); err == nil {
		t.Fatal("insert with no stations row accepted — foreign_keys not enforced")
	}

	if _, err := d.Exec(`INSERT INTO stations (slug, name) VALUES ('rcm', 'regata club monaco')`); err != nil {
		t.Fatalf("seed station: %v", err)
	}
	var stationID int64
	if err := d.QueryRowContext(context.Background(),
		`SELECT id FROM stations WHERE slug='rcm'`).Scan(&stationID); err != nil {
		t.Fatalf("read station id: %v", err)
	}

	sameShape := `INSERT INTO observations (station_id, epoch) VALUES (?, 100)`
	if _, err := d.Exec(sameShape, stationID); err != nil {
		t.Fatalf("insert with seeded station rejected: %v", err)
	}
}

func TestOpenDSNPragmas(t *testing.T) {
	d := openTempDB(t, "pragmas.db")

	// WAL is persistent (applied via the shared DSN contract at open);
	// busy_timeout and foreign_keys are per-connection, so read all
	// three back live.
	for pragma, want := range map[string]string{
		"journal_mode": "wal",
		"busy_timeout": "5000",
		"foreign_keys": "1",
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
