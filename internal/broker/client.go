package broker

import (
	"bufio"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/InKLaR1TY/mqttmon/internal/auth"
	"github.com/InKLaR1TY/mqttmon/internal/packets"
	"github.com/InKLaR1TY/mqttmon/internal/topics"
)

// Client is one network connection.
type Client struct {
	b    *Broker
	conn net.Conn
	r    *bufio.Reader
	done chan struct{}

	// Outbound queue: encoded packets waiting for the writer goroutine. A
	// growable slice (not a pre-sized channel) costs nothing on idle
	// connections, which matters with thousands of mostly idle sensors.
	qmu   sync.Mutex
	out   [][]byte
	spare [][]byte
	wake  chan struct{}

	closeOnce sync.Once
	reasonMu  sync.Mutex
	reason    string

	remoteAddr string
	ip         string
	tls        bool

	// Set during CONNECT, read-only afterwards.
	clientID    string
	identity    *auth.Identity
	protocol    string
	keepAlive   uint16
	connectedAt time.Time
	willMu      sync.Mutex
	will        *Message
	session     *Session

	graceful  bool // DISCONNECT received
	takenOver atomic.Bool
	hasWill   atomic.Bool // mirrors will != nil for readers on other goroutines

	msgsIn  atomic.Uint64
	msgsOut atomic.Uint64

	tokens   float64
	lastFill time.Time
}

func newClient(b *Broker, conn net.Conn) *Client {
	c := &Client{b: b, conn: conn, done: make(chan struct{}), wake: make(chan struct{}, 1), remoteAddr: conn.RemoteAddr().String()}
	c.ip = c.remoteAddr
	if host, _, err := net.SplitHostPort(c.remoteAddr); err == nil {
		c.ip = host
	}
	_, c.tls = conn.(*tls.Conn)
	c.r = bufio.NewReaderSize(&countingReader{conn, &b.stats.bytesReceived}, 2048)
	return c
}

type countingReader struct {
	r io.Reader
	n *atomic.Uint64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(uint64(n))
	return n, err
}

// setReason records why the connection ends; the first reason wins.
func (c *Client) setReason(r string) {
	c.reasonMu.Lock()
	if c.reason == "" {
		c.reason = r
	}
	c.reasonMu.Unlock()
}

func (c *Client) getReason() string {
	c.reasonMu.Lock()
	defer c.reasonMu.Unlock()
	return c.reason
}

// close terminates the connection; safe to call many times.
func (c *Client) takeWill() *Message {
	c.willMu.Lock()
	w := c.will
	c.will = nil
	c.willMu.Unlock()
	c.hasWill.Store(false)
	return w
}

func (c *Client) close(reason string) {
	c.setReason(reason)
	c.closeOnce.Do(func() {
		close(c.done)
		// For TLS close the underlying socket directly: tls.Conn.Close would
		// try to send close_notify and could block for seconds on a stuck
		// peer, and close is sometimes called with broker locks held.
		if tc, ok := c.conn.(*tls.Conn); ok {
			tc.NetConn().Close()
		} else {
			c.conn.Close()
		}
	})
}

// send queues an encoded packet for the writer. droppable packets (QoS 0)
// are dropped when the queue is nearly full, keeping room for QoS 1
// messages and acknowledgements (at most MaxInflight + a few control
// packets); if even that room is exhausted the client cannot keep up and is
// disconnected.
func (c *Client) send(data []byte, droppable bool) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	limit := c.b.cfg.OutboundBuffer
	c.qmu.Lock()
	n := len(c.out)
	if droppable && n >= limit-c.b.cfg.MaxInflight-64 {
		c.qmu.Unlock()
		return false
	}
	if n >= limit {
		c.qmu.Unlock()
		c.close("outbound buffer overflow (slow consumer)")
		return false
	}
	c.out = append(c.out, data)
	c.qmu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default: // writer already signalled
	}
	return true
}

