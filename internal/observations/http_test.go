package observations_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"windigo/internal/observations"
)

// fakeStore is the handler-test stand-in for the Store interface: canned
// outputs and errors, recorded inputs. Handlers are tested against this —
// db-less by contract.
type fakeStore struct {
	createOut  observations.Observation
	createMade bool
	createErr  error
	queryOut   []observations.Observation
	queryErr   error
	gotCreate  observations.Observation
	gotCreateN int
	gotFilter  observations.Filter
	gotFilterN int
}

func (f *fakeStore) Create(_ context.Context, o observations.Observation) (observations.Observation, bool, error) {
	f.gotCreate = o
	f.gotCreateN++
	return f.createOut, f.createMade, f.createErr
}

func (f *fakeStore) Query(_ context.Context, flt observations.Filter) ([]observations.Observation, error) {
	f.gotFilter = flt
	f.gotFilterN++
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return f.queryOut, nil
}

// doRequest exercises the mounted mux, not the handlers directly — the
// patterns are part of the tested surface: route drift shows up as a test
// failure, not as a silent API change.
func doRequest(t *testing.T, st observations.Store, method, path, body string) *http.Response {
	t.Helper()

	mux := http.NewServeMux()
	observations.Routes(mux, st)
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

// rawBody drains and returns the response body as raw bytes — for asserts
// on the exact wire bytes (key presence, key absence).
func rawBody(t *testing.T, res *http.Response) []byte {
	t.Helper()
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return b
}

func TestPostCreatesAndEchoes(t *testing.T) {
	stored := observations.Observation{StationID: 7, Epoch: 100}
	st := &fakeStore{createOut: stored, createMade: true}
	res := doRequest(t, st, http.MethodPost, "/v1/observations", `{
		"station_id": 7, "epoch": 100, "wind_speed": 12.4, "raw": "full payload"
	}`)

	if res.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", res.StatusCode)
	}
	body := rawBody(t, res)
	var got observations.Observation
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	if got.StationID != 7 || got.Epoch != 100 {
		t.Errorf("echo = %+v, want the stored row", got)
	}
	// Raw is stored but never on the wire: the response carries only the
	// parsed fields.
	if strings.Contains(string(body), `"raw"`) {
		t.Errorf("echo = %s, want no raw key — parsed fields only", body)
	}

	// What reached the store carries the body's fields.
	in := st.gotCreate
	if in.StationID != 7 || in.Epoch != 100 ||
		in.WindSpeed == nil || *in.WindSpeed != 12.4 ||
		in.Raw == nil || *in.Raw != "full payload" {
		t.Errorf("store got %+v, want the body's fields", in)
	}
}

func TestPostRetryFoldsTo200(t *testing.T) {
	// The lost-ack retry, handler side: the store reports the fold and
	// hands back the existing row — 200, not 201.
	stored := observations.Observation{StationID: 7, Epoch: 100, WindSpeed: ptr(10)}
	st := &fakeStore{createOut: stored, createMade: false}
	res := doRequest(t, st, http.MethodPost, "/v1/observations",
		`{"station_id": 7, "epoch": 100, "wind_speed": 12.4}`)

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	var got observations.Observation
	decodeBody(t, res, &got)
	if got.WindSpeed == nil || *got.WindSpeed != 10 {
		t.Errorf("body = %+v, want the existing stored row", got)
	}
}

func TestPostMissingStationID(t *testing.T) {
	res := doRequest(t, &fakeStore{}, http.MethodPost, "/v1/observations", `{"epoch": 100}`)

	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", res.StatusCode)
	}
	var got errorBody
	decodeBody(t, res, &got)
	if !strings.Contains(got.Error, "station_id") {
		t.Errorf("error = %q, want it to name the missing station_id", got.Error)
	}
}

func TestPostMissingEpoch(t *testing.T) {
	res := doRequest(t, &fakeStore{}, http.MethodPost, "/v1/observations", `{"station_id": 7}`)

	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", res.StatusCode)
	}
	var got errorBody
	decodeBody(t, res, &got)
	if !strings.Contains(got.Error, "epoch") {
		t.Errorf("error = %q, want it to name the missing epoch", got.Error)
	}
}

func TestPostZeroEpoch(t *testing.T) {
	// "epoch": 0 is rejected the same as absent — zero is the absence of
	// a value, not a value.
	res := doRequest(t, &fakeStore{}, http.MethodPost, "/v1/observations",
		`{"station_id": 7, "epoch": 0}`)

	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", res.StatusCode)
	}
}

func TestPostNullMeasuredFields(t *testing.T) {
	// Absent measured keys mean "no reading": the store receives nil
	// pointers, which the schema stores as NULL.
	st := &fakeStore{createOut: observations.Observation{StationID: 7, Epoch: 100}, createMade: true}
	res := doRequest(t, st, http.MethodPost, "/v1/observations", `{"station_id": 7, "epoch": 100}`)

	if res.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201", res.StatusCode)
	}
	in := st.gotCreate
	if in.WindDir != nil || in.WindSpeed != nil || in.WindGust != nil ||
		in.Temp != nil || in.Pressure != nil || in.Humidity != nil ||
		in.Precip != nil || in.Raw != nil {
		t.Errorf("store got %+v, want nil measured pointers", in)
	}
}

func TestPostMalformedBody(t *testing.T) {
	res := doRequest(t, &fakeStore{}, http.MethodPost, "/v1/observations", `{"station_id": `)

	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", res.StatusCode)
	}
}

