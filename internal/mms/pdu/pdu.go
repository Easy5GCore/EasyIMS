// Package pdu encodes and decodes the MMS PDUs EasyIMS handles itself
// (OMA-MMS-ENC 1.2/1.3 in the WSP binary encoding of WAP-230-WSP): the
// MMS phone gateway (MM1) reads the headers of what phones send (message type,
// transaction, sender, recipients) and answers refusals with an
// m-send-conf; the GUI's test tool builds an m-send-req; the SMS trace
// and the lab tools read the WAP Push that carries an m-notification-ind.
//
// It is deliberately small: the MMSC (VectorCore MMSC) does the full job.
package pdu

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Message types (X-Mms-Message-Type, OMA-MMS-ENC §7.3.30).
const (
	TypeSendReq         byte = 0x80
	TypeSendConf        byte = 0x81
	TypeNotificationInd byte = 0x82
	TypeNotifyRespInd   byte = 0x83
	TypeRetrieveConf    byte = 0x84
	TypeAcknowledgeInd  byte = 0x85
	TypeDeliveryInd     byte = 0x86
	TypeReadRecInd      byte = 0x87
	TypeReadOrigInd     byte = 0x88
	TypeForwardReq      byte = 0x89
	TypeForwardConf     byte = 0x8A
)

// Header fields (OMA-MMS-ENC §7.4, the assigned numbers without the high bit).
const (
	fBcc             = 0x01
	fCc              = 0x02
	fContentLocation = 0x03
	fContentType     = 0x04
	fDate            = 0x05
	fDeliveryReport  = 0x06
	fExpiry          = 0x08
	fFrom            = 0x09
	fMessageClass    = 0x0A
	fMessageID       = 0x0B
	fMessageType     = 0x0C
	fMMSVersion      = 0x0D
	fMessageSize     = 0x0E
	fReadReport      = 0x10
	fResponseStatus  = 0x12
	fResponseText    = 0x13
	fStatus          = 0x15
	fSubject         = 0x16
	fTo              = 0x17
	fTransactionID   = 0x18
	fRetrieveStatus  = 0x19
)

// Response statuses (X-Mms-Response-Status, OMA-MMS-ENC §7.3.48).
const (
	StatusOK                          byte = 0x80
	StatusTransientFailure            byte = 0xC0
	StatusTransientNetworkProblem     byte = 0xC3
	StatusPermanentFailure            byte = 0xE0
	StatusPermanentServiceDenied      byte = 0xE1
	StatusPermanentFormatCorrupt      byte = 0xE2
	StatusPermanentAddressUnresolved  byte = 0xE3
	StatusPermanentContentNotAccepted byte = 0xE5
)

// MMS version 1.2, which EasyIMS writes (0x92: major 1, minor 2).
const version12 byte = 0x92

// TypeName names a message type.
func TypeName(t byte) string {
	if n, ok := typeNames[t]; ok {
		return n
	}
	return fmt.Sprintf("type %#02x", t)
}

var typeNames = map[byte]string{
	TypeSendReq: "m-send-req", TypeSendConf: "m-send-conf", TypeNotificationInd: "m-notification-ind",
	TypeNotifyRespInd: "m-notifyresp-ind", TypeRetrieveConf: "m-retrieve-conf", TypeAcknowledgeInd: "m-acknowledge-ind",
	TypeDeliveryInd: "m-delivery-ind", TypeReadRecInd: "m-read-rec-ind", TypeReadOrigInd: "m-read-orig-ind",
	TypeForwardReq: "m-forward-req", TypeForwardConf: "m-forward-conf",
}

// StatusName names a response status.
func StatusName(s byte) string {
	switch s {
	case StatusOK:
		return "Ok"
	case StatusTransientFailure:
		return "Error-transient-failure"
	case StatusTransientNetworkProblem:
		return "Error-transient-network-problem"
	case StatusPermanentFailure:
		return "Error-permanent-failure"
	case StatusPermanentServiceDenied:
		return "Error-permanent-service-denied"
	case StatusPermanentFormatCorrupt:
		return "Error-permanent-message-format-corrupt"
	case StatusPermanentAddressUnresolved:
		return "Error-permanent-sending-address-unresolved"
	case StatusPermanentContentNotAccepted:
		return "Error-permanent-content-not-accepted"
	}
	return fmt.Sprintf("status %#02x", s)
}

