package api

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/InKLaR1TY/mqttmon/internal/broker"
	"github.com/InKLaR1TY/mqttmon/internal/ingest"
	"github.com/InKLaR1TY/mqttmon/internal/storage"
	"github.com/InKLaR1TY/mqttmon/internal/topics"
)

// Hub fans live data out to panel WebSocket connections. Messages are
// coalesced: every flush interval each connection gets the latest message
// of every topic that changed (plus the number of messages since the last
// flush), so the panel stays responsive under thousands of messages/s.
type Hub struct {
	mu             sync.Mutex
	clients        map[*wsClient]struct{}
	pending        map[string]*pendingTopic
	clientsChanged bool
	streams        map[*streamClient]struct{}
}

type streamClient struct {
	send    chan []byte
	filter  string
	allow   func(topic string) bool
	buf     []*broker.Message
	dropped int
}

const streamBuffer = 400

type pendingTopic struct {
	msg   *broker.Message
	count int
}

type wsClient struct {
	send  chan []byte
	allow func(topic string) bool // nil = every topic (admin)
}

// LiveMessage is the panel representation of a message.
type LiveMessage struct {
	Topic    string   `json:"topic"`
	Payload  string   `json:"payload"`
	Value    *float64 `json:"value"`
	Unit     string   `json:"unit,omitempty"`
	T        int64    `json:"t"`
	QoS      byte     `json:"qos"`
	Retain   bool     `json:"retain"`
	ClientID string   `json:"client_id"`
	Count    int      `json:"count"`
	Kind     string   `json:"kind,omitempty"`
	Source   string   `json:"source,omitempty"`
	Field    string   `json:"field,omitempty"`
}

// NewHub creates a hub.
func NewHub() *Hub {
	return &Hub{clients: map[*wsClient]struct{}{}, pending: map[string]*pendingTopic{}, streams: map[*streamClient]struct{}{}}
}

// Publish records a message for the next flush. Called from the broker hook,
// so it only does a map update.
func (h *Hub) Publish(m *broker.Message) {
	h.mu.Lock()
	if len(h.clients) > 0 {
		p := h.pending[m.Topic]
		if p == nil {
			if len(h.pending) < 10000 {
				h.pending[m.Topic] = &pendingTopic{msg: m, count: 1}
			}
		} else {
			p.msg = m
			p.count++
		}
	}
	for sc := range h.streams {
		if !topics.Match(sc.filter, m.Topic) {
			continue
		}
		if len(sc.buf) < streamBuffer {
			sc.buf = append(sc.buf, m)
		} else {
			sc.dropped++
		}
	}
	h.mu.Unlock()
}

// ClientsChanged notes that a client connected or disconnected.
func (h *Hub) ClientsChanged() {
	h.mu.Lock()
	h.clientsChanged = true
	h.mu.Unlock()
}

func toLive(m *broker.Message, count int) []LiveMessage {
	res := ingest.Parse(m.Topic, m.Payload)
	lm := LiveMessage{Topic: m.Topic, Payload: storage.PayloadString(truncate(m.Payload, 1024)), Unit: res.Unit,
		T: m.Time.UnixMilli(), QoS: m.QoS, Retain: m.Retain, ClientID: m.ClientID, Count: count}
	if res.HasValue {
		v := res.Value
		lm.Value = &v
		lm.Kind = string(res.Kind)
	}
	out := []LiveMessage{lm}
	for _, f := range res.Fields {
		v := f.Value
		out = append(out, LiveMessage{Topic: ingest.DerivedTopic(m.Topic, f.Path), Payload: ingest.FieldPayload(f), Value: &v, Unit: f.Unit,
			T: lm.T, QoS: m.QoS, Retain: m.Retain, ClientID: m.ClientID, Count: count, Kind: string(f.Kind), Source: m.Topic, Field: f.Path})
	}
	return out
}

func truncate(b []byte, n int) []byte {
	if len(b) > n {
		return b[:n]
	}
	return b
}

func (h *Hub) broadcast(data []byte) {
	for c := range h.clients {
		select {
		case c.send <- data:
		default: // slow panel connection: skip this update
		}
	}
}

// Run flushes pending data until ctx is done.
func (h *Hub) Run(ctx context.Context, statsFn func() any) {
	flush := time.NewTicker(500 * time.Millisecond)
	defer flush.Stop()
	streamTick := time.NewTicker(250 * time.Millisecond)
	defer streamTick.Stop()
	stats := time.NewTicker(2 * time.Second)
	defer stats.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-flush.C:
			h.mu.Lock()
			pending := h.pending
			changed := h.clientsChanged
			h.pending = map[string]*pendingTopic{}
			h.clientsChanged = false
			if len(h.clients) == 0 {
				h.mu.Unlock()
				continue
			}
			h.mu.Unlock()
			if len(pending) > 0 {
				list := make([]LiveMessage, 0, len(pending))
				for _, p := range pending {
					list = append(list, toLive(p.msg, p.count)...)
				}
				sort.Slice(list, func(i, j int) bool { return list[i].Topic < list[j].Topic })
				data, _ := json.Marshal(map[string]any{"type": "messages", "data": list})
				h.mu.Lock()
				for c := range h.clients {
					payload := data
					if c.allow != nil { // viewer: only topics its ACL lets it read
						var mine []LiveMessage
						for _, m := range list {
							if c.allow(m.Topic) {
								mine = append(mine, m)
							}
						}
						if len(mine) == 0 {
							continue
						}
						payload, _ = json.Marshal(map[string]any{"type": "messages", "data": mine})
					}
					select {
					case c.send <- payload:
					default: // slow panel connection: skip this update
					}
				}
				h.mu.Unlock()
			}
			if changed {
				data, _ := json.Marshal(map[string]any{"type": "clients_changed"})
				h.mu.Lock()
				h.broadcast(data)
				h.mu.Unlock()
			}
		case <-streamTick.C:
			h.flushStreams()
		case <-stats.C:
			h.mu.Lock()
			n := len(h.clients)
			h.mu.Unlock()
			if n == 0 {
				continue
			}
			data, _ := json.Marshal(map[string]any{"type": "stats", "data": statsFn()})
			h.mu.Lock()
			h.broadcast(data)
			h.mu.Unlock()
		}
	}
}

