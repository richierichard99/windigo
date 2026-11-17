package stations_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"windigo/internal/db"
	"windigo/internal/stations"
)

// openTest opens a migrated, empty stations table on a per-test temp file —
// the real open+migrate path, not a mock — sqlite stores are
// tested against a temp-DB internal/db.Open. The raw handle comes along
// for tests that need to touch columns the Store interface deliberately
// hides (last_ok_at).
func openTest(t *testing.T) (stations.Store, *sql.DB) {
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
	return stations.NewSQLite(d), d
}

// rcm is a fully-populated station: every editable field set.
func rcm() stations.Station {
	lat, lon := 43.7384, 7.4246
	return stations.Station{
		Slug:       "rcm",
		Name:       "regata club monaco",
		SourceURL:  "https://realclubmediterraneo.com/wp-json/weather-station/v1/current",
		SourceType: "wp_weather_station",
		Lat:        &lat,
		Lon:        &lon,
		Active:     true,
	}
}

// pointerStation is a compact constructor for the common two-field cases.
func pointerStation(slug, name string) stations.Station {
	return stations.Station{Slug: slug, Name: name}
}

// stationEqual compares two stations by field value — pointer fields
// (lat, lon, last_ok_at) must be equal in pointee, not in address, since
// a fresh scan allocates its own pointers.
func stationEqual(a, b stations.Station) bool {
	if a.ID != b.ID || a.Slug != b.Slug || a.Name != b.Name ||
		a.SourceURL != b.SourceURL || a.SourceType != b.SourceType ||
		a.Active != b.Active {
		return false
	}
	for _, p := range [][2]*float64{{a.Lat, b.Lat}, {a.Lon, b.Lon}} {
		if (p[0] == nil) != (p[1] == nil) {
			return false
		}
		if p[0] != nil && *p[0] != *p[1] {
			return false
		}
	}
	if (a.LastOKAt == nil) != (b.LastOKAt == nil) {
		return false
	}
	return a.LastOKAt == nil || *a.LastOKAt == *b.LastOKAt
}

func TestCreateAndGetRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, _ := openTest(t)

	created, err := s.Create(ctx, rcm())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.ID <= 0 {
		t.Fatalf("created id = %d, want a positive PK", created.ID)
	}
	// A fresh row's staleness field starts unset — server-owned, never
	// seeded by a create.
	if created.LastOKAt != nil {
		t.Errorf("created last_ok_at = %v, want nil", *created.LastOKAt)
	}

	got, err := s.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("get %d: %v", created.ID, err)
	}
	if !stationEqual(got, created) {
		t.Errorf("get = %+v, want the created row %+v", got, created)
	}
}

func TestCreateIgnoresLastOKAt(t *testing.T) {
	// The staleness column belongs to the scraper's write path: a client
	// setting it in a Create payload is silently dropped, not honored.
	ctx := context.Background()
	s, _ := openTest(t)

	in := rcm()
	stale := int64(1700000000)
	in.LastOKAt = &stale

	created, err := s.Create(ctx, in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.LastOKAt != nil {
		t.Errorf("created last_ok_at = %d, want nil (server-owned field)", *created.LastOKAt)
	}
}

func TestCreateSlugConflict(t *testing.T) {
	ctx := context.Background()
	s, _ := openTest(t)

	if _, err := s.Create(ctx, pointerStation("rcm", "first")); err != nil {
		t.Fatalf("first create: %v", err)
	}
	if _, err := s.Create(ctx, pointerStation("rcm", "second")); !errors.Is(err, stations.ErrConflict) {
		t.Errorf("second create err = %v, want ErrConflict", err)
	}
}

func TestGetMissing(t *testing.T) {
	s, _ := openTest(t)
	if _, err := s.Get(context.Background(), 4242); !errors.Is(err, stations.ErrNotFound) {
		t.Errorf("get missing err = %v, want ErrNotFound", err)
	}
}

func TestListOrdersByIDAndIncludesInactive(t *testing.T) {
	// List returns active + inactive — the active flag tells them apart —
	// in id order, matching the route's whole-table shape.
	ctx := context.Background()
	s, _ := openTest(t)

	first, err := s.Create(ctx, pointerStation("rcm", "first"))
	if err != nil {
		t.Fatalf("create rcm: %v", err)
	}
	second := pointerStation("pp", "second")
	second.Active = false
	secondIn, err := s.Create(ctx, second)
	if err != nil {
		t.Fatalf("create pp: %v", err)
	}

	got, err := s.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("list len = %d, want 2", len(got))
	}
	if !stationEqual(got[0], first) || !stationEqual(got[1], secondIn) {
		t.Errorf("list = %+v, want [%+v %+v] in id order", got, first, secondIn)
	}
	if got[1].Active {
		t.Errorf("inactive station came back active")
	}
}

