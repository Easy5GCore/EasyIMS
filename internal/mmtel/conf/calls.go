package conf

import (
	"strings"
	"sync"
	"time"
)

// Calls remembers the parties of recent calls the TAS asked about (every
// initial INVITE of a subscriber passes it), by Call-ID. When a phone
// REFERs the conference to the other party of one of its calls (Replaces
// names that call), the focus dials that party by the identity the call
// was set up with, whatever the phone put in Refer-To: the remote target,
// a number in any format, or a host without a user part.
type Calls struct {
	mu   sync.Mutex
	by   map[string][]callLeg
	ttl  time.Duration
	max  int
	now  func() time.Time
	last time.Time
}

type callLeg struct {
	at                      time.Time
	sescase                 string // orig or term
	served, ruri, from, pai string
}

// NewCalls keeps calls for ttl, at most max of them.
func NewCalls(ttl time.Duration, max int) *Calls {
	return &Calls{by: map[string][]callLeg{}, ttl: ttl, max: max, now: time.Now}
}

// Record notes one TAS decision's call.
func (c *Calls) Record(callID, sescase, served, ruri, from, pai string) {
	if c == nil || callID == "" || (sescase != "orig" && sescase != "term") {
		return
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Sub(c.last) > time.Minute || len(c.by) >= c.max {
		c.prune(now)
	}
	if len(c.by) >= c.max {
		return
	}
	legs := c.by[callID]
	for _, l := range legs {
		if l.sescase == sescase && l.served == served {
			return
		}
	}
	if len(legs) >= 8 {
		return
	}
	c.by[callID] = append(legs, callLeg{at: now, sescase: sescase, served: served, ruri: ruri, from: from, pai: pai})
}

func (c *Calls) prune(now time.Time) {
	c.last = now
	for id, legs := range c.by {
		if now.Sub(legs[0].at) > c.ttl {
			delete(c.by, id)
		}
	}
}

// Peer is the other party of call callID as seen by me (the phone that
// asked): the callee if me called, the caller if me was called. Empty when
// the call is unknown or me is not one of its parties.
func (c *Calls) Peer(callID, me string) string {
	if c == nil || callID == "" || me == "" {
		return ""
	}
	c.mu.Lock()
	legs := append([]callLeg(nil), c.by[callID]...)
	c.mu.Unlock()
	// Legs where me is the served user say most: orig gives the dialled
	// Request-URI, term the asserted caller.
	for _, l := range legs {
		if !SameParty(l.served, me) {
			continue
		}
		if l.sescase == "orig" {
			return l.ruri
		}
		if p := firstURI(l.pai); p != "" {
			return p
		}
		return firstURI(l.from)
	}
	// Otherwise the other party's own leg: its served user is the peer.
	for _, l := range legs {
		if l.served != "" && !SameParty(l.served, me) {
			return l.served
		}
	}
	return ""
}

// firstURI is the first URI of a header value (name-addr list or bare URI).
func firstURI(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if i := strings.IndexByte(v, '<'); i >= 0 {
		if j := strings.IndexByte(v[i:], '>'); j > 0 {
			return v[i+1 : i+j]
		}
	}
	if i := strings.IndexByte(v, ','); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

// Number is the telephone number of a URI or a bare number: digits with a
// leading + kept, "" when it is not one.
func Number(v string) string {
	u := strings.TrimSpace(firstURI(v))
	low := strings.ToLower(u)
	switch {
	case strings.HasPrefix(low, "tel:"):
		u = u[4:]
	case strings.HasPrefix(low, "sip:"), strings.HasPrefix(low, "sips:"):
		u = u[strings.IndexByte(u, ':')+1:]
		at := strings.IndexByte(u, '@')
		if at < 0 {
			return ""
		}
		u = u[:at]
	}
	if i := strings.IndexAny(u, ";?"); i >= 0 {
		u = u[:i]
	}
	u = strings.NewReplacer("-", "", ".", "", "(", "", ")", "", " ", "").Replace(u)
	if u == "" || u == "+" {
		return ""
	}
	for i, r := range u {
		if r == '+' && i == 0 {
			continue
		}
		if r < '0' || r > '9' {
			return ""
		}
	}
	return u
}

// SameParty compares two identities: by number when both are numbers
// (with or without +), else by URI without parameters, case-insensitively.
func SameParty(a, b string) bool {
	na, nb := Number(a), Number(b)
	if na != "" && nb != "" {
		return strings.TrimPrefix(na, "+") == strings.TrimPrefix(nb, "+")
	}
	strip := func(s string) string {
		s = strings.ToLower(firstURI(s))
		if i := strings.IndexAny(s, ";?"); i >= 0 {
			s = s[:i]
		}
		return s
	}
	return a != "" && strip(a) == strip(b)
}
