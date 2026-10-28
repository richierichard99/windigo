# Wind Tool — Local Dev Stack

*Internal notes: decisions taken on how the project is developed on the macOS dev
machine (and any other host), and the reasoning behind them.*
*Date: 2026-10-28*

---

## 1. Decision

**Everything runs locally: scraper and API as `go run`/rebuilt binaries, SQLite as a
plain file on the host, mock station as a Go command. No containers in the daily loop.**

Orchestration is [Task](https://taskfile.dev) (preferred over `make`) — one
`Taskfile.yml` is the single entrypoint to every dev operation, so the reproducibility
a compose file would have provided is covered by task definitions instead.

Docker is *reserved*, not banned: it may appear later as an opt-in profile for
non-prod-shaped extras (e.g. MinIO for the §4 archive exercise). It never hosts the
database.

## 2. Options considered

| | A: full compose | B: all local | C: hybrid (SQLite in container, apps on host) |
|---|---|---|---|
| Prod parity | low | **high** | lowest — different DB semantics |
| Inner-loop speed | slow (rebuild/restart) | **fast** (`go test`, instant rebuild) | slow |
| SQLite WAL behavior | degraded/awkward on macOS bind mounts | **identical to prod** | broken or absent |
| Direct DB inspection (`sqlite3`, DB Browser) | awkward | **direct** | awkward |
| New machinery | 3 Dockerfiles + compose | one Taskfile | rqlite/dqlite/libsql server layer |

## 3. Why B

- **Prod parity is the whole point.** The Pi (tdrs/01 §2, §4) runs bare static Go
  binaries plus a SQLite file. "Host binaries + file DB" is the same thing; WAL locking
  and `-shm` behavior behave exactly as they will in production. Compose would simulate
  an environment we never deploy.
- **SQLite is a library, not a server.** Option C's "DB in Docker, apps on host" forces
  a server layer (rqlite/dqlite/libsql) — dev would then run a *different database from
  prod*, testing the wrong locking, drivers, and failure modes. The remaining variant
  (volume-mount the file into a container) is just B wrapped in virtiofs overhead.
- **The daily loop is data-inspection-heavy** (staleness detection, dedupe on
  `(station_id, epoch)`, weird feed shapes). A DB that is just a file is directly
  inspectable with `sqlite3`/DB Browser with no lock-semantics mismatch.
- **Loop speed.** Go rebuilds are fast; containerizing them only taxes them.

## 4. Reproducibility without Docker

The compose win we give up — "one command, clean state" — is paid back by the Taskfile,
which is also executable documentation of the topology:

```yaml
# sketch — final targets settled in implementation
bootstrap:  # toolchain check, git-ignored dirs, fresh dev.db from migrations
dev:        # scraper + api concurrently; ctrl-c tears down both
seed:       # deterministic synthetic history into dev.db (TUI has data to scroll)
test:       # go test ./... on the host — the fast, honest path
mock:       # canned station feeds: normal, stale-epoch, flatline, 403/Cloudflare
crossbuild: # GOOS=linux GOARCH=arm64 smoke-build before every deploy (see below)
clean:      # wipe dev.db + caches
```

- **One SQLite file on the host** (`git`-ignored), created from migrations — never
  committed, always recreatable via `task bootstrap && task seed`.
- **Several processes, one file is fine**: scraper + API + one-off scripts sharing WAL
  locally is exactly the on-device situation; no artificial isolation needed.
- **Task pins intent, `go.mod` pins the toolchain** (Go `toolchain` directive) — the
  remaining "works on my machine" surface is the minimum worth accepting.

## 5. Known dev/prod divergences (accepted, with mitigations)

| Divergence | Mitigation |
|---|---|
| macOS (APFS, amd64/arm64 host) vs Linux-arm64 on Pi | `task crossbuild` (`GOOS=linux GOARCH=arm64`) as a deploy-gate smoke test; Zero 2 W is 64-bit |
| No systemd unit supervision during dev | `task dev` multiplexes the two processes; unit files deferred to implementation (tdrs/01 §6) |
| Real feed ≠ mock | `task mock` replays recorded payloads plus the failure modes of §3 (403, frozen epoch, flatline); `httptest` shares fixture code with scraper tests |

## 6. Deliberately deferred

- **Migration tooling** (goose vs golang-migrate vs hand-rolled SQLite DDL) — schema is
  two tables; the dev DB rebuild path above is the only real requirement..
- **Seed-data strategy details** (recorded vs synthetic volume, months of history).
- **MinIO compose profile** for the archive exercise — only when §4's archive work begins.

