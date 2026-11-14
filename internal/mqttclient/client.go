// Package mqttclient is a minimal MQTT 3.1.1 client used by the integration
// tests and the benchmark tool. It supports QoS 0/1 publishing with an
// inflight window and delivers incoming messages to a callback.
package mqttclient

import (
	"bufio"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/InKLaR1TY/mqttmon/internal/packets"
)

// Options configure a connection.
type Options struct {
	Addr         string
	TLS          *tls.Config
	ClientID     string
	Username     string
	Password     string
	CleanSession bool
	KeepAlive    uint16
	Will         *packets.Publish
	Inflight     int // QoS 1 publish window, default 64
	Timeout      time.Duration
	// OnMessage is called from the reader goroutine for every PUBLISH.
	OnMessage func(p *packets.Publish)
}

// Client is a connected MQTT client.
type Client struct {
	opts           Options
	conn           net.Conn
	wmu            sync.Mutex
	w              *bufio.Writer
	SessionPresent bool

	mu      sync.Mutex
	nextID  uint16
	pending map[uint16]chan packets.Packet
	window  chan struct{}
	done    chan struct{}
	err     error
}

// ErrRefused is returned when CONNACK has a non-zero return code.
type ErrRefused byte

func (e ErrRefused) Error() string { return fmt.Sprintf("connection refused, code %d", byte(e)) }

// Connect dials and performs the MQTT handshake.
func Connect(o Options) (*Client, error) {
	if o.Inflight <= 0 {
		o.Inflight = 64
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	d := net.Dialer{Timeout: o.Timeout}
	var conn net.Conn
	var err error
	if o.TLS != nil {
		conn, err = tls.DialWithDialer(&d, "tcp", o.Addr, o.TLS)
	} else {
		conn, err = d.Dial("tcp", o.Addr)
	}
	if err != nil {
		return nil, err
	}
	c := &Client{opts: o, conn: conn, w: bufio.NewWriter(conn), pending: map[uint16]chan packets.Packet{},
		window: make(chan struct{}, o.Inflight), done: make(chan struct{})}
	cp := &packets.Connect{ClientID: o.ClientID, CleanSession: o.CleanSession, KeepAlive: o.KeepAlive}
	if o.Username != "" {
		cp.UsernameFlag, cp.Username = true, o.Username
		cp.PasswordFlag, cp.Password = true, []byte(o.Password)
	}
	if o.Will != nil {
		cp.WillFlag, cp.WillTopic, cp.WillMessage, cp.WillQoS, cp.WillRetain = true, o.Will.Topic, o.Will.Payload, o.Will.QoS, o.Will.Retain
	}
	_ = conn.SetDeadline(time.Now().Add(o.Timeout))
	if _, err := conn.Write(cp.Encode(nil)); err != nil {
		conn.Close()
		return nil, err
	}
	r := bufio.NewReaderSize(conn, 64*1024)
	pkt, err := packets.ReadPacket(r, 0)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("reading CONNACK: %w", err)
	}
	ack, ok := pkt.(*packets.Connack)
	if !ok {
		conn.Close()
		return nil, errors.New("expected CONNACK")
	}
	if ack.ReturnCode != 0 {
		conn.Close()
		return nil, ErrRefused(ack.ReturnCode)
	}
	c.SessionPresent = ack.SessionPresent
	_ = conn.SetDeadline(time.Time{})
	go c.reader(r)
	if o.KeepAlive > 0 {
		go c.pinger()
	}
	return c, nil
}

func (c *Client) write(p packets.Packet) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if _, err := c.w.Write(p.Encode(nil)); err != nil {
		return err
	}
	return c.w.Flush()
}

func (c *Client) reader(r *bufio.Reader) {
	defer close(c.done)
	for {
		pkt, err := packets.ReadPacket(r, 0)
		if err != nil {
			c.mu.Lock()
			c.err = err
			c.mu.Unlock()
			return
		}
		switch p := pkt.(type) {
		case *packets.Publish:
			if c.opts.OnMessage != nil {
				c.opts.OnMessage(p)
			}
			if p.QoS == 1 {
				_ = c.write(&packets.Ack{Kind: packets.PUBACK, PacketID: p.PacketID})
			}
		case *packets.Ack:
			c.complete(p.PacketID, p)
		case *packets.Suback:
			c.complete(p.PacketID, p)
		}
	}
}

