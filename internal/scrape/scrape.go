// Package scrape is the poll engine: one goroutine discovers stations from
// the poster, fetches every due station's feed through a per-source-type
// adapter, and appends what it finds — gated on the feed's own epoch,
// backing off per station on failure, and buffering observations the api
// would not take.
//
// The engine is network-free by construction: Source and Poster are the
// edges, the concrete HTTP clients live in the adapters and the api client,
// and tests run against fakes and a fake clock.
//
// The engine runs on a single goroutine — Cycle is one pass, Run is Cycle
// plus sleep — and the per-station state is touched by nobody else, so the
// package carries no locks.
package scrape

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"windigo/internal/observations"
	"windigo/internal/stations"
)

// Source pulls one poll's observations from a station's source url.
// StationID is zero in the results — the engine stamps it from the
// station row; adapters never learn station identity.
type Source interface {
	Fetch(ctx context.Context, url string) ([]observations.Observation, error)
}

// Poster is the api surface the engine talks to.
type Poster interface {
	Stations(ctx context.Context) ([]stations.Station, error)
	// Post appends one observation. folded reports an identical
	// (station_id, epoch) was already stored — a re-delivery, not a
	// fresh append. Errors wrap ErrPostRetryable or ErrPostDropped.
	Post(ctx context.Context, o observations.Observation) (folded bool, err error)
}

var (
	// ErrPostRetryable: the api hiccuped (5xx, network). buffer and retry.
	ErrPostRetryable = errors.New("api post failed, retryable")
	// ErrPostDropped: the api rejected the body (4xx). log and drop.
	ErrPostDropped = errors.New("api post rejected, dropped")
)

// Config carries the engine's knobs. Zero fields are filled with the
// defaults below; the function fields exist so tests can substitute a
// fake clock and recording sleeps — prod never overrides them.
type Config struct {
	BaseInterval time.Duration // 60s
	JitterMax    time.Duration // 15s
	BackoffCap   time.Duration // 30m
	BufferCap    int           // per-station pending buffer, 500
	StationGap   time.Duration // 2s between fetches in one cycle

	Now    func() time.Time
	Sleep  func(ctx context.Context, d time.Duration) error
	Jitter func() time.Duration // uniform in [0, JitterMax)
}

// sleepCtx is the prod Sleep: bounded by the context, so a shutdown
// interrupts the wait instead of outliving it.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// DefaultConfig returns the prod config with the given base interval —
// the one knob the flag owns; everything else is a constant.
func DefaultConfig(baseInterval time.Duration) Config {
	return Config{
		BaseInterval: baseInterval,
		JitterMax:    15 * time.Second,
		BackoffCap:   30 * time.Minute,
		BufferCap:    500,
		StationGap:   2 * time.Second,
	}
}

// New wires the engine. Any zero Config field lands on its default:
// the intervals, the buffer cap, the wall clock, and uniform jitter.
func New(poster Poster, sources map[string]Source, cfg Config) *Engine {
	if cfg.BaseInterval <= 0 {
		cfg.BaseInterval = time.Minute
	}
	if cfg.JitterMax <= 0 {
		cfg.JitterMax = 15 * time.Second
	}
	if cfg.BackoffCap <= 0 {
		cfg.BackoffCap = 30 * time.Minute
	}
	if cfg.BufferCap <= 0 {
		cfg.BufferCap = 500
	}
	if cfg.StationGap <= 0 {
		cfg.StationGap = 2 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleepCtx
	}
	if cfg.Jitter == nil {
		cfg.Jitter = func() time.Duration {
			return time.Duration(rand.Int64N(int64(cfg.JitterMax)))
		}
	}
	return &Engine{
		poster:  poster,
		sources: sources,
		cfg:     cfg,
		states:  map[int64]*stationState{},
	}
}
