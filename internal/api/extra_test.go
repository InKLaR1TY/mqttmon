package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/InKLaR1TY/mqttmon/internal/auth"
	"github.com/InKLaR1TY/mqttmon/internal/broker"
	"github.com/InKLaR1TY/mqttmon/internal/mqttclient"
	"github.com/InKLaR1TY/mqttmon/internal/packets"
	"github.com/InKLaR1TY/mqttmon/internal/rules"
	"github.com/InKLaR1TY/mqttmon/internal/storage"
)

type fullEnv struct {
	srv   *httptest.Server
	b     *broker.Broker
	st    *storage.Store
	a     *auth.Authenticator
	eng   *rules.Engine
	mqtt  string
	admin *http.Client
}

func setupFull(t *testing.T, opts Options) *fullEnv {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := storage.Open(storage.Options{Path: filepath.Join(t.TempDir(), "a.db"), Filters: []string{"#"}, FlushInterval: 20 * time.Millisecond}, log)
	if err != nil {
		t.Fatal(err)
	}
	a, err := auth.New(st, auth.Options{BcryptCost: bcrypt.MinCost, MaxFailures: 50})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []struct {
		n string
		r auth.Role
	}{{"admin", auth.RoleAdmin}, {"viewer", auth.RoleViewer}} {
		if err := a.PutUser(u.n, u.n+"-password", "", u.r, []auth.Rule{{Pattern: "public/#", Access: "read"}}); err != nil {
			t.Fatal(err)
		}
	}
	eng := rules.New(st, log)
	hub := NewHub()
	b := broker.New(broker.DefaultConfig(), a, broker.Hooks{
		OnPublish: func(m *broker.Message) {
			st.Add(&storage.Record{Time: m.Time, Topic: m.Topic, Payload: m.Payload, QoS: m.QoS, Retain: m.Retain, ClientID: m.ClientID})
			hub.Publish(m)
			eng.Observe(m.Topic, m.Payload, m.Time)
		},
		OnClientEvent: func(ev broker.ClientEvent) { LogClientEvent(eng, ev) },
	}, log)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go b.Serve(ln)
	opts.MQTTAddr = ln.Addr().String()
	static := fstest.MapFS{"index.html": {Data: []byte("<html>panel</html>")}}
	s := New(b, st, a, hub, static, opts, log)
	eng.SetNotifier(hub.Event)
	eng.SetPublisher(func(topic string, payload []byte) { _ = b.Publish(topic, payload, 1, false, "rules") })
	s.SetRules(eng)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		eng.Run(ctx)
		close(done)
	}()
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		srv.Close()
		b.Close()
		cancel()
		<-done
		st.Close()
	})
	adm := client(t)
	if code, _ := do(t, adm, "POST", srv.URL+"/api/auth/login", `{"username":"admin","password":"admin-password"}`, true); code != 200 {
		t.Fatal("admin login")
	}
	return &fullEnv{srv: srv, b: b, st: st, a: a, eng: eng, mqtt: ln.Addr().String(), admin: adm}
}

