-- tdrs/01 §5: the stations table, verbatim (multi-station from day one).
-- observations arrives in its own numbered migration (tdrs/03: migrations
-- are just numbered changes, no "init" migration; seed data belongs to
-- `task seed`, tdrs/02).
--
-- One annotated file per migration:
-- goose v3 couples up and down inside the file, not via separate
-- .up.sql/.down.sql files. Naming delta against tdrs/03 §1.

-- +goose Up
CREATE TABLE stations (
  id INTEGER PRIMARY KEY,
  slug TEXT UNIQUE,          -- 'rcm', 'punta_piedras', ...
  name TEXT,
  source_url TEXT,           -- the /current endpoint to poll
  source_type TEXT,          -- adapter name: 'wp_weather_station', ...
  lat REAL, lon REAL,
  active INTEGER DEFAULT 1,
  last_ok_at INTEGER         -- staleness detection
);

-- +goose Down
-- Real down per tdrs/03 §1: a plain drop is the one thing SQLite can
-- honestly reverse.
DROP TABLE stations;
