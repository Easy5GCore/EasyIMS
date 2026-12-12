package simservs

import (
	"errors"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

func TestNewDocumentIsValidAndQuiet(t *testing.T) {
	d := NewDocument(DefaultProvision())
	if err := Check(d, nil, Policy{}); err != nil {
		t.Fatalf("default document fails Check: %v\n%s", err, xcap.MarshalDocument(d))
	}
	// It must survive a round trip byte for byte.
	b := xcap.MarshalDocument(d)
	d2, err := ParseDocument(b)
	if err != nil || string(xcap.MarshalDocument(d2)) != string(b) {
		t.Fatalf("round trip: %v", err)
	}
	s := Read(d)
	if !s.CDIV.Present || !s.CDIV.Active || s.CDIV.NoReplyTimer != 20 || len(s.CDIV.Rules) != 5 {
		t.Fatalf("CDIV not provisioned: %+v", s.CDIV)
	}
	for _, r := range s.CDIV.Rules {
		if !r.Cond.Deactivated || !r.Forward || r.Target != "" {
			t.Fatalf("rule %s should start deactivated with an empty target", r.ID)
		}
	}
	if !s.CW.Active || !s.OIP.Active || s.OIR.Active || s.TIR.Active || len(s.ICB.Rules) != 2 || len(s.OCB.Rules) != 3 {
		t.Fatalf("bad defaults %+v", s)
	}
	f := FormOf(d)
	if f.CFU.Active || f.BAOC || f.ACR || f.OIR != "off" || !f.CW || len(f.Other) != 0 || len(f.Provisioned) != 8 {
		t.Fatalf("bad form %+v", f)
	}
	// Every service element carries an explicit active attribute (so a
	// phone may change it without adding an attribute).
	for _, svc := range d.Elements() {
		if _, ok := svc.Attr("", "active"); !ok {
			t.Errorf("<%s> lacks active", svc.Local)
		}
	}
}

func TestPartialProvision(t *testing.T) {
	p := DefaultProvision()
	p.ICB, p.TIR = false, false
	d := NewDocument(p)
	if d.Child(NS, ICB) != nil || d.Child(NS, TIR) != nil {
		t.Fatal("unprovisioned services present")
	}
	f := FormOf(d)
	f.BAIC = true // ignored: ICB is not provisioned
	out, err := ApplyForm(d, f)
	if err != nil || out.Child(NS, ICB) != nil {
		t.Fatal(err)
	}
}

func TestApplyFormRoundTrip(t *testing.T) {
	d := NewDocument(DefaultProvision())
	f := FormOf(d)
	f.CFU = Forward{true, "+15125550100"}
	f.CFNR = Forward{true, "tel:+15125550101"}
	f.NoReplyTimer = 25
	f.ACR, f.BOIC = true, true
	f.OIR = "restricted"
	f.CW = false
	out, err := ApplyForm(d, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := Check(out, d, Policy{}); err != nil {
		t.Fatalf("applied form fails Check (including the Ut policy): %v", err)
	}
	g := FormOf(out)
	if !g.CFU.Active || g.CFU.Target != "+15125550100" || !g.CFNR.Active || g.NoReplyTimer != 25 || !g.ACR || !g.BOIC || g.BAOC ||
		g.OIR != "restricted" || g.CW {
		t.Fatalf("form did not round trip: %+v", g)
	}
	s := Read(out)
	if !s.OIR.Active || !s.OIR.Restricted {
		t.Fatal("OIR not restricted")
	}
	// Turning CFU off keeps its target (deactivation, not erasure).
	g.CFU.Active = false
	out2, _ := ApplyForm(out, g)
	if h := FormOf(out2); h.CFU.Active || h.CFU.Target != "+15125550100" {
		t.Fatalf("deactivation lost the target: %+v", h.CFU)
	}
	if _, err := ApplyForm(out, Form{NoReplyTimer: 2}); err == nil {
		t.Fatal("bad timer accepted")
	}
	g.CFB = Forward{true, ""}
	if _, err := ApplyForm(out, g); err == nil {
		t.Fatal("active rule without target accepted")
	}
}

func TestFormFindsRulesByMeaning(t *testing.T) {
	// A phone-written document with other ids and an extra rule.
	src := `<simservs xmlns="` + NS + `" xmlns:cp="` + NSCP + `">
<communication-diversion active="true"><cp:ruleset>
<cp:rule id="r1"><cp:conditions><busy/></cp:conditions><cp:actions><forward-to><target>sip:+15125550199@ims.example.org;user=phone</target></forward-to></cp:actions></cp:rule>
<cp:rule id="r2"><cp:conditions><media>video</media></cp:conditions><cp:actions><forward-to><target>tel:+1</target></forward-to></cp:actions></cp:rule>
</cp:ruleset></communication-diversion></simservs>`
	d, err := ParseDocument([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if err := Check(d, nil, Policy{}); err != nil {
		t.Fatal(err)
	}
	f := FormOf(d)
	if !f.CFB.Active || f.CFB.Target != "sip:+15125550199@ims.example.org;user=phone" || len(f.Other) != 1 || !strings.Contains(f.Other[0], "media video") {
		t.Fatalf("bad form %+v", f)
	}
	f.CFB.Target = "+15125550123"
	out, err := ApplyForm(d, f)
	if err != nil {
		t.Fatal(err)
	}
	rules := Read(out).CDIV.Rules
	if rules[0].ID != "r1" || rules[0].Target != "+15125550123" || rules[1].ID != "r2" {
		t.Fatalf("existing rule not reused: %+v", rules)
	}
	if len(rules) != 6 { // r1, r2 + cfu, cfnr, cfnrc, cfnl created
		t.Fatalf("want 6 rules, got %d", len(rules))
	}
}

func TestCheckRejects(t *testing.T) {
	base := NewDocument(DefaultProvision())
	mut := func(f func(d *xcap.Element)) *xcap.Element {
		d := base.Clone()
		f(d)
		return d
	}
	cdiv := func(d *xcap.Element) *xcap.Element { return d.Child(NS, CDIV) }
	firstRule := func(d *xcap.Element) *xcap.Element { return cdiv(d).Child(NSCP, "ruleset").Elements()[0] }
	setTarget := func(d *xcap.Element, v string) {
		tg := firstRule(d).Child(NSCP, "actions").Child(NS, "forward-to").Child(NS, "target")
		tg.Children = []xcap.Node{xcap.CharData(v)}
	}
	cases := []struct {
		name string
		doc  *xcap.Element
		pol  Policy
		tag  string
	}{
		{"timer", mut(func(d *xcap.Element) { cdiv(d).Child(NS, "NoReplyTimer").Children = []xcap.Node{xcap.CharData("3")} }), Policy{}, "constraint-failure"},
		{"active", mut(func(d *xcap.Element) { cdiv(d).SetAttr("", "active", "yes") }), Policy{}, "schema-validation-error"},
		{"dup id", mut(func(d *xcap.Element) {
			rs := cdiv(d).Child(NSCP, "ruleset")
			rs.Append(rs.Elements()[0].Clone())
		}), Policy{}, "uniqueness-failure"},
		{"bad target", mut(func(d *xcap.Element) { setTarget(d, "not a uri") }), Policy{}, "constraint-failure"},
		{"own number", mut(func(d *xcap.Element) { setTarget(d, "tel:+15125550100") }), Policy{Own: []string{"15125550100"}}, "constraint-failure"},
		{"emergency", mut(func(d *xcap.Element) { setTarget(d, "911") }), Policy{Forbidden: []string{"911"}}, "constraint-failure"},
		{"numbers only", mut(func(d *xcap.Element) { setTarget(d, "sip:alice@example.org") }), Policy{NumbersOnly: true}, "constraint-failure"},
		{"barring condition", mut(func(d *xcap.Element) {
			r := d.Child(NS, OCB).Child(NSCP, "ruleset").Elements()[0]
			r.Child(NSCP, "conditions").Append(&xcap.Element{Space: NS, Local: "anonymous"})
		}), Policy{}, "constraint-failure"},
		{"oir value", mut(func(d *xcap.Element) {
			d.Child(NS, OIR).Child(NS, "default-behaviour").Children = []xcap.Node{xcap.CharData("maybe")}
		}), Policy{}, "schema-validation-error"},
		{"root", &xcap.Element{Space: NS, Local: "other"}, Policy{}, "schema-validation-error"},
	}
	for _, c := range cases {
		err := Check(c.doc, nil, c.pol)
		var ce *CheckError
		if !errors.As(err, &ce) || ce.Tag != c.tag {
			t.Errorf("%s: got %v, want %s", c.name, err, c.tag)
		}
	}
	// SIP targets with user=phone and plain numbers pass the numbers-only policy.
	ok := mut(func(d *xcap.Element) { setTarget(d, "sip:+15125550111@ims.example.org;user=phone") })
	if err := Check(ok, nil, Policy{NumbersOnly: true}); err != nil {
		t.Errorf("SIP phone target refused: %v", err)
	}
}

func TestUtPolicyShape(t *testing.T) {
	prev := NewDocument(DefaultProvision())
	removed := prev.Clone()
	removed.Remove(removed.Child(NS, CW))
	if err := Check(removed, prev, Policy{}); err == nil {
		t.Error("removing a service over Ut accepted")
	}
	added := prev.Clone()
	added.Append(&xcap.Element{Space: NS, Local: "extensions"})
	if err := Check(added, prev, Policy{}); err == nil {
		t.Error("adding a root child over Ut accepted")
	}
	attr := prev.Clone()
	attr.Child(NS, CW).RemoveAttr("", "active")
	if err := Check(attr, prev, Policy{}); err == nil {
		t.Error("removing an attribute of a service over Ut accepted")
	}
	changed := prev.Clone()
	changed.Child(NS, CW).SetAttr("", "active", "false")
	if err := Check(changed, prev, Policy{}); err != nil {
		t.Errorf("changing active refused: %v", err)
	}
}

func TestTargetNumber(t *testing.T) {
	for in, want := range map[string]string{
		"+15125550100": "+15125550100", "tel:+1-512-555-0100": "+15125550100", "tel:5550100;phone-context=ims.example.org": "5550100",
		"sip:+15125550100@ims.example.org;user=phone": "+15125550100", "sip:alice@example.org": "", "sips:123;x=y@h": "123", "": "",
	} {
		if got := TargetNumber(in); got != want {
			t.Errorf("TargetNumber(%q) = %q, want %q", in, got, want)
		}
	}
}