// Part is one body part of a multipart message.
type Part struct {
	// ContentType is the media type with its parameters, such as
	// "text/plain; charset=utf-8" or "image/png".
	ContentType string
	// Location is the part's Content-Location (its file name).
	Location  string
	ContentID string
	Data      []byte
}

// PDU is an MMS PDU's headers and, for multipart messages, its parts.
type PDU struct {
	Type          byte
	TransactionID string
	Version       string
	// From is the sender; blank with FromInsert for the insert-address
	// token (the network fills the sender in).
	From       string
	FromInsert bool
	To, Cc     []string
	Bcc        []string
	Subject    string
	MessageID  string
	// ContentLocation is where the message is fetched (notification).
	ContentLocation string
	MessageSize     int64
	MessageClass    string
	// Expiry is relative (Expiry > 0) or absolute (ExpiryAt).
	Expiry         time.Duration
	ExpiryAt       time.Time
	Date           time.Time
	ResponseStatus byte
	ResponseText   string
	Status         byte
	DeliveryReport bool
	ReadReport     bool
	ContentType    string
	Parts          []Part
	// Body is the raw body after the headers.
	Body []byte
}

// Recipients are To, Cc and Bcc together.
func (p *PDU) Recipients() []string {
	out := make([]string, 0, len(p.To)+len(p.Cc)+len(p.Bcc))
	out = append(out, p.To...)
	out = append(out, p.Cc...)
	return append(out, p.Bcc...)
}

// ErrShort means the PDU ended in the middle of a value.
var ErrShort = errors.New("mms pdu: truncated")

// Decode reads an MMS PDU: its headers up to Content-Type, and the parts
// of a multipart body.
func Decode(b []byte) (*PDU, error) {
	r := &reader{b: b}
	p := &PDU{}
	for r.pos < len(r.b) {
		h := r.b[r.pos]
		r.pos++
		if h < 0x80 {
			// An application header (Token-text: Application-specific-value).
			r.pos--
			if _, err := r.text(); err != nil {
				return p, err
			}
			if _, err := r.text(); err != nil {
				return p, err
			}
			continue
		}
		var err error
		switch h & 0x7F {
		case fMessageType:
			p.Type, err = r.octet()
		case fTransactionID:
			p.TransactionID, err = r.text()
		case fMMSVersion:
			var v byte
			if v, err = r.octet(); err == nil {
				p.Version = fmt.Sprintf("%d.%d", (v&0x70)>>4, v&0x0F)
			}
		case fFrom:
			p.From, p.FromInsert, err = r.from()
		case fTo:
			var a string
			if a, err = r.encodedString(); err == nil {
				p.To = append(p.To, a)
			}
		case fCc:
			var a string
			if a, err = r.encodedString(); err == nil {
				p.Cc = append(p.Cc, a)
			}
		case fBcc:
			var a string
			if a, err = r.encodedString(); err == nil {
				p.Bcc = append(p.Bcc, a)
			}
		case fSubject:
			p.Subject, err = r.encodedString()
		case fMessageID:
			p.MessageID, err = r.text()
		case fContentLocation:
			p.ContentLocation, err = r.text()
		case fMessageSize:
			var n uint64
			if n, err = r.integer(); err == nil {
				p.MessageSize = int64(n)
			}
		case fMessageClass:
			if r.pos < len(r.b) && r.b[r.pos] >= 0x80 {
				var c byte
				if c, err = r.octet(); err == nil {
					p.MessageClass = map[byte]string{0x80: "Personal", 0x81: "Advertisement", 0x82: "Informational", 0x83: "Auto"}[c]
				}
			} else {
				p.MessageClass, err = r.text()
			}
		case fExpiry:
			err = r.expiry(p)
		case fDate:
			var n uint64
			if n, err = r.integer(); err == nil {
				p.Date = time.Unix(int64(n), 0).UTC()
			}
		case fResponseStatus:
			p.ResponseStatus, err = r.octet()
		case fResponseText:
			p.ResponseText, err = r.encodedString()
		case fStatus, fRetrieveStatus:
			p.Status, err = r.octet()
		case fDeliveryReport:
			var v byte
			if v, err = r.octet(); err == nil {
				p.DeliveryReport = v == 0x80
			}
		case fReadReport:
			var v byte
			if v, err = r.octet(); err == nil {
				p.ReadReport = v == 0x80
			}
		case fContentType:
			// The last header: the body follows.
			if p.ContentType, err = r.contentType(); err != nil {
				return p, err
			}
			p.Body = r.b[r.pos:]
			if strings.HasPrefix(p.ContentType, "application/vnd.wap.multipart.") {
				p.Parts, err = decodeMultipart(p.Body)
			}
			return p, err
		default:
			err = r.skip()
		}
		if err != nil {
			return p, fmt.Errorf("mms pdu: header %#02x: %w", h, err)
		}
	}
	return p, nil
}

