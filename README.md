# windigo

Self-hosted wind-observation tooling: scrapes local weather-station feeds, retains
wind-focused data in SQLite, serves historic queries over a small read-only API,
and is viewable from a simple client-side TUI. Targets a Raspberry Pi Zero 2 W,
but developed and inspectable entirely on a local machine.

**Status: pre-code.** Only the scaffolding (schema, dev tooling, this README) and
the decision records in [`tdrs/`](tdrs/) exist so far.

## Prerequisites

| Tool | Why | Install |
|---|---|---|
| [Task](https://taskfile.dev) | orchestrates every dev operation | `brew install go-task` |
| `sqlite3` | schema application + DB inspection (ships with macOS) | — |
| Go (1.23+) | needed once the scraper/API code lands | `brew install go` |

## Quickstart

```sh
task bootstrap   # fresh data/dev.db, built from db/schema.sql, WAL mode
task db          # open a sqlite3 shell on the dev DB
task clean       # wipe the dev DB
```

`bootstrap` is destructively idempotent — running it again always rebuilds the
database from `db/schema.sql`. Nothing under `data/` is ever committed; the DB is
recreatable from nothing at any time.

## Layout

```
tdrs/    decision records (architecture, local dev stack)
db/      schema.sql — applied by `task bootstrap`, later by migration tooling
data/    generated: dev.db + WAL/SHM companions (git-ignored)
```

## Further reading

- [tdrs/01_architecture.md](tdrs/01_architecture.md) — component choices, capacity
  math, the schema, operating risks (SD card endurance, bot protection, feed staleness)
- [tdrs/02_local_dev.md](tdrs/02_local_dev.md) — why everything runs locally (no
  Docker in the daily loop) and how Task replaces the compose-file guarantee

Scrape/API/TUI `task` targets (`dev`, `test`, `mock`, `seed`, `crossbuild`) will be
added here as the corresponding code appears.
