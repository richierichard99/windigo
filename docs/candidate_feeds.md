# candidate feeds — Málaga / Gibraltar

*Research note, not a decision record: a survey of openly scrapeable weather-station
feeds near Málaga and Gibraltar — the candidate second sources for the scraper.
Everything marked **verified** was fetched live with plain curl, no key, no
auth, and answered with current data — 2026-11-29 (~19:30–20:45 UTC) for the
original survey, 2026-12-02 (~21:10 UTC) for the portus air variables (§3.2).
Feeds rot: if this note is old, re-verify before trusting a URL (§7 has the
one-liners).
Adopting any of these is one TDR per adapter, on the tdrs/07 contract — nothing
here is decided.*

---

## 1. the shortlist

If the goal is the Bay of Gibraltar wind picture (Levante vs Poniente) plus a
second Málaga reading, the first-wave candidates are:

| feed | station | where | cadence | why it earns a slot |
|---|---|---|---|---|
| meteo365 `M0010` | Sotogrande Puerto | 36.289, -5.271 | ~5–10 min | in the marina — the closest Spanish reading to Gibraltar |
| portus `4505` | Málaga — Dique Levante Sur | 36.699, -4.415 | **1 min** | official, ~1 km from rcm — a second Málaga series |
| portus `4392` | Algeciras — Pta. Carnero | 36.077, -5.426 | 10 min | official, with gusts, at the Strait's eastern entrance |
| portus `4396` | Campamento (Bay of Gibraltar) | 36.173, -5.381 | 10 min | official, with gusts, on the bay by La Línea |
| metar `LXGB` | Gibraltar Airport | 36.151, -5.350 | ~hourly | the Gibraltar Met Office's own station |

That rings the bay at 1–10 min cadence — Sotogrande on the Mediterranean
side, Campamento and Pta. Carnero on the bay itself, Gibraltar airport in
the middle — plus a second Málaga series, with METAR LXGB doubling as the one
hourly official anchor. Everything else in this note is fill for the same
networks or parked. (Tarifa's two stations and AEMET's hourly Sotogrande
were on an earlier draft of this list, dropped for now — the bay ring
carries the signal without the duplicates.)

## 2. what windigo scrapes today

