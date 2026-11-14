// Package packets implements encoding and decoding of MQTT 3.1.1 control
// packets (OASIS Standard, 29 October 2014). MQTT 3.1 ("MQIsdp", level 3)
// CONNECT packets are accepted as well, because the wire format is the same.
package packets

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// Control packet types (MQTT 3.1.1, section 2.2.1).
const (
	CONNECT     byte = 1
	CONNACK     byte = 2
	PUBLISH     byte = 3
	PUBACK      byte = 4
	PUBREC      byte = 5
	PUBREL      byte = 6
	PUBCOMP     byte = 7
	SUBSCRIBE   byte = 8
	SUBACK      byte = 9
	UNSUBSCRIBE byte = 10
	UNSUBACK    byte = 11
	PINGREQ     byte = 12
	PINGRESP    byte = 13
	DISCONNECT  byte = 14
)

// CONNACK return codes (section 3.2.2.3).
const (
	ConnAccepted               byte = 0x00
	ConnRefusedProtocolVersion byte = 0x01
	ConnRefusedIdentifier      byte = 0x02
	ConnRefusedUnavailable     byte = 0x03
	ConnRefusedBadCredentials  byte = 0x04
	ConnRefusedNotAuthorized   byte = 0x05
)

// SubackFailure is the SUBACK return code for a rejected subscription.
const SubackFailure byte = 0x80

// MaxRemainingLength is the largest value the variable length encoding can hold.
const MaxRemainingLength = 268435455

var (
	ErrMalformed       = errors.New("malformed packet")
	ErrPacketTooLarge  = errors.New("packet exceeds maximum size")
	ErrProtocolName    = errors.New("unsupported protocol name")
	ErrInvalidUTF8     = errors.New("invalid UTF-8 string")
	ErrInvalidFlags    = errors.New("invalid fixed header flags")
	ErrUnknownPacket   = errors.New("unknown packet type")
	ErrProtocolVersion = errors.New("unsupported protocol version")
)

// TypeName returns a human readable packet type name.
func TypeName(t byte) string {
	names := [...]string{"RESERVED", "CONNECT", "CONNACK", "PUBLISH", "PUBACK", "PUBREC", "PUBREL",
		"PUBCOMP", "SUBSCRIBE", "SUBACK", "UNSUBSCRIBE", "UNSUBACK", "PINGREQ", "PINGRESP", "DISCONNECT", "RESERVED"}
	if int(t) < len(names) {
		return names[t]
	}
	return "UNKNOWN"
}

// Packet is any MQTT control packet.
type Packet interface {
	Type() byte
	// Encode appends the full wire representation (fixed header included) to dst.
	Encode(dst []byte) []byte
}

// Connect is the CONNECT packet.
type Connect struct {
	ProtocolName  string
	ProtocolLevel byte
	CleanSession  bool
	KeepAlive     uint16
	ClientID      string
	WillFlag      bool
	WillQoS       byte
	WillRetain    bool
	WillTopic     string
	WillMessage   []byte
	UsernameFlag  bool
	Username      string
	PasswordFlag  bool
	Password      []byte
}

// Connack is the CONNACK packet.
type Connack struct {
	SessionPresent bool
	ReturnCode     byte
}

// Publish is the PUBLISH packet.
type Publish struct {
	Dup      bool
	QoS      byte
	Retain   bool
	Topic    string
	PacketID uint16
	Payload  []byte
}

// Ack covers PUBACK, PUBREC, PUBREL, PUBCOMP and UNSUBACK: packets that only
// carry a packet identifier.
type Ack struct {
	Kind     byte
	PacketID uint16
}

// Subscription is one topic filter of a SUBSCRIBE packet.
type Subscription struct {
	Filter string
	QoS    byte
}

// Subscribe is the SUBSCRIBE packet.
type Subscribe struct {
	PacketID      uint16
	Subscriptions []Subscription
}

