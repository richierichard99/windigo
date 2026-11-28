// engine_test.go runs the loop against recording fakes and a fake clock —
// no sockets, no real sleeps. The fakes are the seams the package doc
// promises: Source, Poster, and the Config function fields.
package scrape_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"windigo/internal/observations"
	"windigo/internal/scrape"
	"windigo/internal/stations"
)

// ---- fakes ----

// fakeClock is the fake clock: Now is fixed until advance, Sleep records
// the request and moves the clock — no test ever waits for real.
type fakeClock struct {
	now    time.Time
	sleeps []time.Duration
}

func newClock() *fakeClock { return &fakeClock{now: time.Unix(1700000000, 0).UTC()} }

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return ctx.Err()
}

func (c *fakeClock) advance(d time.Duration) { c.now = c.now.Add(d) }

// fakePoster records posts and scripts their outcomes: each post consumes
// the next scripted result; past the script, every post succeeds fresh.
type fakePoster struct {
	list    []stations.Station
	listErr error

	script []postResult
	postI  int
	posts  []observations.Observation
}

type postResult struct {
	folded bool
	err    error
}

func (p *fakePoster) Stations(ctx context.Context) ([]stations.Station, error) {
	if p.listErr != nil {
		return nil, p.listErr
	}
	return p.list, nil
}

func (p *fakePoster) Post(ctx context.Context, o observations.Observation) (bool, error) {
	p.posts = append(p.posts, o)
	if p.postI < len(p.script) {
		r := p.script[p.postI]
		p.postI++
		return r.folded, r.err
	}
	return false, nil
}

// fakeSource records fetches and answers from a func.
type fakeSource struct {
	urls  []string
	fetch func(url string) ([]observations.Observation, error)
}

func (s *fakeSource) Fetch(ctx context.Context, url string) ([]observations.Observation, error) {
	s.urls = append(s.urls, url)
	return s.fetch(url)
}

// ---- harness ----

func st(id int64, slug, sourceType string, active bool) stations.Station {
	return stations.Station{
		ID: id, Slug: slug,
		SourceURL:  fmt.Sprintf("https://feed.example/%s/current", slug),
		SourceType: sourceType,
		Active:     active,
	}
}

func obs(epoch int64, speed float64) observations.Observation {
	return observations.Observation{Epoch: epoch, WindSpeed: &speed}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

type harness struct {
	clock  *fakeClock
	poster *fakePoster
	src    *fakeSource
	engine *scrape.Engine
	logs   *bytes.Buffer
}

// newEngine wires the fakes into a real engine; mutate tweaks the config
// after the defaults land.
func newEngine(t *testing.T, list []stations.Station,
	fetch func(url string) ([]observations.Observation, error),
	mutate func(*scrape.Config),
) *harness {
	t.Helper()

	h := &harness{
		clock:  newClock(),
		poster: &fakePoster{list: list},
		src:    &fakeSource{fetch: fetch},
		logs:   captureLogs(t),
	}
	cfg := scrape.Config{
		BaseInterval: time.Minute,
		JitterMax:    15 * time.Second,
		BackoffCap:   30 * time.Minute,
		BufferCap:    500,
		StationGap:   2 * time.Second,
		Now:          h.clock.Now,
		Sleep:        h.clock.Sleep,
		Jitter:       func() time.Duration { return 5 * time.Second },
	}
	if mutate != nil {
		mutate(&cfg)
	}
	h.engine = scrape.New(h.poster, map[string]scrape.Source{"wp_weather_station": h.src}, cfg)
	return h
}

// ---- tests ----

func TestCycleNormalPoll(t *testing.T) {
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			return []observations.Observation{obs(1000, 10.5)}, nil
		}, nil)

	wake := h.engine.Cycle(context.Background())

	if len(h.poster.posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(h.poster.posts))
	}
	got := h.poster.posts[0]
	if got.StationID != 1 || got.Epoch != 1000 || got.WindSpeed == nil || *got.WindSpeed != 10.5 {
		t.Errorf("posted = %+v, want station 1, epoch 1000 verbatim (never restamped), speed 10.5", got)
	}
	if !strings.Contains(h.logs.String(), "fresh epoch 1000") {
		t.Errorf("log = %q, want one fresh-append line", h.logs.String())
	}
	if want := 65 * time.Second; wake.Sub(h.clock.Now()) != want {
		t.Errorf("wake gap = %v, want base+jitter %v", wake.Sub(h.clock.Now()), want)
	}
}

