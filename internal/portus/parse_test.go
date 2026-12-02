// parse_test.go pins the mapping: fecha → utc epoch, datos[] rows →
// canonical columns, the whole body verbatim into raw, the known failure
// modes covered.
package portus_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"windigo/internal/observations"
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

// liveEpoch is the live fixture's fecha pinned as utc — the test states
// the interpretation explicitly rather than trusting the feed's zone.
var liveEpoch = time.Date(2026, 12, 2, 21, 30, 0, 0, time.UTC).Unix()

func TestParseLivePayload(t *testing.T) {
	got, err := portus.Parse(loadFixture(t, "live.json"))
	if err != nil {
		t.Fatalf("parse live.json: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1 — one observation per call", len(got))
	}
	o := got[0]
	if o.Epoch != liveEpoch {
		t.Errorf("epoch = %d, want the fecha as utc (%d)", o.Epoch, liveEpoch)
	}
	if o.WindDir == nil || *o.WindDir != 297 {
		t.Errorf("wind_dir = %v, want 297 (dv_md straight through)", o.WindDir)
	}
	// speeds are m/s on the feed and km/h in the canonical columns:
	// 27/10 m/s ×3.6 = 9.72, 30/10 ×3.6 = 10.8
	if o.WindSpeed == nil || *o.WindSpeed != 9.72 {
		t.Errorf("wind_speed = %v, want 9.72", o.WindSpeed)
	}
	if o.WindGust == nil || *o.WindGust != 10.8 {
		t.Errorf("wind_gust = %v, want 10.8", o.WindGust)
	}
	// the widened body answers ta/ps too: 1400/100 °C and 102230/100 mb
	// straight through — no portus variable serves humidity or precip,
	// so those stay nil
	if o.Temp == nil || *o.Temp != 14.0 || o.Pressure == nil || *o.Pressure != 1022.3 {
		t.Errorf("temp/pressure = %v/%v, want 14.0/1022.3 (ta/ps divided out)", o.Temp, o.Pressure)
	}
	if o.Humidity != nil || o.Precip != nil {
		t.Errorf("humidity/precip = %v/%v, want nil — no portus variable serves them", o.Humidity, o.Precip)
	}
	if o.StationID != 0 {
		t.Errorf("station_id = %d, want zero — the engine stamps identity", o.StationID)
	}
	if o.Raw == nil || !strings.Contains(*o.Raw, `"nombreColumna":"vv_md"`) {
		t.Errorf("raw = %v, want the body's own bytes", o.Raw)
	}
}

func TestParseWindOnlyPayload(t *testing.T) {
	// a station that serves no air variables answers the widened body
	// with wind rows only — the missing rows are missing readings, not
	// errors, so temp/pressure stay nil and the wind maps as usual
	got, err := portus.Parse(loadFixture(t, "windonly.json"))
	if err != nil {
		t.Fatalf("parse windonly.json: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1 — one observation per call", len(got))
	}
	o := got[0]
	if o.Epoch != time.Date(2026, 12, 2, 21, 20, 0, 0, time.UTC).Unix() {
		t.Errorf("epoch = %d, want the fecha as utc (1796246400)", o.Epoch)
	}
	if o.WindDir == nil || *o.WindDir != 78 ||
		o.WindSpeed == nil || *o.WindSpeed != 18.0 ||
		o.WindGust == nil || *o.WindGust != 27.72 {
		t.Errorf("o = %+v, want wind_dir 78, wind_speed 18.0, wind_gust 27.72", o)
	}
	if o.Temp != nil || o.Pressure != nil || o.Humidity != nil || o.Precip != nil {
		t.Errorf("air columns = %+v, want all nil — the station serves none", o)
	}
}

func TestParseNullFechaIsParseError(t *testing.T) {
	// asking a station for a variable it doesn't serve answers
	// {"fecha":null,"datos":[]} — a mis-probed station row. loud, not
	// zero-observations: silent zero-obs would read as healthy silence
	// for a misconfiguration
	_, err := portus.Parse(loadFixture(t, "nullfecha.json"))
	if err == nil {
		t.Fatal("parse of a null-fecha body succeeded, want error")
	}
	if !strings.Contains(err.Error(), "fecha") {
		t.Errorf("err = %q, want it to name the fecha", err)
	}
}

