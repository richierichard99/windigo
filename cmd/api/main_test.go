package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

// wireTemp in wiring uses a throwaway SQLite file in a t.TempDir, so tests get
// the real open+migrate path, not a mock.
func wireTemp(t *testing.T) (http.Handler, func() error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "windigo.db")
	handler, closeDB, err := wire(path)
	if err != nil {
		t.Fatalf("wire %s: %v", path, err)
	}
	return handler, closeDB
}

func TestWireRoutes(t *testing.T) {
	handler, closeDB := wireTemp(t)
	defer func() { _ = closeDB() }()

	tests := []struct {
		name          string
		method        string
		path          string
		wantStatus    int
		wantEmptyBody bool
	}{
		{"live probe is a bare 204", "GET", "/v1/health/live", http.StatusNoContent, true},
		{"method mismatch", "POST", "/v1/health/live", http.StatusMethodNotAllowed, false},
		{"unknown path", "GET", "/nope", http.StatusNotFound, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, httptest.NewRequest(tt.method, tt.path, nil))

			if res.Code != tt.wantStatus {
				t.Fatalf("got status %d, want %d", res.Code, tt.wantStatus)
			}
			if !tt.wantEmptyBody {
				return
			}
			// Assert emptiness by draining: recorder ContentLength is -1 until
			// serialization, so it cannot say "empty".
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if len(body) != 0 {
				t.Fatalf("body not empty: %q", body)
			}
		})
	}
}

// TestWireReady probes ready end-to-end on real sqlite: the wired db
// dependency (Required: true) pings the open connection and reports ok.
func TestWireReady(t *testing.T) {
	handler, closeDB := wireTemp(t)
	defer func() { _ = closeDB() }()

	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest("GET", "/v1/health/ready", nil))

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (live db)", res.Code)
	}
	var got map[string]struct {
		Status   string `json:"status"`
		Required bool   `json:"required"`
		Error    string `json:"error"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode ready body: %v", err)
	}
	db, ok := got["db"]
	if !ok || db.Status != "ok" || !db.Required || db.Error != "" {
		t.Errorf("body = %+v, want db {status: ok, required: true, no error}", got)
	}
}

func TestWireMigratesIdempotently(t *testing.T) {
	// The API migrates at open, and goose migrations must tolerate an already
	// current schema — otherwise a second boot is fatal.
	path := filepath.Join(t.TempDir(), "windigo.db")

	for _, label := range []string{"first open", "second open"} {
		_, closeDB, err := wire(path)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if err := closeDB(); err != nil {
			t.Fatalf("%s: close: %v", label, err)
		}
	}
}

func TestWireFailsFast(t *testing.T) {
	// A directory is not a database: wired eagerly at startup, this must fail
	// with an error rather than limp into serving.
	handler, closeDB, err := wire(t.TempDir())
	if err == nil {
		_ = closeDB()
		t.Fatal("wire on a directory path succeeded, want fail-fast error")
	}
	if handler != nil || closeDB != nil {
		t.Fatal("on error, wire must return nil handler and nil close")
	}
}
