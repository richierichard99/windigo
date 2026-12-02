// main_test.go mirrors cmd/api's: the flag defaults, and one full cycle
// driven through the real adapter and the real api client over httptest.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseFlagsDefaults(t *testing.T) {
	opts := parseFlags(flag.NewFlagSet("scraper", flag.ContinueOnError), nil)
	if opts.apiBase != "http://localhost:8080" {
		t.Errorf("api = %q, want the default http://localhost:8080", opts.apiBase)
	}
	if opts.interval != time.Minute {
		t.Errorf("interval = %v, want the default 60s", opts.interval)
	}
}

func TestParseFlagsOverrides(t *testing.T) {
	opts := parseFlags(flag.NewFlagSet("scraper", flag.ContinueOnError),
		[]string{"-api", "http://127.0.0.1:8080", "-interval", "90s"})
	if opts.apiBase != "http://127.0.0.1:8080" || opts.interval != 90*time.Second {
		t.Errorf("opts = %+v, want the flag overrides", opts)
	}
}

// TestWireEndToEndCycle drives exactly one Cycle through the real adapter
// and the real api client: the fake api lists one station whose source_url
// points at a fake feed serving a hand-made fixture-shaped payload; the
// engine fetches, maps, and posts the observation back.
func TestWireEndToEndCycle(t *testing.T) {
	var posted map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/stations":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"id": 7, "slug": "rcm", "name": "regata club monaco",
				 "source_url": "` + feedSrv.URL + `", "source_type": "wp_weather_station",
				 "active": true, "last_ok_at": null}
			]`))
		case "/v1/observations":
			if err := json.NewDecoder(r.Body).Decode(&posted); err != nil {
				t.Errorf("decode posted body: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(api.Close)

	const feedBody = `{"observations": [{
		"stationID": "IMLAGA214", "epoch": 1795881162, "winddir": 0, "humidity": 55,
		"metric": {"temp": 16.7, "windSpeed": 2.7, "windGust": 2.7, "pressure": 1010.84, "precipRate": 0}
	}]}`
	feedSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(feedBody))
	}))
	t.Cleanup(feedSrv.Close)

	engine := wire(api.URL, time.Minute, api.Client())
	if wake := engine.Cycle(context.Background()); wake.IsZero() {
		t.Fatal("cycle returned a zero wake")
	}

	if posted == nil {
		t.Fatal("the engine never posted — the registry or the wiring is broken")
	}
	if posted["station_id"] != float64(7) || posted["epoch"] != float64(1795881162) {
		t.Errorf("posted = %v, want station 7 and the feed's epoch verbatim", posted)
	}
	if posted["wind_speed"] != float64(2.7) || posted["humidity"] != float64(55) || posted["temp"] != float64(16.7) {
		t.Errorf("posted = %v, want the mapped metric fields", posted)
	}
	if raw, ok := posted["raw"].(string); !ok || !strings.Contains(raw, `"epoch": 1795881162`) {
		t.Errorf("posted raw = %v, want the feed element's own bytes", posted["raw"])
	}
}

// TestWireRegistryGate: a source_type with no registry line is never
// fetched — the registry is the whole extensibility mechanism, so its
// gating must be observable here too.
func TestWireRegistryGate(t *testing.T) {
	var feedHits int
	feedSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		feedHits++
		_, _ = w.Write([]byte(`{"observations": []}`))
	}))
	t.Cleanup(feedSrv.Close)

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/stations" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"id": 1, "slug": "rcm", "source_url": "` + feedSrv.URL + `",
				 "source_type": "wp_weather_station", "active": true},
				{"id": 2, "slug": "mystery", "source_url": "` + feedSrv.URL + `",
				 "source_type": "weird_box", "active": true}
			]`))
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(api.Close)

	engine := wire(api.URL, time.Minute, api.Client())
	engine.Cycle(context.Background())

	if feedHits != 1 {
		t.Errorf("feed hits = %d, want 1 — only the registered source type fetches", feedHits)
	}
}

// TestWirePortusCycle drives exactly one Cycle through the real portus
// adapter and the real api client: the fake feed asserts the POST
// contract (method, the three-variable body) and serves a fixture-shaped
// body; the engine fetches, maps (m/s ×3.6 → km/h, ta/ps straight
// through), and posts the observation back.
func TestWirePortusCycle(t *testing.T) {
	var feedMethod string
	var feedBody []byte
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		feedMethod = r.Method
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read feed request body: %v", err)
		}
		feedBody = b
		_, _ = w.Write([]byte(`{"fecha":"2026-12-02 20:40:00.0","datos":[
			{"nombreColumna":"vv_md","valor":"22","factor":10.0,"averia":false},
			{"nombreColumna":"dv_md","valor":"313","factor":1.0,"averia":false},
			{"nombreColumna":"vv_mx","valor":"27","factor":10.0,"averia":false},
			{"nombreColumna":"ta","valor":"1400","factor":100.0,"averia":false},
			{"nombreColumna":"ps","valor":"102230","factor":100.0,"averia":false}
		]}`))
	}))
	t.Cleanup(feed.Close)

	var posted map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/stations":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"id": 9, "slug": "portus-4505", "name": "malaga - dique levante sur",
				 "source_url": "` + feed.URL + `", "source_type": "portus",
				 "active": true, "last_ok_at": null}
			]`))
		case "/v1/observations":
			if err := json.NewDecoder(r.Body).Decode(&posted); err != nil {
				t.Errorf("decode posted body: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(api.Close)

	engine := wire(api.URL, time.Minute, api.Client())
	if wake := engine.Cycle(context.Background()); wake.IsZero() {
		t.Fatal("cycle returned a zero wake")
	}

	if feedMethod != http.MethodPost {
		t.Errorf("feed method = %s, want POST — the adapter owns the POST contract", feedMethod)
	}
	if string(feedBody) != `["WIND","AIR_TEMP","AIR_PRESURE"]` {
		t.Errorf(`feed body = %q, want ["WIND","AIR_TEMP","AIR_PRESURE"]`, feedBody)
	}
	if posted == nil {
		t.Fatal("the engine never posted — the registry or the wiring is broken")
	}
	if posted["station_id"] != float64(9) || posted["epoch"] != float64(1796244000) {
		t.Errorf("posted = %v, want station 9 and the fecha's utc epoch", posted)
	}
	// the feed's m/s become the canonical km/h: 22/10 ×3.6 = 7.92, 27/10 ×3.6 = 9.72
	if posted["wind_speed"] != float64(7.92) || posted["wind_gust"] != float64(9.72) ||
		posted["wind_dir"] != float64(313) {
		t.Errorf("posted = %v, want the mapped wind fields", posted)
	}
	// ta/ps go straight through — the canonical temp is ºC too and mb is
	// numerically hPa, so no conversion on either: 1400/100 = 14.0, 102230/100 = 1022.3
	if posted["temp"] != float64(14.0) || posted["pressure"] != float64(1022.3) {
		t.Errorf("posted = %v, want the mapped air fields", posted)
	}
}

// feedSrv is a test-global so the api handler closure above can embed its
// url while it is still being built.
var feedSrv *httptest.Server
