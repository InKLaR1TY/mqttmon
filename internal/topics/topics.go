// Package topics implements MQTT topic name / topic filter validation,
// wildcard matching (section 4.7 of MQTT 3.1.1) and a subscription trie.
package topics

import (
	"strings"
	"sync"

	"github.com/InKLaR1TY/mqttmon/internal/packets"
)

// MaxLevels limits the number of levels in a topic or filter. The standard
// does not set a limit; brokers do, to bound trie depth and matching cost.
const MaxLevels = 64

// ValidName reports whether s is a valid topic name for PUBLISH:
// non-empty, no wildcard characters, valid UTF-8, at most 65535 bytes.
func ValidName(s string) bool {
	if s == "" || len(s) > 65535 || strings.ContainsAny(s, "+#") {
		return false
	}
	return strings.Count(s, "/") < MaxLevels && packets.ValidUTF8([]byte(s))
}

// ValidFilter reports whether s is a valid topic filter for SUBSCRIBE.
// '#' must be the last character and occupy a whole level; '+' must occupy
// a whole level.
func ValidFilter(s string) bool {
	if s == "" || len(s) > 65535 || !packets.ValidUTF8([]byte(s)) {
		return false
	}
	levels := strings.Split(s, "/")
	if len(levels) > MaxLevels {
		return false
	}
	for i, l := range levels {
		if strings.Contains(l, "#") {
			if l != "#" || i != len(levels)-1 {
				return false
			}
		}
		if strings.Contains(l, "+") && l != "+" {
			return false
		}
	}
	return true
}

// Match reports whether topic name matches the filter. Filters that start
// with a wildcard do not match topics that start with '$' (section 4.7.2).
func Match(filter, topic string) bool {
	if topic != "" && topic[0] == '$' && filter != "" && (filter[0] == '+' || filter[0] == '#') {
		return false
	}
	f := strings.Split(filter, "/")
	t := strings.Split(topic, "/")
	for i, fl := range f {
		if fl == "#" {
			return true // also matches the parent level: "a/#" matches "a"
		}
		if i >= len(t) {
			return false
		}
		if fl != "+" && fl != t[i] {
			return false
		}
	}
	return len(f) == len(t)
}

// Covers reports whether every topic matched by filter is also matched by
// rule, i.e. rule is at least as broad as filter. It is used by the ACL to
// decide whether a subscription is permitted.
func Covers(rule, filter string) bool {
	if filter != "" && filter[0] == '$' && rule != "" && (rule[0] == '+' || rule[0] == '#') {
		return false
	}
	r := strings.Split(rule, "/")
	f := strings.Split(filter, "/")
	for i := 0; ; i++ {
		if i < len(r) && r[i] == "#" {
			return true
		}
		if i == len(r) && i == len(f) {
			return true
		}
		if i >= len(r) || i >= len(f) {
			return false
		}
		switch {
		case f[i] == "#":
			return false
		case r[i] == "+":
		case f[i] == "+":
			return false
		case r[i] != f[i]:
			return false
		}
	}
}

// Trie stores subscriptions (client ID -> granted QoS) by topic filter and
// finds all subscribers of a topic name in O(levels) for exact paths.
type Trie struct {
	mu   sync.RWMutex
	root *node
	n    int
}

type node struct {
	children map[string]*node
	subs     map[string]byte
}

// NewTrie returns an empty subscription trie.
func NewTrie() *Trie { return &Trie{root: &node{}} }

// Add inserts or updates a subscription. It reports whether it was new.
func (t *Trie) Add(filter, clientID string, qos byte) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.root
	for _, l := range strings.Split(filter, "/") {
		if n.children == nil {
			n.children = make(map[string]*node)
		}
		c, ok := n.children[l]
		if !ok {
			c = &node{}
			n.children[l] = c
		}
		n = c
	}
	if n.subs == nil {
		n.subs = make(map[string]byte)
	}
	_, existed := n.subs[clientID]
	n.subs[clientID] = qos
	if !existed {
		t.n++
	}
	return !existed
}

// Remove deletes a subscription and prunes empty nodes. It reports whether
// the subscription existed.
func (t *Trie) Remove(filter, clientID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	levels := strings.Split(filter, "/")
	path := make([]*node, 0, len(levels)+1)
	n := t.root
	path = append(path, n)
	for _, l := range levels {
		c, ok := n.children[l]
		if !ok {
			return false
		}
		n = c
		path = append(path, n)
	}
	if _, ok := n.subs[clientID]; !ok {
		return false
	}
	delete(n.subs, clientID)
	t.n--
	for i := len(levels) - 1; i >= 0; i-- {
		child := path[i+1]
		if len(child.subs) > 0 || len(child.children) > 0 {
			break
		}
		delete(path[i].children, levels[i])
	}
	return true
}

// Count returns the number of stored subscriptions.
func (t *Trie) Count() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.n
}

// Match returns the subscribers of a topic name with the maximum granted QoS
// over all their matching filters (overlapping subscriptions are delivered
// once, section 3.3.5).
func (t *Trie) Match(topic string) map[string]byte {
	levels := strings.Split(topic, "/")
	out := make(map[string]byte)
	t.mu.RLock()
	defer t.mu.RUnlock()
	matchNode(t.root, levels, 0, topic != "" && topic[0] == '$', out)
	return out
}

func add(out map[string]byte, subs map[string]byte) {
	for id, q := range subs {
		if old, ok := out[id]; !ok || q > old {
			out[id] = q
		}
	}
}

func matchNode(n *node, levels []string, i int, dollar bool, out map[string]byte) {
	wild := !(dollar && i == 0)
	if wild {
		if c, ok := n.children["#"]; ok {
			add(out, c.subs)
		}
	}
	if i == len(levels) {
		add(out, n.subs)
		return
	}
	if c, ok := n.children[levels[i]]; ok {
		matchNode(c, levels, i+1, dollar, out)
	}
	if wild {
		if c, ok := n.children["+"]; ok {
			matchNode(c, levels, i+1, dollar, out)
		}
	}
}