// writer sends queued packets in batches: one writev system call per batch
// on plain TCP, one TLS write of the concatenated batch on TLS.
func (c *Client) writer(wg *sync.WaitGroup) {
	defer wg.Done()
	for {
		select {
		case <-c.done:
			return
		case <-c.wake:
		}
		c.qmu.Lock()
		batch := c.out
		c.out = c.spare[:0]
		c.spare = nil
		c.qmu.Unlock()
		if len(batch) == 0 {
			continue
		}
		total := 0
		for _, data := range batch {
			if data[0]>>4 == packets.PUBLISH {
				c.msgsOut.Add(1)
				c.b.stats.msgsSent.Add(1)
			}
			total += len(data)
		}
		c.b.stats.bytesSent.Add(uint64(total))
		_ = c.conn.SetWriteDeadline(time.Now().Add(c.b.cfg.WriteTimeout))
		var err error
		if c.tls || len(batch) == 1 {
			buf := batch[0]
			if len(batch) > 1 {
				buf = make([]byte, 0, total)
				for _, data := range batch {
					buf = append(buf, data...)
				}
			}
			_, err = c.conn.Write(buf)
		} else {
			bufs := net.Buffers(batch)
			_, err = bufs.WriteTo(c.conn)
		}
		clear(batch)          // release references to sent packets
		if cap(batch) <= 64 { // keep a small buffer for reuse, let big ones go
			c.qmu.Lock()
			c.spare = batch[:0]
			c.qmu.Unlock()
		}
		if err != nil {
			c.close("write error")
			return
		}
	}
}

// writeDirect writes a packet synchronously; used before the writer runs.
func (c *Client) writeDirect(p packets.Packet) {
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _ = c.conn.Write(p.Encode(nil))
}

func (c *Client) run() {
	b := c.b
	n := b.stats.connected.Add(1)
	for {
		peak := b.stats.peakConnected.Load()
		if n <= peak || b.stats.peakConnected.CompareAndSwap(peak, n) {
			break
		}
	}
	b.stats.connectionsTotal.Add(1)
	defer b.stats.connected.Add(-1)
	defer c.close("connection finished")
	// Hard cap: well above the limit, sockets are dropped before reading
	// anything (below it, over-limit clients get a polite CONNACK 0x03).
	if b.cfg.MaxConnections > 0 && int(n) > b.cfg.MaxConnections+b.cfg.MaxConnections/10+10 {
		return
	}

	connect, ok := c.handshake()
	if !ok {
		return
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go c.writer(&wg)

	present, code, oldWill := b.attach(c, connect.CleanSession)
	if code != packets.ConnAccepted {
		// Lost a race with another account taking the same client ID after
		// the check in handshake; just drop the connection.
		c.close("client id in use by another user")
		wg.Wait()
		return
	}
	if oldWill != nil {
		b.log.Info("publishing last will of replaced connection", "client_id", c.clientID, "topic", oldWill.Topic)
		oldWill.Time = time.Now()
		b.stats.msgsReceived.Add(1)
		b.publish(oldWill)
	}
	b.log.Info("client connected", "client_id", c.clientID, "user", c.identity.Username,
		"remote", c.remoteAddr, "clean", connect.CleanSession, "session_present", present, "keepalive", c.keepAlive)
	if b.hooks.OnClient != nil {
		b.hooks.OnClient(c.clientID, true)
	}
	if b.hooks.OnClientEvent != nil {
		b.hooks.OnClientEvent(ClientEvent{ClientID: c.clientID, Username: c.identity.Username, Anonymous: c.identity.Anonymous, Remote: c.remoteAddr, Connected: true})
	}

	err := c.readLoop()
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
		c.setReason(err.Error())
	}
	if c.graceful {
		c.setReason("client sent DISCONNECT")
	}
	c.close("connection closed by peer")
	wg.Wait()
	b.detach(c)
	reason := c.getReason()
	willTopic := ""
	if w := c.takeWill(); w != nil && !c.graceful {
		b.log.Info("publishing last will", "client_id", c.clientID, "topic", w.Topic)
		w.Time = time.Now()
		b.stats.msgsReceived.Add(1)
		willTopic = w.Topic
		b.publish(w)
	}
	b.log.Info("client disconnected", "client_id", c.clientID, "graceful", c.graceful, "reason", reason)
	if b.hooks.OnClient != nil {
		b.hooks.OnClient(c.clientID, false)
	}
	if b.hooks.OnClientEvent != nil {
		b.hooks.OnClientEvent(ClientEvent{ClientID: c.clientID, Username: c.identity.Username, Anonymous: c.identity.Anonymous, Remote: c.remoteAddr,
			Graceful: c.graceful, Reason: reason, WillTopic: willTopic})
	}
}

