package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/InKLaR1TY/mqttmon/internal/auth"
	"github.com/InKLaR1TY/mqttmon/internal/broker"
	"github.com/InKLaR1TY/mqttmon/internal/ingest"
	"github.com/InKLaR1TY/mqttmon/internal/rules"
	"github.com/InKLaR1TY/mqttmon/internal/storage"
	"github.com/InKLaR1TY/mqttmon/internal/topics"
)

const anonymousKey = "anonymous"

var (
	deviceIDRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	metricKinds = map[string]bool{"": true, "number": true, "binary": true, "text": true}
)

func validFilter(f string) bool { return topics.ValidFilter(f) }

func (s *Server) SetRules(e *rules.Engine) { s.rules = e }

func (s *Server) event(kind, level, source, message string, data any) {
	if s.rules != nil {
		s.rules.Log(kind, level, source, message, data)
	}
}

func truncStr(v string, n int) string {
	if len(v) <= n {
		return v
	}
	return v[:n] + "…"
}

func (s *Server) routesExtra(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/connection-info", s.authed(false, s.connectionInfo))
	mux.HandleFunc("GET /api/devices", s.authed(false, s.listDevices))
	mux.HandleFunc("POST /api/devices", s.authed(true, s.createDevice))
	mux.HandleFunc("GET /api/devices/{id}", s.authed(false, s.getDevice))
	mux.HandleFunc("PUT /api/devices/{id}", s.authed(true, s.updateDevice))
	mux.HandleFunc("DELETE /api/devices/{id}", s.authed(true, s.deleteDevice))
	mux.HandleFunc("GET /api/devices/{id}/data", s.authed(false, s.deviceData))
	mux.HandleFunc("GET /api/discover", s.authed(true, s.discover))
	mux.HandleFunc("GET /api/settings", s.authed(true, s.getSettings))
	mux.HandleFunc("PUT /api/settings/anonymous", s.authed(true, s.putAnonymous))
	mux.HandleFunc("GET /api/rules", s.authed(false, s.listRules))
	mux.HandleFunc("POST /api/rules", s.authed(true, s.createRule))
	mux.HandleFunc("PUT /api/rules/{id}", s.authed(true, s.updateRule))
	mux.HandleFunc("DELETE /api/rules/{id}", s.authed(true, s.deleteRule))
	mux.HandleFunc("GET /api/events", s.authed(false, s.listEvents))
	mux.HandleFunc("GET /api/history.csv", s.authed(false, s.historyCSV))
}

func portOf(addr string) int {
	if addr == "" {
		return 0
	}
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

func LANAddresses() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	type cand struct {
		ip   string
		rank int
	}
	var out []cand
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(ifc.Name)
		virtual := strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "veth") ||
			strings.HasPrefix(name, "virbr") || strings.Contains(name, "vethernet") || strings.Contains(name, "virtualbox") ||
			strings.Contains(name, "vmware") || strings.HasPrefix(name, "tun") || strings.HasPrefix(name, "tap") || strings.HasPrefix(name, "zt")
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipn.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			rank := 2
			if ip4.IsPrivate() {
				rank = 0
				if ip4[0] == 172 && ip4[1] >= 17 {
					rank = 1
				}
			}
			if virtual {
				rank = 3
			}
			out = append(out, cand{ip: ip4.String(), rank: rank})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].rank < out[j].rank })
	ips := make([]string, 0, len(out))
	for _, c := range out {
		ips = append(ips, c.ip)
	}
	return ips
}

func (s *Server) connectionInfo(w http.ResponseWriter, r *http.Request) {
	hostname, _ := os.Hostname()
	anon, _ := s.auth.Anonymous()
	_, inDocker := os.Stat("/.dockerenv")
	writeJSON(w, http.StatusOK, map[string]any{
		"lan_ips":     LANAddresses(),
		"public_host": s.opts.PublicHost,
		"hostname":    hostname,
		"mqtt_port":   portOf(s.opts.MQTTAddr),
		"mqtts_port":  portOf(s.opts.MQTTSAddr),
		"anonymous":   anon,
		"in_docker":   inDocker == nil,
	})
}

