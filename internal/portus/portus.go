// Package portus is the portus adapter: it turns puertos del estado's
// lastData answer into a canonical observation. The station row's url is
// answered only to a POST carrying ["WIND"] — the call their own map app
// makes — and the answer is one reading: fecha is the sample time as
// served (UTC, no zone in the string), each datos row one parameter,
// valor a string holding the factored numerator — divide by factor, do
// not read it as the value. The wind columns carry km/h — the unit the
// wordpress plugin already stores — so portus's m/s is converted here
// (×3.6) and the columns stay single-unit for every consumer; the
// response's own bytes are preserved into raw, source-native m/s
// included. Station identity stays zero: the engine stamps it from the
// station row, so the adapter never learns station identity.
package portus

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"windigo/internal/observations"
)

// msPerKmh converts portus's m/s onto the wind columns' km/h.
const msPerKmh = 3.6

// fechaLayout is the served timestamp shape, "2026-12-02 20:20:00.0".
// The fractional tail varies (".0", ".000") and time.Parse tolerates a
// fractional second the layout does not name; a value with no zone
// reads as UTC, which is how the source stamps it.
const fechaLayout = "2006-01-02 15:04:05"

// envelope is the answer's outer shape: one sample time, one row per
// parameter.
type envelope struct {
	Fecha string `json:"fecha"`
	Datos []row  `json:"datos"`
}

// row is one parameter reading. Averia is the source's own
// instrument-down flag for that parameter: such a row is skipped, not
// trusted and not failed — the source answered, it just has no reading
// to give.
type row struct {
	Column string  `json:"nombreColumna"`
	Valor  string  `json:"valor"`
	Factor float64 `json:"factor"`
	Averia bool    `json:"averia"`
}

// Parse decodes a lastData body into canonical observations — zero or
// one: the endpoint serves a single reading. dv_mx (gust direction) has
// no canonical column and rides in raw only. An answer whose rows are
// empty, all averia, or none of the wind parameters is a valid "nothing
// to report": zero results, no error — nothing lands, the station's
// last_ok_at stops advancing, and the outage shows up as staleness
// rather than as a fetch failure punishing a healthy source. When there
// is a reading to carry, fecha is the one required field — absent or
// unparseable is a parse failure, and every parse error carries a
// ~200-byte body snippet, because a feed shape change is
// indistinguishable from an outage without it.
func Parse(body []byte) ([]observations.Observation, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("parse feed: %v; body: %.200s", err, body)
	}

	o := observations.Observation{Raw: rawString(body)}
	sawReading := false
	for _, r := range env.Datos {
		if r.Averia {
			continue
		}
		v, err := value(r, body)
		if err != nil {
			return nil, err
		}
		switch r.Column {
		case "vv_md":
			o.WindSpeed = ptr(v * msPerKmh)
		case "vv_mx":
			o.WindGust = ptr(v * msPerKmh)
		case "dv_md":
			o.WindDir = ptr(v)
		default:
			continue // no canonical column (dv_mx and beyond): rides in raw
		}
		sawReading = true
	}
	if !sawReading {
		return []observations.Observation{}, nil
	}

	ts, err := time.Parse(fechaLayout, env.Fecha)
	if err != nil {
		return nil, fmt.Errorf("parse feed: fecha %q: %v; body: %.200s", env.Fecha, err, body)
	}
	if ts.Unix() < 1 {
		return nil, fmt.Errorf("parse feed: fecha %q is not a usable unix epoch; body: %.200s", env.Fecha, body)
	}
	o.Epoch = ts.Unix()
	return []observations.Observation{o}, nil
}

// value resolves one row's factored string into its real value. An
// unparseable valor or an unusable factor on any row is a parse
// failure, recognized column or not — a shape change is a shape change.
func value(r row, body []byte) (float64, error) {
	v, err := strconv.ParseFloat(r.Valor, 64)
	if err != nil {
		return 0, fmt.Errorf("parse feed: %s valor %q: %v; body: %.200s", r.Column, r.Valor, err, body)
	}
	if r.Factor <= 0 {
		return 0, fmt.Errorf("parse feed: %s factor %v is not usable; body: %.200s", r.Column, r.Factor, body)
	}
	return v / r.Factor, nil
}

func ptr(v float64) *float64 { return &v }

func rawString(b []byte) *string {
	s := string(b)
	return &s
}
