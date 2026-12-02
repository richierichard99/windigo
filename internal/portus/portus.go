// Package portus is the portus adapter: it turns puertos del estado's
// lastData station payload (the ["WIND","AIR_TEMP","AIR_PRESURE"] call)
// into canonical observations. The whole response body is one
// observation's element, so the body's bytes are preserved into raw
// verbatim, and station identity stays zero: the engine stamps it from
// the station row, so the adapter never learns station identity.
//
// The feed answers a POST with one observation per call: fecha is the
// timestamp ("YYYY-MM-DD HH:MM:SS.m", UTC — confirmed against the wall
// clock, spain is UTC+1 in winter, so a local-time misread would be
// obvious), the answer merges every requested variable's rows into that
// one observation under the one fecha, and each datos[] row carries one
// parameter keyed by nombreColumna. valor is a string holding a factored
// numerator — the final value is valor / factor, never valor itself.
package portus

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"windigo/internal/observations"
)

// fechaLayout is the feed's timestamp shape. Go's parse accepts a
// fractional-second suffix even when the layout does not name one, so the
// plain seconds layout covers ".0", ".25", any digit count the feed sends.
// time.Parse without a zone lands on UTC, which is what the feed means.
const fechaLayout = "2006-01-02 15:04:05"

// envelope is the feed's outer shape: one observation timestamp and the
// parameter rows.
type envelope struct {
	Fecha string `json:"fecha"`
	Datos []row  `json:"datos"`
}

// row mirrors one datos[] element: the column key, the factored numerator
// as a string, the divisor, and the instrument-down flag.
type row struct {
	NombreColumna string  `json:"nombreColumna"`
	Valor         string  `json:"valor"`
	Factor        float64 `json:"factor"`
	Averia        bool    `json:"averia"`
}

// msToKmh converts the feed's m/s speeds to the canonical km/h — the
// canonical columns carry one unit across stations, so the adapter
// normalizes where the reading enters.
const msToKmh = 3.6

// Parse decodes one lastData response body into canonical observations —
// zero or one, since the feed answers one observation per call. An empty
// datos[] or a body whose every row is averia:true (the instrument is
// down) is a valid answer: zero results, no error — the poll succeeded,
// there is nothing to post, and the epoch gate's silence is the
// response. Fecha is the one required field — a body without a usable
// fecha is a parse failure, and the error carries a ~200-byte body
// snippet, because a feed shape change is indistinguishable from an
// outage without it.
func Parse(body []byte) ([]observations.Observation, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("parse feed: %v; body: %.200s", err, body)
	}

	fecha, err := time.Parse(fechaLayout, env.Fecha)
	if err != nil {
		return nil, fmt.Errorf("parse feed: fecha %q is not a usable timestamp: %v; body: %.200s",
			env.Fecha, err, body)
	}

	// no unflagged row means the instrument reported nothing: zero
	// observations — mapped nils would be a fabricated reading
	if !anyUnflagged(env.Datos) {
		return nil, nil
	}

	raw := string(body)
	o := observations.Observation{
		Epoch: fecha.Unix(),
		Raw:   &raw,
	}
	for _, r := range env.Datos {
		// averia:true is the feed's own instrument-down flag: skip the
		// row — a flagged column is a missing reading, not a failure
		if r.Averia {
			continue
		}
		n, ok := numerator(r)
		if !ok || r.Factor == 0 {
			continue // unusable numerator or factor = missing reading, same as above
		}
		switch r.NombreColumna {
		case "vv_md": // mean wind speed, m/s on the feed
			// the order is load-bearing: scaling the numerator first
			// lands factor-10 speeds on their exact decimal doubles
			// (22×3.6 → 79.2, /10 → 7.92) while dividing first drifts a
			// ulp; the 2-decimal round then keeps the stored km/h tidy
			// for the ~30% of 0.1-granular speeds whose double is not
			// decimal-exact (0.9 m/s → 3.2399999999999998), without
			// pretending to more precision than the source's factor-10
			// resolution has
			s := round2(n * msToKmh / r.Factor)
			o.WindSpeed = &s
		case "vv_mx": // max wind (the gust), m/s on the feed
			g := round2(n * msToKmh / r.Factor)
			o.WindGust = &g
		case "dv_md": // mean direction, degrees, straight through
			d := n / r.Factor
			o.WindDir = &d
		case "ta": // air temperature, ºC — the canonical temp is ºC too, no conversion
			// no round2 here, unlike the speeds: a single correctly-rounded
			// division lands on the nearest double of the true decimal
			// (1400/100 → 14) and encodes clean through go's shortest-repr
			// json, so there is no ×3.6-style compound rounding to correct
			t := n / r.Factor
			o.Temp = &t
		case "ps": // atmospheric pressure, mb — numerically hPa, no conversion
			// same as ta: the single division is already the true decimal's
			// nearest double (102230/100 → 1022.3), nothing to round
			p := n / r.Factor
			o.Pressure = &p
		default:
			// an unknown column name (dv_mx among them — the schema has
			// one direction) is tolerated: skipped, not an error. no
			// portus variable serves humidity or precip either — those
			// stay nil by the same route.
		}
	}
	return []observations.Observation{o}, nil
}

// round2 rounds half away from zero to 2 decimals — the usual simple
// shape is honest here: factor-10 speeds never reach a negative-zero or
// .005 tie boundary that would make the tie rule matter.
func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// anyUnflagged reports whether at least one datos[] row survived the
// feed's own instrument-down flag.
func anyUnflagged(rows []row) bool {
	for _, r := range rows {
		if !r.Averia {
			return true
		}
	}
	return false
}

// numerator parses one row's valor — a string holding a factored
// numerator the final value is divided out of, never the final value
// itself. An unparseable numerator reports false, and the caller treats
// the column as missing.
func numerator(r row) (float64, bool) {
	v, err := strconv.ParseFloat(r.Valor, 64)
	return v, err == nil
}
