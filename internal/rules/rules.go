package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/InKLaR1TY/mqttmon/internal/ingest"
	"github.com/InKLaR1TY/mqttmon/internal/storage"
)

const (
	OpGT     = "gt"
	OpLT     = "lt"
	OpGE     = "ge"
	OpLE     = "le"
	OpEQ     = "eq"
	OpNE     = "ne"
	OpNoData = "nodata"

	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelAlert = "alert"

	maxEvents = 20000
)

var ErrInvalid = errors.New("invalid rule")

var deviceRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{0,64}$`)

func Validate(r *storage.Rule) error {
	r.Name = strings.TrimSpace(r.Name)
	r.Source = strings.TrimSpace(r.Source)
	if r.Name == "" || len(r.Name) > 120 {
		return fmt.Errorf("%w: name must be 1-120 characters", ErrInvalid)
	}
	if !deviceRe.MatchString(r.Device) {
		return fmt.Errorf("%w: device must be [A-Za-z0-9_.-]", ErrInvalid)
	}
	if r.Source == "" || !ingest.ValidSource(r.Source) {
		return fmt.Errorf("%w: source must be a topic, topic#field or a topic filter", ErrInvalid)
	}
	switch r.Op {
	case OpGT, OpLT, OpGE, OpLE, OpEQ, OpNE:
		if math.IsNaN(r.Threshold) || math.IsInf(r.Threshold, 0) {
			return fmt.Errorf("%w: bad threshold", ErrInvalid)
		}
	case OpNoData:
		if r.Minutes < 1 || r.Minutes > 7*24*60 {
			return fmt.Errorf("%w: minutes must be 1..10080", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: op must be gt, lt, ge, le, eq, ne or nodata", ErrInvalid)
	}
	return nil
}

func Matches(source, key string) bool { return ingest.MatchSource(source, key) }

func check(op string, v, th float64) bool {
	switch op {
	case OpGT:
		return v > th
	case OpLT:
		return v < th
	case OpGE:
		return v >= th
	case OpLE:
		return v <= th
	case OpEQ:
		return math.Abs(v-th) < 1e-9
	case OpNE:
		return math.Abs(v-th) >= 1e-9
	}
	return false
}

func OpSymbol(op string) string {
	switch op {
	case OpGT:
		return ">"
	case OpLT:
		return "<"
	case OpGE:
		return "≥"
	case OpLE:
		return "≤"
	case OpEQ:
		return "="
	case OpNE:
		return "≠"
	}
	return op
}

type keyState struct {
	Active    bool
	Value     float64
	HasValue  bool
	LastTS    time.Time
	Since     time.Time
	Unit      string
	SeenFirst bool
}

type ruleState struct {
	rule storage.Rule
	keys map[string]*keyState
}

type KeyStatus struct {
	Key    string   `json:"key"`
	Active bool     `json:"active"`
	Value  *float64 `json:"value,omitempty"`
	Unit   string   `json:"unit,omitempty"`
	LastTS int64    `json:"last_ts,omitempty"`
	Since  int64    `json:"since,omitempty"`
}

type Status struct {
	storage.Rule
	Active bool        `json:"active"`
	Keys   []KeyStatus `json:"keys"`
}

type sample struct {
	topic   string
	payload []byte
	ts      time.Time
}

type Engine struct {
	store   *storage.Store
	log     *slog.Logger
	notify  func(storage.Event)
	publish func(topic string, payload []byte)

	samples chan sample
	events  chan storage.Event
	reload  chan chan struct{}

	mu    sync.Mutex
	rules []*ruleState
	now   func() time.Time
}

func New(store *storage.Store, log *slog.Logger) *Engine {
	return &Engine{store: store, log: log, samples: make(chan sample, 8192), events: make(chan storage.Event, 1024),
		reload: make(chan chan struct{}), now: time.Now}
}

func (e *Engine) SetNotifier(fn func(storage.Event)) { e.notify = fn }

func (e *Engine) SetPublisher(fn func(topic string, payload []byte)) { e.publish = fn }

func (e *Engine) Observe(topic string, payload []byte, ts time.Time) {
	if strings.HasPrefix(topic, "$") {
		return
	}
	select {
	case e.samples <- sample{topic: topic, payload: payload, ts: ts}:
	default:
	}
}

func (e *Engine) Log(kind, level, source, message string, data any) {
	ev := storage.Event{TS: e.now().UnixMilli(), Kind: kind, Level: level, Source: source, Message: message}
	if data != nil {
		ev.Data, _ = json.Marshal(data)
	}
	select {
	case e.events <- ev:
	default:
		e.log.Warn("event queue full, event dropped", "kind", kind)
	}
}

func (e *Engine) Reload() {
	done := make(chan struct{})
	select {
	case e.reload <- done:
		<-done
	case <-time.After(5 * time.Second):
	}
}

func (e *Engine) load(ctx context.Context) {
	list, err := e.store.Rules(ctx)
	if err != nil {
		e.log.Error("rules: load", "err", err)
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	old := map[int64]*ruleState{}
	for _, rs := range e.rules {
		old[rs.rule.ID] = rs
	}
	var known []storage.TopicInfo
	loadedTopics := false
	next := make([]*ruleState, 0, len(list))
	for _, r := range list {
		rs := &ruleState{rule: r, keys: map[string]*keyState{}}
		if o, ok := old[r.ID]; ok && o.rule.Source == r.Source && o.rule.Op == r.Op && o.rule.Threshold == r.Threshold && o.rule.Minutes == r.Minutes && o.rule.Enabled == r.Enabled {
			rs.keys = o.keys
		} else if r.Enabled && r.Op == OpNoData {
			if !loadedTopics {
				known, _ = e.store.Topics(ctx)
				loadedTopics = true
			}
			now := e.now()
			for _, t := range known {
				if Matches(r.Source, t.Topic) {
					last := time.UnixMilli(t.LastTS)
					if last.Before(now.Add(-time.Duration(r.Minutes) * time.Minute)) {
						last = now
					}
					rs.keys[t.Topic] = &keyState{LastTS: last}
				}
			}
			if t, _ := ingest.SplitSource(r.Source); len(rs.keys) == 0 && !strings.ContainsAny(t, "+#") {
				rs.keys[r.Source] = &keyState{LastTS: now}
			}
		}
		next = append(next, rs)
	}
	e.rules = next
}

func (e *Engine) Statuses() []Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Status, 0, len(e.rules))
	for _, rs := range e.rules {
		st := Status{Rule: rs.rule, Keys: []KeyStatus{}}
		for k, ks := range rs.keys {
			s := KeyStatus{Key: k, Active: ks.Active, Unit: ks.Unit}
			if ks.HasValue {
				v := ks.Value
				s.Value = &v
			}
			if !ks.LastTS.IsZero() {
				s.LastTS = ks.LastTS.UnixMilli()
			}
			if ks.Active {
				s.Since = ks.Since.UnixMilli()
				st.Active = true
			}
			st.Keys = append(st.Keys, s)
		}
		out = append(out, st)
	}
	return out
}

func (e *Engine) ActiveCount() int {
	n := 0
	for _, s := range e.Statuses() {
		if s.Active {
			n++
		}
	}
	return n
}

func (e *Engine) Run(ctx context.Context) {
	e.load(ctx)
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	purge := time.NewTicker(time.Hour)
	defer purge.Stop()
	for {
		select {
		case <-ctx.Done():
			e.drainEvents()
			return
		case done := <-e.reload:
			e.load(ctx)
			close(done)
		case s := <-e.samples:
			e.handleSample(s)
		case ev := <-e.events:
			e.write(ev)
		case <-tick.C:
			e.checkNoData()
		case <-purge.C:
			if err := e.store.PurgeEvents(context.Background(), maxEvents); err != nil {
				e.log.Error("events purge", "err", err)
			}
		}
	}
}

func (e *Engine) drainEvents() {
	for {
		select {
		case ev := <-e.events:
			e.write(ev)
		default:
			return
		}
	}
}

func (e *Engine) write(ev storage.Event) {
	if err := e.store.AddEvent(context.Background(), &ev); err != nil {
		e.log.Error("event write", "err", err)
		return
	}
	if e.notify != nil {
		e.notify(ev)
	}
}

type reading struct {
	key   string
	value float64
	unit  string
}

func (e *Engine) handleSample(s sample) {
	res := ingest.Parse(s.topic, s.payload)
	var rs []reading
	if res.HasValue {
		rs = append(rs, reading{key: s.topic, value: res.Value, unit: res.Unit})
	}
	for _, f := range res.Fields {
		rs = append(rs, reading{key: ingest.DerivedTopic(s.topic, f.Path), value: f.Value, unit: f.Unit})
	}
	e.mu.Lock()
	var fired []func()
	for _, st := range e.rules {
		r := st.rule
		if !r.Enabled {
			continue
		}
		if r.Op == OpNoData {
			for _, key := range append([]string{s.topic}, keysOf(rs)...) {
				if !Matches(r.Source, key) {
					continue
				}
				ks := st.keys[key]
				if ks == nil {
					if len(st.keys) >= 1000 {
						continue
					}
					ks = &keyState{}
					st.keys[key] = ks
				}
				ks.LastTS = s.ts
				if ks.Active {
					ks.Active = false
					fired = append(fired, e.clearFn(r, key, nil, ""))
				}
			}
			continue
		}
		for _, rd := range rs {
			if !Matches(r.Source, rd.key) {
				continue
			}
			ks := st.keys[rd.key]
			if ks == nil {
				if len(st.keys) >= 1000 {
					continue
				}
				ks = &keyState{}
				st.keys[rd.key] = ks
			}
			ks.Value, ks.HasValue, ks.LastTS, ks.Unit = rd.value, true, s.ts, rd.unit
			bad := check(r.Op, rd.value, r.Threshold)
			v := rd.value
			if bad && !ks.Active {
				ks.Active, ks.Since = true, s.ts
				fired = append(fired, e.fireFn(r, rd.key, &v, rd.unit))
			} else if !bad && ks.Active {
				ks.Active = false
				fired = append(fired, e.clearFn(r, rd.key, &v, rd.unit))
			}
		}
	}
	e.mu.Unlock()
	for _, f := range fired {
		f()
	}
}

func keysOf(rs []reading) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.key)
	}
	return out
}

func (e *Engine) checkNoData() {
	now := e.now()
	e.mu.Lock()
	var fired []func()
	for _, st := range e.rules {
		r := st.rule
		if !r.Enabled || r.Op != OpNoData {
			continue
		}
		limit := time.Duration(r.Minutes) * time.Minute
		for key, ks := range st.keys {
			if !ks.Active && now.Sub(ks.LastTS) >= limit {
				ks.Active, ks.Since = true, now
				fired = append(fired, e.fireFn(r, key, nil, ""))
			}
		}
	}
	e.mu.Unlock()
	for _, f := range fired {
		f()
	}
}

func (e *Engine) CheckNow() { e.checkNoData() }

func fmtVal(v *float64, unit string) string {
	if v == nil {
		return ""
	}
	s := ingest.FormatValue(math.Round(*v*1000) / 1000)
	if unit != "" {
		s += " " + unit
	}
	return s
}

func (e *Engine) condition(r storage.Rule) string {
	if r.Op == OpNoData {
		return fmt.Sprintf("нет данных %d мин", r.Minutes)
	}
	return OpSymbol(r.Op) + " " + ingest.FormatValue(r.Threshold)
}

func alertTopic(r storage.Rule) string {
	if r.Device != "" {
		return "alerts/" + r.Device
	}
	return fmt.Sprintf("alerts/rule-%d", r.ID)
}

func (e *Engine) describe(r storage.Rule, key string) string {
	if r.Device == "" || e.store == nil {
		return key
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	d, err := e.store.Device(ctx, r.Device)
	if err != nil {
		return key
	}
	name := d.Name
	if name == "" {
		name = d.ID
	}
	for _, m := range d.Metrics {
		if m.Label != "" && (m.Source == key || ingest.MatchSource(m.Source, key)) {
			return name + ", " + m.Label
		}
	}
	return name + ", " + key
}

func (e *Engine) fireFn(r storage.Rule, key string, v *float64, unit string) func() {
	return func() {
		what := e.describe(r, key)
		msg := fmt.Sprintf("Правило «%s»: %s, условие %s", r.Name, what, e.condition(r))
		if v != nil {
			msg = fmt.Sprintf("Правило «%s»: %s = %s, условие %s", r.Name, what, fmtVal(v, unit), e.condition(r))
		}
		e.Log("rule_fired", LevelAlert, r.Device, msg, map[string]any{"rule_id": r.ID, "key": key, "value": v, "op": r.Op, "threshold": r.Threshold, "device": r.Device})
		e.publishAlert(r, key, v, "fired")
	}
}

func (e *Engine) clearFn(r storage.Rule, key string, v *float64, unit string) func() {
	return func() {
		what := e.describe(r, key)
		msg := fmt.Sprintf("Правило «%s»: %s вернулось в норму", r.Name, what)
		if v != nil {
			msg = fmt.Sprintf("Правило «%s»: %s = %s, вернулось в норму", r.Name, what, fmtVal(v, unit))
		}
		e.Log("rule_cleared", LevelInfo, r.Device, msg, map[string]any{"rule_id": r.ID, "key": key, "value": v, "device": r.Device})
		e.publishAlert(r, key, v, "cleared")
	}
}

func (e *Engine) publishAlert(r storage.Rule, key string, v *float64, state string) {
	if !r.Publish || e.publish == nil {
		return
	}
	data, _ := json.Marshal(map[string]any{"rule_id": r.ID, "rule": r.Name, "state": state, "source": key, "value": v,
		"op": r.Op, "threshold": r.Threshold, "minutes": r.Minutes, "ts": e.now().UnixMilli()})
	e.publish(alertTopic(r), data)
}