func TestCycleFrozenFeedGateBlocks(t *testing.T) {
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			return []observations.Observation{obs(1000, 10.5)}, nil // same epoch both polls
		}, nil)

	h.engine.Cycle(context.Background())
	h.clock.advance(2 * time.Minute)
	freshBefore := strings.Count(h.logs.String(), "fresh epoch")
	h.engine.Cycle(context.Background())

	if len(h.poster.posts) != 1 {
		t.Errorf("posts = %d, want 1 — the gate blocked the second poll", len(h.poster.posts))
	}
	if got := strings.Count(h.logs.String(), "fresh epoch"); got != freshBefore {
		t.Errorf("frozen poll logged %d fresh lines, want %d — unchanged feeds are silent", got, freshBefore)
	}
	// no back-off: the gate is not a failure, so the next wake is base+jitter
	h.clock.advance(2 * time.Minute)
	if wake := h.engine.Cycle(context.Background()); wake.Sub(h.clock.Now()) != 65*time.Second {
		t.Errorf("wake after frozen poll = %v, want normal cadence", wake.Sub(h.clock.Now()))
	}
}

func TestCycleFlatlinePosted(t *testing.T) {
	// a new epoch with identical values is live data, not a failure
	epoch := int64(1000)
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			defer func() { epoch += 60 }()
			return []observations.Observation{obs(epoch, 10.5)}, nil
		}, nil)

	h.engine.Cycle(context.Background())
	h.clock.advance(2 * time.Minute)
	h.engine.Cycle(context.Background())

	if len(h.poster.posts) != 2 {
		t.Fatalf("posts = %d, want 2 — flatline advances the epoch and posts", len(h.poster.posts))
	}
	if h.poster.posts[1].Epoch != 1060 {
		t.Errorf("second post epoch = %d, want 1060", h.poster.posts[1].Epoch)
	}
}

func TestCycleSourceNon200(t *testing.T) {
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			return nil, errors.New("fetch feed: status 403")
		}, nil)

	wake := h.engine.Cycle(context.Background())

	if len(h.poster.posts) != 0 {
		t.Errorf("posts = %d, want 0", len(h.poster.posts))
	}
	if want := 125 * time.Second; wake.Sub(h.clock.Now()) != want {
		t.Errorf("wake gap = %v, want doubled interval + jitter (%v)", wake.Sub(h.clock.Now()), want)
	}
	if !strings.Contains(h.logs.String(), "403") {
		t.Errorf("log = %q, want it to carry the error text", h.logs.String())
	}
}

func TestCycleParseFailureSameBackoff(t *testing.T) {
	// one failure class, three causes: a parse failure backs off exactly
	// like a non-200, with the body snippet in the log
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			return nil, errors.New("parse feed: <html>windigo gatekeeper</html>")
		}, nil)

	wake := h.engine.Cycle(context.Background())

	if len(h.poster.posts) != 0 {
		t.Errorf("posts = %d, want 0", len(h.poster.posts))
	}
	if want := 125 * time.Second; wake.Sub(h.clock.Now()) != want {
		t.Errorf("wake gap = %v, want the same doubled back-off", wake.Sub(h.clock.Now()))
	}
	if !strings.Contains(h.logs.String(), "windigo gatekeeper") {
		t.Errorf("log = %q, want the body snippet", h.logs.String())
	}
}

