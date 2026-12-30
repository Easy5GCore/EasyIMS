// Package simservs is the supplementary-services document of 3GPP
// TS 24.623 (the XCAP application usage simservs.ngn.etsi.org) and the
// MMTel service data in it: communication diversion (TS 24.604),
// identity presentation and restriction (TS 24.607, TS 24.608),
// communication waiting (TS 24.615) and communication barring
// (TS 24.611). It builds the operator-provisioned default document, reads
// a document into Services for the TAS, writes the GUI's changes back as
// XML, and checks documents and Ut changes against the schemas and the
// authorization policy of TS 24.623 §6.2.
package simservs

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

// Namespaces and names of the application usage.
const (
	NS      = "http://uri.etsi.org/ngn/params/xml/simservs/xcap"
	NSCP    = "urn:ietf:params:xml:ns:common-policy"
	NSOCP   = "urn:oma:xml:xdm:common-policy"
	AUID    = "simservs.ngn.etsi.org"
	MIME    = "application/vnd.etsi.simservs+xml"
	DocName = "simservs.xml"
)

// WellKnown binds the prefixes phones use without declaring them in the
// request's query.
var WellKnown = map[string]string{"ss": NS, "cp": NSCP, "ocp": NSOCP}

// Service element names (the children of <simservs>).
const (
	CDIV = "communication-diversion"
	OIP  = "originating-identity-presentation"
	OIR  = "originating-identity-presentation-restriction"
	TIP  = "terminating-identity-presentation"
	TIR  = "terminating-identity-presentation-restriction"
	CW   = "communication-waiting"
	ICB  = "incoming-communication-barring"
	OCB  = "outgoing-communication-barring"
)

// ServiceNames lists the services in document order.
var ServiceNames = []string{OIP, OIR, TIP, TIR, CW, CDIV, ICB, OCB}

// Rule ids EasyIMS provisions. Phones find a rule by its conditions and
// then address it by id (IR.92 §2.3.2: they never create rules), so the
// ids only need to be stable.
const (
	RuleCFU      = "call-diversion-unconditional"
	RuleCFB      = "call-diversion-busy"
	RuleCFNR     = "call-diversion-no-reply"
	RuleCFNRc    = "call-diversion-not-reachable"
	RuleCFNL     = "call-diversion-not-logged-in"
	RuleBAIC     = "call-barring-all-incoming"
	RuleACR      = "anonymous-call-rejection"
	RuleBAOC     = "call-barring-all-outgoing"
	RuleBOIC     = "call-barring-international"
	RuleBOICExHC = "call-barring-international-exhc"
)

// Conditions are a rule's <cp:conditions>.
type Conditions struct {
	Busy, NoAnswer, NotReachable, NotRegistered          bool
	Anonymous, Roaming, International, InternationalExHC bool
	Diverted                                             bool // communication-diverted (ICB)
	Deactivated                                          bool // rule-deactivated
	Media                                                []string
	// HasIdentity is set when the rule has a cp:identity condition; it
	// holds when the other party is one of Identities or is covered by
	// one of Many (a condition with neither never holds).
	HasIdentity bool
	// Identities are cp:identity/cp:one ids, matched against the
	// other party.
	Identities []string
	// Many are cp:identity/cp:many entries: every identity of a domain
	// (or of any domain) except the listed ones.
	Many []IdentityMany
	// Validity are the cp:validity time ranges (RFC 4745 §6.1): the
	// condition holds while the time is inside one of them. Empty when
	// the rule has no validity condition; HasValidity tells the two
	// apart from a validity element with no usable range.
	HasValidity bool
	Validity    []TimeRange
	// Unsupported names conditions EasyIMS cannot evaluate (sphere,
	// presence-status, external lists, other-identity). New documents
	// cannot carry them (Check refuses them unless the site stores
	// unsupported conditions); a rule that does have one never matches
	// as a forwarding rule, and as a barring rule only when the site
	// treats unknown barring conditions as a match.
	Unsupported []string
}

// IdentityMany is a cp:many element: the identities in Domain (and its
// subdomains), or every identity when Domain is empty, except the
// identities and domains listed.
type IdentityMany struct {
	Domain        string
	ExceptIDs     []string
	ExceptDomains []string
}

// TimeRange is one from/until pair of a cp:validity condition, as
// written (xs:dateTime). An empty end is open.
type TimeRange struct{ From, Until string }

// Rule is one <cp:rule>.
type Rule struct {
	ID   string
	Cond Conditions
	// Forward is set for a CDIV forward-to action; Target "" is an
	// empty <target/> (provisioned, no number registered).
	Forward      bool
	Target       string
	NotifyCaller bool // default true
	// Allow is the barring action; nil when the rule has none.
	Allow *bool
}

// Ruleset is a service with an "active" attribute and rules.
type Ruleset struct {
	Present bool
	Active  bool
	Rules   []Rule
}

// Toggle is a service with only an "active" attribute.
type Toggle struct {
	Present bool
	Active  bool
}

// Services is what the TAS needs from a document.
type Services struct {
	OIP Toggle
	OIR struct {
		Toggle
		// Restricted is default-behaviour presentation-restricted.
		Restricted bool
	}
	TIP, TIR, CW Toggle
	CDIV         struct {
		Ruleset
		NoReplyTimer int // 0 when absent
	}
	ICB, OCB Ruleset
}

