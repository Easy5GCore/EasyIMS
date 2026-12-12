package tracing

import (
	"context"
	"strings"

	"github.com/paulmataruso/easyims/internal/tracing/wire"
)

// Who a UE column is, and which side of the call each party is on, from
// what the dialog's own SIP says, resolved against the HSS.

// SubscriberRef is the subscriber behind a UE column.
type SubscriberRef struct {
	IMSI   string `json:"imsi,omitempty" required:"false"`
	MSISDN string `json:"msisdn,omitempty" required:"false"`
	IMPU   string `json:"impu,omitempty" required:"false" doc:"The public identity the messages use for this UE"`
	Known  bool   `json:"known" doc:"Found in the HSS; otherwise only what the messages say"`
}

// SubscriberFinder resolves an IMSI or a phone number to the HSS
// subscriber's IMSI and MSISDN.
type SubscriberFinder func(ctx context.Context, id string) (imsi, msisdn string, ok bool)

// SetSubscriberFinder lets the ladder name UEs by subscriber.
func (s *Service) SetSubscriberFinder(f SubscriberFinder) {
	s.mu.Lock()
	s.findSub = f
	s.mu.Unlock()
}

// partyRoles take part in a call as an end: they originate (MO) or
// terminate (MT) it. The CSCFs only relay.
var partyRoles = map[string]bool{RoleUE: true, RolePSTN: true, RoleCarrier: true}

// sessionMethods start what MO/MT describes: a call or an SMS.
var sessionMethods = map[string]bool{"INVITE": true, "MESSAGE": true}

type ueIdent struct {
	call []string // identities the call or SMS uses, best first
	reg  []string // identities its registration uses
	dir  string
}

func addUEIdent(l *[]string, vals ...string) {
	for _, v := range vals {
		if u := identURI(v); u != "" && !containsStr(*l, u) {
			*l = append(*l, u)
		}
	}
}

// annotate sets Direction on the parties of the dialog and Subscriber on
// its UEs. col maps a message's endpoints to participant indexes.
func (s *Service) annotate(ctx context.Context, parts []Participant, msgs []*msgRow, col func(i int) (from, to int)) {
	ids := make([]ueIdent, len(parts))
	mo := -1
	for k, m := range msgs {
		if m.Proto != "sip" || !m.IsRequest {
			continue
		}
		sm, err := wire.ParseSIP(m.Payload)
		if err != nil {
			continue
		}
		from, to := col(k)
		initial := !strings.Contains(strings.ToLower(sm.Header("to")), "tag=")
		src, dst := parts[from], parts[to]
		if initial && sessionMethods[sm.Method] {
			// The first party to send the call or SMS originates it; a
			// party it reaches terminates it.
			if mo < 0 && partyRoles[src.Role] {
				ids[from].dir, mo = "MO", from
			}
			if partyRoles[dst.Role] && to != mo && ids[to].dir == "" {
				ids[to].dir = "MT"
			}
		}
		switch {
		case src.Role == RoleUE && sm.Method == "REGISTER":
			addUEIdent(&ids[from].reg, sm.Header("to"), authUser(sm.Header("authorization")))
		case src.Role == RoleUE && initial:
			addUEIdent(&ids[from].call, sm.Header("p-preferred-identity"), sm.Header("p-asserted-identity"), sm.Header("from"))
		case dst.Role == RoleUE && initial:
			addUEIdent(&ids[to].call, sm.Header("p-called-party-id"), sm.Header("to"), sm.RequestURI)
		case src.Role == RolePCSCF && initial && sessionMethods[sm.Method] && mo >= 0 && parts[mo].Role == RoleUE:
			// The P-CSCF asserts the originating UE's identity.
			if u := identURI(sm.Header("p-asserted-identity")); u != "" {
				l := []string{u}
				for _, x := range ids[mo].call {
					if x != u {
						l = append(l, x)
					}
				}
				ids[mo].call = l
			}
		}
	}
	s.mu.Lock()
	find := s.findSub
	s.mu.Unlock()
	cache := map[string][2]string{}
	for i := range parts {
		parts[i].Direction = ids[i].dir
		uris := append(append([]string{}, ids[i].call...), ids[i].reg...)
		if parts[i].Role != RoleUE || len(uris) == 0 {
			continue
		}
		ref := &SubscriberRef{IMPU: uris[0]}
		for _, u := range uris {
			n := strings.TrimPrefix(wire.URIUser(u), "+")
			if n == "" || strings.Trim(n, "0123456789") != "" {
				continue
			}
			if ref.MSISDN == "" && len(n) < 15 {
				ref.MSISDN = n
			}
			if find == nil {
				continue
			}
			r, seen := cache[n]
			if !seen {
				if imsi, msisdn, ok := find(ctx, n); ok {
					r = [2]string{imsi, msisdn}
				}
				cache[n] = r
			}
			if r[0] != "" {
				ref.IMSI, ref.MSISDN, ref.Known = r[0], r[1], true
				break
			}
		}
		if !ref.Known && ref.IMSI == "" {
			for _, u := range uris {
				if n := wire.URIUser(u); len(n) == 15 && strings.Trim(n, "0123456789") == "" {
					ref.IMSI = n
					break
				}
			}
		}
		parts[i].Subscriber = ref
	}
}

// identURI is the URI of an identity header value (name-addr or bare URI),
// without parameters, or "" when it isn't a sip:/tel: URI.
func identURI(v string) string {
	v = strings.TrimSpace(firstOf(v))
	if v == "" {
		return ""
	}
	u := wire.ParseNameAddr(v).URI
	if u == "" {
		u = v
	}
	if i := strings.IndexAny(u, ";>"); i > 0 && !strings.HasPrefix(u, "tel:") {
		u = u[:i]
	}
	if i := strings.IndexByte(u, ';'); i > 0 && strings.HasPrefix(u, "tel:") {
		u = u[:i]
	}
	if !strings.HasPrefix(u, "sip:") && !strings.HasPrefix(u, "sips:") && !strings.HasPrefix(u, "tel:") {
		return ""
	}
	// The UE's own address (a contact) says nothing about who it is.
	if h := wire.URIHost(u); h != "" && wire.URIUser(u) == "" {
		return ""
	}
	return u
}

// authUser is the IMPI's user part from an Authorization header, as a
// sip: URI so it resolves like the others.
func authUser(v string) string {
	i := strings.Index(strings.ToLower(v), "username=\"")
	if i < 0 {
		return ""
	}
	rest := v[i+len(`username="`):]
	j := strings.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return "sip:" + rest[:j]
}

func firstOf(v string) string {
	if l := wire.SplitList(v); len(l) > 0 {
		return l[0]
	}
	return v
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
