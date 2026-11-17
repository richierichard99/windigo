// http.go owns the stations route surface. Handlers see only the Store
// interface from stations.go — no *sql.DB, no SQL: status knowledge lives
// here (sentinel → code), validation is this file's 400, and every byte on
// the wire goes through internal/httputil so the response shape stays
// honest in one place.
package stations

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"windigo/internal/httputil"
)

// Routes mounts the group's patterns on mux, exactly as ServeMux takes
// them. Method mismatches (405) and unknown paths (404) come from the mux
// itself. DELETE and PATCH are deliberately unmounted.
func Routes(mux *http.ServeMux, st Store) {
	mux.HandleFunc("GET /v1/stations", list(st))
	mux.HandleFunc("POST /v1/stations", create(st))
	mux.HandleFunc("GET /v1/stations/{id}", get(st))
	mux.HandleFunc("PUT /v1/stations/{id}", update(st))
}

// stationBody is the wire shape of a station write request — POST and PUT
// share it. It is a separate struct from Station on purpose: Active is a
// pointer so an absent key can be told from an explicit false — a fresh
// create defaults to active (a station is explicitly marked inactive, it
// does not start invisible to the scraper by omission), while PUT's
// full-replace treats an absent active as false: missing means clear it.
// id and last_ok_at have no place in a write body — id is
// the URL's job on edit, last_ok_at is server-owned.
type stationBody struct {
	Slug       string   `json:"slug"`
	Name       string   `json:"name"`
	SourceURL  string   `json:"source_url"`
	SourceType string   `json:"source_type"`
	Lat        *float64 `json:"lat"`
	Lon        *float64 `json:"lon"`
	Active     *bool    `json:"active"`
}

// station converts the body to the domain shape. activeIfAbsent applies
// only where the route's semantics say so: true for create, false for
// full-replace update.
func (b stationBody) station(activeIfAbsent bool) Station {
	st := Station{
		Slug:       b.Slug,
		Name:       b.Name,
		SourceURL:  b.SourceURL,
		SourceType: b.SourceType,
		Lat:        b.Lat,
		Lon:        b.Lon,
		Active:     activeIfAbsent,
	}
	if b.Active != nil {
		st.Active = *b.Active
	}
	return st
}

// validate is the handler-side input check — the store's 400s stop here.
// The schema's UNIQUE handles slug uniqueness; only blank slugs are
// rejected outright.
func validate(b stationBody) string {
	if strings.TrimSpace(b.Slug) == "" {
		return "slug is required"
	}
	return ""
}

// list answers GET /v1/stations: every station, active and inactive. An
// empty table is an empty array, not JSON null — a list is always a body.
func list(st Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := st.List(r.Context())
		if err != nil {
			writeStoreError(w, err)
			return
		}
		if out == nil {
			out = []Station{}
		}
		httputil.WriteJSON(w, http.StatusOK, out)
	}
}

// create answers POST /v1/stations: 201 echoing the created row, id
// assigned by the store.
func create(st Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var b stationBody
		if err := httputil.DecodeJSON(r, &b); err != nil {
			httputil.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if msg := validate(b); msg != "" {
			httputil.WriteError(w, http.StatusBadRequest, msg)
			return
		}

		created, err := st.Create(r.Context(), b.station(true))
		if err != nil {
			writeStoreError(w, err)
			return
		}
		httputil.WriteJSON(w, http.StatusCreated, created)
	}
}

// get answers GET /v1/stations/{id}: 404 when absent.
func get(st Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}

		out, err := st.Get(r.Context(), id)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		httputil.WriteJSON(w, http.StatusOK, out)
	}
}

// update answers PUT /v1/stations/{id}: full-replace — an absent field
// clears it, the one route whose failure mode is data destruction.
// last_ok_at survives untouched.
func update(st Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}

		var b stationBody
		if err := httputil.DecodeJSON(r, &b); err != nil {
			httputil.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if msg := validate(b); msg != "" {
			httputil.WriteError(w, http.StatusBadRequest, msg)
			return
		}

		out, err := st.Update(r.Context(), id, b.station(false))
		if err != nil {
			writeStoreError(w, err)
			return
		}
		httputil.WriteJSON(w, http.StatusOK, out)
	}
}

// pathID parses the {id} wildcard. The PK is an integer, and a malformed
// one is the caller's 400, not the store's 404 — "GET /v1/stations/abc"
// names no station rather than names an absent one.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httputil.WriteError(w, http.StatusBadRequest, "invalid station id")
		return 0, false
	}
	return id, true
}

// writeStoreError maps a store failure to its response code: ErrNotFound
// is 404, ErrConflict a 400 (the client chose the colliding slug), and
// anything else is 500 — logged in full, returned without internals.
// Stores carry no status knowledge; this is the one mapping.
func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		httputil.WriteError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrConflict):
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
	default:
		log.Printf("stations: %v", err)
		httputil.WriteError(w, http.StatusInternalServerError, "internal error")
	}
}