// handshake reads and validates CONNECT, authenticates the client and
// answers refusals. It returns the CONNECT packet when the client may proceed.
func (c *Client) handshake() (*packets.Connect, bool) {
	b := c.b
	_ = c.conn.SetReadDeadline(time.Now().Add(b.cfg.ConnectTimeout))
	// The first packet must be CONNECT; check its type byte before reading
	// (and allocating) anything else, and cap its size: a CONNECT with will
	// message and credentials never needs more than 64 KiB here.
	if first, err := c.r.Peek(1); err != nil || first[0] != packets.CONNECT<<4 {
		if err == nil {
			b.stats.protocolErrors.Add(1)
		}
		return nil, false
	}
	connectLimit := b.cfg.MaxPacketSize
	if connectLimit > 64*1024 {
		connectLimit = 64 * 1024
	}
	pkt, err := packets.ReadPacket(c.r, connectLimit)
	if errors.Is(err, packets.ErrProtocolVersion) {
		c.writeDirect(&packets.Connack{ReturnCode: packets.ConnRefusedProtocolVersion})
		b.log.Info("connection refused: unsupported protocol version", "remote", c.remoteAddr)
		return nil, false
	}
	if err != nil {
		if !errors.Is(err, io.EOF) {
			b.stats.protocolErrors.Add(1)
			b.log.Debug("bad first packet", "remote", c.remoteAddr, "err", err)
		}
		return nil, false
	}
	connect, ok := pkt.(*packets.Connect)
	if !ok {
		b.stats.protocolErrors.Add(1)
		b.log.Debug("first packet is not CONNECT", "remote", c.remoteAddr, "type", packets.TypeName(pkt.Type()))
		return nil, false
	}
	if connect.WillFlag && !topics.ValidName(connect.WillTopic) {
		b.stats.protocolErrors.Add(1)
		return nil, false
	}
	refuse := func(code byte, msg string) (*packets.Connect, bool) {
		c.writeDirect(&packets.Connack{ReturnCode: code})
		b.log.Info("connection refused: "+msg, "client_id", connect.ClientID, "user", connect.Username, "remote", c.remoteAddr)
		return nil, false
	}
	if b.cfg.MaxConnections > 0 && int(b.stats.connected.Load()) > b.cfg.MaxConnections {
		return refuse(packets.ConnRefusedUnavailable, "connection limit reached")
	}
	if len(connect.ClientID) > b.cfg.MaxClientIDLen {
		return refuse(packets.ConnRefusedIdentifier, "client id too long")
	}
	if connect.ClientID == "" {
		if !connect.CleanSession {
			return refuse(packets.ConnRefusedIdentifier, "empty client id requires clean session")
		}
		connect.ClientID = newClientID()
	}
	id, code := b.auth.AuthenticateMQTT(connect, c.ip)
	if code != packets.ConnAccepted {
		b.stats.authFailures.Add(1)
		if code == packets.ConnRefusedBadCredentials {
			return refuse(code, "bad username or password")
		}
		return refuse(code, "not authorized or temporarily blocked after repeated failed logins")
	}
	if b.ownerMismatch(connect.ClientID, id.Username) {
		return refuse(packets.ConnRefusedIdentifier, "client id in use by another user")
	}
	if connect.WillFlag && !b.auth.CanPublish(id, connect.WillTopic) {
		b.stats.aclDenied.Add(1)
		return refuse(packets.ConnRefusedNotAuthorized, "will topic not permitted")
	}
	c.clientID = connect.ClientID
	c.identity = id
	c.keepAlive = connect.KeepAlive
	c.connectedAt = time.Now()
	c.protocol = "MQTT 3.1.1"
	if connect.ProtocolLevel == 3 {
		c.protocol = "MQTT 3.1"
	}
	if connect.WillFlag {
		c.hasWill.Store(true)
		c.will = &Message{Topic: connect.WillTopic, Payload: connect.WillMessage, QoS: connect.WillQoS,
			Retain: connect.WillRetain, ClientID: c.clientID, Username: id.Username}
	}
	_ = c.conn.SetReadDeadline(time.Time{})
	return connect, true
}

