package vm

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// A minimal SIP message model for the MWI notifier (the same as the
// conference events listener's in package conf): enough to answer
// SUBSCRIBE, keep the dialogs and send NOTIFYs (RFC 3261,
// RFC 6665). Everything arrives from the TAS on loopback UDP.

type sipHeader struct{ name, value string }

type sipMsg struct {
	request bool
	method  string
	ruri    string
	status  int
	reason  string
	headers []sipHeader
	body    []byte
}

// compact header forms (RFC 3261 §7.3.3, RFC 3515, RFC 3892, RFC 6665).
var compactForms = map[string]string{
	"v": "via", "f": "from", "t": "to", "i": "call-id", "m": "contact", "l": "content-length",
	"c": "content-type", "k": "supported", "o": "event", "r": "refer-to", "b": "referred-by",
	"u": "allow-events", "e": "content-encoding", "s": "subject",
}

func canonical(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if f, ok := compactForms[n]; ok {
		return f
	}
	return n
}

var errBadSIP = errors.New("not a SIP message")

func parseSIP(b []byte) (*sipMsg, error) {
	head, body, ok := bytes.Cut(b, []byte("\r\n\r\n"))
	if !ok {
		head, body, ok = bytes.Cut(b, []byte("\n\n"))
		if !ok {
			head, body = b, nil
		}
	}
	lines := strings.Split(strings.ReplaceAll(string(head), "\r\n", "\n"), "\n")
	if len(lines) == 0 {
		return nil, errBadSIP
	}
	m := &sipMsg{}
	first := strings.TrimSpace(lines[0])
	if strings.HasPrefix(first, "SIP/2.0 ") {
		parts := strings.SplitN(first, " ", 3)
		code, err := strconv.Atoi(parts[1])
		if err != nil || code < 100 || code > 699 {
			return nil, errBadSIP
		}
		m.status = code
		if len(parts) == 3 {
			m.reason = parts[2]
		}
	} else {
		parts := strings.Fields(first)
		if len(parts) != 3 || parts[2] != "SIP/2.0" {
			return nil, errBadSIP
		}
		m.request, m.method, m.ruri = true, strings.ToUpper(parts[0]), parts[1]
	}
	for _, l := range lines[1:] {
		if l == "" {
			continue
		}
		if (l[0] == ' ' || l[0] == '\t') && len(m.headers) > 0 {
			m.headers[len(m.headers)-1].value += " " + strings.TrimSpace(l)
			continue
		}
		name, value, ok := strings.Cut(l, ":")
		if !ok {
			return nil, errBadSIP
		}
		m.headers = append(m.headers, sipHeader{canonical(name), strings.TrimSpace(value)})
	}
	if cl := m.get("content-length"); cl != "" {
		if n, err := strconv.Atoi(cl); err == nil && n >= 0 && n <= len(body) {
			body = body[:n]
		}
	}
	m.body = body
	if m.get("call-id") == "" || m.get("cseq") == "" || m.get("from") == "" || m.get("to") == "" || m.get("via") == "" {
		return nil, errBadSIP
	}
	return m, nil
}

// get is the first value of a header.
func (m *sipMsg) get(name string) string {
	n := canonical(name)
	for _, h := range m.headers {
		if h.name == n {
			return h.value
		}
	}
	return ""
}

// all are every value of a header, comma-separated lists split (outside
// <> and quotes).
func (m *sipMsg) all(name string) []string {
	n := canonical(name)
	var out []string
	for _, h := range m.headers {
		if h.name == n {
			out = append(out, splitList(h.value)...)
		}
	}
	return out
}

func splitList(v string) []string {
	var out []string
	depth, quoted, start := 0, false, 0
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '"':
			quoted = !quoted
		case '<':
			if !quoted {
				depth++
			}
		case '>':
			if !quoted && depth > 0 {
				depth--
			}
		case ',':
			if !quoted && depth == 0 {
				if s := strings.TrimSpace(v[start:i]); s != "" {
					out = append(out, s)
				}
				start = i + 1
			}
		}
	}
	if s := strings.TrimSpace(v[start:]); s != "" {
		out = append(out, s)
	}
	return out
}

