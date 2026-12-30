package simservs

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

// Provision says which services a subscriber's document carries and their
// starting state. Services left out are not provisioned: they are not in
// the document, so a phone cannot set them over Ut (TS 24.623 §6.2
// forbids adding root children) and the TAS ignores them.
type Provision struct {
	CDIV, OIP, OIR, TIP, TIR, CW, ICB, OCB bool
	// Initial states.
	CWActive, OIPActive, TIPActive bool
	OIRRestricted                  bool
	NoReplyTimer                   int
}

// DefaultProvision provisions every service with the usual defaults.
func DefaultProvision() Provision {
	return Provision{CDIV: true, OIP: true, OIR: true, TIP: true, TIR: true, CW: true, ICB: true, OCB: true,
		CWActive: true, OIPActive: true, TIPActive: true, NoReplyTimer: 20}
}

// NewDocument builds the operator-provisioned document: every service
// element with an explicit "active" attribute and every standard rule
// present but deactivated, so phones can find and change them (IR.92
// §2.3.2: the UE does not create rules).
func NewDocument(p Provision) *xcap.Element {
	root := &xcap.Element{Space: NS, Local: "simservs", Decls: []xcap.Decl{{Prefix: "", URI: NS}, {Prefix: "cp", URI: NSCP}}}
	el := func(local string, active bool) *xcap.Element {
		e := &xcap.Element{Space: NS, Local: local}
		e.SetAttr("", "active", strconv.FormatBool(active))
		root.Append(e)
		return e
	}
	if p.OIP {
		el(OIP, p.OIPActive)
	}
	if p.OIR {
		e := el(OIR, p.OIRRestricted)
		text(e, NS, "default-behaviour", map[bool]string{true: "presentation-restricted", false: "presentation-not-restricted"}[p.OIRRestricted])
	}
	if p.TIP {
		el(TIP, p.TIPActive)
	}
	if p.TIR {
		el(TIR, false)
	}
	if p.CW {
		el(CW, p.CWActive)
	}
	if p.CDIV {
		e := el(CDIV, true)
		nrt := p.NoReplyTimer
		if nrt < 5 || nrt > 180 {
			nrt = 20
		}
		text(e, NS, "NoReplyTimer", strconv.Itoa(nrt))
		rs := child(e, NSCP, "ruleset")
		for _, std := range cdivRules {
			rs.Append(newForwardRule(std.id, std.cond))
		}
	}
	if p.ICB {
		e := el(ICB, true)
		rs := child(e, NSCP, "ruleset")
		rs.Append(newBarringRule(RuleBAIC, ""))
		rs.Append(newBarringRule(RuleACR, "anonymous"))
	}
	if p.OCB {
		e := el(OCB, true)
		rs := child(e, NSCP, "ruleset")
		rs.Append(newBarringRule(RuleBAOC, ""))
		rs.Append(newBarringRule(RuleBOIC, "international"))
		rs.Append(newBarringRule(RuleBOICExHC, "international-exHC"))
	}
	xcap.Indent(root)
	return root
}

type stdRule struct{ id, cond string }

// cdivRules are the standard forwarding rules in evaluation order.
var cdivRules = []stdRule{
	{RuleCFU, ""}, {RuleCFB, "busy"}, {RuleCFNR, "no-answer"}, {RuleCFNRc, "not-reachable"}, {RuleCFNL, "not-registered"},
}

func child(parent *xcap.Element, space, local string) *xcap.Element {
	e := &xcap.Element{Space: space, Local: local}
	if space == NSCP {
		e.Prefix = "cp"
	}
	parent.Append(e)
	return e
}

func text(parent *xcap.Element, space, local, value string) *xcap.Element {
	e := child(parent, space, local)
	if value != "" {
		e.Children = []xcap.Node{xcap.CharData(value)}
	}
	return e
}