func TestPostUnknownStation(t *testing.T) {
	// The store's wrapped sentinel carries the real message naming the
	// id — the client never sees a bare constraint string.
	st := &fakeStore{createErr: fmt.Errorf("%w: id 4242", observations.ErrNoStation)}
	res := doRequest(t, st, http.MethodPost, "/v1/observations", `{"station_id": 4242, "epoch": 100}`)

	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", res.StatusCode)
	}
	var got errorBody
	decodeBody(t, res, &got)
	if !strings.Contains(got.Error, "4242") {
		t.Errorf("error = %q, want it to name the station id", got.Error)
	}
}

func TestPostStoreFailureIs500(t *testing.T) {
	// Anything not a sentinel is a server fault: logged in full, returned
	// without internals — the body says "internal error", never the cause.
	st := &fakeStore{createErr: errors.New("disk on fire")}
	res := doRequest(t, st, http.MethodPost, "/v1/observations", `{"station_id": 7, "epoch": 100}`)

	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", res.StatusCode)
	}
	var got errorBody
	decodeBody(t, res, &got)
	if got.Error != "internal error" {
		t.Errorf("error = %q, want the generic message (internals stay in the log)", got.Error)
	}
}

func TestQueryDefaults(t *testing.T) {
	// No params: nil station filter, unbounded window, the default limit,
	// newest first — the no-params default is desc.
	st := &fakeStore{queryOut: nil}
	res := doRequest(t, st, http.MethodGet, "/v1/observations", "")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	f := st.gotFilter
	if f.StationID != nil || f.Since != nil || f.Until != nil {
		t.Errorf("filter = %+v, want no window conditions", f)
	}
	if f.Limit != 1000 {
		t.Errorf("limit = %d, want the default 1000", f.Limit)
	}
	if !f.Desc {
		t.Errorf("desc = %v, want true (newest first by default)", f.Desc)
	}

	// An empty result is an empty array, not JSON null.
	var got []observations.Observation
	decodeBody(t, res, &got)
	if got == nil {
		t.Error("body decoded to nil — want an empty array, not null")
	}
}

func TestQueryParsesWindow(t *testing.T) {
	st := &fakeStore{}
	res := doRequest(t, st, http.MethodGet, "/v1/observations?station_id=7&since=100&until=200", "")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	f := st.gotFilter
	if f.StationID == nil || *f.StationID != 7 ||
		f.Since == nil || *f.Since != 100 ||
		f.Until == nil || *f.Until != 200 {
		t.Errorf("filter = %+v, want {7, 100, 200}", f)
	}
}

func TestQueryLimitClamped(t *testing.T) {
	// Over the cap: clamped silently — the cap bounds the scan rather
	// than rejecting the caller.
	st := &fakeStore{}
	res := doRequest(t, st, http.MethodGet, "/v1/observations?limit=999999", "")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if st.gotFilter.Limit != 10000 {
		t.Errorf("limit = %d, want clamped to 10000", st.gotFilter.Limit)
	}
}

func TestQueryLimitInvalid(t *testing.T) {
	tests := []struct {
		name  string
		limit string
	}{
		{"unparsable", "abc"},
		{"zero", "0"},
		{"negative", "-5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := doRequest(t, &fakeStore{}, http.MethodGet, "/v1/observations?limit="+tt.limit, "")
			if res.StatusCode != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", res.StatusCode)
			}
		})
	}
}

func TestQueryOrderParam(t *testing.T) {
	// order=asc|desc flips the direction; absent means the desc default.
	tests := []struct {
		name  string
		query string
		want  bool
	}{
		{"desc", "order=desc", true},
		{"asc", "order=asc", false},
		{"absent", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := &fakeStore{}
			path := "/v1/observations"
			if tt.query != "" {
				path += "?" + tt.query
			}
			res := doRequest(t, st, http.MethodGet, path, "")
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", res.StatusCode)
			}
			if st.gotFilter.Desc != tt.want {
				t.Errorf("desc = %v, want %v", st.gotFilter.Desc, tt.want)
			}
		})
	}
}

func TestQueryMalformedParams(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{"bad station_id", "station_id=abc"},
		{"bad since", "since=abc"},
		{"bad until", "until=abc"},
		{"bad order", "order=bas"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := doRequest(t, &fakeStore{}, http.MethodGet, "/v1/observations?"+tt.query, "")
			if res.StatusCode != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", res.StatusCode)
			}
		})
	}
}

func TestMethodMismatchAndUnknownPath(t *testing.T) {
	// ServeMux enforces method and path: no edit/delete routes are
	// mounted (history is append-only), and the expressible-as-window
	// /latest shortcut stays deliberately unmounted.
	tests := []struct {
		name   string
		method string
		path   string
		want   int
	}{
		{"put observations", http.MethodPut, "/v1/observations", http.StatusMethodNotAllowed},
		{"delete observations", http.MethodDelete, "/v1/observations", http.StatusMethodNotAllowed},
		{"patch observations", http.MethodPatch, "/v1/observations", http.StatusMethodNotAllowed},
		{"latest shortcut", http.MethodGet, "/v1/observations/latest", http.StatusNotFound},
		{"unknown root", http.MethodGet, "/v1/observationz", http.StatusNotFound},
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

// ptr is a compact float-pointer constructor for expected rows.
func ptr(v float64) *float64 { return &v }
