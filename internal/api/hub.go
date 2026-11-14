package api

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/InKLaR1TY/mqttmon/internal/broker"
	"github.com/InKLaR1TY/mqttmon/internal/storage"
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
}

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
}

// NewHub creates a hub.
func NewHub() *Hub {
	return &Hub{clients: map[*wsClient]struct{}{}, pending: map[string]*pendingTopic{}}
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
	h.mu.Unlock()
}

// ClientsChanged notes that a client connected or disconnected.
func (h *Hub) ClientsChanged() {
	h.mu.Lock()
	h.clientsChanged = true
	h.mu.Unlock()
}

func toLive(m *broker.Message, count int) LiveMessage {
	v, ok, unit := storage.ExtractValue(m.Payload)
	lm := LiveMessage{Topic: m.Topic, Payload: storage.PayloadString(truncate(m.Payload, 1024)), Unit: unit,
		T: m.Time.UnixMilli(), QoS: m.QoS, Retain: m.Retain, ClientID: m.ClientID, Count: count}
	if ok {
		lm.Value = &v
	}
	return lm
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
					list = append(list, toLive(p.msg, p.count))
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