func doRaw(t *testing.T, c *http.Client, method, url, body string) (int, []byte, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if method != "GET" {
		req.Header.Set("X-Requested-With", "mqttmon")
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data, resp.Header
}

func eventually(t *testing.T, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !fn() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestDevicesAPI(t *testing.T) {
	e := setupFull(t, Options{})
	u := e.srv.URL
	if code, body, _ := doRaw(t, e.admin, "POST", u+"/api/devices", `{"id":"Bad Id"}`); code != 400 {
		t.Fatalf("bad id: %d %s", code, body)
	}
	if code, body, _ := doRaw(t, e.admin, "POST", u+"/api/devices", `{"id":"x","metrics":[{"source":"a/#/b"}]}`); code != 400 {
		t.Fatalf("bad source: %d %s", code, body)
	}
	dev := `{"id":"kitchen","name":"Кухня","kind":"tasmota","topics":["tele/kitchen/#","stat/kitchen/#"],"command_topic":"cmnd/kitchen/POWER",
		"metrics":[{"source":"tele/kitchen/SENSOR#AM2301.Temperature","label":"Температура","unit":"°C","digits":1},
		{"source":"tele/kitchen/SENSOR#AM2301.Humidity","label":"Влажность"},{"source":"stat/kitchen/RESULT#POWER","label":"Реле","kind":"binary","on_label":"вкл","off_label":"выкл"}]}`
	if code, body, _ := doRaw(t, e.admin, "POST", u+"/api/devices", dev); code != 201 {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, _, _ := doRaw(t, e.admin, "POST", u+"/api/devices", dev); code != 409 {
		t.Fatalf("duplicate: %d", code)
	}
	if err := e.b.Publish("tele/kitchen/SENSOR", []byte(`{"Time":"t","AM2301":{"Temperature":22.1,"Humidity":40},"TempUnit":"C"}`), 0, false, "test"); err != nil {
		t.Fatal(err)
	}
	_ = e.b.Publish("stat/kitchen/RESULT", []byte(`{"POWER":"ON"}`), 0, false, "test")
	var data struct {
		Metrics []MetricValue `json:"metrics"`
	}
	eventually(t, "device data", func() bool {
		_, body, _ := doRaw(t, e.admin, "GET", u+"/api/devices/kitchen/data", "")
		_ = json.Unmarshal(body, &data)
		return len(data.Metrics) == 3
	})
	if m := data.Metrics[0]; m.Label != "Температура" || m.Unit != "°C" || m.Value == nil || *m.Value != 22.1 || m.Topic != "tele/kitchen/SENSOR#AM2301.Temperature" {
		t.Fatalf("metric 0: %+v", m)
	}
	if m := data.Metrics[1]; m.Unit != "%" {
		t.Fatalf("unit fallback: %+v", m)
	}
	if m := data.Metrics[2]; m.Kind != "binary" || m.Value == nil || *m.Value != 1 {
		t.Fatalf("binary: %+v", m)
	}
	if code, _, _ := doRaw(t, e.admin, "PUT", u+"/api/devices/kitchen", `{"name":"Kitchen","topics":["tele/kitchen/#"],"metrics":[]}`); code != 200 {
		t.Fatal("update")
	}
	_, body, _ := doRaw(t, e.admin, "GET", u+"/api/devices/kitchen/data", "")
	_ = json.Unmarshal(body, &data)
	if len(data.Metrics) != 2 {
		t.Fatalf("auto metrics without profile metrics: %s", body)
	}
	viewer := client(t)
	do(t, viewer, "POST", u+"/api/auth/login", `{"username":"viewer","password":"viewer-password"}`, true)
	if code, body, _ := doRaw(t, viewer, "GET", u+"/api/devices", ""); code != 200 || string(body) != "[]\n" {
		t.Fatalf("viewer must not see devices outside ACL: %d %s", code, body)
	}
	if code, _, _ := doRaw(t, viewer, "DELETE", u+"/api/devices/kitchen", ""); code != 403 {
		t.Fatal("viewer delete")
	}
	if code, body, _ := doRaw(t, e.admin, "DELETE", u+"/api/devices/kitchen?history=1", ""); code != 200 || !strings.Contains(string(body), `"topics_deleted":1`) {
		t.Fatalf("delete: %d %s", code, body)
	}
	tops, _ := e.st.Topics(context.Background())
	for _, tp := range tops {
		if strings.HasPrefix(tp.Topic, "tele/kitchen/") {
			t.Fatalf("history not deleted: %s", tp.Topic)
		}
	}
	if code, _, _ := doRaw(t, e.admin, "GET", u+"/api/devices/kitchen", ""); code != 404 {
		t.Fatal("device must be gone")
	}
}

func TestDiscoverAndCSV(t *testing.T) {
	e := setupFull(t, Options{})
	u := e.srv.URL
	since := time.Now().Add(-time.Second).UnixMilli()
	_ = e.b.Publish("zigbee2mqtt/living", []byte(`{"temperature":21.5,"humidity":44,"battery":90,"linkquality":120}`), 0, false, "test")
	_ = e.b.Publish("shellies/plug1/relay/0/power", []byte("12.3"), 0, false, "test")
	_ = e.b.Publish("other/thing", []byte("hello"), 0, false, "test")
	var res struct {
		Topics []Discovered `json:"topics"`
	}
	eventually(t, "discover", func() bool {
		_, body, _ := doRaw(t, e.admin, "GET", u+"/api/discover?filter=%23&since="+itoa(since), "")
		_ = json.Unmarshal(body, &res)
		return len(res.Topics) == 3
	})
	byTopic := map[string]Discovered{}
	for _, d := range res.Topics {
		byTopic[d.Topic] = d
	}
	z := byTopic["zigbee2mqtt/living"]
	if z.Kind != "json" || len(z.Fields) != 4 || z.Fields[2].Path != "linkquality" || z.Fields[2].Unit != "LQI" {
		t.Fatalf("zigbee: %+v", z)
	}
	if s := byTopic["shellies/plug1/relay/0/power"]; s.Value == nil || *s.Value != 12.3 || s.Unit != "Вт" {
		t.Fatalf("shelly: %+v", s)
	}
	_, body, _ := doRaw(t, e.admin, "GET", u+"/api/discover?filter=zigbee2mqtt/%23", "")
	_ = json.Unmarshal(body, &res)
	if len(res.Topics) != 1 {
		t.Fatalf("filtered: %s", body)
	}
	if code, _, _ := doRaw(t, e.admin, "GET", u+"/api/discover?filter=a/%23/b", ""); code != 400 {
		t.Fatal("bad filter")
	}
	code, body, h := doRaw(t, e.admin, "GET", u+"/api/history.csv?topic="+escape("zigbee2mqtt/living#temperature")+"&from="+itoa(since), "")
	if code != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/csv") || !strings.Contains(string(body), ",21.5,") {
		t.Fatalf("csv: %d %s", code, body)
	}
	_, body, _ = doRaw(t, e.admin, "GET", u+"/api/history.csv?excel=1&topic="+escape("zigbee2mqtt/living#temperature")+"&from="+itoa(since), "")
	if !strings.HasPrefix(string(body), "\xEF\xBB\xBF") || !strings.Contains(string(body), ";21,5;") {
		t.Fatalf("excel csv: %s", body)
	}
}

func TestRulesEventsAPI(t *testing.T) {
	e := setupFull(t, Options{})
	u := e.srv.URL
	if code, _, _ := doRaw(t, e.admin, "POST", u+"/api/rules", `{"name":"x","source":"a","op":"between"}`); code != 400 {
		t.Fatal("bad rule accepted")
	}
	code, body, _ := doRaw(t, e.admin, "POST", u+"/api/rules", `{"name":"Жарко","device":"living","source":"zigbee2mqtt/living#temperature","op":"gt","threshold":30,"publish":true,"enabled":true}`)
	if code != 201 {
		t.Fatalf("create rule: %d %s", code, body)
	}
	var rule storage.Rule
	_ = json.Unmarshal(body, &rule)
	in := make(chan string, 10)
	sub, err := mqttclient.Connect(mqttclient.Options{Addr: e.mqtt, ClientID: "watcher", Username: "admin", Password: "admin-password", CleanSession: true,
		OnMessage: func(p *packetsPublish) { in <- p.Topic }})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if _, err := sub.Subscribe(sub0("alerts/#")); err != nil {
		t.Fatal(err)
	}
	_ = e.b.Publish("zigbee2mqtt/living", []byte(`{"temperature":35}`), 0, false, "test")
	select {
	case topic := <-in:
		if topic != "alerts/living" {
			t.Fatalf("alert topic %s", topic)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no MQTT alert")
	}
	var ev struct {
		Items        []storage.Event `json:"items"`
		Total        int             `json:"total"`
		ActiveAlerts int             `json:"active_alerts"`
	}
	eventually(t, "rule event", func() bool {
		_, body, _ := doRaw(t, e.admin, "GET", u+"/api/events?kind=rule_fired", "")
		_ = json.Unmarshal(body, &ev)
		return ev.Total == 1
	})
	if ev.ActiveAlerts != 1 || !strings.Contains(ev.Items[0].Message, "Жарко") {
		t.Fatalf("events: %+v", ev)
	}
	_, body, _ = doRaw(t, e.admin, "GET", u+"/api/events?kind=client_connected", "")
	_ = json.Unmarshal(body, &ev)
	if ev.Total != 1 || ev.Items[0].Source != "watcher" {
		t.Fatalf("client event: %s", body)
	}
	_, body, _ = doRaw(t, e.admin, "GET", u+"/api/events?kind=login&limit=1", "")
	_ = json.Unmarshal(body, &ev)
	if ev.Total < 1 {
		t.Fatalf("login event: %s", body)
	}
	_, body, _ = doRaw(t, e.admin, "GET", u+"/api/rules", "")
	var st []rules.Status
	_ = json.Unmarshal(body, &st)
	if len(st) != 1 || !st[0].Active {
		t.Fatalf("rule status: %s", body)
	}
	if code, _, _ := doRaw(t, e.admin, "PUT", u+"/api/rules/"+itoa(rule.ID), `{"name":"Жарко","source":"zigbee2mqtt/living#temperature","op":"gt","threshold":40,"enabled":true}`); code != 200 {
		t.Fatal("update rule")
	}
	if code, _, _ := doRaw(t, e.admin, "DELETE", u+"/api/rules/"+itoa(rule.ID), ""); code != 200 {
		t.Fatal("delete rule")
	}
	if code, _, _ := doRaw(t, e.admin, "DELETE", u+"/api/rules/"+itoa(rule.ID), ""); code != 404 {
		t.Fatal("delete missing rule")
	}
}

func TestAnonymousSetting(t *testing.T) {
	e := setupFull(t, Options{})
	u := e.srv.URL
	o := mqttclient.Options{Addr: e.mqtt, ClientID: "anon-sensor", CleanSession: true, Timeout: 2 * time.Second}
	if _, err := mqttclient.Connect(o); err == nil {
		t.Fatal("anonymous must be refused by default")
	}
	if code, body, _ := doRaw(t, e.admin, "PUT", u+"/api/settings/anonymous", `{"enabled":true}`); code != 200 {
		t.Fatalf("enable: %d %s", code, body)
	}
	c, err := mqttclient.Connect(o)
	if err != nil {
		t.Fatalf("anonymous connect: %v", err)
	}
	if err := c.Publish("sensors/anon/temperature", []byte("20"), 1, false); err != nil {
		t.Fatal(err)
	}
	codes, err := c.Subscribe(sub0("sensors/#"))
	if err == nil && len(codes) == 1 && codes[0] != 0x80 {
		t.Fatalf("anonymous subscribe must be refused: %v", codes)
	}
	_, body, _ := doRaw(t, e.admin, "GET", u+"/api/settings", "")
	if !strings.Contains(string(body), `"enabled":true`) {
		t.Fatalf("settings: %s", body)
	}
	if v, ok, _ := e.st.Setting(context.Background(), anonymousKey); !ok || !strings.Contains(v, "true") {
		t.Fatal("setting not persisted")
	}
	if code, _, _ := doRaw(t, e.admin, "PUT", u+"/api/settings/anonymous", `{"enabled":false}`); code != 200 {
		t.Fatal("disable")
	}
	select {
	case <-c.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("anonymous client must be disconnected")
	}
	locked := setupFull(t, Options{AnonymousLocked: true})
	if code, _, _ := doRaw(t, locked.admin, "PUT", locked.srv.URL+"/api/settings/anonymous", `{"enabled":true}`); code != 409 {
		t.Fatal("locked setting must not change")
	}
}

func TestConnectionInfoAndStream(t *testing.T) {
	e := setupFull(t, Options{PublicHost: "broker.lan"})
	_, body, _ := doRaw(t, e.admin, "GET", e.srv.URL+"/api/connection-info", "")
	var ci struct {
		LanIPs     []string `json:"lan_ips"`
		PublicHost string   `json:"public_host"`
		MQTTPort   int      `json:"mqtt_port"`
	}
	_ = json.Unmarshal(body, &ci)
	if ci.PublicHost != "broker.lan" || ci.MQTTPort == 0 || ci.LanIPs == nil {
		t.Fatalf("connection info: %s", body)
	}
	if code, _, _ := doRaw(t, e.admin, "GET", e.srv.URL+"/api/ws?stream=a/%23/b", ""); code != 400 {
		t.Fatal("bad stream filter must be rejected")
	}
}

type packetsPublish = packets.Publish

func sub0(f string) packets.Subscription { return packets.Subscription{Filter: f, QoS: 0} }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func escape(s string) string { return url.QueryEscape(s) }

func TestEventVisible(t *testing.T) {
	allow := func(topic string) bool { return strings.HasPrefix(topic, "sensors/") }
	fired := storage.Event{Kind: "rule_fired", Data: []byte(`{"key":"sensors/kit/temperature"}`)}
	other := storage.Event{Kind: "rule_fired", Data: []byte(`{"key":"tele/x/SENSOR#a"}`)}
	login := storage.Event{Kind: "login", Message: "Вход в панель"}
	if !EventVisible(nil, login) || !EventVisible(allow, fired) {
		t.Fatal("admin sees all, viewer sees allowed rule events")
	}
	if EventVisible(allow, other) || EventVisible(allow, login) {
		t.Fatal("viewer must not see foreign rule events or system events")
	}
}