One station: rcm, the Real Club Mediterráneo (Málaga), via the wordpress
weather-station plugin's `/current` endpoint (`source_type:
wp_weather_station`). One GET per ~60s + jitter, honest UA, back-off on
failure — the politeness set recorded in [tdrs/01](../tdrs/01_architecture.md)
§3 and [tdrs/07](../tdrs/07_scraper.md). The stations table is the scraper's
only configuration, so every candidate below joins as a `POST /v1/stations` row
(slug, name, coordinates are human setup) and is polled next cycle — no
restart, no rebuild.

## 3. verified feeds

### 3.1 meteo365.es — their own station network

A webcam/weather company on the Costa del Sol and the Strait running **18
stations of their own**, each published as plain static JSON — no key, no bot
protection observed, roughly 5–10 minute cadence (the payload carries its own
`age_seconds`; one captured reading sat 519s old, so plan against ~10).

```
GET https://meteo365.es/data/stations/M0011.json
```

The `current` block: `observation_time`, `temperature_c`, `humidity_pct`,
`pressure_hpa`, `pressure_msl_hpa`, `wind_speed_kmh`, `wind_gust_kmh`,
`wind_direction_deg`, `precipitation_mm` — plus an `hourly_6h` history block.
Wind is km/h, direction is degrees: the same shape a `wp_weather_station`
adapter already maps, minus the envelope.

Stations of interest:

| id | station | coords |
|---|---|---|
| **M0010** | Sotogrande Puerto | 36.289, -5.271 |
| M0011 | Tarifa, Playa Los Lances | 36.028, -5.616 |
| M0017 | Ceuta | 35.886, -5.305 |
| M0001 / M0014 | Málaga La Misericordia / Puerto | 36.68, -4.45 / 36.72, -4.41 |
| M0007 | Marbella | 36.508, -4.870 |
| M0003/4/5/8/12/18 | Costa del Sol fill (Benalmádena, Fuengirola, Mijas, Torremolinos…) | — |

One adapter (`meteo365`) covers all of them. Caveats: the files sit behind an
ad-funded site (same posture as any club site applies — ≥60s, jitter, honest
UA), and `hourly_6h` means a scraper restart can backfill from the feed itself,
which rcm's `/current` cannot do.

<details>
<summary>agent context — how the endpoint was found</summary>

Their livecam pages embed a `data-station-key` attribute (e.g. `M0011`) and the
page's own `livecam-weather.js` builds URLs from `STA_BASE = '/data/stations/'`
+ key + `.json`. The data files are exactly what the site's public pages
consume; nothing is authenticated. Spot-check one station's JSON against its
public page render before trusting a field mapping.

</details>

<details>
<summary>agent context — captured payload (2026-11-29 ~20:05 UTC)</summary>

`GET /data/stations/M0010.json` (Sotogrande Puerto) — fields and values exact,
whitespace condensed; the reading sat 519s old at capture:

```json
{
  "station": "M0010",
  "source": "meteo365es",
  "name": "Sotogrande Puerto",
  "lat": 36.2894, "lon": -5.2707, "elevation_m": 1,
  "updated": "2026-11-29T19:57:22Z",
  "current": {
    "observation_time": "2026-11-29T19:57:22Z",
    "temperature_c": 13.2, "humidity_pct": 69,
    "pressure_hpa": 1026, "pressure_msl_hpa": 1026.1,
    "wind_speed_kmh": 1, "wind_gust_kmh": 4, "wind_direction_deg": 1,
    "precipitation_mm": 0, "age_seconds": 519
  },
  "hourly_6h": [
    {"hour": "2026-11-29T15:00:00Z", "temp_avg": 16.3, "temp_min": 16.2,
     "temp_max": 16.4, "humidity_avg": 68, "wind_avg_kmh": 10.7,
     "gust_max_kmh": 13, "precip_mm": 0, "pressure_msl_avg": 1024.8},
    "…"
  ]
}
```

</details>

<details>
<summary>agent context — adapter notes</summary>

- epoch: `current.observation_time` is RFC3339 UTC (`2026-11-29T19:57:22Z`),
  not a unix epoch — the adapter must parse it to seconds.
- fields map 1:1 onto the canonical columns; `wind_speed_kmh` → `wind_speed`,
  `wind_gust_kmh` → `wind_gust`, `wind_direction_deg` → `wind_dir`,
  `temperature_c` → `temp`, `pressure_hpa` → `pressure`,
  `humidity_pct` → `humidity`, `precipitation_mm` → `precip`. km/h matches
  rcm's de facto unit — no conversion question (§6).
- preserve the `current` element's bytes into `raw` like wpstation does.
- `hourly_6h` is a possible restart backfill source — tdrs/07 deliberately
  deferred durable queues; treat it as a bonus, not a design input.
- fixture set per tdrs/07 §4 plus: a station file that 404s (decommissioned
  station id).
</details>

### 3.2 Portus — Puertos del Estado (REMPOR port met network)

The Spanish ports agency's measurement network. Wind-focused stations exactly
where a Strait/Málaga tool wants them, served by the JSON API their own web
app uses (undocumented, but plain HTTP):

```
GET  https://portus.puertos.es/portussvr/api/estaciones/rt/WIND?locale=es
POST https://portus.puertos.es/portussvr/api/lastData/station/{id}?locale=es
     body: ["WIND"]                           — wind alone (today's adapter)
     body: ["WIND","AIR_TEMP","AIR_PRESURE"]  — verified combined, one POST
```

The registry returns all 147 wind stations with lat/lon and `cadencia` (it
400s without the `locale` param). The last-reading call answers one station per
request: `fecha` is the observation timestamp, and each `datos[]` row is one
parameter — mean wind (`vv_md`), direction (`dv_md`), max wind a.k.a. gust
(`vv_mx`), gust direction (`dv_mx`). Speeds are `valor`/`factor` = m/s
(`"25"` with `factor: 10` → 2.5 m/s). The body is a list of variable types,
not just wind: the app's own JS enumerates twelve (`AIR_TEMP` and
`AIR_PRESURE` among them — the latter sic, the app misspells "pressure"),
and the answer merges every requested type's rows into one observation under
one `fecha`.

Stations of interest:

| id | station | coords | cadence |
|---|---|---|---|
| **4505** | Málaga — Dique Levante Sur | 36.699, -4.415 | **1 min** |
| **4392** | Algeciras — Pta. Carnero | 36.077, -5.426 | 10 min |
| **4396** | Campamento (Bay of Gibraltar) | 36.173, -5.381 | 10 min |
| 4398 | Tarifa — dique del Puerto | 36.008, -5.601 | 10 min |
| 4391/4394/4395/4399 | Algeciras bay diques | 36.12–36.15, ~-5.42 | 1–10 min |

Beyond wind (probed live 2026-12-02): of the shortlist only **4505** serves
more than the wind set — air temperature (`ta`, °C, `valor`/`factor` 100)
and atmospheric pressure (`ps`, mb, factor 100) — so the second Málaga series
can carry `temp` and `pressure` on the canonical columns with no schema
change (mb is numerically hPa). 4392/4396/4398 answer a widened body with
wind rows only. No portus variable serves humidity or precipitation — those
canonical columns stay null from this source whatever the body. The rest of
the enum is sea state, not met — waves, currents, salinity, sea level,
seiche, water temp — served by buoys, the Strait HF radar and mareógrafos
around the region, all answering the same call shape. None of it fits
windigo's canonical columns; noted only to bound the body: ask a station for
what it serves.

Caveats: this is a government app's internal API — keep the honest UA and ≥60s
posture, which stays far below the traffic their own public map generates.
The registry's `estado`/`incidencia` fields are **stale** (stations flagged
"Sin trasmisión" still answer `lastData`, and vice versa) — treat `lastData`
as ground truth and check a station's live answer before adopting it. There
is also a historical endpoint (`GET /portussvr/api/estaciones/hist?id=`) and an
official free download service at bancodatos.puertos.es for backfill.

<details>
<summary>agent context — how the endpoints were found</summary>

`portus.puertos.es` serves a vue app; `js/app.80a561b4.js` sets axios
`baseURL = "https://portus.puertos.es/portussvr/api"`. The chunk files list
`resourceApi: "estaciones/rt/WIND"` marker layers (the bare path without
`?locale=es` → 400 Bad Request), and the map popup's `ultMed` does
`post("lastData/station/" + id + "?locale=" + locale, [variableType])` —
hence the `["WIND"]` body. A GET against `lastData/station/{id}` returns 405
Method Not Allowed; it is POST-only.

</details>

<details>
<summary>agent context — captured payloads (2026-11-29, 19:45 + 20:05 UTC)</summary>

Station 4398 (Tarifa dique), answered `fecha 2026-11-29 19:40:00.0` — 5 min
old at poll time:

```json
{"fecha":"2026-11-29 19:40:00.0","datos":[
 {"id":42,"nombreParametro":"Velocidad del viento","nombreColumna":"vv_md","paramEseoo":"WindSpeed","valor":"25","factor":10.0,"unidad":"m/s","paramQC":false,"variable":"WIND","averia":false},
 {"id":40,"nombreParametro":"Direc. de proced. del Viento","nombreColumna":"dv_md","paramEseoo":"WindDir","valor":"5","factor":1.0,"unidad":"º","paramQC":false,"variable":"WIND","averia":false},
 {"id":43,"nombreParametro":"Velocidad Máxima del Viento","nombreColumna":"vv_mx","paramEseoo":"WindSpeedMax","valor":"28","factor":10.0,"unidad":"m/s","paramQC":false,"variable":"WIND","averia":false},
 {"id":41,"nombreParametro":"Dirección de proced. del  Viento  Máximo","nombreColumna":"dv_mx","paramEseoo":"WindDirMax","valor":"7","factor":1.0,"unidad":"º","paramQC":false,"variable":"WIND","averia":false}]}
```

Station 4505 (Málaga Dique Levante Sur), `fecha 2026-11-29 19:39:00.0`:
`vv_md "19"` → 1.9 m/s, `dv_md "294"` (º — WNW).

Second pass (~20:05 UTC), same shape verbatim as 4398 above. Station 4392
(Pta. Carnero): `fecha 2026-11-29 20:00:00.0`, `vv_md "18"` → 1.8 m/s from
`326` (NW), gust `vv_mx "23"` → 2.3 m/s from `329`. Station 4396
(Campamento): `fecha 2026-11-29 19:50:00.0`, `vv_md "4"` → 0.4 m/s from
`287` (WNW), gust 0.9 m/s from `306`. Both fresh at capture — the 10-min
`cadencia` holds.

</details>

<details>
<summary>agent context — the air variables (probed 2026-12-02 ~21:10 UTC)</summary>

How the variable list was found: the vue app's JS chunks define a
`variableType` enum, and the map popup POSTs the active layers' list —
`post("lastData/station/" + id, layers.map(l => l.mapOption.variableType))`.
Twelve in total: `WIND`, `AIR_TEMP`, `AIR_PRESURE` (the app's own
misspelling), `WATER_TEMP`, `SEA_LEVEL`, `SALINITY`, `WAVE`, `WAVE_LW`,
`CURRENTS`, `CURRENTS_LW`, `SEICHE`, `AGITATION`. Only the first three are
met.

Station 4505, body `["WIND","AIR_TEMP","AIR_PRESURE"]` — one observation, six
rows, one `fecha` (ids and long names dropped, whitespace condensed):

```json
{"fecha":"2026-12-02 21:10:00.0","datos":[
 {"nombreColumna":"vv_md","valor":"26","factor":10.0,"unidad":"m/s","variable":"WIND","averia":false},
 {"nombreColumna":"dv_md","valor":"311","factor":1.0,"unidad":"º","variable":"WIND","averia":false},
 {"nombreColumna":"vv_mx","valor":"29","factor":10.0,"unidad":"m/s","variable":"WIND","averia":false},
 {"nombreColumna":"dv_mx","valor":"306","factor":1.0,"unidad":"º","variable":"WIND","averia":false},
 {"nombreColumna":"ta","valor":"1430","factor":100.0,"unidad":"ºC","variable":"AIR_TEMP","averia":false},
 {"nombreColumna":"ps","valor":"102220","factor":100.0,"unidad":"mb","variable":"AIR_PRESURE","averia":false}]}
```

`ta` 14.30 °C, `ps` 1022.20 mb — evening-plausible for Málaga in December,
and the same `fecha` the wind rows carry.

Probe results that shape the contract:

- bodies must use the exact enum names: `["AIR"]`, `["SEA"]`, `["WATER"]`,
  `["ALL"]` all answer 500 — `AIR_PRESURE`'s misspelling is load-bearing.
- a variable the station doesn't serve answers 200 with
  `{"fecha":null,"datos":[]}` (4505 + `["WAVE"]` or `["SALINITY"]`) — today's
  `["WIND"]` body never sees the shape, a widened body will (fixture).
- the registry routes beyond wind are inconsistent server-side —
  `rt/{AIR,SEA,WATER}` answer 500 while
  `rt/{WAVE,CURRENTS,SALINITY,SEICHE,AGITATION}` answer — so per-station
  `lastData` stays the ground truth for what a station serves, same rule as
  the stale `estado` fields.

</details>

<details>
<summary>agent context — adapter notes</summary>

- **direction encoding: degrees, resolved.** `unidad` says `º`, and the two
  evening passes cohere as degrees for one light-Poniente night — 294
  (Málaga), 326 (Carnero), 287 (Campamento), with Tarifa's odd `5` fitting
  as a genuine near-north mean. A compass index would cap at 16, so `294`
  settles it; re-open only if a future reading contradicts the map display.
- epoch: `fecha` is `"YYYY-MM-DD HH:MM:SS.m"`; stamps matched UTC wall clock
  across both passes (a `fecha` of 20:00 captured ~20:05 UTC — local winter
  time is UTC+1, so a local-time misread would be obvious). One fixture
  should still pin it against the Portus display.
- `valor` is a *string* holding the factored numerator — divide by `factor`
  (10.0 for speeds, 1.0 for directions), don't parse as the final value.
- m/s is the first non-km/h source in the shortlist — it forces the units
  decision in §6 before landing.
- a `averia: true` row or an empty `datos[]` is the source telling you the
  instrument is down — worth its own fixture.
- failure modes to fixture: POST answered 405 (route change), registry 400
  (missing locale), stale `fecha` (frozen feed — the epoch gate handles it),
  and `{"fecha":null,"datos":[]}` — the answer when the station serves none
  of the requested variables; today's `["WIND"]` body never sees it on a wind
  station, but a widened body or a mis-probed station will, and the current
  parse fails it loudly on the missing `fecha`.
- if the adoption TDR widens the body to `["WIND","AIR_TEMP","AIR_PRESURE"]`
  on stations that serve air (4505 alone in the shortlist): `ta` °C (factor
  100) maps onto canonical `temp`, `ps` mb (factor 100) onto canonical
  `pressure` — mb is numerically hPa, no conversion; the wind mapping and
  m/s → km/h factor are untouched. No variable serves humidity or precip, so
  those columns stay null from this source whatever the body.
</details>

### 3.3 METAR — Gibraltar & Málaga airports (NOAA aviationweather)

`GET https://aviationweather.gov/api/data/metar?ids=LXGB&format=json` —
US-government public domain, keyless, JSON already normalized: `obsTime` is a
unix epoch, `wdir`/`wspd` the mean wind, gusts present in `rawOb` when the
observer reported them. LXGB is the Gibraltar Met Office's own airport
station — the best official Gibraltar-side reading. LEMG (Málaga airport)
answers the same call shape. Cadence ~hourly (METAR issue times), so it is an
anchor, not a gust chaser. One adapter (`metar_noaa`) covers any airport.

<details>
<summary>agent context — captured payloads (2026-11-29 19:32 UTC)</summary>

```json
{"icaoId":"LXGB","receiptTime":"2026-11-29T19:32:36.002Z","obsTime":1795980000,
 "reportTime":"2026-11-29T19:20:00.000Z","temp":16,"dewp":12,"wdir":260,"wspd":5,
 "visib":"6+","altim":1025,"qcField":2,"metarType":"METAR",
 "rawOb":"METAR LXGB 291920Z AUTO 26005KT 9999 SCT230/// 16/12 Q1025",
 "lat":36.151,"lon":-5.35,"elev":5,"name":"Gibraltar Arpt, , GI","cover":"SCT",
 "clouds":[{"cover":"SCT","base":23000}],"fltCat":"VFR"}
```

LEMG the same minute: `METAR LEMG 291930Z VRB01KT CAVOK 11/08 Q1025 NOSIG`
(`obsTime` 1795980600).

</details>

<details>
<summary>agent context — quirks & adapter notes</summary>

- single-id requests verified; the `ids=LXGB%2BLEMG` (+-separated) form
  errored with "must specify station IDs". Windigo polls per station anyway —
  one id per request is the shape it wants.
- wind is **knots** (`26005KT` → `wspd: 5`), the second non-km/h source —
  same §6 decision.
- variable wind reports as `wdir` absent/`wspd` present with `VRB` in
  `rawOb` — decide: null direction, keep speed (recommended; matches the
  plugin adapter's missing-field-is-null convention).
- gusts appear only inside `rawOb` (`G..KT`); a JSON field for them is absent
  — either regex the raw or leave `wind_gust` null for this source. Decide in
  the TDR, don't half-do it.
- `altim` is hPa here (Q1025), temp °C — no conversion needed for those.
- no key and US public domain means politeness is about volume only; hourly
  cadence under a 60s poll just folds (epoch gate) — or worth flagging the
  wasted-requests question in §6.
</details>

### 3.4 AEMET — the official hourly network

Two access routes, both free:

- **OpenData API** (free key, attribution required):
  `GET https://opendata.aemet.es/opendata/api/observacion/convencional/datos/estacion/{idema}`
  — hourly observations, last 12 h, per station, small payload.
- **Keyless bulk GeoJSON** (verified working): the "últimos datos" page links
  `https://www.aemet.es/en/geojson/download/udat/udat_descarga_{epoch}.tar.gz`
  (~3.3 MB, regenerated every ~10 min) — per-variable layers under
  `horarios/`, including `vien` (wind: `VV10m` km/h + `DV10m` 8-point compass)
  and `racha` (gusts). The current `{epoch}` must be scraped from
  `https://www.aemet.es/en/eltiempo/observacion/ultimosdatos` — a guessed
  epoch returns an empty file.

Stations of interest near the region: 6056X San Roque–Sotogrande
(36.273, -5.284), 6172Y Málaga Puerto Oceanográfico, 6172O Málaga Puerto,
6083X Marbella–Cabopino, 6076X Marbella Puerto Banús, 6058I Estepona,
6057X Manilva, 6001 Tarifa, 6155A Málaga Aeropuerto, 5000C Ceuta.

Hourly only — a complement to the minute-scale sources, never a replacement.
The bulk route's direction is an 8-point compass (`"N"`), while the keyed
per-station API serves the full observation record — prefer the keyed route
for adoption, keep bulk as the keyless fallback/census.

<details>
<summary>agent context — bulk tarball layout (captured 2026-11-29)</summary>

Files: `horarios/{hume,vien,racha,...}/udat_HH_{CN|PB}_LOCL_{var}_{ts}_{epoch}.geojson`
— two flavors per hour, CN stamped `+0000`, PB stamped `+0100`; the PB file
named `...T200000+0100` and the CN file `...T190000+0000` are the same
instant. Features carry the station's readings; `FINT` inside a feature is
UTC (the 19:00 UTC vien layer held `FINT 2026-11-29T19:00:00`).

Tarifa (6001) from the latest `vien` layer:

```json
{"VV10m": 8, "DV10m": "N", "IDEMA": "6001", "FINT": "2026-11-29T19:00:00"}
```

30 features fell inside the region box (35.6–37.0N, -6.0 to -3.9W) in that
layer. The naive probe `udat_descarga_$(date +%s).tar.gz` returned a 0-byte
file — the epoch is the page's own, regenerated ~every 10 min.

</details>

<details>
<summary>agent context — adapter notes</summary>

- the keyed route is one small GET per station — fits the per-60s poll loop
  fine. The bulk route is 3.3 MB per poll and would need its own cadence
  class; if it ever lands, it is a *harvest* (many stations, one download),
  not a per-station source — a different adapter shape than tdrs/07's
  per-row model. Flagged in §6 rather than solved here.
- AEMET data reuse requires attribution ("Fuente: AEMET") — decide where it
  lives (README, station naming) in the adoption TDR.
- epoch: `FINT` is ISO — parse to unix. `DV10m` 8-point compass needs
  mapping to degrees (N=0, NNE=22.5, …) or leaving null; the keyed API
  avoids the coarseness.
- failure modes to fixture: HTTP 429/401 (key quota — different from a bot
  block; back-off fits), stale `FINT` (frozen), the API's two-hop shape
  (first call returns a URL to the data — follow it, tdrs/07's fetcher
  budget allows it, but note it in the adapter).
</details>

## 4. known but not adopted (the watch list)

- **WS40 Network** — the successor ecosystem of the same WP plugin family rcm
  uses (weather-station → weatherstation40 plugin, sites federated at
  `weatherstation40.live`). Registry verified keyless:
  `GET https://weatherstation40.live/wp-json/ws40net/v1/stations` — but only
  **71 stations worldwide, none near Málaga/Gibraltar** (ES count: 1).
  Per-site read route follows the plugin convention
  (`GET site/wp-json/ws40/v1/current?station_id={id}`). If regional sailing
  clubs adopt it, this becomes the second coming of the rcm feed — watch,
  don't adopt.
- **eltiempoen.net** — free no-key JSON API mirroring the official Spanish
  networks (AEMET + SAIH Hidrosur): `GET https://eltiempoen.net/api/stations`
  serves a 1,550-station census (the `province=` filter looked unreliable;
  filter client-side). Good discovery surface — it is how the region's AEMET
  ids were cross-checked — but it adds no feed windigo can't reach more
  directly, and no hobbyist PWS exists in the region through it. Not a
  source, a catalog.
- **other nautical clubs** — searches for other clubs publishing the same
  wp-json weather-station endpoint surfaced station pages (rcnv.es/en/meteo
  Valencia, clubnauticcambrils Cambrils) but no verified keyless endpoint
  yet, and all are outside the target region. The pattern to keep searching:
  `site:.../wp-json/weather-station/v1/current`.
- **Weather Underground** — rcm's own station is `IMLAGA214` there, and more
  PWS exist around Málaga/Gibraltar, but the PWS API is key-gated; the
  community workaround (the embedded key wunderground.com's own dashboard
  uses against `api.weather.com`) is unofficial and can break or be blocked
  at any time. High value, high fragility — and for rcm specifically the
  club's own feed already covers the ground. Parked.
- **Windfinder** — runs a live station at Estepona Puerto (plus Gibraltar
  Airport, Algeciras heliport, Málaga Universidad), but has no open API and
  its terms prohibit scraping (it sells API access). Legal-grey; skip unless
  nothing here suffices.
- **Gibraltar extras** — gibraltarairquality.gi/met-data (hourly
  provisional met data behind a JS app), the Met Office's last-24-h
  observations page (hourly HTML), SYNOP 08495 via OGIMET. METAR LXGB mostly
  subsumes all three.

## 5. excluded / retired

- **Met Office WOW** — retiring 2026, registrations closed; no new stations.
- **OpenWeatherMap station network** — discontinued.
- **Windy** — upload-only; no station feed to read.
- **pwsweather / MeteoLabX / WeatherLink** — per-owner keys, not scrapeable
  by design.

## 6. fit with windigo — what adoption actually costs

The engine's contract (tdrs/07) already covers every verified source: one
adapter per `source_type`, registered by the composition root; the stations
table configured per-row; epoch gate + fold absorbing slower cadences;
back-off isolating per-station failure. The mapping:

| `source_type` | method | epoch from | unit of `wind_speed` | notes |
|---|---|---|---|---|
| `meteo365` | GET JSON | `observation_time` (parse) | km/h | closest to wpstation's shape |
| `portus` | **POST** JSON | `fecha` (parse, TZ to pin) | **m/s** (`valor`/`factor`) | direction encoding open (§3.2); air temp/pressure ride the same POST (§3.2) |
| `metar_noaa` | GET JSON | `obsTime` (already unix) | **knots** | public domain, keyless |
| `aemet` | GET JSON (key) | `FINT` (parse) | km/h (`VV10m`) | attribution required; 8-point compass on the bulk route |

Decisions the first adoption TDR must actually make, none of them answered
here:

1. **units.** Today the canonical columns carry source-native values — the
   wpstation adapter maps rcm's `metric` block straight through (km/h wind,
   °C, hPa), and nothing converts anything. Portus (m/s) and METAR (knots)
   are the first sources that force a choice: normalize to km/h in the
   adapter, or store source-native and label per station. Normalize-at-the-
   adapter is the leaning — one unit in the columns keeps every future
   consumer (TUI, comparisons) unit-blind — but it belongs to the TDR, with
   the conversion factor recorded per adapter.
2. **slow sources under a 60s base.** A 10-min Portus station or hourly METAR
   under the global interval folds harmlessly (epoch gate) but spends requests
   the source doesn't need — 12x for METAR, 6x for the 10-min Portus
   stations. At these
   volumes it is noise (≤ ~10k GETs/day across a shortlist), and tdrs/07
   deliberately deferred adaptive intervals; the TDR may still want a
   slower-cadence opt-out per station rather than burning a key quota (AEMET)
   or a 3.3 MB bulk tarball per minute (never — see §3.4).
3. **portus specifics.** `fecha` timezone (UTC observed twice, §3.2) and the
   undocumented-API posture (honest UA, ≥60s — same rule, stated because the
   API is not a public contract). Direction is settled as degrees (§3.2).
   Whether the body widens beyond `["WIND"]` — to
   `["WIND","AIR_TEMP","AIR_PRESURE"]` on stations that serve air, 4505 alone
   in the shortlist — is that TDR's call: `ta` °C and `ps` mb (≡ hPa) land on
   canonical `temp`/`pressure` unchanged, and no variable serves humidity or
   precip (§3.2). Waves, currents and sea level exist nearby (§3.2) but fit
   no canonical column — adopting any of them starts with a schema decision,
   not an adapter.
4. **aemet specifics,** only if it joins later. Key storage (the API key
   becomes the first secret windigo holds — it does not fit in the stations
   table; a scraper flag or env var, decided in the TDR) and where the
   attribution string lives.

Load check: the shortlist is five stations — one goroutine, 2s
inter-station gap, a few thousand small requests a day. Nothing there
touches any capacity ceiling in tdrs/01.

## 7. re-verification one-liners

<details>
<summary>agent context — the exact probes this note is based on</summary>

Run these before trusting anything above; every line answered as described —
2026-11-29 ~19:30–20:45 UTC for the original set, 2026-12-02 ~21:10–21:30 UTC
for the portus variable probes. One-off GETs, no sustained polling, honest UA
(`windigo-research/0.1`) where a UA was sent at all.

```sh
# meteo365 — expect current.* with fresh observation_time / age_seconds
curl -s https://meteo365.es/data/stations/M0010.json | head -c 600

# portus registry — expect 147 stations, filter lat 35.6-36.9 / lon -6.0..-3.9
curl -s 'https://portus.puertos.es/portussvr/api/estaciones/rt/WIND?locale=es' \
  | python3 -c 'import json,sys
d=json.load(sys.stdin)
print([s for s in d if 35.6<s["latitud"]<36.9 and -6.0<s["longitud"]<-3.9])' 

# portus last reading — POST, body ["WIND"]; GET answers 405
for id in 4505 4392 4396 4398; do
  curl -s -X POST -H 'Content-Type: application/json' -d '["WIND"]' \
    "https://portus.puertos.es/portussvr/api/lastData/station/$id?locale=es"; echo
done

# portus air variables — expect one merged observation: the four wind rows + ta + ps
curl -s -X POST -H 'Content-Type: application/json' \
  -d '["WIND","AIR_TEMP","AIR_PRESURE"]' \
  'https://portus.puertos.es/portussvr/api/lastData/station/4505?locale=es'

# metar — one id per request; +-joined ids errored
curl -s 'https://aviationweather.gov/api/data/metar?ids=LXGB&format=json'

# aemet bulk — scrape the current epoch from the page, then download
curl -s 'https://www.aemet.es/en/eltiempo/observacion/ultimosdatos' \
  | grep -oE 'geojson/download/udat/udat_descarga_[0-9]+\.tar\.gz'
curl -s 'https://www.aemet.es/en/geojson/download/udat/udat_descarga_{epoch}.tar.gz' -o udat.tar.gz
tar tzf udat.tar.gz | grep vien   # layers: horarios/vien/..., horarios/racha/...

# ws40 census — expect ~71 stations, none near the region
curl -s 'https://weatherstation40.live/wp-json/ws40net/v1/stations'
```

If a probe stops answering the way described, update this note (or let the
adoption TDR supersede it) rather than debugging from a stale doc.

</details>

---

*Next step, when a feed is chosen: a `tdrs/08_*` decision record per adapter —
source choice, units decision, the fixtures above — before any code, per the
repo's workflow.*
