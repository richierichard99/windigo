# windigo

Self-hosted wind-observation tooling: scrapes local weather-station feeds, retains
wind-focused data in SQLite, serves historic queries over a small read-only API,
and is viewable from a simple client-side TUI. Targets a Raspberry Pi Zero 2 W,
but developed and inspectable entirely on a local machine.

**Status: early.** Decision records in [`tdrs/`](tdrs/), the database
connection/migration package in [`internal/db/`](internal/db/), the API server
(health probes so far) in [`cmd/api/`](cmd/api/), and dev tooling exist;
scraper and TUI do not yet.

## Prerequisites

| Tool | Why | Install |
|---|---|---|
| [Task](https://taskfile.dev) | orchestrates every dev operation | `brew install go-task` |
| `sqlite3` | DB inspection (`task db`; ships with macOS) | — |
| [Go](https://go.dev) 1.26+ | the db package, migrations, and the API (scraper later) | `brew install go` |
| [golangci-lint](https://golangci-lint.run) | `task lint` / `task fmt` | `task tools` (pins v2.15.0) |

## Quickstart

```sh
task test         # run the Go tests
task bootstrap    # fresh data/dev.db, built by running the embedded migrations (WAL via the shared DSN)
task migrate      # apply pending migrations to the dev DB in place
task api          # run the API server on :8080 (migrates at open; Ctrl-C for graceful shutdown)
task tools        # install the pinned linter (golangci-lint v2.15.0; never touches go.mod)
task lint         # golangci-lint (standard linter set + gofmt/goimports in verify mode)
task fmt          # auto-fix Go formatting (gofmt + goimports)
task db           # open a sqlite3 shell on the dev DB
task clean        # wipe the dev DB
```

Check the server once it is up:

```sh
curl -i localhost:8080/v1/health/live   # expect: HTTP/1.1 204 No Content, empty body
curl -i localhost:8080/v1/health/ready  # expect: HTTP/1.1 200, {"db":{"status":"ok","required":true}}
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
cmd/api/        API composition root: flags → open → migrate → routes →
                http.Server with graceful shutdown; migration at open makes it
                the prod migrator
internal/httputil/  the only shared HTTP code: JSON encoding, bounded request
                    decoding, the {"error": "..."} envelope
internal/health/    health route group owning its own routes: liveness
                    (GET /v1/health/live → 204, no body) and readiness
                    (GET /v1/health/ready → 200 alive/503 required dep down,
                    body names each dependency's status)
cmd/migrate/    dev Taskfile migrator; the API also migrates at open
bin/            generated: linux/arm64 crossbuild output (git-ignored, tdrs/04)
data/           generated: dev.db + WAL/SHM companions (git-ignored)
```

## Raspberry Pi deploy (smoke test)

`task crossbuild` + `task pi-copy` exist ahead of the scraper/API to smoke-test
the shared migration path on the Zero 2 W ([tdrs/04](tdrs/04_pi_deploy.md)). The
artifact is a statically linked linux/arm64 Go binary; `pi-copy` is a copy, not
a deploy — no restarts, no stagger ([tdrs/03 §3](tdrs/03_migrations.md)).

### What the Pi needs

The on-device layout is one directory per user, no `sudo` required beyond apt:

```
~/windigo/bin/       migrate, api (later: scraper)
~/windigo/data/      windigo.db + WAL/SHM companions
```

| Requirement | Why | Install / check |
|---|---|---|
| 64-bit Raspberry Pi OS | `GOARCH=arm64` binaries fail to exec on a 32-bit image — `exec format error`, not something subtle | `uname -m` must print `aarch64`; check on first run |
| nothing for the binaries | `modernc.org/sqlite` compiles the SQLite engine into the binary (CGO off); the only runtime dep is the glibc the 64-bit OS already ships | — |
| `sqlite3` CLI (optional, expected) | on-device DB inspection; without it a smoke test is only verifiable through Go code | `sudo apt install sqlite3` |

Note the device DB file is named `windigo.db`, never `dev.db` — prod re-creates
nothing, and the name should not advertise a destructive-rebuild path.

### SSH setup

`pi-copy` addresses the Pi through `PI_HOST`, which should be an ssh-config
alias, not `user@ip` — the IP changes with DHCP, the alias doesn't. The
Taskfile reads it from a git-ignored `.env` file via its `dotenv` directive:

```sh
echo 'PI_HOST=zero2home' > .env
```

Generate a key if needed, put the Pi in `~/.ssh/config`, install the key, and
confirm the 64-bit OS:

```sh
ssh-keygen -t ed25519          # skip if you already have a key
ssh-copy-id zero2home          # asks for the Pi's password once
ssh zero2home 'uname -m'       # expect: aarch64
```

```ssh-config
# ~/.ssh/config
Host zero2home
    HostName 192.168.1.x       # current DHCP address; the alias absorbs future changes
    User pi
```

### Commands

```sh
task crossbuild    # statically linked linux/arm64 binaries into bin/
task pi-copy       # scp bin/* to $PI_HOST:~/windigo/bin/ (PI_HOST from .env)
```

### Smoke test

On the device always pass `-db data/windigo.db` when running `migrate` — the
binary's default is the dev path `data/dev.db`, and a device DB named `dev.db`
is exactly what tdrs/04 forbids. Nothing on the device uses the default, so
that mistake fails only the first time you check the file name.

```sh
task crossbuild && task pi-copy
ssh "$PI_HOST" 'cd ~/windigo && ./bin/migrate -db data/windigo.db'
ssh "$PI_HOST" 'cd ~/windigo && sqlite3 data/windigo.db ".schema" && \
  sqlite3 data/windigo.db "PRAGMA journal_mode" && \
  sqlite3 data/windigo.db "SELECT * FROM goose_db_version"'
```

Assert: `stations` exists, `observations` deliberately absent, `journal_mode` →
`wal`, goose's version table at 1. Between runs, reset honestly — the data dir
may outlive the smoke test with forgotten state; never assume it started
absent:

```sh
ssh "$PI_HOST" 'rm -f ~/windigo/data/windigo.db{,-wal,-shm}'
```

## Further reading

- [tdrs/01_architecture.md](tdrs/01_architecture.md) — component choices, capacity
  math, the schema, operating risks (SD card endurance, bot protection, feed staleness)
- [tdrs/02_local_dev.md](tdrs/02_local_dev.md) — why everything runs locally (no
  Docker in the daily loop) and how Task replaces the compose-file guarantee
- [tdrs/03_migrations.md](tdrs/03_migrations.md) — goose at API startup, one
  migrator, additive-only prod schema, the deploy stagger
- [tdrs/04_pi_deploy.md](tdrs/04_pi_deploy.md) — crossbuild + pi-copy, the
  on-device layout, what the Pi needs installed

Remaining `task` targets (`dev`, `mock`, `seed`) will be added here as the
corresponding code appears.