func newForwardRule(id, cond string) *xcap.Element {
	r := &xcap.Element{Space: NSCP, Local: "rule", Prefix: "cp"}
	r.SetAttr("", "id", id)
	c := child(r, NSCP, "conditions")
	if cond != "" {
		child(c, NS, cond)
	}
	child(c, NS, "rule-deactivated")
	a := child(r, NSCP, "actions")
	f := child(a, NS, "forward-to")
	child(f, NS, "target")
	return r
}

func newBarringRule(id, cond string) *xcap.Element {
	r := &xcap.Element{Space: NSCP, Local: "rule", Prefix: "cp"}
	r.SetAttr("", "id", id)
	c := child(r, NSCP, "conditions")
	if cond != "" {
		child(c, NS, cond)
	}
	child(c, NS, "rule-deactivated")
	a := child(r, NSCP, "actions")
	text(a, NS, "allow", "false")
	return r
}

// CheckError is a document that fails the schema or a policy; the XCAP
// server answers 409 with Tag.
type CheckError struct {
	Tag    string // schema-validation-error or constraint-failure
	Phrase string
}

func (e *CheckError) Error() string { return e.Phrase }

func schemaErr(f string, a ...any) *CheckError {
	return &CheckError{Tag: "schema-validation-error", Phrase: fmt.Sprintf(f, a...)}
}

func constraint(f string, a ...any) *CheckError {
	return &CheckError{Tag: "constraint-failure", Phrase: fmt.Sprintf(f, a...)}
}

// Policy is the operator's limits on what a document may say.
type Policy struct {
	// Own are the subscriber's numbers and URIs: forwarding to oneself
	// is refused.
	Own []string
	// Forbidden are numbers that may not be forwarding targets (the
	// emergency numbers).
	Forbidden []string
	// NumbersOnly limits targets to telephone numbers (tel: URIs, SIP
	// URIs with user=phone, or digits).
	NumbersOnly bool
	// MaxRules caps each ruleset; 0 means 32.
	MaxRules int
	// StoreUnsupported keeps rules whose conditions the engine cannot
	// evaluate (sphere, presence-status, external lists) instead of
	// refusing them with a constraint-failure.
	StoreUnsupported bool
	// Existing is the document a change is made to when Check is called
	// without prev (operator edits): unsupported conditions it already
	// holds are tolerated, so an edit elsewhere is not blocked by them.
	Existing *xcap.Element
}

var (
	digitsRe = regexp.MustCompile(`^\+?[0-9]{1,20}$`)
	uriRe    = regexp.MustCompile(`^(sips?|tel):[^\s<>"]+$`)
)

