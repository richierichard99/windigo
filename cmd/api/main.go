// Command api is the composition root of the HTTP API: flags → database open →
// migration → route groups → http.Server. Connect the pieces, keep it thin —
// wire is the tested seam below it, route groups own their own routes.
//
// Migration runs at startup, making this binary the prod migrator: a fresh
// deploy comes up with the current schema, and nothing else migrates in prod.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"windigo/internal/db"
	"windigo/internal/health"
	"windigo/internal/observations"
	"windigo/internal/stations"
)

func main() {
	// SIGINT (Ctrl-C) and SIGTERM (service stop) both mean graceful shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	dbPath := flag.String("db", "data/dev.db", "path to the SQLite database file")
	addr := flag.String("addr", ":8080", "listen address — LAN-wide, no loopback special case")
	flag.Parse()

	handler, closeDB, err := wire(*dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = closeDB() }()

	srv := &http.Server{
		Addr:    *addr,
		Handler: handler,
		// Bounded so a connection that opens and never sends headers cannot be
		// held indefinitely (slow-loris style); 5s is generous for a LAN probe.
		ReadHeaderTimeout: 5 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.ListenAndServe() }()
	log.Printf("api listening on %s (db: %s)", *addr, *dbPath)

	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}

	// Graceful shutdown: stop accepting, let in-flight handlers drain, then
	// release the DB. A clean stop returns nil, not an error.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

// wire builds everything short of the socket: open the database under the
// shared pragma contract, migrate fail-fast at startup, mount every route
// group on one mux. Tests exercise this seam — the full mounted surface —
// without binding a port. The returned close releases the database.
func wire(dbPath string) (http.Handler, func() error, error) {
	d, err := db.Open(dbPath)
	if err != nil {
		return nil, nil, fmt.Errorf("open %s: %w", dbPath, err)
	}
	if err := db.Migrate(context.Background(), d); err != nil {
		_ = d.Close()
		return nil, nil, fmt.Errorf("migrate %s: %w", dbPath, err)
	}

	mux := http.NewServeMux()
	// One wiring line per readiness dependency — the scraper staleness
	// pinger later is another line here, Required: false.
	health.Routes(mux, health.Dependency{Name: "db", Pinger: d, Required: true})

	// Route groups own their own routes; wiring is the one place the
	// opened database meets router logic — the store wraps
	// the handle, the handlers see only the interface.
	stations.Routes(mux, stations.NewSQLite(d))
	observations.Routes(mux, observations.NewSQLite(d))

	return mux, d.Close, nil
}
