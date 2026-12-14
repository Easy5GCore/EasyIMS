package sms

import (
	"encoding/hex"
	"fmt"
	"strings"
)

// SMSDecoded is an application/vnd.3gpp.sms body taken apart: the RP layer
// (TS 24.011 7.3) and the TPDU it carries (TS 23.040 9.2), as fields for
// the call trace. Each field has a key the GUI explains.
type SMSDecoded struct {
	// RP is the relay-layer message type, such as RP-DATA.
	RP string `json:"rp"`
	// Direction is "ms-to-network" or "network-to-ms".
	Direction string `json:"direction"`
	// TP is the TPDU type, such as SMS-SUBMIT; blank when there is none.
	TP     string     `json:"tp,omitempty" required:"false"`
	Fields []SMSField `json:"fields"`
	// Text is the message text; blank when there is none, or when it is
	// hidden from the viewer (TextHidden).
	Text       string `json:"text,omitempty" required:"false"`
	TextHidden bool   `json:"text_hidden" doc:"The message text is hidden: viewing it needs the sms.content permission"`
	// Hex is the body in hex; the user data is replaced by "··" while the
	// text is hidden.
	Hex   string `json:"hex"`
	Error string `json:"error,omitempty" required:"false" doc:"Where decoding stopped, when the body is malformed"`

	udStart, udEnd int // the user data's bytes in the body
}

// SMSField is one decoded element.
type SMSField struct {
	Layer string `json:"layer" enum:"RP,TP,UDH"`
	// Key names the element for the explanation, such as "RP-MR" or "TP-DCS".
	Key   string `json:"key"`
	Name  string `json:"name"`
	Value string `json:"value"`
	Raw   string `json:"raw,omitempty" required:"false" doc:"The element's bytes in hex"`
}

// RP message types (TS 24.011 8.2.2), by MTI.
var rpTypes = map[byte]struct{ name, dir string }{
	0: {"RP-DATA", "ms-to-network"}, 1: {"RP-DATA", "network-to-ms"},
	2: {"RP-ACK", "ms-to-network"}, 3: {"RP-ACK", "network-to-ms"},
	4: {"RP-ERROR", "ms-to-network"}, 5: {"RP-ERROR", "network-to-ms"},
	6: {"RP-SMMA", "ms-to-network"},
}

// RPCauses are TS 24.011 table 8.4 (MO, and 22 for MT).
var RPCauses = map[int]string{
	1: "Unassigned (unallocated) number", 8: "Operator determined barring", 10: "Call barred",
	21: "Short message transfer rejected", 22: "Memory capacity exceeded", 27: "Destination out of order",
	28: "Unidentified subscriber", 29: "Facility rejected", 30: "Unknown subscriber", 38: "Network out of order",
	41: "Temporary failure", 42: "Congestion", 47: "Resources unavailable, unspecified",
	50: "Requested facility not subscribed", 69: "Requested facility not implemented",
	81: "Invalid short message transfer reference value", 95: "Semantically incorrect message",
	96: "Invalid mandatory information", 97: "Message type non-existent or not implemented",
	98: "Message not compatible with short message protocol state", 99: "Information element non-existent or not implemented",
	111: "Protocol error, unspecified", 127: "Interworking, unspecified",
}

// UserData returns the bytes of an application/vnd.3gpp.sms body that
// hold the message text (TP-UD after any user data header). The trace
// masks them before it stores a message, so traces never hold SMS text.
func UserData(body []byte) (from, to int, ok bool) {
	d := Decode(body, false)
	return d.udStart, d.udEnd, d.udEnd > d.udStart
}

