package wire

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// DiameterAVP is one decoded AVP. Secret AVPs have Masked set and no value.
type DiameterAVP struct {
	Code     uint32        `json:"code"`
	Vendor   uint32        `json:"vendor,omitempty"`
	Flags    uint8         `json:"flags"`
	Name     string        `json:"name"`
	Type     string        `json:"type"`
	Value    string        `json:"value,omitempty"`
	Masked   bool          `json:"masked,omitempty"`
	Children []DiameterAVP `json:"children,omitempty"`
}

// DiameterMessage is a decoded Diameter message (RFC 6733 §3).
type DiameterMessage struct {
	Length     int
	Flags      uint8
	Request    bool
	Proxiable  bool
	Error      bool
	Retransmit bool
	Command    uint32
	// Short is the command abbreviation (MAR, MAA, AAR, ...).
	Short    string
	LongName string
	App      uint32
	AppName  string
	HopByHop uint32
	EndToEnd uint32
	AVPs     []DiameterAVP

	SessionID          string
	OriginHost         string
	OriginRealm        string
	DestHost           string
	DestRealm          string
	ResultCode         uint32
	ExperimentalResult uint32
	UserName           string
	PublicIdentities   []string
	ServerName         string
	FramedIP           string
	SubscriptionIDs    []string
	ServerAssignment   string
	AuthScheme         string
	AuthItems          int
}

const diameterHeaderLen = 20

// maxDiameter bounds one message; larger lengths are treated as garbage.
const maxDiameter = 1 << 20

func plausibleDiameter(b []byte, strict bool) (int, bool) {
	if len(b) < diameterHeaderLen || b[0] != 1 {
		return 0, false
	}
	n := int(b[1])<<16 | int(b[2])<<8 | int(b[3])
	if n < diameterHeaderLen || n > maxDiameter || n%4 != 0 || b[4]&0x0f != 0 {
		return 0, false
	}
	if strict {
		// Looking for a message boundary inside arbitrary bytes: demand a
		// known command, a modest size and a sane first AVP.
		cmd := uint32(b[5])<<16 | uint32(b[6])<<8 | uint32(b[7])
		if _, ok := cmdDict[cmd]; !ok || n > 1<<16 {
			return 0, false
		}
		if len(b) >= 28 && n > diameterHeaderLen {
			al := int(b[25])<<16 | int(b[26])<<8 | int(b[27])
			if al < 8 || al > n-diameterHeaderLen {
				return 0, false
			}
		}
	}
	return n, true
}

// DiameterFrame finds the end of the Diameter message at the start of a
// stream buffer.
func DiameterFrame(b []byte) (n int, complete bool, err error) {
	if len(b) < diameterHeaderLen {
		if len(b) > 0 && b[0] != 1 {
			return 0, false, errors.New("not a Diameter header")
		}
		return 0, false, nil
	}
	n, ok := plausibleDiameter(b, false)
	if !ok {
		return 0, false, errors.New("not a Diameter header")
	}
	if len(b) < n {
		return 0, false, nil
	}
	return n, true, nil
}

// FindDiameterStart returns the offset of the first plausible Diameter
// header (of a known command) at or after from, or -1.
func FindDiameterStart(b []byte, from int) int {
	for i := from; i+diameterHeaderLen <= len(b); i++ {
		if b[i] != 1 {
			continue
		}
		if _, ok := plausibleDiameter(b[i:], true); ok {
			return i
		}
	}
	return -1
}

// LooksLikeDiameter reports whether b starts with a plausible header.
func LooksLikeDiameter(b []byte) bool {
	_, ok := plausibleDiameter(b, true)
	return ok
}

type rawAVP struct {
	code, vendor uint32
	flags        uint8
	hdr, start   int // offset of the AVP and of its data in the message
	data         []byte
}

func iterAVPs(b []byte, base int, fn func(a rawAVP) error) error {
	for off := 0; off < len(b); {
		if off+8 > len(b) {
			return errors.New("truncated AVP header")
		}
		code := binary.BigEndian.Uint32(b[off : off+4])
		flags := b[off+4]
		l := int(b[off+5])<<16 | int(b[off+6])<<8 | int(b[off+7])
		hl := 8
		var vendor uint32
		if flags&0x80 != 0 {
			if off+12 > len(b) {
				return errors.New("truncated AVP header")
			}
			vendor = binary.BigEndian.Uint32(b[off+8 : off+12])
			hl = 12
		}
		if l < hl || off+l > len(b) {
			return fmt.Errorf("AVP %d has a bad length %d", code, l)
		}
		if err := fn(rawAVP{code: code, vendor: vendor, flags: flags, hdr: base + off, start: base + off + hl, data: b[off+hl : off+l]}); err != nil {
			return err
		}
		off += (l + 3) &^ 3
	}
	return nil
}

