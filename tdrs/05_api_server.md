# Wind Tool — API Server

*Internal notes: the HTTP server — stdlib-only serving, the versioned route
surface, the stations/observations module split, and where the database
abstraction sits so handlers and SQL never meet directly.*
*Date: 2026-11-08*

---

## 1. Decision

**One API binary (`cmd/api`) on the standard library — `net/http` and the
Go 1.22+ `ServeMux` — serving a versioned `/v1` prefix with three route
groups: stations, observations, health. Each group is owned by a module
under `internal/` that exposes its routes and declares its own storage
interface; the SQLite implementations live behind those interfaces and no
handler touches `*sql.DB` directly.**

- **No framework, no API spec.** The route table below is the contract;
  every consumer is an in-house program the same author writes (TUI,
  scraper).
- **The API owns the database; the scraper is its HTTP client.** Amends
  tdrs/01 §2's "read-only": the scraper posts observations and never opens
  sqlite — one writer, fewer WAL-lockers, scraper config slims to the API's
  URL.
- **History is append-only.** No PUT/DELETE observation routes — the POST
  and its retry semantics are the whole write surface (§4).
- **Versioning is a URL path prefix.** A version bump handles stale
  client/fresh server mix; no negotiation machinery.
- **Liveness checks nothing — not even the DB.** A dependency blip must not
  make a healthy process look dead; only `ready` talks to dependencies.

Route surface (patterns as ServeMux takes them):

| Pattern | Purpose | Notes |
|---|---|---|
| `GET /v1/stations` | list stations | active + inactive, `active` flag tells |
| `POST /v1/stations` | add a station | `201`, echoes the created row |
| `GET /v1/stations/{id}` | one station | `404` when absent |
| `PUT /v1/stations/{id}` | edit a station | full replace (§4) |
| `POST /v1/observations` | append one observation | scraper's write path — `201`, idempotent under retry (§4) |
| `GET /v1/observations` | filtered query | params in §4 — no list-all, no edit/delete |
| `GET /v1/health/live` | liveness | checks nothing |
| `GET /v1/health/ready` | readiness | pings the wired dependencies; `503` iff a required one is down (§4 payload) |

One self-contained module per group; `cmd/api` is a thin composition root:

```
cmd/api/               flags (-db, -addr), open db, migrate, mount, serve
internal/stations/     handlers + Station + Store interface + sqlite store
internal/observations/ handlers + Observation + Store interface ( Create, Query ) + sqlite store
internal/health/       live/ready handlers + Pinger interface ( PingContext(ctx) error )
internal/httputil/     the only shared HTTP code: WriteJSON / DecodeJSON / WriteError (~30 lines)
internal/db/           unchanged: shared DSN + Migrate (tdrs/03)
```

- **Interfaces are declared where consumed** (`stations.Store`,
  `observations.Store`, `health.Pinger`) and satisfied structurally by the
  sqlite stores in the same package — `health.Pinger` needs no wrapper,
  `*sql.DB` already fits. Wiring `internal/db.Open` into the three modules
  is the only place router logic and the database meet.
- **Health: `live` wires zero pingers; `ready` wires the DB.** Each ping is
  bounded by its own 2s deadline — independent timeouts, not a shared
  budget. The interface's method is `PingContext` so `*sql.DB` fits
  structurally, no adapter. Failures land in §4's per-dependency payload;
  `503` exactly when a *required* dependency is down — an optional one
  down (scraper staleness later) is degraded but still `200`.
  More dependencies are one wiring line each.
- **`cmd/api` takes over the prod migrator role** (tdrs/03 §1): migrate at
  open, before bind; failure exits nonzero. `cmd/migrate` stays as the
  Taskfile's bootstrap/migrate runner.
- **Server hygiene:** `http.Server` with `ReadHeaderTimeout`, graceful
  `Shutdown` on signal — a Pi restart drains, doesn't kill.

---

## 2. Options considered

| | stdlib ServeMux (1.22+) | chi | echo/gin |
|---|---|---|---|
| Method + path patterns, 405s | **built-in** | yes | yes |
| New deps in the Pi binary | **zero** | small | large |

