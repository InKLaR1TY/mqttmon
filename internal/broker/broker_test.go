package broker_test

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/InKLaR1TY/mqttmon/internal/auth"
	"github.com/InKLaR1TY/mqttmon/internal/broker"
	"github.com/InKLaR1TY/mqttmon/internal/mqttclient"
	"github.com/InKLaR1TY/mqttmon/internal/packets"
)

type memStore struct{ users []auth.User }

func (m *memStore) LoadUsers() ([]auth.User, error) { return m.users, nil }
func (m *memStore) SaveUser(auth.User) error        { return nil }
func (m *memStore) DeleteUser(string) error         { return nil }

type env struct {
	b    *broker.Broker
	addr string
	t    *testing.T
}

func start(t *testing.T, anonymous bool, mod func(*broker.Config)) *env {
	t.Helper()
	a, err := auth.New(&memStore{}, auth.Options{AllowAnonymous: anonymous, BcryptCost: bcrypt.MinCost,
		AnonymousACL: []auth.Rule{{Pattern: "#", Access: auth.AccessReadWrite}}})
	if err != nil {
		t.Fatal(err)
	}
	must(t, a.PutUser("admin", "admin-password", "", auth.RoleAdmin, nil))
	must(t, a.PutUser("dev", "device-password", "", auth.RoleDevice, []auth.Rule{
		{Pattern: "sensors/%u/#", Access: auth.AccessReadWrite},
		{Pattern: "commands/#", Access: auth.AccessRead},
	}))
	cfg := broker.DefaultConfig()
	cfg.SysInterval = 0
	if mod != nil {
		mod(&cfg)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	b := broker.New(cfg, a, broker.Hooks{}, log)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go b.Serve(ln)
	t.Cleanup(b.Close)
	return &env{b: b, addr: ln.Addr().String(), t: t}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type inbox struct {
	ch chan *packets.Publish
}

func newInbox() *inbox { return &inbox{ch: make(chan *packets.Publish, 10000)} }

func (in *inbox) on(p *packets.Publish) {
	cp := *p
	cp.Payload = append([]byte(nil), p.Payload...)
	in.ch <- &cp
}

func (in *inbox) expect(t *testing.T, topic, payload string) *packets.Publish {
	t.Helper()
	select {
	case p := <-in.ch:
		if p.Topic != topic || string(p.Payload) != payload {
			t.Fatalf("got %s=%q, want %s=%q", p.Topic, p.Payload, topic, payload)
		}
		return p
	case <-time.After(3 * time.Second):
		t.Fatalf("timeout waiting for %s=%q", topic, payload)
	}
	return nil
}

func (in *inbox) none(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case p := <-in.ch:
		t.Fatalf("unexpected message %s=%q", p.Topic, p.Payload)
	case <-time.After(d):
	}
}

func (e *env) connect(o mqttclient.Options) *mqttclient.Client {
	e.t.Helper()
	o.Addr = e.addr
	if o.ClientID == "" && !o.CleanSession {
		o.CleanSession = true
	}
	c, err := mqttclient.Connect(o)
	if err != nil {
		e.t.Fatalf("connect %s: %v", o.ClientID, err)
	}
	e.t.Cleanup(c.Close)
	return c
}

func admin(id string, in *inbox) mqttclient.Options {
	o := mqttclient.Options{ClientID: id, Username: "admin", Password: "admin-password", CleanSession: true}
	if in != nil {
		o.OnMessage = in.on
	}
	return o
}

func TestPubSubQoSAndWildcards(t *testing.T) {
	e := start(t, false, nil)
	in := newInbox()
	sub := e.connect(admin("sub", in))
	codes, err := sub.Subscribe(packets.Subscription{Filter: "home/+/temperature", QoS: 1}, packets.Subscription{Filter: "x/#", QoS: 2})
	must(t, err)
	if codes[0] != 1 || codes[1] != 1 {
		t.Fatalf("granted %v, want [1 1] (QoS 2 downgraded to 1)", codes)
	}
	pub := e.connect(admin("pub", nil))
	must(t, pub.Publish("home/kitchen/temperature", []byte("21.5"), 1, false))
	p := in.expect(t, "home/kitchen/temperature", "21.5")
	if p.QoS != 1 || p.Retain {
		t.Fatalf("qos %d retain %v", p.QoS, p.Retain)
	}
	must(t, pub.Publish("home/kitchen/humidity", []byte("40"), 0, false))
	must(t, pub.Publish("x/y/z", []byte("q0"), 0, false))
	p = in.expect(t, "x/y/z", "q0")
	if p.QoS != 0 {
		t.Fatalf("QoS 0 publish delivered with qos %d", p.QoS)
	}
	in.none(t, 200*time.Millisecond)
	must(t, sub.Unsubscribe("x/#"))
	must(t, pub.Publish("x/y/z", []byte("after"), 1, false))
	in.none(t, 200*time.Millisecond)
}

func TestRetained(t *testing.T) {
	e := start(t, false, nil)
	pub := e.connect(admin("pub", nil))
	must(t, pub.Publish("sensors/a/t", []byte("1"), 1, true))
	must(t, pub.Publish("sensors/a/t", []byte("2"), 1, true)) // replaces
	must(t, pub.Publish("sensors/b/t", []byte("3"), 0, true))
	must(t, pub.Publish("barrier", nil, 1, false))
	in := newInbox()
	sub := e.connect(admin("sub", in))
	_, err := sub.Subscribe(packets.Subscription{Filter: "sensors/+/t", QoS: 1})
	must(t, err)
	p := in.expect(t, "sensors/a/t", "2")
	if !p.Retain || p.QoS != 1 {
		t.Fatalf("retained delivery: retain=%v qos=%d", p.Retain, p.QoS)
	}
	p = in.expect(t, "sensors/b/t", "3")
	if !p.Retain || p.QoS != 0 {
		t.Fatalf("retained delivery qos must be min(msg, granted): %d", p.QoS)
	}
	// A live message to an existing subscriber carries RETAIN=0.
	must(t, pub.Publish("sensors/a/t", []byte("4"), 1, true))
	if p := in.expect(t, "sensors/a/t", "4"); p.Retain {
		t.Fatal("live delivery must have retain=0")
	}
	// Empty retained payload clears the retained message.
	must(t, pub.Publish("sensors/a/t", nil, 1, true))
	in.expect(t, "sensors/a/t", "")
	in2 := newInbox()
	sub2 := e.connect(admin("sub2", in2))
	_, err = sub2.Subscribe(packets.Subscription{Filter: "sensors/a/t", QoS: 1})
	must(t, err)
	in2.none(t, 200*time.Millisecond)
}

func TestLastWill(t *testing.T) {
	e := start(t, false, nil)
	in := newInbox()
	sub := e.connect(admin("watcher", in))
	_, err := sub.Subscribe(packets.Subscription{Filter: "status/#", QoS: 1})
	must(t, err)

	o := admin("dev1", nil)
	o.Will = &packets.Publish{Topic: "status/dev1", Payload: []byte("offline"), QoS: 1, Retain: true}
	c1, err := mqttclient.Connect(withAddr(o, e.addr))
	must(t, err)
	c1.Close() // network failure, no DISCONNECT
	in.expect(t, "status/dev1", "offline")

	o.ClientID = "dev2"
	o.Will = &packets.Publish{Topic: "status/dev2", Payload: []byte("offline"), QoS: 1}
	c2, err := mqttclient.Connect(withAddr(o, e.addr))
	must(t, err)
	c2.Disconnect() // graceful: will is discarded
	in.none(t, 300*time.Millisecond)

	// The retained will is delivered to later subscribers.
	in3 := newInbox()
	late := e.connect(admin("late", in3))
	_, err = late.Subscribe(packets.Subscription{Filter: "status/dev1", QoS: 0})
	must(t, err)
	in3.expect(t, "status/dev1", "offline")
}

func withAddr(o mqttclient.Options, addr string) mqttclient.Options {
	o.Addr = addr
	return o
}

func TestPersistentSession(t *testing.T) {
	e := start(t, false, nil)
	o := admin("persist", nil)
	o.CleanSession = false
	in := newInbox()
	o.OnMessage = in.on
	c, err := mqttclient.Connect(withAddr(o, e.addr))
	must(t, err)
	if c.SessionPresent {
		t.Fatal("new session must not be present")
	}
	_, err = c.Subscribe(packets.Subscription{Filter: "q/#", QoS: 1})
	must(t, err)
	c.Disconnect()

	pub := e.connect(admin("pub", nil))
	for i := 0; i < 5; i++ {
		must(t, pub.Publish(fmt.Sprintf("q/%d", i), []byte("v"), 1, false))
	}
	must(t, pub.Publish("q/zero", []byte("dropped"), 0, false)) // QoS 0 not queued offline
	must(t, pub.Publish("barrier", nil, 1, false))

	c, err = mqttclient.Connect(withAddr(o, e.addr))
	must(t, err)
	defer c.Close()
	if !c.SessionPresent {
		t.Fatal("session must be present on reconnect")
	}
	for i := 0; i < 5; i++ {
		in.expect(t, fmt.Sprintf("q/%d", i), "v") // in order
	}
	in.none(t, 200*time.Millisecond)

	// Reconnecting with clean session discards it.
	c.Disconnect()
	o.CleanSession = true
	c, err = mqttclient.Connect(withAddr(o, e.addr))
	must(t, err)
	if c.SessionPresent {
		t.Fatal("clean session must not report session present")
	}
	c.Disconnect()
}

func TestAuthentication(t *testing.T) {
	e := start(t, false, nil)
	_, err := mqttclient.Connect(mqttclient.Options{Addr: e.addr, ClientID: "x", Username: "admin", Password: "wrong", CleanSession: true})
	var ref mqttclient.ErrRefused
	if !errors.As(err, &ref) || byte(ref) != packets.ConnRefusedBadCredentials {
		t.Fatalf("bad password: want code 4, got %v", err)
	}
	_, err = mqttclient.Connect(mqttclient.Options{Addr: e.addr, ClientID: "x", CleanSession: true})
	if !errors.As(err, &ref) || byte(ref) != packets.ConnRefusedNotAuthorized {
		t.Fatalf("anonymous: want code 5, got %v", err)
	}
	_, err = mqttclient.Connect(mqttclient.Options{Addr: e.addr, ClientID: "", CleanSession: false, Username: "admin", Password: "admin-password"})
	if !errors.As(err, &ref) || byte(ref) != packets.ConnRefusedIdentifier {
		t.Fatalf("empty client id without clean session: want code 2, got %v", err)
	}
}

func TestBruteForceBlocking(t *testing.T) {
	a, _ := auth.New(&memStore{}, auth.Options{MaxFailures: 3, BlockDuration: time.Minute, BcryptCost: bcrypt.MinCost})
	must(t, a.PutUser("u", "good-password", "", auth.RoleDevice, nil))
	c := &packets.Connect{UsernameFlag: true, Username: "u", PasswordFlag: true, Password: []byte("bad")}
	for i := 0; i < 3; i++ {
		a.AuthenticateMQTT(c, "10.0.0.1")
	}
	c.Password = []byte("good-password")
	if _, code := a.AuthenticateMQTT(c, "10.0.0.1"); code == 0 {
		t.Fatal("blocked IP must be refused even with a correct password")
	}
	if _, code := a.AuthenticateMQTT(c, "10.0.0.2"); code != 0 {
		t.Fatal("other IPs must not be affected")
	}
}

func TestACL(t *testing.T) {
	e := start(t, false, nil)
	in := newInbox()
	mon := e.connect(admin("mon", in))
	_, err := mon.Subscribe(packets.Subscription{Filter: "#", QoS: 0})
	must(t, err)

	devIn := newInbox()
	dev := e.connect(mqttclient.Options{ClientID: "dev-1", Username: "dev", Password: "device-password", CleanSession: true, OnMessage: devIn.on})
	codes, err := dev.Subscribe(
		packets.Subscription{Filter: "commands/dev-1", QoS: 1}, // allowed: read rule
		packets.Subscription{Filter: "sensors/dev/#", QoS: 1},  // allowed: %u expands to dev
		packets.Subscription{Filter: "#", QoS: 0},              // too broad
		packets.Subscription{Filter: "sensors/other/#", QoS: 0},
		packets.Subscription{Filter: "$SYS/#", QoS: 0},
	)
	must(t, err)
	want := []byte{1, 1, 0x80, 0x80, 0x80}
	if string(codes) != string(want) {
		t.Fatalf("suback %v, want %v", codes, want)
	}
	must(t, dev.Publish("sensors/dev/temp", []byte("20"), 1, false))
	in.expect(t, "sensors/dev/temp", "20")
	must(t, dev.Publish("sensors/other/temp", []byte("hack"), 1, false)) // acked but dropped
	must(t, dev.Publish("commands/dev-1", []byte("hack"), 0, false))      // read-only rule
	in.none(t, 300*time.Millisecond)
	if st := e.b.Stats(); st.ACLDenied < 5 {
		t.Fatalf("acl denied counter %d", st.ACLDenied)
	}
	// Nobody may publish into $SYS.
	adm := e.connect(admin("adm", nil))
	must(t, adm.Publish("$SYS/broker/version", []byte("fake"), 1, false))
}

func TestSessionTakeover(t *testing.T) {
	e := start(t, false, nil)
	c1, err := mqttclient.Connect(withAddr(admin("same", nil), e.addr))
	must(t, err)
	c2 := e.connect(admin("same", nil))
	select {
	case <-c1.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("first connection must be closed on takeover")
	}
	must(t, c2.Publish("a", []byte("still alive"), 1, false))

	// Another account must not be able to take the client ID over.
	_, err = mqttclient.Connect(mqttclient.Options{Addr: e.addr, ClientID: "same", Username: "dev", Password: "device-password", CleanSession: true})
	var ref mqttclient.ErrRefused
	if !errors.As(err, &ref) || byte(ref) != packets.ConnRefusedIdentifier {
		t.Fatalf("takeover by other user: want code 2, got %v", err)
	}
}

func TestKeepAliveTimeout(t *testing.T) {
	e := start(t, false, nil)
	conn, err := net.Dial("tcp", e.addr)
	must(t, err)
	defer conn.Close()
	cp := &packets.Connect{ClientID: "ka", CleanSession: true, KeepAlive: 1, UsernameFlag: true, Username: "admin", PasswordFlag: true, Password: []byte("admin-password")}
	_, err = conn.Write(cp.Encode(nil))
	must(t, err)
	r := bufio.NewReader(conn)
	if _, err := packets.ReadPacket(r, 0); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = packets.ReadPacket(r, 0)
	if err == nil {
		t.Fatal("expected connection close")
	}
	if d := time.Since(start); d < 1200*time.Millisecond || d > 2500*time.Millisecond {
		t.Fatalf("closed after %v, want about 1.5 s", d)
	}
}

func TestProtocolChecks(t *testing.T) {
	e := start(t, true, func(c *broker.Config) { c.MaxPacketSize = 1024 })
	// MQTT 5 CONNECT gets CONNACK 0x01.
	conn, err := net.Dial("tcp", e.addr)
	must(t, err)
	conn.Write((&packets.Connect{ProtocolName: "MQTT", ProtocolLevel: 5, ClientID: "v5", CleanSession: true}).Encode(nil))
	p, err := packets.ReadPacket(bufio.NewReader(conn), 0)
	must(t, err)
	if ack := p.(*packets.Connack); ack.ReturnCode != packets.ConnRefusedProtocolVersion {
		t.Fatalf("v5 connack %d", ack.ReturnCode)
	}
	conn.Close()

	// A packet larger than the limit closes the connection.
	c := e.connect(mqttclient.Options{ClientID: "big", CleanSession: true})
	_ = c.Publish("t", make([]byte, 4096), 0, false)
	select {
	case <-c.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("oversized packet must close the connection")
	}

	// A first packet other than CONNECT closes the connection.
	conn, err = net.Dial("tcp", e.addr)
	must(t, err)
	conn.Write((&packets.Simple{Kind: packets.PINGREQ}).Encode(nil))
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected close after non-CONNECT first packet")
	}
	conn.Close()

	// Anonymous MQTT 3.1 client works.
	c31, err := net.Dial("tcp", e.addr)
	must(t, err)
	defer c31.Close()
	c31.Write((&packets.Connect{ProtocolName: "MQIsdp", ProtocolLevel: 3, ClientID: "old", CleanSession: true}).Encode(nil))
	p, err = packets.ReadPacket(bufio.NewReader(c31), 0)
	must(t, err)
	if p.(*packets.Connack).ReturnCode != 0 {
		t.Fatal("MQTT 3.1 must be accepted")
	}
}