// Suback is the SUBACK packet.
type Suback struct {
	PacketID    uint16
	ReturnCodes []byte
}

// Unsubscribe is the UNSUBSCRIBE packet.
type Unsubscribe struct {
	PacketID uint16
	Filters  []string
}

// Simple covers PINGREQ, PINGRESP and DISCONNECT, which have no body.
type Simple struct{ Kind byte }

func (*Connect) Type() byte     { return CONNECT }
func (*Connack) Type() byte     { return CONNACK }
func (*Publish) Type() byte     { return PUBLISH }
func (a *Ack) Type() byte       { return a.Kind }
func (*Subscribe) Type() byte   { return SUBSCRIBE }
func (*Suback) Type() byte      { return SUBACK }
func (*Unsubscribe) Type() byte { return UNSUBSCRIBE }
func (s *Simple) Type() byte    { return s.Kind }

// ---------------------------------------------------------------- reading

// ReadPacket reads one control packet. maxSize limits the total packet size
// (fixed header + remaining length); 0 means the protocol maximum.
func ReadPacket(r *bufio.Reader, maxSize int) (Packet, error) {
	h, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	remaining, lenBytes, err := readRemainingLength(r)
	if err != nil {
		return nil, err
	}
	if maxSize > 0 && 1+lenBytes+remaining > maxSize {
		return nil, ErrPacketTooLarge
	}
	body, err := readBody(r, remaining)
	if err != nil {
		return nil, err
	}
	return Decode(h, body)
}

// readBody reads n bytes. Small bodies are allocated at once; large ones grow
// as data actually arrives, so a peer that only *announces* a large packet
// cannot make the server reserve memory for it.
func readBody(r io.Reader, n int) ([]byte, error) {
	const chunk = 64 * 1024
	if n <= chunk {
		body := make([]byte, n)
		if _, err := io.ReadFull(r, body); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		return body, nil
	}
	body := make([]byte, 0, chunk)
	for len(body) < n {
		step := n - len(body)
		if step > chunk {
			step = chunk
		}
		start := len(body)
		body = append(body, make([]byte, step)...)
		if _, err := io.ReadFull(r, body[start:]); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
	}
	return body, nil
}

func readRemainingLength(r io.ByteReader) (value, n int, err error) {
	mult := 1
	for {
		b, err := r.ReadByte()
		if err != nil {
			if err == io.EOF && n > 0 {
				err = io.ErrUnexpectedEOF
			}
			return 0, n, err
		}
		n++
		value += int(b&0x7f) * mult
		if b&0x80 == 0 {
			return value, n, nil
		}
		if n == 4 {
			return 0, n, fmt.Errorf("%w: remaining length exceeds 4 bytes", ErrMalformed)
		}
		mult *= 128
	}
}

// Decode parses a packet from its first fixed-header byte and its body.
func Decode(header byte, body []byte) (Packet, error) {
	kind := header >> 4
	flags := header & 0x0f
	switch kind {
	case PUBLISH:
		return decodePublish(flags, body)
	case PUBREL, SUBSCRIBE, UNSUBSCRIBE:
		if flags != 0x02 {
			return nil, fmt.Errorf("%w: %s flags %#x", ErrInvalidFlags, TypeName(kind), flags)
		}
	case 0, 15:
		return nil, fmt.Errorf("%w: %d", ErrUnknownPacket, kind)
	default:
		if flags != 0 {
			return nil, fmt.Errorf("%w: %s flags %#x", ErrInvalidFlags, TypeName(kind), flags)
		}
	}
	switch kind {
	case CONNECT:
		return decodeConnect(body)
	case CONNACK:
		if len(body) != 2 || body[0]&0xfe != 0 {
			return nil, ErrMalformed
		}
		return &Connack{SessionPresent: body[0]&1 == 1, ReturnCode: body[1]}, nil
	case PUBACK, PUBREC, PUBREL, PUBCOMP, UNSUBACK:
		if len(body) != 2 {
			return nil, ErrMalformed
		}
		return &Ack{Kind: kind, PacketID: binary.BigEndian.Uint16(body)}, nil
	case SUBSCRIBE:
		return decodeSubscribe(body)
	case SUBACK:
		if len(body) < 3 {
			return nil, ErrMalformed
		}
		return &Suback{PacketID: binary.BigEndian.Uint16(body), ReturnCodes: append([]byte(nil), body[2:]...)}, nil
	case UNSUBSCRIBE:
		return decodeUnsubscribe(body)
	case PINGREQ, PINGRESP, DISCONNECT:
		if len(body) != 0 {
			return nil, ErrMalformed
		}
		return &Simple{Kind: kind}, nil
	}
	return nil, fmt.Errorf("%w: %d", ErrUnknownPacket, kind)
}

