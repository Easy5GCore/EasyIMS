package testphone

import (
	"fmt"
	"strings"
)

// Evidence that a call was forwarded, read from the SIP messages the test
// lines saw: a 181 to the caller, a Diversion header and History-Info entries
// with a cause on the INVITE the forward target received.

// DiversionEntry is one Diversion header value (RFC 5806).
type DiversionEntry struct {
	URI     string `json:"uri" doc:"Who the call was diverted from"`
	Reason  string `json:"reason" doc:"Why: unconditional, user-busy, no-answer, unavailable..."`
	Counter string `json:"counter" doc:"How many diversions the call has had"`
}

// HistoryEntry is one History-Info entry (RFC 7044).
type HistoryEntry struct {
	URI    string `json:"uri" doc:"The Request-URI the call had at this step"`
	Index  string `json:"index" doc:"The entry's index, such as 1 or 1.1"`
	Cause  string `json:"cause" doc:"The diversion cause (RFC 4458): 302 for unconditional, 486 busy, 408 no reply, 503 not reachable; blank when the entry records no diversion"`
	Reason string `json:"reason" doc:"The Reason header the entry carries, decoded; blank when none"`
}

// ParseDiversion reads the values of Diversion headers.
func ParseDiversion(values []string) []DiversionEntry {
	var out []DiversionEntry
	for _, v := range values {
		for _, part := range splitList(v) {
			e := DiversionEntry{URI: URIOf(part)}
			for _, p := range strings.Split(part, ";")[1:] {
				k, val, _ := strings.Cut(strings.TrimSpace(p), "=")
				switch strings.ToLower(k) {
				case "reason":
					e.Reason = strings.Trim(val, `"`)
				case "counter":
					e.Counter = val
				}
			}
			if e.URI != "" {
				out = append(out, e)
			}
		}
	}
	return out
}

// ParseHistoryInfo reads the values of History-Info headers.
func ParseHistoryInfo(values []string) []HistoryEntry {
	var out []HistoryEntry
	for _, v := range values {
		for _, part := range splitList(v) {
			e := HistoryEntry{URI: URIOf(part)}
			uri := e.URI
			if i := strings.IndexByte(uri, '?'); i >= 0 {
				hdrs := uri[i+1:]
				e.URI = uri[:i]
				for _, h := range strings.Split(hdrs, "&") {
					if k, val, ok := strings.Cut(h, "="); ok && strings.EqualFold(k, "Reason") {
						e.Reason = unescapePct(val)
					}
				}
			}
			if i := strings.Index(strings.ToLower(e.URI), ";cause="); i >= 0 {
				c := e.URI[i+len(";cause="):]
				if j := strings.IndexAny(c, ";?"); j >= 0 {
					c = c[:j]
				}
				e.Cause = c
			}
			if i := strings.Index(part, ">"); i >= 0 {
				for _, p := range strings.Split(part[i+1:], ";") {
					if k, val, ok := strings.Cut(strings.TrimSpace(p), "="); ok && strings.EqualFold(k, "index") {
						e.Index = val
					}
				}
			}
			out = append(out, e)
		}
	}
	return out
}

func unescapePct(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			var v byte
			if _, err := fmt.Sscanf(s[i+1:i+3], "%02x", &v); err == nil {
				b.WriteByte(v)
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// Evidence is what the SIP messages say about whether a call was forwarded.
type Evidence struct {
	// Saw181 is a "181 Call Is Being Forwarded" to the caller.
	Saw181 bool `json:"saw_181" doc:"The caller was sent 181 Call Is Being Forwarded"`
	// Diversions and History are those on the INVITE the target received.
	Diversions []DiversionEntry `json:"diversions" doc:"Diversion headers on the INVITE the forward target received"`
	History    []HistoryEntry   `json:"history" doc:"History-Info entries on the INVITE the forward target received"`
	// TargetRURI is the Request-URI the forward target's INVITE had.
	TargetRURI string `json:"target_ruri" doc:"The Request-URI of the INVITE the forward target received; blank when it received none"`
	// Diverted says whether any of it proves a diversion of the subject's call.
	Diverted bool `json:"diverted" doc:"At least one piece of evidence shows the call was forwarded"`
	// Items are the findings in words, for the step's detail.
	Items []string `json:"items" doc:"What was seen, in words"`
}

// sameNumber reports whether two numbers or URIs are the same phone number
// (digits compared; a national form matches its international form).
func sameNumber(a, b string) bool {
	x, y := digitsOf(numberPart(a)), digitsOf(numberPart(b))
	if x == "" || y == "" {
		return false
	}
	if x == y {
		return true
	}
	if len(x) > len(y) {
		x, y = y, x
	}
	return len(x) >= 7 && strings.HasSuffix(y, x)
}

func numberPart(uri string) string {
	v := strings.TrimSpace(uri)
	for _, p := range []string{"sip:", "sips:", "tel:"} {
		v = strings.TrimPrefix(v, p)
	}
	if i := strings.IndexAny(v, "@;>?"); i >= 0 {
		v = v[:i]
	}
	return v
}

// JudgeDiversion decides, from the provisional responses the caller received
// and the INVITE the forward target received (nil when it received none),
// whether the call to subject was forwarded.
func JudgeDiversion(callerProv []*Msg, targetInvite *Msg, subject string) Evidence {
	ev := Evidence{Diversions: []DiversionEntry{}, History: []HistoryEntry{}, Items: []string{}}
	for _, m := range callerProv {
		if m.Status == 181 {
			ev.Saw181 = true
			ev.Items = append(ev.Items, "the caller was sent 181 Call Is Being Forwarded")
			break
		}
	}
	if targetInvite != nil {
		ev.TargetRURI = targetInvite.URI
		ev.Diversions = ParseDiversion(targetInvite.GetAll("Diversion"))
		ev.History = ParseHistoryInfo(targetInvite.GetAll("History-Info"))
		for _, d := range ev.Diversions {
			if sameNumber(d.URI, subject) {
				ev.Diverted = true
				ev.Items = append(ev.Items, fmt.Sprintf("Diversion header names the subscriber (reason %s, counter %s)", orNone(d.Reason), orNone(d.Counter)))
			}
		}
		for _, h := range ev.History {
			if h.Cause != "" {
				ev.Diverted = true
				ev.Items = append(ev.Items, fmt.Sprintf("History-Info %s records a diversion (cause %s)", orNone(h.Index), h.Cause))
			} else if h.Reason != "" && sameNumber(h.URI, subject) {
				ev.Diverted = true
				ev.Items = append(ev.Items, fmt.Sprintf("History-Info %s for the subscriber carries a Reason (%s)", orNone(h.Index), h.Reason))
			}
		}
	}
	if ev.Saw181 {
		ev.Diverted = true
	}
	if len(ev.Items) == 0 {
		ev.Items = append(ev.Items, "no 181, no Diversion header and no History-Info diversion was seen")
	}
	return ev
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