func TestQoS2Inbound(t *testing.T) {
	e := start(t, false, nil)
	in := newInbox()
	sub := e.connect(admin("s", in))
	_, err := sub.Subscribe(packets.Subscription{Filter: "q2", QoS: 1})
	must(t, err)
	conn, err := net.Dial("tcp", e.addr)
	must(t, err)
	defer conn.Close()
	r := bufio.NewReader(conn)
	conn.Write((&packets.Connect{ClientID: "p2", CleanSession: true, UsernameFlag: true, Username: "admin", PasswordFlag: true, Password: []byte("admin-password")}).Encode(nil))
	_, err = packets.ReadPacket(r, 0)
	must(t, err)
	pub := &packets.Publish{Topic: "q2", QoS: 2, PacketID: 9, Payload: []byte("once")}
	conn.Write(pub.Encode(nil))
	pub.Dup = true
	conn.Write(pub.Encode(nil)) // duplicate before PUBREL must not be delivered twice
	for i := 0; i < 2; i++ {
		p, err := packets.ReadPacket(r, 0)
		must(t, err)
		if a := p.(*packets.Ack); a.Kind != packets.PUBREC || a.PacketID != 9 {
			t.Fatalf("want PUBREC 9, got %+v", a)
		}
	}
	conn.Write((&packets.Ack{Kind: packets.PUBREL, PacketID: 9}).Encode(nil))
	p, err := packets.ReadPacket(r, 0)
	must(t, err)
	if a := p.(*packets.Ack); a.Kind != packets.PUBCOMP {
		t.Fatalf("want PUBCOMP, got %+v", a)
	}
	got := in.expect(t, "q2", "once")
	if got.QoS != 1 {
		t.Fatalf("delivered with qos %d, want 1 (max granted)", got.QoS)
	}
	in.none(t, 200*time.Millisecond)
}