func validateDevice(d *storage.Device) error {
	d.Name = strings.TrimSpace(d.Name)
	if !deviceIDRe.MatchString(d.ID) {
		return errors.New("id must be 1-64 characters [a-z0-9_-], starting with a letter or digit")
	}
	if d.Name == "" {
		d.Name = d.ID
	}
	if len(d.Name) > 80 {
		return errors.New("name must be at most 80 characters")
	}
	if len(d.Kind) > 32 {
		return errors.New("kind must be at most 32 characters")
	}
	if len(d.Topics) == 0 {
		d.Topics = []string{"sensors/" + d.ID + "/#"}
	}
	if len(d.Topics) > 16 {
		return errors.New("at most 16 topic filters")
	}
	for i, t := range d.Topics {
		t = strings.TrimSpace(t)
		d.Topics[i] = t
		if !topics.ValidFilter(t) || strings.HasPrefix(t, "$") {
			return fmt.Errorf("invalid topic filter %q", t)
		}
	}
	if len(d.Metrics) > 64 {
		return errors.New("at most 64 metrics")
	}
	for i := range d.Metrics {
		m := &d.Metrics[i]
		m.Source = strings.TrimSpace(m.Source)
		if m.Source == "" || !ingest.ValidSource(m.Source) {
			return fmt.Errorf("invalid metric source %q", m.Source)
		}
		if len(m.Label) > 80 || len(m.Unit) > 16 || len(m.OnLabel) > 40 || len(m.OffLabel) > 40 {
			return fmt.Errorf("metric %q: label or unit too long", m.Source)
		}
		if m.Digits != nil && (*m.Digits < 0 || *m.Digits > 6) {
			return fmt.Errorf("metric %q: digits must be 0..6", m.Source)
		}
		if !metricKinds[m.Kind] {
			return fmt.Errorf("metric %q: kind must be number, binary or text", m.Source)
		}
	}
	d.CommandTopic = strings.TrimSpace(d.CommandTopic)
	if d.CommandTopic != "" && (!topics.ValidName(d.CommandTopic) || strings.HasPrefix(d.CommandTopic, "$")) {
		return errors.New("invalid command topic")
	}
	return nil
}

func (s *Server) deviceVisible(r *http.Request, d storage.Device) bool {
	f := s.topicFilter(identityFrom(r))
	if f == nil {
		return true
	}
	for _, t := range d.Topics {
		if f(t) {
			return true
		}
	}
	return false
}

