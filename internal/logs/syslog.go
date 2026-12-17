package logs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Syslog message styles a destination can receive.
const (
	MsgRFC5424 = "rfc5424"
	MsgRFC3164 = "rfc3164"
	MsgJSON    = "json"
)

// Transports of a syslog destination.
const (
	TransportUDP = "udp"
	TransportTCP = "tcp"
	TransportTLS = "tls"
)

// SDID is the structured-data ID of the RFC 5424 element EasyIMS adds (the
// component and the unit). 32473 is the enterprise number RFC 5612 reserves
// for documentation: EasyIMS has no registered one, and receivers that
// don't know the element ignore it.
const SDID = "easyims@32473"

// Message size limits: a UDP datagram should fit one Ethernet frame without
// fragmentation; stream transports take more.
const (
	maxMessageUDP    = 1200
	maxMessageStream = 8192
)

var facilityNames = [24]string{"kern", "user", "mail", "daemon", "auth", "syslog", "lpr", "news", "uucp", "cron",
	"authpriv", "ftp", "ntp", "audit", "alert", "clock", "local0", "local1", "local2", "local3", "local4",
	"local5", "local6", "local7"}

// FacilityName returns the syslog name of a facility number.
func FacilityName(f int) string {
	if f < 0 || f > 23 {
		return "daemon"
	}
	return facilityNames[f]
}

// MsgOptions says how one destination's messages are written.
type MsgOptions struct {
	Format string
	// Facility is 0-23, or -1 to keep each entry's own facility.
	Facility int
	// AppName replaces the program name (the entry's identifier, or its
	// unit) when set; Hostname replaces the appliance's name.
	AppName  string
	Hostname string
	// MaxMessage is the most bytes of message text per line (0: stream size).
	MaxMessage int
}

// MaxMessageFor returns the message size limit for a transport.
func MaxMessageFor(transport string) int {
	if transport == TransportUDP {
		return maxMessageUDP
	}
	return maxMessageStream
}

func (o MsgOptions) facility(l Line) int {
	if o.Facility >= 0 && o.Facility <= 23 {
		return o.Facility
	}
	if l.Facility >= 0 && l.Facility <= 23 {
		return l.Facility
	}
	return 3 // daemon
}

func (o MsgOptions) app(l Line) string {
	switch {
	case o.AppName != "":
		return o.AppName
	case l.Ident != "":
		return l.Ident
	case l.Unit != "":
		return strings.TrimSuffix(l.Unit, ".service")
	case l.Kernel:
		return "kernel"
	}
	return "easyims"
}

// Encode renders one entry as one syslog message (without framing).
func (o MsgOptions) Encode(host string, l Line) []byte {
	if o.Hostname != "" {
		host = o.Hostname
	}
	prio := l.Priority
	if prio < 0 || prio > 7 {
		prio = 6
	}
	pri := o.facility(l)*8 + prio
	max := o.MaxMessage
	if max <= 0 {
		max = maxMessageStream
	}
	text, cut := truncate(strings.ToValidUTF8(l.Message, "�"), max)
	app := o.app(l)
	switch o.Format {
	case MsgRFC3164:
		text = strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(text)
		tag := sanitizeToken(strings.NewReplacer(":", "_", "[", "_", "]", "_").Replace(app), 32)
		if tag == "-" {
			tag = "easyims"
		}
		if l.PID != "" {
			tag += "[" + sanitizeToken(l.PID, 10) + "]"
		}
		// RFC 3164 has no zone: the time is UTC.
		return []byte(fmt.Sprintf("<%d>%s %s %s: %s", pri, l.TS.UTC().Format(time.Stamp), sanitizeToken(host, 255), tag, text))
	case MsgJSON:
		fields := map[string]any{}
		if l.Ident != "" {
			fields["ident"] = l.Ident
		}
		if l.PID != "" {
			fields["pid"] = l.PID
		}
		if l.Kernel {
			fields["kernel"] = true
		}
		if cut {
			fields["truncated"] = true
		}
		rec := map[string]any{
			"timestamp":     l.TS.UTC().Format(time.RFC3339Nano),
			"host":          host,
			"app":           app,
			"component":     l.Function,
			"unit":          l.Unit,
			"severity":      SeverityName(prio),
			"severity_code": prio,
			"facility":      FacilityName(o.facility(l)),
			"message":       text,
			"fields":        fields,
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(rec)
		return bytes.TrimRight(buf.Bytes(), "\n")
	}
	// RFC 5424: <PRI>1 TIMESTAMP HOST APP PROCID MSGID SD MSG
	sd := "-"
	if l.Function != "" || l.Unit != "" {
		var b strings.Builder
		b.WriteString("[" + SDID)
		if l.Function != "" {
			b.WriteString(` component="` + sdEscape(l.Function) + `"`)
		}
		if l.Unit != "" {
			b.WriteString(` unit="` + sdEscape(l.Unit) + `"`)
		}
		b.WriteString("]")
		sd = b.String()
	}
	return []byte(fmt.Sprintf("<%d>1 %s %s %s %s %s %s %s", pri,
		l.TS.UTC().Format("2006-01-02T15:04:05.000000Z"), sanitizeToken(host, 255), sanitizeToken(app, 48),
		sanitizeToken(l.PID, 128), sanitizeToken(l.Function, 32), sd, text))
}

func sdEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, `]`, `\]`, "\n", " ", "\r", " ").Replace(s)
}

// truncate cuts s to at most max bytes on a character boundary.
func truncate(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s, true
}

// Frame appends a message to buf for a stream transport with octet
// counting (RFC 6587 section 3.4.1, RFC 5425): "LEN SP MSG".
func Frame(buf *bytes.Buffer, msg []byte) {
	fmt.Fprintf(buf, "%d ", len(msg))
	buf.Write(msg)
}
