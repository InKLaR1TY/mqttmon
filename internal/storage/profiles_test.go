package storage

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDerivedFields(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Now()
	s.Add(&Record{Time: now.Add(-2 * time.Second), Topic: "tele/kitchen/SENSOR", Payload: []byte(`{"Time":"x","AM2301":{"Temperature":21,"Humidity":40},"TempUnit":"C"}`)})
	s.Add(&Record{Time: now.Add(-time.Second), Topic: "tele/kitchen/SENSOR", Payload: []byte(`{"Time":"x","AM2301":{"Temperature":23,"Humidity":42},"TempUnit":"C"}`)})
	s.Add(&Record{Time: now, Topic: "tele/kitchen/STATE", Payload: []byte(`{"POWER":"ON"}`)})
	waitWritten(t, s, 3)
	tops, err := s.Topics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]TopicInfo{}
	for _, x := range tops {
		byName[x.Topic] = x
	}
	temp, ok := byName["tele/kitchen/SENSOR#AM2301.Temperature"]
	if !ok || temp.Unit != "°C" || temp.LastValue == nil || *temp.LastValue != 23 || temp.Source != "tele/kitchen/SENSOR" || temp.Field != "AM2301.Temperature" || temp.Count != 2 {
		t.Fatalf("derived temperature: %+v", temp)
	}
	if p := byName["tele/kitchen/STATE#POWER"]; p.LastPayload != "true" || p.LastValue == nil || *p.LastValue != 1 {
		t.Fatalf("binary field: %+v", p)
	}
	if raw := byName["tele/kitchen/SENSOR"]; raw.LastValue != nil || !strings.Contains(raw.LastPayload, "AM2301") {
		t.Fatalf("raw topic: %+v", raw)
	}
	pts, _, err := s.History(ctx, "tele/kitchen/SENSOR#AM2301.Humidity", now.Add(-time.Minute), now.Add(time.Second), 1)
	if err != nil || len(pts) != 1 || pts[0].Avg != 41 || pts[0].Count != 2 {
		t.Fatalf("history of field: %+v %v", pts, err)
	}
	n := 0
	if err := s.RawRange(ctx, "tele/kitchen/SENSOR#AM2301.Temperature", now.Add(-time.Minute), now.Add(time.Second), 0, func(r RawRow) error {
		n++
		return nil
	}); err != nil || n != 2 {
		t.Fatalf("raw range: %d %v", n, err)
	}
	if err := s.DeleteTopic(ctx, "tele/kitchen/SENSOR"); err != nil {
		t.Fatal(err)
	}
	tops, _ = s.Topics(ctx)
	for _, x := range tops {
		if strings.HasPrefix(x.Topic, "tele/kitchen/SENSOR") {
			t.Fatalf("derived topic not deleted: %s", x.Topic)
		}
	}
}

func TestDevicesRulesEventsSettings(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	d := Device{ID: "kitchen", Name: "Кухня", Kind: "tasmota", Topics: []string{"tele/kitchen/#"}, Metrics: []Metric{{Source: "tele/kitchen/SENSOR#AM2301.Temperature", Label: "Т"}}}
	if err := s.SaveDevice(ctx, &d, true); err != nil {
		t.Fatal(err)
	}
	d.Name = "Kitchen"
	if err := s.SaveDevice(ctx, &d, false); err != nil {
		t.Fatal(err)
	}
	got, err := s.Device(ctx, "kitchen")
	if err != nil || got.Name != "Kitchen" || len(got.Metrics) != 1 || got.CreatedAt == 0 {
		t.Fatalf("device: %+v %v", got, err)
	}
	if err := s.SaveDevice(ctx, &Device{ID: "nope"}, false); err != ErrNotFound {
		t.Fatalf("update missing: %v", err)
	}
	if err := s.DeleteDevice(ctx, "kitchen"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Device(ctx, "kitchen"); err != ErrNotFound {
		t.Fatal("device not deleted")
	}
	r := Rule{Name: "hot", Source: "a/b", Op: "gt", Threshold: 30, Enabled: true}
	if err := s.SaveRule(ctx, &r); err != nil || r.ID == 0 {
		t.Fatal(err)
	}
	list, _ := s.Rules(ctx)
	if len(list) != 1 || !list[0].Enabled || list[0].Threshold != 30 {
		t.Fatalf("rules: %+v", list)
	}
	for i := 0; i < 5; i++ {
		if err := s.AddEvent(ctx, &Event{Kind: "login", Level: "info", Message: "вход admin"}); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.AddEvent(ctx, &Event{Kind: "rule_fired", Level: "alert", Message: "жарко", Data: []byte(`{"a":1}`)})
	evs, total, err := s.Events(ctx, EventQuery{Kinds: []string{"login"}, Limit: 2, Offset: 2})
	if err != nil || total != 5 || len(evs) != 2 {
		t.Fatalf("events: %d %d %v", total, len(evs), err)
	}
	evs, total, _ = s.Events(ctx, EventQuery{Search: "жар"})
	if total != 1 || len(evs) != 1 || string(evs[0].Data) != `{"a":1}` {
		t.Fatalf("search: %+v", evs)
	}
	if err := s.PurgeEvents(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if _, total, _ = s.Events(ctx, EventQuery{}); total != 3 {
		t.Fatalf("purge: %d", total)
	}
	if err := s.SetSetting(ctx, "k", "v1"); err != nil {
		t.Fatal(err)
	}
	_ = s.SetSetting(ctx, "k", "v2")
	if v, ok, err := s.Setting(ctx, "k"); !ok || v != "v2" || err != nil {
		t.Fatalf("setting: %q %v %v", v, ok, err)
	}
}

func TestDeleteTopicKeepsSiblings(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Now()
	for _, tp := range []string{"a/b", "a/bc", "a/b/c", "a/b$"} {
		s.Add(&Record{Time: now, Topic: tp, Payload: []byte(`{"x":1,"y":2}`)})
	}
	s.Add(&Record{Time: now, Topic: "a/b", Payload: []byte(`{"x":3,"y":4}`)})
	waitWritten(t, s, 5)
	tops, _ := s.Topics(ctx)
	for _, x := range tops {
		if x.Topic == "a/b#x" && (x.Count != 2 || x.LastValue == nil || *x.LastValue != 3) {
			t.Fatalf("aggregated derived topic: %+v", x)
		}
	}
	if err := s.DeleteTopic(ctx, "a/b"); err != nil {
		t.Fatal(err)
	}
	tops, _ = s.Topics(ctx)
	got := map[string]bool{}
	for _, x := range tops {
		got[x.Topic] = true
	}
	for _, gone := range []string{"a/b", "a/b#x", "a/b#y"} {
		if got[gone] {
			t.Fatalf("%s not deleted", gone)
		}
	}
	for _, kept := range []string{"a/bc", "a/bc#x", "a/b/c", "a/b/c#y", "a/b$", "a/b$#x"} {
		if !got[kept] {
			t.Fatalf("%s deleted by mistake", kept)
		}
	}
}
