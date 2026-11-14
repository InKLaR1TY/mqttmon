package storage

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/InKLaR1TY/mqttmon/internal/auth"
)

func TestExtractValue(t *testing.T) {
	cases := []struct {
		in   string
		v    float64
		ok   bool
		unit string
	}{
		{"23.5", 23.5, true, ""},
		{" -4 ", -4, true, ""},
		{"1e3", 1000, true, ""},
		{"true", 1, true, ""},
		{"OFF", 0, true, ""},
		{"NaN", 0, false, ""},
		{"Inf", 0, false, ""},
		{`{"value": 40.1, "unit": "%"}`, 40.1, true, "%"},
		{`{"value": false}`, 0, true, ""},
		{`{"v": 3}`, 3, true, ""},
		{`{"temp": 3}`, 0, false, ""},
		{"hello", 0, false, ""},
		{"", 0, false, ""},
	}
	for _, c := range cases {
		v, ok, unit := ExtractValue([]byte(c.in))
		if ok != c.ok || (ok && v != c.v) || unit != c.unit {
			t.Errorf("ExtractValue(%q) = %v %v %q, want %v %v %q", c.in, v, ok, unit, c.v, c.ok, c.unit)
		}
	}
}

func open(t *testing.T, filters ...string) *Store {
	t.Helper()
	if filters == nil {
		filters = []string{"#"}
	}
	s, err := Open(Options{Path: filepath.Join(t.TempDir(), "t.db"), Filters: filters, FlushInterval: 20 * time.Millisecond},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func waitWritten(t *testing.T, s *Store, n uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for s.written.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("written %d, want %d", s.written.Load(), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHistoryAggregation(t *testing.T) {
	s := open(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// 60 values, one per second: 0..59
	for i := 0; i < 60; i++ {
		s.Add(&Record{Time: base.Add(time.Duration(i) * time.Second), Topic: "t", Payload: []byte{byte('0' + i%10)}})
	}
	s.Add(&Record{Time: base, Topic: "t", Payload: []byte("not a number")})
	waitWritten(t, s, 61)
	pts, bucket, err := s.History(context.Background(), "t", base, base.Add(60*time.Second), 6)
	if err != nil {
		t.Fatal(err)
	}
	if bucket != 10000 || len(pts) != 6 {
		t.Fatalf("bucket %d, points %d", bucket, len(pts))
	}
	for i, p := range pts {
		// each 10 s bucket holds digits 0..9: avg 4.5, min 0, max 9
		if p.Count != 10 || p.Avg != 4.5 || p.Min != 0 || p.Max != 9 || p.T != base.UnixMilli()+int64(i)*10000 {
			t.Errorf("bucket %d: %+v", i, p)
		}
	}
	msgs, err := s.Messages(context.Background(), "t", 5, time.Time{})
	if err != nil || len(msgs) != 5 || msgs[0].Time < msgs[4].Time {
		t.Fatalf("messages: %v %v", msgs, err)
	}
	tops, err := s.Topics(context.Background())
	if err != nil || len(tops) != 1 || tops[0].Count != 61 {
		t.Fatalf("topics: %+v %v", tops, err)
	}
}

func TestFilterAndRetained(t *testing.T) {
	s := open(t, "sensors/#")
	s.Add(&Record{Time: time.Now(), Topic: "other", Payload: []byte("1")})
	s.Add(&Record{Time: time.Now(), Topic: "sensors/x", Payload: []byte("1")})
	s.SetRetained("sensors/x", []byte("r"), 1, time.Now())
	s.SetRetained("gone", []byte("r"), 0, time.Now())
	s.SetRetained("gone", nil, 0, time.Now())
	waitWritten(t, s, 1)
	time.Sleep(100 * time.Millisecond)
	tops, _ := s.Topics(context.Background())
	if len(tops) != 1 || tops[0].Topic != "sensors/x" {
		t.Fatalf("filter not applied: %+v", tops)
	}
	ret, err := s.LoadRetained()
	if err != nil || len(ret) != 1 || ret[0].Topic != "sensors/x" || string(ret[0].Payload) != "r" {
		t.Fatalf("retained: %+v %v", ret, err)
	}
}

func TestUsersRoundTrip(t *testing.T) {
	s := open(t)
	u := auth.User{Username: "dev", PasswordHash: "$2a$04$abc", Role: auth.RoleDevice,
		ACL: []auth.Rule{{Pattern: "a/#", Access: "read"}}, CreatedAt: time.Now()}
	if err := s.SaveUser(u); err != nil {
		t.Fatal(err)
	}
	users, err := s.LoadUsers()
	if err != nil || len(users) != 1 || users[0].ACL[0].Pattern != "a/#" || users[0].Role != auth.RoleDevice {
		t.Fatalf("%+v %v", users, err)
	}
	if err := s.DeleteUser("dev"); err != nil {
		t.Fatal(err)
	}
	users, _ = s.LoadUsers()
	if len(users) != 0 {
		t.Fatal("user not deleted")
	}
}

func TestRetentionPurge(t *testing.T) {
	s, err := Open(Options{Path: filepath.Join(t.TempDir(), "r.db"), Filters: []string{"#"}, Retention: time.Hour,
		FlushInterval: 20 * time.Millisecond}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := time.Now().Add(-2 * time.Hour)
	s.Add(&Record{Time: old, Topic: "old/t", Payload: []byte("1")})
	s.Add(&Record{Time: old, Topic: "mixed/t", Payload: []byte("1")})
	s.Add(&Record{Time: time.Now(), Topic: "mixed/t", Payload: []byte("2")})
	waitWritten(t, s, 3)
	s.purge()
	msgs, _ := s.Messages(context.Background(), "mixed/t", 10, time.Time{})
	if len(msgs) != 1 || msgs[0].Payload != "2" {
		t.Fatalf("only the fresh message must remain: %+v", msgs)
	}
	if old, _ := s.Messages(context.Background(), "old/t", 10, time.Time{}); len(old) != 0 {
		t.Fatal("expired messages must be deleted")
	}
	tops, _ := s.Topics(context.Background())
	if len(tops) != 1 || tops[0].Topic != "mixed/t" {
		t.Fatalf("topic without messages in the retention window must disappear: %+v", tops)
	}
}