// cseq splits CSeq into number and method.
func (m *sipMsg) cseq() (int, string) {
	f := strings.Fields(m.get("cseq"))
	if len(f) != 2 {
		return 0, ""
	}
	n, _ := strconv.Atoi(f[0])
	return n, strings.ToUpper(f[1])
}

// nameAddrURI is the URI of a name-addr or addr-spec header value.
func nameAddrURI(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, '<'); i >= 0 {
		if j := strings.IndexByte(v[i:], '>'); j > 0 {
			return v[i+1 : i+j]
		}
	}
	if i := strings.IndexByte(v, ';'); i >= 0 {
		return v[:i]
	}
	return v
}

// headerParam is a header parameter (after the URI) such as tag or expires.
func headerParam(v, name string) string {
	if i := strings.LastIndexByte(v, '>'); i >= 0 {
		v = v[i+1:]
	} else if i := strings.IndexByte(v, ';'); i >= 0 {
		v = v[i:]
	} else {
		return ""
	}
	for _, p := range strings.Split(v, ";") {
		k, val, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(k, name) {
			return strings.Trim(val, `"`)
		}
	}
	return ""
}

// uriUser is the user part of a SIP URI.
func uriUser(u string) string {
	u = nameAddrURI(u)
	if i := strings.IndexByte(u, ':'); i >= 0 {
		u = u[i+1:]
	}
	at := strings.IndexByte(u, '@')
	if at < 0 {
		return ""
	}
	u = u[:at]
	if i := strings.IndexByte(u, ';'); i >= 0 {
		u = u[:i]
	}
	return u
}

// uriHostPort is where a SIP URI sends to: host and port (5060 by default),
// without parameters.
func uriHostPort(u string) (string, int) {
	u = nameAddrURI(u)
	if i := strings.IndexByte(u, ':'); i >= 0 && strings.HasPrefix(strings.ToLower(u[:i]), "sip") {
		u = u[i+1:]
	}
	if at := strings.LastIndexByte(u, '@'); at >= 0 {
		u = u[at+1:]
	}
	if i := strings.IndexAny(u, ";?"); i >= 0 {
		u = u[:i]
	}
	host, port := u, 5060
	if strings.HasPrefix(u, "[") {
		if j := strings.IndexByte(u, ']'); j > 0 {
			host = u[1:j]
			if rest := u[j+1:]; strings.HasPrefix(rest, ":") {
				if p, err := strconv.Atoi(rest[1:]); err == nil {
					port = p
				}
			}
		}
		return host, port
	}
	if h, p, ok := strings.Cut(u, ":"); ok {
		host = h
		if n, err := strconv.Atoi(p); err == nil {
			port = n
		}
	}
	return host, port
}

// response builds a response to a request: Via, From, To (with toTag when
// To has none), Call-ID and CSeq copied, extra headers after them.
func response(req *sipMsg, code int, reason, toTag string, extra []sipHeader, ctype string, body []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "SIP/2.0 %d %s\r\n", code, reason)
	for _, h := range req.headers {
		if h.name == "via" {
			fmt.Fprintf(&b, "Via: %s\r\n", h.value)
		}
	}
	fmt.Fprintf(&b, "From: %s\r\n", req.get("from"))
	to := req.get("to")
	if toTag != "" && headerParam(to, "tag") == "" {
		to += ";tag=" + toTag
	}
	fmt.Fprintf(&b, "To: %s\r\nCall-ID: %s\r\nCSeq: %s\r\n", to, req.get("call-id"), req.get("cseq"))
	for _, h := range extra {
		fmt.Fprintf(&b, "%s: %s\r\n", h.name, h.value)
	}
	b.WriteString("Server: EasyIMS voicemail\r\n")
	if len(body) > 0 {
		fmt.Fprintf(&b, "Content-Type: %s\r\n", ctype)
	}
	fmt.Fprintf(&b, "Content-Length: %d\r\n\r\n", len(body))
	b.Write(body)
	return b.Bytes()
}