func TestUpdateFullReplace(t *testing.T) {
	// PUT semantics at the storage layer: missing fields clear, and the
	// scraper's last_ok_at survives a replace it took no part in
	// (the server-owned contract).
	ctx := context.Background()
	s, raw := openTest(t)

	created, err := s.Create(ctx, rcm())
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// Simulate the scraper having stamped staleness, then replace via the
	// store with only the editable basics set.
	stale := int64(1700000000)
	if _, err := raw.Exec(`UPDATE stations SET last_ok_at = ? WHERE id = ?`, stale, created.ID); err != nil {
		t.Fatalf("stamp last_ok_at: %v", err)
	}

	got, err := s.Update(ctx, created.ID, pointerStation("rcm", "renamed"))
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if got.Slug != "rcm" || got.Name != "renamed" {
		t.Errorf("updated slug/name = %q/%q, want rcm/renamed", got.Slug, got.Name)
	}
	if got.SourceURL != "" || got.SourceType != "" {
		t.Errorf("updated url/type = %q/%q, want cleared (full-replace)", got.SourceURL, got.SourceType)
	}
	if got.Lat != nil || got.Lon != nil {
		t.Errorf("updated lat/lon = %v/%v, want cleared (full-replace)", got.Lat, got.Lon)
	}
	if got.Active {
		t.Errorf("updated active = true, want false (field omitted)")
	}
	if got.LastOKAt == nil || *got.LastOKAt != stale {
		t.Errorf("updated last_ok_at = %v, want preserved %d", got.LastOKAt, stale)
	}
}

func TestUpdateMissing(t *testing.T) {
	ctx := context.Background()
	s, _ := openTest(t)

	if _, err := s.Update(ctx, 4242, pointerStation("ghost", "nope")); !errors.Is(err, stations.ErrNotFound) {
		t.Errorf("update missing err = %v, want ErrNotFound", err)
	}
}

func TestUpdateSlugConflict(t *testing.T) {
	// The UNIQUE constraint bites Update too: retitling a station onto a
	// taken slug is the same 400-class failure as a colliding create.
	ctx := context.Background()
	s, _ := openTest(t)

	if _, err := s.Create(ctx, pointerStation("rcm", "first")); err != nil {
		t.Fatalf("create rcm: %v", err)
	}
	pp, err := s.Create(ctx, pointerStation("pp", "second"))
	if err != nil {
		t.Fatalf("create pp: %v", err)
	}

	if _, err := s.Update(ctx, pp.ID, pointerStation("rcm", "stolen")); !errors.Is(err, stations.ErrConflict) {
		t.Errorf("update onto taken slug err = %v, want ErrConflict", err)
	}
}

func TestNullablesRoundTrip(t *testing.T) {
	// Unset lat/lon/last_ok_at stay null through create and read — they
	// surface as nil pointers, not scan errors.
	ctx := context.Background()
	s, _ := openTest(t)

	created, err := s.Create(ctx, pointerStation("bare", "no coordinates"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := s.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Lat != nil || got.Lon != nil || got.LastOKAt != nil {
		t.Errorf("nullable fields = %v/%v/%v, want all nil", got.Lat, got.Lon, got.LastOKAt)
	}
}