type decoder struct {
	b   []byte
	err error
}

func (d *decoder) u8() byte {
	if d.err != nil {
		return 0
	}
	if len(d.b) < 1 {
		d.err = ErrMalformed
		return 0
	}
	v := d.b[0]
	d.b = d.b[1:]
	return v
}

func (d *decoder) u16() uint16 {
	if d.err != nil {
		return 0
	}
	if len(d.b) < 2 {
		d.err = ErrMalformed
		return 0
	}
	v := binary.BigEndian.Uint16(d.b)
	d.b = d.b[2:]
	return v
}

func (d *decoder) binary() []byte {
	n := int(d.u16())
	if d.err != nil {
		return nil
	}
	if len(d.b) < n {
		d.err = ErrMalformed
		return nil
	}
	v := d.b[:n:n]
	d.b = d.b[n:]
	return v
}

func (d *decoder) str() string {
	v := d.binary()
	if d.err != nil {
		return ""
	}
	if !ValidUTF8(v) {
		d.err = ErrInvalidUTF8
		return ""
	}
	return string(v)
}

// ValidUTF8 reports whether b is well-formed UTF-8 without U+0000, as
// required for MQTT strings (section 1.5.3).
func ValidUTF8(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for _, c := range b {
		if c == 0 {
			return false
		}
	}
	return true
}

func decodeConnect(body []byte) (*Connect, error) {
	d := &decoder{b: body}
	c := &Connect{}
	c.ProtocolName = d.str()
	c.ProtocolLevel = d.u8()
	flags := d.u8()
	c.KeepAlive = d.u16()
	if d.err != nil {
		return nil, d.err
	}
	switch {
	case c.ProtocolName == "MQTT" && c.ProtocolLevel == 4:
	case c.ProtocolName == "MQIsdp" && c.ProtocolLevel == 3:
	case c.ProtocolName == "MQTT":
		// Section 3.1.2.2: answer with CONNACK 0x01 and close.
		return c, ErrProtocolVersion
	default:
		return nil, ErrProtocolName
	}
	if flags&0x01 != 0 { // reserved flag must be zero (3.1.2.3)
		return nil, fmt.Errorf("%w: reserved connect flag set", ErrMalformed)
	}
	c.CleanSession = flags&0x02 != 0
	c.WillFlag = flags&0x04 != 0
	c.WillQoS = (flags >> 3) & 0x03
	c.WillRetain = flags&0x20 != 0
	c.PasswordFlag = flags&0x40 != 0
	c.UsernameFlag = flags&0x80 != 0
	if !c.WillFlag && (c.WillQoS != 0 || c.WillRetain) {
		return nil, fmt.Errorf("%w: will qos/retain without will flag", ErrMalformed)
	}
	if c.WillQoS > 2 {
		return nil, fmt.Errorf("%w: will qos 3", ErrMalformed)
	}
	if c.PasswordFlag && !c.UsernameFlag && c.ProtocolLevel == 4 {
		return nil, fmt.Errorf("%w: password without username", ErrMalformed)
	}
	c.ClientID = d.str()
	if c.WillFlag {
		c.WillTopic = d.str()
		c.WillMessage = append([]byte(nil), d.binary()...)
	}
	if c.UsernameFlag {
		c.Username = d.str()
	}
	if c.PasswordFlag {
		c.Password = append([]byte(nil), d.binary()...)
	}
	if d.err != nil {
		return nil, d.err
	}
	if len(d.b) != 0 {
		return nil, fmt.Errorf("%w: trailing bytes in CONNECT", ErrMalformed)
	}
	return c, nil
}

