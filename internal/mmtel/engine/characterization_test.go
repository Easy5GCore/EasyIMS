package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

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

func withCfg(edit func(*Config)) Config {
	c := cfg
	edit(&c)
	return c
}

func decideWith(t *testing.T, c Config, s Subscriber, r Request) Decision {
	t.Helper()
	d, err := Decide(c, r, lookupOf(s))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A rule with a condition the engine cannot evaluate never forwards; it
// bars only when the site treats unknown barring conditions as a match.
func TestUnsupportedConditionsW1(t *testing.T) {
	for name, conds := range map[string]string{
		"sphere":         `<cp:sphere value="work"/>`,
		"external-list":  `<ocp:external-list/>`,
		"other-identity": `<ocp:other-identity/>`,
	} {
		if d := decide(t, subFromXML(t, cfuXML(conds)), term(bob)); d.Action != "continue" {
			t.Errorf("cfu %s: %+v", name, d)
		}
		s := subFromXML(t, icbXML(conds))
		if d := decide(t, s, term(bob)); d.Action != "continue" {
			t.Errorf("icb %s fails open by default: %+v", name, d)
		}
		on := withCfg(func(c *Config) { c.UnknownBarringMatches = true })
		if d := decideWith(t, on, s, term(bob)); d.Action != "reject" || d.Code != 603 {
			t.Errorf("icb %s with unknown-barring-match: %+v", name, d)
		}
		// Forwarding stays safe even with the barring option on.
		if d := decideWith(t, on, subFromXML(t, cfuXML(conds)), term(bob)); d.Action != "continue" {
			t.Errorf("cfu %s with the barring option: %+v", name, d)
		}
	}
	// The other conditions of the rule still decide.
	s := subFromXML(t, icbXML(`<cp:sphere value="work"/><anonymous/>`))
	on := withCfg(func(c *Config) { c.UnknownBarringMatches = true })
	if d := decideWith(t, on, s, term(bob)); d.Action != "continue" {
		t.Errorf("not anonymous: %+v", d)
	}
}

func TestValidityW1(t *testing.T) {
	const rng = `<cp:validity><cp:from>2030-03-01T08:00:00</cp:from><cp:until>2030-03-01T18:00:00</cp:until></cp:validity>`
	at := func(s string) func() time.Time {
		v, _ := time.Parse(time.RFC3339, s)
		return func() time.Time { return v }
	}
	for _, svc := range []struct{ name, xml string }{{"cfu", cfuXML(rng)}, {"icb", icbXML(rng)}} {
		s := subFromXML(t, svc.xml)
		in := withCfg(func(c *Config) { c.Now = at("2030-03-01T12:00:00Z") })
		out := withCfg(func(c *Config) { c.Now = at("2030-03-01T20:00:00Z") })
		want := map[string]string{"cfu": "divert", "icb": "reject"}[svc.name]
		if d := decideWith(t, in, s, term(bob)); d.Action != want {
			t.Errorf("%s inside: %+v", svc.name, d)
		}
		if d := decideWith(t, out, s, term(bob)); d.Action != "continue" {
			t.Errorf("%s outside: %+v", svc.name, d)
		}
	}
	// The site's time zone reads times without one.
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tz database")
	}
	s := subFromXML(t, cfuXML(rng))
	c := withCfg(func(c *Config) { c.Location, c.Now = ny, at("2030-03-01T20:00:00Z") }) // 15:00 in New York
	if d := decideWith(t, c, s, term(bob)); d.Action != "divert" {
		t.Errorf("New York afternoon: %+v", d)
	}
	c = withCfg(func(c *Config) { c.Location, c.Now = ny, at("2030-03-01T12:00:00Z") }) // 07:00 in New York
	if d := decideWith(t, c, s, term(bob)); d.Action != "continue" {
		t.Errorf("New York early morning: %+v", d)
	}
}

func TestIdentityListsW1(t *testing.T) {
	from := func(u string) Request {
		r := term(bob)
		r.From, r.PAI = u, u
		return r
	}
	// A list of any length.
	var ones strings.Builder
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&ones, `<cp:one id="tel:+1555999%04d"/>`, i)
	}
	ones.WriteString(`<cp:one id="tel:+15125550200"/>`)
	s := subFromXML(t, icbXML(`<cp:identity>`+ones.String()+`</cp:identity>`))
	if d := decide(t, s, term(bob)); d.Action != "reject" {
		t.Errorf("last of 501: %+v", d)
	}
	if d := decide(t, s, from("sip:+15125550999@"+dom)); d.Action != "continue" {
		t.Errorf("not in the list: %+v", d)
	}
	// cp:many with a domain, subdomains, and exceptions.
	m := subFromXML(t, icbXML(`<cp:identity><cp:many domain="example.com"><cp:except id="sip:ok@example.com"/><cp:except domain="trusted.example.com"/></cp:many></cp:identity>`))
	for caller, want := range map[string]string{
		"sip:bob@example.com":           "reject",
		"sip:bob@SIP.EXAMPLE.COM:5060":  "reject",
		"sip:ok@example.com":            "continue",
		"sip:bob@trusted.example.com":   "continue",
		"sip:bob@x.trusted.example.com": "continue",
		"sip:bob@notexample.com":        "continue",
		"sip:bob@example.org":           "continue",
		"tel:+15125550200":              "continue",
	} {
		if d := decide(t, m, from(caller)); d.Action != want {
			t.Errorf("many domain, caller %s: %s, want %s", caller, d.Action, want)
		}
	}
	// cp:many without a domain is anyone, tel included, minus exceptions.
	any := subFromXML(t, icbXML(`<cp:identity><cp:many><cp:except id="tel:+15125550201"/></cp:many></cp:identity>`))
	if d := decide(t, any, from("tel:+15125550200")); d.Action != "reject" {
		t.Errorf("anyone: %+v", d)
	}
	if d := decide(t, any, from("tel:+15125550201")); d.Action != "continue" {
		t.Errorf("excepted: %+v", d)
	}
	// An identity condition with nothing in it holds for nobody.
	if d := decide(t, subFromXML(t, icbXML(`<cp:identity/>`)), term(bob)); d.Action != "continue" {
		t.Errorf("empty identity: %+v", d)
	}
}

func TestURIHost(t *testing.T) {
	for in, want := range map[string]string{
		"sip:a@Example.com":            "example.com",
		"<sip:a@example.com:5060;x=y>": "example.com",
		"sips:a@h.example.com?h=v":     "h.example.com",
		"sip:example.com":              "example.com",
		"sip:a@[2001:db8::1]:5060":     "[2001:db8::1]",
		"tel:+15125550200":             "",
		"":                             "",
	} {
		if got := uriHost(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
