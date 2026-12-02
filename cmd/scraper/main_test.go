// main_test.go mirrors cmd/api's: the flag defaults, and one full cycle
// driven through the real adapter and the real api client over httptest.
package main

import (
	"context"
	"encoding/json"
	"flag"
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

// TestWireEndToEndPortusCycle drives one Cycle through the real portus
// adapter and the real api client: the fake api lists one portus station
// whose source_url points at a fake feed answering the lastData shape;
// the engine fetches, maps — m/s onto the columns' km/h — and posts the
// observation back.
func TestWireEndToEndPortusCycle(t *testing.T) {
	var posted map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/stations":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"id": 9, "slug": "portus_4505", "name": "málaga dique levante sur",
				 "source_url": "` + feedSrv.URL + `", "source_type": "portus",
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

	const feedBody = `{"fecha":"2026-12-02 20:20:00.0","datos":[
		{"nombreColumna":"vv_md","valor":"23","factor":10.0,"unidad":"m/s","averia":false},
		{"nombreColumna":"dv_md","valor":"312","factor":1.0,"unidad":"º","averia":false},
		{"nombreColumna":"vv_mx","valor":"25","factor":10.0,"unidad":"m/s","averia":false}
	]}`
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
	if posted["station_id"] != float64(9) {
		t.Errorf("posted station_id = %v, want 9", posted["station_id"])
	}
	if posted["epoch"] != float64(liveFechaEpoch) {
		t.Errorf("posted epoch = %v, want fecha as unix seconds", posted["epoch"])
	}
	if posted["wind_speed"] != 23.0/10.0*3.6 {
		t.Errorf("posted wind_speed = %v, want the m/s reading converted to km/h", posted["wind_speed"])
	}
	if posted["wind_dir"] != float64(312) {
		t.Errorf("posted wind_dir = %v, want 312", posted["wind_dir"])
	}
	if posted["wind_gust"] != 25.0/10.0*3.6 {
		t.Errorf("posted wind_gust = %v, want the m/s gust converted to km/h", posted["wind_gust"])
	}
	if raw, ok := posted["raw"].(string); !ok || !strings.Contains(raw, `"fecha":"2026-12-02 20:20:00.0"`) {
		t.Errorf("posted raw = %v, want the response's own bytes", posted["raw"])
	}
}

// liveFechaEpoch is the wiring fixtures' fecha as unix seconds:
// 2026-12-02 20:20:00 UTC.
var liveFechaEpoch = time.Date(2026, 12, 2, 20, 20, 0, 0, time.UTC).Unix()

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

// feedSrv is a test-global so the api handler closure above can embed its
// url while it is still being built.
var feedSrv *httptest.Server
