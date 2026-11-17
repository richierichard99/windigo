// sqlite.go is the only file in the package that sees SQL or *sql.DB. It
// satisfies Store structurally, no interface assertion needed beyond the
// compile-time check below (kept because it documents the contract, not
// because Go requires it).
//
// Columns are always named — never SELECT *, never bare INSERT — so
// version skew against additive-only migrations stays harmless
// when no statement assumes the column set.

package stations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// store is the SQLite-backed Store over the shared *sql.DB opened by
// internal/db.Open — same connection contract as every other process.
type store struct {
	db *sql.DB
}

// NewSQLite returns the stations Store backed by an open database handle.
// The caller owns the handle's lifecycle; wiring closes it.
func NewSQLite(d *sql.DB) Store {
	return store{db: d}
}

// Compile-time contract check: the sqlite store must satisfy the interface
// handlers are written against.
var _ Store = store{}

// stationColumns is the single named-column list every read goes through.
// COALESCE paper over the DEFAULT 1 column being NULL-able in the DDL:
// a null active reads as false rather than a scan error.
const stationColumns = `id, slug, name, source_url, source_type, lat, lon, COALESCE(active, 0), last_ok_at`

// rowScanner is the one method *sql.Row and *sql.Rows share, so
// scanStation serves both the single-row Get and the List loop.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanStation scans one row of stationColumns into s. Nullable columns go
// through sql.Null* intermediates so a NULL becomes a nil/false field, not
// an error.
func scanStation(s *Station, row rowScanner) error {
	var (
		lat, lon sql.NullFloat64
		lastOK   sql.NullInt64
	)
	if err := row.Scan(&s.ID, &s.Slug, &s.Name, &s.SourceURL, &s.SourceType, &lat, &lon, &s.Active, &lastOK); err != nil {
		return err
	}
	if lat.Valid {
		v := lat.Float64
		s.Lat = &v
	}
	if lon.Valid {
		v := lon.Float64
		s.Lon = &v
	}
	if lastOK.Valid {
		v := lastOK.Int64
		s.LastOKAt = &v
	}
	return nil
}

// isSlugConflict reports whether err is the stations.slug UNIQUE
// constraint failing — a driver message match, the portable way with a
// single driver pinned in go.mod.
func isSlugConflict(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: stations.slug")
}

func (s store) List(ctx context.Context) ([]Station, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+stationColumns+` FROM stations ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list stations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Station
	for rows.Next() {
		var st Station
		if err := scanStation(&st, rows); err != nil {
			return nil, fmt.Errorf("scan station: %w", err)
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list stations: %w", err)
	}
	return out, nil
}

func (s store) Get(ctx context.Context, id int64) (Station, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+stationColumns+` FROM stations WHERE id = ?`, id)
	var st Station
	if err := scanStation(&st, row); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Station{}, ErrNotFound
		}
		return Station{}, fmt.Errorf("get station %d: %w", id, err)
	}
	return st, nil
}

func (s store) Create(ctx context.Context, st Station) (Station, error) {
	// last_ok_at is deliberately absent from the column list — server-owned,
	// starts NULL, and a Create carrying one is ignored (see the reset below).
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO stations (slug, name, source_url, source_type, lat, lon, active)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		st.Slug, st.Name, st.SourceURL, st.SourceType, st.Lat, st.Lon, st.Active,
	)
	if err != nil {
		if isSlugConflict(err) {
			return Station{}, fmt.Errorf("%w: slug %q already exists", ErrConflict, st.Slug)
		}
		return Station{}, fmt.Errorf("insert station: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return Station{}, fmt.Errorf("new station id: %w", err)
	}
	st.ID = id
	st.LastOKAt = nil
	return st, nil
}

func (s store) Update(ctx context.Context, id int64, st Station) (Station, error) {
	// last_ok_at is deliberately absent — Update replaces the editable
	// fields and preserves the scraper's staleness column.
	res, err := s.db.ExecContext(ctx, `
		UPDATE stations
		SET slug = ?, name = ?, source_url = ?, source_type = ?, lat = ?, lon = ?, active = ?
		WHERE id = ?`,
		st.Slug, st.Name, st.SourceURL, st.SourceType, st.Lat, st.Lon, st.Active, id,
	)
	if err != nil {
		if isSlugConflict(err) {
			return Station{}, fmt.Errorf("%w: slug %q already exists", ErrConflict, st.Slug)
		}
		return Station{}, fmt.Errorf("update station %d: %w", id, err)
	}

	if n, err := res.RowsAffected(); err != nil {
		return Station{}, fmt.Errorf("update station %d: affected: %w", id, err)
	} else if n == 0 {
		return Station{}, ErrNotFound
	}
	return s.Get(ctx, id)
}
