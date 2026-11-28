#!/usr/bin/env bash
# Manual round-trip against the local API: ensure the rcm station exists,
# fetch the real RCM weather-station feed, and post it as an observation.
# Usage: scripts/roundtrip.sh [base-url]   (default http://localhost:8080)

set -euo pipefail

BASE="${1:-http://localhost:8080}"
FEED="https://realclubmediterraneo.com/wp-json/weather-station/v1/current"

command -v python3 >/dev/null || { echo "python3 required for JSON parsing" >&2; exit 1; }

# 1. Post the rcm station (400 "slug conflict" is fine — it already exists).
echo "== ensuring station =="
station_res=$(curl -s -w '\n%{http_code}' -X POST "$BASE/v1/stations" -d '{
  "slug": "rcm",
  "name": "regata club monaco",
  "source_url": "'"$FEED"'",
  "source_type": "wp_weather_station",
  "lat": 36.707707,
  "lon": -4.413221
}')
status=$(tail -n1 <<<"$station_res"); body=$(sed '$d' <<<"$station_res")
case "$status" in
  201) echo "created: $body" ;;
  400) echo "already exists (400) — ok" ;;
  *)   echo "unexpected status $status: $body" >&2; exit 1 ;;
esac

# 2. Fetch the real feed and map it to an observation body.
echo "== fetching feed =="
feed=$(curl -fsS "$FEED")

obs_json=$(python3 -c '
import json, sys
o = json.load(sys.stdin)["observations"][0]
m = o["metric"]
print(json.dumps({
    "station_id": None,  # filled below
    "epoch": o["epoch"],
    "wind_dir": o["winddir"],
    "wind_speed": m["windSpeed"],
    "wind_gust": m["windGust"],
    "temp": m["temp"],
    "pressure": m["pressure"],
    "humidity": o["humidity"],
    "precip": m["precipRate"],
    "raw": json.dumps(o),
}))
' <<<"$feed")
epoch=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["epoch"])' <<<"$obs_json")

# 3. Resolve the station's id (fresh DBs and bootstrapped DBs differ).
station_id=$(curl -fsS "$BASE/v1/stations" | python3 -c '
import json, sys
for s in json.load(sys.stdin):
    if s["slug"] == "rcm":
        print(s["id"]); break
else:
    sys.exit("no rcm station found")
')
echo "station id: $station_id"

# 4. Post the observation.
echo "== posting observation (epoch $epoch) =="
body=$(STATION_ID="$station_id" python3 -c '
import json, sys, os
o = json.load(sys.stdin)
o["station_id"] = int(os.environ["STATION_ID"])
print(json.dumps(o))
' <<<"$obs_json")

res=$(curl -s -w '\n%{http_code}' -X POST "$BASE/v1/observations" -d "$body")
status=$(tail -n1 <<<"$res"); out=$(sed '$d' <<<"$res")
echo "POST /v1/observations -> $status"
echo "$out"

# 5. Re-post the identical body: the fold must answer 200.
echo "== re-posting (expect 200 fold) =="
res=$(curl -s -w '\n%{http_code}' -X POST "$BASE/v1/observations" -d "$body")
status=$(tail -n1 <<<"$res")
echo "re-post -> $status"
[ "$status" = "200" ] || { echo "expected 200 on retry, got $status" >&2; exit 1; }

# 6. Read it back.
echo "== windowed read =="
curl -fsS "$BASE/v1/observations?station_id=$station_id&limit=1"
echo
