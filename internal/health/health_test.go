package health_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"windigo/internal/health"
)

// request exercises the mounted mux, not the handler directly — the route
// patterns are part of the tested surface: route drift shows up as a test
// failure, not as a silent API change.
func request(t *testing.T, method, path string) *http.Response {
	t.Helper()

	mux := http.NewServeMux()
	health.Routes(mux)
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, httptest.NewRequest(method, path, nil))
	return res.Result()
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

func TestUnknownPath(t *testing.T) {
	res := request(t, http.MethodGet, "/v1/health/ready")
	defer func() { _ = res.Body.Close() }() // memory buffer

	// ready is deliberately deferred (staged, not silently dropped):
	// until its commit it must NOT exist as a route.
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404 (ready not yet mounted)", res.StatusCode)
	}
}