func TestParseRawIsExactBody(t *testing.T) {
	// a hand-made body with known bytes is the cleanest exact-bytes
	// assertion: raw must be the whole body verbatim, whitespace
	// included — not a re-serialization
	body := []byte(`{"fecha":"2026-12-02 20:40:00.0" ,"datos":[{"nombreColumna":"vv_md","valor":"22","factor":10}]}`)
	got, err := portus.Parse(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got[0].Raw == nil || *got[0].Raw != string(body) {
		t.Errorf("raw = %q, want the exact body bytes", *got[0].Raw)
	}
}

func TestParseFlatline(t *testing.T) {
	// fecha +60, values untouched — parses as normal data, by design
	live, err := portus.Parse(loadFixture(t, "live.json"))
	if err != nil {
		t.Fatalf("parse live.json: %v", err)
	}
	flat, err := portus.Parse(loadFixture(t, "flatline.json"))
	if err != nil {
		t.Fatalf("parse flatline.json: %v", err)
	}
	if len(flat) != len(live) {
		t.Fatalf("len = %d, want %d", len(flat), len(live))
	}
	if flat[0].Epoch != live[0].Epoch+60 {
		t.Errorf("epoch = %d, want live+60", flat[0].Epoch)
	}
	live[0].Epoch = flat[0].Epoch // values-only compare below
	if !sameValues(flat[0], live[0], false) {
		t.Errorf("values changed across flatline: %+v vs %+v", flat[0], live[0])
	}
}

// sameValues compares the mapped columns by value — pointers differ
// between parses, the readings they carry must not.
func sameValues(a, b observations.Observation, withRaw bool) bool {
	pairs := [][2]*float64{
		{a.WindDir, b.WindDir}, {a.WindSpeed, b.WindSpeed}, {a.WindGust, b.WindGust},
		{a.Temp, b.Temp}, {a.Pressure, b.Pressure}, {a.Humidity, b.Humidity}, {a.Precip, b.Precip},
	}
	for _, p := range pairs {
		if (p[0] == nil) != (p[1] == nil) {
			return false
		}
		if p[0] != nil && *p[0] != *p[1] {
			return false
		}
	}
	if !withRaw {
		return true
	}
	if (a.Raw == nil) != (b.Raw == nil) {
		return false
	}
	return a.Raw == nil || *a.Raw == *b.Raw
}

func TestParseAveriaAllRows(t *testing.T) {
	// every row flagged averia: the instrument is down — zero
	// observations, no error, a quiet cycle
	got, err := portus.Parse(loadFixture(t, "averia.json"))
	if err != nil {
		t.Fatalf("parse averia.json: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0", len(got))
	}
}

func TestParseEmptyDatos(t *testing.T) {
	// an empty datos array is a valid answer: nothing new
	got, err := portus.Parse(loadFixture(t, "emptydatos.json"))
	if err != nil {
		t.Fatalf("parse emptydatos.json: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0", len(got))
	}
}

func TestParseSingleAveriaRow(t *testing.T) {
	// one flagged row is one missing column, not a failure
	body := []byte(`{"fecha":"2026-12-02 20:40:00.0","datos":[
		{"nombreColumna":"vv_md","valor":"22","factor":10.0,"averia":true},
		{"nombreColumna":"dv_md","valor":"313","factor":1.0,"averia":false},
		{"nombreColumna":"vv_mx","valor":"27","factor":10.0,"averia":false}]}`)
	got, err := portus.Parse([]byte(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	o := got[0]
	if o.WindSpeed != nil {
		t.Errorf("wind_speed = %v, want nil — the flagged row is skipped", o.WindSpeed)
	}
	if o.WindDir == nil || *o.WindDir != 313 || o.WindGust == nil || *o.WindGust != 9.72 {
		t.Errorf("wind_dir/wind_gust = %v/%v, want 313/9.72 — unflagged rows still map", o.WindDir, o.WindGust)
	}
}

func TestParseSpeedRoundsToTwoDecimals(t *testing.T) {
	// 0.9 m/s ×3.6 is not decimal-exact in binary floats: the stored
	// value must be the tidy 3.24, not the 3.2399999999999998 the raw
	// conversion drifts to — json-visible downstream
	body := []byte(`{"fecha":"2026-12-02 20:40:00.0","datos":[
		{"nombreColumna":"vv_md","valor":"9","factor":10.0},
		{"nombreColumna":"vv_mx","valor":"11","factor":10.0}]}`)
	got, err := portus.Parse(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	o := got[0]
	if o.WindSpeed == nil || *o.WindSpeed != 3.24 {
		t.Errorf("wind_speed = %v, want 3.24 — the round keeps the km/h tidy", o.WindSpeed)
	}
	if o.WindGust == nil || *o.WindGust != 3.96 {
		t.Errorf("wind_gust = %v, want 3.96", o.WindGust)
	}
}

func TestParseUnknownColumnSkipped(t *testing.T) {
	// an unrecognized nombreColumna is skipped, not an error — the feed
	// can grow columns without breaking the adapter
	body := []byte(`{"fecha":"2026-12-02 20:40:00.0","datos":[
		{"nombreColumna":"vv_md","valor":"22","factor":10.0},
		{"nombreColumna":"th_tp","valor":"185","factor":10.0}]}`)
	got, err := portus.Parse([]byte(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	o := got[0]
	if o.WindSpeed == nil || *o.WindSpeed != 7.92 || o.Temp != nil || o.Humidity != nil {
		t.Errorf("o = %+v, want wind_speed 7.92 and everything else nil", o)
	}
}

func TestParseMissingGustRow(t *testing.T) {
	// a missing wind column is a missing reading: nil, not an error.
	// the hand-made body carries the live fixture's fecha so the
	// liveEpoch pin applies
	body := []byte(`{"fecha":"2026-12-02 21:30:00.0","datos":[
		{"nombreColumna":"vv_md","valor":"22","factor":10.0},
		{"nombreColumna":"dv_md","valor":"313","factor":1.0}]}`)
	got, err := portus.Parse([]byte(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	o := got[0]
	if o.Epoch != liveEpoch || o.WindDir == nil || *o.WindDir != 313 || o.WindSpeed == nil || *o.WindSpeed != 7.92 {
		t.Errorf("o = %+v, want epoch %d, wind_dir 313, wind_speed 7.92", o, liveEpoch)
	}
	if o.WindGust != nil {
		t.Errorf("wind_gust = %v, want nil — the row is absent", o.WindGust)
	}
}

func TestParseShapeChangeCarriesSnippet(t *testing.T) {
	// a 200-with-html shape change must come back with the body snippet —
	// the diagnosis path when the api renames a field
	_, err := portus.Parse(loadFixture(t, "shapechange.html"))
	if err == nil {
		t.Fatal("parse of an html page succeeded, want error")
	}
	if !strings.Contains(err.Error(), "puertos del estado") {
		t.Errorf("err = %q, want it to carry a body snippet", err)
	}
}

func TestParseFechaRequired(t *testing.T) {
	// missing fecha
	body := []byte(`{"datos":[{"nombreColumna":"vv_md","valor":"22","factor":10.0}]}`)
	_, err := portus.Parse(body)
	if err == nil {
		t.Fatal("body without fecha parsed, want error")
	}
	if !strings.Contains(err.Error(), "fecha") {
		t.Errorf("err = %q, want it to name the fecha", err)
	}

	// empty fecha
	body = []byte(`{"fecha":"","datos":[]}`)
	if _, err = portus.Parse(body); err == nil {
		t.Fatal("body with an empty fecha parsed, want error")
	}
	if !strings.Contains(err.Error(), "fecha") {
		t.Errorf("err = %q, want it to name the fecha", err)
	}
}

// compile-time shape check: Parse returns the engine's wire type
var _ func([]byte) ([]observations.Observation, error) = portus.Parse
