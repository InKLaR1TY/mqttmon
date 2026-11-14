package topics

import (
	"fmt"
	"testing"
)

func TestValid(t *testing.T) {
	names := map[string]bool{"a": true, "a/b": true, "/": true, "a//b": true, "": false, "a/+": false, "a/#": false, "$SYS/x": true}
	for n, want := range names {
		if ValidName(n) != want {
			t.Errorf("ValidName(%q) = %v", n, !want)
		}
	}
	filters := map[string]bool{"#": true, "+": true, "a/+/b": true, "a/#": true, "+/+": true, "/#": true,
		"": false, "a#": false, "a/#/b": false, "a+/b": false, "a/b+": false, "##": false}
	for f, want := range filters {
		if ValidFilter(f) != want {
			t.Errorf("ValidFilter(%q) = %v", f, !want)
		}
	}
}

// Cases from section 4.7 of the MQTT 3.1.1 specification.
var matchCases = []struct {
	filter, topic string
	want          bool
}{
	{"sport/tennis/player1/#", "sport/tennis/player1", true},
	{"sport/tennis/player1/#", "sport/tennis/player1/ranking", true},
	{"sport/tennis/player1/#", "sport/tennis/player1/score/wimbledon", true},
	{"sport/#", "sport", true},
	{"#", "sport/tennis", true},
	{"sport/tennis/+", "sport/tennis/player1", true},
	{"sport/tennis/+", "sport/tennis/player1/ranking", false},
	{"sport/+", "sport", false},
	{"sport/+", "sport/", true},
	{"+/+", "/finance", true},
	{"/+", "/finance", true},
	{"+", "/finance", false},
	{"#", "$SYS/broker", false},
	{"+/monitor/Clients", "$SYS/monitor/Clients", false},
	{"$SYS/#", "$SYS/monitor/Clients", true},
	{"$SYS/monitor/+", "$SYS/monitor/Clients", true},
	{"a/b", "a/b", true},
	{"a/b", "a/c", false},
	{"home/+/temperature", "home/kitchen/temperature", true},
	{"home/+/temperature", "home/kitchen/humidity", false},
}

func TestMatch(t *testing.T) {
	for _, c := range matchCases {
		if got := Match(c.filter, c.topic); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.filter, c.topic, got, c.want)
		}
	}
}

func TestTrieAgreesWithMatch(t *testing.T) {
	tr := NewTrie()
	for i, c := range matchCases {
		tr.Add(c.filter, fmt.Sprint("c", i), 1)
	}
	for _, c := range matchCases {
		got := tr.Match(c.topic)
		for i, cc := range matchCases {
			id := fmt.Sprint("c", i)
			_, in := got[id]
			if want := Match(cc.filter, c.topic); in != want {
				t.Errorf("trie topic %q filter %q: got %v want %v", c.topic, cc.filter, in, want)
			}
		}
	}
}

func TestTrieRemoveAndQoS(t *testing.T) {
	tr := NewTrie()
	tr.Add("a/+", "x", 0)
	tr.Add("a/b", "x", 1)
	tr.Add("#", "y", 0)
	if got := tr.Match("a/b"); got["x"] != 1 || len(got) != 2 {
		t.Fatalf("overlap should give max qos once: %v", got)
	}
	if tr.Count() != 3 {
		t.Fatalf("count %d", tr.Count())
	}
	if !tr.Remove("a/b", "x") || tr.Remove("a/b", "x") {
		t.Fatal("remove semantics")
	}
	if got := tr.Match("a/b"); got["x"] != 0 {
		t.Fatalf("after remove: %v", got)
	}
	tr.Remove("a/+", "x")
	tr.Remove("#", "y")
	if len(tr.root.children) != 0 || tr.Count() != 0 {
		t.Fatalf("trie not pruned: %v", tr.root.children)
	}
}

func TestCovers(t *testing.T) {
	cases := []struct {
		rule, filter string
		want         bool
	}{
		{"#", "a/b", true},
		{"#", "#", true},
		{"a/#", "a", true},
		{"a/#", "a/+/c", true},
		{"a/#", "b/#", false},
		{"a/+", "a/b", true},
		{"a/+", "a/+", true},
		{"a/+", "a/#", false},
		{"a/b", "a/+", false},
		{"a/+/c", "a/x/c", true},
		{"a/+/c", "a/x/d", false},
		{"sensors/%u/#", "sensors/%u/t", true},
		{"#", "$SYS/#", false},
		{"$SYS/#", "$SYS/broker/uptime", true},
		{"a", "a/b", false},
	}
	for _, c := range cases {
		if got := Covers(c.rule, c.filter); got != c.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", c.rule, c.filter, got, c.want)
		}
	}
}

func BenchmarkTrieMatch(b *testing.B) {
	tr := NewTrie()
	for i := 0; i < 1000; i++ {
		tr.Add(fmt.Sprintf("home/room%d/+", i), fmt.Sprint("c", i), 1)
	}
	tr.Add("home/#", "all", 0)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tr.Match("home/room500/temperature")
	}
}
