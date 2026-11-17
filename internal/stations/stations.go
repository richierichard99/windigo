// Package stations owns the stations route group: module-owned routes and
// tests, grows without touching main. Stations are a small
// editable config table — four routes, full-object updates — kept separate
// from the append-only observations series by design.
//
// The layering lives on one seam: handlers see only the Store interface
// declared here; the sqlite store in sqlite.go satisfies it structurally,
// and is the only place SQL and *sql.DB appear. Wiring internal/db.Open
// into a Store is the one place router logic and the database meet.
package stations

import (
	"context"
	"errors"
)

// Station is one row of the stations table, carried over HTTP as
// lowercase snake_case keys mirroring the columns. Epochs are
// unix seconds everywhere — the schema stores epochs, so no RFC3339 ever
// crosses the wire.
//
// Nullable columns (lat, lon, last_ok_at) travel as pointers: null in the
// schema is JSON null on the wire, and the shape is stable — the keys are
// always present.
type Station struct {
	ID         int64    `json:"id"`
	Slug       string   `json:"slug"` // 'rcm', 'punta_piedras', ... (UNIQUE)
	Name       string   `json:"name"`
	SourceURL  string   `json:"source_url"` // the /current endpoint to poll
	SourceType string   `json:"source_type"`
	Lat        *float64 `json:"lat"`
	Lon        *float64 `json:"lon"`
	Active     bool     `json:"active"`
	// LastOKAt is the scraper's staleness field, epoch seconds. Server-owned:
	// it appears in every response, but Create and Update never read or
	// write it — only the scraper's write path will touch the column.
	LastOKAt *int64 `json:"last_ok_at"`
}

// Store is the stations module's storage contract, declared where consumed
// so handler tests run against fakes and never stand
// up a database. Stores carry no status knowledge: they return the
// sentinels below and the handler maps them to response codes.
type Store interface {
	// List returns every station, active and inactive — the active flag
	// tells them apart — ordered by id.
	List(ctx context.Context) ([]Station, error)

	// Get returns one station by its integer PK. ErrNotFound when absent.
	Get(ctx context.Context, id int64) (Station, error)

	// Create inserts a station and returns the created row with its id.
	// ErrConflict when the slug is already taken (the schema's UNIQUE).
	Create(ctx context.Context, s Station) (Station, error)

	// Update full-replaces a station's editable fields — a missing field
	// means "clear it", not "keep it". last_ok_at is not
	// editable and survives the replace. ErrNotFound when absent,
	// ErrConflict on a slug collision.
	Update(ctx context.Context, id int64, s Station) (Station, error)
}

// Sentinels for the handler's status mapping. errors.Is is the contract;
// stores wrap them with detail, never a status code.
var (
	ErrNotFound = errors.New("station not found")
	ErrConflict = errors.New("station slug conflict")
)
