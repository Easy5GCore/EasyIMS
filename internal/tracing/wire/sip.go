package wire

import (
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// SIPHeader is one header line (folded lines joined).
type SIPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// SIPMessage is a parsed SIP request or response.
type SIPMessage struct {
	Request    bool
	Method     string // request method
	RequestURI string
	Status     int // response status
	Reason     string
	Headers    []SIPHeader
	Body       []byte
}

// compact maps RFC 3261 §7.3.3 (and later) compact header forms.
var compact = map[string]string{
	"i": "call-id", "f": "from", "t": "to", "v": "via", "m": "contact", "l": "content-length",
	"c": "content-type", "k": "supported", "s": "subject", "e": "content-encoding", "o": "event",
	"u": "allow-events", "r": "refer-to", "b": "referred-by", "x": "session-expires",
	"j": "reject-contact", "a": "accept-contact", "d": "request-disposition", "y": "identity",
}

func canonName(n string) string {
	n = strings.ToLower(strings.TrimSpace(n))
	if c, ok := compact[n]; ok {
		return c
	}
	return n
}

var sipMethodRe = regexp.MustCompile(`^[A-Z][A-Z_-]{1,31}$`)

// parseStartLine reports whether line is a SIP start line.
func parseStartLine(line string, m *SIPMessage) bool {
	if rest, ok := strings.CutPrefix(line, "SIP/2.0 "); ok {
		code, reason, _ := strings.Cut(rest, " ")
		n, err := strconv.Atoi(code)
		if err != nil || n < 100 || n > 699 {
			return false
		}
		m.Status, m.Reason = n, strings.TrimSpace(reason)
		return true
	}
	parts := strings.SplitN(line, " ", 3)
	if len(parts) != 3 || parts[2] != "SIP/2.0" || !sipMethodRe.MatchString(parts[0]) {
		return false
	}
	m.Request, m.Method, m.RequestURI = true, parts[0], parts[1]
	return true
}

// LooksLikeSIP reports whether b starts with a SIP start line.
func LooksLikeSIP(b []byte) bool {
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		if len(b) > 256 {
			return false
		}
		i = len(b)
	}
	line := strings.TrimRight(string(b[:i]), "\r")
	var m SIPMessage
	return parseStartLine(line, &m)
}

var sipStartRe = regexp.MustCompile(`(?m)^(?:[A-Z][A-Z_-]{1,31} [^ \r\n]+ SIP/2\.0|SIP/2\.0 [1-6][0-9][0-9] )`)

// FindSIPStart returns the offset of the first SIP start line in b at or
// after from, or -1.
func FindSIPStart(b []byte, from int) int {
	for from < len(b) {
		loc := sipStartRe.FindIndex(b[from:])
		if loc == nil {
			return -1
		}
		at := from + loc[0]
		if at == 0 || b[at-1] == '\n' {
			return at
		}
		from = at + 1
	}
	return -1
}

var errNotSIP = errors.New("not a SIP message")

// SIPFrame finds the end of the SIP message at the start of a stream
// buffer (RFC 3261 §18.3: framing by Content-Length). complete is false
// while more bytes are needed.
func SIPFrame(b []byte) (n int, complete bool, err error) {
	if !LooksLikeSIP(b) {
		if bytes.IndexByte(b, '\n') >= 0 || len(b) > 256 {
			return 0, false, errNotSIP
		}
		return 0, false, nil
	}
	end := bytes.Index(b, []byte("\r\n\r\n"))
	if end < 0 {
		if len(b) > 64<<10 {
			return 0, false, errors.New("SIP headers exceed 64 KiB")
		}
		return 0, false, nil
	}
	hdr := b[:end]
	cl := 0
	for _, line := range bytes.Split(hdr, []byte("\r\n"))[1:] {
		name, val, ok := bytes.Cut(line, []byte(":"))
		if !ok {
			continue
		}
		if canonName(string(name)) == "content-length" {
			v, err := strconv.Atoi(strings.TrimSpace(string(val)))
			if err != nil || v < 0 || v > 1<<20 {
				return 0, false, errors.New("bad Content-Length")
			}
			cl = v
		}
	}
	total := end + 4 + cl
	if len(b) < total {
		return 0, false, nil
	}
	return total, true, nil
}

