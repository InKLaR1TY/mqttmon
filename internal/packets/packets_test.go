package packets

import (
	"bufio"
	"bytes"
	"errors"
	"reflect"
	"testing"
)

func roundTrip(t *testing.T, p Packet) Packet {
	t.Helper()
	data := p.Encode(nil)
	got, err := ReadPacket(bufio.NewReader(bytes.NewReader(data)), 0)
	if err != nil {
		t.Fatalf("%T: decode: %v", p, err)
	}
	return got
}

func TestRoundTrip(t *testing.T) {
	cases := []Packet{
		&Connect{ProtocolName: "MQTT", ProtocolLevel: 4, CleanSession: true, KeepAlive: 60, ClientID: "dev-1",
			WillFlag: true, WillQoS: 1, WillRetain: true, WillTopic: "s/status", WillMessage: []byte("offline"),
			UsernameFlag: true, Username: "u", PasswordFlag: true, Password: []byte("p")},
		&Connack{SessionPresent: true, ReturnCode: 0},
		&Publish{QoS: 1, Retain: true, Dup: true, Topic: "a/b", PacketID: 7, Payload: []byte("23.5")},
		&Publish{Topic: "a/b", Payload: []byte{}},
		&Ack{Kind: PUBACK, PacketID: 65535},
		&Ack{Kind: PUBREL, PacketID: 3},
		&Subscribe{PacketID: 1, Subscriptions: []Subscription{{"a/+", 1}, {"#", 0}}},
		&Suback{PacketID: 1, ReturnCodes: []byte{1, 0x80}},
		&Unsubscribe{PacketID: 2, Filters: []string{"a/+"}},
		&Simple{Kind: PINGREQ},
		&Simple{Kind: DISCONNECT},
	}
	for _, p := range cases {
		got := roundTrip(t, p)
		if pp, ok := p.(*Publish); ok && pp.Payload != nil && len(pp.Payload) == 0 {
			if g := got.(*Publish); len(g.Payload) != 0 || g.Topic != pp.Topic {
				t.Errorf("publish empty payload mismatch: %+v", g)
			}
			continue
		}
		if !reflect.DeepEqual(got, p) {
			t.Errorf("round trip mismatch:\n got %#v\nwant %#v", got, p)
		}
	}
}

func TestRemainingLengthEncoding(t *testing.T) {
	// Boundary values from section 2.2.3 of the specification.
	for _, n := range []int{0, 127, 128, 16383, 16384, 2097151, 2097152} {
		buf := appendHeader(nil, 0x30, n)
		v, used, err := readRemainingLength(bytes.NewReader(buf[1:]))
		if err != nil || v != n || used != len(buf)-1 {
			t.Errorf("length %d: got %d (%d bytes) err %v", n, v, used, err)
		}
	}
	if _, _, err := readRemainingLength(bytes.NewReader([]byte{0xff, 0xff, 0xff, 0xff, 0x01})); !errors.Is(err, ErrMalformed) {
		t.Errorf("5-byte remaining length must be malformed, got %v", err)
	}
}

func TestPublishSize(t *testing.T) {
	for _, n := range []int{0, 10, 200, 20000} {
		p := &Publish{Topic: "x/y", QoS: 1, PacketID: 1, Payload: make([]byte, n)}
		if got := len(p.Encode(nil)); got != p.Size() {
			t.Errorf("payload %d: Size()=%d, encoded %d", n, p.Size(), got)
		}
	}
}