// SendReq is what the test tool sends.
type SendReq struct {
	TransactionID string
	// From is the sender; blank sends the insert-address token.
	From           string
	To, Cc         []string
	Subject        string
	DeliveryReport bool
	Parts          []Part
	// Related makes the body multipart/related with the first part (a
	// SMIL presentation) as its start; otherwise multipart/mixed.
	Related bool
}

// EncodeSendReq builds an m-send-req.
func EncodeSendReq(s SendReq) []byte {
	var w writer
	w.header(fMessageType, TypeSendReq)
	w.headerText(fTransactionID, s.TransactionID)
	w.header(fMMSVersion, version12)
	w.b.WriteByte(0x80 | fFrom)
	if s.From == "" {
		w.b.Write([]byte{0x01, 0x81})
	} else {
		v := encodedString(Address(s.From))
		w.valueLength(len(v) + 1)
		w.b.WriteByte(0x80)
		w.b.Write(v)
	}
	for _, a := range s.To {
		w.b.WriteByte(0x80 | fTo)
		w.b.Write(encodedString(Address(a)))
	}
	for _, a := range s.Cc {
		w.b.WriteByte(0x80 | fCc)
		w.b.Write(encodedString(Address(a)))
	}
	if s.Subject != "" {
		w.b.WriteByte(0x80 | fSubject)
		w.b.Write(encodedString(s.Subject))
	}
	w.header(fMessageClass, 0x80)
	dr := byte(0x81)
	if s.DeliveryReport {
		dr = 0x80
	}
	w.header(fDeliveryReport, dr)
	w.b.WriteByte(0x80 | fContentType)
	if s.Related && len(s.Parts) > 0 {
		var ct bytes.Buffer
		ct.WriteByte(0x80 | 0x33) // application/vnd.wap.multipart.related
		ct.WriteByte(0x80 | 0x09) // type
		ct.Write(textString(mediaType(s.Parts[0].ContentType)))
		if id := s.Parts[0].ContentID; id != "" {
			ct.WriteByte(0x80 | 0x0A) // start
			ct.Write(textString(id))
		}
		w.valueLength(ct.Len())
		w.b.Write(ct.Bytes())
	} else {
		w.b.WriteByte(0x80 | 0x23) // application/vnd.wap.multipart.mixed
	}
	w.b.Write(EncodeMultipart(s.Parts))
	return w.b.Bytes()
}

// EncodeSendConf builds the m-send-conf the MMS phone gateway (MM1) answers a refused
// m-send-req with.
func EncodeSendConf(transactionID string, status byte, text string) []byte {
	var w writer
	w.header(fMessageType, TypeSendConf)
	w.headerText(fTransactionID, transactionID)
	w.header(fMMSVersion, version12)
	w.header(fResponseStatus, status)
	if text != "" {
		w.b.WriteByte(0x80 | fResponseText)
		w.b.Write(encodedString(text))
	}
	return w.b.Bytes()
}

// EncodeNotifyResp builds an m-notifyresp-ind (status 0x81 Retrieved).
func EncodeNotifyResp(transactionID string) []byte {
	var w writer
	w.header(fMessageType, TypeNotifyRespInd)
	w.headerText(fTransactionID, transactionID)
	w.header(fMMSVersion, version12)
	w.header(fStatus, 0x81)
	return w.b.Bytes()
}

