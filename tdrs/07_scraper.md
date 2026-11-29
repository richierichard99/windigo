# Wind Tool — The Scraper

*Internal notes: the first feed poller — what it polls, how often, what happens
when the source or the API misbehaves, and how a second station joins with no
restart and no rebuild. Grounded in `scripts/roundtrip.sh` (the proven manual
round-trip) and a two-sample survey of the live feed taken 2026-11-28.*
*Date: 2026-11-28*

---

## 1. Decision

**One Go binary, `cmd/scraper`, that is an HTTP client of the API and nothing
else: each cycle it discovers stations from `GET /v1/stations`, fetches every
active station whose interval is due through a per-`source_type` adapter, and
appends what it finds via `POST /v1/observations`. It never opens sqlite, holds
no durable state, and runs one goroutine. The base interval is 60s with
additive 0–15s jitter on every sleep; a failed cycle backs that station off
exponentially — doubling, capped at 30 minutes — and the first success resets
it to base.**

The concrete commitments:

- **The stations table is the scraper's only configuration.** Every cycle
  re-reads `GET /v1/stations` (loopback, effectively free) and polls what is
  `active` and due. Adding a station is a `POST /v1/stations`; standing one
  down is a `PUT` flipping `active` — both take effect on the next cycle, no
  restart, no rebuild. This *is* the extensibility mechanism: there is no
  scraper-side config file and no per-station flags. The scraper never
  *creates* stations — a station row is human setup (slug, name, coordinates
  are human knowledge), so roundtrip step 1 stays a manual action.
- **Station identity travels one way.** The scraper learns the integer id
  from the station list (roundtrip step 3 folds into step 1) and stamps it
  into each POST body; it never resolves slugs, because it cannot see the DB.
- **One adapter per `source_type`,** registered in a map by the composition
  root; `wp_weather_station` is first, formalizing roundtrip step 2 as a
  function: `winddir` → `wind_dir`, `metric.windSpeed`/`windGust`/`temp`/
  `pressure`/`precipRate` → the measured columns, `humidity` → `humidity`,
  and the feed element's own bytes preserved verbatim into `raw`. The output
  type is `observations.Observ` — the POST body struct reused, so the wire
  contract has exactly one definition in the module. A new source type is
  one file, one registry line, and fixtures; an unknown `source_type` is a
  per-station failure (§4), not a crash.
- **The feed's epoch is the observation's epoch, verbatim — never
  restamped** (tdrs/05 §4/§6.5: only then is the fold's effectively-once
  guarantee true). The scraper never reads a clock.
- **In-memory per-station state only:** last epoch posted, consecutive
  failures, next-due, and a pending buffer of observations the API would not
  take. Restart loses all of it; the first cycle after restart re-posts
  whatever the feed serves and the composite-PK fold absorbs the overlap.
  Correctness lives in the fold plus the epoch gate, never in the scraper's
  memory.
- **Epoch gate before every POST:** only epochs greater than the last posted
  for that station are sent, ascending, pending first. The gate saves local
  round-trips and keeps the journal quiet; the fold remains the actual
  correctness mechanism, which is why restart amnesia is harmless.
- **A bounded pending buffer** covers API blips: a POST that fails
  5xx/network-style goes to a per-station in-memory queue (cap 500,
  drop-oldest — roughly eight hours at one observation per minute, under half
  a megabyte), drained oldest-first before each cycle's new finds. This is
  what keeps an API restart from punching a hole in a minute-resolution
  series: the feed serves only `/current`, so an unbuffered miss is
  permanent.
- **`last_ok_at` advances server-side, on the fresh append.** The API's
  observations store, on a fresh insert, sets `stations.last_ok_at` to
  wall-clock now in the same transaction. No new route, no scraper clock, and
  a frozen feed stops the field advancing — tdrs/01 §6's staleness signal,
  realized in the one place new data lands (§4 for the seam it bends).
