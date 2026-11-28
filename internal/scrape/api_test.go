// api_test.go runs the api client against a fake api over httptest: the
// wire shapes and status codes both directions, the bounded read, and the
// sentinel mapping.
package scrape_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"windigo/internal/observations"
	"windigo/internal/scrape"
)

// fakeAPI answers the two routes the client talks to and records what it
// received. Handlers run on the caller's goroutine — the client is
// synchronous — so t.Errorf in them is safe.
type fakeAPI struct {
	stationsStatus int
	stationsBody   string // non-empty overrides the canned body
	postStatus     int
	postBody       string // {"error": "..."} for 4xx tests

	gotUA        string
	gotPostBody  map[string]any
	gotPostCount int
}

func (a *fakeAPI) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a.gotUA = r.UserAgent()
		switch {
		case r.URL.Path == "/v1/stations" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(a.stationsStatus)
			body := a.stationsBody
			if body == "" {
				body = `[
					{"id": 1, "slug": "rcm", "name": "regata club monaco",
					 "source_url": "https://feed.example/rcm/current", "source_type": "wp_weather_station",
					 "lat": 43.7, "lon": 7.4, "active": true, "last_ok_at": null},
					{"id": 2, "slug": "pp", "name": "punta piedras",
					 "source_url": "https://feed.example/pp/current", "source_type": "wp_weather_station",
					 "active": false, "last_ok_at": 1795881162}
				]`
			}
			_, _ = w.Write([]byte(body))
		case r.URL.Path == "/v1/observations" && r.Method == http.MethodPost:
			a.gotPostCount++
			// decode the body back to the observation: the wire shape is
			// snake_case keys, the epoch verbatim
			var got map[string]any
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Errorf("decode post body: %v", err)
				return
			}
			if got["station_id"] == nil || got["epoch"] == nil {
				t.Errorf("post body keys = %v, want snake_case station_id/epoch present", got)
			}
			a.gotPostBody = got
			w.WriteHeader(a.postStatus)
			if a.postStatus/100 == 4 {
				_, _ = w.Write([]byte(a.postBody))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func TestAPIClientStations(t *testing.T) {
	api := &fakeAPI{stationsStatus: http.StatusOK}
	srv := httptest.NewServer(api.handler(t))
	t.Cleanup(srv.Close)

	got, err := scrape.NewAPIClient(srv.URL, srv.Client()).Stations(context.Background())
	if err != nil {
		t.Fatalf("stations: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0].ID != 1 || got[0].Slug != "rcm" || got[0].SourceURL != "https://feed.example/rcm/current" ||
		got[0].SourceType != "wp_weather_station" || !got[0].Active || got[0].LastOKAt != nil {
		t.Errorf("station 1 = %+v, want the wire row decoded into the shared struct", got[0])
	}
	if got[1].LastOKAt == nil || *got[1].LastOKAt != 1795881162 {
		t.Errorf("station 2 last_ok_at = %v, want 1795881162", got[1].LastOKAt)
	}
	if api.gotUA != "windigo-scraper/0.1" {
		t.Errorf("user-agent = %q, want windigo-scraper/0.1", api.gotUA)
	}
}

func TestAPIClientStationsBaseJoin(t *testing.T) {
	api := &fakeAPI{stationsStatus: http.StatusOK}
	srv := httptest.NewServer(api.handler(t))
	t.Cleanup(srv.Close)

	// a trailing slash on the base must not double up
	if _, err := scrape.NewAPIClient(srv.URL+"/", srv.Client()).Stations(context.Background()); err != nil {
		t.Fatalf("stations with trailing-slash base: %v", err)
	}
}

func TestAPIClientStationsNon2xx(t *testing.T) {
	api := &fakeAPI{stationsStatus: http.StatusInternalServerError}
	srv := httptest.NewServer(api.handler(t))
	t.Cleanup(srv.Close)

	_, err := scrape.NewAPIClient(srv.URL, srv.Client()).Stations(context.Background())
	if err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Errorf("err = %v, want it to carry the status", err)
	}
}

func TestAPIClientStationsGarbageBody(t *testing.T) {
	api := &fakeAPI{
		stationsStatus: http.StatusOK,
		stationsBody:   `<html>not a station list</html>`,
	}
	srv := httptest.NewServer(api.handler(t))
	t.Cleanup(srv.Close)

	_, err := scrape.NewAPIClient(srv.URL, srv.Client()).Stations(context.Background())
	if err == nil || !strings.Contains(err.Error(), "decode") {
		t.Errorf("err = %v, want a decode error", err)
	}
}

func TestAPIClientStationsOversized(t *testing.T) {
	// even loopback responses are bounded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[` + strings.Repeat(`{"id":1},`, 1<<17) + `]`))
	}))
	t.Cleanup(srv.Close)

	_, err := scrape.NewAPIClient(srv.URL, srv.Client()).Stations(context.Background())
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("err = %v, want a bounded-body error", err)
	}
}