// Decode takes an application/vnd.3gpp.sms body apart. With showText
// false the user data is not decoded into text and is masked in Hex.
// A malformed body gives what could be decoded and Error.
func Decode(body []byte, showText bool) *SMSDecoded {
	d := &SMSDecoded{Fields: []SMSField{}, TextHidden: !showText}
	defer func() {
		d.Hex = maskedHex(body, d.udStart, d.udEnd, !showText)
		if !showText {
			d.Text = ""
		}
	}()
	if len(body) < 2 {
		d.Error = "the body is shorter than an RP header (2 bytes)"
		return d
	}
	mti := body[0] & 0x07
	t, ok := rpTypes[mti]
	if !ok {
		d.Error = fmt.Sprintf("unknown RP message type %d", mti)
		return d
	}
	d.RP, d.Direction = t.name, t.dir
	r := &reader{b: body, d: d}
	r.field("RP", "RP-MTI", "Message type", fmt.Sprintf("%d: %s (%s)", mti, t.name, strings.ReplaceAll(t.dir, "-", " ")), 1)
	r.field("RP", "RP-MR", "Message reference", fmt.Sprint(body[1]), 1)
	toMS := t.dir == "network-to-ms"
	switch t.name {
	case "RP-DATA":
		if !r.rpAddress("RP-OA", "Originator address") || !r.rpAddress("RP-DA", "Destination address") {
			return d
		}
		n, ok := r.byte()
		if !ok {
			d.Error = "RP-User-Data length is missing"
			return d
		}
		r.addRaw("RP", "RP-UD", "User data length", fmt.Sprintf("%d bytes (the TPDU)", n), r.pos-1, r.pos)
		if r.pos+int(n) > len(body) {
			d.Error = fmt.Sprintf("RP-User-Data says %d bytes, %d are left", n, len(body)-r.pos)
			return d
		}
		decodeTPDU(d, body[r.pos:r.pos+int(n)], r.pos, toMS, false)
	case "RP-ERROR":
		n, ok := r.byte()
		if !ok || n < 1 || r.pos+int(n) > len(body) {
			d.Error = "RP-Cause is missing"
			return d
		}
		cause := int(body[r.pos] & 0x7F)
		v := fmt.Sprintf("%d: %s", cause, causeName(cause))
		if n > 1 {
			v += fmt.Sprintf(" (diagnostic %s)", hex.EncodeToString(body[r.pos+1:r.pos+int(n)]))
		}
		r.addRaw("RP", "RP-Cause", "Cause", v, r.pos-1, r.pos+int(n))
		r.pos += int(n)
		fallthrough
	case "RP-ACK":
		if r.pos >= len(body) {
			return d
		}
		if body[r.pos] != 0x41 || r.pos+1 >= len(body) {
			d.Error = fmt.Sprintf("unexpected element %#02x after the RP header", body[r.pos])
			return d
		}
		n := int(body[r.pos+1])
		r.addRaw("RP", "RP-UD", "User data", fmt.Sprintf("element 0x41, %d bytes (the TPDU)", n), r.pos, r.pos+2)
		r.pos += 2
		if r.pos+n > len(body) {
			d.Error = "RP-User-Data runs past the end of the body"
			return d
		}
		decodeTPDU(d, body[r.pos:r.pos+n], r.pos, toMS, t.name == "RP-ERROR")
	}
	return d
}

func causeName(c int) string {
	if n, ok := RPCauses[c]; ok {
		return n
	}
	return "not in TS 24.011 table 8.4; treated as 41, Temporary failure"
}

type reader struct {
	b   []byte
	pos int
	d   *SMSDecoded
}

func (r *reader) byte() (byte, bool) {
	if r.pos >= len(r.b) {
		return 0, false
	}
	r.pos++
	return r.b[r.pos-1], true
}

func (r *reader) field(layer, key, name, value string, n int) {
	r.addRaw(layer, key, name, value, r.pos, r.pos+n)
	r.pos += n
}

func (r *reader) addRaw(layer, key, name, value string, from, to int) {
	raw := ""
	if from >= 0 && to <= len(r.b) && from < to {
		raw = hex.EncodeToString(r.b[from:to])
	}
	r.d.Fields = append(r.d.Fields, SMSField{Layer: layer, Key: key, Name: name, Value: value, Raw: raw})
}

