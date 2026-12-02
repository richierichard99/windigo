// fetch_test.go exercises the fetcher against httptest serving the
// recorded fixtures: the POST contract, the happy path, the status
// failures, the bounded body, and the honest user agent.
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
// fixture's bytes and the given status, recording the requests and the
// bodies they carried.
func serveFixture(t *testing.T, status int, name string) (*httptest.Server, *[]*http.Request, *[][]byte) {
	t.Helper()

	var seen []*http.Request
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r)
		// the body must be read inside the handler — it closes with it
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, b)
		w.WriteHeader(status)
		if name == "" {
			return
		}
		if _, err := w.Write(loadFixture(t, name)); err != nil {
			t.Errorf("write fixture: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &seen, &bodies
}

func fetcher() *portus.Fetcher {
	return portus.New(&http.Client{})
}

func TestFetchLivePayload(t *testing.T) {
	srv, seen, bodies := serveFixture(t, http.StatusOK, "live.json")

	got, err := fetcher().Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(got) != 1 || got[0].Epoch != liveEpoch {
		t.Errorf("got = %+v, want one observation at the fecha's epoch", got)
	}

	// the feed's contract: POST, the variable-list body, json content type
	r := (*seen)[0]
	if r.Method != http.MethodPost {
		t.Errorf("method = %s, want POST — the feed is POST-only", r.Method)
	}
	if body := string((*bodies)[0]); body != `["WIND","AIR_TEMP","AIR_PRESURE"]` {
		t.Errorf(`request body = %q, want ["WIND","AIR_TEMP","AIR_PRESURE"]`, body)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("content-type = %q, want application/json", ct)
	}
}

func TestFetchSendsHonestUserAgent(t *testing.T) {
	srv, seen, _ := serveFixture(t, http.StatusOK, "live.json")

	if _, err := fetcher().Fetch(context.Background(), srv.URL); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if ua := (*seen)[0].UserAgent(); ua != "windigo-scraper/0.1" {
		t.Errorf("user-agent = %q, want windigo-scraper/0.1", ua)
	}
}

func TestFetch405RouteChanged(t *testing.T) {
	// the feed's documented wrong-method answer: a 405 means the route
	// stopped being POST-only
	srv, _, _ := serveFixture(t, http.StatusMethodNotAllowed, "shapechange.html")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "405") {
		t.Errorf("err = %v, want an error naming the status", err)
	}
}

func TestFetch403BlockPage(t *testing.T) {
	srv, _, _ := serveFixture(t, http.StatusForbidden, "block403.html")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("err = %v, want an error naming the status", err)
	}
}

func TestFetch503Unavailable(t *testing.T) {
	srv, _, _ := serveFixture(t, http.StatusServiceUnavailable, "unavailable503.html")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("err = %v, want an error naming the status", err)
	}
}

func TestFetch200WithHTML(t *testing.T) {
	// the shape-change failure mode: a 200 whose body doesn't parse must
	// come back with the body snippet, not a bare decode error
	srv, _, _ := serveFixture(t, http.StatusOK, "shapechange.html")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("fetch of an html page succeeded, want parse error")
	}
	if !strings.Contains(err.Error(), "puertos del estado") {
		t.Errorf("err = %q, want it to carry a body snippet", err)
	}
}

func TestFetch200EmptyBody(t *testing.T) {
	// the empty-source failure mode: a 200 serving zero bytes is its own
	// named cause, not a parse error — there is no body to snippet
	srv, _, _ := serveFixture(t, http.StatusOK, "")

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
