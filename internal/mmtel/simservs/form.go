package simservs

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

// Forward is one standard forwarding rule as the GUI shows it.
type Forward struct {
	Active bool   `json:"active" doc:"The rule is on (no rule-deactivated condition)"`
	Target string `json:"target" doc:"Forward-to number or SIP/tel URI; blank when none is registered"`
}

// Form is the GUI's view of a document: the standard rules a phone sets
// over Ut, by meaning rather than by XML. Provisioned says which services
// the document carries.
type Form struct {
	Provisioned []string `json:"provisioned" doc:"Services present in the document (simservs element names)"`

	CDIVActive   bool    `json:"cdiv_active" doc:"Communication diversion service active"`
	NoReplyTimer int     `json:"no_reply_timer" doc:"Seconds of ringing before call forwarding on no reply (5–180)"`
	CFU          Forward `json:"cfu" doc:"Call forwarding unconditional"`
	CFB          Forward `json:"cfb" doc:"Call forwarding on busy"`
	CFNR         Forward `json:"cfnr" doc:"Call forwarding on no reply"`
	CFNRc        Forward `json:"cfnrc" doc:"Call forwarding on not reachable"`
	CFNL         Forward `json:"cfnl" doc:"Call forwarding on not logged in (not registered)"`

	ICBActive bool `json:"icb_active" doc:"Incoming barring service active"`
	BAIC      bool `json:"baic" doc:"Bar all incoming calls"`
	ACR       bool `json:"acr" doc:"Anonymous call rejection"`
	OCBActive bool `json:"ocb_active" doc:"Outgoing barring service active"`
	BAOC      bool `json:"baoc" doc:"Bar all outgoing calls"`
	BOIC      bool `json:"boic" doc:"Bar outgoing international calls"`
	BOICExHC  bool `json:"boic_exhc" doc:"Bar outgoing international calls except to the home country"`

	OIP bool `json:"oip" doc:"Show callers' numbers (originating identity presentation)"`
	// OIR is off, restricted or not-restricted: the service's state and
	// default behaviour.
	OIR string `json:"oir" enum:"off,restricted,not-restricted" doc:"Caller ID restriction (CLIR): off, hide by default, or show by default with per-call hiding"`
	TIP bool   `json:"tip" doc:"Show the answering party's number (terminating identity presentation)"`
	TIR bool   `json:"tir" doc:"Hide this subscriber's number from callers when answering (terminating identity restriction)"`
	CW  bool   `json:"cw" doc:"Call waiting (terminal-based: the phone keeps it in step over Ut)"`

	// Other lists rules that are not one of the standard ones (from Ut or
	// the raw XML), read-only in the form.
	Other []string `json:"other" doc:"Rules that are not standard ones, described in words"`
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// standard rule signatures: the event condition a rule must have and no
// other conditions besides rule-deactivated.
func signature(r Rule) string {
	c := r.Cond
	if len(c.Media) > 0 || c.HasIdentity || c.HasValidity || len(c.Unsupported) > 0 || c.Roaming || c.Diverted {
		return ""
	}
	n := 0
	sig := "none"
	for name, on := range map[string]bool{"busy": c.Busy, "no-answer": c.NoAnswer, "not-reachable": c.NotReachable,
		"not-registered": c.NotRegistered, "anonymous": c.Anonymous, "international": c.International, "international-exHC": c.InternationalExHC} {
		if on {
			n++
			sig = name
		}
	}
	if n > 1 {
		return ""
	}
	return sig
}

// FormOf reads a document into the GUI form.
func FormOf(doc *xcap.Element) Form {
	s := Read(doc)
	f := Form{Provisioned: []string{}, Other: []string{}, OIR: "off"}
	for _, svc := range doc.Elements() {
		if svc.Space == NS && has(ServiceNames, svc.Local) {
			f.Provisioned = append(f.Provisioned, svc.Local)
		}
	}
	f.CDIVActive = s.CDIV.Active
	f.NoReplyTimer = s.CDIV.NoReplyTimer
	if f.NoReplyTimer == 0 {
		f.NoReplyTimer = 20
	}
	slots := map[string]*Forward{"none": &f.CFU, "busy": &f.CFB, "no-answer": &f.CFNR, "not-reachable": &f.CFNRc, "not-registered": &f.CFNL}
	used := map[string]bool{}
	for _, r := range s.CDIV.Rules {
		sig := signature(r)
		slot, ok := slots[sig]
		if !ok || used[sig] || !r.Forward || r.Cond.Anonymous {
			f.Other = append(f.Other, "Forwarding rule "+r.ID+": "+describe(r))
			continue
		}
		used[sig] = true
		*slot = Forward{Active: !r.Cond.Deactivated, Target: r.Target}
	}
	f.ICBActive, f.OCBActive = s.ICB.Active, s.OCB.Active
	barring := func(rules []Rule, slots map[string]*bool, kind string) {
		used := map[string]bool{}
		for _, r := range rules {
			sig := signature(r)
			slot, ok := slots[sig]
			if !ok || used[sig] || r.Allow == nil || *r.Allow {
				f.Other = append(f.Other, kind+" rule "+r.ID+": "+describe(r))
				continue
			}
			used[sig] = true
			*slot = !r.Cond.Deactivated
		}
	}
	barring(s.ICB.Rules, map[string]*bool{"none": &f.BAIC, "anonymous": &f.ACR}, "Incoming barring")
	barring(s.OCB.Rules, map[string]*bool{"none": &f.BAOC, "international": &f.BOIC, "international-exHC": &f.BOICExHC}, "Outgoing barring")
	f.OIP = s.OIP.Active
	if s.OIR.Active {
		f.OIR = map[bool]string{true: "restricted", false: "not-restricted"}[s.OIR.Restricted]
	}
	f.TIP, f.TIR, f.CW = s.TIP.Active, s.TIR.Active, s.CW.Active
	return f
}

// describe puts a rule in words for the "other rules" list.
func describe(r Rule) string {
	var conds []string
	c := r.Cond
	add := func(on bool, s string) {
		if on {
			conds = append(conds, s)
		}
	}
	add(c.Busy, "busy")
	add(c.NoAnswer, "no answer")
	add(c.NotReachable, "not reachable")
	add(c.NotRegistered, "not registered")
	add(c.Anonymous, "anonymous caller")
	add(c.Roaming, "roaming")
	add(c.International, "international")
	add(c.InternationalExHC, "international except home country")
	add(c.Diverted, "diverted call")
	for _, m := range c.Media {
		conds = append(conds, "media "+m)
	}
	for _, id := range c.Identities {
		conds = append(conds, "party "+id)
	}
	for _, m := range c.Many {
		w := "any party"
		if m.Domain != "" {
			w = "any party at " + m.Domain
		}
		conds = append(conds, w)
	}
	if c.HasValidity {
		conds = append(conds, "during its validity times")
	}
	for _, u := range c.Unsupported {
		conds = append(conds, u+" (not evaluated by this network)")
	}
	when := "always"
	if len(conds) > 0 {
		when = "when " + strings.Join(conds, " and ")
	}
	var what string
	switch {
	case r.Forward && r.Target == "":
		what = "no forwarding target"
	case r.Forward:
		what = "forward to " + r.Target
	case r.Allow != nil && *r.Allow:
		what = "allow"
	case r.Allow != nil:
		what = "bar"
	default:
		what = "no action"
	}
	state := ""
	if c.Deactivated {
		state = " (deactivated)"
	}
	return what + ", " + when + state
}

// ApplyForm writes the form into a copy of doc: services keep their
// place, standard rules are found by meaning (or created with EasyIMS's
// ids), and other rules are left alone. Services that are not
// provisioned are skipped.
func ApplyForm(doc *xcap.Element, f Form) (*xcap.Element, error) {
	out := doc.Clone()
	svc := func(name string) *xcap.Element { return out.Child(NS, name) }
	if f.NoReplyTimer < 5 || f.NoReplyTimer > 180 {
		return nil, fmt.Errorf("the no-reply timer must be 5–180 seconds")
	}
	if e := svc(CDIV); e != nil {
		e.SetAttr("", "active", strconv.FormatBool(f.CDIVActive))
		t := e.Child(NS, "NoReplyTimer")
		if t == nil {
			t = &xcap.Element{Space: NS, Local: "NoReplyTimer"}
			e.InsertAt(0, t)
		}
		t.Children = []xcap.Node{xcap.CharData(strconv.Itoa(f.NoReplyTimer))}
		for _, std := range []struct {
			fw   Forward
			rule stdRule
		}{{f.CFU, cdivRules[0]}, {f.CFB, cdivRules[1]}, {f.CFNR, cdivRules[2]}, {f.CFNRc, cdivRules[3]}, {f.CFNL, cdivRules[4]}} {
			if std.fw.Active && strings.TrimSpace(std.fw.Target) == "" {
				return nil, fmt.Errorf("an active forwarding rule needs a target")
			}
			r := standardRule(e, std.rule.cond, true)
			if r == nil {
				r = newForwardRule(std.rule.id, std.rule.cond)
				ruleset(e).Append(r)
			}
			setDeactivated(r, !std.fw.Active)
			a := r.Child(NSCP, "actions")
			if a == nil {
				a = child(r, NSCP, "actions")
			}
			fw := a.Child(NS, "forward-to")
			if fw == nil {
				fw = child(a, NS, "forward-to")
			}
			tg := fw.Child(NS, "target")
			if tg == nil {
				tg = &xcap.Element{Space: NS, Local: "target"}
				fw.InsertAt(0, tg)
			}
			tg.Children = nil
			if v := strings.TrimSpace(std.fw.Target); v != "" {
				tg.Children = []xcap.Node{xcap.CharData(v)}
			}
		}
	}
	barring := func(name string, active bool, items []struct {
		on   bool
		id   string
		cond string
	}) {
		e := svc(name)
		if e == nil {
			return
		}
		e.SetAttr("", "active", strconv.FormatBool(active))
		for _, it := range items {
			r := standardRule(e, it.cond, false)
			if r == nil {
				r = newBarringRule(it.id, it.cond)
				ruleset(e).Append(r)
			}
			setDeactivated(r, !it.on)
		}
	}
	type item = struct {
		on   bool
		id   string
		cond string
	}
	barring(ICB, f.ICBActive, []item{{f.BAIC, RuleBAIC, ""}, {f.ACR, RuleACR, "anonymous"}})
	barring(OCB, f.OCBActive, []item{{f.BAOC, RuleBAOC, ""}, {f.BOIC, RuleBOIC, "international"}, {f.BOICExHC, RuleBOICExHC, "international-exHC"}})
	toggle := func(name string, on bool) {
		if e := svc(name); e != nil {
			e.SetAttr("", "active", strconv.FormatBool(on))
		}
	}
	toggle(OIP, f.OIP)
	toggle(TIP, f.TIP)
	toggle(TIR, f.TIR)
	toggle(CW, f.CW)
	if e := svc(OIR); e != nil {
		switch f.OIR {
		case "off", "restricted", "not-restricted":
		default:
			return nil, fmt.Errorf("OIR must be off, restricted or not-restricted")
		}
		e.SetAttr("", "active", strconv.FormatBool(f.OIR != "off"))
		d := e.Child(NS, "default-behaviour")
		if d == nil {
			d = child(e, NS, "default-behaviour")
		}
		v := "presentation-not-restricted"
		if f.OIR == "restricted" {
			v = "presentation-restricted"
		}
		d.Children = []xcap.Node{xcap.CharData(v)}
	}
	xcap.Indent(out)
	return out, nil
}

func ruleset(svc *xcap.Element) *xcap.Element {
	rs := svc.Child(NSCP, "ruleset")
	if rs == nil {
		rs = child(svc, NSCP, "ruleset")
	}
	return rs
}

// standardRule finds the first rule with the standard signature cond
// ("" = no event condition) and the matching action kind.
func standardRule(svc *xcap.Element, cond string, forward bool) *xcap.Element {
	rs := svc.Child(NSCP, "ruleset")
	if rs == nil {
		return nil
	}
	want := cond
	if want == "" {
		want = "none"
	}
	for _, r := range rs.Elements() {
		rules := readRules(&xcap.Element{Space: NS, Local: "x", Children: []xcap.Node{&xcap.Element{Space: NSCP, Local: "ruleset", Children: []xcap.Node{r}}}})
		if len(rules) != 1 {
			continue
		}
		rr := rules[0]
		if signature(rr) != want {
			continue
		}
		if forward && rr.Forward && !rr.Cond.Anonymous || !forward && rr.Allow != nil && !*rr.Allow {
			return r
		}
	}
	return nil
}

func setDeactivated(r *xcap.Element, off bool) {
	c := r.Child(NSCP, "conditions")
	if c == nil {
		c = &xcap.Element{Space: NSCP, Local: "conditions", Prefix: "cp"}
		r.InsertAt(0, c)
	}
	d := c.Child(NS, "rule-deactivated")
	switch {
	case off && d == nil:
		child(c, NS, "rule-deactivated")
	case !off && d != nil:
		c.Remove(d)
	}
}