// rpAddress reads an RP address element (TS 24.011 8.2.5.1/8.2.5.2):
// length, type of number, BCD digits. Length 0 is an absent address.
func (r *reader) rpAddress(key, name string) bool {
	start := r.pos
	n, ok := r.byte()
	if !ok || r.pos+int(n) > len(r.b) {
		r.d.Error = name + " runs past the end of the body"
		return false
	}
	if n == 0 {
		r.addRaw("RP", key, name, "absent", start, r.pos)
		return true
	}
	toa := r.b[r.pos]
	digits := bcd(r.b[r.pos+1 : r.pos+int(n)])
	r.pos += int(n)
	r.addRaw("RP", key, name, formatNumber(toa, digits), start, r.pos)
	return true
}

func bcd(b []byte) string {
	var s strings.Builder
	for _, x := range b {
		for _, nib := range []byte{x & 0x0F, x >> 4} {
			switch {
			case nib <= 9:
				s.WriteByte('0' + nib)
			case nib == 0x0A:
				s.WriteByte('*')
			case nib == 0x0B:
				s.WriteByte('#')
			case nib == 0x0C, nib == 0x0D, nib == 0x0E:
				s.WriteByte('a' + nib - 0x0C)
			}
		}
	}
	return s.String()
}

var tonNames = []string{"unknown", "international", "national", "network specific", "subscriber", "alphanumeric", "abbreviated", "reserved"}

func formatNumber(toa byte, digits string) string {
	ton := (toa >> 4) & 0x07
	npi := toa & 0x0F
	plan := map[byte]string{0: "unknown plan", 1: "E.164", 3: "X.121", 4: "telex", 8: "national plan", 9: "private plan"}[npi]
	if plan == "" {
		plan = fmt.Sprintf("plan %d", npi)
	}
	p := ""
	if ton == 1 {
		p = "+"
	}
	return fmt.Sprintf("%s%s (%s, %s)", p, digits, tonNames[ton], plan)
}

// TPDU types by TP-MTI and direction (TS 23.040 9.2.3.1).
func tpName(mti byte, toMS bool) string {
	switch {
	case toMS && mti == 0:
		return "SMS-DELIVER"
	case toMS && mti == 1:
		return "SMS-SUBMIT-REPORT"
	case toMS && mti == 2:
		return "SMS-STATUS-REPORT"
	case !toMS && mti == 0:
		return "SMS-DELIVER-REPORT"
	case !toMS && mti == 1:
		return "SMS-SUBMIT"
	case !toMS && mti == 2:
		return "SMS-COMMAND"
	}
	return fmt.Sprintf("reserved (TP-MTI %d)", mti)
}

