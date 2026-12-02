// Command scraper is the composition root of the feed poller: flags →
// clients → adapter registry → engine loop. Connect the pieces, keep it
// thin — the engine below this file is the tested seam. Fail-fast here is
// flag and wiring errors only: the loop itself never crashes, because
// every runtime failure is a logged retry.
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"windigo/internal/portus"
	"windigo/internal/scrape"
	"windigo/internal/wpstation"
)

func main() {
	// SIGINT (Ctrl-C) and SIGTERM (service stop) both mean a graceful stop.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	opts := parseFlags(flag.CommandLine, os.Args[1:])

	hc := &http.Client{Timeout: 10 * time.Second}
	engine := wire(opts.apiBase, opts.interval, hc)

	log.Printf("scraper: polling %s every %s", opts.apiBase, opts.interval)
	_ = engine.Run(ctx) // nil on ctx cancel — shutdown is graceful, not a failure
	return nil
}

// options carries the parsed flag values; parseFlags sits on a FlagSet so
// tests can parse args without touching the process's flags.
type options struct {
	apiBase  string
	interval time.Duration
}

// parseFlags defines the two flags. Sub-60s intervals are for mock feeds
// only — the floor is a politeness constraint on real sources, and the
// footgun is labeled here rather than enforced in code.
func parseFlags(fs *flag.FlagSet, args []string) options {
	apiBase := fs.String("api", "http://localhost:8080", "base url of the windigo api")
	interval := fs.Duration("interval", 60*time.Second,
		"base poll interval — sub-60s values are for mock feeds only; against real sources the floor is a politeness constraint")
	if err := fs.Parse(args); err != nil {
		log.Fatal(err) // flag errors are wiring errors: fail fast
	}
	return options{apiBase: *apiBase, interval: *interval}
}

// wire builds everything short of the loop. One shared http.Client feeds
// both edges — one TCP connection in steady state per host. The adapter
// registry is one line per source type, one file per adapter: that is the
// whole extensibility mechanism.
func wire(apiBase string, interval time.Duration, hc *http.Client) *scrape.Engine {
	poster := scrape.NewAPIClient(apiBase, hc)
	sources := map[string]scrape.Source{
		"wp_weather_station": wpstation.New(hc),
		"portus":             portus.New(hc),
	}
	return scrape.New(poster, sources, scrape.DefaultConfig(interval))
}
