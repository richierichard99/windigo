// Package httputil is the only shared HTTP code: response encoding, bounded
// request decoding, and the error envelope. Every handler writes its JSON
// through here so response shape — snake_case keys, epoch seconds,
// {"error": "..."} — has one implementation to keep honest.
package httputil

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// maxBodyBytes bounds every decoded body: a LAN tool that trusts no packet.
const maxBodyBytes = 1 << 20 // 1 MiB

// WriteJSON encodes v as a JSON response. Structs carry lowercase snake_case
// tags mirroring schema columns ("wind_speed"), epoch seconds everywhere —
// the schema stores epochs, so no RFC3339 ever crosses the wire.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteError responds with the fixed error envelope: {"error": "message"}.
// Handlers log internals in full and return the safe message instead.
func WriteError(w http.ResponseWriter, status int, msg string) {
	WriteJSON(w, status, map[string]string{"error": msg})
}

// DecodeJSON decodes a request body into v, rejecting anything past the
// size bound or malformed. The returned error is a plain message suitable
// for logging or a 400 response; it carries no response responsibility.
func DecodeJSON(r *http.Request, v any) error {
	// The writer is nil: we surface the failure as an error for the handler
	// to report, not by hijacking the response here.
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBodyBytes))
	if err := dec.Decode(v); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return fmt.Errorf("body exceeds %d bytes", maxErr.Limit)
		}
		return fmt.Errorf("decode body: %v", err)
	}
	return nil
}