// decodeTPDU decodes tp, which starts at offset base in the body. isError
// marks the user data of an RP-ERROR (its reports carry TP-FCS).
func decodeTPDU(d *SMSDecoded, tp []byte, base int, toMS, isError bool) {
	if len(tp) == 0 {
		return
	}
	r := &tpReader{b: tp, base: base, d: d}
	fo := tp[0]
	mti := fo & 0x03
	d.TP = tpName(mti, toMS)
	flags := []string{d.TP}
	bit := func(n int, name string) {
		if fo&(1<<n) != 0 {
			flags = append(flags, name)
		}
	}
	udhi := fo&0x40 != 0
	switch d.TP {
	case "SMS-SUBMIT":
		bit(2, "TP-RD (reject duplicates)")
		vpf := (fo >> 3) & 0x03
		flags = append(flags, "TP-VPF "+[]string{"none", "enhanced", "relative", "absolute"}[vpf])
		bit(5, "TP-SRR (status report requested)")
		bit(6, "TP-UDHI (user data header)")
		bit(7, "TP-RP (reply path)")
		r.field("TP-FO", "First octet", strings.Join(flags, ", "), 1)
		r.field("TP-MR", "Message reference", fmt.Sprint(r.peek()), 1)
		if !r.tpAddress("TP-DA", "Destination address") {
			return
		}
		pid, dcs, ok := r.pidDCS()
		if !ok {
			return
		}
		switch vpf {
		case 2:
			r.field("TP-VP", "Validity period", relativeVP(r.peek()), 1)
		case 1, 3:
			r.field("TP-VP", "Validity period", "7 octets", 7)
		}
		r.userData(pid, dcs, udhi)
	case "SMS-DELIVER":
		bit(2, "TP-MMS (no more messages waiting)")
		bit(3, "TP-LP (loop prevention)")
		bit(5, "TP-SRI (status report will be returned)")
		bit(6, "TP-UDHI (user data header)")
		bit(7, "TP-RP (reply path)")
		r.field("TP-FO", "First octet", strings.Join(flags, ", "), 1)
		if !r.tpAddress("TP-OA", "Originating address") {
			return
		}
		pid, dcs, ok := r.pidDCS()
		if !ok {
			return
		}
		r.scts("TP-SCTS", "Service centre time stamp")
		r.userData(pid, dcs, udhi)
	case "SMS-STATUS-REPORT":
		bit(2, "TP-MMS (no more messages waiting)")
		bit(3, "TP-LP (loop prevention)")
		bit(5, "TP-SRQ (result of an SMS-COMMAND)")
		bit(6, "TP-UDHI (user data header)")
		r.field("TP-FO", "First octet", strings.Join(flags, ", "), 1)
		r.field("TP-MR", "Message reference", fmt.Sprintf("%d (the TP-MR of the message reported on)", r.peek()), 1)
		if !r.tpAddress("TP-RA", "Recipient address") {
			return
		}
		r.scts("TP-SCTS", "Service centre time stamp (when the SMSC received the message)")
		r.scts("TP-DT", "Discharge time (when the status was reached)")
		if r.pos < len(tp) {
			r.field("TP-ST", "Status", statusName(r.peek()), 1)
		}
	case "SMS-DELIVER-REPORT", "SMS-SUBMIT-REPORT":
		bit(6, "TP-UDHI (user data header)")
		r.field("TP-FO", "First octet", strings.Join(flags, ", "), 1)
		if isError && r.pos < len(tp) {
			r.field("TP-FCS", "Failure cause", fcsName(r.peek()), 1)
		}
		if r.pos >= len(tp) {
			return
		}
		pi := r.peek()
		var pis []string
		for i, n := range []string{"TP-PID", "TP-DCS", "TP-UDL"} {
			if pi&(1<<i) != 0 {
				pis = append(pis, n)
			}
		}
		if len(pis) == 0 {
			pis = []string{"none present"}
		}
		r.field("TP-PI", "Parameter indicator", strings.Join(pis, ", "), 1)
		if d.TP == "SMS-SUBMIT-REPORT" {
			r.scts("TP-SCTS", "Service centre time stamp")
		}
		var pid, dcs byte
		if pi&0x01 != 0 && r.pos < len(tp) {
			pid = r.peek()
			r.field("TP-PID", "Protocol identifier", pidName(pid), 1)
		}
		if pi&0x02 != 0 && r.pos < len(tp) {
			dcs = r.peek()
			r.field("TP-DCS", "Data coding scheme", dcsName(dcs), 1)
		}
		if pi&0x04 != 0 {
			r.userData(pid, dcs, udhi)
		}
	default:
		r.field("TP-FO", "First octet", strings.Join(flags, ", "), 1)
	}
}

type tpReader struct {
	b    []byte
	pos  int
	base int
	d    *SMSDecoded
}

func (r *tpReader) peek() byte {
	if r.pos < len(r.b) {
		return r.b[r.pos]
	}
	return 0
}

func (r *tpReader) field(key, name, value string, n int) {
	from, to := r.pos, r.pos+n
	if to > len(r.b) {
		to = len(r.b)
	}
	layer := "TP"
	if strings.HasPrefix(key, "UDH") {
		layer = "UDH"
	}
	raw := ""
	if from < to {
		raw = hex.EncodeToString(r.b[from:to])
	}
	r.d.Fields = append(r.d.Fields, SMSField{Layer: layer, Key: key, Name: name, Value: value, Raw: raw})
	r.pos += n
}