- **Cadence — the rate-limit answer.** Base 60s, plus uniform 0–15s jitter
  added to every sleep (base and back-off alike), so every interval is
  ≥60s (tdrs/01 §3) with no fixed-period signature: ~1,250 requests/day
  against one URL. Measured 2026-11-28, the station itself posts about one
  reading per minute (epoch advanced 56s across a 95s survey), so 60s
  captures essentially every reading and polling faster would only fold.
  **Back-off:** a failed cycle doubles that station's next interval —
  60 → 120 → 240 → 480 → 960 → 1,800s cap — reset to base on success; at
  cap the source sees ≤ ~50 requests/day. Per-station counters are
  independent: one club's Wordfence block cannot slow another station's
  polling (tdrs/01 §6).
- **HTTP hygiene:** one shared `http.Client` per process; an honest
  `User-Agent` constant (`windigo-scraper/<version>`, self-identifying, no
  browser impersonation); a 10s per-request timeout; default keep-alives —
  one TCP connection in steady state, the politest shape for the source.
- **Observability is log lines, nothing else:** one line per fresh append and
  one per failure (station, class, next due); unchanged feeds are silent.
  journald owns the lines (tdrs/06 §1). No metrics endpoint, no structured
  logging.
- **`deploy/systemd/windigo-scraper.service`** mirrors the API unit (same
  Restart/RestartSec, explicit `-api http://127.0.0.1:8080`) with **no
  network ordering**: a user-manager unit cannot meaningfully order against
  system targets — the name resolves into the user namespace where nothing
  ever activates it — and the engine's own retry loop is the network wait:
  a boot-time fetch failure costs one back-off ramp that self-resets.
  `pi:install` enables both units; `pi:deploy` gains the scraper restart
  line after the API's, in the slot tdrs/06 §3 reserved.

## 2. Options considered

tdrs/05 §1 already settled the big one — the API owns the database, the
scraper is its HTTP client — so table A is confirmation, not re-decision.
What this record decides is the shape around that constraint.

| | A: daemon, API's client | B: daemon, direct sqlite | C: cron one-shot (generalized roundtrip.sh) |
|---|---|---|---|
| prod DB openers | **1 (the API)** | 2 — the WAL-locking tdrs/05 §1 closed | 1, but cron owns scheduling |
| station config | **the stations table, via existing routes** | the table, via SQL | a crontab plus flags |
| state between ticks | **in-process: gate, back-off, buffer** | in-process | none — every tick cold-starts |
| back-off on failure | **built in** | built in | none — cron fires on schedule regardless |
| API-down during a tick | **buffered, replayed, folded** | writes straight to WAL anyway | lost or overlapping ticks |
| new machinery | none — two routes already exist | a third sqlite toucher | cron on the Pi, lock/overlap handling |

**Why A.** B reopens a closed question. C is the tempting one — "the script
already works" — but a correct one-shot needs everything the daemon needs
(station discovery, dedupe, failure classes) *plus* cron-style problems cron
doesn't solve for you: no back-off, no memory between ticks, overlapping
ticks after a slow fetch, and a crontab edited on the device instead of a
unit file in the repo. The daemon with a due-list is the simpler *correct*
thing.

| | stations via API (chosen) | `-station` flags | a config file |
|---|---|---|---|
| add a station | **`POST /v1/stations`; next cycle polls it** | restart with a new flag | edit + restart |
| source of truth | **one — the row the API serves** | two (flags drift from the table) | two |
| on-device state to keep honest | **none** | flag rot | one more file in prod |

**Why the table wins.** The schema made stations a config table with a
`source_url` per row (tdrs/01 §5); making the scraper read that table
through the surface it already trusts costs one loopback GET per cycle and
retires "redeploy to add a station" entirely. A config file or flag set would
be a second station registry — the exact drift the table exists to prevent.

