// parse_test.go pins the mapping: lastData answer → canonical
// observation, valor/factor arithmetic, m/s → km/h at the adapter, the
// averia and empty-datos answers, and the known failure modes.
package portus_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"windigo/internal/portus"
)

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

// liveEpoch is the recorded fixture's fecha as unix seconds:
// 2026-12-02 20:20:00 UTC.
var liveEpoch = time.Date(2026, 12, 2, 20, 20, 0, 0, time.UTC).Unix()

func TestParseLivePayload(t *testing.T) {
	got, err := portus.Parse(loadFixture(t, "live.json"))
	if err != nil {
		t.Fatalf("parse live.json: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
	o := got[0]
	if o.Epoch != liveEpoch {
		t.Errorf("epoch = %d, want fecha as unix seconds (%d)", o.Epoch, liveEpoch)
	}
	// vv_md "23" / factor 10 → 2.3 m/s → km/h on the columns; dv_md
	// "312" → degrees; vv_mx "25" / factor 10 → 2.5 m/s → km/h
	if o.WindSpeed == nil || *o.WindSpeed != 23.0/10.0*3.6 {
		t.Errorf("wind_speed = %v, want %v (2.3 m/s converted to km/h)", o.WindSpeed, 23.0/10.0*3.6)
	}
	if o.WindDir == nil || *o.WindDir != 312 {
		t.Errorf("wind_dir = %v, want 312", o.WindDir)
	}
	if o.WindGust == nil || *o.WindGust != 25.0/10.0*3.6 {
		t.Errorf("wind_gust = %v, want %v (2.5 m/s converted to km/h)", o.WindGust, 25.0/10.0*3.6)
	}
	// the wind family carries no temp/pressure/humidity/precip: nulls,
	// not zeros
	if o.Temp != nil || o.Pressure != nil || o.Humidity != nil || o.Precip != nil {
		t.Errorf("absent columns = %+v, want all nil", o)
	}
	if o.StationID != 0 {
		t.Errorf("station_id = %d, want zero — the engine stamps identity", o.StationID)
	}
	if o.Raw == nil || !strings.Contains(*o.Raw, `"fecha":"2026-12-02 20:20:00.0"`) {
		t.Errorf("raw = %v, want the response's own bytes", o.Raw)
	}
}

func TestParseRawIsExactBodyBytes(t *testing.T) {
	// a hand-made body with known bytes is the cleanest exact-bytes
	// assertion: raw must be the whole response verbatim, whitespace
	// included — not a re-serialization
	body := []byte(`{ "fecha":"2026-12-02 20:20:00.0","datos":[{"nombreColumna":"vv_md","valor":"23","factor":10.0}]}`)
	got, err := portus.Parse(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
	if got[0].Raw == nil || *got[0].Raw != string(body) {
		t.Errorf("raw = %q, want the response's exact bytes", *got[0].Raw)
	}
}

func TestParseFractionalFechaVariants(t *testing.T) {
	// the served tail varies (".0" in the live answer, ".000" in the
	// registry's own timestamps, none at all): all land on the same
	// second
	for _, fecha := range []string{"2026-12-02 20:20:00.0", "2026-12-02 20:20:00.000", "2026-12-02 20:20:00"} {
		body := []byte(`{"fecha":"` + fecha + `","datos":[{"nombreColumna":"vv_md","valor":"23","factor":10.0}]}`)
		got, err := portus.Parse(body)
		if err != nil {
			t.Fatalf("parse fecha %q: %v", fecha, err)
		}
		if len(got) != 1 {
			t.Fatalf("fecha %q → %d observations, want 1", fecha, len(got))
		}
		if got[0].Epoch != liveEpoch {
			t.Errorf("fecha %q → epoch %d, want %d", fecha, got[0].Epoch, liveEpoch)
		}
	}
}

func TestParseAveriaRowSkipped(t *testing.T) {
	// averia is the source's own down-flag for that parameter: the row
	// is skipped, so the column is null while the rest of the reading
	// survives
	body := []byte(`{"fecha":"2026-12-02 20:20:00.0","datos":[
	 {"nombreColumna":"vv_md","valor":"23","factor":10.0,"averia":true},
	 {"nombreColumna":"dv_md","valor":"312","factor":1.0,"averia":false}]}`)
	got, err := portus.Parse(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1 — a partial reading is still a reading", len(got))
	}
	if got[0].WindSpeed != nil {
		t.Errorf("wind_speed = %v, want nil (averia)", got[0].WindSpeed)
	}
	if got[0].WindDir == nil || *got[0].WindDir != 312 {
		t.Errorf("wind_dir = %v, want 312", got[0].WindDir)
	}
}

func TestParseAllAveriaIsSilent(t *testing.T) {
	// an all-averia answer is the instrument down: no observation, no
	// error — nothing lands, so the station's last_ok_at stops advancing
	// and the outage shows up as staleness, not as a fetch failure
	got, err := portus.Parse(loadFixture(t, "averia.json"))
	if err != nil {
		t.Fatalf("parse averia.json: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0", len(got))
	}
}

func TestParseEmptyDatos(t *testing.T) {
	// same class as all-averia: the source's "nothing to report"
	got, err := portus.Parse(loadFixture(t, "emptydatos.json"))
	if err != nil {
		t.Fatalf("parse emptydatos.json: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0", len(got))
	}
}

func TestParseGustDirectionRidesInRawOnly(t *testing.T) {
	// dv_mx has no canonical column — raw carries it; a dv_mx-only
	// answer reports nothing
	body := []byte(`{"fecha":"2026-12-02 20:20:00.0","datos":[{"nombreColumna":"dv_mx","valor":"310","factor":1.0}]}`)
	got, err := portus.Parse(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0 — gust direction alone is not a wind reading", len(got))
	}
}

func TestParseShapeChangeCarriesSnippet(t *testing.T) {
	// a 200-with-html shape change must come back with the body snippet
	// — the diagnosis path when the api's answer shape moves
	_, err := portus.Parse(loadFixture(t, "shapechange.html"))
	if err == nil {
		t.Fatal("parse of an html page succeeded, want error")
	}
	if !strings.Contains(err.Error(), "temporalmente no disponible") {
		t.Errorf("err = %q, want it to carry a body snippet", err)
	}
}

func TestParseEpochRequired(t *testing.T) {
	// a reading without a usable fecha has nowhere to land: parse
	// failure, not a null epoch
	body := []byte(`{"datos":[{"nombreColumna":"vv_md","valor":"23","factor":10.0}]}`)
	_, err := portus.Parse(body)
	if err == nil {
		t.Fatal("reading without fecha parsed, want error")
	}
	if !strings.Contains(err.Error(), "fecha") {
		t.Errorf("err = %q, want it to name the fecha", err)
	}
}

func TestParseUnusableValor(t *testing.T) {
	// a valor that stops being a number is a shape change: error with
	// the snippet, not a silent null
	body := []byte(`{"fecha":"2026-12-02 20:20:00.0","datos":[{"nombreColumna":"vv_md","valor":"","factor":10.0}]}`)
	_, err := portus.Parse(body)
	if err == nil {
		t.Fatal("empty valor parsed, want error")
	}
	if !strings.Contains(err.Error(), "vv_md") {
		t.Errorf("err = %q, want it to name the parameter", err)
	}
}

func TestParseUnusableFactor(t *testing.T) {
	body := []byte(`{"fecha":"2026-12-02 20:20:00.0","datos":[{"nombreColumna":"vv_md","valor":"23"}]}`)
	_, err := portus.Parse(body)
	if err == nil {
		t.Fatal("row without factor parsed, want error")
	}
	if !strings.Contains(err.Error(), "factor") {
		t.Errorf("err = %q, want it to name the factor", err)
	}
}
