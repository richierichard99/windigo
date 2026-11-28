# Wind Tool — Database Migrations

*Internal notes: decisions taken on the schema migration path — the tool, when it
runs, and what the rest of the codebase is allowed to assume about it.*
*Date: 2026-10-29*

---

## 1. Decision

**Migrations are embedded `.sql` files applied by [goose](https://pressly.github.io/goose/)
as a library, on the API's startup only. The scraper never migrates. The SQLite
driver is `modernc.org/sqlite` — pure Go, no CGO.**

The concrete commitments:

- **Tool: goose (library mode).** Migration files live in `db/migrations/`,
  named `00NN_description.up.sql`, embedded in the API binary via `go:embed`.
  Down files are written only when they're real (plain `DROP`/`DROP INDEX`);
  SQLite can't reverse anything more interesting anyway (see §4).
- **Driver: `modernc.org/sqlite`** (driver name `sqlite`). Zero CGO keeps
  `crossbuild` (`GOOS=linux GOARCH=arm64`) a plain `go build` with no
  cross-toolchain, and binaries stay fully static for the Pi. Connection
  pragmas (`busy_timeout`) are set via DSN at open time — two processes share
  the WAL file, so waits must be configured, not assumed.
- **One migrator: the API.** `goose.UpContext` runs at API open, before the API
  considers itself started. The scraper connects to a schema it assumes is
  current and fails fast (exit nonzero) if it isn't; systemd restarts it.
- **Additive-only schema policy in prod.** Once the Pi holds real history, prod
  migrations only ever add columns/tables/indexes. The dev DB keeps its
  destructive rebuild path. Continues tdrs/01's "recreatable from nothing"
  rule: `task bootstrap` + `seed` always works in dev; prod never re-creates.
- **Fail fast on migration failure.** API open fails → API exits nonzero →
  systemd shows a failed unit in `journalctl`. No serving against an old or
  half-applied schema.
- **Deploy convention: API restarts first, scraper restarts after** — by hand
  (two ssh commands) or a trivial shell script. No unit ordering, no oneshot
  service. The stagger is the ordering mechanism.

---

## 2. Options considered

| | goose (library) | golang-migrate | hand-rolled (`PRAGMA user_version`) |
|---|---|---|---|
| Embedded `.sql` migrations | first-class | yes (`source/iofs`, clunkier wiring) | trivially |
| Pure-Go driver support | yes | yes | yes |
| Down-migration files required | optional | mandatory | n/a |
| Go-code migrations (data backfills) | supported | limited | yes, but own the engine |
| Cost to us | ~zero | ~zero | every edge case, forever |

**Why goose won.** The library API is a plain function on `*sql.DB` — no
database-URL string wiring like golang-migrate. Omitting down files keeps each
migration a single honest `.sql` instead of a fiction (SQLite's `ALTER TABLE`
can't reverse anything beyond a rename or drop; a "down" for a column-type
change is hand-wavy at best). Go-code migrations future-proof the one case
additive-only can't absorb — a data rewrite (e.g. splitting fields out of the
`raw` JSON blob into new columns) can be code, not a SQL contortion.

Hand-rolled was genuinely credible for a two-table schema — `PRAGMA
user_version` exists precisely for this — but "we own the migration engine" is
exactly what bites when month three's change needs transactional, versioned,
crash-safe application against a DB holding un-recreatable history. The
library is cheap; the hand-rolled cost compounds. Not taken up now.

The concurrent-migrator variant (both services run `goose.UpContext` at open)
was considered and rejected: it works, but it re-introduces a real
race — SQLite's write lock serialises the *applies* but not the *version
checks*, so two processes opening a fresh DB simultaneously fail one of them —
plus a retry wrapper and an ordered `After=` story to arbitrate. A single
migrator removes all of that: the API happens to be the service that also
serves the human, so "API up ⇒ schema current" is the invariant worth buying.

---

## 3. Why migration-at-API-start

- **One migrator removes an entire failure class** (races, lock contention on
  cold start, ordering glue between two units).
- **The API is the more important service.** It's what people (and the TUI)
  hit. Letting it assert "restart ⇒ schema current" is the useful checkpoint;
  the scraper's schedule tolerance is already generous.
- **Version skew becomes harmless — additive-only + named columns.** A scraper
  binary lagging one deploy behind sees *extra* columns it doesn't know, which
  is genuinely fine **provided** all scraper SQL names columns explicitly:
  `INSERT INTO observations (station_id, epoch, ...) VALUES (...)`, `SELECT`
  specific columns. The convention this dependency lives on:
  **never bare `INSERT`, never `SELECT *` anywhere touching the DB.**
- **Deploy story stays near-zero.** No extra unit files, no oneshot service, no
  cross-compiled migration CLI. The deploy is: `scp` binaries, restart API
  (it migrates or fails loudly), restart scraper. Could graduate to a
  `task deploy` target or a ssh'd shell script only if the stagger becomes
  ceremony — deliberately deferred (§5).

Also updates the dev flow, keeping the Taskfile the single entrypoint:

```yaml
bootstrap:  # fresh dev.db created by running the embedded migrations (was: schema.sql apply)
migrate:    # run migrations against data/dev.db in place — iterate on schema during dev
```

`db/schema.sql` is superseded by `db/migrations/0001_init.sql` (the tdrs/01 §5
DDL verbatim as the first migration).

