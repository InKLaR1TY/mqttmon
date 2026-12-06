// Package broker implements an MQTT 3.1.1 broker: sessions, subscriptions
// with wildcards, QoS 0 and 1 delivery (QoS 2 is accepted from publishers and
// downgraded), retained messages, Last Will and $SYS statistics.
package broker

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/InKLaR1TY/mqttmon/internal/auth"
	"github.com/InKLaR1TY/mqttmon/internal/packets"
	"github.com/InKLaR1TY/mqttmon/internal/topics"
)

// Version of the broker, reported in $SYS and the API.
var Version = "1.0.0"

// MaxQoS is the highest QoS the broker grants to subscribers.
const MaxQoS byte = 1

// Config holds broker limits.
type Config struct {
	MaxConnections int           // concurrent connections; further CONNECTs get CONNACK 0x03
	MaxPacketSize  int           // bytes, whole packet
	MaxInflight    int           // unacknowledged QoS 1 messages per client
	MaxQueued      int           // QoS 1 messages queued per session (offline or inflight full)
	ConnectTimeout time.Duration // time to send CONNECT after TCP connect
	SessionExpiry  time.Duration // offline persistent sessions are removed after this; 0 = never
	RateLimit      float64       // PUBLISH packets per second per client; 0 = unlimited
	RateBurst      int
	MaxClientIDLen int
	SysInterval    time.Duration // $SYS publish period; 0 disables
	WriteTimeout   time.Duration
	OutboundBuffer int // packets buffered per connection
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		MaxConnections: 10000,
		MaxPacketSize:  256 * 1024,
		MaxInflight:    32,
		MaxQueued:      1000,
		ConnectTimeout: 10 * time.Second,
		SessionExpiry:  7 * 24 * time.Hour,
		RateBurst:      100,
		MaxClientIDLen: 128,
		SysInterval:    10 * time.Second,
		WriteTimeout:   30 * time.Second,
		OutboundBuffer: 512,
	}
}

// Message is an application message routed by the broker.
type Message struct {
	Topic    string
	Payload  []byte
	QoS      byte
	Retain   bool
	ClientID string
	Username string
	Time     time.Time

	once sync.Once
	qos0 []byte // cached encoding for QoS 0 deliveries without retain flag
}

func (m *Message) encodedQoS0() []byte {
	m.once.Do(func() {
		p := packets.Publish{Topic: m.Topic, Payload: m.Payload}
		m.qos0 = p.Encode(make([]byte, 0, p.Size()))
	})
	return m.qos0
}

// Hooks let other modules observe broker activity. Callbacks must not block.
type Hooks struct {
	// OnPublish is called for every accepted application message (not $SYS).
	OnPublish func(m *Message)
	// OnRetain is called when a retained message is set (m != nil) or cleared.
	OnRetain func(topic string, m *Message)
	// OnClient is called when a client connects or disconnects.
	OnClient      func(clientID string, connected bool)
	OnClientEvent func(ev ClientEvent)
}

type ClientEvent struct {
	ClientID  string
	Username  string
	Anonymous bool
	Remote    string
	Connected bool
	Graceful  bool
	Reason    string
	WillTopic string
}

// Authorizer is the subset of auth.Authenticator the broker needs.
type Authorizer interface {
	AuthenticateMQTT(c *packets.Connect, ip string) (*auth.Identity, byte)
	CanPublish(id *auth.Identity, topic string) bool
	CanSubscribe(id *auth.Identity, filter string) bool
}

// Broker routes messages between clients.
type Broker struct {
	cfg   Config
	auth  Authorizer
	hooks Hooks
	log   *slog.Logger

	mu       sync.RWMutex
	sessions map[string]*Session

	subs *topics.Trie

	retMu    sync.RWMutex
	retained map[string]*Message

	lnMu      sync.Mutex
	listeners []net.Listener
	closed    atomic.Bool
	quit      chan struct{}
	wg        sync.WaitGroup
	clientsWG sync.WaitGroup // connection goroutines

	started time.Time
	stats   counters
	rates   rateTracker
}

type counters struct {
	connected        atomic.Int64
	peakConnected    atomic.Int64
	connectionsTotal atomic.Uint64
	msgsReceived     atomic.Uint64
	msgsSent         atomic.Uint64
	bytesReceived    atomic.Uint64
	bytesSent        atomic.Uint64
	dropped          atomic.Uint64
	authFailures     atomic.Uint64
	aclDenied        atomic.Uint64
	protocolErrors   atomic.Uint64
}

