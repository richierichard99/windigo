package health_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"windigo/internal/health"
)

// request exercises the mounted mux, not the handler directly — the route
// patterns are part of the tested surface: route drift shows up as a test
// failure, not as a silent API change. Deps default to none (live wires
// zero pingers); ready tests mount whatever they probe.
func request(t *testing.T, method, path string, deps ...health.Dependency) *http.Response {
	t.Helper()

	mux := http.NewServeMux()
	health.Routes(mux, deps...)
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, httptest.NewRequest(method, path, nil))
	return res.Result()
}

// fakePinger answers every ping with err (nil = healthy).
type fakePinger struct {
	err error
}

func (f fakePinger) PingContext(context.Context) error { return f.err }

// deadlinePinger records what the handler granted the ping and returns
// immediately — the deadline contract is checkable without waiting one out.
type deadlinePinger struct {
	sawDeadline bool
	headroom    time.Duration
}

func (d *deadlinePinger) PingContext(ctx context.Context) error {
	deadline, ok := ctx.Deadline()
	d.sawDeadline = ok
	if ok {
		d.headroom = time.Until(deadline)
	}
	return nil
}

// depStatus mirrors one entry of the ready payload.
type depStatus struct {
	Status   string `json:"status"`
	Required bool   `json:"required"`
	Error    string `json:"error,omitempty"`
}

// decodeReady parses the ready body. Decoding (rather than string
// comparison) tests the contract — names as keys, the three fields — and
// stays indifferent to encoding details.
func decodeReady(t *testing.T, res *http.Response) map[string]depStatus {
	t.Helper()

	var got map[string]depStatus
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatalf("decode ready body: %v", err)
	}
	return got
}

func TestLive(t *testing.T) {
	res := request(t, http.MethodGet, "/v1/health/live")
	defer func() { _ = res.Body.Close() }() // memory buffer

	if res.StatusCode != http.StatusNoContent {
		t.Errorf("status = %d, want 204", res.StatusCode)
	}
	// The body is deliberately empty (and no Content-Type is set to
	// mislead): the probe's status code is its whole report.
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if len(body) != 0 {
		t.Errorf("body = %q, want empty (204 says it all)", body)
	}
}

func TestLiveWrongMethod(t *testing.T) {
	// ServeMux enforces the method: POST on a GET-only pattern is 405.
	res := request(t, http.MethodPost, "/v1/health/live")
	defer func() { _ = res.Body.Close() }() // memory buffer

	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", res.StatusCode)
	}
}

// TestReadyStatusAndBody covers the ready endpoint's core contract over a
// table: for each dependency configuration, the status code and the body
// (code 200 iff no required dep is down; the ping error travels verbatim).
func TestReadyStatusAndBody(t *testing.T) {
	tests := []struct {
		name     string
		deps     []health.Dependency
		wantCode int
		wantBody map[string]depStatus
	}{
		{
			name:     "all up",
			deps:     []health.Dependency{{Name: "db", Pinger: fakePinger{}, Required: true}},
			wantCode: http.StatusOK,
			wantBody: map[string]depStatus{
				"db": {Status: "ok", Required: true},
			},
		},
		{
			name: "required down is not ready",
			deps: []health.Dependency{{Name: "db", Pinger: fakePinger{err: errors.New("disk on fire")}, Required: true}},
			// 503, not 500: not ready is a k8s-conventional unavailability,
			// not a server fault.
			wantCode: http.StatusServiceUnavailable,
			wantBody: map[string]depStatus{
				"db": {Status: "unavailable", Required: true, Error: "disk on fire"},
			},
		},
		{
			name: "optional down is degraded, still ready",
			deps: []health.Dependency{{Name: "scraper", Pinger: fakePinger{err: errors.New("stale: last success 1872s ago")}, Required: false}},
			// Degraded, not dead: still 200, with the failure visible in
			// the body for whoever is watching.
			wantCode: http.StatusOK,
			wantBody: map[string]depStatus{
				"scraper": {Status: "unavailable", Required: false, Error: "stale: last success 1872s ago"},
			},
		},
		{
			name: "required up, optional down",
			deps: []health.Dependency{
				{Name: "db", Pinger: fakePinger{}, Required: true},
				{Name: "scraper", Pinger: fakePinger{err: errors.New("stale")}, Required: false},
			},
			wantCode: http.StatusOK,
			wantBody: map[string]depStatus{
				"db":      {Status: "ok", Required: true},
				"scraper": {Status: "unavailable", Required: false, Error: "stale"},
			},
		},
		{
			name: "required down wins the code even with optional up",
			deps: []health.Dependency{
				{Name: "db", Pinger: fakePinger{err: errors.New("locked")}, Required: true},
				{Name: "scraper", Pinger: fakePinger{}, Required: false},
			},
			wantCode: http.StatusServiceUnavailable,
			wantBody: map[string]depStatus{
				"db":      {Status: "unavailable", Required: true, Error: "locked"},
				"scraper": {Status: "ok", Required: false},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := request(t, http.MethodGet, "/v1/health/ready", tt.deps...)
			defer func() { _ = res.Body.Close() }() // memory buffer

			if res.StatusCode != tt.wantCode {
				t.Fatalf("status = %d, want %d", res.StatusCode, tt.wantCode)
			}
			if got := decodeReady(t, res); !reflect.DeepEqual(got, tt.wantBody) {
				t.Errorf("body = %+v, want %+v", got, tt.wantBody)
			}
		})
	}
}

func TestReadyPerPingDeadline(t *testing.T) {
	// A hanging dependency must not hang the probe: each ping runs under
	// its own short deadline — 2s, inside k8s's default probe timeout —
	// asserted here by what the pinger was granted, without sleeping.
	p := deadlinePinger{}
	res := request(t, http.MethodGet, "/v1/health/ready",
		health.Dependency{Name: "db", Pinger: &p, Required: true})
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if !p.sawDeadline {
		t.Fatal("ping context carries no deadline — per-dependency timeout missing")
	}
	if p.headroom <= 0 || p.headroom > 2*time.Second {
		t.Errorf("deadline headroom = %v, want a slice of (0, 2s]", p.headroom)
	}
}

func TestReadyWrongMethod(t *testing.T) {
	res := request(t, http.MethodPost, "/v1/health/ready")
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", res.StatusCode)
	}
}

func TestReadyNoDependencies(t *testing.T) {
	// No deps wired: the map is empty, not the JSON "null" a nil map
	// would produce — an empty ready is still a body.
	res := request(t, http.MethodGet, "/v1/health/ready")
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	want := map[string]depStatus{}
	if got := decodeReady(t, res); got == nil || len(got) != 0 {
		t.Errorf("body = %v, want an empty object (not null)", got)
	} else if !reflect.DeepEqual(got, want) {
		t.Errorf("body = %+v, want %+v", got, want)
	}
}

func TestUnknownPath(t *testing.T) {
	res := request(t, http.MethodGet, "/v1/health/nope")
	defer func() { _ = res.Body.Close() }() // memory buffer

	// live and ready are the only mounted patterns; any other path under
	// the group must stay 404.
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", res.StatusCode)
	}
}
