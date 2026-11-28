// parse_test.go pins the mapping: envelope → canonical observations,
// element bytes verbatim into raw, the known failure modes covered.
package wpstation_test

import (
	"os"
	"strings"
	"testing"

	"windigo/internal/observations"
	"windigo/internal/wpstation"
)

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

// assertEqual pins the live payload's mapped columns, station-by-station.
func assertMapped(t *testing.T, o observations.Observation) {
	t.Helper()
	if o.Epoch != 1795881162 {
		t.Errorf("epoch = %d, want the feed's epoch verbatim", o.Epoch)
	}
	if o.WindDir == nil || *o.WindDir != 0 {
		t.Errorf("wind_dir = %v, want 0", o.WindDir)
	}
	if o.Humidity == nil || *o.Humidity != 55 {
		t.Errorf("humidity = %v, want 55", o.Humidity)
	}
	if o.WindSpeed == nil || *o.WindSpeed != 2.7 {
		t.Errorf("wind_speed = %v, want 2.7", o.WindSpeed)
	}
	if o.WindGust == nil || *o.WindGust != 2.7 {
		t.Errorf("wind_gust = %v, want 2.7", o.WindGust)
	}
	if o.Temp == nil || *o.Temp != 16.7 {
		t.Errorf("temp = %v, want 16.7", o.Temp)
	}
	if o.Pressure == nil || *o.Pressure != 1010.84 {
		t.Errorf("pressure = %v, want 1010.84", o.Pressure)
	}
	if o.Precip == nil || *o.Precip != 0 {
		t.Errorf("precip = %v, want 0", o.Precip)
	}
	if o.StationID != 0 {
		t.Errorf("station_id = %d, want zero — the engine stamps identity", o.StationID)
	}
	if o.Raw == nil || !strings.Contains(*o.Raw, `"epoch":1795881162`) {
		t.Errorf("raw = %v, want the element's own bytes", o.Raw)
	}
}

func TestParseLivePayload(t *testing.T) {
	got, err := wpstation.Parse(loadFixture(t, "live.json"))
	if err != nil {
		t.Fatalf("parse live.json: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
	assertMapped(t, got[0])
}

func TestParseRawIsExactElementBytes(t *testing.T) {
	// a hand-made fixture with known bytes is the cleanest exact-bytes
	// assertion: raw must be the element's sub-slice verbatim, whitespace
	// included — not a re-serialization
	body := []byte(`{"observations":[{"epoch":100 ,"winddir":180},{"epoch":200}]}`)
	got, err := wpstation.Parse(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2 — every element is mapped", len(got))
	}
	if got[0].Raw == nil || *got[0].Raw != `{"epoch":100 ,"winddir":180}` {
		t.Errorf("raw = %q, want the element's exact bytes", *got[0].Raw)
	}
	if got[1].Raw == nil || *got[1].Raw != `{"epoch":200}` {
		t.Errorf("raw = %q, want the element's exact bytes", *got[1].Raw)
	}
}

func TestParseFlatline(t *testing.T) {
	// epoch +60, values untouched — parses as normal data, by design
	live, err := wpstation.Parse(loadFixture(t, "live.json"))
	if err != nil {
		t.Fatalf("parse live.json: %v", err)
	}
	flat, err := wpstation.Parse(loadFixture(t, "flatline.json"))
	if err != nil {
		t.Fatalf("parse flatline.json: %v", err)
	}
	if len(flat) != len(live) {
		t.Fatalf("len = %d, want %d", len(flat), len(live))
	}
	for i := range live {
		if flat[i].Epoch != live[i].Epoch+60 {
			t.Errorf("epoch = %d, want live+60", flat[i].Epoch)
		}
		live[i].Epoch = flat[i].Epoch // values-only compare below
		if !sameValues(flat[i], live[i], false) {
			t.Errorf("element %d values changed across flatline: %+v vs %+v", i, flat[i], live[i])
		}
	}
}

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

func TestParseEmptyArray(t *testing.T) {
	// an empty observations array is a valid answer: nothing new
	got, err := wpstation.Parse(loadFixture(t, "empty.json"))
	if err != nil {
		t.Fatalf("parse empty.json: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0", len(got))
	}
}

func TestParseShapeChangeCarriesSnippet(t *testing.T) {
	// a 200-with-html shape change must come back with the body snippet —
	// the diagnosis path when the plugin update renames a field
	_, err := wpstation.Parse(loadFixture(t, "shapechange.html"))
	if err == nil {
		t.Fatal("parse of an html page succeeded, want error")
	}
	if !strings.Contains(err.Error(), "estación meteorológica") {
		t.Errorf("err = %q, want it to carry a body snippet", err)
	}
}

func TestParseEpochRequired(t *testing.T) {
	body := []byte(`{"observations":[{"winddir":180}]}`)
	_, err := wpstation.Parse(body)
	if err == nil {
		t.Fatal("element with epoch 0 parsed, want error")
	}
	if !strings.Contains(err.Error(), "epoch") {
		t.Errorf("err = %q, want it to name the epoch", err)
	}
}

func TestParseMetricAbsent(t *testing.T) {
	// a missing metric block is a missing reading: nulls, not an error
	body := []byte(`{"observations":[{"epoch":300,"winddir":90,"humidity":61}]}`)
	got, err := wpstation.Parse(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	o := got[0]
	if o.Epoch != 300 || o.WindDir == nil || *o.WindDir != 90 || o.Humidity == nil || *o.Humidity != 61 {
		t.Errorf("top-level fields = %+v, want epoch 300, winddir 90, humidity 61", o)
	}
	if o.WindSpeed != nil || o.WindGust != nil || o.Temp != nil || o.Pressure != nil || o.Precip != nil {
		t.Errorf("measured fields = %+v, want all nil (metric absent)", o)
	}
}
