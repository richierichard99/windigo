# windigo

Self-hosted wind-observation tooling: scrapes local weather-station feeds, retains
wind-focused data in SQLite, serves historic queries over a small read-only API,
and is viewable from a simple client-side TUI. Targets a Raspberry Pi Zero 2 W,
but developed and inspectable entirely on a local machine.

**Status: pre-code.** Decision records in [`tdrs/`](tdrs/), the database
connection/migration package in [`internal/db/`](internal/db/), and dev tooling exist; scraper, API
and TUI do not yet.

## Prerequisites

| Tool | Why | Install |
|---|---|---|
| [Task](https://taskfile.dev) | orchestrates every dev operation | `brew install go-task` |
| `sqlite3` | DB inspection (`task db`; ships with macOS) | — |
| [Go](https://go.dev) 1.26+ | the db package, migrations, and later the scraper/API | `brew install go` |
| [golangci-lint](https://golangci-lint.run) | `task lint` / `task fmt` | `task tools` (pins v2.15.0) |

## Quickstart

```sh
go test ./...     # run the Go tests
task bootstrap    # fresh data/dev.db, built by running the embedded migrations (WAL via the shared DSN)
task migrate      # apply pending migrations to the dev DB in place
task tools        # install the pinned linter (golangci-lint v2.15.0; never touches go.mod)
task lint         # golangci-lint (standard linter set + gofmt/goimports in verify mode)
task fmt          # auto-fix Go formatting (gofmt + goimports)
task db           # open a sqlite3 shell on the dev DB
task clean        # wipe the dev DB
```

`bootstrap` is destructively idempotent — running it again always rebuilds the
database from `db/migrations`. `migrate` leaves the dev DB alone and only applies
pending migrations. Nothing under `data/` is ever committed; the DB is
recreatable from nothing at any time.

## Layout

```
tdrs/           decision records (architecture, local dev stack, migrations)
internal/db/     shared SQLite connection contract: DSN pragmas + Migrate(), one
                 package for every process that touches the DB
internal/db/
  migrations/    numbered .sql migrations applied by goose at service open
cmd/migrate/    stand-in migrator for the Taskfile until the API exists
data/           generated: dev.db + WAL/SHM companions (git-ignored)
```

## Further reading

- [tdrs/01_architecture.md](tdrs/01_architecture.md) — component choices, capacity
  math, the schema, operating risks (SD card endurance, bot protection, feed staleness)
- [tdrs/02_local_dev.md](tdrs/02_local_dev.md) — why everything runs locally (no
  Docker in the daily loop) and how Task replaces the compose-file guarantee

Scrape/API/TUI `task` targets (`dev`, `test`, `mock`, `seed`, `crossbuild`) will be
added here as the corresponding code appears.
