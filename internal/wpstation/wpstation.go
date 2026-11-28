// Package wpstation is the wp_weather_station adapter: it turns the
// wordpress weather-station plugin's /current payload into canonical
// observations. Each feed element's own bytes are preserved into raw —
// better fidelity than re-serializing — and station identity stays zero:
// the engine stamps it from the station row, so the adapter never learns
// station identity.
package wpstation

import (
	"encoding/json"
	"fmt"

	"windigo/internal/observations"
)

// envelope is the feed's outer shape. Elements decode as raw messages so
// each keeps its original bytes for raw.
type envelope struct {
	Observations []json.RawMessage `json:"observations"`
}

// element mirrors the feed's flat observation object: the scalars the
// mapping needs at the top level, the measured block nested in metric.
// A missing metric block means missing readings — null, not an error.
type element struct {
	Epoch    int64        `json:"epoch"`
	WindDir  *float64     `json:"winddir"`
	Humidity *float64     `json:"humidity"`
	Metric   *metricBlock `json:"metric"`
}

type metricBlock struct {
	WindSpeed  *float64 `json:"windSpeed"`
	WindGust   *float64 `json:"windGust"`
	Temp       *float64 `json:"temp"`
	Pressure   *float64 `json:"pressure"`
	PrecipRate *float64 `json:"precipRate"`
}

// Parse decodes a feed body into canonical observations. Every element of
// the array is mapped, not just the first — the engine sorts and gates,
// so a multi-element /current costs nothing. An empty array is a valid
// answer: zero results, no error. Epoch is the one required field — a
// feed element without a usable unix epoch is a parse failure, and the
// error carries a ~200-byte body snippet, because a feed shape change is
// indistinguishable from an outage without it.
func Parse(body []byte) ([]observations.Observation, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("parse feed: %v; body: %.200s", err, body)
	}

	out := make([]observations.Observation, 0, len(env.Observations))
	for i, el := range env.Observations {
		var e element
		if err := json.Unmarshal(el, &e); err != nil {
			return nil, fmt.Errorf("parse feed: element %d: %v; body: %.200s", i, err, el)
		}
		if e.Epoch < 1 {
			return nil, fmt.Errorf("parse feed: element %d: epoch %d is not a usable unix epoch; body: %.200s", i, e.Epoch, el)
		}

		o := observations.Observation{
			Epoch: e.Epoch,
			Raw:   rawString(el),
		}
		if e.WindDir != nil {
			o.WindDir = e.WindDir
		}
		if e.Humidity != nil {
			o.Humidity = e.Humidity
		}
		if m := e.Metric; m != nil {
			o.WindSpeed = m.WindSpeed
			o.WindGust = m.WindGust
			o.Temp = m.Temp
			o.Pressure = m.Pressure
			o.Precip = m.PrecipRate
		}
		out = append(out, o)
	}
	return out, nil
}

func rawString(b []byte) *string {
	s := string(b)
	return &s
}