// Read interprets a document. It does not validate: use Check first.
func Read(doc *xcap.Element) Services {
	var s Services
	if doc == nil {
		return s
	}
	for _, svc := range doc.Elements() {
		if svc.Space != NS {
			continue
		}
		active := activeOf(svc)
		switch svc.Local {
		case OIP:
			s.OIP = Toggle{true, active}
		case OIR:
			s.OIR.Toggle = Toggle{true, active}
			s.OIR.Restricted = true
			if d := svc.Child(NS, "default-behaviour"); d != nil && strings.TrimSpace(d.Text()) == "presentation-not-restricted" {
				s.OIR.Restricted = false
			}
		case TIP:
			s.TIP = Toggle{true, active}
		case TIR:
			s.TIR = Toggle{true, active}
		case CW:
			s.CW = Toggle{true, active}
		case CDIV:
			s.CDIV.Present, s.CDIV.Active = true, active
			if t := svc.Child(NS, "NoReplyTimer"); t != nil {
				s.CDIV.NoReplyTimer, _ = strconv.Atoi(strings.TrimSpace(t.Text()))
			}
			s.CDIV.Rules = readRules(svc)
		case ICB:
			s.ICB = Ruleset{true, active, readRules(svc)}
		case OCB:
			s.OCB = Ruleset{true, active, readRules(svc)}
		}
	}
	return s
}

func activeOf(e *xcap.Element) bool {
	v, ok := e.Attr("", "active")
	if !ok {
		return true // TS 24.623 §6.1: absent means active
	}
	b, _ := parseBool(v)
	return b
}

func parseBool(v string) (bool, error) {
	switch strings.TrimSpace(v) {
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	}
	return false, fmt.Errorf("%q is not a boolean", v)
}

func readRules(svc *xcap.Element) []Rule {
	rs := svc.Child(NSCP, "ruleset")
	if rs == nil {
		return nil
	}
	var out []Rule
	for _, r := range rs.Elements() {
		if r.Space != NSCP || r.Local != "rule" {
			continue
		}
		rule := Rule{NotifyCaller: true}
		rule.ID, _ = r.Attr("", "id")
		if c := r.Child(NSCP, "conditions"); c != nil {
			rule.Cond = readConditions(c)
		}
		if a := r.Child(NSCP, "actions"); a != nil {
			if f := a.Child(NS, "forward-to"); f != nil {
				rule.Forward = true
				if t := f.Child(NS, "target"); t != nil {
					rule.Target = strings.TrimSpace(t.Text())
				}
				if n := f.Child(NS, "notify-caller"); n != nil {
					rule.NotifyCaller, _ = parseBool(n.Text())
				}
			}
			if al := a.Child(NS, "allow"); al != nil {
				if b, err := parseBool(al.Text()); err == nil {
					rule.Allow = &b
				}
			}
		}
		out = append(out, rule)
	}
	return out
}

func readConditions(c *xcap.Element) Conditions {
	var out Conditions
	for _, e := range c.Elements() {
		key := e.Local
		if e.Space == NSCP {
			key = "cp:" + key
		} else if e.Space == NSOCP {
			key = "ocp:" + key
		} else if e.Space != NS {
			out.Unsupported = append(out.Unsupported, e.Local)
			continue
		}
		switch key {
		case "busy":
			out.Busy = true
		case "no-answer":
			out.NoAnswer = true
		case "not-reachable":
			out.NotReachable = true
		case "not-registered":
			out.NotRegistered = true
		case "anonymous":
			out.Anonymous = true
		case "roaming":
			out.Roaming = true
		case "international":
			out.International = true
		case "international-exHC":
			out.InternationalExHC = true
		case "communication-diverted":
			out.Diverted = true
		case "rule-deactivated":
			out.Deactivated = true
		case "media":
			out.Media = append(out.Media, strings.ToLower(strings.TrimSpace(e.Text())))
		case "cp:identity":
			out.HasIdentity = true
			for _, one := range e.Elements() {
				if one.Space != NSCP {
					continue
				}
				switch one.Local {
				case "one":
					if id, ok := one.Attr("", "id"); ok {
						out.Identities = append(out.Identities, id)
					}
				case "many":
					m := IdentityMany{}
					m.Domain, _ = one.Attr("", "domain")
					for _, ex := range one.Elements() {
						if ex.Space != NSCP || ex.Local != "except" {
							continue
						}
						if id, ok := ex.Attr("", "id"); ok {
							m.ExceptIDs = append(m.ExceptIDs, id)
						}
						if d, ok := ex.Attr("", "domain"); ok {
							m.ExceptDomains = append(m.ExceptDomains, d)
						}
					}
					out.Many = append(out.Many, m)
				}
			}
		case "cp:validity":
			out.HasValidity = true
			var cur *TimeRange
			for _, ch := range e.Elements() {
				if ch.Space != NSCP {
					continue
				}
				switch ch.Local {
				case "from":
					out.Validity = append(out.Validity, TimeRange{From: strings.TrimSpace(ch.Text())})
					cur = &out.Validity[len(out.Validity)-1]
				case "until":
					if cur == nil || cur.Until != "" {
						out.Validity = append(out.Validity, TimeRange{})
						cur = &out.Validity[len(out.Validity)-1]
					}
					cur.Until = strings.TrimSpace(ch.Text())
				}
			}
		default:
			out.Unsupported = append(out.Unsupported, unsupportedName(key, e.Local))
		}
	}
	return out
}

// unsupportedName is how a condition is named in lists and messages.
func unsupportedName(key, local string) string {
	if strings.HasPrefix(key, "cp:") || strings.HasPrefix(key, "ocp:") {
		return key
	}
	return local
}

// HasEvent reports whether a rule waits for a call event (busy, no answer,
// not reachable) instead of applying at setup.
func (c Conditions) HasEvent() bool { return c.Busy || c.NoAnswer || c.NotReachable }