func TestThousandConnections(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	e := start(t, true, nil)
	const n = 1000
	clients := make([]*mqttclient.Client, n)
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, err := mqttclient.Connect(mqttclient.Options{Addr: e.addr, ClientID: fmt.Sprint("c", i), CleanSession: true, KeepAlive: 60})
			if err != nil {
				errs <- err
				return
			}
			clients[i] = c
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := e.b.Stats().ClientsConnected; got != n {
		t.Fatalf("connected %d, want %d", got, n)
	}
	// Every client subscribes; one message reaches all of them.
	counter := make(chan struct{}, n)
	for i := range clients {
		clients[i].Close()
		o := mqttclient.Options{Addr: e.addr, ClientID: fmt.Sprint("c", i), CleanSession: true,
			OnMessage: func(*packets.Publish) { counter <- struct{}{} }}
		c, err := mqttclient.Connect(o)
		must(t, err)
		clients[i] = c
		_, err = c.Subscribe(packets.Subscription{Filter: "broadcast", QoS: 1})
		must(t, err)
	}
	pub := e.connect(mqttclient.Options{ClientID: "pub", CleanSession: true})
	must(t, pub.Publish("broadcast", []byte("hello"), 1, false))
	deadline := time.After(10 * time.Second)
	for i := 0; i < n; i++ {
		select {
		case <-counter:
		case <-deadline:
			t.Fatalf("only %d of %d subscribers received the message", i, n)
		}
	}
	for _, c := range clients {
		c.Disconnect()
	}
}