// ParseDiameter decodes a Diameter message. Secret AVPs are not decoded.
func ParseDiameter(b []byte) (*DiameterMessage, error) {
	n, ok := plausibleDiameter(b, false)
	if !ok || n > len(b) {
		return nil, errors.New("not a Diameter message")
	}
	b = b[:n]
	m := &DiameterMessage{Length: n, Flags: b[4]}
	m.Request = b[4]&0x80 != 0
	m.Proxiable = b[4]&0x40 != 0
	m.Error = b[4]&0x20 != 0
	m.Retransmit = b[4]&0x10 != 0
	m.Command = uint32(b[5])<<16 | uint32(b[6])<<8 | uint32(b[7])
	m.App = binary.BigEndian.Uint32(b[8:12])
	m.HopByHop = binary.BigEndian.Uint32(b[12:16])
	m.EndToEnd = binary.BigEndian.Uint32(b[16:20])
	m.AppName = AppName(m.App)
	if c, ok := cmdDict[m.Command]; ok {
		m.LongName = c.long
		if m.Request {
			m.Short = c.req
		} else {
			m.Short = c.ans
		}
	} else {
		m.Short = fmt.Sprintf("cmd-%d", m.Command)
		if m.Request {
			m.Short += "-R"
		} else {
			m.Short += "-A"
		}
	}
	avps, err := decodeAVPs(b[diameterHeaderLen:], diameterHeaderLen, m, 0)
	m.AVPs = avps
	if err != nil {
		return m, err
	}
	return m, nil
}

func decodeAVPs(b []byte, base int, m *DiameterMessage, depth int) ([]DiameterAVP, error) {
	out := []DiameterAVP{}
	err := iterAVPs(b, base, func(r rawAVP) error {
		def, known := avpDict[avpKey{r.vendor, r.code}]
		a := DiameterAVP{Code: r.code, Vendor: r.vendor, Flags: r.flags, Name: def.name, Type: def.typ}
		if !known {
			a.Name = fmt.Sprintf("AVP %d", r.code)
			if r.vendor != 0 {
				a.Name += fmt.Sprintf(" (vendor %d)", r.vendor)
			}
		}
		switch {
		case def.secret:
			a.Masked = true
			a.Value = fmt.Sprintf("(hidden, %d bytes)", len(r.data))
		case def.typ == tGrouped && depth < 8:
			ch, err := decodeAVPs(r.data, r.start, m, depth+1)
			a.Children = ch
			if err != nil {
				return err
			}
		default:
			a.Value = renderAVP(def, r.data)
		}
		summarize(m, r, a, depth)
		out = append(out, a)
		return nil
	})
	return out, err
}

func summarize(m *DiameterMessage, r rawAVP, a DiameterAVP, depth int) {
	str := func() string { return string(r.data) }
	u32 := func() uint32 {
		if len(r.data) == 4 {
			return binary.BigEndian.Uint32(r.data)
		}
		return 0
	}
	switch {
	case r.vendor == 0 && r.code == 263 && depth == 0:
		m.SessionID = str()
	case r.vendor == 0 && r.code == 264 && depth == 0:
		m.OriginHost = str()
	case r.vendor == 0 && r.code == 296 && depth == 0:
		m.OriginRealm = str()
	case r.vendor == 0 && r.code == 293 && depth == 0:
		m.DestHost = str()
	case r.vendor == 0 && r.code == 283 && depth == 0:
		m.DestRealm = str()
	case r.vendor == 0 && r.code == 268 && depth == 0:
		m.ResultCode = u32()
	case r.vendor == 0 && r.code == 298:
		m.ExperimentalResult = u32()
	case r.vendor == 0 && r.code == 1 && depth == 0:
		m.UserName = str()
	case r.vendor == Vendor3GPP && r.code == 601:
		m.PublicIdentities = append(m.PublicIdentities, str())
	case r.vendor == Vendor3GPP && r.code == 602 && depth == 0:
		m.ServerName = str()
	case r.vendor == 0 && r.code == 8:
		m.FramedIP = a.Value
	case r.vendor == 0 && r.code == 444:
		m.SubscriptionIDs = append(m.SubscriptionIDs, str())
	case r.vendor == Vendor3GPP && r.code == 614:
		m.ServerAssignment = a.Value
	case r.vendor == Vendor3GPP && r.code == 608:
		m.AuthScheme = str()
	case r.vendor == Vendor3GPP && r.code == 612:
		m.AuthItems++
	case r.vendor == Vendor3GPP && r.code == 701: // Sh MSISDN, TBCD
		m.SubscriptionIDs = append(m.SubscriptionIDs, tbcd(r.data))
	}
}