func TestCycleBackoffCapAndReset(t *testing.T) {
	fail := true
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			if fail {
				return nil, errors.New("status 503")
			}
			return []observations.Observation{obs(2000, 1)}, nil
		}, nil)

	var maxGap time.Duration
	for i := 0; i < 6; i++ {
		wake := h.engine.Cycle(context.Background())
		if gap := wake.Sub(h.clock.Now()); gap > maxGap {
			maxGap = gap
		}
		h.clock.advance(31 * time.Minute) // always due again
	}
	if want := 30*time.Minute + 5*time.Second; maxGap != want {
		t.Errorf("max back-off gap = %v, want the 30m cap + jitter", maxGap)
	}

	fail = false
	wake := h.engine.Cycle(context.Background())
	if want := 65 * time.Second; wake.Sub(h.clock.Now()) != want {
		t.Errorf("wake after first success = %v, want base+jitter (back-off reset)", wake.Sub(h.clock.Now()))
	}
}

func TestCycleUnknownSourceTypeIsolated(t *testing.T) {
	// per-station isolation: the mystery station backs off with a log
	// line naming the type; its healthy sibling polls normally
	h := newEngine(t, []stations.Station{
		st(1, "mystery", "weird_box", true),
		st(2, "rcm", "wp_weather_station", true),
	}, func(url string) ([]observations.Observation, error) {
		return []observations.Observation{obs(1000, 1)}, nil
	}, nil)

	wake := h.engine.Cycle(context.Background())

	for _, p := range h.poster.posts {
		if p.StationID == 1 {
			t.Errorf("unknown-type station posted: %+v", p)
		}
	}
	if len(h.src.urls) != 1 || !strings.Contains(h.src.urls[0], "rcm") {
		t.Errorf("fetches = %v, want only the healthy sibling's", h.src.urls)
	}
	if !strings.Contains(h.logs.String(), "weird_box") {
		t.Errorf("log = %q, want the source_type string", h.logs.String())
	}
	if want := 65 * time.Second; wake.Sub(h.clock.Now()) != want {
		t.Errorf("wake gap = %v, want the sibling's normal cadence", wake.Sub(h.clock.Now()))
	}
}

func TestCycleListFailureQuietRetry(t *testing.T) {
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			return []observations.Observation{obs(1000, 1)}, nil
		}, nil)
	h.poster.listErr = errors.New("connection refused")

	wake := h.engine.Cycle(context.Background())

	if len(h.src.urls) != 0 || len(h.poster.posts) != 0 {
		t.Fatalf("fetches=%d posts=%d, want none — an api-down boot fetches nothing", len(h.src.urls), len(h.poster.posts))
	}
	if want := 65 * time.Second; wake.Sub(h.clock.Now()) != want {
		t.Errorf("wake gap = %v, want base+jitter", wake.Sub(h.clock.Now()))
	}

	// no state was touched: the recovery cycle posts fresh, gate open
	h.poster.listErr = nil
	h.clock.advance(2 * time.Minute)
	h.engine.Cycle(context.Background())
	if len(h.poster.posts) != 1 || h.poster.posts[0].Epoch != 1000 {
		t.Errorf("posts after recovery = %+v, want the epoch, gate open", h.poster.posts)
	}
}

func TestCycleMidRunAppearanceAndInactive(t *testing.T) {
	list := []stations.Station{
		st(1, "rcm", "wp_weather_station", true),
		st(2, "sleepy", "wp_weather_station", false), // active: false — skipped
	}
	h := newEngine(t, list, func(url string) ([]observations.Observation, error) {
		return []observations.Observation{obs(1000, 1)}, nil
	}, nil)

	h.engine.Cycle(context.Background())
	for _, p := range h.poster.posts {
		if p.StationID == 2 {
			t.Errorf("inactive station posted: %+v", p)
		}
	}

	// mid-run: station 2 flips active and station 3 joins — both polled
	// on the next cycle
	h.poster.list = append(list,
		st(2, "sleepy", "wp_weather_station", true),
		st(3, "newcomer", "wp_weather_station", true))
	h.clock.advance(2 * time.Minute)
	h.engine.Cycle(context.Background())

	seen := map[int64]bool{}
	for _, p := range h.poster.posts {
		seen[p.StationID] = true
	}
	for _, id := range []int64{1, 2, 3} {
		if !seen[id] {
			t.Errorf("station %d never posted after joining the list", id)
		}
	}
}