func TestAPIClientPostFreshAndFolded(t *testing.T) {
	ctx := context.Background()

	api := &fakeAPI{postStatus: http.StatusCreated}
	srv := httptest.NewServer(api.handler(t))
	t.Cleanup(srv.Close)
	client := scrape.NewAPIClient(srv.URL, srv.Client())

	o := observations.Observation{StationID: 1, Epoch: 1795881162, WindSpeed: ptr(2.7)}
	folded, err := client.Post(ctx, o)
	if err != nil || folded {
		t.Fatalf("fresh post = (%v, %v), want (false, nil)", folded, err)
	}
	if api.gotPostBody["station_id"] != float64(1) || api.gotPostBody["epoch"] != float64(1795881162) {
		t.Errorf("api received = %v, want snake_case station_id/epoch, epoch verbatim", api.gotPostBody)
	}
	if api.gotPostBody["wind_speed"] != float64(2.7) {
		t.Errorf("api received wind_speed = %v, want 2.7", api.gotPostBody["wind_speed"])
	}

	// the same body again: the fold answers 200
	api.postStatus = http.StatusOK
	folded, err = client.Post(ctx, o)
	if err != nil || !folded {
		t.Fatalf("folded post = (%v, %v), want (true, nil)", folded, err)
	}
}

func TestAPIClientPostDropped4xx(t *testing.T) {
	api := &fakeAPI{
		postStatus: http.StatusBadRequest,
		postBody:   `{"error": "station_id is required"}`,
	}
	srv := httptest.NewServer(api.handler(t))
	t.Cleanup(srv.Close)

	_, err := scrape.NewAPIClient(srv.URL, srv.Client()).Post(
		context.Background(), observations.Observation{StationID: 1, Epoch: 1})
	if !errors.Is(err, scrape.ErrPostDropped) {
		t.Fatalf("err = %v, want ErrPostDropped", err)
	}
	if !strings.Contains(err.Error(), "station_id is required") {
		t.Errorf("err = %q, want the api's envelope message", err)
	}
}

func TestAPIClientPostRetryable5xx(t *testing.T) {
	api := &fakeAPI{postStatus: http.StatusBadGateway}
	srv := httptest.NewServer(api.handler(t))
	t.Cleanup(srv.Close)

	_, err := scrape.NewAPIClient(srv.URL, srv.Client()).Post(
		context.Background(), observations.Observation{StationID: 1, Epoch: 1})
	if !errors.Is(err, scrape.ErrPostRetryable) {
		t.Fatalf("err = %v, want ErrPostRetryable", err)
	}
	if !strings.Contains(err.Error(), "status 502") {
		t.Errorf("err = %q, want the status code", err)
	}
}

func TestAPIClientPostTransportError(t *testing.T) {
	// a closed port: the transport error wraps ErrPostRetryable
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	base := srv.URL
	srv.Close()

	_, err := scrape.NewAPIClient(base, http.DefaultClient).Post(
		context.Background(), observations.Observation{StationID: 1, Epoch: 1})
	if !errors.Is(err, scrape.ErrPostRetryable) {
		t.Errorf("err = %v, want ErrPostRetryable", err)
	}
}

func ptr(f float64) *float64 { return &f }