// rawConnect opens a raw connection and completes CONNECT as admin.
func rawConnect(t *testing.T, addr, id string, clean bool) (net.Conn, *bufio.Reader, *packets.Connack) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	must(t, err)
	r := bufio.NewReader(conn)
	conn.Write((&packets.Connect{ClientID: id, CleanSession: clean, UsernameFlag: true, Username: "admin",
		PasswordFlag: true, Password: []byte("admin-password")}).Encode(nil))
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	p, err := packets.ReadPacket(r, 0)
	must(t, err)
	return conn, r, p.(*packets.Connack)
}

func TestRedeliveryWithDupAfterReconnect(t *testing.T) {
	e := start(t, false, nil)
	conn, r, _ := rawConnect(t, e.addr, "dup", false)
	conn.Write((&packets.Subscribe{PacketID: 1, Subscriptions: []packets.Subscription{{Filter: "d/#", QoS: 1}}}).Encode(nil))
	if _, err := packets.ReadPacket(r, 0); err != nil { // SUBACK
		t.Fatal(err)
	}
	pub := e.connect(admin("pub", nil))
	must(t, pub.Publish("d/1", []byte("x"), 1, false))
	p, err := packets.ReadPacket(r, 0)
	must(t, err)
	first := p.(*packets.Publish)
	if first.Dup || first.QoS != 1 {
		t.Fatalf("first delivery %+v", first)
	}
	conn.Close() // no PUBACK
	time.Sleep(100 * time.Millisecond)
	conn, r, ack := rawConnect(t, e.addr, "dup", false)
	defer conn.Close()
	if !ack.SessionPresent {
		t.Fatal("session must be present")
	}
	p, err = packets.ReadPacket(r, 0)
	must(t, err)
	again := p.(*packets.Publish)
	if !again.Dup || again.PacketID != first.PacketID || string(again.Payload) != "x" {
		t.Fatalf("redelivery must repeat packet id with DUP=1: %+v", again)
	}
}

