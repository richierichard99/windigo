// sqlite.go is the only file in the package that sees SQL or *sql.DB. It
// satisfies Store structurally, no interface assertion needed beyond the
// compile-time check below (kept because it documents the contract, not
// because Go requires it).
//
// Columns are always named — never SELECT *, never bare INSERT — so
// version skew against additive-only migrations stays harmless
// when no statement assumes the column set.

package observations

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// store is the SQLite-backed Store over the shared *sql.DB opened by
// internal/db.Open — same connection contract as every other process.
type store struct {
	db *sql.DB
}

// NewSQLite returns the observations Store backed by an open database
// handle. The caller owns the handle's lifecycle; wiring closes it.
func NewSQLite(d *sql.DB) Store {
	return store{db: d}
}

// Compile-time contract check: the sqlite store must satisfy the interface
// handlers are written against.
var _ Store = store{}

// observationColumns is the single named-column list every read goes through.
const observationColumns = "station_id, epoch, wind_dir, wind_speed, wind_gust, temp, pressure, humidity, precip, raw"

// rowScanner is the one method *sql.Row and *sql.Rows share, so
// scanObservation serves both the single-row read-back and the Query loop.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanObservation scans one row of observationColumns into o. Nullable
// measured columns go through sql.Null* intermediates so a NULL becomes a
// nil pointer, not an error.
func scanObservation(o *Observation, row rowScanner) error {
	var (
		windDir, windSpeed, windGust sql.NullFloat64
		temp, pressure, humidity     sql.NullFloat64
		precip                       sql.NullFloat64
		raw                          sql.NullString
	)
	if err := row.Scan(&o.StationID, &o.Epoch, &windDir, &windSpeed, &windGust,
		&temp, &pressure, &humidity, &precip, &raw); err != nil {
		return err
	}
	if windDir.Valid {
		v := windDir.Float64
		o.WindDir = &v
	}
	if windSpeed.Valid {
		v := windSpeed.Float64
		o.WindSpeed = &v
	}
	if windGust.Valid {
		v := windGust.Float64
		o.WindGust = &v
	}
	if temp.Valid {
		v := temp.Float64
		o.Temp = &v
	}
	if pressure.Valid {
		v := pressure.Float64
		o.Pressure = &v
	}
	if humidity.Valid {
		v := humidity.Float64
		o.Humidity = &v
	}
	if precip.Valid {
		v := precip.Float64
		o.Precip = &v
	}
	if raw.Valid {
		v := raw.String
		o.Raw = &v
	}
	return nil
}

// isStationFK reports whether err is the engine rejecting a station_id
// with no stations row — the shared DSN turns foreign_keys on for every
// connection, so the reference is checked at insert time, not by a
// hand-rolled pre-SELECT. Driver-message matching is the portable way
// with a single driver pinned in go.mod, and this table has exactly one
// FK, so on this INSERT the message unambiguously names the station
// reference.
func isStationFK(err error) bool {
	return err != nil && strings.Contains(err.Error(), "FOREIGN KEY constraint failed")
}

func (s store) Create(ctx context.Context, o Observation) (Observation, bool, error) {
	// The write side runs in one transaction: a fresh append is the one
	// event that should advance a station's staleness field, and the same
	// transaction means a crash cannot lag the field behind the data. A
	// folded re-post bumps nothing — a frozen feed freezes the field — and
	// a station that has never delivered keeps the field NULL, which names
	// it in every station listing.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Observation{}, false, fmt.Errorf("insert observation: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		INSERT INTO observations (station_id, epoch, wind_dir, wind_speed, wind_gust,
			temp, pressure, humidity, precip, raw)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (station_id, epoch) DO NOTHING`,
		o.StationID, o.Epoch, o.WindDir, o.WindSpeed, o.WindGust,
		o.Temp, o.Pressure, o.Humidity, o.Precip, o.Raw,
	)
	if err != nil {
		if isStationFK(err) {
			// The store knows the id it tried, so the client gets a real
			// message naming it, never a bare constraint string.
			return Observation{}, false, fmt.Errorf("%w: id %d", ErrNoStation, o.StationID)
		}
		return Observation{}, false, fmt.Errorf("insert observation: %w", err)
	}

	created, err := res.RowsAffected()
	if err != nil {
		return Observation{}, false, fmt.Errorf("insert observation: affected: %w", err)
	}

	if created == 1 {
		if _, err := tx.ExecContext(ctx,
			`UPDATE stations SET last_ok_at = ? WHERE id = ?`, time.Now().Unix(), o.StationID); err != nil {
			return Observation{}, false, fmt.Errorf("touch station last_ok_at: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Observation{}, false, fmt.Errorf("insert observation: commit: %w", err)
	}

	// The fold must return what is already stored, not the posted body —
	// and a fresh insert's stored row equals its input, so one read-back
	// path serves both.
	row := s.db.QueryRowContext(ctx, `SELECT `+observationColumns+`
		FROM observations WHERE station_id = ? AND epoch = ?`, o.StationID, o.Epoch)
	var stored Observation
	if err := scanObservation(&stored, row); err != nil {
		// Invariant violation → the handler's 500, never a sentinel.
		return Observation{}, false, fmt.Errorf("read back observation (station %d, epoch %d): %w", o.StationID, o.Epoch, err)
	}
	return stored, created == 1, nil
}

func (s store) Query(ctx context.Context, f Filter) ([]Observation, error) {
	// The window is built dynamically, but every value rides a
	// placeholder — no caller input is ever interpolated into the SQL.
	conds := make([]string, 0, 3)
	args := make([]any, 0, 4)
	if f.StationID != nil {
		conds = append(conds, "station_id = ?")
		args = append(args, *f.StationID)
	}
	if f.Since != nil {
		conds = append(conds, "epoch >= ?") // inclusive lower bound
		args = append(args, *f.Since)
	}
	if f.Until != nil {
		conds = append(conds, "epoch < ?") // exclusive upper bound
		args = append(args, *f.Until)
	}

	query := `SELECT ` + observationColumns + ` FROM observations`
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	// Date-first both directions, station_id as the deterministic
	// tiebreaker. With a station_id filter the PK index still serves the
	// walk — equality on the leading column, epoch-ordered range, forward
	// or reverse. Without one, date-first needs a scan plus a top-N sort
	// bounded by the limit — fine at this scale, and an epoch index is
	// the answer if it ever bites.
	if f.Desc {
		query += " ORDER BY epoch DESC, station_id DESC LIMIT ?"
	} else {
		query += " ORDER BY epoch, station_id LIMIT ?"
	}
	args = append(args, f.Limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query observations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Observation
	for rows.Next() {
		var o Observation
		if err := scanObservation(&o, rows); err != nil {
			return nil, fmt.Errorf("scan observation: %w", err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query observations: %w", err)
	}
	return out, nil
}