// tpAddress reads a TP address (TS 23.040 9.1.2.5): the number of
// digits, the type of number, then BCD or, for alphanumeric, GSM 7-bit.
func (r *tpReader) tpAddress(key, name string) bool {
	if r.pos+2 > len(r.b) {
		r.d.Error = name + " is missing"
		return false
	}
	ndig := int(r.b[r.pos])
	toa := r.b[r.pos+1]
	octets := (ndig + 1) / 2
	if r.pos+2+octets > len(r.b) {
		r.d.Error = name + " runs past the end of the TPDU"
		return false
	}
	v := r.b[r.pos+2 : r.pos+2+octets]
	var s string
	if (toa>>4)&0x07 == 5 {
		s = DecodeGSM7Septets(UnpackGSM7(v, ndig*4/7, 0)) + " (alphanumeric)"
	} else {
		dig := bcd(v)
		if len(dig) > ndig {
			dig = dig[:ndig]
		}
		s = formatNumber(toa, dig)
	}
	r.field(key, name, s, 2+octets)
	return true
}

func (r *tpReader) pidDCS() (pid, dcs byte, ok bool) {
	if r.pos+2 > len(r.b) {
		r.d.Error = "TP-PID and TP-DCS are missing"
		return 0, 0, false
	}
	pid, dcs = r.b[r.pos], r.b[r.pos+1]
	r.field("TP-PID", "Protocol identifier", pidName(pid), 1)
	r.field("TP-DCS", "Data coding scheme", dcsName(dcs), 1)
	return pid, dcs, true
}

// scts reads a 7-octet time stamp (TS 23.040 9.2.3.11): swapped BCD
// year, month, day, hour, minute, second and the time zone in quarter
// hours (bit 3 of its first digit is the sign).
func (r *tpReader) scts(key, name string) {
	if r.pos+7 > len(r.b) {
		r.d.Error = name + " is cut short"
		r.pos = len(r.b)
		return
	}
	v := r.b[r.pos : r.pos+7]
	sw := func(x byte) int { return int(x&0x0F)*10 + int(x>>4) }
	tz := int(v[6]&0x07)*10 + int(v[6]>>4)
	sign := "+"
	if v[6]&0x08 != 0 {
		sign = "-"
	}
	s := fmt.Sprintf("20%02d-%02d-%02d %02d:%02d:%02d UTC%s%02d:%02d", sw(v[0]), sw(v[1]), sw(v[2]), sw(v[3]), sw(v[4]), sw(v[5]),
		sign, tz/4, (tz%4)*15)
	r.field(key, name, s, 7)
}

// userData reads TP-UDL, the user data header and the text.
func (r *tpReader) userData(pid, dcs byte, udhi bool) {
	if r.pos >= len(r.b) {
		r.d.Error = "TP-UDL is missing"
		return
	}
	alpha := alphabet(dcs)
	udl := int(r.b[r.pos])
	unit := "octets"
	if alpha == "gsm7" {
		unit = "septets"
	}
	r.field("TP-UDL", "User data length", fmt.Sprintf("%d %s", udl, unit), 1)
	ud := r.b[r.pos:]
	udPos := r.pos
	r.d.udStart, r.d.udEnd = r.base+udPos, r.base+len(r.b)
	udhLen := 0
	if udhi && len(ud) > 0 {
		udhLen = 1 + int(ud[0])
		if udhLen > len(ud) {
			r.d.Error = "the user data header runs past the end"
			return
		}
		r.udh(ud[1:udhLen])
		r.d.udStart = r.base + udPos + udhLen
	}
	switch alpha {
	case "gsm7":
		fill := 0
		septets := udl
		if udhLen > 0 {
			fill = (7 - (udhLen*8)%7) % 7
			septets = udl - (udhLen*8+fill)/7
		}
		r.d.Text = DecodeGSM7Septets(UnpackGSM7(ud[udhLen:], septets, fill))
	case "ucs2":
		r.d.Text = DecodeUCS2(ud[udhLen:])
	default:
		r.d.Text = "(8-bit data: " + hex.EncodeToString(ud[udhLen:]) + ")"
	}
	n := len([]rune(r.d.Text))
	r.d.Fields = append(r.d.Fields, SMSField{Layer: "TP", Key: "TP-UD", Name: "User data", Value: fmt.Sprintf("%d characters (%s)", n, alphaLabel(alpha))})
	r.pos = len(r.b)
}