func decodePublish(flags byte, body []byte) (*Publish, error) {
	p := &Publish{Dup: flags&0x08 != 0, QoS: (flags >> 1) & 0x03, Retain: flags&0x01 != 0}
	if p.QoS == 3 {
		return nil, fmt.Errorf("%w: publish qos 3", ErrMalformed)
	}
	if p.QoS == 0 && p.Dup {
		return nil, fmt.Errorf("%w: dup flag on qos 0", ErrMalformed)
	}
	d := &decoder{b: body}
	p.Topic = d.str()
	if p.QoS > 0 {
		p.PacketID = d.u16()
		if d.err == nil && p.PacketID == 0 {
			return nil, fmt.Errorf("%w: packet id 0", ErrMalformed)
		}
	}
	if d.err != nil {
		return nil, d.err
	}
	p.Payload = d.b
	return p, nil
}

func decodeSubscribe(body []byte) (*Subscribe, error) {
	d := &decoder{b: body}
	s := &Subscribe{PacketID: d.u16()}
	if d.err == nil && s.PacketID == 0 {
		return nil, fmt.Errorf("%w: packet id 0", ErrMalformed)
	}
	for d.err == nil && len(d.b) > 0 {
		f := d.str()
		q := d.u8()
		if d.err != nil {
			break
		}
		if q > 2 { // upper 6 bits reserved, qos 3 invalid
			return nil, fmt.Errorf("%w: requested qos byte %#x", ErrMalformed, q)
		}
		s.Subscriptions = append(s.Subscriptions, Subscription{Filter: f, QoS: q})
	}
	if d.err != nil {
		return nil, d.err
	}
	if len(s.Subscriptions) == 0 {
		return nil, fmt.Errorf("%w: subscribe without filters", ErrMalformed)
	}
	return s, nil
}

func decodeUnsubscribe(body []byte) (*Unsubscribe, error) {
	d := &decoder{b: body}
	u := &Unsubscribe{PacketID: d.u16()}
	if d.err == nil && u.PacketID == 0 {
		return nil, fmt.Errorf("%w: packet id 0", ErrMalformed)
	}
	for d.err == nil && len(d.b) > 0 {
		f := d.str()
		if d.err == nil {
			u.Filters = append(u.Filters, f)
		}
	}
	if d.err != nil {
		return nil, d.err
	}
	if len(u.Filters) == 0 {
		return nil, fmt.Errorf("%w: unsubscribe without filters", ErrMalformed)
	}
	return u, nil
}

// ---------------------------------------------------------------- writing

func appendHeader(dst []byte, header byte, remaining int) []byte {
	dst = append(dst, header)
	for {
		b := byte(remaining % 128)
		remaining /= 128
		if remaining > 0 {
			b |= 0x80
		}
		dst = append(dst, b)
		if remaining == 0 {
			return dst
		}
	}
}

func appendU16(dst []byte, v uint16) []byte { return append(dst, byte(v>>8), byte(v)) }

func appendBytes(dst, b []byte) []byte {
	dst = appendU16(dst, uint16(len(b)))
	return append(dst, b...)
}

func appendString(dst []byte, s string) []byte {
	dst = appendU16(dst, uint16(len(s)))
	return append(dst, s...)
}

