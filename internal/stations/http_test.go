package stations_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"windigo/internal/stations"
)

// fakeStore is the handler-test stand-in for the Store interface: canned
// outputs and errors, recorded inputs. Handlers are tested against this —
// db-less by contract.
type fakeStore struct {
	listOut   []stations.Station
	listErr   error
	getOut    stations.Station
	getErr    error
	createOut stations.Station
	createErr error
	updateOut stations.Station
	updateErr error

	// recorded inputs, for asserting what each handler passed through.
	gotCreate   stations.Station
	gotUpdateID int64
	gotUpdate   stations.Station
}

func (f *fakeStore) List(context.Context) ([]stations.Station, error) {
	return f.listOut, f.listErr
}

func (f *fakeStore) Get(_ context.Context, id int64) (stations.Station, error) {
	if f.getErr == nil {
		return f.getOut, nil
	}
	return stations.Station{}, f.getErr
}

func (f *fakeStore) Create(_ context.Context, s stations.Station) (stations.Station, error) {
	f.gotCreate = s
	return f.createOut, f.createErr
}

func (f *fakeStore) Update(_ context.Context, id int64, s stations.Station) (stations.Station, error) {
	f.gotUpdateID = id
	f.gotUpdate = s
	return f.updateOut, f.updateErr
}

// doRequest exercises the mounted mux, not the handlers directly — the
// patterns are part of the tested surface: route drift shows up as a test
// failure, not as a silent API change.
func doRequest(t *testing.T, st stations.Store, method, path, body string) *http.Response {
	t.Helper()

	mux := http.NewServeMux()
	stations.Routes(mux, st)
	var reqBody io.Reader
	if body != "" {
		reqBody = strings.NewReader(body)
	}
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, httptest.NewRequest(method, path, reqBody))
	return res.Result()
}

// decodeBody parses a response body into v — decoding (rather than string
// matching) tests the JSON contract, snake_case keys included.
func decodeBody(t *testing.T, res *http.Response, v any) {
	t.Helper()
	defer func() { _ = res.Body.Close() }()

	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
}

// errorBody mirrors the fixed error envelope {"error": "..."}.
type errorBody struct {
	Error string `json:"error"`
}

func TestListStations(t *testing.T) {
	st := &fakeStore{listOut: []stations.Station{rcm()}}
	res := doRequest(t, st, http.MethodGet, "/v1/stations", "")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	var got []stations.Station
	decodeBody(t, res, &got)
	if len(got) != 1 || got[0].Slug != "rcm" || got[0].Name != "regata club monaco" {
		t.Errorf("body = %+v, want one rcm station", got)
	}
}

func TestListStationsEmpty(t *testing.T) {
	// An empty table is an empty array, not JSON null — a list is always
	// a body its consumers can range over without a nil check.
	res := doRequest(t, &fakeStore{}, http.MethodGet, "/v1/stations", "")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	var got []stations.Station
	decodeBody(t, res, &got)
	if got == nil {
		t.Error("body decoded to nil — want an empty array, not null")
	}
}

func TestPostCreatesAndEchoes(t *testing.T) {
	st := &fakeStore{createOut: rcm()} // the store's echo carries the assigned id
	res := doRequest(t, st, http.MethodPost, "/v1/stations", `{
		"slug": "rcm", "name": "regata club monaco",
		"source_url": "https://example.com/current", "source_type": "wp_weather_station",
		"lat": 43.7384, "lon": 7.4246, "active": true,
		"id": 999, "last_ok_at": 1700000000
	}`)

	if res.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", res.StatusCode)
	}
	var got stations.Station
	decodeBody(t, res, &got)
	if got.Slug != "rcm" || got.Name != "regata club monaco" {
		t.Errorf("echo = %+v, want the created row", got)
	}

	// What reached the store: the write-body fields, nothing else — id is
	// the store's to assign and last_ok_at is server-owned, so neither
	// may travel from body to store.
	in := st.gotCreate
	if in.ID != 0 {
		t.Errorf("store got id %d from the body — ids are store-assigned", in.ID)
	}
	if in.LastOKAt != nil {
		t.Errorf("store got last_ok_at %d from the body — server-owned field", *in.LastOKAt)
	}
	if in.Slug != "rcm" || in.Lat == nil || *in.Lat != 43.7384 || !in.Active {
		t.Errorf("store got %+v, want the body's editable fields", in)
	}
}

func TestPostDefaultsActive(t *testing.T) {
	// A fresh create defaults to active: a station is explicitly marked
	// inactive, it does not start invisible to the scraper by omission.
	st := &fakeStore{createOut: rcm()}
	res := doRequest(t, st, http.MethodPost, "/v1/stations", `{"slug": "rcm"}`)

	if res.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", res.StatusCode)
	}
	if !st.gotCreate.Active {
		t.Error("store got active=false, want the default true")
	}
}

func TestPostExplicitInactive(t *testing.T) {
	st := &fakeStore{createOut: rcm()}
	res := doRequest(t, st, http.MethodPost, "/v1/stations", `{"slug": "rcm", "active": false}`)

	if res.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", res.StatusCode)
	}
	if st.gotCreate.Active {
		t.Error("store got active=true, want the explicit false honored")
	}
}