// Address adds the PLMN type to a number (OMA-MMS-ENC §8): "+15551230001"
// becomes "+15551230001/TYPE=PLMN". E-mail addresses are left alone.
func Address(a string) string {
	a = strings.TrimSpace(a)
	if a == "" || strings.Contains(a, "@") || strings.Contains(strings.ToUpper(a), "/TYPE=") {
		return a
	}
	return a + "/TYPE=PLMN"
}

// Number strips the address type: "+15551230001/TYPE=PLMN" → "+15551230001".
func Number(a string) string {
	if i := strings.Index(strings.ToUpper(a), "/TYPE="); i >= 0 {
		return a[:i]
	}
	return a
}

// EncodeMultipart builds an application/vnd.wap.multipart body (WSP §8.5).
func EncodeMultipart(parts []Part) []byte {
	var b bytes.Buffer
	b.Write(uintvar(uint64(len(parts))))
	for _, p := range parts {
		var h bytes.Buffer
		h.Write(encodeContentType(p.ContentType, p.Location))
		if p.Location != "" {
			h.WriteByte(0x80 | 0x0E) // Content-Location
			h.Write(textString(p.Location))
		}
		if p.ContentID != "" {
			h.WriteByte(0x80 | 0x40) // Content-ID: a quoted string
			h.WriteByte('"')
			h.WriteString(p.ContentID)
			h.WriteByte(0)
		}
		b.Write(uintvar(uint64(h.Len())))
		b.Write(uintvar(uint64(len(p.Data))))
		b.Write(h.Bytes())
		b.Write(p.Data)
	}
	return b.Bytes()
}

func decodeMultipart(b []byte) ([]Part, error) {
	r := &reader{b: b}
	n, err := r.uintvar()
	if err != nil {
		return nil, err
	}
	if n > 1000 {
		return nil, fmt.Errorf("mms pdu: %d parts", n)
	}
	var out []Part
	for i := uint64(0); i < n; i++ {
		hl, err := r.uintvar()
		if err != nil {
			return out, err
		}
		dl, err := r.uintvar()
		if err != nil {
			return out, err
		}
		if uint64(len(r.b)-r.pos) < hl+dl {
			return out, ErrShort
		}
		hr := &reader{b: r.b[r.pos : r.pos+int(hl)]}
		p := Part{}
		if p.ContentType, err = hr.contentType(); err != nil {
			return out, err
		}
		for hr.pos < len(hr.b) {
			h := hr.b[hr.pos]
			hr.pos++
			switch {
			case h == 0x80|0x0E:
				p.Location, err = hr.text()
			case h == 0x80|0x40:
				p.ContentID, err = hr.text()
			case h < 0x80:
				hr.pos--
				if _, err = hr.text(); err == nil {
					_, err = hr.text()
				}
			default:
				err = hr.skip()
			}
			if err != nil {
				break
			}
		}
		r.pos += int(hl)
		p.Data = append([]byte(nil), r.b[r.pos:r.pos+int(dl)]...)
		r.pos += int(dl)
		out = append(out, p)
	}
	return out, nil
}

// WAPPush is a connectionless WSP Push PDU (WAP-230-WSP §8.2.4.1).
type WAPPush struct {
	TID         byte
	ContentType string
	// AppID is X-Wap-Application-Id: 4 (0x84) is the MMS user agent.
	AppID int
	Body  []byte
}

// DecodeWAPPush reads the WSP Push a WAP Push SMS carries (the user data
// after the UDH, segments joined).
func DecodeWAPPush(b []byte) (*WAPPush, error) {
	if len(b) < 3 {
		return nil, ErrShort
	}
	if b[1] != 0x06 && b[1] != 0x07 {
		return nil, fmt.Errorf("wsp: PDU type %#02x is not Push", b[1])
	}
	p := &WAPPush{TID: b[0], AppID: -1}
	r := &reader{b: b, pos: 2}
	hl, err := r.uintvar()
	if err != nil {
		return nil, err
	}
	if uint64(len(b)-r.pos) < hl {
		return nil, ErrShort
	}
	end := r.pos + int(hl)
	hr := &reader{b: b[:end], pos: r.pos}
	if p.ContentType, err = hr.contentType(); err != nil {
		return nil, err
	}
	for hr.pos < end {
		h := hr.b[hr.pos]
		hr.pos++
		if h == 0x80|0x2F { // X-Wap-Application-Id
			if hr.pos < end && hr.b[hr.pos] >= 0x80 {
				p.AppID = int(hr.b[hr.pos] & 0x7F)
				hr.pos++
				continue
			}
			n, err := hr.integer()
			if err != nil {
				return nil, err
			}
			p.AppID = int(n)
			continue
		}
		if h < 0x80 {
			hr.pos--
			if _, err := hr.text(); err != nil {
				return nil, err
			}
		}
		if err := hr.skip(); err != nil {
			return nil, err
		}
	}
	p.Body = b[end:]
	return p, nil
}