// Check validates a document. With prev set (a Ut change), it also
// applies the authorization policy of TS 24.623 §6.2: the owner may not
// add or remove children of <simservs> or their attributes.
func Check(doc, prev *xcap.Element, pol Policy) error {
	if doc == nil || doc.Space != NS || doc.Local != "simservs" {
		return schemaErr("the root element must be <simservs> in %s", NS)
	}
	if prev != nil {
		if err := samePolicyShape(prev, doc); err != nil {
			return err
		}
	}
	if d := xcap.Depth(doc); d > xcap.MaxDepth {
		return constraint("the document is nested deeper than %d elements", xcap.MaxDepth)
	}
	max := pol.MaxRules
	if max <= 0 {
		max = 32
	}
	// Unsupported conditions a stored rule already has are tolerated, so a
	// phone can still change other rules.
	var had map[string]bool
	switch {
	case prev != nil:
		had = unsupportedIn(prev)
	case pol.Existing != nil:
		had = unsupportedIn(pol.Existing)
	}
	chk := &conditionPolicy{store: pol.StoreUnsupported, had: had}
	seen := map[string]bool{}
	for _, svc := range doc.Elements() {
		if svc.Space != NS {
			continue // other namespaces are allowed (xs:any)
		}
		if svc.Local == "extensions" {
			continue
		}
		known := false
		for _, n := range ServiceNames {
			if n == svc.Local {
				known = true
			}
		}
		if !known {
			continue // services EasyIMS does not run are stored untouched
		}
		if seen[svc.Local] {
			return schemaErr("<%s> appears twice", svc.Local)
		}
		seen[svc.Local] = true
		if v, ok := svc.Attr("", "active"); ok {
			if _, err := parseBool(v); err != nil {
				return schemaErr("<%s active=%q>: active must be true or false", svc.Local, v)
			}
		}
		var err error
		switch svc.Local {
		case OIP, TIP, TIR, CW:
			err = onlyForeign(svc)
		case OIR:
			err = checkOIR(svc)
		case CDIV:
			err = checkCDIV(svc, pol, max, chk)
		case ICB, OCB:
			err = checkBarring(svc, max, chk)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// conditionPolicy decides what happens to a rule condition the engine
// cannot evaluate.
type conditionPolicy struct {
	store bool
	had   map[string]bool
}

func (p *conditionPolicy) refuse(service, rule, cond string) error {
	if p.store || p.had[service+"|"+rule+"|"+cond] {
		return nil
	}
	return constraint("%s: rule %q has %s, which this network does not evaluate", UnsupportedPhrase, rule, cond)
}

func onlyForeign(svc *xcap.Element) error {
	for _, c := range svc.Elements() {
		if c.Space == NS {
			return schemaErr("<%s> has no child <%s>", svc.Local, c.Local)
		}
	}
	return nil
}

func checkOIR(svc *xcap.Element) error {
	n := 0
	for _, c := range svc.Elements() {
		if c.Space != NS {
			continue
		}
		if c.Local != "default-behaviour" {
			return schemaErr("<%s> has no child <%s>", OIR, c.Local)
		}
		n++
		switch strings.TrimSpace(c.Text()) {
		case "presentation-restricted", "presentation-not-restricted":
		default:
			return schemaErr("default-behaviour must be presentation-restricted or presentation-not-restricted")
		}
	}
	if n > 1 {
		return schemaErr("default-behaviour appears twice")
	}
	return nil
}

func checkCDIV(svc *xcap.Element, pol Policy, max int, chk *conditionPolicy) error {
	var timer, rs int
	for _, c := range svc.Elements() {
		switch {
		case c.Space == NS && c.Local == "NoReplyTimer":
			timer++
			v, err := strconv.Atoi(strings.TrimSpace(c.Text()))
			if err != nil || v < 5 || v > 180 {
				return constraint("NoReplyTimer must be a whole number of seconds from 5 to 180")
			}
			if rs > 0 {
				return schemaErr("NoReplyTimer must come before the ruleset")
			}
		case c.Space == NSCP && c.Local == "ruleset":
			rs++
		case c.Space == NS:
			return schemaErr("<%s> has no child <%s>", CDIV, c.Local)
		}
	}
	if timer > 1 || rs > 1 {
		return schemaErr("NoReplyTimer and the ruleset may each appear once")
	}
	return checkRules(svc, max, func(r *xcap.Element, id string) error {
		if err := checkConditionValues(r, id); err != nil {
			return err
		}
		for _, cond := range conditionsOf(r) {
			switch cond {
			case "busy", "no-answer", "not-reachable", "not-registered", "anonymous", "media", "rule-deactivated",
				"cp:identity", "cp:validity", "communication-diverted":
			case "cp:sphere", "presence-status", "ocp:external-list":
				if err := chk.refuse(svc.Local, id, cond); err != nil {
					return err
				}
			default:
				return constraint("rule %q: condition %s is not supported for communication diversion", id, cond)
			}
		}
		a := r.Child(NSCP, "actions")
		if a == nil {
			return nil // a rule without actions does nothing
		}
		for _, act := range a.Elements() {
			if act.Space != NS || act.Local != "forward-to" {
				return constraint("rule %q: the only communication-diversion action is forward-to", id)
			}
			t := act.Child(NS, "target")
			if t == nil {
				return schemaErr("rule %q: forward-to needs a <target>", id)
			}
			for _, opt := range act.Elements() {
				switch opt.Local {
				case "target":
				case "notify-caller", "notify-served-user", "notify-served-user-on-outbound-call":
					if _, err := parseBool(opt.Text()); err != nil {
						return schemaErr("rule %q: %s must be true or false", id, opt.Local)
					}
				case "reveal-identity-to-caller", "reveal-served-user-identity-to-caller", "reveal-identity-to-target":
					switch strings.TrimSpace(opt.Text()) {
					case "true", "false", "not-reveal-GRUU":
					default:
						return schemaErr("rule %q: %s must be true, false or not-reveal-GRUU", id, opt.Local)
					}
				default:
					return schemaErr("rule %q: forward-to has no <%s>", id, opt.Local)
				}
			}
			if err := checkTarget(strings.TrimSpace(t.Text()), pol); err != nil {
				return constraint("rule %q: %v", id, err)
			}
		}
		return nil
	})
}

// checkTarget applies the forwarding-target policy.
func checkTarget(t string, pol Policy) error {
	if t == "" {
		return nil
	}
	if !digitsRe.MatchString(t) && !uriRe.MatchString(t) {
		return fmt.Errorf("the target %q is not a SIP or tel URI or a number", t)
	}
	num := TargetNumber(t)
	if pol.NumbersOnly && num == "" {
		return fmt.Errorf("forwarding is limited to telephone numbers")
	}
	if num != "" {
		bare := strings.TrimPrefix(num, "+")
		for _, f := range pol.Forbidden {
			if bare == strings.TrimPrefix(f, "+") {
				return fmt.Errorf("calls cannot be forwarded to %s", f)
			}
		}
	}
	for _, o := range pol.Own {
		if o == "" {
			continue
		}
		if strings.EqualFold(t, o) || num != "" && strings.TrimPrefix(num, "+") == strings.TrimPrefix(o, "+") {
			return fmt.Errorf("calls cannot be forwarded to the subscriber's own number")
		}
	}
	return nil
}

// TargetNumber returns the telephone number in a forwarding target (with
// any leading '+'), or "" when the target is not a number.
func TargetNumber(t string) string {
	t = strings.TrimSpace(t)
	if digitsRe.MatchString(t) {
		return t
	}
	low := strings.ToLower(t)
	switch {
	case strings.HasPrefix(low, "tel:"):
		n := t[4:]
		if i := strings.IndexByte(n, ';'); i >= 0 {
			n = n[:i]
		}
		n = stripVisual(n)
		if digitsRe.MatchString(n) {
			return n
		}
	case strings.HasPrefix(low, "sip:") || strings.HasPrefix(low, "sips:"):
		rest := t[strings.IndexByte(t, ':')+1:]
		at := strings.IndexByte(rest, '@')
		if at < 0 {
			return ""
		}
		user := rest[:at]
		if i := strings.IndexByte(user, ';'); i >= 0 {
			user = user[:i]
		}
		user = stripVisual(user)
		if digitsRe.MatchString(user) {
			return user
		}
	}
	return ""
}

func stripVisual(s string) string {
	return strings.NewReplacer("-", "", ".", "", "(", "", ")", "", " ", "").Replace(s)
}

func checkBarring(svc *xcap.Element, max int, chk *conditionPolicy) error {
	for _, c := range svc.Elements() {
		if c.Space == NS {
			return schemaErr("<%s> has no child <%s>", svc.Local, c.Local)
		}
	}
	if v, ok := svc.Attr("", "password-required"); ok {
		if _, err := parseBool(v); err != nil {
			return schemaErr("password-required must be true or false")
		}
	}
	incoming := svc.Local == ICB
	return checkRules(svc, max, func(r *xcap.Element, id string) error {
		if err := checkConditionValues(r, id); err != nil {
			return err
		}
		for _, cond := range conditionsOf(r) {
			switch cond {
			case "rule-deactivated", "cp:identity", "cp:validity", "media", "roaming":
			case "cp:sphere", "ocp:external-list", "ocp:other-identity":
				if err := chk.refuse(svc.Local, id, cond); err != nil {
					return err
				}
			case "anonymous", "communication-diverted":
				if !incoming {
					return constraint("rule %q: %s applies only to incoming barring", id, cond)
				}
			case "international", "international-exHC":
				if incoming {
					return constraint("rule %q: %s applies only to outgoing barring", id, cond)
				}
			default:
				return constraint("rule %q: condition %s is not supported for communication barring", id, cond)
			}
		}
		a := r.Child(NSCP, "actions")
		if a == nil {
			return nil
		}
		n := 0
		for _, act := range a.Elements() {
			if act.Space != NS || act.Local != "allow" {
				return constraint("rule %q: the only barring action is allow", id)
			}
			if _, err := parseBool(act.Text()); err != nil {
				return schemaErr("rule %q: allow must be true or false", id)
			}
			n++
		}
		if n > 1 {
			return schemaErr("rule %q: allow appears twice", id)
		}
		return nil
	})
}

func checkRules(svc *xcap.Element, max int, each func(r *xcap.Element, id string) error) error {
	rs := svc.Child(NSCP, "ruleset")
	if rs == nil {
		return nil
	}
	ids := map[string]bool{}
	n := 0
	for _, r := range rs.Elements() {
		if r.Space != NSCP || r.Local != "rule" {
			return schemaErr("a ruleset holds only <cp:rule> elements")
		}
		n++
		id, ok := r.Attr("", "id")
		if !ok || id == "" {
			return schemaErr("every rule needs an id")
		}
		if ids[id] {
			return &CheckError{Tag: "uniqueness-failure", Phrase: fmt.Sprintf("rule id %q is used twice", id)}
		}
		ids[id] = true
		for _, c := range r.Elements() {
			if c.Space != NSCP || c.Local != "conditions" && c.Local != "actions" && c.Local != "transformations" {
				return schemaErr("rule %q has no child <%s>", id, c.Local)
			}
		}
		if err := each(r, id); err != nil {
			return err
		}
	}
	if n > max {
		return constraint("at most %d rules per service", max)
	}
	return nil
}

func conditionsOf(r *xcap.Element) []string {
	c := r.Child(NSCP, "conditions")
	if c == nil {
		return nil
	}
	var out []string
	for _, e := range c.Elements() {
		switch e.Space {
		case NS:
			out = append(out, e.Local)
		case NSCP:
			out = append(out, "cp:"+e.Local)
		case NSOCP:
			out = append(out, "ocp:"+e.Local)
		default:
			out = append(out, "{"+e.Space+"}"+e.Local)
		}
	}
	return out
}

// samePolicyShape enforces TS 24.623 §6.2 (b)–(c): the children of the
// root and their attributes are the operator's to add or remove.
func samePolicyShape(prev, doc *xcap.Element) error {
	key := func(e *xcap.Element) string { return e.Space + " " + e.Local }
	count := func(root *xcap.Element) map[string]*xcap.Element {
		m := map[string]*xcap.Element{}
		for _, c := range root.Elements() {
			m[key(c)] = c
		}
		return m
	}
	a, b := count(prev), count(doc)
	if len(prev.Elements()) != len(doc.Elements()) {
		return constraint("services cannot be added or removed over Ut")
	}
	for k, pe := range a {
		ne, ok := b[k]
		if !ok {
			return constraint("<%s> cannot be removed over Ut", pe.Local)
		}
		if len(pe.Attrs) != len(ne.Attrs) {
			return constraint("attributes of <%s> cannot be added or removed over Ut", pe.Local)
		}
		for _, at := range pe.Attrs {
			if _, ok := ne.Attr(at.Space, at.Local); !ok {
				return constraint("attributes of <%s> cannot be added or removed over Ut", pe.Local)
			}
		}
	}
	return nil
}

// ErrNotSimservs is returned by ParseDocument for other documents.
var ErrNotSimservs = errors.New("not a simservs document")

// ParseDocument parses stored or uploaded XML.
func ParseDocument(b []byte) (*xcap.Element, error) {
	e, err := xcap.Parse(b, nil)
	if err != nil {
		return nil, err
	}
	if e.Space != NS || e.Local != "simservs" {
		return nil, ErrNotSimservs
	}
	return e, nil
}
