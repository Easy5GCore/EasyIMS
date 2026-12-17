package logs

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Line is a log entry with the function it belongs to.
type Line struct {
	agentapi.LogEntry
	Function string `json:"function"`
}

// Formats for exports and shipped files.
const (
	FormatJSONL  = "jsonl"
	FormatSyslog = "syslog"
)

var severities = [8]string{"emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"}

// SeverityName returns the syslog name of a priority.
func SeverityName(p int) string {
	if p < 0 || p > 7 {
		return "info"
	}
	return severities[p]
}

// jsonLine is the JSON-lines record (one object per line).
type jsonLine struct {
	TS       string `json:"ts"`
	Host     string `json:"host"`
	Function string `json:"function,omitempty"`
	Unit     string `json:"unit,omitempty"`
	Priority int    `json:"priority"`
	Severity string `json:"severity"`
	Ident    string `json:"ident,omitempty"`
	PID      string `json:"pid,omitempty"`
	Message  string `json:"message"`
	Cursor   string `json:"cursor"`
}

// Encoder writes lines in one format.
type Encoder struct {
	w      io.Writer
	host   string
	format string
	enc    *json.Encoder
}

// NewEncoder returns an encoder for format ("jsonl" or "syslog").
func NewEncoder(w io.Writer, format, host string) (*Encoder, error) {
	e := &Encoder{w: w, host: sanitizeToken(host, 255), format: format}
	switch format {
	case FormatJSONL:
		e.enc = json.NewEncoder(w)
		e.enc.SetEscapeHTML(false)
	case FormatSyslog:
	default:
		return nil, fmt.Errorf("unknown format %q", format)
	}
	return e, nil
}

// Write writes one line.
func (e *Encoder) Write(l Line) error {
	if e.format == FormatJSONL {
		return e.enc.Encode(jsonLine{
			TS: l.TS.UTC().Format(time.RFC3339Nano), Host: e.host, Function: l.Function, Unit: l.Unit,
			Priority: l.Priority, Severity: SeverityName(l.Priority), Ident: l.Ident, PID: l.PID,
			Message: l.Message, Cursor: l.Cursor,
		})
	}
	_, err := io.WriteString(e.w, SyslogLine(e.host, l))
	return err
}

// SyslogLine formats an RFC 5424 line: <PRI>1 TIMESTAMP HOST APP PROCID
// MSGID - MSG, with the function as MSGID. Line breaks inside the message
// are escaped so that every entry is one line.
func SyslogLine(host string, l Line) string {
	fac := l.Facility
	if fac < 0 || fac > 23 {
		fac = 3 // daemon
	}
	prio := l.Priority
	if prio < 0 || prio > 7 {
		prio = 6
	}
	msg := strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(l.Message)
	return fmt.Sprintf("<%d>1 %s %s %s %s %s - %s\n",
		fac*8+prio,
		l.TS.UTC().Format("2006-01-02T15:04:05.000000Z"),
		sanitizeToken(host, 255),
		sanitizeToken(l.Ident, 48),
		sanitizeToken(l.PID, 128),
		sanitizeToken(l.Function, 32),
		msg)
}

// sanitizeToken makes s a printable-ASCII token without spaces, or "-".
func sanitizeToken(s string, max int) string {
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < max; i++ {
		c := s[i]
		if c > 32 && c < 127 {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "-"
	}
	return b.String()
}

// FileExt returns the file extension for a format.
func FileExt(format string, gz bool) string {
	ext := "log"
	if format == FormatJSONL {
		ext = "jsonl"
	}
	if gz {
		ext += ".gz"
	}
	return ext
}