func (c *Connect) Encode(dst []byte) []byte {
	name, level := c.ProtocolName, c.ProtocolLevel
	if name == "" {
		name, level = "MQTT", 4
	}
	n := 2 + len(name) + 4 + 2 + len(c.ClientID)
	var flags byte
	if c.CleanSession {
		flags |= 0x02
	}
	if c.WillFlag {
		flags |= 0x04 | (c.WillQoS&3)<<3
		if c.WillRetain {
			flags |= 0x20
		}
		n += 4 + len(c.WillTopic) + len(c.WillMessage)
	}
	if c.UsernameFlag {
		flags |= 0x80
		n += 2 + len(c.Username)
	}
	if c.PasswordFlag {
		flags |= 0x40
		n += 2 + len(c.Password)
	}
	dst = appendHeader(dst, CONNECT<<4, n)
	dst = appendString(dst, name)
	dst = append(dst, level, flags)
	dst = appendU16(dst, c.KeepAlive)
	dst = appendString(dst, c.ClientID)
	if c.WillFlag {
		dst = appendString(dst, c.WillTopic)
		dst = appendBytes(dst, c.WillMessage)
	}
	if c.UsernameFlag {
		dst = appendString(dst, c.Username)
	}
	if c.PasswordFlag {
		dst = appendBytes(dst, c.Password)
	}
	return dst
}

func (c *Connack) Encode(dst []byte) []byte {
	var sp byte
	if c.SessionPresent {
		sp = 1
	}
	dst = appendHeader(dst, CONNACK<<4, 2)
	return append(dst, sp, c.ReturnCode)
}

// Size returns the number of bytes Encode will produce.
func (p *Publish) Size() int {
	rem := 2 + len(p.Topic) + len(p.Payload)
	if p.QoS > 0 {
		rem += 2
	}
	n := 2
	for v := rem; v >= 128; v /= 128 {
		n++
	}
	return n + rem
}

func (p *Publish) Encode(dst []byte) []byte {
	h := PUBLISH<<4 | (p.QoS&3)<<1
	if p.Dup {
		h |= 0x08
	}
	if p.Retain {
		h |= 0x01
	}
	rem := 2 + len(p.Topic) + len(p.Payload)
	if p.QoS > 0 {
		rem += 2
	}
	dst = appendHeader(dst, h, rem)
	dst = appendString(dst, p.Topic)
	if p.QoS > 0 {
		dst = appendU16(dst, p.PacketID)
	}
	return append(dst, p.Payload...)
}

func (a *Ack) Encode(dst []byte) []byte {
	h := a.Kind << 4
	if a.Kind == PUBREL {
		h |= 0x02
	}
	dst = appendHeader(dst, h, 2)
	return appendU16(dst, a.PacketID)
}

func (s *Subscribe) Encode(dst []byte) []byte {
	n := 2
	for _, sub := range s.Subscriptions {
		n += 3 + len(sub.Filter)
	}
	dst = appendHeader(dst, SUBSCRIBE<<4|0x02, n)
	dst = appendU16(dst, s.PacketID)
	for _, sub := range s.Subscriptions {
		dst = appendString(dst, sub.Filter)
		dst = append(dst, sub.QoS)
	}
	return dst
}

func (s *Suback) Encode(dst []byte) []byte {
	dst = appendHeader(dst, SUBACK<<4, 2+len(s.ReturnCodes))
	dst = appendU16(dst, s.PacketID)
	return append(dst, s.ReturnCodes...)
}

func (u *Unsubscribe) Encode(dst []byte) []byte {
	n := 2
	for _, f := range u.Filters {
		n += 2 + len(f)
	}
	dst = appendHeader(dst, UNSUBSCRIBE<<4|0x02, n)
	dst = appendU16(dst, u.PacketID)
	for _, f := range u.Filters {
		dst = appendString(dst, f)
	}
	return dst
}

func (s *Simple) Encode(dst []byte) []byte { return appendHeader(dst, s.Kind<<4, 0) }
