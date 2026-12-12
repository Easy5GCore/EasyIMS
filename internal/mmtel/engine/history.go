package engine

import (
	"strconv"
	"strings"
)

// hiEntry is one History-Info entry (RFC 7044).
type hiEntry struct {
	URI    string // without angle brackets, headers (?...) included
	Index  string
	Params []string // other parameters, e.g. "mp=1", "rc=1"
}

// parseHistory splits History-Info header values into entries. Commas
// inside <...> do not split.
func parseHistory(v string) []hiEntry {
	var out []hiEntry
	depth := 0
	start := 0
	flush := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		e := hiEntry{}
		if i := strings.IndexByte(s, '<'); i >= 0 {
			if j := strings.IndexByte(s[i:], '>'); j >= 0 {
				e.URI = s[i+1 : i+j]
				s = s[i+j+1:]
			}
		}
		for _, p := range strings.Split(s, ";") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if strings.HasPrefix(strings.ToLower(p), "index=") {
				e.Index = p[len("index="):]
				continue
			}
			e.Params = append(e.Params, p)
		}
		out = append(out, e)
	}
	for i, r := range v {
		switch r {
		case '<':
			depth++
		case '>':
			depth--
		case ',':
			if depth == 0 {
				flush(v[start:i])
				start = i + 1
			}
		}
	}
	flush(v[start:])
	return out
}

// diversions counts entries that record a diversion (a cause URI
// parameter, RFC 4458).
func diversions(h []hiEntry) int {
	n := 0
	for _, e := range h {
		if strings.Contains(strings.ToLower(e.URI), ";cause=") {
			n++
		}
	}
	return n
}

func reasonText(cause int) string {
	switch cause {
	case 302:
		return "Moved Temporarily"
	case 404:
		return "Not Found"
	case 408:
		return "Request Timeout"
	case 486:
		return "Busy Here"
	case 503:
		return "Service Unavailable"
	}
	return "Diverted"
}

// historyWith returns the complete History-Info value after diverting
// from served to target with a cause (TS 24.604 §4.5.2.6.2): the served
// user's entry gets a Reason, and the target is added with the cause URI
// parameter and mp pointing at the served user's entry.
func historyWith(h []hiEntry, served, target string, cause int) string {
	entries := append([]hiEntry(nil), h...)
	idx := -1
	for i := len(entries) - 1; i >= 0; i-- {
		if sameIdentity(stripHeaders(entries[i].URI), served) {
			idx = i
			break
		}
	}
	reason := "?Reason=SIP%3Bcause%3D" + strconv.Itoa(cause) + "%3Btext%3D%22" + strings.ReplaceAll(reasonText(cause), " ", "%20") + "%22"
	if idx < 0 {
		next := "1"
		if len(entries) > 0 {
			last := entries[len(entries)-1].Index
			if last == "" {
				last = strconv.Itoa(len(entries))
			}
			next = last + ".1"
		}
		entries = append(entries, hiEntry{URI: stripHeaders(served), Index: next})
		idx = len(entries) - 1
	}
	if !strings.Contains(entries[idx].URI, "?") {
		entries[idx].URI += reason
	}
	parent := entries[idx].Index
	if parent == "" {
		parent = "1"
		entries[idx].Index = parent
	}
	t := withCause(target, cause)
	entries = append(entries, hiEntry{URI: t, Index: parent + ".1", Params: []string{"mp=" + parent}})
	var parts []string
	for _, e := range entries {
		s := "<" + e.URI + ">"
		if e.Index != "" {
			s += ";index=" + e.Index
		}
		for _, p := range e.Params {
			s += ";" + p
		}
		parts = append(parts, s)
	}
	return clean(strings.Join(parts, ","))
}

func stripHeaders(u string) string {
	if i := strings.IndexByte(u, '?'); i >= 0 {
		return u[:i]
	}
	return u
}

// withCause adds the RFC 4458 cause parameter to a SIP URI.
func withCause(u string, cause int) string {
	if strings.Contains(strings.ToLower(u), ";cause=") {
		return u
	}
	return u + ";cause=" + strconv.Itoa(cause)
}

// diversionHeader is an RFC 5806 Diversion value for carriers.
func diversionHeader(served string, cause, counter int) string {
	reason := map[int]string{302: "unconditional", 486: "user-busy", 408: "no-answer", 503: "unavailable", 404: "unavailable"}[cause]
	if reason == "" {
		reason = "unknown"
	}
	return clean("<" + stripHeaders(served) + ">;reason=" + reason + ";counter=" + strconv.Itoa(counter))
}

// clean drops characters that cannot appear in a header value.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}
