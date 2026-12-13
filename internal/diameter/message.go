package diameter

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// Command flag bits (RFC 6733 §3).
const (
	FlagRequest       uint8 = 0x80 // R
	FlagProxiable     uint8 = 0x40 // P
	FlagError         uint8 = 0x20 // E
	FlagRetransmitted uint8 = 0x10 // T
)

// HeaderLen is the size of the Diameter message header.
const HeaderLen = 20

// DefaultMaxMessageSize bounds a message read from a peer (64 KiB: far
// above any credit-control message, small enough to refuse junk early).
const DefaultMaxMessageSize = 64 << 10

// Message is one Diameter message.
type Message struct {
	Flags    uint8
	Code     uint32 // command code (24 bits)
	AppID    uint32
	HopByHop uint32
	EndToEnd uint32
	AVPs     []AVP
}

// IsRequest reports whether the R bit is set.
func (m *Message) IsRequest() bool { return m.Flags&FlagRequest != 0 }

// Name is the short command name ("CCR", "DWA").
func (m *Message) Name() string { return CommandName(m.Code, m.IsRequest()) }

// Find returns the first top-level AVP with this code and vendor.
func (m *Message) Find(code, vendor uint32) (AVP, bool) { return Find(m.AVPs, code, vendor) }

// FindAll returns every top-level AVP with this code and vendor.
func (m *Message) FindAll(code, vendor uint32) []AVP { return FindAll(m.AVPs, code, vendor) }

// Add appends AVPs and returns the message.
func (m *Message) Add(avps ...AVP) *Message {
	m.AVPs = append(m.AVPs, avps...)
	return m
}

// SessionID returns the Session-Id, or "".
func (m *Message) SessionID() string {
	if a, ok := m.Find(CodeSessionID, 0); ok {
		return a.String()
	}
	return ""
}

// ResultCode returns the Result-Code, falling back to the
// Experimental-Result-Code inside Experimental-Result; ok is false when
// neither is present.
func (m *Message) ResultCode() (code uint32, ok bool) {
	if a, found := m.Find(CodeResultCode, 0); found {
		if v, err := a.Unsigned32(); err == nil {
			return v, true
		}
	}
	if a, found := m.Find(CodeExperimentalResult, 0); found {
		if kids, err := a.Grouped(); err == nil {
			if c, found := Find(kids, CodeExperimentalResultCode, 0); found {
				if v, err := c.Unsigned32(); err == nil {
					return v, true
				}
			}
		}
	}
	return 0, false
}

// String gives a one-line summary for logs (never the AVP values).
func (m *Message) String() string {
	return fmt.Sprintf("%s app=%d hbh=%#x e2e=%#x avps=%d", m.Name(), m.AppID, m.HopByHop, m.EndToEnd, len(m.AVPs))
}

// Errors returned when framing or decoding messages.
var (
	ErrShortMessage   = errors.New("diameter: message shorter than its header")
	ErrBadVersion     = errors.New("diameter: unsupported protocol version")
	ErrMessageLength  = errors.New("diameter: invalid message length")
	ErrMessageTooLong = errors.New("diameter: message exceeds the size limit")
)

// Encode serialises the message.
func (m *Message) Encode() ([]byte, error) {
	body := EncodeAVPs(m.AVPs)
	total := HeaderLen + len(body)
	if total > 0xffffff {
		return nil, ErrMessageTooLong
	}
	if m.Code > 0xffffff {
		return nil, fmt.Errorf("diameter: command code %d does not fit 24 bits", m.Code)
	}
	b := make([]byte, HeaderLen, total)
	b[0] = 1
	b[1], b[2], b[3] = byte(total>>16), byte(total>>8), byte(total)
	b[4] = m.Flags
	b[5], b[6], b[7] = byte(m.Code>>16), byte(m.Code>>8), byte(m.Code)
	binary.BigEndian.PutUint32(b[8:], m.AppID)
	binary.BigEndian.PutUint32(b[12:], m.HopByHop)
	binary.BigEndian.PutUint32(b[16:], m.EndToEnd)
	return append(b, body...), nil
}

