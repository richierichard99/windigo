// engine.go is the loop: one pass over the due stations per Cycle, sleep
// between passes in Run. All state is per-station and single-goroutine.

package scrape

import (
	"context"
	"errors"
	"log"
	"sort"
	"time"

	"windigo/internal/observations"
	"windigo/internal/stations"
)

// stationState is one station's memory between cycles: the epoch gate,
// the current back-off interval, the next wake, and the pending buffer
// of observations the api would not take. Restart loses all of it — the
// gate opens and the fold absorbs the overlap.
type stationState struct {
	lastPosted int64                      // gate: only epochs > this are sent
	interval   time.Duration              // current: base, doubling on failure
	nextDue    time.Time                  // zero = first sighting = due now
	pending    []observations.Observation // ascending, capped, drop-oldest
}

// Engine walks the due-list. Constructed by New; not safe for concurrent
// use — one goroutine owns it.
type Engine struct {
	poster  Poster
	sources map[string]Source
	cfg     Config
	states  map[int64]*stationState
}

// Run loops Cycle plus sleep until the context is canceled — a cancel
// returns nil, not an error: shutdown is graceful, not a failure.
func (e *Engine) Run(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		wake := e.Cycle(ctx)
		d := wake.Sub(e.cfg.Now())
		if d <= 0 {
			// guard: a wake in the past still waits one base interval
			d = e.cfg.BaseInterval
		}
		if err := e.cfg.Sleep(ctx, d); err != nil {
			return nil
		}
	}
}

// Cycle is one pass: list stations, fetch every active station whose
// adapter is registered and whose interval is due, drain pending then
// post fresh finds. Returns the next wake time — the earliest nextDue
// over all known stations, or one base interval from now when the table
// is empty or the list failed.
func (e *Engine) Cycle(ctx context.Context) time.Time {
	now := e.cfg.Now()
	list, err := e.poster.Stations(ctx)
	if err != nil {
		// no state is touched: an api-down boot is a quiet retry loop,
		// not a crash
		log.Printf("scraper: list stations: %v", err)
		return now.Add(e.cfg.BaseInterval + e.cfg.Jitter())
	}

	// due stations, ascending by id (the list already is). A station
	// whose source_type has no adapter fails right here — it never
	// touches the network, and the back-off path gives the log decay
	// for free.
	type dueStation struct {
		station stations.Station
		state   *stationState
		source  Source
	}
	var due []dueStation
	for _, st := range list {
		if !st.Active {
			continue
		}
		state, ok := e.states[st.ID]
		if !ok {
			state = &stationState{interval: e.cfg.BaseInterval}
			e.states[st.ID] = state
		}
		if state.nextDue.After(now) {
			continue
		}
		src, registered := e.sources[st.SourceType]
		if !registered {
			log.Printf("scraper: station %d (%s): unknown source_type %q", st.ID, st.Slug, st.SourceType)
			e.backoff(state, now)
			continue
		}
		due = append(due, dueStation{station: st, state: state, source: src})
	}

	for i, d := range due {
		// the fixed gap goes between actual fetches only — a station
		// that failed collection above never cost a sleep
		if i > 0 {
			if err := e.cfg.Sleep(ctx, e.cfg.StationGap); err != nil {
				return e.cfg.Now()
			}
			now = e.cfg.Now()
		}

		found, err := d.source.Fetch(ctx, d.station.SourceURL)
		if err != nil {
			// the error text names the status or carries a body snippet —
			// the one diagnostic line until the next attempt
			nextDue := e.backoff(d.state, now)
			log.Printf("scraper: station %d (%s): fetch: %v; next due %s",
				d.station.ID, d.station.Slug, err, nextDue.Format(time.RFC3339))
		} else {
			// stamp identity engine-side, ascending by epoch — adapters
			// never learn station identity and never see the gate
			for j := range found {
				found[j].StationID = d.station.ID
			}
			sort.SliceStable(found, func(a, b int) bool { return found[a].Epoch < found[b].Epoch })
		}

		// the buffer drains regardless of the fetch: the source and the
		// api fail independently
		e.post(ctx, d.station, d.state, found)

		if err == nil {
			d.state.interval = e.cfg.BaseInterval
			d.state.nextDue = now.Add(d.state.interval + e.cfg.Jitter())
		}
	}

	var wake time.Time
	for _, s := range e.states {
		if wake.IsZero() || s.nextDue.Before(wake) {
			wake = s.nextDue
		}
	}
	if wake.IsZero() {
		wake = now.Add(e.cfg.BaseInterval + e.cfg.Jitter())
	}
	return wake
}

// backoff doubles a station's interval (capped) and schedules its
// failure-due: the only scheduling failures get. Returns the due time
// for the log line.
func (e *Engine) backoff(state *stationState, now time.Time) time.Time {
	state.interval *= 2
	if state.interval > e.cfg.BackoffCap {
		state.interval = e.cfg.BackoffCap
	}
	state.nextDue = now.Add(state.interval + e.cfg.Jitter())
	return state.nextDue
}

// post drains pending first, then the fresh finds, each gated on
// epoch > lastPosted. A 2xx advances the gate — fresh logs one line,
// folded is silent. A retryable failure stops the station's posting for
// the cycle and re-queues the unposted remainder; a dropped post loses
// only that observation — the gate stays put, so the next poll
// re-attempts the same epoch and the repeating log line is the visible
// bug report while the feed keeps serving it.
func (e *Engine) post(ctx context.Context, st stations.Station, state *stationState, found []observations.Observation) {
	queue := make([]observations.Observation, 0, len(state.pending)+len(found))
	for _, o := range state.pending {
		if o.Epoch > state.lastPosted {
			queue = append(queue, o)
		}
	}
	queue = append(queue, found...)

	for i, o := range queue {
		if o.Epoch <= state.lastPosted {
			continue
		}
		folded, err := e.poster.Post(ctx, o)
		if err != nil {
			if errors.Is(err, ErrPostRetryable) {
				e.enqueue(st, state, queue[i:])
				return
			}
			log.Printf("scraper: station %d (%s): post dropped: %v", st.ID, st.Slug, err)
			continue
		}
		state.lastPosted = o.Epoch
		if !folded {
			log.Printf("scraper: station %d (%s): fresh epoch %d", st.ID, st.Slug, o.Epoch)
		}
	}
	state.pending = nil // fully drained
}

// enqueue re-queues the unposted remainder: gate-blocked entries fall
// out, and overflow trims to the cap by dropping the oldest — the newest
// data wins when the buffer is the only memory.
func (e *Engine) enqueue(st stations.Station, state *stationState, rest []observations.Observation) {
	for _, o := range rest {
		if o.Epoch > state.lastPosted {
			state.pending = append(state.pending, o)
		}
	}
	if over := len(state.pending) - e.cfg.BufferCap; over > 0 {
		log.Printf("scraper: station %d (%s): buffer full (%d), dropping %d oldest",
			st.ID, st.Slug, e.cfg.BufferCap, over)
		kept := make([]observations.Observation, e.cfg.BufferCap)
		copy(kept, state.pending[over:])
		state.pending = kept
	}
}
