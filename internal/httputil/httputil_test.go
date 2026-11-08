package httputil_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"windigo/internal/httputil"
)

func TestWriteJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	body := struct {
		WindSpeed float64 `json:"wind_speed"`
		Epoch     int64   `json:"epoch"`
	}{WindSpeed: 4.2, Epoch: 1737000000}

	httputil.WriteJSON(rec, http.StatusOK, body)

	res := rec.Result() //nolint:bodyclose // httptest recorder, nothing to close
	if res.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}

	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body not JSON: %v\nraw: %s", err, rec.Body.String())
	}
	if got["wind_speed"] != 4.2 || got["epoch"] != 1737000000.0 {
		t.Errorf("body = %v, want wind_speed/epoch round-trip (snake_case keys)", got)
	}
	if _, ok := got["WindSpeed"]; ok {
		t.Error("Go field name leaked — snake_case tag missing")
	}
}

func TestWriteError(t *testing.T) {
	rec := httptest.NewRecorder()

	httputil.WriteError(rec, http.StatusBadRequest, "bad station_id")

	res := rec.Result() //nolint:bodyclose // httptest recorder, nothing to close
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", res.StatusCode)
	}
	if got, want := strings.TrimSpace(rec.Body.String()), `{"error":"bad station_id"}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

func TestDecodeJSONRoundTrip(t *testing.T) {
	var v struct {
		Epoch int64 `json:"epoch"`
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"epoch": 123}`))

	if err := httputil.DecodeJSON(req, &v); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if v.Epoch != 123 {
		t.Errorf("epoch = %d, want 123", v.Epoch)
	}
}

func TestDecodeJSONMalformed(t *testing.T) {
	var v map[string]any
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"epoch": `))

	err := httputil.DecodeJSON(req, &v)
	if err == nil {
		t.Fatal("malformed body accepted")
	}
	if msg := err.Error(); !strings.Contains(msg, "decode body") {
		t.Errorf("error = %q, want a decode message for a 400", msg)
	}
}

func TestDecodeJSONOversized(t *testing.T) {
	// Valid JSON, larger than the limit: the size bound is what rejects it,
	// not a syntax error the decoder hits first.
	var v map[string]any
	req := httptest.NewRequest(http.MethodPost, "/",
		strings.NewReader(`{"epoch": "`+strings.Repeat("a", 1<<20)+`"}`))
	err := httputil.DecodeJSON(req, &v)
	if err == nil {
		t.Fatal("oversized body accepted")
	}
	if msg := err.Error(); !strings.Contains(msg, "exceeds") {
		t.Errorf("error = %q, want a size message", msg)
	}
}