// DecodeHeader parses the 20-byte header; it returns the message (without
// AVPs) and the total length announced.
func DecodeHeader(h []byte) (*Message, int, error) {
	if len(h) < HeaderLen {
		return nil, 0, ErrShortMessage
	}
	if h[0] != 1 {
		return nil, 0, ErrBadVersion
	}
	l := int(h[1])<<16 | int(h[2])<<8 | int(h[3])
	if l < HeaderLen || l%4 != 0 {
		return nil, l, ErrMessageLength
	}
	m := &Message{
		Flags:    h[4],
		Code:     uint32(h[5])<<16 | uint32(h[6])<<8 | uint32(h[7]),
		AppID:    binary.BigEndian.Uint32(h[8:]),
		HopByHop: binary.BigEndian.Uint32(h[12:]),
		EndToEnd: binary.BigEndian.Uint32(h[16:]),
	}
	return m, l, nil
}

// Decode parses one complete message. When the header is valid but an
// AVP is not, it returns the message with the AVPs decoded so far and an
// *AVPError, so a server can still answer the request.
func Decode(b []byte) (*Message, error) {
	m, l, err := DecodeHeader(b)
	if err != nil {
		return nil, err
	}
	if l != len(b) {
		return nil, ErrMessageLength
	}
	avps, err := DecodeAVPs(b[HeaderLen:])
	m.AVPs = avps
	if err != nil {
		var ae *AVPError
		if errors.As(err, &ae) {
			ae.Offset += HeaderLen
		}
		return m, err
	}
	return m, nil
}

// ReadMessage reads one message from r. max bounds the message size
// (0: DefaultMaxMessageSize). Framing errors leave the stream unusable;
// an *AVPError means the framing was fine and the stream can go on.
func ReadMessage(r io.Reader, max int) (*Message, error) {
	if max <= 0 {
		max = DefaultMaxMessageSize
	}
	var h [HeaderLen]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	_, l, err := DecodeHeader(h[:])
	if err != nil {
		return nil, err
	}
	if l > max {
		return nil, fmt.Errorf("%w (%d > %d bytes)", ErrMessageTooLong, l, max)
	}
	b := make([]byte, l)
	copy(b, h[:])
	if _, err := io.ReadFull(r, b[HeaderLen:]); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return Decode(b)
}

// WriteMessage encodes m and writes it in one call.
func WriteMessage(w io.Writer, m *Message) error {
	b, err := m.Encode()
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// IDs hands out hop-by-hop and end-to-end identifiers (RFC 6733 §3): a
// random start for hop-by-hop, and end-to-end identifiers whose high 12
// bits come from the clock and low 20 bits from a counter.
type IDs struct {
	hbh atomic.Uint32
	e2e atomic.Uint32
}

// NewIDs seeds a generator.
func NewIDs() *IDs {
	var seed [8]byte
	_, _ = rand.Read(seed[:])
	g := &IDs{}
	g.hbh.Store(binary.BigEndian.Uint32(seed[:4]))
	now := uint32(time.Now().Unix())
	g.e2e.Store((now&0xfff)<<20 | binary.BigEndian.Uint32(seed[4:])&0xfffff)
	return g
}

// HopByHop returns the next hop-by-hop identifier.
func (g *IDs) HopByHop() uint32 { return g.hbh.Add(1) }

// EndToEnd returns the next end-to-end identifier.
func (g *IDs) EndToEnd() uint32 { return g.e2e.Add(1) }

// NewRequest builds a request for code and app with the R bit (and the P
// bit when proxiable) set. Identifiers are filled in when it is sent.
func NewRequest(code, appID uint32, proxiable bool, avps ...AVP) *Message {
	f := FlagRequest
	if proxiable {
		f |= FlagProxiable
	}
	return &Message{Flags: f, Code: code, AppID: appID, AVPs: avps}
}

// NewAnswer builds the answer to req: same command, application and
// identifiers, the P bit copied, the E bit set for protocol errors
// (3xxx). It carries the request's Session-Id (first, as RFC 6733 §8.8
// asks), then Result-Code; the caller adds Origin-Host, Origin-Realm and
// the rest.
func NewAnswer(req *Message, resultCode uint32) *Message {
	a := &Message{
		Flags:    req.Flags & FlagProxiable,
		Code:     req.Code,
		AppID:    req.AppID,
		HopByHop: req.HopByHop,
		EndToEnd: req.EndToEnd,
	}
	if IsProtocolError(resultCode) {
		a.Flags |= FlagError
	}
	if s, ok := req.Find(CodeSessionID, 0); ok {
		a.AVPs = append(a.AVPs, UTF8String(CodeSessionID, s.String()))
	}
	a.AVPs = append(a.AVPs, Unsigned32(CodeResultCode, resultCode))
	return a
}
