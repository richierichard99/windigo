// Package observations owns the observations route group: an append-only
// time series — one append, one filtered read; never listed whole, never
// edited — kept separate from the editable stations config by design.
//
// The layering lives on one seam: handlers see only the Store interface
// declared here; the sqlite store in sqlite.go satisfies it structurally,
// and is the only place SQL and *sql.DB appear. Wiring internal/db.Open
// into a Store is the one place router logic and the database meet.
package observations

import (
	"context"
	"errors"
)

// Observation is one row of the observations table, carried over HTTP as
// snake_case keys mirroring the schema columns. Epochs are unix seconds
// everywhere — the schema stores epochs, so no RFC3339 ever crosses the
// wire. Nullable measured columns travel as pointers: null in the schema
// is JSON null on the wire, and a missing reading is null, not zero.
type Observation struct {
	StationID int64    `json:"station_id"`
	Epoch     int64    `json:"epoch"` // unix seconds, never RFC3339
	WindDir   *float64 `json:"wind_dir"`
	WindSpeed *float64 `json:"wind_speed"`
	WindGust  *float64 `json:"wind_gust"`
	Temp      *float64 `json:"temp"`
	Pressure  *float64 `json:"pressure"`
	Humidity  *float64 `json:"humidity"`
	Precip    *float64 `json:"precip"`
	Raw       *string  `json:"raw"`
}

// Filter is the windowed read's resolved parameters. The limit arrives
// already resolved (default 1000, server cap 10000 — the HTTP handler
// owns that; see http.go). Callers below the handler must set it
// themselves — a raw zero or negative limit does not mean "unbounded"
// here and would silently return nothing (SQLite reads a negative LIMIT
// as unbounded, so do not pass one by accident).
type Filter struct {
	StationID *int64 // nil = every station
	Since     *int64 // inclusive lower bound, nil = unbounded
	Until     *int64 // exclusive upper bound, nil = unbounded
	Limit     int    // always set by the caller: the default or the cap
	Desc      bool   // true = newest first; always set by the caller — the
	// HTTP handler owns the default (desc when order is absent), the same
	// way it owns the limit's default. Zero value = ascending.
}

// Store is the observations module's storage contract, declared where
// consumed so handler tests run against fakes and never stand up a
// database. Stores carry no status knowledge: they return the sentinel
// below and the handler maps it to a response code.
type Store interface {
	// Create appends one observation and returns the stored row. The bool
	// reports fresh-append (true → the caller answers 201) vs
	// folded-retry (false → an identical (station_id, epoch) key already
	// existed and the stored row is returned, caller answers 200) —
	// at-least-once delivery collapses to effectively-once under the
	// composite PK. ErrNoStation when the body's station_id references
	// no station.
	Create(ctx context.Context, o Observation) (Observation, bool, error)

	// Query returns rows matching the filter, ordered by (epoch,
	// station_id): newest first when Desc is set, oldest first otherwise.
	// The next page is since = last_epoch + 1 when ascending, until =
	// oldest epoch in the page when descending. No offset, no cursor. An
	// empty result is a nil slice, not an error.
	Query(ctx context.Context, f Filter) ([]Observation, error)
}

// ErrNoStation is the module's only sentinel: stations have no delete
// route and observations have no by-id read, so no ErrNotFound exists —
// the only not-found case is the station reference on append, and it is
// the caller's 400 (a missing station in a POST body names a body
// problem, not an absent resource). The store wraps the engine's
// foreign-key rejection of the insert into this sentinel; the engine
// does the checking, the module owns the message.
var ErrNoStation = errors.New("no such station")