// --- reading ---

type reader struct {
	b   []byte
	pos int
}

func (r *reader) octet() (byte, error) {
	if r.pos >= len(r.b) {
		return 0, ErrShort
	}
	v := r.b[r.pos]
	r.pos++
	return v, nil
}

func (r *reader) uintvar() (uint64, error) {
	var v uint64
	for i := 0; i < 5; i++ {
		c, err := r.octet()
		if err != nil {
			return 0, err
		}
		v = v<<7 | uint64(c&0x7F)
		if c&0x80 == 0 {
			return v, nil
		}
	}
	return 0, errors.New("mms pdu: uintvar too long")
}

// valueLength reads a Value-length (WSP §8.4.2.2).
func (r *reader) valueLength() (int, error) {
	c, err := r.octet()
	if err != nil {
		return 0, err
	}
	switch {
	case c <= 30:
		return int(c), nil
	case c == 31:
		n, err := r.uintvar()
		if err != nil {
			return 0, err
		}
		if n > uint64(len(r.b)) {
			return 0, ErrShort
		}
		return int(n), nil
	}
	return 0, fmt.Errorf("mms pdu: %#02x is not a value length", c)
}

// text reads a Text-string (or a Quoted-string) up to its NUL.
func (r *reader) text() (string, error) {
	if r.pos < len(r.b) && (r.b[r.pos] == 0x7F || r.b[r.pos] == '"') {
		r.pos++
	}
	i := bytes.IndexByte(r.b[r.pos:], 0)
	if i < 0 {
		return "", ErrShort
	}
	s := string(r.b[r.pos : r.pos+i])
	r.pos += i + 1
	return s, nil
}

// integer reads a Short-integer or a Long-integer.
func (r *reader) integer() (uint64, error) {
	c, err := r.octet()
	if err != nil {
		return 0, err
	}
	if c >= 0x80 {
		return uint64(c & 0x7F), nil
	}
	if c > 8 || r.pos+int(c) > len(r.b) {
		return 0, ErrShort
	}
	var v uint64
	for _, x := range r.b[r.pos : r.pos+int(c)] {
		v = v<<8 | uint64(x)
	}
	r.pos += int(c)
	return v, nil
}

// encodedString reads an Encoded-string-value (OMA-MMS-ENC §7.2.9): a
// Text-string, or a length, a charset and a Text-string.
func (r *reader) encodedString() (string, error) {
	if r.pos >= len(r.b) {
		return "", ErrShort
	}
	if r.b[r.pos] > 31 {
		return r.text()
	}
	n, err := r.valueLength()
	if err != nil {
		return "", err
	}
	end := r.pos + n
	if end > len(r.b) {
		return "", ErrShort
	}
	sub := &reader{b: r.b[:end], pos: r.pos}
	cs, err := sub.integer()
	if err != nil {
		return "", err
	}
	s, err := sub.text()
	r.pos = end
	if err != nil {
		return "", err
	}
	return decodeCharset(s, cs), nil
}

func decodeCharset(s string, cs uint64) string {
	switch cs {
	case 106, 3, 0: // UTF-8, US-ASCII, any
		return s
	case 4: // ISO-8859-1
		rs := make([]rune, 0, len(s))
		for i := 0; i < len(s); i++ {
			rs = append(rs, rune(s[i]))
		}
		return string(rs)
	}
	return s
}

func (r *reader) from() (string, bool, error) {
	n, err := r.valueLength()
	if err != nil {
		return "", false, err
	}
	end := r.pos + n
	if end > len(r.b) || n < 1 {
		return "", false, ErrShort
	}
	tok := r.b[r.pos]
	sub := &reader{b: r.b[:end], pos: r.pos + 1}
	r.pos = end
	if tok == 0x81 {
		return "", true, nil
	}
	s, err := sub.encodedString()
	return s, false, err
}

