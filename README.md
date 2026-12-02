# windigo

Self-hosted wind-observation tooling: scrapes local weather-station feeds, retains
wind-focused data in SQLite, serves historic queries over a small read-only API,
and is viewable from a simple client-side TUI. Targets a Raspberry Pi Zero 2 W,
but developed and inspectable entirely on a local machine.

**Status: early.** Decision records in [`tdrs/`](tdrs/), the database
connection/migration package in [`internal/db/`](internal/db/), the API server
(health probes, the stations routes, and the observations append/query
routes so far) in [`cmd/api/`](cmd/api/), and the scraper in
[`cmd/scraper/`](cmd/scraper/) exist; the TUI does not yet.

## Prerequisites

| Tool | Why | Install |
|---|---|---|
| [Task](https://taskfile.dev) | orchestrates every dev operation | `brew install go-task` |
| `sqlite3` | DB inspection (`task db`; ships with macOS) | — |
| [Go](https://go.dev) 1.26+ | the db package, migrations, the API, and the scraper | `brew install go` |
| [golangci-lint](https://golangci-lint.run) | `task lint` / `task fmt` | `task tools` (pins v2.15.0) |

## Quickstart

```sh
task test         # run the Go tests
task bootstrap    # fresh data/dev.db, built by running the embedded migrations (WAL via the shared DSN)
task migrate      # apply pending migrations to the dev DB in place
task api          # run the API server on :8080 (migrates at open; Ctrl-C for graceful shutdown)
task scraper      # run the scraper against the api on :8080 (needs `task api` in another terminal)
task dev          # api + scraper together, one terminal — Ctrl-C tears both down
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

The scraper reads its station list from the api — the stations table is its only
configuration, and it never creates stations itself. A fresh database polls
nothing, silently: the first station is a one-time human setup (slug, name, and
coordinates are human knowledge):

```sh
curl -X POST localhost:8080/v1/stations -d '{
  "slug": "rcm",
  "name": "real club mediterraneo",
  "source_url": "https://realclubmediterraneo.com/wp-json/weather-station/v1/current",
  "source_type": "wp_weather_station",
  "lat": 36.707707, "lon": -4.413221
}'
```

The next cycle picks it up — no restart, no rebuild. Standing a station down is
a `PUT` flipping `active`; a station that has never delivered keeps
`last_ok_at` NULL, which names itself in `GET /v1/stations`.

A second source type joins the same way — e.g. the portus network's
minute-cadence Málaga station, whose adapter posts `["WIND"]` to the row's url
and converts its m/s onto the wind columns' km/h:

```sh
curl -X POST localhost:8080/v1/stations -d '{
  "slug": "portus_4505",
  "name": "málaga dique levante sur",
  "source_url": "https://portus.puertos.es/portussvr/api/lastData/station/4505?locale=es",
  "source_type": "portus",
  "lat": 36.698942, "lon": -4.4147306
}'
```

## Layout

```
tdrs/           decision records (architecture, local dev stack, migrations)
docs/           research notes (feed survey: candidates, endpoints, evidence)
internal/db/     shared SQLite connection contract: DSN pragmas + Migrate(), one
                 package for every process that touches the DB
internal/db/
  migrations/    numbered .sql migrations applied by goose at service open
cmd/api/        API composition root: flags → open → migrate → routes →
                http.Server with graceful shutdown; migration at open makes it
                the prod migrator
cmd/scraper/    scraper composition root: flags (-api, -interval) → clients →
                adapter registry → engine loop; the stations table is its only
                configuration
internal/scrape/    the poll engine: Source + Poster interfaces, per-station
                    state (epoch gate, back-off, pending buffer), and the API
                    client; network-free by construction, tested on fakes
internal/wpstation/ the wp_weather_station adapter: the weather-station
                    plugin's /current payload → canonical observations, feed
                    element bytes preserved into raw; recorded fixtures
internal/portus/    the portus adapter: puertos del estado's lastData answer
                    (POST, ["WIND"]) → canonical observations, m/s converted
                    onto the wind columns' km/h; recorded fixtures
internal/httputil/  the only shared HTTP code: JSON encoding, bounded request
                    decoding, the {"error": "..."} envelope
internal/health/    health route group owning its own routes: liveness
                    (GET /v1/health/live → 204, no body) and readiness
                    (GET /v1/health/ready → 200 alive/503 required dep down,
                    body names each dependency's status)
internal/stations/  stations route group: module-owned Store interface +
                    handlers (list/create/get/edit) + the sqlite store;
                    handlers never touch *sql.DB
internal/observations/  observations route group: module-owned Store
                    (Create folds a same-key re-post under the composite PK;
                    Query is the epoch-windowed read) + handlers + the sqlite
                    store; history is append-only, no edit/delete routes
cmd/migrate/    dev Taskfile migrator; the API also migrates at open
deploy/systemd/ systemd user units (windigo-api.service, windigo-scraper.service),
                installed onto the device by `task pi:install`
bin/            generated: linux/arm64 crossbuild output (git-ignored, tdrs/04)
data/           generated: dev.db + WAL/SHM companions (git-ignored)
```

## Raspberry Pi deploy

`task crossbuild` + `task pi:copy` exist ahead of the scraper/API to prove the
shared migration path works on the Zero 2 W ([tdrs/04](tdrs/04_pi_deploy.md)). The
artifact is a statically linked linux/arm64 Go binary; `pi:copy` is a copy, not
a deploy — no restarts, no stagger ([tdrs/03 §3](tdrs/03_migrations.md)).
Supervision, boot persistence, and the one-command deploy (`task pi:deploy`)
are systemd user units ([tdrs/06](tdrs/06_pi_systemd.md)).

### What the Pi needs

The on-device layout is one directory per user, no `sudo` required beyond apt:

```
~/windigo/bin/       migrate, api, scraper
~/windigo/data/      windigo.db + WAL/SHM companions
```

| Requirement | Why | Install / check |
|---|---|---|
| 64-bit Raspberry Pi OS | `GOARCH=arm64` binaries fail to exec on a 32-bit image — `exec format error`, not something subtle | `uname -m` must print `aarch64`; check on first run |
| nothing for the binaries | `modernc.org/sqlite` compiles the SQLite engine into the binary (CGO off); the only runtime dep is the glibc the 64-bit OS already ships | — |
| `sqlite3` CLI (optional, expected) | manual on-device DB inspection; without it the DB is only inspectable through Go code | `sudo apt install sqlite3` |

Note the device DB file is named `windigo.db`, never `dev.db` — prod re-creates
nothing, and the name should not advertise a destructive-rebuild path.

### SSH setup

`pi:copy` addresses the Pi through `PI_HOST`, which should be an ssh-config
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
    HostName zero2home.local   # mDNS name: stable across DHCP changes, so the alias is doubly safe
    User pi
```

(The Pi broadcasts its `zero2home.local` mDNS name on the LAN; if it doesn't
resolve, `sudo apt install avahi-daemon` on the Pi makes sure it does.)

### Commands

```sh
task crossbuild    # statically linked linux/arm64 binaries into bin/
task pi:copy       # scp bin/* to $PI_HOST:~/windigo/bin/ (PI_HOST from .env)
```

### systemd (user units)

Each long-running binary gets one systemd *user* unit, checked into
`deploy/systemd/` ([tdrs/06](tdrs/06_pi_systemd.md)). User units keep the
no-sudo layout intact: unit files are user files, `systemctl --user restart`
needs no sudo. The one-time cost is the linger grant — sudo once, at install,
same class as `apt install sqlite3` — which is also what makes the user manager
(and therefore the unit) start at boot.

```sh
task pi:install    # one-time: copy units to ~/.config/systemd/user/, enable
                   # --now both (windigo-api, windigo-scraper), sudo
                   # loginctl enable-linger; also the path for updating
                   # changed unit files (reload, but no restart)
task pi:deploy     # every deploy: crossbuild + pi:copy + restart api, then
                   # restart scraper, in that order
```

`pi:install`'s linger line runs `ssh -t` so the sudo password prompt reaches
your terminal — without a tty, sudo can't read the password and the command
fails. Idempotent, so a failed run just re-runs.

`pi:deploy` reads top-to-bottom in deploy order — the stagger is the command
list, not unit machinery. It does not migrate: the API migrates at open, and
the restart is what triggers it. A migration failure exits nonzero and systemd
retries after 10s until fixed — loud in the journal, safe by construction.

Reading the service's logs (the `_SYSTEMD_USER_UNIT=` filter reads the unit's
lines straight from the system journal — the shape that works over plain ssh
on the Pi's systemd, where `--user` looks for per-user journal files that
this setup never creates):

```sh
ssh "$PI_HOST" 'journalctl _SYSTEMD_USER_UNIT=windigo-api.service -f'      # tail: follow live
ssh "$PI_HOST" 'journalctl _SYSTEMD_USER_UNIT=windigo-api.service -n 50'   # last 50 lines
ssh "$PI_HOST" 'systemctl --user status windigo-api'                       # state + last lines
ssh "$PI_HOST" 'journalctl _SYSTEMD_USER_UNIT=windigo-scraper.service -f'  # scraper: fresh appends, back-off lines
```

The follow/last-n shapes are wrapped as task targets, so the typing lives in
the Taskfile:

```sh
task logs:api             # follow the api's journal lines live (Ctrl-C to stop)
task logs:api LIMIT=50    # last 50 lines instead of following
task logs:scraper         # follow the scraper: fresh appends, back-off lines
task logs:scraper LIMIT=50
```

(Both read `PI_HOST` from `.env` like the other `pi:*` targets, and fail with
the same hint when it is unset. No LIMIT means `-f`: a live tail.)

Check linger survived (the unit works right after install but silently misses
boot if linger is forgotten):

```sh
ssh "$PI_HOST" 'loginctl show-user "$USER" -p Linger'   # expect: Linger=yes
```

### Health checks from your machine

The API binds `:8080` on all interfaces (the `-addr` default), so the probes
are reachable from the LAN without ssh. Curl whatever `HostName` your
`PI_HOST` ssh alias maps to — with the zero2home setup that is an mDNS name,
which is already stable across DHCP address changes, so it works as-is:

```sh
curl -i http://zero2home.local:8080/v1/health/live   # expect: HTTP/1.1 204 No Content
curl -i http://zero2home.local:8080/v1/health/ready  # expect: 200, {"db":{"status":"ok","required":true}}
```

(The alias and its HostName live in `~/.ssh/config`, not `.env` — `.env`'s
`PI_HOST` is read by Task only, so don't reach for it in a plain shell. If
your alias ever maps to a raw IP instead, curl that; it changes with DHCP.)
The same bodies the local-dev probes return (`localhost:8080` in the
quickstart) — the only difference is the Pi's address on the LAN.

## Further reading

- [tdrs/01_architecture.md](tdrs/01_architecture.md) — component choices, capacity
  math, the schema, operating risks (SD card endurance, bot protection, feed staleness)
- [tdrs/02_local_dev.md](tdrs/02_local_dev.md) — why everything runs locally (no
  Docker in the daily loop) and how Task replaces the compose-file guarantee
- [tdrs/03_migrations.md](tdrs/03_migrations.md) — goose at API startup, one
  migrator, additive-only prod schema, the deploy stagger
- [tdrs/04_pi_deploy.md](tdrs/04_pi_deploy.md) — crossbuild + pi:copy, the
  on-device layout, what the Pi needs installed
- [tdrs/06_pi_systemd.md](tdrs/06_pi_systemd.md) — systemd user units + linger,
  `pi:install`/`pi:deploy`, journald logs
- [tdrs/07_scraper.md](tdrs/07_scraper.md) — the scraper: cadence and jitter,
  the epoch gate, per-station back-off and isolation, the pending buffer
- [docs/candidate_feeds.md](docs/candidate_feeds.md) — survey of additional
  scrapeable feeds near Málaga/Gibraltar (meteo365, Portus, METAR, AEMET),
  endpoints verified 2026-11-29; input for the first additional-adapter TDR

Remaining `task` targets (`mock`, `seed`) will be added here as the
corresponding code appears.