func TestCycleRetryableQueuedThenDrained(t *testing.T) {
	epoch := int64(1000)
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			defer func() { epoch += 60 }()
			return []observations.Observation{obs(epoch, 1)}, nil
		}, nil)
	h.poster.script = []postResult{{err: fmt.Errorf("wrapped: %w", scrape.ErrPostRetryable)}}

	h.engine.Cycle(context.Background())
	if len(h.poster.posts) != 1 {
		t.Fatalf("posts = %d, want the one failed attempt", len(h.poster.posts))
	}

	// the api recovers: the buffer drains oldest-first before new finds
	h.clock.advance(2 * time.Minute)
	h.engine.Cycle(context.Background())

	if len(h.poster.posts) != 3 {
		t.Fatalf("posts = %d, want retry + buffered + fresh", len(h.poster.posts))
	}
	got := []int64{h.poster.posts[1].Epoch, h.poster.posts[2].Epoch}
	if got[0] != 1000 || got[1] != 1060 {
		t.Errorf("drain order = %v, want [1000 1060] — pending before finds, ascending", got)
	}
	for _, p := range h.poster.posts[1:] {
		if p.StationID != 1 {
			t.Errorf("posted station_id = %d, want the engine's stamp", p.StationID)
		}
	}
}

func TestCycleDroppedNotQueued(t *testing.T) {
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			return []observations.Observation{obs(1000, 1)}, nil // same epoch forever
		}, nil)
	h.poster.script = []postResult{{err: fmt.Errorf("wrapped: %w", scrape.ErrPostDropped)}}

	h.engine.Cycle(context.Background())
	if !strings.Contains(h.logs.String(), "dropped") {
		t.Errorf("log = %q, want the drop line", h.logs.String())
	}

	// the gate did not advance: the next poll re-attempts the same epoch
	h.clock.advance(2 * time.Minute)
	h.engine.Cycle(context.Background())

	if len(h.poster.posts) != 2 || h.poster.posts[1].Epoch != 1000 {
		t.Errorf("posts = %+v, want the epoch re-attempted after the drop", h.poster.posts)
	}
}

func TestCycleBufferCapDropsOldest(t *testing.T) {
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			var out []observations.Observation
			for e := int64(100); e <= 104; e++ {
				out = append(out, obs(e, 1))
			}
			return out, nil
		}, func(c *scrape.Config) { c.BufferCap = 3 })
	h.poster.script = []postResult{{err: fmt.Errorf("wrapped: %w", scrape.ErrPostRetryable)}}

	h.engine.Cycle(context.Background())
	if !strings.Contains(h.logs.String(), "dropping 2 oldest") {
		t.Errorf("log = %q, want the overflow drop line", h.logs.String())
	}

	h.clock.advance(2 * time.Minute)
	h.poster.script = nil
	h.engine.Cycle(context.Background())

	var epochs []int64
	for _, p := range h.poster.posts {
		epochs = append(epochs, p.Epoch)
	}
	// the two oldest (100, 101) fell off: they never post after recovery
	want := []int64{100, 102, 103, 104}
	for i, w := range want {
		if epochs[i] != w {
			t.Fatalf("posted epochs = %v, want %v (dropped oldest never posts)", epochs, want)
		}
	}
}

