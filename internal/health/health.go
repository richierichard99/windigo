// Package health owns the health route group: module-owned routes and
// tests, grows without touching main. One tiny interface — Pinger — and
// one handler per probe today: live.
//
// live checks nothing — not even the DB. A dependency blip must not make a
// healthy process look dead; only ready talks to dependencies, and it lands
// with the Pinger wiring when a dependency exists to ping.
package health

import "net/http"

// Routes mounts the group's patterns on mux, exactly as ServeMux takes
// them. Method mismatches (405) and unknown paths (404) come from the mux
// itself.
func Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/health/live", live)
}

// live is the liveness probe: checks nothing, always 204. No body — the
// status is the whole payload; an alive/dead answer never changes content.
func live(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}