| | A: bump on fresh append (chosen) | B: `TouchLastOK` after Create | C: scraper heartbeat route | D: derive at read |
|---|---|---|---|---|
| new route | **none** | none | **one** — a surface change | one (`/latest`, deferred in tdrs/05 §5) |
| transactions | **one, atomic with the append** | two — a crash lags the field by one reading | n/a | none (a per-request query) |
| frozen feed | **field stops advancing ✓** | ✓ | never stops — the heartbeat lies | `MAX(epoch)` frozen ✓ |
| cost | five lines in one store method | handler choreography + new wiring | scraper-side clock and state | staleness becomes a query, not a column |

**Why A.** `stations.last_ok_at` exists to be cheap to read (tdrs/01 §5/§6);
the event that should advance it is precisely "a new observation landed",
which the observations store is the sole witness to. C reintroduces a scraper
clock and a route to defend; B puts write choreography in a handler that
tdrs/05 §1 keeps thin; D is honest but spends a query per staleness check and
needs a route tdrs/05 deliberately deferred. A bends one seam — the
observations store writes a stations column — called out in §4 rather than
hidden.

Scheduling got no table because it had no real competitor: one goroutine
walking a due-list is ~80 lines, and goroutine-per-station buys concurrency
a Zero 2 serving five stations cannot spend, while making back-off/reset
state shared where it must stay per-station.

## 3. Why this cadence

- **60s is the capture rate, not just the polite rate.** The source posts
  ~1 reading/minute (measured: epochs 56s apart across a 95s two-sample
  survey; the served reading was 31s and 70s old, so `/current` itself lags
  the station by up to about a minute). Poll faster and the epoch gate folds
  the redundancy — wasted requests against a bot-filtered site; poll slower
  and readings scroll off `/current` unseen — 5-minute polling would drop
  four of five readings of exactly the minute-scale gust data the tool
  exists for.
- **1,250 requests/day is far under any blocking threshold that exists.**
  Wordfence/Cloudflare filters trip on burst rates — requests per second
  from one IP — and UA reputation; a single GET per minute with an honest
  self-identifying UA is well under the traffic of one casual visitor
  browsing the club's site. The jitter (additive 0–15s on every sleep) breaks
  the fixed-period signature that makes automated traffic recognizable.
- **The honest cost: roughly one reading in eight is missed, not folded.**
  Jittered sleeps run 60–75s against a ~60s source, so occasionally the
  station posts twice within one sleep and the older reading is gone before
  the poll. That is the accepted price of the ≥60s rule (tdrs/01 §3); at
  minute-scale wind history it is noise, and the alternative — polling under
  60s — is the one posture the recorded constraints forbid.
- **Back-off is the safety net the source can teach us to need.** Any
  non-200, any parse failure, any network error doubles that station's
  interval to the 30-minute cap; a source that starts objecting sees its
  request rate fall by ~25x within minutes, without any code understanding
  *why* it objected. At cap it stays gently probing (~50/day) so recovery is
  automatic and visible. `Retry-After` respect is deferred (§5) — guessed
  headers are worse than a schedule the source can observe.
- **No adaptive interval.** The obvious cleverness — stretch toward the
  source's own cadence when epochs repeat, shrink when they advance — buys
  nothing for rcm (measured cadence already matches) and misreads the worst
  failure mode: a frozen feed looks *exactly* like a slow one, and tdrs/01
  §6 names frozen feeds as the trap. Deliberately dumb: fixed base, jitter,
  back-off.

## 4. Design notes that matter

```
cmd/scraper/          flags (-api, -interval) → clients → adapter registry → loop
internal/scrape/      the engine: Source + Poster interfaces, per-station
                      state (epoch gate, back-off, pending buffer), the run
                      loop, and the API client (GET /v1/stations,
                      POST /v1/observations) that satisfies Poster
internal/wpstation/   the wp_weather_station adapter: envelope → canonical
                      observations, element bytes preserved into raw;
                      recorded fixtures under testdata
```

- **The engine is network-free by construction.** `scrape.Source` is
  `Fetch(ctx, url) ([]observations.Observation, error)`; `scrape.Poster` is
  `Stations(ctx)` + `Post(ctx, o) (folded bool, err error)`. Engine tests run
  against fakes with a fake clock — no sockets, no sleeps. The concrete
  clients live at the edges: wpstation's fetcher and the API client, each
  tested against `httptest` with fixtures.
