package observations_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"windigo/internal/db"
	"windigo/internal/observations"
)

// openTest opens a migrated, empty database on a per-test temp file —
// the real open+migrate path, not a mock — sqlite stores are tested
// against a temp-DB internal/db.Open. The raw handle comes along for
// seeding stations.
func openTest(t *testing.T) (observations.Store, *sql.DB) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "test.db")
	d, err := db.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return observations.NewSQLite(d), d
}

// mustStation seeds one stations row with raw SQL and returns its id.
// FK enforcement makes the stations row mandatory for every observation
// insert; direct SQL keeps the test free of a stations-module dependency.
func mustStation(t *testing.T, raw *sql.DB, slug string) int64 {
	t.Helper()

	res, err := raw.Exec(`INSERT INTO stations (slug, name) VALUES (?, ?)`, slug, "station "+slug)
	if err != nil {
		t.Fatalf("seed station %s: %v", slug, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("seed station %s: id: %v", slug, err)
	}
	return id
}

// obs is a compact constructor for a fully-populated observation:
// station, epoch, and one or two measured fields + raw.
func obs(stationID, epoch int64, windSpeed float64, raw string) observations.Observation {
	return observations.Observation{
		StationID: stationID,
		Epoch:     epoch,
		WindSpeed: &windSpeed,
		Raw:       &raw,
	}
}

// obsEqual compares two observations by field value — pointer fields
// must be equal in pointee, not in address, since a fresh scan allocates
// its own pointers.
func obsEqual(a, b observations.Observation) bool {
	if a.StationID != b.StationID || a.Epoch != b.Epoch {
		return false
	}
	for _, p := range [][2]*float64{
		{a.WindDir, b.WindDir}, {a.WindSpeed, b.WindSpeed}, {a.WindGust, b.WindGust},
		{a.Temp, b.Temp}, {a.Pressure, b.Pressure}, {a.Humidity, b.Humidity}, {a.Precip, b.Precip},
	} {
		if (p[0] == nil) != (p[1] == nil) {
			return false
		}
		if p[0] != nil && *p[0] != *p[1] {
			return false
		}
	}
	if (a.Raw == nil) != (b.Raw == nil) {
		return false
	}
	return a.Raw == nil || *a.Raw == *b.Raw
}

func TestCreateAndReadBack(t *testing.T) {
	ctx := context.Background()
	s, raw := openTest(t)
	stationID := mustStation(t, raw, "rcm")

	in := obs(stationID, 100, 10.5, "full payload")
	got, created, err := s.Create(ctx, in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !created {
		t.Error("first create reported as folded, want fresh-append")
	}
	if !obsEqual(got, in) {
		t.Errorf("created row = %+v, want the input %+v (pointees included)", got, in)
	}
}

// lastOK reads a station's last_ok_at straight from the table — the
// column is not part of the observations store's surface, so raw SQL is
// the honest window on it.
func lastOK(t *testing.T, raw *sql.DB, stationID int64) *int64 {
	t.Helper()

	var got *int64
	if err := raw.QueryRow(`SELECT last_ok_at FROM stations WHERE id = ?`, stationID).
		Scan(&got); err != nil {
		t.Fatalf("read last_ok_at for station %d: %v", stationID, err)
	}
	return got
}

// TestCreateFreshAppendAdvancesLastOKAt: the fresh append is the one event
// that should advance the station's staleness field — a fresh insert
// stamps it within seconds of now.
func TestCreateFreshAppendAdvancesLastOKAt(t *testing.T) {
	ctx := context.Background()
	s, raw := openTest(t)
	stationID := mustStation(t, raw, "rcm")

	if before := lastOK(t, raw, stationID); before != nil {
		t.Fatalf("pre-insert last_ok_at = %v, want NULL", *before)
	}

	before := time.Now()
	if _, created, err := s.Create(ctx, obs(stationID, 100, 10, "payload")); err != nil || !created {
		t.Fatalf("create: created=%v err=%v", created, err)
	}

	got := lastOK(t, raw, stationID)
	if got == nil {
		t.Fatal("post-insert last_ok_at = NULL, want stamped")
	}
	if *got < before.Unix() || *got > time.Now().Unix()+2 {
		t.Errorf("last_ok_at = %d, want within a few seconds of now (%d)", *got, before.Unix())
	}
}

// TestCreateFoldedRetryLeavesLastOKAt: a folded re-post bumps nothing —
// a frozen feed freezes the field.
func TestCreateFoldedRetryLeavesLastOKAt(t *testing.T) {
	ctx := context.Background()
	s, raw := openTest(t)
	stationID := mustStation(t, raw, "rcm")

	if _, created, err := s.Create(ctx, obs(stationID, 100, 10, "first")); err != nil || !created {
		t.Fatalf("first create: created=%v err=%v", created, err)
	}
	stamped := lastOK(t, raw, stationID)
	if stamped == nil {
		t.Fatal("first append left last_ok_at NULL, want stamped")
	}

	if _, created, err := s.Create(ctx, obs(stationID, 100, 99.9, "retry")); err != nil || created {
		t.Fatalf("re-post: created=%v err=%v", created, err)
	}

	if got := lastOK(t, raw, stationID); *got != *stamped {
		t.Errorf("folded re-post moved last_ok_at %d → %d, want unchanged", *stamped, *got)
	}
}

// TestCreateNeverDeliveredKeepsLastOKAtNull: a station that has never
// delivered keeps the field NULL, naming itself in every station listing.
func TestCreateNeverDeliveredKeepsLastOKAtNull(t *testing.T) {
	ctx := context.Background()
	s, raw := openTest(t)
	delivered := mustStation(t, raw, "rcm")
	silent := mustStation(t, raw, "pp")

	if _, created, err := s.Create(ctx, obs(delivered, 100, 10, "payload")); err != nil || !created {
		t.Fatalf("create: created=%v err=%v", created, err)
	}

	if got := lastOK(t, raw, silent); got != nil {
		t.Errorf("never-delivered station last_ok_at = %d, want NULL", *got)
	}
}

func TestCreateFoldReturnsStoredRow(t *testing.T) {
	// The idempotency nugget: a re-post of the same (station_id, epoch)
	// folds, it never overwrites history.
	ctx := context.Background()
	s, raw := openTest(t)
	stationID := mustStation(t, raw, "rcm")

	if _, created, err := s.Create(ctx, obs(stationID, 100, 10, "first")); err != nil || !created {
		t.Fatalf("first create: created=%v err=%v", created, err)
	}

	second := obs(stationID, 100, 99.9, "a retry with different values")
	got, created, err := s.Create(ctx, second)
	if err != nil {
		t.Fatalf("second create: %v", err)
	}
	if created {
		t.Error("duplicate key reported as fresh-append, want folded-retry")
	}
	if got.WindSpeed == nil || *got.WindSpeed != 10 || *got.Raw != "first" {
		t.Errorf("folded row = %+v, want the first insert's stored values", got)
	}
	if obsEqual(got, second) {
		t.Error("folded row equals the posted body — a retry rewrote history")
	}
}

func TestCreateMissingStation(t *testing.T) {
	// Real enforcement on a temp DB opened through the shared DSN, not a
	// stubbed sentinel: the engine rejects the insert.
	ctx := context.Background()
	s, _ := openTest(t)

	_, _, err := s.Create(ctx, obs(4242, 100, 10, "no such station"))
	if !errors.Is(err, observations.ErrNoStation) {
		t.Fatalf("missing-station create err = %v, want ErrNoStation", err)
	}
	if !strings.Contains(err.Error(), "4242") {
		t.Errorf("err = %q, want the message to carry the station id", err)
	}
}

func TestCreateNullablesRoundTrip(t *testing.T) {
	// Only station_id + epoch set: every measured field and raw come back
	// nil — nulls survive, no scan errors.
	ctx := context.Background()
	s, raw := openTest(t)
	stationID := mustStation(t, raw, "rcm")

	in := observations.Observation{StationID: stationID, Epoch: 100}
	got, _, err := s.Create(ctx, in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if got.WindDir != nil || got.WindSpeed != nil || got.WindGust != nil ||
		got.Temp != nil || got.Pressure != nil || got.Humidity != nil ||
		got.Precip != nil || got.Raw != nil {
		t.Errorf("read-back = %+v, want every measured field and raw nil", got)
	}
}

func TestQueryWindowsAndOrder(t *testing.T) {
	// Two stations, interleaved epochs: the window and the PK ordering
	// are what's under test.
	ctx := context.Background()
	s, raw := openTest(t)
	st1 := mustStation(t, raw, "rcm")
	st2 := mustStation(t, raw, "pp")

	seed := []observations.Observation{
		obs(st1, 100, 1, "st1:100"),
		obs(st1, 105, 2, "st1:105"),
		obs(st1, 110, 3, "st1:110"),
		obs(st2, 100, 4, "st2:100"),
		obs(st2, 110, 5, "st2:110"),
	}
	for i, o := range seed {
		if _, _, err := s.Create(ctx, o); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}

	t.Run("no filter conditions", func(t *testing.T) {
		got, err := s.Query(ctx, observations.Filter{Desc: false, Limit: 100})
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		if len(got) != 5 {
			t.Fatalf("len = %d, want 5", len(got))
		}
		// The exact order, not just the set: epoch ascending, station
		// ascending on ties.
		want := []string{"st1:100", "st2:100", "st1:105", "st1:110", "st2:110"}
		for i, w := range want {
			if *got[i].Raw != w {
				t.Errorf("row %d raw = %q, want %q (asc order)", i, *got[i].Raw, w)
			}
		}
	})

	t.Run("desc default ordering", func(t *testing.T) {
		got, err := s.Query(ctx, observations.Filter{Desc: true, Limit: 100})
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		if len(got) != 5 {
			t.Fatalf("len = %d, want 5", len(got))
		}
		// The exact order, not just the set: epoch descending, station
		// descending on ties.
		want := []string{"st2:110", "st1:110", "st1:105", "st2:100", "st1:100"}
		for i, w := range want {
			if *got[i].Raw != w {
				t.Errorf("row %d raw = %q, want %q (desc order)", i, *got[i].Raw, w)
			}
		}
	})

	t.Run("station filter", func(t *testing.T) {
		got, err := s.Query(ctx, observations.Filter{StationID: &st2, Limit: 100})
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("len = %d, want 2", len(got))
		}
		for _, o := range got {
			if o.StationID != st2 {
				t.Errorf("row station_id = %d, want %d", o.StationID, st2)
			}
		}
	})

	t.Run("since is inclusive", func(t *testing.T) {
		since := int64(100)
		got, err := s.Query(ctx, observations.Filter{StationID: &st1, Since: &since, Desc: false, Limit: 100})
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		if len(got) != 3 || got[0].Epoch != 100 {
			t.Errorf("len = %d first epoch = %d, want 3 rows starting at epoch 100", len(got), got[0].Epoch)
		}
	})

	t.Run("until is exclusive", func(t *testing.T) {
		until := int64(110)
		got, err := s.Query(ctx, observations.Filter{StationID: &st1, Until: &until, Limit: 100})
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("len = %d, want 2", len(got))
		}
		for _, o := range got {
			if o.Epoch >= until {
				t.Errorf("epoch %d included, want excluded (until is exclusive)", o.Epoch)
			}
		}
	})

	t.Run("combined window", func(t *testing.T) {
		since, until := int64(105), int64(110)
		got, err := s.Query(ctx, observations.Filter{StationID: &st1, Since: &since, Until: &until, Limit: 100})
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		if len(got) != 1 || got[0].Epoch != 105 {
			t.Errorf("got %d rows, want exactly epoch 105", len(got))
		}
	})

	t.Run("limit caps in asc order", func(t *testing.T) {
		got, err := s.Query(ctx, observations.Filter{Desc: false, Limit: 2})
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("len = %d, want 2", len(got))
		}
		if *got[0].Raw != "st1:100" || *got[1].Raw != "st2:100" {
			t.Errorf("rows = %q/%q, want the first two in asc order", *got[0].Raw, *got[1].Raw)
		}
	})

	t.Run("limit caps newest first in desc", func(t *testing.T) {
		got, err := s.Query(ctx, observations.Filter{Desc: true, Limit: 2})
		if err != nil {
			t.Fatalf("query: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("len = %d, want 2", len(got))
		}
		if *got[0].Raw != "st2:110" || *got[1].Raw != "st1:110" {
			t.Errorf("rows = %q/%q, want the two newest rows", *got[0].Raw, *got[1].Raw)
		}
	})
}

func TestQueryNoMatches(t *testing.T) {
	// An empty result is a nil slice, not an error.
	ctx := context.Background()
	s, raw := openTest(t)
	stationID := mustStation(t, raw, "rcm")

	if _, _, err := s.Create(ctx, obs(stationID, 100, 10, "payload")); err != nil {
		t.Fatalf("seed: %v", err)
	}

	until := int64(50) // before anything seeded
	got, err := s.Query(ctx, observations.Filter{StationID: &stationID, Until: &until, Limit: 10})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0", len(got))
	}
	if got != nil {
		t.Errorf("got = %v, want a nil slice", got)
	}
}
