package logs

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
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

// BatchFileName names a shipped batch after its first entry: the host, the
// entry's time and a hash of its cursor. A batch that is re-sent after a
// crash starts with the same entry, so it gets the same name and replaces
// the earlier copy instead of duplicating it.
func BatchFileName(host string, first Line, format string, gz bool) string {
	h := sha256.Sum256([]byte(first.Cursor))
	name := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '.':
			return r
		}
		return '_'
	}, host)
	if name == "" {
		name = "easyims"
	}
	return fmt.Sprintf("%s_%s_%s.%s", name, first.TS.UTC().Format("20060102T150405.000000Z"),
		hex.EncodeToString(h[:4]), FileExt(format, gz))
}

// EncodeBatch renders lines into a file body.
func EncodeBatch(lines []Line, format, host string, gz bool) ([]byte, error) {
	var buf bytes.Buffer
	var w io.Writer = &buf
	var zw *gzip.Writer
	if gz {
		zw = gzip.NewWriter(&buf)
		w = zw
	}
	enc, err := NewEncoder(w, format, host)
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		if err := enc.Write(l); err != nil {
			return nil, err
		}
	}
	if zw != nil {
		if err := zw.Close(); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}
