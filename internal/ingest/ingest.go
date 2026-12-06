package ingest

import (
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/InKLaR1TY/mqttmon/internal/topics"
)

const (
	MaxDepth  = 4
	MaxFields = 32
	FieldSep  = "#"
)

type Kind string

const (
	KindNumber Kind = "number"
	KindBinary Kind = "binary"
	KindText   Kind = "text"
)

type Field struct {
	Path  string  `json:"path"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit,omitempty"`
	Kind  Kind    `json:"kind"`
}

type Result struct {
	HasValue bool
	Value    float64
	Unit     string
	Kind     Kind
	Fields   []Field
}

func DerivedTopic(topic, path string) string { return topic + FieldSep + path }

func SplitSource(s string) (topic, field string) {
	if i := strings.Index(s, FieldSep); i >= 0 && i < len(s)-1 {
		return s[:i], s[i+1:]
	}
	return s, ""
}

func IsDerived(s string) bool {
	_, f := SplitSource(s)
	return f != ""
}

var decimalString = regexp.MustCompile(`^[+-]?(0|[1-9][0-9]{0,14})([.,][0-9]{1,15})?$`)

func parseDecimalString(s string) (float64, bool) {
	if !decimalString.MatchString(s) {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.Replace(s, ",", ".", 1), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func parseScalar(str string) (float64, Kind, bool) {
	if len(str) > 64 {
		return 0, "", false
	}
	if strings.Contains(str, ",") {
		if v, ok := parseDecimalString(str); ok {
			return v, KindNumber, true
		}
		return 0, "", false
	}
	if v, err := strconv.ParseFloat(str, 64); err == nil {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, "", false
		}
		return v, KindNumber, true
	}
	switch strings.ToLower(str) {
	case "true", "on", "open", "online", "yes":
		return 1, KindBinary, true
	case "false", "off", "closed", "close", "offline", "no":
		return 0, KindBinary, true
	}
	return 0, "", false
}

func cleanUnit(u string) string {
	u = strings.TrimSpace(u)
	if len(u) > 16 || !utf8.ValidString(u) {
		return ""
	}
	return u
}

func Parse(topic string, payload []byte) Result {
	var r Result
	if len(payload) == 0 || len(payload) > 16384 || strings.HasPrefix(topic, "alerts/") {
		return r
	}
	str := strings.TrimSpace(string(payload))
	if v, k, ok := parseScalar(str); ok {
		r.HasValue, r.Value, r.Kind = true, v, k
		if k == KindNumber {
			r.Unit = GuessUnit(MetricName(topic))
		}
		return r
	}
	if len(str) > 1 && str[0] == '"' && str[len(str)-1] == '"' {
		var s string
		if json.Unmarshal([]byte(str), &s) == nil {
			if v, k, ok := parseScalar(strings.TrimSpace(s)); ok {
				r.HasValue, r.Value, r.Kind = true, v, k
				if k == KindNumber {
					r.Unit = GuessUnit(MetricName(topic))
				}
			}
		}
		return r
	}
	if !strings.HasPrefix(str, "{") {
		return r
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(str), &obj); err != nil {
		return r
	}
	unit := ""
	for _, k := range []string{"unit", "units", "u"} {
		if s, ok := obj[k].(string); ok {
			unit = cleanUnit(s)
			break
		}
	}
	for _, k := range []string{"value", "val", "v"} {
		x, present := obj[k]
		if !present {
			continue
		}
		if v, kind, ok := scalarOf(x); ok {
			r.HasValue, r.Value, r.Kind, r.Unit = true, v, kind, unit
			if r.Unit == "" && kind == KindNumber {
				r.Unit = GuessUnit(MetricName(topic))
			}
			return r
		}
	}
	r.Unit = unit
	var fields []Field
	walk(obj, "", 1, &fields, obj)
	sort.SliceStable(fields, func(i, j int) bool { return fields[i].Path < fields[j].Path })
	if len(fields) > MaxFields {
		fields = fields[:MaxFields]
	}
	r.Fields = fields
	return r
}

func scalarOf(x any) (float64, Kind, bool) {
	switch v := x.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, "", false
		}
		return v, KindNumber, true
	case bool:
		if v {
			return 1, KindBinary, true
		}
		return 0, KindBinary, true
	case string:
		s := strings.TrimSpace(v)
		if f, ok := parseDecimalString(s); ok {
			return f, KindNumber, true
		}
		if f, k, ok := parseScalar(s); ok && k == KindBinary {
			return f, k, true
		}
	}
	return 0, "", false
}

