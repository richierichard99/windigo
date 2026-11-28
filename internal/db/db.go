// Package db is the shared SQLite connection contract: the DSN pragma set and
// the migration runner live here, in one package, so every process — API,
// scraper, dev migrator — behaves identically against the shared WAL file
// (two copies of the connection code drifting is how process behavior
// silently splits).
//
// Driver is modernc.org/sqlite — pure Go, no CGO — keeping crossbuild
// a plain `GOOS=linux GOARCH=arm64 go build` with fully static binaries
// for the Pi.
package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver
)

// migrations are the numbered .sql files applied by Migrate. The API will
// embed this same package and run Migrate at open; until that exists,
// cmd/migrate stands in for it so dev and the API share one code path.
// Up and Down live in one file, coupled by goose annotations (see 0001's
// header note).
//
//go:embed migrations/*.sql
var migrations embed.FS

// dsn appends the shared connection contract to a plain file path:
//
//   - busy_timeout(5000): two processes share the WAL file, so lock waits
//     must be configured, not assumed.
//   - journal_mode(WAL): applied here rather than via a follow-up
//     `db.Exec("PRAGMA ...")` because journal_mode cannot be issued inside
//     a transaction and goose wraps each migration in one; the DSN is
//     applied at connection open, before any transaction.
//     WAL is persistent — stored in the db header — so one DSN application
//     is enough for the file's lifetime.
//   - foreign_keys(1): the observations table's station reference is
//     enforced by the engine at insert time, not by hand-rolled checks in
//     callers. Per-connection like busy_timeout — not persistent like WAL,
//     which lives in the file header — so it must ride the DSN: every
//     pooled connection this open produces enforces it, none can forget.
func dsn(path string) string {
	return fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)", path)
}

// Open opens a SQLite connection with the shared pragma contract.
func Open(path string) (*sql.DB, error) {
	return sql.Open("sqlite", dsn(path))
}

// Migrate applies pending embedded migrations (goose in library mode,
// UpContext at service open, fail fast on error).
func Migrate(ctx context.Context, d *sql.DB) error {
	goose.SetBaseFS(migrations)
	defer goose.SetBaseFS(nil)

	if err := goose.SetDialect("sqlite3"); err != nil {
		return fmt.Errorf("goose.SetDialect: %w", err)
	}
	if err := goose.UpContext(ctx, d, "migrations"); err != nil {
		return fmt.Errorf("goose.UpContext: %w", err)
	}
	return nil
}