**Stdlib wins** — everything needed (method matching, `{id}` wildcards,
405s) arrived in Go 1.22's `ServeMux`; frameworks earn their cost at
hundreds of routes and middleware stacks, not eight.

| | A: interface per module | B: one shared repository | C: concrete *sql.DB |
|---|---|---|---|
| db-less handler tests | **fakes per module** | one interface must fit both shapes | none |

**A wins** — stations CRUD and observations append+query are different
shapes; unifying them designs a vocabulary neither needs, and handler tests
shouldn't stand up a database. Consumer-side interfaces are plain Go idiom.

No OpenAPI while every consumer is in-house. If an outside consumer ever
appears, the spec gets written *from* the working handlers — reverse of the
usual order, and cheaper.

---

## 3. Why the module split

- **The shape asymmetry is the design** — stations are a small editable
  config table (four routes, full-object updates); observations are a
  growing append-only time series (one append, one filtered query, never
  listed whole, never edited). One combined package would blur them.
- **Observation reads are windowed, never list-all** — the TUI always wants
  recent N or a date range; a full list helps nobody and scales badly.
- **Health is a module, not a special case in main** — same rule as the
  others: routes plus one tiny interface, tested with fake pingers, grows
  without touching main.
- **`internal/db` stays connection-shaped** (tdrs/03): shared DSN + Migrate,
  not a data-access layer — module stores own their SQL. With the scraper
  posting over HTTP, prod has exactly one DB opener, so sqlite contention
  stops being a design input at all.

---

## 4. Design notes

- **JSON:** `encoding/json`, lowercase snake_case keys mirroring schema
  columns (`wind_speed`), **epoch seconds everywhere** — the schema stores
  epochs; no RFC3339 ambiguity.
- **Errors:** `{"error": "message"}`; `400` malformed body/params, `404`
  missing id, `405` from ServeMux, `500` otherwise (logged in full, returned
  without internals). `ready` diverges: no apology envelope — each
  dependency gets one entry keyed by its name, carrying the wiring's
  criticality and the ping error verbatim, because a health payload
  diagnoses, it doesn't apologize:

  ```jsonc
  { "db": { "status": "ok" | "unavailable", "required": true|false, "error"?: "..." } }
  ```

  `503` iff any `required: true` entry is `unavailable`; an optional dep
  down (future scraper staleness) stays `200` — degraded, not dead — with
  the failure visible in the body for whoever is watching. `required`
  reflects the wiring, not the request, so a consumer never guesses which
  failure means what.
- **Sentinels:** each module exports `ErrNotFound` (`errors.Is` in the
  handler → 404), so stores have no status knowledge. Validation is the
  handler's `400`, not the store's.
- **Station edit is full-replace `PUT`:** a missing field means "clear it",
  not "keep it". Slug uniqueness is the schema's `UNIQUE`; a conflicting
  POST → `400` with the constraint message wrapped. `{id}` is the integer
  PK — slugs travel in bodies, not URLs.
- **`POST /v1/observations` mirrors the schema columns** — `station_id`,
  `epoch` (unix seconds), measured fields, optional `raw`. `201` echoes the
  stored row; malformed body, missing station_id/epoch, or a FK-violating
  `station_id` → `400` with a real message (handler-side check, not raw
  `constraint failed`). A retry after a lost ack re-posts the same
  `(station_id, epoch)` and is folded by the composite PK into `200` with
  the existing row — at-least-once delivery collapses to effectively-once.
- **Query params** on `GET /v1/observations`:

  | Param | Meaning | Default |
  |---|---|---|
  | `station_id` | one station only | all |
  | `since` / `until` | epoch-second window, inclusive/exclusive | unbounded |
  | `limit` | max rows | 1000, server-capped at 10000 |
  | `order` | `asc` or `desc` | `desc` |

  Rows are ordered date-first on `(epoch, station_id)`; `desc` (the
  default) is newest first, `order=asc` flips it. Paging stays
  window-as-cursor: ascending pages forward with `since = last_epoch + 1`;
  descending pages backward with `until =` the oldest epoch in the page
  (already exclusive, no adjustment). No offset, no cursor tokens.
- **Wiring order:** flags → `internal/db.Open` → `Migrate` → stores +
  pingers → handlers → `http.Server` → `ListenAndServe`/`Shutdown`.
  Everything before bind is fail-fast per tdrs/03.
