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
		{"observations query on a fresh db", "GET", "/v1/observations", http.StatusOK, false},
		{"observations method mismatch", "DELETE", "/v1/observations", http.StatusMethodNotAllowed, false},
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

// observationJSON mirrors the observations wire shape — only the fields
// the asserts need, measured fields as pointers.
type observationJSON struct {
	StationID int64    `json:"station_id"`
	Epoch     int64    `json:"epoch"`
	WindSpeed *float64 `json:"wind_speed"`
	Raw       *string  `json:"raw"`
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

// TestWireObservationsRoundTrip walks the observations surface end-to-end
// on real sqlite: append → lost-ack retry folding to 200 → windowed
// queries → the failure codes — registration mistakes cannot hide behind
// the module's fake-store tests.
func TestWireObservationsRoundTrip(t *testing.T) {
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

	// The observation's station: POST a real one first.
	res := do("POST", "/v1/stations", `{"slug": "rcm", "name": "regata club monaco"}`)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("station POST status = %d, want 201", res.StatusCode)
	}
	var station stationJSON
	if err := json.NewDecoder(res.Body).Decode(&station); err != nil {
		t.Fatalf("decode station echo: %v", err)
	}
	_ = res.Body.Close()

	const epoch = int64(1700000000)

	// POST: created row echoed (parsed fields only — raw is stored, not
	// returned).
	res = do("POST", "/v1/observations", fmt.Sprintf(
		`{"station_id": %d, "epoch": %d, "wind_speed": 12.4, "raw": "payload one"}`, station.ID, epoch))
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("POST status = %d, want 201", res.StatusCode)
	}
	var created observationJSON
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatalf("decode create echo: %v", err)
	}
	_ = res.Body.Close()
	if created.StationID != station.ID || created.Epoch != epoch {
		t.Errorf("create echo = %+v, want station %d epoch %d", created, station.ID, epoch)
	}

	// Re-POST the identical body: the lost-ack retry folds to 200 and the
	// stored row comes back — end to end on real sqlite.
	res = do("POST", "/v1/observations", fmt.Sprintf(
		`{"station_id": %d, "epoch": %d, "wind_speed": 12.4, "raw": "payload one"}`, station.ID, epoch))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("retry POST status = %d, want 200", res.StatusCode)
	}
	var folded observationJSON
	if err := json.NewDecoder(res.Body).Decode(&folded); err != nil {
		t.Fatalf("decode fold echo: %v", err)
	}
	_ = res.Body.Close()
	// The raw line is stored but never echoed: responses carry only the
	// parsed fields, so the decoded Raw pointer stays nil.
	if folded.WindSpeed == nil || *folded.WindSpeed != 12.4 || folded.Raw != nil {
		t.Errorf("fold echo = %+v, want the stored row's parsed fields (no raw on the wire)", folded)
	}

	// A second observation, one minute later.
	if res = do("POST", "/v1/observations", fmt.Sprintf(
		`{"station_id": %d, "epoch": %d, "wind_speed": 13.1}`, station.ID, epoch+60)); res.StatusCode != http.StatusCreated {
		t.Fatalf("second POST status = %d, want 201", res.StatusCode)
	}
	_ = res.Body.Close()

	// Windowed read: since inclusive, until exclusive — exactly one row.
	res = do("GET", fmt.Sprintf("/v1/observations?station_id=%d&since=%d&until=%d", station.ID, epoch, epoch+60), "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("windowed GET status = %d, want 200", res.StatusCode)
	}
	var window []observationJSON
	if err := json.NewDecoder(res.Body).Decode(&window); err != nil {
		t.Fatalf("decode window body: %v", err)
	}
	_ = res.Body.Close()
	if len(window) != 1 || window[0].Epoch != epoch {
		t.Errorf("window = %+v, want exactly the first observation", window)
	}

	// Limited read: with the newest-first default, one row means the
	// latest one recorded.
	res = do("GET", fmt.Sprintf("/v1/observations?station_id=%d&limit=1", station.ID), "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("limited GET status = %d, want 200", res.StatusCode)
	}
	var limited []observationJSON
	if err := json.NewDecoder(res.Body).Decode(&limited); err != nil {
		t.Fatalf("decode limited body: %v", err)
	}
	_ = res.Body.Close()
	if len(limited) != 1 || limited[0].Epoch != epoch+60 {
		t.Errorf("limited = %+v, want the newest observation", limited)
	}

	// order=asc flips it: the oldest row comes back — the param reaches
	// the store end-to-end.
	res = do("GET", fmt.Sprintf("/v1/observations?station_id=%d&order=asc&limit=1", station.ID), "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("asc limited GET status = %d, want 200", res.StatusCode)
	}
	var oldest []observationJSON
	if err := json.NewDecoder(res.Body).Decode(&oldest); err != nil {
		t.Fatalf("decode asc limited body: %v", err)
	}
	_ = res.Body.Close()
	if len(oldest) != 1 || oldest[0].Epoch != epoch {
		t.Errorf("asc limited = %+v, want the oldest observation", oldest)
	}

	// Unknown station: the store's sentinel surfaces as a 400 naming it.
	res = do("POST", "/v1/observations", `{"station_id": 4242, "epoch": 100}`)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown-station POST status = %d, want 400", res.StatusCode)
	}
	var errBody struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(res.Body).Decode(&errBody); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	_ = res.Body.Close()
	if !strings.Contains(errBody.Error, "4242") {
		t.Errorf("error = %q, want it to name the station id", errBody.Error)
	}

	// Missing epoch: the handler's 400, the store never sees it.
	res = do("POST", "/v1/observations", fmt.Sprintf(`{"station_id": %d}`, station.ID))
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing-epoch POST status = %d, want 400", res.StatusCode)
	}
	_ = res.Body.Close()

	// Malformed query param: 400.
	res = do("GET", "/v1/observations?station_id=abc", "")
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
