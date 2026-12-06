package rules

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/InKLaR1TY/mqttmon/internal/storage"
)

type recorder struct {
	mu        sync.Mutex
	events    []storage.Event
	published []string
}

func (r *recorder) kinds() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.events {
		out = append(out, e.Kind)
	}
	return out
}

func setup(t *testing.T, rules ...storage.Rule) (*Engine, *recorder, *storage.Store) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := storage.Open(storage.Options{Path: filepath.Join(t.TempDir(), "r.db"), Filters: []string{"#"}}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for i := range rules {
		if err := Validate(&rules[i]); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveRule(context.Background(), &rules[i]); err != nil {
			t.Fatal(err)
		}
	}
	rec := &recorder{}
	e := New(st, log)
	e.SetNotifier(func(ev storage.Event) {
		rec.mu.Lock()
		rec.events = append(rec.events, ev)
		rec.mu.Unlock()
	})
	e.SetPublisher(func(topic string, payload []byte) {
		rec.mu.Lock()
		rec.published = append(rec.published, topic)
		rec.mu.Unlock()
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	e.Reload()
	return e, rec, st
}

func waitKinds(t *testing.T, rec *recorder, want ...string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := rec.kinds()
		if len(got) == len(want) {
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("events %v, want %v", got, want)
				}
			}
			return
		}
		if len(got) > len(want) || time.Now().After(deadline) {
			t.Fatalf("events %v, want %v", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestValidate(t *testing.T) {
	bad := []storage.Rule{
		{Name: "", Source: "a", Op: OpGT},
		{Name: "x", Source: "a/#/b", Op: OpGT},
		{Name: "x", Source: "a", Op: "between"},
		{Name: "x", Source: "a", Op: OpNoData, Minutes: 0},
		{Name: "x", Source: "a", Op: OpGT, Device: "bad device"},
	}
	for _, r := range bad {
		if Validate(&r) == nil {
			t.Errorf("rule %+v must be rejected", r)
		}
	}
	ok := storage.Rule{Name: "x", Source: "tele/+/SENSOR#AM2301.Temperature", Op: OpGE, Threshold: 1}
	if err := Validate(&ok); err != nil {
		t.Error(err)
	}
}

func TestThresholdFireAndClear(t *testing.T) {
	e, rec, st := setup(t, storage.Rule{Name: "Жарко", Device: "kitchen", Source: "tele/kitchen/SENSOR#AM2301.Temperature", Op: OpGT, Threshold: 30, Publish: true, Enabled: true})
	now := time.Now()
	e.Observe("tele/kitchen/SENSOR", []byte(`{"AM2301":{"Temperature":25}}`), now)
	e.Observe("tele/kitchen/SENSOR", []byte(`{"AM2301":{"Temperature":31.5}}`), now)
	e.Observe("tele/kitchen/SENSOR", []byte(`{"AM2301":{"Temperature":33}}`), now)
	waitKinds(t, rec, "rule_fired")
	if s := e.Statuses(); len(s) != 1 || !s[0].Active || len(s[0].Keys) != 1 || *s[0].Keys[0].Value != 33 {
		t.Fatalf("status: %+v", s)
	}
	e.Observe("tele/kitchen/SENSOR", []byte(`{"AM2301":{"Temperature":29}}`), now)
	waitKinds(t, rec, "rule_fired", "rule_cleared")
	rec.mu.Lock()
	pub := append([]string(nil), rec.published...)
	rec.mu.Unlock()
	if len(pub) != 2 || pub[0] != "alerts/kitchen" {
		t.Fatalf("published: %v", pub)
	}
	evs, total, err := st.Events(context.Background(), storage.EventQuery{Kinds: []string{"rule_fired"}})
	if err != nil || total != 1 || evs[0].Level != LevelAlert {
		t.Fatalf("stored events: %+v %v", evs, err)
	}
}

func TestPlainAndWildcard(t *testing.T) {
	e, rec, _ := setup(t, storage.Rule{Name: "leak", Source: "sensors/+/leak", Op: OpEQ, Threshold: 1, Enabled: true},
		storage.Rule{Name: "off", Source: "sensors/x/leak", Op: OpEQ, Threshold: 1, Enabled: false})
	now := time.Now()
	e.Observe("sensors/bath/leak", []byte("true"), now)
	e.Observe("sensors/kitchen/leak", []byte(`{"value": 1}`), now)
	e.Observe("sensors/x/temperature", []byte("1"), now)
	waitKinds(t, rec, "rule_fired", "rule_fired")
	if e.ActiveCount() != 1 {
		t.Fatalf("active rules: %d", e.ActiveCount())
	}
}

func TestNoData(t *testing.T) {
	e, rec, _ := setup(t, storage.Rule{Name: "silent", Source: "sensors/a/temperature", Op: OpNoData, Minutes: 1, Enabled: true})
	base := time.Now()
	var mu sync.Mutex
	cur := base
	e.mu.Lock()
	e.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return cur
	}
	e.mu.Unlock()
	e.CheckNow()
	time.Sleep(50 * time.Millisecond)
	if len(rec.kinds()) != 0 {
		t.Fatal("fired too early")
	}
	mu.Lock()
	cur = base.Add(2 * time.Minute)
	mu.Unlock()
	e.CheckNow()
	waitKinds(t, rec, "rule_fired")
	e.Observe("sensors/a/temperature", []byte("20"), base.Add(2*time.Minute))
	waitKinds(t, rec, "rule_fired", "rule_cleared")
}