var errProtocol = errors.New("protocol violation")

func (c *Client) readLoop() error {
	b := c.b
	for {
		if c.keepAlive > 0 {
			// Section 3.1.2.10: disconnect after 1.5 x keep alive without packets.
			_ = c.conn.SetReadDeadline(time.Now().Add(time.Duration(c.keepAlive) * 1500 * time.Millisecond))
		}
		pkt, err := packets.ReadPacket(c.r, b.cfg.MaxPacketSize)
		if err != nil {
			var ne net.Error
			switch {
			case errors.As(err, &ne) && ne.Timeout():
				c.setReason("keep alive timeout")
			case errors.Is(err, packets.ErrPacketTooLarge), errors.Is(err, packets.ErrMalformed),
				errors.Is(err, packets.ErrInvalidFlags), errors.Is(err, packets.ErrInvalidUTF8),
				errors.Is(err, packets.ErrUnknownPacket):
				b.stats.protocolErrors.Add(1)
			}
			return err
		}
		if err := c.handle(pkt); err != nil {
			b.stats.protocolErrors.Add(1)
			return err
		}
		if c.graceful {
			return nil
		}
	}
}

func (c *Client) handle(pkt packets.Packet) error {
	b := c.b
	s := c.session
	switch p := pkt.(type) {
	case *packets.Publish:
		return c.handlePublish(p)
	case *packets.Ack:
		switch p.Kind {
		case packets.PUBACK:
			s.ack(b, p.PacketID)
		case packets.PUBREL:
			s.mu.Lock()
			delete(s.qos2In, p.PacketID)
			s.mu.Unlock()
			c.send((&packets.Ack{Kind: packets.PUBCOMP, PacketID: p.PacketID}).Encode(nil), false)
		case packets.PUBREC, packets.PUBCOMP:
			// The broker never sends QoS 2, so these are unexpected but harmless.
		default:
			return errProtocol
		}
	case *packets.Subscribe:
		return c.handleSubscribe(p)
	case *packets.Unsubscribe:
		for _, f := range p.Filters {
			if !topics.ValidFilter(f) {
				return errors.New("invalid topic filter in UNSUBSCRIBE")
			}
		}
		for _, f := range p.Filters {
			b.unsubscribe(s, f)
		}
		c.send((&packets.Ack{Kind: packets.UNSUBACK, PacketID: p.PacketID}).Encode(nil), false)
	case *packets.Simple:
		switch p.Kind {
		case packets.PINGREQ:
			c.send((&packets.Simple{Kind: packets.PINGRESP}).Encode(nil), false)
		case packets.DISCONNECT:
			c.graceful = true
			c.takeWill()
		default:
			return errProtocol
		}
	default: // second CONNECT, or server-to-client packets
		return errProtocol
	}
	return nil
}