func (r *reader) expiry(p *PDU) error {
	n, err := r.valueLength()
	if err != nil {
		return err
	}
	end := r.pos + n
	if end > len(r.b) || n < 1 {
		return ErrShort
	}
	sub := &reader{b: r.b[:end], pos: r.pos + 1}
	tok := r.b[r.pos]
	r.pos = end
	v, err := sub.integer()
	if err != nil {
		return err
	}
	if tok == 0x80 {
		p.ExpiryAt = time.Unix(int64(v), 0).UTC()
	} else {
		p.Expiry = time.Duration(v) * time.Second
	}
	return nil
}

// skip passes over a value of a header it doesn't read (WSP §8.4.1.2).
func (r *reader) skip() error {
	if r.pos >= len(r.b) {
		return ErrShort
	}
	c := r.b[r.pos]
	switch {
	case c >= 0x80:
		r.pos++
	case c <= 31:
		n, err := r.valueLength()
		if err != nil {
			return err
		}
		if r.pos+n > len(r.b) {
			return ErrShort
		}
		r.pos += n
	default:
		_, err := r.text()
		return err
	}
	return nil
}

// contentType reads a Content-type-value into "type; param=value".
func (r *reader) contentType() (string, error) {
	if r.pos >= len(r.b) {
		return "", ErrShort
	}
	c := r.b[r.pos]
	switch {
	case c >= 0x80:
		r.pos++
		return wellKnownType(c & 0x7F), nil
	case c > 31:
		return r.text()
	}
	n, err := r.valueLength()
	if err != nil {
		return "", err
	}
	end := r.pos + n
	if end > len(r.b) {
		return "", ErrShort
	}
	sub := &reader{b: r.b[:end], pos: r.pos}
	r.pos = end
	var mt string
	if sub.pos < end && sub.b[sub.pos] >= 0x80 {
		mt = wellKnownType(sub.b[sub.pos] & 0x7F)
		sub.pos++
	} else if sub.pos < end && sub.b[sub.pos] <= 30 {
		// A Well-known-media as a Long-integer.
		v, err := sub.integer()
		if err != nil {
			return "", err
		}
		mt = wellKnownType(byte(v))
	} else {
		if mt, err = sub.text(); err != nil {
			return "", err
		}
	}
	var params []string
	for sub.pos < end {
		name, val, err := sub.param()
		if err != nil {
			break
		}
		if name != "" {
			params = append(params, name+"="+val)
		}
	}
	if len(params) == 0 {
		return mt, nil
	}
	return mt + "; " + strings.Join(params, "; "), nil
}

func (r *reader) param() (string, string, error) {
	c := r.b[r.pos]
	if c < 0x80 {
		name, err := r.text()
		if err != nil {
			return "", "", err
		}
		if r.pos < len(r.b) && r.b[r.pos] >= 0x80 {
			v, _ := r.integer()
			return name, strconv.FormatUint(v, 10), nil
		}
		v, err := r.text()
		return name, v, err
	}
	r.pos++
	switch c & 0x7F {
	case 0x01: // charset
		v, err := r.integer()
		if err != nil {
			return "", "", err
		}
		return "charset", charsetName(v), nil
	case 0x03: // type (integer)
		v, err := r.integer()
		return "type", wellKnownType(byte(v)), err
	case 0x05, 0x17:
		v, err := r.encodedString()
		return "name", v, err
	case 0x06, 0x18:
		v, err := r.encodedString()
		return "filename", v, err
	case 0x09: // type (multipart/related)
		if r.pos < len(r.b) && r.b[r.pos] >= 0x80 {
			c, _ := r.octet()
			return "type", wellKnownType(c & 0x7F), nil
		}
		v, err := r.text()
		return "type", v, err
	case 0x0A, 0x19:
		v, err := r.text()
		return "start", v, err
	}
	return "", "", r.skip()
}

func charsetName(v uint64) string {
	switch v {
	case 106:
		return "utf-8"
	case 3:
		return "us-ascii"
	case 4:
		return "iso-8859-1"
	case 1000:
		return "iso-10646-ucs-2"
	}
	return strconv.FormatUint(v, 10)
}

