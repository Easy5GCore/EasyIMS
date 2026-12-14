package testphone

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Msg is one SIP message, a request (Method set) or a response (Status
// set). Only what the test phone needs is parsed: the start line, the
// headers in order, and the body.
type Msg struct {
	Method string
	URI    string
	Status int
	Reason string
	Hdr    []Header
	Body   []byte
}

// Header is one header line.
type Header struct{ Name, Value string }

var compact = map[string]string{"v": "Via", "f": "From", "t": "To", "i": "Call-ID", "m": "Contact", "l": "Content-Length", "c": "Content-Type", "k": "Supported"}

func canon(n string) string {
	n = strings.TrimSpace(n)
	if full, ok := compact[strings.ToLower(n)]; ok {
		return full
	}
	return n
}

// ParseMsg parses a datagram.
func ParseMsg(b []byte) (*Msg, error) {
	head, body, _ := bytes.Cut(b, []byte("\r\n\r\n"))
	lines := strings.Split(string(head), "\r\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		return nil, errors.New("empty message")
	}
	m := &Msg{}
	first := strings.SplitN(lines[0], " ", 3)
	switch {
	case len(first) >= 2 && strings.HasPrefix(first[0], "SIP/2.0"):
		code, err := strconv.Atoi(first[1])
		if err != nil {
			return nil, fmt.Errorf("bad status line %q", lines[0])
		}
		m.Status = code
		if len(first) == 3 {
			m.Reason = first[2]
		}
	case len(first) == 3 && first[2] == "SIP/2.0":
		m.Method, m.URI = first[0], first[1]
	default:
		return nil, fmt.Errorf("bad start line %q", lines[0])
	}
	for _, l := range lines[1:] {
		if l == "" {
			continue
		}
		if (l[0] == ' ' || l[0] == '\t') && len(m.Hdr) > 0 {
			m.Hdr[len(m.Hdr)-1].Value += " " + strings.TrimSpace(l)
			continue
		}
		n, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		m.Hdr = append(m.Hdr, Header{canon(n), strings.TrimSpace(v)})
	}
	m.Body = body
	if cl := m.Get("Content-Length"); cl != "" {
		if n, err := strconv.Atoi(cl); err == nil && n >= 0 && n < len(m.Body) {
			m.Body = m.Body[:n]
		}
	}
	return m, nil
}

// Get returns the first header of the name ("" when absent).
func (m *Msg) Get(name string) string {
	for _, h := range m.Hdr {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

// GetAll returns every header of the name, splitting comma-joined lists of
// the headers that may be sent that way (Via, Record-Route, Route,
// Service-Route, Path).
func (m *Msg) GetAll(name string) []string {
	var out []string
	split := strings.EqualFold(name, "Via") || strings.EqualFold(name, "Record-Route") || strings.EqualFold(name, "Route") ||
		strings.EqualFold(name, "Service-Route") || strings.EqualFold(name, "Path")
	for _, h := range m.Hdr {
		if !strings.EqualFold(h.Name, name) {
			continue
		}
		if split {
			out = append(out, splitList(h.Value)...)
		} else {
			out = append(out, h.Value)
		}
	}
	return out
}

// splitList splits a comma-separated header value, not inside <...> or
// quotes.
func splitList(v string) []string {
	var out []string
	depth, q, start := 0, false, 0
	for i, r := range v {
		switch {
		case r == '"':
			q = !q
		case q:
		case r == '<':
			depth++
		case r == '>':
			depth--
		case r == ',' && depth == 0:
			out = append(out, strings.TrimSpace(v[start:i]))
			start = i + 1
		}
	}
	if s := strings.TrimSpace(v[start:]); s != "" {
		out = append(out, s)
	}
	return out
}

// Add appends a header.
func (m *Msg) Add(name, value string) { m.Hdr = append(m.Hdr, Header{name, value}) }

// Set replaces every header of the name with one value.
func (m *Msg) Set(name, value string) {
	out := m.Hdr[:0:0]
	done := false
	for _, h := range m.Hdr {
		if strings.EqualFold(h.Name, name) {
			if !done {
				out = append(out, Header{h.Name, value})
				done = true
			}
			continue
		}
		out = append(out, h)
	}
	if !done {
		out = append(out, Header{name, value})
	}
	m.Hdr = out
}

// Bytes serialises the message, setting Content-Length.
func (m *Msg) Bytes() []byte {
	var b bytes.Buffer
	if m.Method != "" {
		fmt.Fprintf(&b, "%s %s SIP/2.0\r\n", m.Method, m.URI)
	} else {
		fmt.Fprintf(&b, "SIP/2.0 %d %s\r\n", m.Status, m.Reason)
	}
	for _, h := range m.Hdr {
		if strings.EqualFold(h.Name, "Content-Length") {
			continue
		}
		fmt.Fprintf(&b, "%s: %s\r\n", h.Name, h.Value)
	}
	fmt.Fprintf(&b, "Content-Length: %d\r\n\r\n", len(m.Body))
	b.Write(m.Body)
	return b.Bytes()
}

// CSeq returns the sequence number and the method of the CSeq header.
func (m *Msg) CSeq() (int, string) {
	f := strings.Fields(m.Get("CSeq"))
	if len(f) != 2 {
		return 0, ""
	}
	n, _ := strconv.Atoi(f[0])
	return n, f[1]
}

// Param returns a header parameter (";tag=x") of a name-addr or a Via.
func Param(v, name string) string {
	for _, p := range strings.Split(v, ";")[1:] {
		k, val, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(k, name) {
			return strings.Trim(val, `"`)
		}
	}
	return ""
}

// URIOf returns the URI inside a name-addr ("<sip:a@b>;tag=x" -> "sip:a@b").
func URIOf(v string) string {
	if i := strings.Index(v, "<"); i >= 0 {
		if j := strings.Index(v[i:], ">"); j > 0 {
			return v[i+1 : i+j]
		}
	}
	u, _, _ := strings.Cut(strings.TrimSpace(v), ";")
	return u
}

// authParams parses `Digest a=b, c="d"` into a map (keys lower case).
func authParams(v string) map[string]string {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, ' '); i > 0 && strings.EqualFold(v[:i], "Digest") {
		v = v[i+1:]
	}
	out := map[string]string{}
	for _, p := range splitList(v) {
		k, val, ok := strings.Cut(p, "=")
		if !ok {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(k))] = strings.Trim(strings.TrimSpace(val), `"`)
	}
	return out
}