---

## 4. Design notes that matter

- **SQLite has transactional DDL.** goose wraps each migration in one
  transaction by default: a power cut mid-migration (the most plausible failure
  on an SD card — tdrs/01 §4/§8) rolls back completely; the DB stays at the
  old version and the next start re-runs the migration. This property, not the
  tool's features, is what makes migration-on-startup safe.
- **The "ALTER TABLE rebuild-the-table dance".** SQLite's `ALTER TABLE` only
  handles rename, add column, drop column. Anything else — change type,
  nullability, or above all anything touching the composite PK
  `(station_id, epoch)` — needs the dance: new table, `INSERT ... SELECT`,
  drop old, rename, recreate indexes/triggers. All in one transaction. With
  additive-only policy this mostly never happens; the PK is exactly what the
  policy *can't* touch, so if a key change ever comes, it's one carefully
  written migration run under a pre-taken backup (see next point).
- **Pre-migration backup.** Before restarting the API with a release that
  contains any new migration, take `VACUUM INTO` to save the DB to a file (or
  the equivalent `.backup` API). Not `cp` — a live WAL file copy is not
  point-in-time correct. At this DB's size (tdrs/01 §4) this is milliseconds.
- **Where the `busy_timeout` lives.** The DSN (`?_pragma=busy_timeout(5000)`,
  etc.) is part of the shared connection contract now; it belongs in one
  package both services use (see §6 risk 2 for where that crumbles if
  duplicated).

---

## 5. Deliberately deferred

- **Deploy script / `task deploy`** — hand stagger until it becomes ceremony.
- **Go-code migration code paths** — goose supports them natively (§2); defer
  until the first data-rewrite migration actually needs them.
- **Schema-version reporting endpoint** — "which migration am I serving" is
  disclosed by whatever the version table says; expose it in the API's health
  endpoint only if it becomes operationally useful.

---

## 6. Known risks (in order of what will bite)

1. **Scraper starting before the API's migration finishes** (fresh boot,
   deploys where the stagger was skipped). Expected impact: one failed scraper
   unit restart cycle; safe by construction, ugly in `journalctl`.
2. **Two copies of the connection code drifting.** The
   `modernc.org/sqlite` DSN pragma set must be shared, not duplicated, or
   process behaviour splits silently (lock waits from a scraper without
   `busy_timeout`, WAL differences, etc.).
3. **`VACUUM INTO` slowing as the DB grows.** At the projected size
   (tdrs/01 §4: under ~100 MB per station-year) this is fine, but it's the one
   pre-migration cost that scales; if it ever becomes slow enough to matter,
   that's the archive exercise's signal — not a reason to skip the backup.
4. **`modernc.org/sqlite` runs slower than cgo drivers.** At this workload
   (~1 write/min, tiny read queries) it's noise on a Zero 2 W; noted for
   completeness, not for reconsideration.

*Notably absent from this list: any deploy machinery, migration tooling
installation on the Pi, schema drift between binaries — designed out (§1).*

---

*"Update 2026-10-29: supersedes the migration deferral in tdrs/02 §6;
modifies the README/db layout note that schema.sql is 'applied by
task bootstrap' — it is now db/migrations/0001_init.sql applied by the
API's embedded goose."*

*"Update (same day): the first migration is `db/migrations/0001_stations.sql`
— the stations table only, `observations` deliberately deferred to its own
numbered migration, so no schema.sql is ever needed. The 'init migration'
framing above is retired: migrations are just numbered changes; seed data
stays out of migrations entirely (it belongs in `task seed`, tdrs/02).
goose v3 couples up and down inside one annotated file
(`-- +goose Up` / `-- +goose Down`), so §1's `00NN_description.up.sql`
naming becomes `00NN_description.sql` — a separate `.up.sql` collides on
the parsed version. The `db/` package now carries the shared DSN contract
(§3/§4), with a temporary `cmd/migrate` stand-in until the API takes over
migration at open."*

*"Update (2026-10-29, later): the `db` package moves under `internal/`
— `windigo/internal/db` — i.e. paths above read `internal/db/migrations/`.
House-style visibility fence only: the compiler restriction makes no
practical difference to this unpublished single-binary module (§2's
compact-layout reasoning stands either way)."*

*"Update 2026-11-28: the shared DSN gains `foreign_keys(1)` — the pragma set
is `busy_timeout(5000)`, `journal_mode(WAL)`, `foreign_keys(1)`. Deferred
when only stations existed (no reference to enforce); the observations
table lands the schema's first real FK (`station_id REFERENCES
stations(id)`), and engine enforcement beats a hand-rolled store-side
check: the constraint is checked at insert time on every connection the
shared DSN opens (per-connection like `busy_timeout`, not persistent like
WAL), so no pooled connection can forget it. Timing is free — no
observations rows exist in dev or prod yet, so there is no orphan sweep to
run; after data exists, enabling would require a `PRAGMA foreign_key_check`
pass first, which is exactly why it lands before the first row. goose is
unaffected (migrations create tables, never insert rows). The store still
owns the message: the engine's `FOREIGN KEY constraint failed` is wrapped
into the module sentinel and surfaces as a 400 naming the station (tdrs/05
§4's rule holds — the check moved into the engine, the translation stayed
in the module). The db.go comment marking the pragma as deliberately
absent retires with this note."*
