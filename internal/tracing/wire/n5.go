package wire

import (
	"bytes"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// HEPProtoLog is the HEP protocol type of a log record, which Kamailio's
// siptrace hlog() sends.
const HEPProtoLog = 100

// N5 records. The P-CSCF reports each N5 (Npcf_PolicyAuthorization, TS
// 29.514) request it sends and the answer it gets as a HEP log record
// correlated by the SIP Call-ID (kamailio_pcscf.cfg, route N5_TRACE_REQ and
// N5_TRACE_RSP). The text is HTTP-like:
//
//	POST http://scp.5gc.example:7777/npcf-policyauthorization/v1/app-sessions HTTP/2
//	<SBI request headers>
//	x-easyims-n5: call
//
//	<JSON body>
//
// and for the answer
//
//	HTTP/2 201
//	x-easyims-n5: call
//	x-easyims-request: POST http://scp.5gc.example:7777/npcf-policyauthorization/v1/app-sessions
//	location: http://.../app-sessions/3
//
//	<JSON body>
//
// An answer status under 100 is a curl error code: no HTTP answer at all.

// N5UseHeader names what the request was for (registration, call); every
// record has it, which tells an N5 record from any other log text.
const N5UseHeader = "x-easyims-n5"

// N5RequestHeader is the request an answer belongs to.
const N5RequestHeader = "x-easyims-request"

// N5FromHeader marks a notification from the PCF (TS 29.514 5.5.1: POST
// {notifUri}/terminate or /notify) and the P-CSCF's answer to it: the
// PCF's address. Records without it are the P-CSCF's own requests.
const N5FromHeader = "x-easyims-from"

// N5Message is a decoded N5 record.
type N5Message struct {
	Request bool
	Method  string // the request's method (for an answer, its request's)
	URL     string // the request URL as sent
	Path    string // the URL's path
	Host    string // the URL's host:port (the SCP)
	Status  int    // answer: HTTP status, or a curl error code under 100
	Use     string // registration, call
	From    string // a notification from the PCF (and its answer): the PCF's address
	Headers []Field
	Body    []byte
}

// Field is a header of an N5 record.
type Field struct{ Name, Value string }

// Header returns the first value of a header (case-insensitive).
func (m *N5Message) Header(name string) string {
	for _, h := range m.Headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

// IsN5 tells whether a log record's text is an N5 record.
func IsN5(b []byte) bool {
	head, _ := splitN5(b)
	first, rest, _ := bytes.Cut(head, []byte("\n"))
	if !bytes.HasPrefix(first, []byte("HTTP/2 ")) && !bytes.HasSuffix(bytes.TrimRight(first, "\r"), []byte(" HTTP/2")) {
		return false
	}
	return bytes.Contains(bytes.ToLower(rest), []byte(N5UseHeader+":"))
}

func splitN5(b []byte) (head, body []byte) {
	if i := bytes.Index(b, []byte("\r\n\r\n")); i >= 0 {
		return b[:i], b[i+4:]
	}
	if i := bytes.Index(b, []byte("\n\n")); i >= 0 {
		return b[:i], b[i+2:]
	}
	return b, nil
}

// ParseN5 decodes an N5 record.
func ParseN5(b []byte) (*N5Message, error) {
	if !IsN5(b) {
		return nil, errors.New("n5: not an N5 record")
	}
	head, body := splitN5(b)
	lines := strings.Split(strings.ReplaceAll(string(head), "\r\n", "\n"), "\n")
	m := &N5Message{Body: body}
	first := strings.TrimSpace(lines[0])
	if rest, ok := strings.CutPrefix(first, "HTTP/2 "); ok {
		code, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
		n, err := strconv.Atoi(code)
		if err != nil {
			return nil, errors.New("n5: bad status line")
		}
		m.Status = n
	} else {
		m.Request = true
		m.Method, m.URL = splitRequestLine(strings.TrimSuffix(first, " HTTP/2"))
		if m.Method == "" {
			return nil, errors.New("n5: bad request line")
		}
	}
	for _, l := range lines[1:] {
		name, value, ok := strings.Cut(l, ":")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		m.Headers = append(m.Headers, Field{Name: strings.TrimSpace(name), Value: strings.TrimSpace(value)})
	}
	m.Use = m.Header(N5UseHeader)
	m.From = m.Header(N5FromHeader)
	if !m.Request {
		m.Method, m.URL = splitRequestLine(m.Header(N5RequestHeader))
	}
	if u, err := url.Parse(m.URL); err == nil {
		m.Path, m.Host = u.Path, u.Host
	} else {
		m.Path = m.URL
	}
	return m, nil
}

func splitRequestLine(s string) (method, target string) {
	method, target, _ = strings.Cut(strings.TrimSpace(s), " ")
	if method == "" || strings.ToUpper(method) != method {
		return "", ""
	}
	return method, strings.TrimSpace(target)
}

// N5Operation names the Npcf_PolicyAuthorization operation of a request.
func N5Operation(method, path string) string {
	p := strings.TrimSuffix(path, "/")
	_, rest, ok := strings.Cut(p, "/app-sessions")
	switch {
	case !ok && method == "POST" && strings.HasSuffix(p, "/terminate"):
		return "Terminate"
	case !ok && method == "POST" && strings.HasSuffix(p, "/notify"):
		return "Notify"
	case !ok:
		return method
	case rest == "" && method == "POST":
		return "Create"
	case strings.HasSuffix(rest, "/delete") && method == "POST":
		return "Delete"
	case strings.HasSuffix(rest, "/events-subscription"):
		return "Subscribe"
	case method == "PATCH":
		return "Update"
	case method == "GET":
		return "Get"
	case method == "DELETE":
		return "Delete"
	}
	return method
}

// N5ShortPath is the path after the API root ("app-sessions/3/delete"),
// or for a notification its kind ("terminate", "notify"): the rest of a
// notifUri only names the session.
func N5ShortPath(path string) string {
	if i := strings.Index(path, "/npcf-policyauthorization/v1/"); i >= 0 {
		return path[i+len("/npcf-policyauthorization/v1/"):]
	}
	for _, n := range []string{"terminate", "notify"} {
		if strings.HasSuffix(path, "/"+n) {
			return n
		}
	}
	return strings.TrimPrefix(path, "/")
}

// N5StatusText is the reason phrase of an answer, or what a curl error
// code (no HTTP answer) means.
func N5StatusText(code int) string {
	if code >= 100 {
		return httpStatusText[code]
	}
	switch code {
	case 6:
		return "no answer: the SCP's name does not resolve"
	case 7:
		return "no answer: cannot connect to the SCP"
	case 16:
		return "no answer: HTTP/2 error"
	case 28:
		return "no answer: timed out"
	case 52:
		return "no answer: the SCP closed the connection"
	case 55, 56:
		return "no answer: the connection failed"
	}
	return "no answer"
}

var httpStatusText = map[int]string{
	200: "OK", 201: "Created", 204: "No Content", 303: "See Other", 307: "Temporary Redirect", 308: "Permanent Redirect",
	400: "Bad Request", 401: "Unauthorized", 403: "Forbidden", 404: "Not Found", 405: "Method Not Allowed",
	408: "Request Timeout", 411: "Length Required", 413: "Payload Too Large", 415: "Unsupported Media Type",
	429: "Too Many Requests", 500: "Internal Server Error", 501: "Not Implemented", 503: "Service Unavailable",
	504: "Gateway Timeout",
}

// n5SecretRe finds header values that must not be stored: an OAuth token or
// a cookie, should a script ever add one.
var n5SecretRe = regexp.MustCompile(`(?im)^(authorization|proxy-authorization|cookie|set-cookie)[ \t]*:[ \t]*([^\r\n]*)`)

// MaskN5 hides credentials in an N5 record's headers.
func MaskN5(b []byte) []byte {
	head, _ := splitN5(b)
	ms := n5SecretRe.FindAllSubmatchIndex(head, -1)
	if len(ms) == 0 {
		return b
	}
	out := append([]byte(nil), b...)
	for _, m := range ms {
		for i := m[4]; i < m[5]; i++ {
			out[i] = SIPMaskFill
		}
	}
	return out
}
