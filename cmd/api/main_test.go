package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// stationJSON mirrors the stations wire shape — snake_case keys, epoch
// seconds — for decoding responses. Decoding tests the contract rather
// than trusting struct names.
type stationJSON struct {
	ID        int64  `json:"id"`
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	SourceURL string `json:"source_url"`
	Active    bool   `json:"active"`
	LastOKAt  *int64 `json:"last_ok_at"`
}

// wireTemp in wiring uses a throwaway SQLite file in a t.TempDir, so tests get
// the real open+migrate path, not a mock.
func wireTemp(t *testing.T) (http.Handler, func() error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "windigo.db")
	handler, closeDB, err := wire(path)
	if err != nil {
		t.Fatalf("wire %s: %v", path, err)
	}
	return handler, closeDB
}

func TestWireRoutes(t *testing.T) {
	handler, closeDB := wireTemp(t)
	defer func() { _ = closeDB() }()

	tests := []struct {
		name          string
		method        string
		path          string
		wantStatus    int
		wantEmptyBody bool
	}{
		{"live probe is a bare 204", "GET", "/v1/health/live", http.StatusNoContent, true},
		{"method mismatch", "POST", "/v1/health/live", http.StatusMethodNotAllowed, false},
		{"stations list on a fresh db", "GET", "/v1/stations", http.StatusOK, false},
		{"stations method mismatch", "DELETE", "/v1/stations", http.StatusMethodNotAllowed, false},
		{"unknown path", "GET", "/nope", http.StatusNotFound, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, httptest.NewRequest(tt.method, tt.path, nil))

			if res.Code != tt.wantStatus {
				t.Fatalf("got status %d, want %d", res.Code, tt.wantStatus)
			}
			if !tt.wantEmptyBody {
				return
			}
			// Assert emptiness by draining: recorder ContentLength is -1 until
			// serialization, so it cannot say "empty".
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if len(body) != 0 {
				t.Fatalf("body not empty: %q", body)
			}
		})
	}
}

// TestWireReady probes ready end-to-end on real sqlite: the wired db
// dependency (Required: true) pings the open connection and reports ok.
func TestWireReady(t *testing.T) {
	handler, closeDB := wireTemp(t)
	defer func() { _ = closeDB() }()

	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest("GET", "/v1/health/ready", nil))

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (live db)", res.Code)
	}
	var got map[string]struct {
		Status   string `json:"status"`
		Required bool   `json:"required"`
		Error    string `json:"error"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode ready body: %v", err)
	}
	db, ok := got["db"]
	if !ok || db.Status != "ok" || !db.Required || db.Error != "" {
		t.Errorf("body = %+v, want db {status: ok, required: true, no error}", got)
	}
}

// TestWireStationsRoundTrip walks the stations surface end-to-end on real
// sqlite: create → read → full-replace edit, plus the failure codes
// (conflict, missing id, malformed id) — registration mistakes cannot hide
// behind the module's fake-store tests.
func TestWireStationsRoundTrip(t *testing.T) {
	handler, closeDB := wireTemp(t)
	defer func() { _ = closeDB() }()

	do := func(method, path, body string) *http.Response {
		t.Helper()
		res := httptest.NewRecorder()
		var reqBody io.Reader
		if body != "" {
			reqBody = strings.NewReader(body)
		}
		handler.ServeHTTP(res, httptest.NewRequest(method, path, reqBody))
		return res.Result()
	}

	// POST: created row echoed with its store-assigned id.
	createdBody := `{"slug": "rcm", "name": "regata club monaco",
		"source_url": "https://example.com/current", "source_type": "wp_weather_station",
		"lat": 43.7384, "lon": 7.4246}`
	res := do("POST", "/v1/stations", createdBody)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("POST status = %d, want 201", res.StatusCode)
	}
	var created stationJSON
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatalf("decode create echo: %v", err)
	}
	_ = res.Body.Close()
	if created.ID == 0 {
		t.Fatalf("create echo = %+v, want a store-assigned id", created)
	}

	// GET {id}: the row is there.
	res = do("GET", fmt.Sprintf("/v1/stations/%d", created.ID), "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", res.StatusCode)
	}
	var got stationJSON
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatalf("decode get body: %v", err)
	}
	_ = res.Body.Close()
	if got.Slug != "rcm" || got.Name != "regata club monaco" {
		t.Errorf("GET body = %+v, want the created row", got)
	}

	// PUT: full-replace edit keeps the slug and clears what it omits.
	res = do("PUT", fmt.Sprintf("/v1/stations/%d", created.ID), `{"slug": "rcm", "name": "renamed", "active": true}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200", res.StatusCode)
	}
	var replaced stationJSON
	if err := json.NewDecoder(res.Body).Decode(&replaced); err != nil {
		t.Fatalf("decode put body: %v", err)
	}
	_ = res.Body.Close()
	if replaced.Name != "renamed" || !replaced.Active || replaced.SourceURL != "" {
		t.Errorf("PUT body = %+v, want renamed/active with omitted fields cleared", replaced)
	}

	// Slug conflict: the schema's UNIQUE surfaces as 400.
	res = do("POST", "/v1/stations", `{"slug": "rcm"}`)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("duplicate POST status = %d, want 400", res.StatusCode)
	}
	_ = res.Body.Close()

	// Missing and malformed ids.
	res = do("GET", "/v1/stations/4242", "")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("missing GET status = %d, want 404", res.StatusCode)
	}
	_ = res.Body.Close()
	res = do("GET", "/v1/stations/abc", "")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed GET status = %d, want 400", res.StatusCode)
	}
	_ = res.Body.Close()
}

func TestWireMigratesIdempotently(t *testing.T) {
	// The API migrates at open, and goose migrations must tolerate an already
	// current schema — otherwise a second boot is fatal.
	path := filepath.Join(t.TempDir(), "windigo.db")

	for _, label := range []string{"first open", "second open"} {
		_, closeDB, err := wire(path)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if err := closeDB(); err != nil {
			t.Fatalf("%s: close: %v", label, err)
		}
	}
}

func TestWireFailsFast(t *testing.T) {
	// A directory is not a database: wired eagerly at startup, this must fail
	// with an error rather than limp into serving.
	handler, closeDB, err := wire(t.TempDir())
	if err == nil {
		_ = closeDB()
		t.Fatal("wire on a directory path succeeded, want fail-fast error")
	}
	if handler != nil || closeDB != nil {
		t.Fatal("on error, wire must return nil handler and nil close")
	}
}