// ParseSIP parses one SIP message.
func ParseSIP(b []byte) (*SIPMessage, error) {
	hdrEnd := bytes.Index(b, []byte("\r\n\r\n"))
	sepLen := 4
	if hdrEnd < 0 {
		if i := bytes.Index(b, []byte("\n\n")); i >= 0 {
			hdrEnd, sepLen = i, 2
		} else {
			hdrEnd, sepLen = len(b), 0
		}
	}
	lines := strings.Split(strings.ReplaceAll(string(b[:hdrEnd]), "\r\n", "\n"), "\n")
	m := &SIPMessage{}
	if len(lines) == 0 || !parseStartLine(strings.TrimRight(lines[0], "\r "), m) {
		return nil, errNotSIP
	}
	for _, l := range lines[1:] {
		if l == "" {
			continue
		}
		if (l[0] == ' ' || l[0] == '\t') && len(m.Headers) > 0 {
			m.Headers[len(m.Headers)-1].Value += " " + strings.TrimSpace(l)
			continue
		}
		name, val, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		m.Headers = append(m.Headers, SIPHeader{Name: strings.TrimSpace(name), Value: strings.TrimSpace(val)})
	}
	body := b[min(hdrEnd+sepLen, len(b)):]
	if cl := m.Header("content-length"); cl != "" {
		if n, err := strconv.Atoi(cl); err == nil && n >= 0 && n < len(body) {
			body = body[:n]
		}
	}
	m.Body = body
	return m, nil
}

// Header returns the first value of a header (compact forms accepted).
func (m *SIPMessage) Header(name string) string {
	n := canonName(name)
	for _, h := range m.Headers {
		if canonName(h.Name) == n {
			return h.Value
		}
	}
	return ""
}

// Headers returns every value of a header, comma-separated values split.
func (m *SIPMessage) HeaderValues(name string) []string {
	n := canonName(name)
	var out []string
	for _, h := range m.Headers {
		if canonName(h.Name) == n {
			out = append(out, SplitList(h.Value)...)
		}
	}
	return out
}

// CallID returns the Call-ID.
func (m *SIPMessage) CallID() string { return m.Header("call-id") }

// CSeq returns the CSeq number and method.
func (m *SIPMessage) CSeq() (int, string) {
	num, method, _ := strings.Cut(m.Header("cseq"), " ")
	n, _ := strconv.Atoi(strings.TrimSpace(num))
	return n, strings.TrimSpace(method)
}

// SplitList splits a comma-separated header value, respecting quotes and
// angle brackets.
func SplitList(v string) []string {
	var out []string
	depth, quoted, start := 0, false, 0
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c == '"' && (i == 0 || v[i-1] != '\\'):
			quoted = !quoted
		case quoted:
		case c == '<':
			depth++
		case c == '>':
			if depth > 0 {
				depth--
			}
		case c == ',' && depth == 0:
			if s := strings.TrimSpace(v[start:i]); s != "" {
				out = append(out, s)
			}
			start = i + 1
		}
	}
	if s := strings.TrimSpace(v[start:]); s != "" {
		out = append(out, s)
	}
	return out
}

// NameAddr is a parsed From/To/Contact/P-Asserted-Identity value.
type NameAddr struct {
	Display string
	URI     string
	Params  map[string]string
}

// ParseNameAddr parses `"Display" <uri>;params` or `uri;params`.
func ParseNameAddr(v string) NameAddr {
	v = strings.TrimSpace(v)
	na := NameAddr{Params: map[string]string{}}
	var rest string
	if i := strings.IndexByte(v, '<'); i >= 0 {
		j := strings.IndexByte(v[i:], '>')
		if j < 0 {
			na.URI = strings.TrimSpace(v[i+1:])
			return na
		}
		na.Display = strings.Trim(strings.TrimSpace(v[:i]), `"`)
		na.URI = v[i+1 : i+j]
		rest = v[i+j+1:]
	} else {
		uri, r, _ := strings.Cut(v, ";")
		na.URI, rest = strings.TrimSpace(uri), ";"+r
	}
	for _, p := range strings.Split(rest, ";") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		k, val, _ := strings.Cut(p, "=")
		na.Params[strings.ToLower(k)] = strings.Trim(val, `"`)
	}
	return na
}

// URIUser returns the user part of a SIP/tel URI ("+15551234" for tel URIs).
func URIUser(uri string) string {
	u := strings.TrimSpace(uri)
	if i := strings.IndexByte(u, ':'); i >= 0 && i < 6 {
		u = u[i+1:]
	}
	if strings.HasPrefix(strings.ToLower(uri), "tel:") {
		u, _, _ = strings.Cut(u, ";")
		return u
	}
	at := strings.LastIndexByte(u, '@')
	if at < 0 {
		return ""
	}
	user, _, _ := strings.Cut(u[:at], ";")
	return user
}

