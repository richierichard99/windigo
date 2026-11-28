// fetch.go is the fetcher half of the adapter: GET the source url with an
// honest user agent, bound the body, hand the bytes to Parse. The
// http.Client comes from the composition root (timeout, transport,
// keep-alives) — this package owns none of that. The result satisfies
// scrape.Source structurally, with no import of the engine.

package wpstation

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"windigo/internal/observations"
)

// userAgent is the one string we send upstream: self-identifying, no
// version plumbing beyond the constant.
const userAgent = "windigo-scraper/0.1"

// maxBodyBytes bounds the response body — the client-side sibling of the
// server's decode cap. Over the bound is an error, not a silent truncation.
const maxBodyBytes = 1 << 20 // 1 MiB

// Fetcher fetches and parses one poll from a wp_weather_station source.
type Fetcher struct {
	hc *http.Client
}

// New returns the adapter over the given client.
func New(hc *http.Client) *Fetcher {
	return &Fetcher{hc: hc}
}

// Fetch pulls one poll's observations from the source url.
func (f *Fetcher) Fetch(ctx context.Context, url string) ([]observations.Observation, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch feed: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := f.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch feed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// non-200 is an error carrying the status — 403/bot-block pages land
	// here, and the engine's back-off is the response
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch feed: status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("fetch feed: %w", err)
	}
	if len(body) > maxBodyBytes {
		return nil, fmt.Errorf("fetch feed: body exceeds %d bytes", maxBodyBytes)
	}

	return Parse(body)
}