- **Testing:** handler tests against fake stores via `httptest`; sqlite
  stores against a temp-DB `internal/db.Open`; health with fake pingers.
  One wiring test covers all eight routes end-to-end on real sqlite,
  POST-and-retry included, so registration mistakes can't hide behind fakes.

---

## 5. Deliberately deferred

- `DELETE /v1/stations/{id}` — deleting implies an observations policy
  (cascade? orphan?); `active` covers "stop and hide" meanwhile.
- `PATCH` — if partial updates earn their complexity.
- `/v1/observations/latest` — expressible as `limit=1` (newest-first by
  default) for now.
- Offset/cursor pagination beyond the epoch window — the window is the
  cursor until non-station-keyed queries appear.
- Auth, TLS, request-logging middleware — LAN-only mode per tdrs/01 §6.
- OpenAPI spec (§2); Taskfile `api`/`dev` targets and README entries — land
  with the implementation commit.

---

## 6. Known risks

1. **Route drift** — handler patterns, store methods, and §1's table losing
   sync. Mitigated by tests asserting every registered pattern; the table
   changes only via TDR edits, where the diff is visible.
2. **Epoch-second misread** (`?since=` as ms or RFC3339) yields empty
   results silently. §4's seconds-everywhere rule plus a TUI sharing it is
   the defence.
3. **Unbounded queries** — the server-capped `limit` is the only guard
   against a forgotten `since`; the cap is part of the tested surface.
4. **`PUT` clears fields** — a partial body deletes data by design, the one
   route whose failure mode is data destruction. Documented, one consumer
   who wrote the rule; blast radius is station config, never history.
5. **Scraper retry with a fresh epoch** duplicates undetectably — the PK
   folds a true re-post only. "One epoch per reading, stamped when the POST
   lands" is the scraper-side rule to hold; recorded so the idempotency
   claim isn't oversold.

*Absent from this list: performance, auth, framework CVEs — LAN-only, eight
routes, zero deps.*

---

*"Update 2026-11-08: amends tdrs/01 §2's 'read-only' API — the API is now the
only process allowed to touch the database: the scraper posts observations
(`POST /v1/observations`) and never opens sqlite. Activates tdrs/03 §1's
'one migrator: the API' as `cmd/api`; `cmd/migrate` remains the Taskfile's
runner for bootstrap/migrate."*

*Update 2026-11-08: `GET /v1/health/ready` lands with the Pinger wiring.
The payload becomes per-dependency objects — `{"<name>": {"status":
"ok"|"unavailable", "required": bool, "error"?: string}}`, keyed by dep
name (`encoding/json` sorts map keys, so it is stable across polls) —
replacing the flat `503 {"db": "..."}` sketch years of drafting left in
§1/§4, and the code is `503` exactly when a *required* dep is down; an
optional dep down stays `200` (degraded). `Pinger`'s method is
`PingContext(ctx) error` — `*sql.DB` fits structurally, which `Ping(ctx)`
never would have.*

*"Update 2026-11-28: §4's 'handler-side check' for a FK-violating
`station_id` is now engine-enforced — the shared DSN gains
`foreign_keys(1)` when the observations migration lands (tdrs/03's
connection contract). The store translates the engine's failure into the
400 naming the station; the wire contract is unchanged."*

*"Update 2026-11-29: `GET /v1/observations` orders date-first on
`(epoch, station_id)` — newest first by default, `order=asc|desc` to flip
it, anything else a `400` (strict lowercase tokens, like `limit`). A
limited read should answer 'most recent', not 'the first rows ever
recorded', and the old station-grouped ascending order is dropped on
purpose: a direction param that changes column order between values is
two contracts wearing one name. The trade-off is carried knowingly — an
unfiltered desc query can't walk the `(station_id, epoch)` PK index, so it
pays a scan plus a top-N sort whose cost grows with history; the Pi Zero
2 W is where that bites first. Station-scoped queries stay index-served.
Deliberately deferred: an epoch index for unfiltered date-order scans,
per-column sorting, and tie-splitting pagination when two stations share
the page-boundary epoch (pre-existing — the window is the cursor, §5)."*