// New creates a broker.
func New(cfg Config, a Authorizer, hooks Hooks, log *slog.Logger) *Broker {
	def := DefaultConfig()
	if cfg.MaxPacketSize <= 0 {
		cfg.MaxPacketSize = def.MaxPacketSize
	}
	if cfg.MaxInflight <= 0 {
		cfg.MaxInflight = def.MaxInflight
	}
	if cfg.MaxQueued <= 0 {
		cfg.MaxQueued = def.MaxQueued
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = def.ConnectTimeout
	}
	if cfg.MaxClientIDLen <= 0 {
		cfg.MaxClientIDLen = def.MaxClientIDLen
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = def.WriteTimeout
	}
	// Keep room above the QoS 1 reserve (MaxInflight + 64) for QoS 0 traffic.
	if min := cfg.MaxInflight + 256; cfg.OutboundBuffer < min {
		cfg.OutboundBuffer = min
	}
	if cfg.RateBurst <= 0 {
		cfg.RateBurst = def.RateBurst
	}
	if log == nil {
		log = slog.Default()
	}
	b := &Broker{cfg: cfg, auth: a, hooks: hooks, log: log,
		sessions: map[string]*Session{}, subs: topics.NewTrie(), retained: map[string]*Message{},
		quit: make(chan struct{}), started: time.Now()}
	b.wg.Add(1)
	go b.housekeeping()
	return b
}

// Config returns the effective configuration.
func (b *Broker) Config() Config { return b.cfg }

// LoadRetained restores retained messages (e.g. from storage at start-up).
func (b *Broker) LoadRetained(msgs []*Message) {
	b.retMu.Lock()
	defer b.retMu.Unlock()
	for _, m := range msgs {
		m.Retain = true
		b.retained[m.Topic] = m
	}
}

// Serve accepts connections on ln until Close is called.
func (b *Broker) Serve(ln net.Listener) error {
	b.lnMu.Lock()
	if b.closed.Load() {
		b.lnMu.Unlock()
		ln.Close()
		return errors.New("broker closed")
	}
	b.listeners = append(b.listeners, ln)
	b.lnMu.Unlock()
	var delay time.Duration
	for {
		conn, err := ln.Accept()
		if err != nil {
			if b.closed.Load() {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() || isTemporary(err) {
				if delay == 0 {
					delay = 5 * time.Millisecond
				} else if delay *= 2; delay > time.Second {
					delay = time.Second
				}
				b.log.Warn("accept error, retrying", "err", err, "delay", delay)
				time.Sleep(delay)
				continue
			}
			return err
		}
		delay = 0
		c := newClient(b, conn)
		b.clientsWG.Add(1)
		go func() {
			defer b.clientsWG.Done()
			c.run()
		}()
	}
}

func isTemporary(err error) bool {
	type temporary interface{ Temporary() bool }
	var t temporary
	return errors.As(err, &t) && t.Temporary()
}

// Close stops listeners and disconnects every client.
func (b *Broker) Close() {
	if b.closed.Swap(true) {
		return
	}
	close(b.quit)
	b.lnMu.Lock()
	for _, ln := range b.listeners {
		ln.Close()
	}
	b.lnMu.Unlock()
	b.mu.RLock()
	var clients []*Client
	for _, s := range b.sessions {
		s.mu.Lock()
		if s.client != nil {
			clients = append(clients, s.client)
		}
		s.mu.Unlock()
	}
	b.mu.RUnlock()
	for _, c := range clients {
		c.close("broker shutdown")
	}
	// Wait (bounded) for connection goroutines, so that Last Will messages
	// published during shutdown reach the hooks before storage closes.
	done := make(chan struct{})
	go func() { b.clientsWG.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		b.log.Warn("shutdown: some connections did not finish in time")
	}
	b.wg.Wait()
}

func newClientID() string {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	return "auto-" + hex.EncodeToString(buf)
}

// ---------------------------------------------------------------- sessions

// attach binds a connected client to its session (creating, resuming or
// taking over). connack is queued before the client becomes visible to
// routing, so no PUBLISH can overtake it.
func (b *Broker) attach(c *Client, cleanStart bool) (present bool, code byte, oldWill *Message) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sessions[c.clientID]
	if s != nil {
		if s.Username != c.identity.Username {
			// Different account claims the same client ID: refuse instead of
			// letting it hijack someone else's session.
			return false, packets.ConnRefusedIdentifier, nil
		}
		s.mu.Lock()
		old := s.client
		discard := cleanStart || s.Clean
		if discard {
			s.client = nil
			s.discarded = true
		}
		s.mu.Unlock()
		if old != nil {
			oldWill = old.takeWill()
			old.takenOver.Store(true)
			old.close("session taken over by new connection")
		}
		if discard {
			b.removeSessionLocked(s)
			s = nil
		}
	}
	present = s != nil
	if s == nil {
		s = newSession(c.clientID, c.identity.Username, cleanStart)
		b.sessions[c.clientID] = s
	}
	s.mu.Lock()
	if present {
		b.revalidateLocked(s, c)
	}
	s.Clean = cleanStart
	c.session = s
	c.send((&packets.Connack{SessionPresent: present, ReturnCode: packets.ConnAccepted}).Encode(nil), false)
	s.client = c
	s.disconnectedAt = time.Time{}
	s.resumeLocked(b)
	s.mu.Unlock()
	return present, packets.ConnAccepted, oldWill
}

