// api.go is the concrete Poster: station discovery and fold-aware
// observation append over the api's two routes. The wire contract has one
// definition in the module — the shared structs' snake_case tags — so the
// request bodies are marshaled straight off them. Even loopback responses
// are bounded: trust no packet, including your own.

package scrape

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"windigo/internal/observations"
	"windigo/internal/stations"
)

const userAgent = "windigo-scraper/0.1"

// maxBodyBytes bounds every decoded response body — the client-side
// sibling of the server's decode cap.
const maxBodyBytes = 1 << 20 // 1 MiB

// apiClient satisfies Poster.
type apiClient struct {
	base string
	hc   *http.Client
}

// NewAPIClient returns the Poster over the api at base. The client comes
// from the composition root (timeout, transport, keep-alives).
func NewAPIClient(base string, hc *http.Client) Poster {
	return &apiClient{base: strings.TrimRight(base, "/"), hc: hc}
}

// Stations lists every station, ascending by id — the scraper's only
// configuration, re-read every cycle.
func (c *apiClient) Stations(ctx context.Context) ([]stations.Station, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/stations", nil)
	if err != nil {
		return nil, fmt.Errorf("list stations: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list stations: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("list stations: %w", err)
	}
	if len(body) > maxBodyBytes {
		return nil, fmt.Errorf("list stations: body exceeds %d bytes", maxBodyBytes)
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("list stations: status %d", resp.StatusCode)
	}

	var out []stations.Station
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("list stations: decode: %v", err)
	}
	return out, nil
}

// Post appends one observation. The api answers 201 on a fresh append and
// 200 when the composite PK folds a re-delivery; a 4xx wraps
// ErrPostDropped (the body is the problem — buffering it would only
// repeat it), a 5xx or transport error wraps ErrPostRetryable.
func (c *apiClient) Post(ctx context.Context, o observations.Observation) (folded bool, err error) {
	body, err := json.Marshal(o)
	if err != nil {
		return false, fmt.Errorf("%w: encode body: %v", ErrPostRetryable, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/observations", bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrPostRetryable, err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.hc.Do(req)
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrPostRetryable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode == http.StatusCreated:
		return false, nil
	case resp.StatusCode == http.StatusOK:
		return true, nil
	case resp.StatusCode/100 == 4:
		return false, fmt.Errorf("%w: %s", ErrPostDropped, errorMessage(resp.Body))
	default:
		return false, fmt.Errorf("%w: status %d", ErrPostRetryable, resp.StatusCode)
	}
}

// errorMessage reads the api's {"error": "..."} envelope for a 4xx body —
// a message naming the problem, on the wire already.
func errorMessage(r io.Reader) string {
	var envelope struct {
		Error string `json:"error"`
	}
	body, err := io.ReadAll(io.LimitReader(r, maxBodyBytes+1))
	if err != nil || len(body) > maxBodyBytes {
		return "unreadable error body"
	}
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Error == "" {
		return fmt.Sprintf("body: %.200s", body)
	}
	return envelope.Error
}