func (c *Client) complete(id uint16, p packets.Packet) {
	c.mu.Lock()
	ch := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if ch != nil {
		ch <- p
	}
}

func (c *Client) pinger() {
	t := time.NewTicker(time.Duration(c.opts.KeepAlive) * time.Second / 2)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			if c.write(&packets.Simple{Kind: packets.PINGREQ}) != nil {
				return
			}
		}
	}
}

func (c *Client) register() (uint16, chan packets.Packet) {
	ch := make(chan packets.Packet, 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		c.nextID++
		if c.nextID == 0 {
			c.nextID = 1
		}
		if _, used := c.pending[c.nextID]; !used {
			c.pending[c.nextID] = ch
			return c.nextID, ch
		}
	}
}

func (c *Client) wait(ch chan packets.Packet) (packets.Packet, error) {
	select {
	case p := <-ch:
		return p, nil
	case <-c.done:
		return nil, c.Err()
	case <-time.After(c.opts.Timeout):
		return nil, errors.New("timeout waiting for acknowledgement")
	}
}

// Err returns the error that ended the connection, if any.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		return errors.New("connection closed")
	}
	return c.err
}

// Done is closed when the connection ends.
func (c *Client) Done() <-chan struct{} { return c.done }

// Subscribe subscribes and returns the granted QoS codes.
func (c *Client) Subscribe(subs ...packets.Subscription) ([]byte, error) {
	id, ch := c.register()
	if err := c.write(&packets.Subscribe{PacketID: id, Subscriptions: subs}); err != nil {
		return nil, err
	}
	p, err := c.wait(ch)
	if err != nil {
		return nil, err
	}
	sa, ok := p.(*packets.Suback)
	if !ok {
		return nil, errors.New("expected SUBACK")
	}
	return sa.ReturnCodes, nil
}

// Unsubscribe removes subscriptions.
func (c *Client) Unsubscribe(filters ...string) error {
	id, ch := c.register()
	if err := c.write(&packets.Unsubscribe{PacketID: id, Filters: filters}); err != nil {
		return err
	}
	_, err := c.wait(ch)
	return err
}

// Publish sends a message. QoS 0 returns after writing; QoS 1 waits for PUBACK.
func (c *Client) Publish(topic string, payload []byte, qos byte, retain bool) error {
	if qos == 0 {
		return c.write(&packets.Publish{Topic: topic, Payload: payload, Retain: retain})
	}
	id, ch := c.register()
	if err := c.write(&packets.Publish{Topic: topic, Payload: payload, QoS: 1, PacketID: id, Retain: retain}); err != nil {
		return err
	}
	_, err := c.wait(ch)
	return err
}

// PublishAsync sends a QoS 1 message using the inflight window: it blocks only
// while the window is full and calls done (if not nil) when PUBACK arrives.
func (c *Client) PublishAsync(topic string, payload []byte, done func(error)) error {
	select {
	case c.window <- struct{}{}:
	case <-c.done:
		return c.Err()
	}
	id, ch := c.register()
	if err := c.write(&packets.Publish{Topic: topic, Payload: payload, QoS: 1, PacketID: id}); err != nil {
		<-c.window
		return err
	}
	go func() {
		_, err := c.wait(ch)
		<-c.window
		if done != nil {
			done(err)
		}
	}()
	return nil
}

// Disconnect sends DISCONNECT and closes the connection.
func (c *Client) Disconnect() {
	_ = c.write(&packets.Simple{Kind: packets.DISCONNECT})
	c.conn.Close()
	<-c.done
}

// Close drops the connection without DISCONNECT (the broker publishes the will).
func (c *Client) Close() {
	c.conn.Close()
	<-c.done
}