// wellKnown is WAP-230-WSP Table 40 (and the later WINA assignments the
// MMS user agents use).
var wellKnown = map[byte]string{
	0x00: "*/*", 0x01: "text/*", 0x02: "text/html", 0x03: "text/plain", 0x06: "text/x-vCalendar", 0x07: "text/x-vCard",
	0x08: "text/vnd.wap.wml", 0x0C: "multipart/mixed", 0x0F: "multipart/alternative", 0x10: "application/*",
	0x1C: "image/*", 0x1D: "image/gif", 0x1E: "image/jpeg", 0x1F: "image/tiff", 0x20: "image/png", 0x21: "image/vnd.wap.wbmp",
	0x22: "application/vnd.wap.multipart.*", 0x23: "application/vnd.wap.multipart.mixed",
	0x26: "application/vnd.wap.multipart.alternative", 0x27: "application/xml", 0x28: "text/xml",
	0x29: "application/vnd.wap.wbxml", 0x33: "application/vnd.wap.multipart.related", 0x3E: "application/vnd.wap.mms-message",
}

func wellKnownType(c byte) string {
	if s, ok := wellKnown[c]; ok {
		return s
	}
	return fmt.Sprintf("application/x-wsp-%#02x", c)
}

// --- writing ---

type writer struct{ b bytes.Buffer }

func (w *writer) header(field, v byte) {
	w.b.WriteByte(0x80 | field)
	w.b.WriteByte(v)
}

func (w *writer) headerText(field byte, s string) {
	w.b.WriteByte(0x80 | field)
	w.b.Write(textString(s))
}

func (w *writer) valueLength(n int) {
	if n <= 30 {
		w.b.WriteByte(byte(n))
		return
	}
	w.b.WriteByte(31)
	w.b.Write(uintvar(uint64(n)))
}

func uintvar(v uint64) []byte {
	out := []byte{byte(v & 0x7F)}
	for v >>= 7; v > 0; v >>= 7 {
		out = append([]byte{byte(v&0x7F) | 0x80}, out...)
	}
	return out
}

func textString(s string) []byte {
	b := make([]byte, 0, len(s)+2)
	if len(s) > 0 && s[0] >= 0x80 {
		b = append(b, 0x7F)
	}
	b = append(b, s...)
	return append(b, 0)
}

// encodedString writes plain ASCII as a Text-string and anything else as
// UTF-8 with its charset.
func encodedString(s string) []byte {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii || !utf8.ValidString(s) {
		return textString(s)
	}
	t := textString(s)
	var b bytes.Buffer
	n := len(t) + 1
	if n <= 30 {
		b.WriteByte(byte(n))
	} else {
		b.WriteByte(31)
		b.Write(uintvar(uint64(n)))
	}
	b.WriteByte(0x80 | 106) // UTF-8
	b.Write(t)
	return b.Bytes()
}

func mediaType(ct string) string {
	mt, _, _ := strings.Cut(ct, ";")
	return strings.ToLower(strings.TrimSpace(mt))
}

// encodeContentType writes a part's Content-Type: the well-known token
// when there is one, the charset of text parts, and the name.
func encodeContentType(ct, name string) []byte {
	mt := mediaType(ct)
	var code byte = 0xFF
	for c, s := range wellKnown {
		if s == mt {
			code = c
			break
		}
	}
	var charset bool
	for _, p := range strings.Split(ct, ";")[1:] {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(k, "charset") && strings.EqualFold(strings.Trim(v, `"`), "utf-8") {
			charset = true
		}
	}
	var v bytes.Buffer
	if code != 0xFF {
		v.WriteByte(0x80 | code)
	} else {
		v.Write(textString(mt))
	}
	if charset {
		v.Write([]byte{0x81, 0x80 | 106})
	}
	if name != "" {
		v.WriteByte(0x85)
		v.Write(textString(name))
	}
	if !charset && name == "" && code != 0xFF {
		return []byte{0x80 | code}
	}
	var out bytes.Buffer
	n := v.Len()
	if n <= 30 {
		out.WriteByte(byte(n))
	} else {
		out.WriteByte(31)
		out.Write(uintvar(uint64(n)))
	}
	out.Write(v.Bytes())
	return out.Bytes()
}