// URIHost returns the host part of a SIP URI.
func URIHost(uri string) string {
	u := strings.TrimSpace(uri)
	if i := strings.IndexByte(u, ':'); i >= 0 && i < 6 {
		u = u[i+1:]
	}
	if at := strings.LastIndexByte(u, '@'); at >= 0 {
		u = u[at+1:]
	}
	u, _, _ = strings.Cut(u, ";")
	u, _, _ = strings.Cut(u, "?")
	if strings.HasPrefix(u, "[") {
		if j := strings.IndexByte(u, ']'); j > 0 {
			return u[1:j]
		}
	}
	if h, _, ok := strings.Cut(u, ":"); ok {
		return h
	}
	return u
}

// ViaHost returns the sent-by host of a Via value (received= wins).
func ViaHost(via string) string {
	_, rest, _ := strings.Cut(strings.TrimSpace(via), " ")
	sentBy, params, _ := strings.Cut(strings.TrimSpace(rest), ";")
	for _, p := range strings.Split(params, ";") {
		if k, v, ok := strings.Cut(strings.TrimSpace(p), "="); ok && strings.EqualFold(k, "received") {
			return v
		}
	}
	return URIHost("sip:" + strings.TrimSpace(sentBy))
}

// SDP is a summary of a session description.
type SDP struct {
	Origin string     `json:"origin,omitempty"`
	ConnIP string     `json:"conn_ip,omitempty"`
	Media  []SDPMedia `json:"media"`
}

// SDPMedia is one m= line.
type SDPMedia struct {
	Type      string   `json:"type"`
	Port      int      `json:"port"`
	Proto     string   `json:"proto"`
	ConnIP    string   `json:"conn_ip,omitempty"`
	Codecs    []string `json:"codecs"`
	Direction string   `json:"direction"`
	Bandwidth string   `json:"bandwidth,omitempty"`
	// Preconditions are the a=curr/a=des lines (QoS preconditions, RFC 3312).
	Preconditions []string `json:"preconditions,omitempty"`
}

// ParseSDP summarises an SDP body; nil if it isn't one.
func ParseSDP(body []byte) *SDP {
	s := string(body)
	if !strings.HasPrefix(strings.TrimLeft(s, "\r\n "), "v=0") {
		return nil
	}
	out := &SDP{Media: []SDPMedia{}}
	var cur *SDPMedia
	rtpmap := map[string]string{}
	finish := func() {
		if cur == nil {
			return
		}
		for i, f := range cur.Codecs {
			if n, ok := rtpmap[f]; ok {
				cur.Codecs[i] = n
			}
		}
		if cur.Direction == "" {
			cur.Direction = "sendrecv"
		}
		out.Media = append(out.Media, *cur)
	}
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if len(line) < 2 || line[1] != '=' {
			continue
		}
		v := line[2:]
		switch line[0] {
		case 'o':
			out.Origin = v
		case 'c':
			f := strings.Fields(v)
			if len(f) == 3 {
				ip, _, _ := strings.Cut(f[2], "/")
				if cur != nil {
					cur.ConnIP = ip
				} else {
					out.ConnIP = ip
				}
			}
		case 'm':
			finish()
			rtpmap = map[string]string{}
			f := strings.Fields(v)
			m := SDPMedia{Codecs: []string{}}
			if len(f) >= 3 {
				m.Type, m.Proto = f[0], f[2]
				m.Port, _ = strconv.Atoi(strings.Split(f[1], "/")[0])
				m.Codecs = append(m.Codecs, f[3:]...)
			}
			cur = &m
		case 'b':
			if cur != nil {
				cur.Bandwidth = v
			}
		case 'a':
			if cur == nil {
				continue
			}
			switch {
			case v == "sendrecv" || v == "sendonly" || v == "recvonly" || v == "inactive":
				cur.Direction = v
			case strings.HasPrefix(v, "rtpmap:"):
				pt, enc, _ := strings.Cut(strings.TrimPrefix(v, "rtpmap:"), " ")
				rtpmap[pt] = enc
			case strings.HasPrefix(v, "curr:") || strings.HasPrefix(v, "des:"):
				cur.Preconditions = append(cur.Preconditions, v)
			}
		}
	}
	finish()
	return out
}
