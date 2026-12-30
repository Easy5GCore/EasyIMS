package engine

import (
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
)

// Characterization tests: they pin how the engine treats rule conditions
// today, so a refactor shows what it changed.

const (
	charHead = `<simservs xmlns="` + simservs.NS + `" xmlns:cp="` + simservs.NSCP + `" xmlns:ocp="` + simservs.NSOCP + `">`
	charFoot = `</simservs>`
)

func subFromXML(t *testing.T, body string) Subscriber {
	t.Helper()
	d, err := simservs.ParseDocument([]byte(charHead + body + charFoot))
	if err != nil {
		t.Fatal(err)
	}
	return Subscriber{IMSI: "001010000000001", MSISDN: "15125550100", Doc: simservs.Read(d)}
}

func cfuXML(conds string) string {
	return `<communication-diversion active="true"><cp:ruleset><cp:rule id="r"><cp:conditions>` + conds +
		`</cp:conditions><cp:actions><forward-to><target>+15125550111</target></forward-to></cp:actions></cp:rule></cp:ruleset></communication-diversion>`
}

func icbXML(conds string) string {
	return `<incoming-communication-barring active="true"><cp:ruleset><cp:rule id="b"><cp:conditions>` + conds +
		`</cp:conditions><cp:actions><allow>false</allow></cp:actions></cp:rule></cp:ruleset></incoming-communication-barring>`
}

func TestCharacterizeEmptyConditionsApplyToAll(t *testing.T) {
	if d := decide(t, subFromXML(t, cfuXML("")), term(bob)); d.Action != "divert" {
		t.Fatalf("%+v", d)
	}
	if d := decide(t, subFromXML(t, icbXML("")), term(bob)); d.Action != "reject" || d.Code != 603 {
		t.Fatalf("%+v", d)
	}
}

func TestCharacterizeDeactivatedRuleNeverFires(t *testing.T) {
	if d := decide(t, subFromXML(t, cfuXML("<rule-deactivated/>")), term(bob)); d.Action != "continue" {
		t.Fatalf("%+v", d)
	}
	if d := decide(t, subFromXML(t, icbXML("<rule-deactivated/>")), term(bob)); d.Action != "continue" {
		t.Fatalf("%+v", d)
	}
}

func TestCharacterizeIdentityOne(t *testing.T) {
	s := subFromXML(t, icbXML(`<cp:identity><cp:one id="tel:+15125550200"/><cp:one id="sip:x@example.com"/></cp:identity>`))
	if d := decide(t, s, term(bob)); d.Action != "reject" {
		t.Fatalf("listed caller: %+v", d)
	}
	r := term(bob)
	r.From, r.PAI = "sip:+15125550999@"+dom, "sip:+15125550999@"+dom
	if d := decide(t, s, r); d.Action != "continue" {
		t.Fatalf("unlisted caller: %+v", d)
	}
}

// W1 as it is before phase 1: a rule with a condition the engine cannot
// evaluate never matches. For forwarding that is safe; for barring it
// lets the call through.
func TestCharacterizeUnsupportedConditionAsIs(t *testing.T) {
	for name, conds := range map[string]string{
		"sphere":        `<cp:sphere value="work"/>`,
		"external-list": `<ocp:external-list/>`,
		"identity many": `<cp:identity><cp:many domain="example.com"/></cp:identity>`,
	} {
		if d := decide(t, subFromXML(t, cfuXML(conds)), term(bob)); d.Action != "continue" {
			t.Errorf("cfu %s: %+v", name, d)
		}
		if d := decide(t, subFromXML(t, icbXML(conds)), term(bob)); d.Action != "continue" {
			t.Errorf("icb %s: %+v", name, d)
		}
	}
}

// An unconditional rule that fires ends the decision: the event rules are
// not armed.
func TestCharacterizeCFUBeatsEvents(t *testing.T) {
	body := `<communication-diversion active="true"><cp:ruleset>` +
		`<cp:rule id="b"><cp:conditions><busy/></cp:conditions><cp:actions><forward-to><target>+15125550112</target></forward-to></cp:actions></cp:rule>` +
		`<cp:rule id="u"><cp:conditions/><cp:actions><forward-to><target>+15125550111</target></forward-to></cp:actions></cp:rule>` +
		`</cp:ruleset></communication-diversion>`
	d := decide(t, subFromXML(t, body), term(bob))
	if d.Action != "divert" || !strings.Contains(d.Target, "15125550111") || d.Busy != "" {
		t.Fatalf("%+v", d)
	}
}

func TestCharacterizeBarringBeatsDND(t *testing.T) {
	s := subFromXML(t, icbXML(""))
	s.DND = true
	if d := decide(t, s, term(bob)); d.Service != "ICB" {
		t.Fatalf("%+v", d)
	}
}

func TestCharacterizeDNDBeatsForwarding(t *testing.T) {
	s := subFromXML(t, cfuXML(""))
	s.DND = true
	if d := decide(t, s, term(bob)); d.Action != "reject" || d.Service != "DND" || d.Code != 486 {
		t.Fatalf("%+v", d)
	}
}

// BenchmarkDecideFromXML is one call decision as the daemon makes it: parse
// the stored document, read it into the service model and decide. The
// second form skips the parse, to show what the XML costs.
func BenchmarkDecideFromXML(b *testing.B) {
	doc := []byte(charHead + cfuXML(`<busy/>`) + icbXML(`<anonymous/>`) +
		`<outgoing-communication-barring active="true"><cp:ruleset><cp:rule id="o"><cp:conditions><international/></cp:conditions><cp:actions><allow>false</allow></cp:actions></cp:rule></cp:ruleset></outgoing-communication-barring>` +
		`<originating-identity-presentation-restriction active="true"><default-behaviour>presentation-restricted</default-behaviour></originating-identity-presentation-restriction>` +
		`<communication-waiting active="true"/>` + charFoot)
	req := term(bob)
	b.Run("parse+read+decide", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			d, err := simservs.ParseDocument(doc)
			if err != nil {
				b.Fatal(err)
			}
			s := Subscriber{MSISDN: "15125550100", Doc: simservs.Read(d)}
			if _, err := Decide(cfg, req, lookupOf(s)); err != nil {
				b.Fatal(err)
			}
		}
	})
	d, _ := simservs.ParseDocument(doc)
	s := Subscriber{MSISDN: "15125550100", Doc: simservs.Read(d)}
	b.Run("decide only", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := Decide(cfg, req, lookupOf(s)); err != nil {
				b.Fatal(err)
			}
		}
	})
}
