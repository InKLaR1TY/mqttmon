package ingest

import "testing"

func fieldMap(r Result) map[string]Field {
	m := map[string]Field{}
	for _, f := range r.Fields {
		m[f.Path] = f
	}
	return m
}

func TestScalars(t *testing.T) {
	cases := []struct {
		topic, in string
		v         float64
		ok        bool
		unit      string
		kind      Kind
	}{
		{"sensors/a/temperature", "23.5", 23.5, true, "°C", KindNumber},
		{"sensors/a/x", " -4 ", -4, true, "", KindNumber},
		{"sensors/a/door", "ON", 1, true, "", KindBinary},
		{"sensors/a/door", "off", 0, true, "", KindBinary},
		{"sensors/a/door", "true", 1, true, "", KindBinary},
		{"sensors/a/door", "closed", 0, true, "", KindBinary},
		{"sensors/a/door", "open", 1, true, "", KindBinary},
		{"shellies/plug1/relay/0/power", "12.3", 12.3, true, "Вт", KindNumber},
		{"shellies/plug1/relay/0/energy", "1500", 1500, true, "кВт·ч", KindNumber},
		{"esp-room/sensor/temperature/state", "21.4", 21.4, true, "°C", KindNumber},
		{"esp-room/sensor/humidity/state", "40", 40, true, "%", KindNumber},
		{"home/x", `"21.5"`, 21.5, true, "", KindNumber},
		{"home/x", "hello", 0, false, "", ""},
		{"home/x", "NaN", 0, false, "", ""},
		{"home/x", "", 0, false, "", ""},
		{"sensors/a/temperature", `{"value": 22.4, "unit": "°F"}`, 22.4, true, "°F", KindNumber},
		{"sensors/a/temperature", `{"value": 22.4}`, 22.4, true, "°C", KindNumber},
		{"sensors/a/x", `{"val": 3, "units": "м"}`, 3, true, "м", KindNumber},
		{"sensors/a/x", `{"v": true, "u": ""}`, 1, true, "", KindBinary},
	}
	for _, c := range cases {
		r := Parse(c.topic, []byte(c.in))
		if r.HasValue != c.ok || (c.ok && (r.Value != c.v || r.Unit != c.unit || r.Kind != c.kind)) {
			t.Errorf("Parse(%q, %q) = %+v, want %v %v %q %q", c.topic, c.in, r, c.v, c.ok, c.unit, c.kind)
		}
	}
}

func TestTasmota(t *testing.T) {
	r := Parse("tele/kitchen/SENSOR", []byte(`{"Time":"2024-01-01T10:00:00","AM2301":{"Temperature":22.1,"Humidity":40,"DewPoint":8.1},"TempUnit":"C"}`))
	if r.HasValue {
		t.Fatal("object without value must not have a single value")
	}
	m := fieldMap(r)
	if f := m["AM2301.Temperature"]; f.Value != 22.1 || f.Unit != "°C" || f.Kind != KindNumber {
		t.Errorf("temperature: %+v", f)
	}
	if f := m["AM2301.Humidity"]; f.Value != 40 || f.Unit != "%" {
		t.Errorf("humidity: %+v", f)
	}
	if _, ok := m["Time"]; ok {
		t.Error("Time must be skipped")
	}
	r = Parse("tele/kitchen/SENSOR", []byte(`{"DS18B20":{"Temperature":70.1},"TempUnit":"F"}`))
	if f := fieldMap(r)["DS18B20.Temperature"]; f.Unit != "°F" {
		t.Errorf("TempUnit F: %+v", f)
	}
	r = Parse("tele/plug/SENSOR", []byte(`{"ENERGY":{"Total":1.5,"Power":120,"Voltage":229,"Current":0.52}}`))
	m = fieldMap(r)
	if m["ENERGY.Power"].Unit != "Вт" || m["ENERGY.Voltage"].Unit != "В" || m["ENERGY.Current"].Unit != "А" || m["ENERGY.Total"].Unit != "кВт·ч" {
		t.Errorf("energy units: %+v", m)
	}
	r = Parse("stat/plug/RESULT", []byte(`{"POWER":"ON"}`))
	if f := fieldMap(r)["POWER"]; f.Kind != KindBinary || f.Value != 1 {
		t.Errorf("POWER: %+v", r)
	}
}