func renderAVP(def avpDef, d []byte) string {
	switch def.typ {
	case tU32, tI32:
		if len(d) == 4 {
			v := binary.BigEndian.Uint32(d)
			if def.typ == tI32 {
				return strconv.Itoa(int(int32(v)))
			}
			return strconv.FormatUint(uint64(v), 10)
		}
	case tEnum:
		if len(d) == 4 {
			v := binary.BigEndian.Uint32(d)
			if n, ok := def.enum[v]; ok {
				return fmt.Sprintf("%s (%d)", n, v)
			}
			return strconv.FormatUint(uint64(v), 10)
		}
	case tU64:
		if len(d) == 8 {
			return strconv.FormatUint(binary.BigEndian.Uint64(d), 10)
		}
	case tI64:
		if len(d) == 8 {
			return strconv.FormatInt(int64(binary.BigEndian.Uint64(d)), 10)
		}
	case tTime:
		if len(d) == 4 {
			// NTP epoch (1900) to Unix epoch.
			secs := int64(binary.BigEndian.Uint32(d)) - 2208988800
			return time.Unix(secs, 0).UTC().Format(time.RFC3339)
		}
	case tAddr:
		if len(d) == 6 && binary.BigEndian.Uint16(d) == 1 {
			return netip.AddrFrom4([4]byte(d[2:6])).String()
		}
		if len(d) == 18 && binary.BigEndian.Uint16(d) == 2 {
			return netip.AddrFrom16([16]byte(d[2:18])).String()
		}
		// Family 8 is E.164: the digits follow as ASCII (SMSC-Address).
		if len(d) > 2 && binary.BigEndian.Uint16(d) == 8 && digitsOnly(d[2:]) {
			return string(d[2:])
		}
	case tIPv4:
		if len(d) == 4 {
			return netip.AddrFrom4([4]byte(d)).String()
		}
	}
	return printable(d)
}

// printable renders text as text and anything else as hex.
func printable(d []byte) string {
	if utf8.Valid(d) {
		ok := true
		for _, r := range string(d) {
			if r < 0x20 && r != '\n' && r != '\r' && r != '\t' {
				ok = false
				break
			}
		}
		if ok {
			return string(d)
		}
	}
	if len(d) > 512 {
		return "0x" + hex.EncodeToString(d[:512]) + "…"
	}
	return "0x" + hex.EncodeToString(d)
}

func tbcd(d []byte) string {
	var sb strings.Builder
	for _, b := range d {
		for _, n := range []byte{b & 0x0f, b >> 4} {
			if n < 10 {
				sb.WriteByte('0' + n)
			}
		}
	}
	return sb.String()
}

// DiameterMaskRanges returns the byte ranges of secret AVP data in a
// Diameter message. If the message can't be walked completely, everything
// after the header is returned (masking errs on the side of hiding).
func DiameterMaskRanges(b []byte) []Range {
	n, ok := plausibleDiameter(b, false)
	if !ok || n > len(b) {
		return []Range{{Off: 0, Len: len(b)}}
	}
	var out []Range
	var walk func(d []byte, base, depth int) error
	walk = func(d []byte, base, depth int) error {
		return iterAVPs(d, base, func(r rawAVP) error {
			def := avpDict[avpKey{r.vendor, r.code}]
			switch {
			case def.secret:
				out = append(out, Range{Off: r.start, Len: len(r.data)})
			case def.typ == tGrouped && depth < 8:
				return walk(r.data, r.start, depth+1)
			}
			return nil
		})
	}
	if err := walk(b[diameterHeaderLen:n], diameterHeaderLen, 0); err != nil {
		return []Range{{Off: diameterHeaderLen, Len: len(b) - diameterHeaderLen}}
	}
	return out
}

// digitsOnly reports whether d is a non-empty run of ASCII digits.
func digitsOnly(d []byte) bool {
	for _, c := range d {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(d) > 0
}