// ownerMismatch reports whether clientID belongs to a session of another user.
func (b *Broker) ownerMismatch(clientID, username string) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	s := b.sessions[clientID]
	return s != nil && s.Username != username
}

// revalidateLocked re-checks a resumed persistent session against the
// client's current rights: the account's ACL may have been narrowed (or the
// account re-created) while the session was stored. Subscriptions and queued
// messages that are no longer allowed are dropped. s.mu held.
func (b *Broker) revalidateLocked(s *Session, c *Client) {
	for f := range s.subs {
		if !b.auth.CanSubscribe(c.identity, f) {
			delete(s.subs, f)
			b.subs.Remove(f, s.ID)
			b.log.Info("subscription dropped after ACL change", "client_id", s.ID, "filter", f)
		}
	}
	keep := s.queue[:0]
	for _, o := range s.queue {
		if b.auth.CanSubscribe(c.identity, o.msg.Topic) {
			keep = append(keep, o)
		}
	}
	clear(s.queue[len(keep):])
	s.queue = keep
	order := s.order[:0]
	for _, id := range s.order {
		if b.auth.CanSubscribe(c.identity, s.inflight[id].msg.Topic) {
			order = append(order, id)
		} else {
			delete(s.inflight, id)
		}
	}
	s.order = order
}

// detach unbinds a client from its session at disconnect.
func (b *Broker) detach(c *Client) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := c.session
	if s == nil {
		return
	}
	s.mu.Lock()
	mine := s.client == c
	if mine {
		s.client = nil
		s.disconnectedAt = time.Now()
	}
	clean := s.Clean
	s.mu.Unlock()
	if mine && clean && b.sessions[s.ID] == s {
		b.removeSessionLocked(s)
	}
}

// removeSessionLocked deletes a session and its subscriptions. b.mu held.
func (b *Broker) removeSessionLocked(s *Session) {
	if b.sessions[s.ID] != s {
		return
	}
	s.mu.Lock()
	s.discarded = true
	for f := range s.subs {
		b.subs.Remove(f, s.ID)
	}
	s.mu.Unlock()
	delete(b.sessions, s.ID)
}

// Disconnect closes the connection of a client (admin action). The Last Will
// is published, as for any non-graceful disconnect.
func (b *Broker) Disconnect(clientID string) bool {
	b.mu.RLock()
	s := b.sessions[clientID]
	b.mu.RUnlock()
	if s == nil {
		return false
	}
	s.mu.Lock()
	c := s.client
	s.mu.Unlock()
	if c == nil {
		return false
	}
	c.close("disconnected by administrator")
	return true
}

// DisconnectUser closes every connection authenticated as username (after
// the account was changed or deleted). It returns the number of connections.
func (b *Broker) DisconnectUser(username string) int {
	b.mu.RLock()
	var clients []*Client
	for _, s := range b.sessions {
		s.mu.Lock()
		if s.client != nil && s.Username == username {
			clients = append(clients, s.client)
		}
		s.mu.Unlock()
	}
	b.mu.RUnlock()
	for _, c := range clients {
		c.close("account changed by administrator")
	}
	return len(clients)
}

// DeleteSession removes an offline persistent session.
func (b *Broker) DeleteSession(clientID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sessions[clientID]
	if s == nil {
		return false
	}
	s.mu.Lock()
	online := s.client != nil
	s.mu.Unlock()
	if online {
		return false
	}
	b.removeSessionLocked(s)
	return true
}

// ---------------------------------------------------------------- routing

