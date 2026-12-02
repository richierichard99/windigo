// fetch.go is the fetcher half of the portus adapter: POST the station
// row's url with the ["WIND"] body their own map app sends, honest user
// agent, bound the body, hand the bytes to Parse. The http.Client comes
// from the composition root (timeout, transport, keep-alives) — this
// package owns none of that. The result satisfies scrape.Source
// structurally, with no import of the engine.

package portus

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"windigo/internal/observations"
)

// userAgent is the one string we send upstream: self-identifying, no
// version plumbing beyond the constant.
const userAgent = "windigo-scraper/0.1"

// windBody is the request body their own map app sends: the parameter
// family to answer with. The endpoint is POST-only — a GET answers 405,
// which is exactly how a future route change will name itself.
const windBody = `["WIND"]`

// maxBodyBytes bounds the response body — the client-side sibling of the
// server's decode cap. Over the bound is an error, not a silent truncation.
const maxBodyBytes = 1 << 20 // 1 MiB

// ErrEmptyBody marks a 200 that served zero bytes: the source answered, so
// it is not a transport failure, but there is nothing to parse and no body
// to snippet. Its own sentinel, so a poll's cause is nameable instead of a
// bare decode error on empty input.
var ErrEmptyBody = errors.New("empty body")

// Fetcher fetches and parses one poll from a portus source.
type Fetcher struct {
	hc *http.Client
}

// New returns the adapter over the given client.
func New(hc *http.Client) *Fetcher {
	return &Fetcher{hc: hc}
}

// Fetch pulls one poll's observations from the station row's url.
func (f *Fetcher) Fetch(ctx context.Context, url string) ([]observations.Observation, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(windBody))
	if err != nil {
		return nil, fmt.Errorf("fetch feed: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := f.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch feed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// non-200 is an error carrying the status — 405 route changes and
	// 403/bot-block pages land here, and the engine's back-off is the
	// response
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
	if len(body) == 0 {
		return nil, fmt.Errorf("fetch feed: status 200 with %w", ErrEmptyBody)
	}

	return Parse(body)
}