// serve pumps hub data into one WebSocket until it closes or the session
// expires.
func (h *Hub) serve(ctx context.Context, conn *websocket.Conn, alive func() bool, allow func(string) bool, hello []byte) {
	c := &wsClient{send: make(chan []byte, 16), allow: allow}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, c)
		h.mu.Unlock()
	}()
	ctx = conn.CloseRead(ctx) // the panel never sends data; this handles control frames
	write := func(data []byte) bool {
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return conn.Write(wctx, websocket.MessageText, data) == nil
	}
	if !write(hello) {
		return
	}
	check := time.NewTicker(30 * time.Second)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case data := <-c.send:
			if !write(data) {
				return
			}
		case <-check.C:
			if !alive() {
				conn.Close(websocket.StatusPolicyViolation, "session expired")
				return
			}
		}
	}
}

type StreamMessage struct {
	Topic    string   `json:"topic"`
	Payload  string   `json:"payload"`
	Size     int      `json:"size"`
	Value    *float64 `json:"value"`
	Unit     string   `json:"unit,omitempty"`
	Fields   int      `json:"fields,omitempty"`
	T        int64    `json:"t"`
	QoS      byte     `json:"qos"`
	Retain   bool     `json:"retain"`
	ClientID string   `json:"client_id"`
}

func (h *Hub) flushStreams() {
	type job struct {
		sc      *streamClient
		buf     []*broker.Message
		dropped int
	}
	h.mu.Lock()
	var jobs []job
	for sc := range h.streams {
		if len(sc.buf) == 0 && sc.dropped == 0 {
			continue
		}
		jobs = append(jobs, job{sc: sc, buf: sc.buf, dropped: sc.dropped})
		sc.buf, sc.dropped = nil, 0
	}
	h.mu.Unlock()
	for _, j := range jobs {
		list := make([]StreamMessage, 0, len(j.buf))
		for _, m := range j.buf {
			if j.sc.allow != nil && !j.sc.allow(m.Topic) {
				continue
			}
			res := ingest.Parse(m.Topic, m.Payload)
			sm := StreamMessage{Topic: m.Topic, Payload: storage.PayloadString(truncate(m.Payload, 4096)), Size: len(m.Payload), Unit: res.Unit,
				Fields: len(res.Fields), T: m.Time.UnixMilli(), QoS: m.QoS, Retain: m.Retain, ClientID: m.ClientID}
			if res.HasValue {
				v := res.Value
				sm.Value = &v
			}
			list = append(list, sm)
		}
		data, _ := json.Marshal(map[string]any{"type": "stream", "data": list, "dropped": j.dropped})
		select {
		case j.sc.send <- data:
		default:
		}
	}
}

func (h *Hub) Event(ev storage.Event) {
	data, err := json.Marshal(map[string]any{"type": "event", "data": ev})
	if err != nil {
		return
	}
	h.mu.Lock()
	for c := range h.clients {
		if !EventVisible(c.allow, ev) {
			continue
		}
		select {
		case c.send <- data:
		default:
		}
	}
	h.mu.Unlock()
}

func EventVisible(allow func(string) bool, ev storage.Event) bool {
	if allow == nil {
		return true
	}
	if ev.Kind != "rule_fired" && ev.Kind != "rule_cleared" {
		return false
	}
	var d struct {
		Key string `json:"key"`
	}
	if json.Unmarshal(ev.Data, &d) != nil || d.Key == "" {
		return false
	}
	return allow(d.Key)
}

func (h *Hub) serveStream(ctx context.Context, conn *websocket.Conn, alive func() bool, allow func(string) bool, filter string) {
	sc := &streamClient{send: make(chan []byte, 32), filter: filter, allow: allow}
	h.mu.Lock()
	h.streams[sc] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.streams, sc)
		h.mu.Unlock()
	}()
	ctx = conn.CloseRead(ctx)
	hello, _ := json.Marshal(map[string]any{"type": "stream_ready", "filter": filter})
	write := func(data []byte) bool {
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return conn.Write(wctx, websocket.MessageText, data) == nil
	}
	if !write(hello) {
		return
	}
	check := time.NewTicker(30 * time.Second)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case data := <-sc.send:
			if !write(data) {
				return
			}
		case <-check.C:
			if !alive() {
				conn.Close(websocket.StatusPolicyViolation, "session expired")
				return
			}
		}
	}
}
