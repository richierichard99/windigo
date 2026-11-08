// Package health owns the health route group: module-owned routes and
// tests, grows without touching main. One tiny interface — Pinger — and
// one handler per probe: live and ready.
//
// live checks nothing — not even the DB. A dependency blip must not make a
// healthy process look dead. ready pings the wired dependencies: the status
// code answers "can this process serve", the body names what is wrong.
package health

import (
	"context"
	"net/http"
	"time"

	"windigo/internal/httputil"
)

// Pinger is one readiness dependency's check, declared where consumed.
// The method name mirrors database/sql: *sql.DB has PingContext(ctx), so
// it satisfies this interface structurally — wiring needs no adapter,
// which a close-enough Ping(ctx) shape would force.
type Pinger interface {
	PingContext(ctx context.Context) error
}

// Dependency is one named readiness dependency: how to ping it and whether
// the API can run without it. Required names the payload key, so wire
// them unique.
type Dependency struct {
	Name     string
	Pinger   Pinger
	Required bool
}

// pingTimeout bounds each ping individually — independent deadlines, not a
// shared budget: one slow dependency must not starve the others' verdicts.
// 2s sits inside k8s's default probe timeout.
const pingTimeout = 2 * time.Second

// The two-value status enum of the ready payload.
const (
	statusOK          = "ok"
	statusUnavailable = "unavailable"
)

// depStatus is one dependency's entry in the ready payload. The wiring's
// criticality travels with the status, so a consumer never guesses which
// failure means what: required down is fatal (503), optional down is
// degraded-but-ready (200). error appears only when unavailable.
type depStatus struct {
	Status   string `json:"status"`
	Required bool   `json:"required"`
	Error    string `json:"error,omitempty"`
}

// Routes mounts the group's patterns on mux, exactly as ServeMux takes
// them. Method mismatches (405) and unknown paths (404) come from the mux
// itself. deps are the readiness dependencies; more are one wiring line
// each.
func Routes(mux *http.ServeMux, deps ...Dependency) {
	mux.HandleFunc("GET /v1/health/live", live)
	mux.HandleFunc("GET /v1/health/ready", ready(deps))
}

// live is the liveness probe: checks nothing, always 204. No body — the
// status is the whole payload; an alive/dead answer never changes content.
func live(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

// ready pings each dependency in turn under its own deadline and reports
// one entry per dependency, keyed by name (encoding/json sorts map keys,
// so the payload is stable across polls). Ping errors travel verbatim — a
// health payload diagnoses, it doesn't apologize. The code is 503 exactly
// when a required dependency is down; an optional one's failure stays 200.
func ready(deps []Dependency) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		report := make(map[string]depStatus, len(deps))
		notReady := false

		for _, dep := range deps {
			ctx, cancel := context.WithTimeout(r.Context(), pingTimeout)
			err := dep.Pinger.PingContext(ctx)
			cancel()

			s := depStatus{Status: statusOK, Required: dep.Required}
			if err != nil {
				s.Status = statusUnavailable
				s.Error = err.Error()
				notReady = notReady || dep.Required
			}
			report[dep.Name] = s
		}

		code := http.StatusOK
		if notReady {
			code = http.StatusServiceUnavailable
		}
		httputil.WriteJSON(w, code, report)
	}
}