func (c *Client) throttle() {
	rate := c.b.cfg.RateLimit
	if rate <= 0 {
		return
	}
	now := time.Now()
	if c.lastFill.IsZero() {
		c.tokens, c.lastFill = float64(c.b.cfg.RateBurst), now
	}
	c.tokens += now.Sub(c.lastFill).Seconds() * rate
	c.lastFill = now
	if burst := float64(c.b.cfg.RateBurst); c.tokens > burst {
		c.tokens = burst
	}
	if c.tokens < 1 {
		// Back-pressure: stop reading from this socket until a token is due.
		time.Sleep(time.Duration((1 - c.tokens) / rate * float64(time.Second)))
		c.tokens = 1
		c.lastFill = time.Now()
	}
	c.tokens--
}

func (c *Client) handlePublish(p *packets.Publish) error {
	b := c.b
	if !topics.ValidName(p.Topic) {
		return errProtocol
	}
	c.throttle()
	c.msgsIn.Add(1)
	b.stats.msgsReceived.Add(1)
	allowed := b.auth.CanPublish(c.identity, p.Topic)
	if !allowed {
		b.stats.aclDenied.Add(1)
		b.log.Warn("publish denied by ACL", "client_id", c.clientID, "user", c.identity.Username, "topic", p.Topic)
	}
	m := &Message{Topic: p.Topic, Payload: p.Payload, QoS: p.QoS, Retain: p.Retain,
		ClientID: c.clientID, Username: c.identity.Username, Time: time.Now()}
	switch p.QoS {
	case 0:
		if allowed {
			b.publish(m)
		}
	case 1:
		if allowed {
			b.publish(m)
		}
		// MQTT 3.1.1 has no negative acknowledgement: a denied message is
		// acknowledged and dropped, like Mosquitto does.
		c.send((&packets.Ack{Kind: packets.PUBACK, PacketID: p.PacketID}).Encode(nil), false)
	case 2:
		s := c.session
		s.mu.Lock()
		_, dup := s.qos2In[p.PacketID]
		if !dup {
			if len(s.qos2In) >= 1024 {
				s.mu.Unlock()
				return errors.New("too many unreleased QoS 2 messages")
			}
			s.qos2In[p.PacketID] = struct{}{}
		}
		s.mu.Unlock()
		if allowed && !dup { // "method B": deliver once, on first receipt
			b.publish(m)
		}
		c.send((&packets.Ack{Kind: packets.PUBREC, PacketID: p.PacketID}).Encode(nil), false)
	}
	return nil
}

func (c *Client) handleSubscribe(p *packets.Subscribe) error {
	b := c.b
	s := c.session
	// A malformed topic filter is a protocol violation (sections 4.7.1, 4.8):
	// the connection is closed, as Mosquitto does.
	for _, sub := range p.Subscriptions {
		if !topics.ValidFilter(sub.Filter) {
			b.log.Info("invalid topic filter, closing connection", "client_id", c.clientID, "filter", sub.Filter)
			return errors.New("invalid topic filter in SUBSCRIBE")
		}
	}
	codes := make([]byte, len(p.Subscriptions))
	for i, sub := range p.Subscriptions {
		switch {
		case !b.auth.CanSubscribe(c.identity, sub.Filter):
			codes[i] = packets.SubackFailure
			b.stats.aclDenied.Add(1)
			b.log.Warn("subscribe denied by ACL", "client_id", c.clientID, "user", c.identity.Username, "filter", sub.Filter)
		default:
			q := sub.QoS
			if q > MaxQoS {
				q = MaxQoS
			}
			codes[i] = q
			b.subscribe(s, sub.Filter, q)
		}
	}
	retained := make([][]*Message, len(p.Subscriptions))
	for i, sub := range p.Subscriptions {
		if codes[i] != packets.SubackFailure {
			retained[i] = b.retainedFor(sub.Filter)
		}
	}
	c.send((&packets.Suback{PacketID: p.PacketID, ReturnCodes: codes}).Encode(nil), false)
	for i, ms := range retained {
		for _, m := range ms {
			q := codes[i]
			if m.QoS < q {
				q = m.QoS
			}
			s.deliver(b, m, q, true)
		}
	}
	return nil
}
