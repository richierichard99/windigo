-- The observations table, verbatim (composite PK (station_id, epoch),
-- multi-station from day one). Stations arrived in 0001; observations
-- gets its own numbered migration — no "init" migration, one annotated
-- file per change.

-- +goose Up
CREATE TABLE observations (
  station_id INTEGER NOT NULL REFERENCES stations(id),
  epoch INTEGER NOT NULL,
  wind_dir REAL, wind_speed REAL, wind_gust REAL,
  temp REAL, pressure REAL, humidity REAL, precip REAL,
  raw TEXT,                  -- full payload, optional, aids future fields
  PRIMARY KEY (station_id, epoch)
);

-- +goose Down
-- A plain drop is the one thing SQLite can honestly reverse.
DROP TABLE observations;