func (b *Broker) subscribe(s *Session, filter string, qos byte) {
	// The trie is updated under s.mu (the trie lock is a leaf lock), so a
	// concurrent takeover that discards this session cannot leave a "ghost"
	// trie entry behind that it did not see in s.subs.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.discarded {
		return
	}
	s.subs[filter] = qos
	b.subs.Add(filter, s.ID, qos)
}

func (b *Broker) unsubscribe(s *Session, filter string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.subs[filter]; ok {
		delete(s.subs, filter)
		b.subs.Remove(filter, s.ID)
	}
}

// publish routes a message to subscribers and handles retain.
func (b *Broker) publish(m *Message) {
	if m.Retain {
		b.setRetained(m)
	}
	if b.hooks.OnPublish != nil && (m.Topic == "" || m.Topic[0] != '$') {
		b.hooks.OnPublish(m)
	}
	b.route(m)
}

func (b *Broker) route(m *Message) {
	matches := b.subs.Match(m.Topic)
	if len(matches) == 0 {
		return
	}
	type target struct {
		s   *Session
		qos byte
	}
	targets := make([]target, 0, len(matches))
	b.mu.RLock()
	for id, q := range matches {
		if s := b.sessions[id]; s != nil {
			targets = append(targets, target{s, q})
		}
	}
	b.mu.RUnlock()
	for _, t := range targets {
		q := t.qos
		if m.QoS < q {
			q = m.QoS
		}
		t.s.deliver(b, m, q, false)
	}
}

// setRetained updates the retained store. OnRetain is called while retMu is
// held so the persisted order matches the in-memory order when two clients
// update the same topic concurrently (the hook must be non-blocking).
func (b *Broker) setRetained(m *Message) {
	b.retMu.Lock()
	defer b.retMu.Unlock()
	if len(m.Payload) == 0 {
		_, existed := b.retained[m.Topic]
		delete(b.retained, m.Topic)
		if existed && b.hooks.OnRetain != nil && m.Topic[0] != '$' {
			b.hooks.OnRetain(m.Topic, nil)
		}
		return
	}
	b.retained[m.Topic] = m
	if b.hooks.OnRetain != nil && m.Topic[0] != '$' {
		b.hooks.OnRetain(m.Topic, m)
	}
}

// ClearRetained removes a retained message (admin action).
func (b *Broker) ClearRetained(topic string) bool {
	b.retMu.Lock()
	defer b.retMu.Unlock()
	_, ok := b.retained[topic]
	delete(b.retained, topic)
	if ok && b.hooks.OnRetain != nil && topic != "" && topic[0] != '$' {
		b.hooks.OnRetain(topic, nil)
	}
	return ok
}

func (b *Broker) retainedFor(filter string) []*Message {
	b.retMu.RLock()
	defer b.retMu.RUnlock()
	var out []*Message
	for t, m := range b.retained {
		if topics.Match(filter, t) {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Topic < out[j].Topic })
	return out
}

// RetainedTopics returns the set of topics that currently hold a retained message.
func (b *Broker) RetainedTopics() map[string]bool {
	b.retMu.RLock()
	defer b.retMu.RUnlock()
	out := make(map[string]bool, len(b.retained))
	for t := range b.retained {
		if t[0] != '$' {
			out[t] = true
		}
	}
	return out
}

// Publish injects a message from the server side (admin panel). It is routed
// like a client message and passes through the same hooks.
func (b *Broker) Publish(topic string, payload []byte, qos byte, retain bool, username string) error {
	if !topics.ValidName(topic) {
		return errors.New("invalid topic name")
	}
	if topic[0] == '$' {
		return errors.New("topics starting with $ are reserved")
	}
	if qos > 2 {
		return errors.New("qos must be 0, 1 or 2")
	}
	b.stats.msgsReceived.Add(1)
	b.publish(&Message{Topic: topic, Payload: payload, QoS: qos, Retain: retain,
		ClientID: "$panel", Username: username, Time: time.Now()})
	return nil
}

// ---------------------------------------------------------------- $SYS and housekeeping

type rateTracker struct {
	mu          sync.Mutex
	lastIn      uint64
	lastOut     uint64
	ringIn      [5]float64
	ringOut     [5]float64
	pos, filled int
}

func (b *Broker) housekeeping() {
	defer b.wg.Done()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var n int
	for {
		select {
		case <-b.quit:
			return
		case <-tick.C:
		}
		n++
		b.updateRates()
		if b.cfg.SysInterval > 0 && n%int(max(1, b.cfg.SysInterval/time.Second)) == 0 {
			b.publishSys()
		}
		if n%60 == 0 {
			b.expireSessions()
		}
	}
}