var skipKeys = map[string]bool{"time": true, "ts": true, "timestamp": true, "unit": true, "units": true, "u": true, "tempunit": true, "uptimesec": true, "uptime": true, "last_seen": true, "id": true}

func walk(obj map[string]any, prefix string, depth int, out *[]Field, root map[string]any) {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if len(*out) >= MaxFields*2 {
			return
		}
		if k == "" || strings.ContainsAny(k, "#+/") {
			continue
		}
		if depth == 1 && skipKeys[strings.ToLower(k)] {
			continue
		}
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		switch x := obj[k].(type) {
		case map[string]any:
			if depth < MaxDepth {
				walk(x, path, depth+1, out, root)
			}
		default:
			if v, kind, ok := scalarOf(x); ok {
				f := Field{Path: path, Value: v, Kind: kind}
				if kind == KindNumber {
					f.Unit = unitFor(k, root)
				}
				*out = append(*out, f)
			}
		}
	}
}

func unitFor(key string, root map[string]any) string {
	u := GuessUnit(key)
	l := strings.ToLower(key)
	if strings.Contains(l, "temp") {
		if tu, ok := root["TempUnit"].(string); ok && strings.EqualFold(tu, "F") {
			return "°F"
		}
	}
	return u
}

func MetricName(topic string) string {
	t, f := SplitSource(topic)
	if f != "" {
		if i := strings.LastIndex(f, "."); i >= 0 {
			return f[i+1:]
		}
		return f
	}
	parts := strings.Split(t, "/")
	n := len(parts)
	if n == 0 {
		return ""
	}
	last := parts[n-1]
	switch strings.ToLower(last) {
	case "state", "value", "val":
		if n >= 2 {
			return parts[n-2]
		}
	}
	return last
}

func GuessUnit(name string) string {
	n := strings.ToLower(name)
	n = strings.NewReplacer("-", "_", " ", "_").Replace(n)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(n, s) {
				return true
			}
		}
		return false
	}
	switch {
	case n == "linkquality" || n == "lqi" || n == "link_quality":
		return "LQI"
	case n == "signal" || n == "wifi_signal" || n == "signal_strength":
		return "дБм"
	case has("humidity", "moisture") || n == "hum" || n == "rh":
		return "%"
	case has("temperature") || n == "temp" || strings.HasPrefix(n, "temp_") || strings.HasSuffix(n, "_temp") || n == "dewpoint":
		return "°C"
	case has("pressure") || n == "press":
		return "гПа"
	case has("co2", "eco2", "tvoc"):
		return "ppm"
	case has("battery") || n == "bat" || n == "batt":
		return "%"
	case has("energy", "kwh") || n == "total" || n == "today" || n == "yesterday":
		return "кВт·ч"
	case has("apparentpower", "reactivepower"):
		return "ВА"
	case has("power") || n == "watt" || n == "watts":
		return "Вт"
	case has("voltage") || n == "volt" || n == "volts":
		return "В"
	case has("current") || n == "amps" || n == "amp":
		return "А"
	case has("illuminance", "lux") || n == "light" || n == "brightness_lux":
		return "лк"
	case has("pm2_5", "pm25", "pm10", "pm1"):
		return "мкг/м³"
	case has("frequency") || n == "freq":
		return "Гц"
	}
	return ""
}

func FormatValue(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func MatchSource(source, key string) bool {
	sp, sf := SplitSource(source)
	kt, kf := SplitSource(key)
	return sf == kf && topics.Match(sp, kt)
}

func InPatterns(patterns []string, key string) bool {
	kt, _ := SplitSource(key)
	for _, p := range patterns {
		if topics.Match(p, kt) {
			return true
		}
	}
	return false
}

func FieldPayload(f Field) string {
	if f.Kind == KindBinary {
		if f.Value != 0 {
			return "true"
		}
		return "false"
	}
	return FormatValue(f.Value)
}

func ValidSource(s string) bool {
	t, f := SplitSource(s)
	if !topics.ValidFilter(t) || len(f) > 200 {
		return false
	}
	return !strings.ContainsAny(f, "/#+")
}