- **The scraper binary links no SQLite.** It imports only the wire structs
  (`observations.Observation`, `stations.Station` — sqlite-free packages) and
  never `internal/db`, so the connection contract cannot grow a third copy
  (tdrs/03 §6.2) and the binary is several MB lighter than the API. The
  import graph enforces tdrs/05 §1's "scraper never opens sqlite" at compile
  time.
- **The cycle, in order:** (1) list stations — on failure, log, sleep one
  interval, retry; no station state is touched, so an API-down boot is a
  quiet retry loop, not a crash (the scraper's fail-fast is flag/wiring
  errors only); (2) for each `active` station with a registered adapter and
  `due ≤ now`, fetch and parse, oldest-station first with a fixed 2s gap
  between stations in one cycle (tdrs/01 §6's politeness); (3) drain pending,
  then new finds, ascending by epoch, gated on `epoch > lastPosted`, POST
  each; (4) schedule `now + interval + jitter` on success, the doubled
  interval on failure.
- **One back-off class, four logged causes.** All of these are "the cycle
  failed, double the interval, log the class":

  | Cause | Log line carries | Notes |
  |---|---|---|
  | non-200 from the source | status, station, next due | includes 403/bot-block HTML |
  | 200 with an empty body | status and "empty body"; no snippet to show | seen in the wild: the source's php fatals after the headers and serves content-length: 0 — decoding that reads as a confusing json parse error, so it gets its own sentinel and name |
  | parse failure (incl. 200-with-HTML) | a ~200-byte body snippet | a shape change is indistinguishable from an outage without it |
  | unknown `source_type` | the type string | never touches the network, but reusing the path gives log decay for free |

  API-side failures are *not* in the class: a 5xx or network error on the
  POST buffers the observation (the source is fine, the local API is
  recoverable); a 4xx logs and drops — the id came from this cycle's station
  list, stations cannot be deleted, so a 400 names a scraper-side bug and
  backing off the source would punish the wrong party.
- **Pending-buffer invariants:** entries are always `> lastPosted` (they were
  when buffered and `lastPosted` cannot overtake them while posting is
  oldest-first); drain is ascending; a mid-drain failure re-queues the
  remainder; overflow drops the oldest — the newest data wins when the
  buffer is the only memory. The buffer is per-station, so one station
  posting into a down API cannot evict another's history.
- **The `last_ok_at` seam, stated plainly.** The observations store gains one
  statement — on `created == 1`, `UPDATE stations SET last_ok_at = ? WHERE
  id = ?` in the same transaction as the insert — and the reasoning lives
  inline with the SQL: staleness advances exactly when new data lands, the
  same event, the same transaction; a folded re-post bumps nothing, so a
  frozen feed freezes the field; a station that has never delivered keeps
  `last_ok_at` NULL, which names itself in `GET /v1/stations`. The Store
  interface is unchanged (the bool Create already returns *is* the signal),
  handlers are untouched, `PUT` still cannot write it, and stations.go's
  "only the scraper's write path will touch the column" stays literally
  true: this is that write path.
- **Wire reuse, bounded reads.** The API client decodes into the shared
  structs and bounds even loopback responses (`io.LimitReader`, the
  client-side sibling of the server's body cap). `raw` carries the feed
  element's original bytes (`json.RawMessage` off the envelope), better
  fidelity than roundtrip's re-serialization for the same column.
- **Flags: two.** `-api` (default `http://localhost:8080`, the roundtrip
  convention) and `-interval` (default `60s`; sub-60s values are documented
  in the flag help as mock-feed-only — the constraint is recorded, the
  footgun is labeled). Everything else is a constant: jitter, back-off cap,
  request timeout, buffer cap, inter-station gap, User-Agent.
- **Fixtures (recorded, under `internal/wpstation/testdata`):** the live
  payload captured today; a frozen epoch (same payload across polls); a
  flatline (epoch advances, values constant — parses as normal data, by
  design, §5); a 403/bot-block HTML page; a 503; a 200 with an empty body;
  an empty observations array.
  Engine tests cover the four behaviors the fixtures imply: normal → posted;
  frozen → gate, no post; flatline → posted (new epoch); block → back-off.
  The API-side bump gets its own store test: fresh append bumps, folded
  retry does not.

## 5. Deliberately deferred

- **`Retry-After` respect** — back-off already halves aggressively; honoring
  a header requires deciding what to do about the many block pages that
  omit it.
- **Adaptive interval** to a source's own cadence (§3) — the epoch gate
  absorbs slower sources; rcm's measured cadence makes it moot.
- **A persistent (file) queue** across scraper restarts — the buffer's
  contents are lost on restart, bounded by "scraper restarted while the API
  was down"; durable storage is machinery for a two-unit system on one host.
- **A standalone `task mock` feed server** — fixtures plus `httptest` cover
  the test surface; a runnable mock command lands if/when `task dev` wants a
  deterministic feed for manual runs.
- **Wiring `last_ok_at` into `/ready`** as the optional scraper pinger
  (tdrs/05 §1's reserved line) — needs a staleness-window decision that
  belongs to the TUI/health work, not the writer of the field.
- **Flatline *detection*** — a live-epoch feed with constant values is
  indistinguishable from genuinely constant wind at the schema level; the
  plot will show it to the only judge who can tell.
- **Metrics beyond log lines** — journald is the observability budget.

## 6. Known risks (in order of what bites)

1. **Bot protection escalating beyond back-off.** The recorded #2 risk since
   tdrs/01 §8; nothing here eliminates it — the posture (honest UA, ≥60s,
   jitter, 25x rate cut on first complaint) is the preventive half, and a
   standing block shows up as back-off lines plus a frozen `last_ok_at`,
   which is the visible half. The first weeks of continuous prod are the
   real test; a design can be polite and honest, not immune.
2. **A feed shape change (plugin update) looks exactly like an outage.**
   Parse failures back off identically to 403s; the logged body snippet plus
   the fixtures are the diagnosis path, and `raw` cannot help — nothing
   parses, so nothing lands. A silent field rename could masquerade for
   hours; the snippet exists so it cannot masquerade silently *and*
   undiagnosably.
3. **Scraper restart during an API outage drops the buffer.** The window is
   "the Pi restarted the scraper while the API was already down" — narrow,
   but real; the series gets a gap, never a duplicate (the fold). Accepted
   against §5's durable queue.
4. **Pi clock skew muddies `last_ok_at`.** The field is wall-clock stamped
   server-side by design (delivery health, not data age), so a wrong device
   clock makes healthy look stale or stale look healthy. `systemd-timesyncd`
   is the Pi OS default; check it before trusting a staleness reading.
5. **A misconfigured station fails quietly forever.** A typo'd
   `source_url` or `source_type` backs off to one log line per 30 minutes —
   easy to miss in a quiet journal. The tell is structural: `last_ok_at`
   stays NULL, and a station that has *never* delivered names itself in
   every station listing.

*Absent from this list: compute, memory, bandwidth, SQLite contention — one
goroutine, ~1,250 small GETs/day, a sub-megabyte buffer, and no database
handle at all.*

---

*"Activates tdrs/01 §2's scraper row as the API's HTTP client (tdrs/05 §1's
amendment held — one DB opener in prod), tdrs/06 §3's reserved `pi:deploy`
restart line, and resolves tdrs/06 §4's network-deps deferral as
considered-and-rejected: no network ordering on a user unit, the retry loop is
the network wait (§1). `scripts/roundtrip.sh` is superseded as a *procedure*
— its step 2 becomes the adapter, its step 5 fold assertion becomes an
engine test — and retires with the implementation commit. Taskfile
`scraper`/`dev` targets and their README rows land with that same commit."*