func TestPostMissingSlug(t *testing.T) {
	// Validation is the handler's 400, not the store's — the store never
	// sees a blank slug.
	st := &fakeStore{}
	res := doRequest(t, st, http.MethodPost, "/v1/stations", `{"name": "no slug"}`)

	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", res.StatusCode)
	}
	var got errorBody
	decodeBody(t, res, &got)
	if !strings.Contains(got.Error, "slug") {
		t.Errorf("error = %q, want it to name the missing slug", got.Error)
	}
}

func TestPostMalformedBody(t *testing.T) {
	st := &fakeStore{}
	res := doRequest(t, st, http.MethodPost, "/v1/stations", `{"slug": `)

	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", res.StatusCode)
	}
}

func TestPostSlugConflict(t *testing.T) {
	// The schema's UNIQUE, wrapped by the store into ErrConflict, mapped
	// here to a 400 with the constraint message — not a 500.
	st := &fakeStore{createErr: stations.ErrConflict}
	res := doRequest(t, st, http.MethodPost, "/v1/stations", `{"slug": "rcm"}`)

	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", res.StatusCode)
	}
	var got errorBody
	decodeBody(t, res, &got)
	if got.Error == "" {
		t.Error("conflict error body empty — want the wrapped message")
	}
}

func TestGetStation(t *testing.T) {
	st := &fakeStore{getOut: rcm()}
	res := doRequest(t, st, http.MethodGet, "/v1/stations/7", "")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	var got stations.Station
	decodeBody(t, res, &got)
	if got.Slug != "rcm" {
		t.Errorf("body = %+v, want the rcm row", got)
	}
}

func TestGetMissingStation(t *testing.T) {
	st := &fakeStore{getErr: stations.ErrNotFound}
	res := doRequest(t, st, http.MethodGet, "/v1/stations/4242", "")

	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", res.StatusCode)
	}
}

func TestGetMalformedID(t *testing.T) {
	// "abc" names no station — the caller's 400, not the store's 404.
	res := doRequest(t, &fakeStore{}, http.MethodGet, "/v1/stations/abc", "")

	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", res.StatusCode)
	}
}

func TestPutReplacesStation(t *testing.T) {
	st := &fakeStore{updateOut: rcm()}
	res := doRequest(t, st, http.MethodPut, "/v1/stations/7", `{"slug": "rcm", "active": true}`)

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if st.gotUpdateID != 7 {
		t.Errorf("store got id %d, want 7 from the URL", st.gotUpdateID)
	}
}

func TestPutClearsOmittedFields(t *testing.T) {
	// Full-replace at the handler layer: the body only carried a slug, so
	// everything else — including active — is false/empty going into the
	// store. Missing means clear it.
	st := &fakeStore{updateOut: rcm()}
	res := doRequest(t, st, http.MethodPut, "/v1/stations/7", `{"slug": "rcm"}`)

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	in := st.gotUpdate
	if in.Name != "" || in.SourceURL != "" || in.SourceType != "" ||
		in.Lat != nil || in.Lon != nil || in.Active {
		t.Errorf("store got %+v, want omitted fields cleared", in)
	}
	if in.LastOKAt != nil {
		t.Errorf("store got last_ok_at %d from the body — server-owned field", *in.LastOKAt)
	}
}

func TestPutMissingStation(t *testing.T) {
	st := &fakeStore{updateErr: stations.ErrNotFound}
	res := doRequest(t, st, http.MethodPut, "/v1/stations/4242", `{"slug": "rcm"}`)

	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", res.StatusCode)
	}
}

func TestPutSlugConflict(t *testing.T) {
	st := &fakeStore{updateErr: stations.ErrConflict}
	res := doRequest(t, st, http.MethodPut, "/v1/stations/7", `{"slug": "taken"}`)

	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", res.StatusCode)
	}
}

func TestStoreFailureIs500(t *testing.T) {
	// Anything not a sentinel is a server fault: logged in full, returned
	// without internals — the body says "internal error", never the cause.
	st := &fakeStore{getErr: errors.New("disk on fire")}
	res := doRequest(t, st, http.MethodGet, "/v1/stations/7", "")

	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", res.StatusCode)
	}
	var got errorBody
	decodeBody(t, res, &got)
	if got.Error != "internal error" {
		t.Errorf("error = %q, want the generic message (internals stay in the log)", got.Error)
	}
}

func TestMethodMismatchAndUnknownPath(t *testing.T) {
	// ServeMux enforces method and path: DELETE and PATCH are deliberately
	// unmounted, unknown paths 404.
	tests := []struct {
		name   string
		method string
		path   string
		want   int
	}{
		{"delete station", http.MethodDelete, "/v1/stations/7", http.StatusMethodNotAllowed},
		{"patch station", http.MethodPatch, "/v1/stations/7", http.StatusMethodNotAllowed},
		{"unknown group path", http.MethodGet, "/v1/stations/7/history", http.StatusNotFound},
		{"unknown root", http.MethodGet, "/v1/nope", http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := doRequest(t, &fakeStore{}, tt.method, tt.path, "{}")
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode != tt.want {
				t.Errorf("status = %d, want %d", res.StatusCode, tt.want)
			}
		})
	}
}
