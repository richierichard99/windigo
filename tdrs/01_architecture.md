# Wind Tool — Architecture Notes

*Internal notes: decisions taken, findings from investigation, and things to get right before first commit.*
*Date: 2026-10-26*

---

## 1. Goal

A small self-hosted system that polls one or more local weather stations, retains
wind-focused observations in local storage, serves historic queries over a minimal
API, and is viewable from a simple client-side TUI.

Runs on a Raspberry Pi Zero 2 W (512MB RAM, quad A53 @1GHz, WiFi only, microSD).

---

## 2. Components

| Component | Choice | Notes |
|---|---|---|
| Scraper | Go, long-running daemon (1-min interval, jittered) | Sequential polling of all stations, per-station failure isolation |
| Storage | Local SQLite (WAL mode) | Composite key `(station_id, epoch)` |
| API | Small Go binary, read-only | Serves current + historic queries over LAN, no auth for LAN-only mode |
| Archive | S3 dumps of data older than ~1 month | Optional/learning exercise — see §4 |
| Client | Separate TUI, queries the API over the network | Station picker, current conditions, side-by-side comparison |

---

## 3. Findings from source investigation

- The live endpoint is
  `https://realclubmediterraneo.com/wp-json/weather-station/v1/current`
- The API namespace exposes exactly **one route: `/current`**. No station listing,
  no discovery, no parameters. It returns a single station (`IMLAGA214`).
- Payload is Wunderground-style, ~600 bytes per observation:
  `obsTimeUtc`, `epoch`, `winddir`, `humidity`, `uv`, `lat/lon`, and a `metric`
  block with `temp`, `windSpeed`, `windGust`, `pressure`, `precipRate`,
  `precipTotal`, etc.
- The station updates on its own cadence, not per request → dedupe on `epoch` is
  required, otherwise duplicate rows pile up.
- The site runs Wordfence (and likely Cloudflare) → naive high-frequency polling
  with a default user-agent risks a blocked feed. Use an honest custom
  `User-Agent`, poll at ≥60s intervals with jitter, back off on non-200s.

---

## 4. Capacity math (why a Zero 2 W is fine)

| | 1 station | 5 stations | 10 stations |
|---|---|---|---|
| Samples/year (1-min) | ~525k | ~2.6M | ~5.3M |
| DB size/year | ~80 MB | ~400 MB | ~800 MB |
| Inbound bandwidth | ~25 MB/month | ~125 MB/month | ~250 MB/month |

- Peak RAM: OS Lite ~130MB + Go scraper daemon + Go API ~10–15MB.
- **Language: Go for both scraper and API.** One language, one toolchain, one
  static binary to deploy per component. Memory differences between languages
  don't matter at this scale — the win is operational simplicity.
- **Verdict: hugely overprovisioned.** Compute, memory, and bandwidth are
  non-issues at this scale. The same applies multi-station: it is multiplication,
  not new machinery.
- Retention: a full **year** of data is under ~100MB per station. Archiving after
  one month is operationally unnecessary — kept anyway as an S3 learning exercise,
  implemented as SQLite/CSV dumps ("attach second DB, copy, drop old rows"), not a
  second live dataset.
- The Pi's real constraint is the **SD card**, not the Pi: at 1 write/min plus WAL
  overhead, wear is modest (~200 MB/year), but power-loss corruption on a cheap
  card is the most likely failure mode. **Buy a high-endurance ("high write
  endurance") microSD card** — this is the hardware item worth spending money on.

---

## 5. Schema (multi-station from day one)

```sql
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

CREATE TABLE observations (
  station_id INTEGER NOT NULL REFERENCES stations(id),
  epoch INTEGER NOT NULL,
  wind_dir REAL, wind_speed REAL, wind_gust REAL,
  temp REAL, pressure REAL, humidity REAL, precip REAL,
  raw TEXT,                  -- full payload, optional, aids future fields
  PRIMARY KEY (station_id, epoch)
);
```

Key points:

- **Composite PK `(station_id, epoch)`** — the single real schema decision that
  must be made *before* first commit. Retrofitting from an `epoch`-keyed
  single-station schema is annoying; designing multi-station from day one is free.
- **Payload adapters:** one canonical observation shape, one small adapter per
  source type mapping their fields onto it. The `raw` column buys tolerance for
  fields not yet understood.

---

## 6. Design notes that matter

- **Per-station failure isolation.** One club's site going 403/Cloudflare-blocked
  must not block polling of the others. Log status per station.
- **Staleness detection.** A frozen feed is the most common — and worst — failure
  mode with third-party sources: the data looks fine until you notice it hasn't
  changed. `stations.last_ok_at` makes this visible.
- **User-Agent, jitter, back-off.** Protection against bot-filtering at the source
  (see §3).
- **Sequential polling with a short delay between stations** — politeness; the
  Zero 2's wifi controller barely cares either way.
- **Scraper runs as a long-running daemon** rather than a cron-spawned process;
  scheduling/service setup details deferred to implementation.
- **Exposure:** the Go API stays LAN-only (TUI needs no auth). If remote access is
  wanted, use Tailscale on the Pi rather than port-forwarding. Avoid exposing
  forwarded HTTP to the internet from a Zero 2.

---

## 7. Purchasing checklist

- [ ] Raspberry Pi Zero 2 W
- [ ] High-endurance microSD card (the one item worth spending on)
- [ ] Power supply / case as needed
- ~~API subscription~~ (free WordPress REST source; no cost)

---

## 8. Known risks (in order of what will bite)

1. **The SD card** — power-loss corruption on a cheap card; high-endurance card.
2. **Bot/abuse protection at the source** — Wordfence/Cloudflare; honest UA,
   jitter, back-off.
3. **Station feed staleness or disappearance** — one club's station is not a
   contract; handle it changing or dying, detect silence.
4. **Duplicate rows** — station cadence ≠ poll cadence; dedupe on
   `(station_id, epoch)`.

*Notably absent from this list: compute, memory, storage, bandwidth — all non-issues at this scale.*