func (b *Broker) updateRates() {
	in, out := b.stats.msgsReceived.Load(), b.stats.msgsSent.Load()
	r := &b.rates
	r.mu.Lock()
	r.ringIn[r.pos] = float64(in - r.lastIn)
	r.ringOut[r.pos] = float64(out - r.lastOut)
	r.lastIn, r.lastOut = in, out
	r.pos = (r.pos + 1) % len(r.ringIn)
	if r.filled < len(r.ringIn) {
		r.filled++
	}
	r.mu.Unlock()
}

func (b *Broker) currentRates() (in, out float64) {
	r := &b.rates
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.filled == 0 {
		return 0, 0
	}
	for i := 0; i < r.filled; i++ {
		in += r.ringIn[i]
		out += r.ringOut[i]
	}
	return in / float64(r.filled), out / float64(r.filled)
}

func (b *Broker) expireSessions() {
	if b.cfg.SessionExpiry <= 0 {
		return
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.sessions {
		s.mu.Lock()
		expired := s.client == nil && !s.disconnectedAt.IsZero() && now.Sub(s.disconnectedAt) > b.cfg.SessionExpiry
		s.mu.Unlock()
		if expired {
			b.log.Info("persistent session expired", "client_id", s.ID)
			b.removeSessionLocked(s)
		}
	}
}

func (b *Broker) publishSys() {
	st := b.Stats()
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
	u := func(v uint64) string { return strconv.FormatUint(v, 10) }
	values := map[string]string{
		"$SYS/broker/version":                     "mqttmon " + Version,
		"$SYS/broker/uptime":                      strconv.FormatInt(st.UptimeSeconds, 10) + " seconds",
		"$SYS/broker/clients/connected":           strconv.Itoa(st.ClientsConnected),
		"$SYS/broker/clients/total":               strconv.Itoa(st.SessionsTotal),
		"$SYS/broker/clients/maximum":             strconv.Itoa(st.ClientsPeak),
		"$SYS/broker/messages/received":           u(st.MessagesReceived),
		"$SYS/broker/messages/sent":               u(st.MessagesSent),
		"$SYS/broker/messages/dropped":            u(st.MessagesDropped),
		"$SYS/broker/load/messages/received/1sec": f(st.RateIn),
		"$SYS/broker/load/messages/sent/1sec":     f(st.RateOut),
		"$SYS/broker/bytes/received":              u(st.BytesReceived),
		"$SYS/broker/bytes/sent":                  u(st.BytesSent),
		"$SYS/broker/subscriptions/count":         strconv.Itoa(st.Subscriptions),
		"$SYS/broker/retained messages/count":     strconv.Itoa(st.Retained),
		"$SYS/broker/heap/current":                u(st.HeapAlloc),
	}
	now := time.Now()
	for t, v := range values {
		b.publish(&Message{Topic: t, Payload: []byte(v), Retain: true, ClientID: "$broker", Time: now})
	}
}

// Stats is a snapshot of broker counters.
type Stats struct {
	Version          string    `json:"version"`
	StartedAt        time.Time `json:"started_at"`
	UptimeSeconds    int64     `json:"uptime_seconds"`
	ClientsConnected int       `json:"clients_connected"`
	ClientsPeak      int       `json:"clients_peak"`
	SessionsTotal    int       `json:"sessions_total"`
	ConnectionsTotal uint64    `json:"connections_total"`
	Subscriptions    int       `json:"subscriptions"`
	Retained         int       `json:"retained"`
	MessagesReceived uint64    `json:"messages_received"`
	MessagesSent     uint64    `json:"messages_sent"`
	MessagesDropped  uint64    `json:"messages_dropped"`
	BytesReceived    uint64    `json:"bytes_received"`
	BytesSent        uint64    `json:"bytes_sent"`
	AuthFailures     uint64    `json:"auth_failures"`
	ACLDenied        uint64    `json:"acl_denied"`
	ProtocolErrors   uint64    `json:"protocol_errors"`
	RateIn           float64   `json:"rate_in"`
	RateOut          float64   `json:"rate_out"`
	HeapAlloc        uint64    `json:"heap_alloc"`
	MemSys           uint64    `json:"mem_sys"`
	Goroutines       int       `json:"goroutines"`
	MaxConnections   int       `json:"max_connections"`
}

// Stats returns current statistics.
func (b *Broker) Stats() Stats {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	b.mu.RLock()
	sessions := len(b.sessions)
	b.mu.RUnlock()
	b.retMu.RLock()
	retained := 0
	for t := range b.retained {
		if t[0] != '$' {
			retained++
		}
	}
	b.retMu.RUnlock()
	in, out := b.currentRates()
	return Stats{
		Version:          Version,
		StartedAt:        b.started.UTC(),
		UptimeSeconds:    int64(time.Since(b.started).Seconds()),
		ClientsConnected: int(b.stats.connected.Load()),
		ClientsPeak:      int(b.stats.peakConnected.Load()),
		SessionsTotal:    sessions,
		ConnectionsTotal: b.stats.connectionsTotal.Load(),
		Subscriptions:    b.subs.Count(),
		Retained:         retained,
		MessagesReceived: b.stats.msgsReceived.Load(),
		MessagesSent:     b.stats.msgsSent.Load(),
		MessagesDropped:  b.stats.dropped.Load(),
		BytesReceived:    b.stats.bytesReceived.Load(),
		BytesSent:        b.stats.bytesSent.Load(),
		AuthFailures:     b.stats.authFailures.Load(),
		ACLDenied:        b.stats.aclDenied.Load(),
		ProtocolErrors:   b.stats.protocolErrors.Load(),
		RateIn:           in,
		RateOut:          out,
		HeapAlloc:        ms.HeapAlloc,
		MemSys:           ms.Sys,
		Goroutines:       runtime.NumGoroutine(),
		MaxConnections:   b.cfg.MaxConnections,
	}
}

// SubscriptionInfo describes one subscription of a client.
type SubscriptionInfo struct {
	Filter string `json:"filter"`
	QoS    byte   `json:"qos"`
}

// ClientInfo describes a session and its connection, if any.
type ClientInfo struct {
	ClientID       string             `json:"client_id"`
	Username       string             `json:"username"`
	Connected      bool               `json:"connected"`
	RemoteAddr     string             `json:"remote_addr,omitempty"`
	Protocol       string             `json:"protocol,omitempty"`
	TLS            bool               `json:"tls"`
	KeepAlive      uint16             `json:"keep_alive"`
	CleanSession   bool               `json:"clean_session"`
	ConnectedAt    *time.Time         `json:"connected_at,omitempty"`
	DisconnectedAt *time.Time         `json:"disconnected_at,omitempty"`
	Subscriptions  []SubscriptionInfo `json:"subscriptions"`
	Inflight       int                `json:"inflight"`
	Queued         int                `json:"queued"`
	MessagesIn     uint64             `json:"messages_in"`
	MessagesOut    uint64             `json:"messages_out"`
	HasWill        bool               `json:"has_will"`
}

// Clients lists all sessions, connected first.
func (b *Broker) Clients() []ClientInfo {
	b.mu.RLock()
	list := make([]*Session, 0, len(b.sessions))
	for _, s := range b.sessions {
		list = append(list, s)
	}
	b.mu.RUnlock()
	out := make([]ClientInfo, 0, len(list))
	for _, s := range list {
		s.mu.Lock()
		ci := ClientInfo{ClientID: s.ID, Username: s.Username, CleanSession: s.Clean,
			Inflight: len(s.inflight), Queued: len(s.queue), Subscriptions: make([]SubscriptionInfo, 0, len(s.subs))}
		for f, q := range s.subs {
			ci.Subscriptions = append(ci.Subscriptions, SubscriptionInfo{f, q})
		}
		if c := s.client; c != nil {
			ci.Connected = true
			ci.RemoteAddr = c.remoteAddr
			ci.Protocol = c.protocol
			ci.TLS = c.tls
			ci.KeepAlive = c.keepAlive
			t := c.connectedAt.UTC()
			ci.ConnectedAt = &t
			ci.MessagesIn = c.msgsIn.Load()
			ci.MessagesOut = c.msgsOut.Load()
			ci.HasWill = c.hasWill.Load()
		} else if !s.disconnectedAt.IsZero() {
			t := s.disconnectedAt.UTC()
			ci.DisconnectedAt = &t
		}
		s.mu.Unlock()
		sort.Slice(ci.Subscriptions, func(i, j int) bool { return ci.Subscriptions[i].Filter < ci.Subscriptions[j].Filter })
		out = append(out, ci)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Connected != out[j].Connected {
			return out[i].Connected
		}
		return out[i].ClientID < out[j].ClientID
	})
	return out
}
