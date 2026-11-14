package broker

import (
	"sync"
	"time"

	"github.com/InKLaR1TY/mqttmon/internal/packets"
)

// Session is the server-side state of a client identified by its client ID.
// With CleanSession=0 it outlives the network connection: subscriptions,
// unacknowledged QoS 1 messages and queued QoS 1 messages are kept and
// delivered when the client reconnects (section 3.1.2.4).
type Session struct {
	ID       string
	Username string
	Clean    bool
	Created  time.Time

	mu             sync.Mutex
	client         *Client
	discarded      bool
	disconnectedAt time.Time
	subs           map[string]byte

	inflight map[uint16]*outbound // QoS 1 sent, waiting for PUBACK
	order    []uint16             // inflight packet IDs in send order
	queue    []*outbound          // QoS 1 waiting for a free inflight slot
	nextID   uint16
	qos2In   map[uint16]struct{} // inbound QoS 2 IDs between PUBREC and PUBREL
}

type outbound struct {
	msg    *Message
	retain bool
}

func newSession(id, username string, clean bool) *Session {
	return &Session{ID: id, Username: username, Clean: clean, Created: time.Now(),
		subs: map[string]byte{}, inflight: map[uint16]*outbound{}, qos2In: map[uint16]struct{}{}}
}

func (s *Session) allocIDLocked() uint16 {
	for {
		s.nextID++
		if s.nextID == 0 {
			s.nextID = 1
		}
		if _, used := s.inflight[s.nextID]; !used {
			return s.nextID
		}
	}
}

func encodeOut(o *outbound, id uint16, dup bool) []byte {
	p := packets.Publish{Topic: o.msg.Topic, Payload: o.msg.Payload, QoS: 1, PacketID: id, Retain: o.retain, Dup: dup}
	return p.Encode(make([]byte, 0, p.Size()))
}

// deliver sends a message to the session's client with the given QoS, or
// queues it (QoS 1 only) while the client is offline or its inflight window
// is full.
func (s *Session) deliver(b *Broker, m *Message, qos byte, retain bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.discarded {
		return
	}
	if qos == 0 {
		if s.client == nil {
			return // QoS 0 messages are not stored for offline clients
		}
		var data []byte
		if retain {
			p := packets.Publish{Topic: m.Topic, Payload: m.Payload, Retain: true}
			data = p.Encode(make([]byte, 0, p.Size()))
		} else {
			data = m.encodedQoS0()
		}
		if !s.client.send(data, true) {
			b.stats.dropped.Add(1)
		}
		return
	}
	o := &outbound{msg: m, retain: retain}
	if s.client != nil && len(s.queue) == 0 && len(s.inflight) < b.cfg.MaxInflight {
		s.sendInflightLocked(o)
		return
	}
	if len(s.queue) >= b.cfg.MaxQueued {
		s.queue = s.queue[1:] // drop the oldest queued message
		b.stats.dropped.Add(1)
	}
	s.queue = append(s.queue, o)
}

func (s *Session) sendInflightLocked(o *outbound) {
	id := s.allocIDLocked()
	s.inflight[id] = o
	s.order = append(s.order, id)
	s.client.send(encodeOut(o, id, false), false)
}

// ack handles PUBACK: frees the inflight slot and sends queued messages.
func (s *Session) ack(b *Broker, id uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.inflight[id]; !ok {
		return
	}
	delete(s.inflight, id)
	for i, v := range s.order {
		if v == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	s.drainLocked(b)
}

func (s *Session) drainLocked(b *Broker) {
	for s.client != nil && len(s.queue) > 0 && len(s.inflight) < b.cfg.MaxInflight {
		o := s.queue[0]
		s.queue[0] = nil
		s.queue = s.queue[1:]
		s.sendInflightLocked(o)
	}
}

// resumeLocked re-sends unacknowledged messages with DUP=1 and then queued
// ones, after a client reconnected to a persistent session (section 4.4).
func (s *Session) resumeLocked(b *Broker) {
	for _, id := range s.order {
		s.client.send(encodeOut(s.inflight[id], id, true), false)
	}
	s.drainLocked(b)
}