func (s *Server) listDevices(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.Devices(r.Context())
	if err != nil {
		s.internal(w, err)
		return
	}
	out := list[:0]
	for _, d := range list {
		if s.deviceVisible(r, d) {
			out = append(out, d)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getDevice(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.Device(r.Context(), r.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) || (err == nil && !s.deviceVisible(r, d)) {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) createDevice(w http.ResponseWriter, r *http.Request) {
	var d storage.Device
	if !readJSON(w, r, &d) {
		return
	}
	if err := validateDevice(&d); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.store.Device(r.Context(), d.ID); err == nil {
		writeError(w, http.StatusConflict, "device with this id already exists")
		return
	}
	if err := s.store.SaveDevice(r.Context(), &d, true); err != nil {
		s.internal(w, err)
		return
	}
	s.event("device_created", rules.LevelInfo, d.ID, fmt.Sprintf("Добавлено устройство «%s» (%s)", d.Name, strings.Join(d.Topics, ", ")), nil)
	writeJSON(w, http.StatusCreated, d)
}

func (s *Server) updateDevice(w http.ResponseWriter, r *http.Request) {
	var d storage.Device
	if !readJSON(w, r, &d) {
		return
	}
	d.ID = r.PathValue("id")
	if err := validateDevice(&d); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	err := s.store.SaveDevice(r.Context(), &d, false)
	if errors.Is(err, storage.ErrNotFound) {
		if err = s.store.SaveDevice(r.Context(), &d, true); err == nil {
			s.event("device_created", rules.LevelInfo, d.ID, fmt.Sprintf("Добавлено устройство «%s»", d.Name), nil)
		}
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) deleteDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d, err := s.store.Device(r.Context(), id)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	deleted := 0
	if r.URL.Query().Get("history") == "1" {
		list, err := s.store.Topics(r.Context())
		if err != nil {
			s.internal(w, err)
			return
		}
		for _, t := range list {
			if t.Field == "" && ingest.InPatterns(d.Topics, t.Topic) {
				if err := s.store.DeleteTopic(r.Context(), t.Topic); err != nil {
					s.internal(w, err)
					return
				}
				s.b.ClearRetained(t.Topic)
				deleted++
			}
		}
		_ = s.store.DeleteTopic(r.Context(), "alerts/"+id)
		if rl, err := s.store.Rules(r.Context()); err == nil {
			for _, x := range rl {
				if x.Device == id {
					_ = s.store.DeleteRule(r.Context(), x.ID)
				}
			}
			if s.rules != nil {
				s.rules.Reload()
			}
		}
	}
	if err := s.store.DeleteDevice(r.Context(), id); err != nil && !errors.Is(err, storage.ErrNotFound) {
		s.internal(w, err)
		return
	}
	s.event("device_deleted", rules.LevelInfo, id, fmt.Sprintf("Удалено устройство «%s»", d.Name), map[string]any{"topics_deleted": deleted})
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "topics_deleted": deleted})
}

type MetricValue struct {
	Source  string   `json:"source"`
	Topic   string   `json:"topic"`
	Label   string   `json:"label"`
	Unit    string   `json:"unit,omitempty"`
	Kind    string   `json:"kind"`
	Value   *float64 `json:"value"`
	Payload string   `json:"payload"`
	LastTS  int64    `json:"last_ts"`
	Count   int64    `json:"count"`
}

func kindOf(t storage.TopicInfo) string {
	if t.LastValue == nil {
		return "text"
	}
	if ingest.Parse(t.Topic, []byte(t.LastPayload)).Kind == ingest.KindBinary {
		return "binary"
	}
	return "number"
}

func resolveMetrics(d storage.Device, all []storage.TopicInfo) []MetricValue {
	out := []MetricValue{}
	if len(d.Metrics) == 0 {
		for _, t := range all {
			if !ingest.InPatterns(d.Topics, t.Topic) {
				continue
			}
			if t.Field == "" && t.LastValue == nil && hasFields(all, t.Topic) {
				continue
			}
			out = append(out, MetricValue{Source: t.Topic, Topic: t.Topic, Label: ingest.MetricName(t.Topic), Unit: t.Unit, Kind: kindOf(t),
				Value: t.LastValue, Payload: t.LastPayload, LastTS: t.LastTS, Count: t.Count})
		}
		return out
	}
	for _, m := range d.Metrics {
		if m.Hidden {
			continue
		}
		for _, t := range all {
			if !ingest.MatchSource(m.Source, t.Topic) {
				continue
			}
			mv := MetricValue{Source: m.Source, Topic: t.Topic, Label: m.Label, Unit: m.Unit, Kind: m.Kind,
				Value: t.LastValue, Payload: t.LastPayload, LastTS: t.LastTS, Count: t.Count}
			if mv.Label == "" {
				mv.Label = ingest.MetricName(t.Topic)
			}
			if mv.Unit == "" {
				mv.Unit = t.Unit
			}
			if mv.Kind == "" {
				mv.Kind = kindOf(t)
			}
			out = append(out, mv)
		}
	}
	return out
}

func hasFields(all []storage.TopicInfo, topic string) bool {
	for _, t := range all {
		if t.Source == topic {
			return true
		}
	}
	return false
}

func (s *Server) deviceData(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.Device(r.Context(), r.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) || (err == nil && !s.deviceVisible(r, d)) {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	all, err := s.store.Topics(r.Context())
	if err != nil {
		s.internal(w, err)
		return
	}
	visible := all[:0]
	for _, t := range all {
		if s.canSee(r, t.Topic) {
			visible = append(visible, t)
		}
	}
	vals := resolveMetrics(d, visible)
	var last int64
	for _, v := range vals {
		if v.LastTS > last {
			last = v.LastTS
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"device": d, "metrics": vals, "last_ts": last})
}

type DiscoveredField struct {
	Path  string  `json:"path"`
	Topic string  `json:"topic"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit,omitempty"`
	Kind  string  `json:"kind"`
}

type Discovered struct {
	Topic     string            `json:"topic"`
	LastTS    int64             `json:"last_ts"`
	Count     int64             `json:"count"`
	Payload   string            `json:"payload"`
	Value     *float64          `json:"value"`
	Unit      string            `json:"unit,omitempty"`
	Kind      string            `json:"kind"`
	Fields    []DiscoveredField `json:"fields"`
	Client    string            `json:"client,omitempty"`
	Retained  bool              `json:"retained"`
	ClaimedBy string            `json:"claimed_by,omitempty"`
}

func (s *Server) discover(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := q.Get("filter")
	if filter == "" {
		filter = "#"
	}
	if !topics.ValidFilter(filter) {
		writeError(w, http.StatusBadRequest, "invalid topic filter")
		return
	}
	since, err := parseTime(q.Get("since"), time.Now().Add(-15*time.Minute))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad 'since'")
		return
	}
	list, err := s.store.TopicsSince(r.Context(), since)
	if err != nil {
		s.internal(w, err)
		return
	}
	devices, _ := s.store.Devices(r.Context())
	retained := s.b.RetainedTopics()
	out := []Discovered{}
	for _, t := range list {
		if t.Field != "" || strings.HasPrefix(t.Topic, "$") || !topics.Match(filter, t.Topic) {
			continue
		}
		res := ingest.Parse(t.Topic, []byte(t.LastPayload))
		d := Discovered{Topic: t.Topic, LastTS: t.LastTS, Count: t.Count, Payload: truncStr(t.LastPayload, 1024), Unit: res.Unit,
			Kind: "text", Fields: []DiscoveredField{}, Client: t.LastClient, Retained: retained[t.Topic]}
		if res.HasValue {
			v := res.Value
			d.Value, d.Kind = &v, string(res.Kind)
		} else if len(res.Fields) > 0 {
			d.Kind = "json"
		}
		for _, f := range res.Fields {
			d.Fields = append(d.Fields, DiscoveredField{Path: f.Path, Topic: ingest.DerivedTopic(t.Topic, f.Path), Value: f.Value, Unit: f.Unit, Kind: string(f.Kind)})
		}
		for _, dev := range devices {
			if ingest.InPatterns(dev.Topics, t.Topic) {
				d.ClaimedBy = dev.ID
				break
			}
		}
		out = append(out, d)
		if len(out) >= 300 {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Topic < out[j].Topic })
	writeJSON(w, http.StatusOK, map[string]any{"filter": filter, "since": since.UnixMilli(), "now": time.Now().UnixMilli(), "topics": out})
}

type anonymousSetting struct {
	Enabled bool        `json:"enabled"`
	ACL     []auth.Rule `json:"acl"`
}

func DefaultAnonymousACL() []auth.Rule { return []auth.Rule{{Pattern: "#", Access: auth.AccessWrite}} }

func ApplySavedAnonymous(ctx context.Context, store *storage.Store, a *auth.Authenticator) (bool, error) {
	v, ok, err := store.Setting(ctx, anonymousKey)
	if err != nil || !ok {
		return false, err
	}
	var st anonymousSetting
	if err := json.Unmarshal([]byte(v), &st); err != nil {
		return false, err
	}
	if st.ACL == nil {
		st.ACL = DefaultAnonymousACL()
	}
	return st.Enabled, a.SetAnonymous(st.Enabled, st.ACL)
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	enabled, acl := s.auth.Anonymous()
	if !s.opts.AnonymousLocked {
		acl = DefaultAnonymousACL()
		if v, ok, _ := s.store.Setting(r.Context(), anonymousKey); ok {
			var st anonymousSetting
			if json.Unmarshal([]byte(v), &st) == nil && len(st.ACL) > 0 {
				acl = st.ACL
			}
		}
	}
	if acl == nil {
		acl = []auth.Rule{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"anonymous": map[string]any{"enabled": enabled, "acl": acl, "locked": s.opts.AnonymousLocked, "default_acl": DefaultAnonymousACL()},
	})
}

func (s *Server) putAnonymous(w http.ResponseWriter, r *http.Request) {
	if s.opts.AnonymousLocked {
		writeError(w, http.StatusConflict, "anonymous access is set by MQTTMON_ALLOW_ANONYMOUS / --allow-anonymous and cannot be changed in the panel")
		return
	}
	var req anonymousSetting
	if !readJSON(w, r, &req) {
		return
	}
	if req.ACL == nil {
		req.ACL = DefaultAnonymousACL()
	}
	if err := s.auth.SetAnonymous(req.Enabled, req.ACL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	data, _ := json.Marshal(req)
	if err := s.store.SetSetting(r.Context(), anonymousKey, string(data)); err != nil {
		s.internal(w, err)
		return
	}
	n := s.b.DisconnectUser("")
	admin := identityFrom(r).Username
	if req.Enabled {
		s.log.Warn("anonymous MQTT access enabled in the panel", "admin", admin)
		s.event("settings", rules.LevelWarn, admin, "Включено подключение датчиков без пароля", map[string]any{"acl": req.ACL})
	} else {
		s.log.Info("anonymous MQTT access disabled in the panel", "admin", admin, "disconnected", n)
		s.event("settings", rules.LevelInfo, admin, "Подключение без пароля выключено", nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "enabled": req.Enabled, "acl": req.ACL, "disconnected": n})
}

func (s *Server) listRules(w http.ResponseWriter, r *http.Request) {
	if s.rules == nil {
		list, err := s.store.Rules(r.Context())
		if err != nil {
			s.internal(w, err)
			return
		}
		out := make([]rules.Status, 0, len(list))
		for _, x := range list {
			out = append(out, rules.Status{Rule: x, Keys: []rules.KeyStatus{}})
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	st := s.rules.Statuses()
	f := s.topicFilter(identityFrom(r))
	out := st[:0]
	for _, x := range st {
		if f == nil || f(x.Source) {
			sort.Slice(x.Keys, func(i, j int) bool { return x.Keys[i].Key < x.Keys[j].Key })
			out = append(out, x)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) saveRule(w http.ResponseWriter, r *http.Request, id int64) {
	var req storage.Rule
	if !readJSON(w, r, &req) {
		return
	}
	req.ID = id
	if err := rules.Validate(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	err := s.store.SaveRule(r.Context(), &req)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "rule not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	if s.rules != nil {
		s.rules.Reload()
	}
	status := http.StatusOK
	if id == 0 {
		status = http.StatusCreated
	}
	writeJSON(w, status, req)
}

func (s *Server) createRule(w http.ResponseWriter, r *http.Request) { s.saveRule(w, r, 0) }

func ruleID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad rule id")
		return 0, false
	}
	return id, true
}

func (s *Server) updateRule(w http.ResponseWriter, r *http.Request) {
	if id, ok := ruleID(w, r); ok {
		s.saveRule(w, r, id)
	}
}

func (s *Server) deleteRule(w http.ResponseWriter, r *http.Request) {
	id, ok := ruleID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteRule(r.Context(), id); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "rule not found")
		} else {
			s.internal(w, err)
		}
		return
	}
	if s.rules != nil {
		s.rules.Reload()
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	eq := storage.EventQuery{Level: q.Get("level"), Search: q.Get("q")}
	if k := q.Get("kind"); k != "" {
		for _, x := range strings.Split(k, ",") {
			if x = strings.TrimSpace(x); x != "" {
				eq.Kinds = append(eq.Kinds, x)
			}
		}
	}
	eq.Limit, _ = strconv.Atoi(q.Get("limit"))
	eq.Offset, _ = strconv.Atoi(q.Get("offset"))
	eq.SinceID, _ = strconv.ParseInt(q.Get("since_id"), 10, 64)
	allow := s.topicFilter(identityFrom(r))
	offset, limit := eq.Offset, eq.Limit
	if allow != nil {
		eq.Kinds = []string{"rule_fired", "rule_cleared"}
		eq.Offset, eq.Limit = 0, 500
	}
	list, total, err := s.store.Events(r.Context(), eq)
	if err != nil {
		s.internal(w, err)
		return
	}
	if allow != nil {
		vis := make([]storage.Event, 0, len(list))
		for _, ev := range list {
			if EventVisible(allow, ev) {
				vis = append(vis, ev)
			}
		}
		total = int64(len(vis))
		if limit <= 0 || limit > 500 {
			limit = 50
		}
		if offset < 0 || offset > len(vis) {
			offset = len(vis)
		}
		end := offset + limit
		if end > len(vis) {
			end = len(vis)
		}
		list = vis[offset:end]
	}
	active := 0
	if s.rules != nil {
		for _, st := range s.rules.Statuses() {
			if st.Active && (allow == nil || allow(st.Source)) {
				active++
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list, "total": total, "active_alerts": active})
}

func (s *Server) historyCSV(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	topic := q.Get("topic")
	if topic == "" {
		writeError(w, http.StatusBadRequest, "topic is required")
		return
	}
	if !s.canSee(r, topic) {
		writeError(w, http.StatusForbidden, "no read access to this topic")
		return
	}
	now := time.Now()
	to, err1 := parseTime(q.Get("to"), now)
	from, err2 := parseTime(q.Get("from"), to.Add(-24*time.Hour))
	if err1 != nil || err2 != nil || !to.After(from) {
		writeError(w, http.StatusBadRequest, "from/to must be unix milliseconds or RFC 3339, from < to")
		return
	}
	excel := q.Get("excel") == "1"
	name := strings.NewReplacer("/", "_", "#", "__", "+", "_", " ", "_", "\"", "").Replace(topic)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s_%s.csv"`, name, from.Format("20060102-1504")))
	w.WriteHeader(http.StatusOK)
	cw := csv.NewWriter(w)
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	if excel {
		w.Write([]byte("\xEF\xBB\xBF"))
		cw.Comma = ';'
		num = func(v float64) string { return strings.Replace(strconv.FormatFloat(v, 'f', -1, 64), ".", ",", 1) }
	}
	_ = cw.Write([]string{"timestamp_ms", "time", "topic", "value", "payload", "client_id"})
	_ = s.store.RawRange(r.Context(), topic, from, to, 200000, func(row storage.RawRow) error {
		val := ""
		if row.Value != nil {
			val = num(*row.Value)
		}
		return cw.Write([]string{strconv.FormatInt(row.TS, 10), time.UnixMilli(row.TS).Format("2006-01-02 15:04:05.000"), csvSafe(topic), val,
			csvSafe(storage.PayloadString(row.Payload)), csvSafe(row.ClientID)})
	})
	cw.Flush()
}

func LogClientEvent(e *rules.Engine, ev broker.ClientEvent) {
	if e == nil {
		return
	}
	who := ev.ClientID
	if ev.Username != "" && ev.Username != ev.ClientID {
		who += " (пользователь " + ev.Username + ")"
	} else if ev.Anonymous {
		who += " (без пароля)"
	}
	data := map[string]any{"client_id": ev.ClientID, "username": ev.Username, "remote": ev.Remote}
	if ev.Connected {
		e.Log("client_connected", rules.LevelInfo, ev.ClientID, "Подключился клиент "+who+" с адреса "+ev.Remote, data)
		return
	}
	data["reason"] = ev.Reason
	switch {
	case ev.WillTopic != "":
		data["will_topic"] = ev.WillTopic
		e.Log("client_disconnected", rules.LevelWarn, ev.ClientID, "Клиент "+who+" потерял связь ("+ev.Reason+"), отправлено Last Will в "+ev.WillTopic, data)
	case ev.Graceful:
		e.Log("client_disconnected", rules.LevelInfo, ev.ClientID, "Клиент "+who+" отключился", data)
	default:
		e.Log("client_disconnected", rules.LevelWarn, ev.ClientID, "Клиент "+who+" отключился: "+ev.Reason, data)
	}
}

func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}
