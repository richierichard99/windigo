// fetch_test.go exercises the fetcher against httptest serving the
// recorded fixtures: the happy path, the status failures, the bounded
// body, and the honest user agent.
package wpstation_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"windigo/internal/wpstation"
)

// serveFixture stands up a server answering every request with the
// fixture's bytes and the given status.
func serveFixture(t *testing.T, status int, name string) (*httptest.Server, *[]*http.Request) {
	t.Helper()

	var seen []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r)
		w.WriteHeader(status)
		if name == "" {
			return
		}
		if _, err := w.Write(loadFixture(t, name)); err != nil {
			t.Errorf("write fixture: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func fetcher() *wpstation.Fetcher {
	return wpstation.New(&http.Client{})
}

func TestFetchLivePayload(t *testing.T) {
	srv, _ := serveFixture(t, http.StatusOK, "live.json")

	got, err := fetcher().Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(got) != 1 || got[0].Epoch != 1795881162 {
		t.Errorf("got = %+v, want one observation at the feed's epoch", got)
	}
}

func TestFetchSendsHonestUserAgent(t *testing.T) {
	srv, seen := serveFixture(t, http.StatusOK, "live.json")

	if _, err := fetcher().Fetch(context.Background(), srv.URL); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if ua := (*seen)[0].UserAgent(); ua != "windigo-scraper/0.1" {
		t.Errorf("user-agent = %q, want windigo-scraper/0.1", ua)
	}
}

func TestFetch403BlockPage(t *testing.T) {
	srv, _ := serveFixture(t, http.StatusForbidden, "block403.html")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("err = %v, want an error naming the status", err)
	}
}

func TestFetch503Unavailable(t *testing.T) {
	srv, _ := serveFixture(t, http.StatusServiceUnavailable, "unavailable503.html")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("err = %v, want an error naming the status", err)
	}
}

func TestFetch200WithHTML(t *testing.T) {
	// the shape-change failure mode: a 200 whose body doesn't parse must
	// come back with the body snippet, not a bare decode error
	srv, _ := serveFixture(t, http.StatusOK, "shapechange.html")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("fetch of an html page succeeded, want parse error")
	}
	if !strings.Contains(err.Error(), "estación meteorológica") {
		t.Errorf("err = %q, want it to carry a body snippet", err)
	}
}

func TestFetch200EmptyBody(t *testing.T) {
	// the empty-source failure mode: a 200 serving zero bytes is its own
	// named cause, not a parse error — there is no body to snippet
	srv, _ := serveFixture(t, http.StatusOK, "")

	_, err := fetcher().Fetch(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("fetch of an empty 200 succeeded, want an error")
	}
	if !errors.Is(err, wpstation.ErrEmptyBody) {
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