// udh decodes the user data header's elements (TS 23.040 9.2.3.24).
func (r *tpReader) udh(b []byte) {
	r.field("UDH-L", "User data header length", fmt.Sprintf("%d octets", len(b)), 1)
	for i := 0; i+1 < len(b); {
		iei, n := b[i], int(b[i+1])
		if i+2+n > len(b) {
			break
		}
		v := b[i+2 : i+2+n]
		switch {
		case iei == 0x00 && n == 3:
			r.field("UDH-CONCAT", "Concatenated message (8-bit reference)", fmt.Sprintf("reference %d, part %d of %d", v[0], v[2], v[1]), 2+n)
		case iei == 0x08 && n == 4:
			r.field("UDH-CONCAT", "Concatenated message (16-bit reference)", fmt.Sprintf("reference %d, part %d of %d", int(v[0])<<8|int(v[1]), v[3], v[2]), 2+n)
		case iei == 0x04 || iei == 0x05:
			r.field("UDH-PORT", "Application port addressing", hex.EncodeToString(v), 2+n)
		case iei == 0x01 && n == 2:
			r.field("UDH-MWI", "Special SMS message indication", mwiIndication(v[0], v[1]), 2+n)
		default:
			r.field("UDH-IE", fmt.Sprintf("Element %#02x", iei), hex.EncodeToString(v), 2+n)
		}
		i += 2 + n
	}
}

// alphabet reads TP-DCS (TS 23.038 4).
func alphabet(dcs byte) string {
	switch {
	case dcs&0xC0 == 0x00, dcs&0xC0 == 0x40: // general data coding (and automatic deletion)
		switch (dcs >> 2) & 0x03 {
		case 1:
			return "8bit"
		case 2:
			return "ucs2"
		}
		return "gsm7"
	case dcs&0xF0 == 0xF0:
		if dcs&0x04 != 0 {
			return "8bit"
		}
		return "gsm7"
	case dcs&0xF0 == 0xE0:
		return "ucs2"
	}
	return "gsm7"
}

func alphaLabel(a string) string {
	return map[string]string{"gsm7": "GSM 7-bit", "ucs2": "UCS-2", "8bit": "8-bit data"}[a]
}

// mwiKinds are the indication types of TS 23.038 4 (message waiting
// groups) and TS 23.040 9.2.3.24.2 (special SMS message indication).
var mwiKinds = [4]string{"voicemail", "fax", "e-mail", "other"}

// mwiIndication reads a special SMS message indication (TS 23.040
// 9.2.3.24.2): the type and store bit, then the number of messages.
func mwiIndication(t, count byte) string {
	kind := mwiKinds[t&0x03]
	if t&0x1C == 0x04 {
		kind = "video"
	}
	keep := "discard the message"
	if t&0x80 != 0 {
		keep = "store the message"
	}
	return fmt.Sprintf("%s, %d waiting; %s", kind, count, keep)
}

func dcsName(dcs byte) string {
	s := fmt.Sprintf("%#02x: %s", dcs, alphaLabel(alphabet(dcs)))
	if g := dcs & 0xF0; g == 0xC0 || g == 0xD0 || g == 0xE0 {
		state := "off"
		if dcs&0x08 != 0 {
			state = "on"
		}
		keep := "store the message"
		if g == 0xC0 {
			keep = "discard the message"
		}
		return s + fmt.Sprintf(", message waiting: %s %s; %s", mwiKinds[dcs&0x03], state, keep)
	}
	if (dcs&0xC0 == 0x00 && dcs&0x10 != 0) || dcs&0xF0 == 0xF0 {
		s += fmt.Sprintf(", class %d", dcs&0x03)
	}
	if dcs&0xC0 == 0x00 && dcs&0x20 != 0 {
		s += ", compressed"
	}
	return s
}