func TestACLNarrowedForPersistentSession(t *testing.T) {
	a, err := auth.New(&memStore{}, auth.Options{BcryptCost: bcrypt.MinCost})
	must(t, err)
	must(t, a.PutUser("admin", "admin-password", "", auth.RoleAdmin, nil))
	must(t, a.PutUser("dev", "device-password", "", auth.RoleDevice, []auth.Rule{{Pattern: "#", Access: auth.AccessReadWrite}}))
	cfg := broker.DefaultConfig()
	cfg.SysInterval = 0
	b := broker.New(cfg, a, broker.Hooks{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go b.Serve(ln)
	defer b.Close()
	addr := ln.Addr().String()
	in := newInbox()
	o := mqttclient.Options{Addr: addr, ClientID: "d1", Username: "dev", Password: "device-password", OnMessage: in.on}
	c, err := mqttclient.Connect(o)
	must(t, err)
	_, err = c.Subscribe(packets.Subscription{Filter: "secret/#", QoS: 1})
	must(t, err)
	c.Disconnect()
	// Narrow the ACL while the session is stored; queue a message meanwhile.
	must(t, a.PutUser("dev", "", "", auth.RoleDevice, []auth.Rule{{Pattern: "sensors/#", Access: auth.AccessReadWrite}}))
	pub, err := mqttclient.Connect(mqttclient.Options{Addr: addr, ClientID: "p", Username: "admin", Password: "admin-password", CleanSession: true})
	must(t, err)
	must(t, pub.Publish("secret/x", []byte("queued"), 1, false))
	c, err = mqttclient.Connect(o)
	must(t, err)
	defer c.Close()
	must(t, pub.Publish("secret/x", []byte("live"), 1, false))
	in.none(t, 400*time.Millisecond)
	pub.Disconnect()
}

func TestConnectionLimit(t *testing.T) {
	e := start(t, true, func(c *broker.Config) { c.MaxConnections = 2 })
	e.connect(mqttclient.Options{ClientID: "a", CleanSession: true})
	e.connect(mqttclient.Options{ClientID: "b", CleanSession: true})
	_, err := mqttclient.Connect(mqttclient.Options{Addr: e.addr, ClientID: "c", CleanSession: true})
	var ref mqttclient.ErrRefused
	if !errors.As(err, &ref) || byte(ref) != packets.ConnRefusedUnavailable {
		t.Fatalf("over the limit: want code 3, got %v", err)
	}
}

func TestInvalidFilterClosesConnection(t *testing.T) {
	e := start(t, false, nil)
	conn, r, _ := rawConnect(t, e.addr, "bad", true)
	defer conn.Close()
	conn.Write((&packets.Subscribe{PacketID: 1, Subscriptions: []packets.Subscription{{Filter: "a/#/b", QoS: 0}}}).Encode(nil))
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := packets.ReadPacket(r, 0); err == nil {
		t.Fatal("malformed filter must close the connection (section 4.8)")
	}
}

func TestTakeoverPublishesWill(t *testing.T) {
	e := start(t, false, nil)
	in := newInbox()
	w := e.connect(admin("w", in))
	_, err := w.Subscribe(packets.Subscription{Filter: "will/#", QoS: 0})
	must(t, err)
	o := admin("same-id", nil)
	o.Will = &packets.Publish{Topic: "will/x", Payload: []byte("gone")}
	_, err = mqttclient.Connect(withAddr(o, e.addr))
	must(t, err)
	e.connect(admin("same-id", nil))
	in.expect(t, "will/x", "gone")
}

func TestBruteForcePerUser(t *testing.T) {
	a, _ := auth.New(&memStore{}, auth.Options{MaxFailures: 3, BlockDuration: time.Minute, BcryptCost: bcrypt.MinCost})
	must(t, a.PutUser("u", "good-password", "", auth.RoleDevice, nil))
	must(t, a.PutUser("v", "good-password", "", auth.RoleDevice, nil))
	bad := &packets.Connect{UsernameFlag: true, Username: "u", PasswordFlag: true, Password: []byte("bad")}
	for i := 0; i < 3; i++ {
		a.AuthenticateMQTT(bad, "10.0.0.9")
	}
	ok := &packets.Connect{UsernameFlag: true, Username: "v", PasswordFlag: true, Password: []byte("good-password")}
	if _, code := a.AuthenticateMQTT(ok, "10.0.0.9"); code != 0 {
		t.Fatal("another account behind the same IP must not be locked out")
	}
	// Spraying many accounts from one IP blocks the IP (5 x MaxFailures).
	for i := 0; i < 15; i++ {
		a.AuthenticateMQTT(&packets.Connect{UsernameFlag: true, Username: fmt.Sprint("x", i), PasswordFlag: true, Password: []byte("p")}, "10.0.0.8")
	}
	ok.Username = "v"
	if _, code := a.AuthenticateMQTT(ok, "10.0.0.8"); code == 0 {
		t.Fatal("password spraying must block the IP")
	}
}

func TestDeclaredHugePacketDoesNotAllocate(t *testing.T) {
	e := start(t, false, nil)
	conn, err := net.Dial("tcp", e.addr)
	must(t, err)
	defer conn.Close()
	conn.Write([]byte{0x30, 0xff, 0xff, 0x0f}) // PUBLISH as the first packet
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("non-CONNECT first byte must close the connection immediately")
	}
}

func TestTakeoverWillDoesNotOverrideNewStatus(t *testing.T) {
	e := start(t, false, nil)
	for i := 0; i < 20; i++ {
		topic := fmt.Sprintf("dev/%d/status", i)
		o := admin(fmt.Sprintf("dev-%d", i), nil)
		o.Will = &packets.Publish{Topic: topic, Payload: []byte("offline"), QoS: 1, Retain: true}
		old, err := mqttclient.Connect(withAddr(o, e.addr))
		must(t, err)
		must(t, old.Publish(topic, []byte("online"), 1, true))
		nc := e.connect(o)
		must(t, nc.Publish(topic, []byte("online"), 1, true))
		time.Sleep(20 * time.Millisecond)
		in := newInbox()
		r := e.connect(admin(fmt.Sprintf("reader-%d", i), in))
		_, err = r.Subscribe(packets.Subscription{Filter: topic, QoS: 1})
		must(t, err)
		in.expect(t, topic, "online")
		in.none(t, 100*time.Millisecond)
	}
}
