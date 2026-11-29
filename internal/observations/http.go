// http.go owns the observations route surface. Handlers see only the Store
// interface from observations.go — no *sql.DB, no SQL: status knowledge
// lives here (sentinel → code), validation is this file's 400, and every
// byte on the wire goes through internal/httputil so the response shape
// stays honest in one place.
package observations

import (
	"errors"
	"log"
	"net/http"
	"strconv"

	"windigo/internal/httputil"
)

// Routes mounts the group's patterns on mux, exactly as ServeMux takes
// them. No {id} routes — history is append-only, so no edit/delete paths
// are mounted and the mux answers 405 for them; no list-all either — the
// read is always windowed.
func Routes(mux *http.ServeMux, st Store) {
	mux.HandleFunc("POST /v1/observations", create(st))
	mux.HandleFunc("GET /v1/observations", query(st))
}

// observationBody is the wire shape of a POST body. Same fields as
// Observation except StationID and Epoch are pointers: pointers tell an
// absent key from an explicit zero — a body without station_id is
// rejected the same as "station_id": 0 (ids and unix epochs are positive;
// zero is the absence of a value, not a value). Measured fields absent →
// stored NULL: null is a value here (no reading), not an error. Raw is
// accepted on append and kept in storage, but never echoed — responses
// carry only the parsed fields (see observationResponse).
type observationBody struct {
	StationID *int64   `json:"station_id"`
	Epoch     *int64   `json:"epoch"`
	WindDir   *float64 `json:"wind_dir"`
	WindSpeed *float64 `json:"wind_speed"`
	WindGust  *float64 `json:"wind_gust"`
	Temp      *float64 `json:"temp"`
	Pressure  *float64 `json:"pressure"`
	Humidity  *float64 `json:"humidity"`
	Precip    *float64 `json:"precip"`
	Raw       *string  `json:"raw"`
}

// observation converts the body to the domain shape.
func (b observationBody) observation() Observation {
	return Observation{
		StationID: *b.StationID,
		Epoch:     *b.Epoch,
		WindDir:   b.WindDir,
		WindSpeed: b.WindSpeed,
		WindGust:  b.WindGust,
		Temp:      b.Temp,
		Pressure:  b.Pressure,
		Humidity:  b.Humidity,
		Precip:    b.Precip,
		Raw:       b.Raw,
	}
}

// observationResponse is the response wire shape: the parsed fields
// only. Raw is stored for bookkeeping — the scraper's preserved feed
// bytes — but never echoed, so a response body names exactly what the
// api parsed and nothing it did not.
type observationResponse struct {
	StationID int64    `json:"station_id"`
	Epoch     int64    `json:"epoch"` // unix seconds, never RFC3339
	WindDir   *float64 `json:"wind_dir"`
	WindSpeed *float64 `json:"wind_speed"`
	WindGust  *float64 `json:"wind_gust"`
	Temp      *float64 `json:"temp"`
	Pressure  *float64 `json:"pressure"`
	Humidity  *float64 `json:"humidity"`
	Precip    *float64 `json:"precip"`
}

// toResponse drops the stored row's raw line at the wire seam.
func toResponse(o Observation) observationResponse {
	return observationResponse{
		StationID: o.StationID,
		Epoch:     o.Epoch,
		WindDir:   o.WindDir,
		WindSpeed: o.WindSpeed,
		WindGust:  o.WindGust,
		Temp:      o.Temp,
		Pressure:  o.Pressure,
		Humidity:  o.Humidity,
		Precip:    o.Precip,
	}
}

// validate is the handler-side input check. Epoch < 1 means before 1970 —
// no weather observation lands there; the handler owns this 400, the
// store never sees it.
func validate(b observationBody) string {
	if b.StationID == nil || *b.StationID < 1 {
		return "station_id is required"
	}
	if b.Epoch == nil || *b.Epoch < 1 {
		return "epoch is required"
	}
	return ""
}

// create answers POST /v1/observations. On the 201/200 split: a retry
// after a lost ack re-posts the same (station_id, epoch); the composite
// PK folds it and the stored row comes back with 200 — at-least-once
// delivery collapses to effectively-once.
func create(st Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var b observationBody
		if err := httputil.DecodeJSON(r, &b); err != nil {
			httputil.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if msg := validate(b); msg != "" {
			httputil.WriteError(w, http.StatusBadRequest, msg)
			return
		}

		row, made, err := st.Create(r.Context(), b.observation())
		if err != nil {
			writeStoreError(w, err)
			return
		}
		if made {
			httputil.WriteJSON(w, http.StatusCreated, toResponse(row))
			return
		}
		httputil.WriteJSON(w, http.StatusOK, toResponse(row))
	}
}

// The limit constants: defaultLimit serves a request that forgot its
// limit; maxLimit caps any request. The cap is the one guard against a
// query that forgot its window — it bounds the scan rather than rejecting
// the caller, so it must clamp, not 400.
const (
	defaultLimit = 1000
	maxLimit     = 10000
)

// query answers GET /v1/observations: the windowed read. Unknown params
// are ignored (lenient).
func query(st Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()

		var f Filter
		if v := q.Get("station_id"); v != "" {
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil || id < 1 {
				httputil.WriteError(w, http.StatusBadRequest, "invalid station_id")
				return
			}
			f.StationID = &id
		}
		if v := q.Get("since"); v != "" {
			since, err := strconv.ParseInt(v, 10, 64)
			// Epoch seconds, so negatives parse too — only parse-ability
			// matters for the bounds.
			if err != nil {
				httputil.WriteError(w, http.StatusBadRequest, "invalid since")
				return
			}
			f.Since = &since
		}
		if v := q.Get("until"); v != "" {
			until, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				httputil.WriteError(w, http.StatusBadRequest, "invalid until")
				return
			}
			f.Until = &until
		}
		if v := q.Get("limit"); v != "" {
			limit, err := strconv.Atoi(v)
			if err != nil || limit < 1 {
				httputil.WriteError(w, http.StatusBadRequest, "invalid limit")
				return
			}
			if limit > maxLimit {
				limit = maxLimit // clamp, not 400 — the cap bounds the scan
			}
			f.Limit = limit
		} else {
			f.Limit = defaultLimit
		}
		// Newest first by default: a limited read should answer "most
		// recent", not "the first rows ever recorded". Strict lowercase
		// tokens, like limit.
		switch v := q.Get("order"); v {
		case "", "desc": // absent means the default
			f.Desc = true
		case "asc":
			f.Desc = false
		default:
			httputil.WriteError(w, http.StatusBadRequest, "invalid order")
			return
		}

		rows, err := st.Query(r.Context(), f)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		out := make([]observationResponse, 0, len(rows))
		for _, o := range rows {
			out = append(out, toResponse(o))
		}
		// An empty result is an empty array, not JSON null — the make
		// above guarantees the non-nil slice.
		httputil.WriteJSON(w, http.StatusOK, out)
	}
}

// writeStoreError maps a store failure to its response code. No 404 case
// — no by-id route exists; the only sentinel is the station reference,
// and it names the caller's body, hence 400. Anything else is 500 —
// logged in full, returned without internals.
func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNoStation):
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
	default:
		log.Printf("observations: %v", err)
		httputil.WriteError(w, http.StatusInternalServerError, "internal error")
	}
}