func TestZigbee2MQTT(t *testing.T) {
	r := Parse("zigbee2mqtt/living", []byte(`{"temperature":21.5,"humidity":44,"battery":90,"linkquality":120,"occupancy":false,"pressure":1001.2,"co2":612,"illuminance_lux":300,"voltage":3000,"device":{"ieeeAddr":"0x1"}}`))
	m := fieldMap(r)
	want := map[string]string{"temperature": "°C", "humidity": "%", "battery": "%", "linkquality": "LQI", "pressure": "гПа", "co2": "ppm", "illuminance_lux": "лк", "voltage": "В"}
	for k, u := range want {
		if f, ok := m[k]; !ok || f.Unit != u {
			t.Errorf("%s: %+v want unit %q", k, f, u)
		}
	}
	if f := m["occupancy"]; f.Kind != KindBinary || f.Value != 0 {
		t.Errorf("occupancy: %+v", f)
	}
	if _, ok := m["device.ieeeAddr"]; ok {
		t.Error("string fields must be skipped")
	}
}

func TestLimits(t *testing.T) {
	big := "{"
	for i := 0; i < 50; i++ {
		if i > 0 {
			big += ","
		}
		big += `"f` + string(rune('a'+i%26)) + string(rune('a'+i/26)) + `":1`
	}
	big += "}"
	if n := len(Parse("x", []byte(big)).Fields); n != MaxFields {
		t.Errorf("fields = %d, want %d", n, MaxFields)
	}
	deep := `{"a":{"b":{"c":{"d":{"e":1}},"x":2}}}`
	m := fieldMap(Parse("x", []byte(deep)))
	if _, ok := m["a.b.c.d.e"]; ok {
		t.Error("depth limit not applied")
	}
	if _, ok := m["a.b.x"]; !ok {
		t.Error("a.b.x missing")
	}
}

func TestSources(t *testing.T) {
	if tp, f := SplitSource("tele/k/SENSOR#AM2301.Temperature"); tp != "tele/k/SENSOR" || f != "AM2301.Temperature" {
		t.Error(tp, f)
	}
	if tp, f := SplitSource("tele/k/#"); tp != "tele/k/#" || f != "" {
		t.Error(tp, f)
	}
	if !MatchSource("tele/+/SENSOR#AM2301.Temperature", "tele/k/SENSOR#AM2301.Temperature") {
		t.Error("pattern with field")
	}
	if MatchSource("tele/+/SENSOR", "tele/k/SENSOR#AM2301.Temperature") {
		t.Error("base source must not match a field")
	}
	if !InPatterns([]string{"zigbee2mqtt/living"}, "zigbee2mqtt/living#temperature") {
		t.Error("device pattern must include fields")
	}
	if MetricName("esp/sensor/temp/state") != "temp" || MetricName("a/b#x.Humidity") != "Humidity" {
		t.Error("MetricName")
	}
}

func TestCommaAndNumericStrings(t *testing.T) {
	r := Parse("home/t", []byte("12,5"))
	if !r.HasValue || r.Value != 12.5 {
		t.Errorf("comma: %+v", r)
	}
	for _, bad := range []string{"1,2,3", "12,", ",5", "0123,4", "1e400", "0x10"} {
		if Parse("home/t", []byte(bad)).HasValue {
			t.Errorf("%q must not parse", bad)
		}
	}
	r = Parse("home/x", []byte(`{"temperature":"21,5","humidity":"40","serial":"0012345","name":"foo"}`))
	m := fieldMap(r)
	if m["temperature"].Value != 21.5 || m["humidity"].Value != 40 {
		t.Errorf("string numbers: %+v", r.Fields)
	}
	if _, ok := m["serial"]; ok {
		t.Error("leading zero strings are identifiers")
	}
	if _, ok := m["name"]; ok {
		t.Error("text must be skipped")
	}
}

func TestAlertsTopicsAreNotParsed(t *testing.T) {
	r := Parse("alerts/kitchen", []byte(`{"rule_id":1,"threshold":3}`))
	if r.HasValue || len(r.Fields) != 0 {
		t.Errorf("alerts must not produce series: %+v", r)
	}
}
