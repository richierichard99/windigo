// fetch_test.go exercises the fetcher against httptest serving the
// recorded fixtures: the POST call shape, the status failures, the
// bounded body, and the honest user agent.
package portus_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"windigo/internal/portus"
)

// serveFixture stands up a server answering every request with the
// fixture's bytes and the given status.
func serveFixture(t *testing.T, status int, name string) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		if name == "" {
			return
		}
		if _, err := w.Write(loadFixture(t, name)); err != nil {
			t.Errorf("write fixture: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fetcher() *portus.Fetcher {
	return portus.New(&http.Client{})
}

func TestFetchLivePayload(t *testing.T) {
	srv := serveFixture(t, http.StatusOK, "live.json")

	got, err := fetcher().Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(got) != 1 || got[0].Epoch != liveEpoch {
		t.Errorf("got = %+v, want one observation at fecha's epoch", got)
	}
}

func TestFetchSendsPostWindBodyAndHonestUserAgent(t *testing.T) {
	// the call shape their own map app makes: POST with ["WIND"] — a GET
	// answers 405, so the method is part of the contract
	var method, body, contentType, ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		contentType = r.Header.Get("Content-Type")
		ua = r.UserAgent()
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(loadFixture(t, "live.json")); err != nil {
			t.Errorf("write fixture: %v", err)
		}
	}))
	t.Cleanup(srv.Close)

	if _, err := fetcher().Fetch(context.Background(), srv.URL); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if method != http.MethodPost {
		t.Errorf("method = %q, want POST", method)
	}
	if body != `["WIND"]` {
		t.Errorf("body = %q, want [\"WIND\"]", body)
	}
	if contentType != "application/json" {
		t.Errorf("content-type = %q, want application/json", contentType)
	}
	if ua != "windigo-scraper/0.1" {
		t.Errorf("user-agent = %q, want windigo-scraper/0.1", ua)
	}
}

func TestFetch405RouteChange(t *testing.T) {
	// the endpoint is POST-only; a future route change answers 405 to
	// exactly this call — the status line names it
	srv := serveFixture(t, http.StatusMethodNotAllowed, "")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "405") {
		t.Errorf("err = %v, want an error naming the status", err)
	}
}

func TestFetch403BlockPage(t *testing.T) {
	srv := serveFixture(t, http.StatusForbidden, "")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("err = %v, want an error naming the status", err)
	}
}

func TestFetch200WithHTML(t *testing.T) {
	// the shape-change failure mode: a 200 whose body doesn't parse must
	// come back with the body snippet, not a bare decode error
	srv := serveFixture(t, http.StatusOK, "shapechange.html")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("fetch of an html page succeeded, want parse error")
	}
	if !strings.Contains(err.Error(), "temporalmente no disponible") {
		t.Errorf("err = %q, want it to carry a body snippet", err)
	}
}

func TestFetch200EmptyBody(t *testing.T) {
	// the empty-source failure mode: a 200 serving zero bytes is its own
	// named cause, not a parse error — there is no body to snippet
	srv := serveFixture(t, http.StatusOK, "")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("fetch of an empty 200 succeeded, want an error")
	}
	if !errors.Is(err, portus.ErrEmptyBody) {
		t.Errorf("err = %v, want it to wrap ErrEmptyBody", err)
	}
}

func TestFetchBodyOverBound(t *testing.T) {
	// over the 1 MiB bound is an error, never a silent truncation
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("a", 1<<20+10))
	}))
	t.Cleanup(srv.Close)

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "exceeds 1048576 bytes") {
		t.Errorf("err = %v, want a bounded-body error", err)
	}
}
