package main

// Helpers for loosely-typed JSON (decoded with UseNumber) and timestamps.
// They mirror the Python original's duck-typing: `x or y` truthiness,
// `int(x or 0)`, `float(x)` and `str(x)` on values of unknown type.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// decodeLoose decodes JSON keeping numbers as json.Number so integer vs float
// literals stay distinguishable (Python's isinstance(x, int)).
func decodeLoose(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode(v)
}

// decodeLooseStrict decodes a single JSON value with UseNumber and rejects any
// trailing non-whitespace tokens.
func decodeLooseStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing data after JSON value")
		}
		return err
	}
	return nil
}

// truthy reports Python truthiness for a decoded JSON value.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, err := x.Float64()
		return err != nil || f != 0
	case float64:
		return x != 0
	case int64:
		return x != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	case []byte:
		return len(x) > 0
	}
	return true
}

// firstTruthy returns the first truthy value of m[keys...] (Python `a or b or c`).
func firstTruthy(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v := m[k]; truthy(v) {
			return v
		}
	}
	return nil
}

// orTruthy returns the first truthy argument, or nil.
func orTruthy(vals ...any) any {
	for _, v := range vals {
		if truthy(v) {
			return v
		}
	}
	return nil
}

func asMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

// toFloat converts a JSON/SQL value to float64 (Python float()).
func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case int64:
		return float64(x), true
	case int:
		return float64(x), true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	case []byte:
		return toFloat(string(x))
	}
	return 0, false
}

// toFinite is toFloat without values that say nothing about a quota: booleans, NaN and infinity.
func toFinite(v any) (float64, bool) {
	if _, isBool := v.(bool); isBool {
		return 0, false
	}
	f, ok := toFloat(v)
	return f, ok && !math.IsNaN(f) && !math.IsInf(f, 0)
}

// toInt is Python's int(x or 0): falsy or unparseable values become 0,
// floats truncate toward zero.
func toInt(v any) int64 {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return int64(f)
		}
		return 0
	case int64:
		return x
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64); err == nil {
			return i
		}
		return 0
	case []byte:
		return toInt(string(x))
	}
	if f, ok := toFloat(v); ok && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return int64(f)
	}
	return 0
}

// isJSONInt reports whether v is an integer JSON literal (Python isinstance(v, int)).
func isJSONInt(v any) (int64, bool) {
	switch x := v.(type) {
	case json.Number:
		i, err := x.Int64()
		return i, err == nil
	case int64:
		return x, true
	}
	return 0, false
}

// toStr is Python's str(x) for decoded JSON scalars.
func toStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		if x {
			return "True"
		}
		return "False"
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []byte:
		return string(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// strOrEmpty returns v if it is a string (or bytes), else "".
func strOrEmpty(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	}
	return ""
}

// round1 matches Python's round(x, 1): half-even rounding of the exact
// binary value. strconv does exactly that (round(0.15,1) == 0.1, whereas
// RoundToEven(0.15*10)/10 == 0.2 because 0.15*10 is exactly 1.5).
func round1(x float64) float64 {
	f, err := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 1, 64), 64)
	if err != nil {
		return x
	}
	return f
}

// clamp mirrors Python's max(lo, min(hi, x)), including NaN handling:
// min(100.0, nan) returns 100.0, so NaN clamps to hi.
func clamp(x, lo, hi float64) float64 {
	if math.IsNaN(x) {
		return hi
	}
	return math.Max(lo, math.Min(hi, x))
}

// ---------------------------------------------------------------------------
// Timestamps
// ---------------------------------------------------------------------------

// epochToISO formats epoch seconds as UTC ISO-8601 with a trailing Z.
func epochToISO(epoch float64) string {
	sec, frac := math.Modf(epoch)
	t := time.Unix(int64(sec), int64(frac*1e9)).UTC()
	return t.Format("2006-01-02T15:04:05Z")
}

func epochToISOPtr(epoch *float64) *string {
	if epoch == nil {
		return nil
	}
	s := epochToISO(*epoch)
	return &s
}

var isoLayouts = []string{
	"2006-01-02T15:04:05.999999999Z07:00",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04Z07:00",
	"2006-01-02T15:04",
	"2006-01-02",
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// parseTimestamp parses ISO-8601 strings or Unix epochs (seconds or ms) into
// UTC epoch seconds. ok=false means "None".
func parseTimestamp(v any) (float64, bool) {
	switch x := v.(type) {
	case nil, bool:
		return 0, false
	case string:
		text := strings.TrimSpace(x)
		if text == "" {
			return 0, false
		}
		if isDigits(text) {
			f, err := strconv.ParseFloat(text, 64)
			if err != nil {
				return 0, false
			}
			return epochNumber(f)
		}
		if strings.HasSuffix(text, "Z") || strings.HasSuffix(text, "z") {
			text = text[:len(text)-1] + "+00:00"
		}
		for _, layout := range isoLayouts {
			if t, err := time.Parse(layout, text); err == nil {
				return float64(t.UnixNano()) / 1e9, true
			}
		}
		return 0, false
	case []byte:
		return parseTimestamp(string(x))
	}
	if f, ok := toFloat(v); ok {
		return epochNumber(f)
	}
	return 0, false
}

func epochNumber(f float64) (float64, bool) {
	if f <= 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	if f > 1e11 { // epoch milliseconds
		f /= 1000.0
	}
	return f, true
}

func parseTimestampPtr(v any) *float64 {
	if f, ok := parseTimestamp(v); ok {
		return &f
	}
	return nil
}

// firstTimestamp returns the first parseable timestamp among vals
// (Python `parse(a) or parse(b) or ...`).
func firstTimestamp(vals ...any) (float64, bool) {
	for _, v := range vals {
		if f, ok := parseTimestamp(v); ok {
			return f, true
		}
	}
	return 0, false
}

// normalizeTimestamp returns (ISO string, epoch) or (nil, nil).
func normalizeTimestamp(v any) (*string, *float64) {
	epoch := parseTimestampPtr(v)
	if epoch == nil {
		return nil, nil
	}
	return epochToISOPtr(epoch), epoch
}