func TestCycleMidDrainRetryableRequeues(t *testing.T) {
	base := int64(900)
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			return []observations.Observation{obs(base+100, 1), obs(base+110, 2)}, nil
		}, nil)
	h.poster.script = []postResult{{}, {err: fmt.Errorf("wrapped: %w", scrape.ErrPostRetryable)}}

	// post 1000 lands, post 1010 fails: the remainder re-queues and
	// posting stops for the station this cycle
	h.engine.Cycle(context.Background())
	if len(h.poster.posts) != 2 {
		t.Fatalf("posts = %d, want posting stopped after the failure", len(h.poster.posts))
	}

	h.clock.advance(2 * time.Minute)
	base = 1000 // the next poll serves new epochs: 1100, 1110
	h.poster.script = nil
	h.engine.Cycle(context.Background())

	if len(h.poster.posts) != 5 {
		t.Fatalf("posts = %d, want re-queued remainder + next poll's finds", len(h.poster.posts))
	}
	got := []int64{h.poster.posts[2].Epoch, h.poster.posts[3].Epoch, h.poster.posts[4].Epoch}
	if got[0] != 1010 || got[1] != 1100 || got[2] != 1110 {
		t.Errorf("drain = %v, want [1010 1100 1110] — order preserved across re-queue", got)
	}
}

func TestCycleOutOfOrderFindPostedAscending(t *testing.T) {
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			return []observations.Observation{obs(1300, 3), obs(1100, 1), obs(1200, 2)}, nil
		}, nil)

	h.engine.Cycle(context.Background())

	for i, want := range []int64{1100, 1200, 1300} {
		if h.poster.posts[i].Epoch != want {
			t.Errorf("post %d epoch = %d, want %d (ascending)", i, h.poster.posts[i].Epoch, want)
		}
	}
}

func TestCycleWakeGapsWithinJitterBand(t *testing.T) {
	step := 0
	h := newEngine(t, []stations.Station{st(1, "rcm", "wp_weather_station", true)},
		func(url string) ([]observations.Observation, error) {
			return []observations.Observation{obs(int64(1000+step), 1)}, nil
		}, func(c *scrape.Config) {
			c.Jitter = func() time.Duration { // a fresh value per schedule
				step++
				return time.Duration(step%15) * time.Second
			}
		})

	for i := 0; i < 20; i++ {
		wake := h.engine.Cycle(context.Background())
		gap := wake.Sub(h.clock.Now())
		if gap < time.Minute || gap >= 75*time.Second {
			t.Fatalf("cycle %d wake gap = %v, want [base, base+15s)", i, gap)
		}
		h.clock.advance(gap)
	}
}

func TestCycleFetchesSeparatedByGap(t *testing.T) {
	h := newEngine(t, []stations.Station{
		st(1, "a", "wp_weather_station", true),
		st(2, "b", "wp_weather_station", true),
	}, func(url string) ([]observations.Observation, error) {
		return []observations.Observation{obs(1000, 1)}, nil
	}, nil)

	h.engine.Cycle(context.Background())

	if len(h.src.urls) != 2 || !strings.Contains(h.src.urls[0], "/a/") || !strings.Contains(h.src.urls[1], "/b/") {
		t.Fatalf("fetch order = %v, want id order a, b", h.src.urls)
	}
	if len(h.clock.sleeps) != 1 || h.clock.sleeps[0] != 2*time.Second {
		t.Errorf("sleeps = %v, want exactly one 2s gap between the fetches", h.clock.sleeps)
	}
}

func TestRunReturnsNilOnCancel(t *testing.T) {
	clock := newClock()
	logs := captureLogs(t)
	_ = logs
	poster := &fakePoster{list: []stations.Station{st(1, "rcm", "wp_weather_station", true)}}
	src := &fakeSource{fetch: func(url string) ([]observations.Observation, error) {
		return []observations.Observation{obs(1000, 1)}, nil
	}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	engine := scrape.New(poster, map[string]scrape.Source{"wp_weather_station": src}, scrape.Config{
		BaseInterval: time.Minute,
		JitterMax:    15 * time.Second,
		BackoffCap:   30 * time.Minute,
		BufferCap:    500,
		StationGap:   2 * time.Second,
		Now:          clock.Now,
		Sleep: func(ctx context.Context, d time.Duration) error {
			cancel() // cancel "mid-sleep"
			return ctx.Err()
		},
		Jitter: func() time.Duration { return 5 * time.Second },
	})

	if err := engine.Run(ctx); err != nil {
		t.Errorf("Run err = %v, want nil on ctx cancel", err)
	}
}