func TestMalformed(t *testing.T) {
	cases := map[string][]byte{
		"publish qos3":           {0x36, 0x05, 0x00, 0x01, 'a', 0x00, 0x01},
		"publish dup qos0":       {0x38, 0x03, 0x00, 0x01, 'a'},
		"publish packet id 0":    {0x32, 0x05, 0x00, 0x01, 'a', 0x00, 0x00},
		"subscribe bad flags":    {0x80, 0x06, 0x00, 0x01, 0x00, 0x01, 'a', 0x00},
		"subscribe empty":        {0x82, 0x02, 0x00, 0x01},
		"subscribe qos3":         {0x82, 0x06, 0x00, 0x01, 0x00, 0x01, 'a', 0x03},
		"pingreq with body":      {0xc0, 0x01, 0x00},
		"reserved type":          {0xf0, 0x00},
		"truncated string":       {0x30, 0x03, 0x00, 0x05, 'a'},
		"utf8 null char":         {0x30, 0x04, 0x00, 0x02, 'a', 0x00},
		"invalid utf8":           {0x30, 0x04, 0x00, 0x02, 0xc3, 0x28},
		"connect reserved flag":  append([]byte{0x10, 0x0d}, append([]byte{0, 4, 'M', 'Q', 'T', 'T', 4, 0x03, 0, 60}, 0, 1, 'c')...),
		"connect password only":  append([]byte{0x10, 0x0d}, append([]byte{0, 4, 'M', 'Q', 'T', 'T', 4, 0x42, 0, 60}, 0, 1, 'c')...),
		"connect will qos no flag": append([]byte{0x10, 0x0d}, append([]byte{0, 4, 'M', 'Q', 'T', 'T', 4, 0x0a, 0, 60}, 0, 1, 'c')...),
	}
	for name, data := range cases {
		if _, err := ReadPacket(bufio.NewReader(bytes.NewReader(data)), 0); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestProtocolVersion(t *testing.T) {
	c := &Connect{ProtocolName: "MQTT", ProtocolLevel: 5, ClientID: "x", CleanSession: true}
	_, err := ReadPacket(bufio.NewReader(bytes.NewReader(c.Encode(nil))), 0)
	if !errors.Is(err, ErrProtocolVersion) {
		t.Fatalf("MQTT 5 CONNECT: want ErrProtocolVersion, got %v", err)
	}
	c = &Connect{ProtocolName: "MQIsdp", ProtocolLevel: 3, ClientID: "x", CleanSession: true}
	if _, err := ReadPacket(bufio.NewReader(bytes.NewReader(c.Encode(nil))), 0); err != nil {
		t.Fatalf("MQTT 3.1 CONNECT must be accepted: %v", err)
	}
	c = &Connect{ProtocolName: "FOO", ProtocolLevel: 4, ClientID: "x"}
	if _, err := ReadPacket(bufio.NewReader(bytes.NewReader(c.Encode(nil))), 0); !errors.Is(err, ErrProtocolName) {
		t.Fatalf("unknown protocol name: got %v", err)
	}
}

func TestMaxSize(t *testing.T) {
	p := &Publish{Topic: "t", Payload: make([]byte, 1000)}
	_, err := ReadPacket(bufio.NewReader(bytes.NewReader(p.Encode(nil))), 500)
	if !errors.Is(err, ErrPacketTooLarge) {
		t.Fatalf("want ErrPacketTooLarge, got %v", err)
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(byte(0x30), []byte{0, 1, 'a', 'x'})
	f.Add(byte(0x10), (&Connect{ClientID: "c", CleanSession: true}).Encode(nil)[2:])
	f.Add(byte(0x82), []byte{0, 1, 0, 1, '#', 0})
	f.Fuzz(func(t *testing.T, h byte, body []byte) {
		p, err := Decode(h, body)
		if err != nil || p == nil {
			return
		}
		// Whatever decodes must re-encode and decode to the same packet type.
		again, err := ReadPacket(bufio.NewReader(bytes.NewReader(p.Encode(nil))), 0)
		if err != nil && !errors.Is(err, ErrProtocolVersion) {
			t.Fatalf("re-decode of %T failed: %v", p, err)
		}
		if again != nil && again.Type() != p.Type() {
			t.Fatalf("type changed %d -> %d", p.Type(), again.Type())
		}
	})
}