func pidName(pid byte) string {
	switch {
	case pid == 0x00:
		return "0x00: normal short message"
	case pid == 0x40:
		return "0x40: short message type 0 (acknowledged, then discarded)"
	case pid >= 0x41 && pid <= 0x47:
		return fmt.Sprintf("%#02x: replace short message type %d", pid, pid-0x40)
	case pid == 0x7F:
		return "0x7f: (U)SIM data download"
	}
	return fmt.Sprintf("%#02x", pid)
}

func relativeVP(v byte) string {
	switch {
	case v <= 143:
		return fmt.Sprintf("%d minutes", (int(v)+1)*5)
	case v <= 167:
		return fmt.Sprintf("%.1f hours", 12+float64(int(v)-143)*0.5)
	case v <= 196:
		return fmt.Sprintf("%d days", int(v)-166)
	}
	return fmt.Sprintf("%d weeks", int(v)-192)
}

func statusName(st byte) string {
	known := map[byte]string{
		0x00: "received by the recipient", 0x01: "forwarded, delivery not confirmed", 0x02: "replaced by the SMSC",
		0x20: "congestion, still trying", 0x21: "recipient busy, still trying", 0x22: "no response from the recipient, still trying",
		0x23: "service rejected, still trying", 0x24: "quality of service not available, still trying", 0x25: "error in the recipient, still trying",
		0x40: "remote procedure error (permanent)", 0x41: "incompatible destination (permanent)", 0x42: "connection rejected by the recipient (permanent)",
		0x43: "not obtainable (permanent)", 0x44: "quality of service not available (permanent)", 0x45: "no interworking available (permanent)",
		0x46: "validity period expired (permanent)", 0x47: "deleted by the sender (permanent)", 0x48: "deleted by the SMSC (permanent)",
		0x49: "message does not exist (permanent)",
		0x60: "congestion, the SMSC stopped trying", 0x61: "recipient busy, the SMSC stopped trying",
		0x62: "no response from the recipient, the SMSC stopped trying", 0x63: "service rejected, the SMSC stopped trying",
		0x64: "quality of service not available, the SMSC stopped trying", 0x65: "error in the recipient, the SMSC stopped trying",
	}
	if n, ok := known[st]; ok {
		return fmt.Sprintf("%#02x: %s", st, n)
	}
	switch {
	case st < 0x20:
		return fmt.Sprintf("%#02x: completed (reserved value)", st)
	case st < 0x40:
		return fmt.Sprintf("%#02x: temporary error, still trying", st)
	case st < 0x60:
		return fmt.Sprintf("%#02x: permanent error", st)
	}
	return fmt.Sprintf("%#02x: temporary error, the SMSC stopped trying", st)
}

func fcsName(v byte) string {
	known := map[byte]string{
		0x80: "telematic interworking not supported", 0x81: "short message type 0 not supported", 0x82: "cannot replace short message",
		0x8F: "unspecified TP-PID error", 0x90: "data coding scheme not supported", 0x91: "message class not supported",
		0x9F: "unspecified TP-DCS error", 0xA0: "command cannot be actioned", 0xA1: "command unsupported",
		0xC0: "SC busy", 0xC1: "no SC subscription", 0xC2: "SC system failure", 0xC3: "invalid SME address",
		0xC4: "destination SME barred", 0xC5: "SM rejected, duplicate SM", 0xD0: "(U)SIM SMS storage full",
		0xD1: "no SMS storage capability in (U)SIM", 0xD2: "error in MS", 0xD3: "memory capacity exceeded",
		0xD4: "(U)SIM application toolkit busy", 0xD5: "(U)SIM data download error", 0xFF: "unspecified error cause",
	}
	if n, ok := known[v]; ok {
		return fmt.Sprintf("%#02x: %s", v, n)
	}
	return fmt.Sprintf("%#02x", v)
}

// maskedHex renders b in hex with spaces; with mask, the bytes in
// [from, to) (the user data) become "··".
func maskedHex(b []byte, from, to int, mask bool) string {
	var s strings.Builder
	for i, x := range b {
		if i > 0 {
			s.WriteByte(' ')
		}
		if mask && from < to && i >= from && i < to {
			s.WriteString("··")
			continue
		}
		fmt.Fprintf(&s, "%02x", x)
	}
	return s.String()
}
