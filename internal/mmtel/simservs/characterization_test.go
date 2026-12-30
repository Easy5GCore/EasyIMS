package simservs

import (
	"errors"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

// Characterization tests: they pin what the simservs model and checks do
// today, so a refactor shows what it changed.

const charHead = `<simservs xmlns="` + NS + `" xmlns:cp="` + NSCP + `" xmlns:ocp="` + NSOCP + `">`

func charDoc(t *testing.T, body string) *xcap.Element {
	t.Helper()
	d, err := ParseDocument([]byte(charHead + body + `</simservs>`))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func cdivWith(conds string) string {
	return `<communication-diversion active="true"><cp:ruleset><cp:rule id="r1"><cp:conditions>` + conds +
		`</cp:conditions><cp:actions><forward-to><target>tel:+15551230009</target></forward-to></cp:actions></cp:rule></cp:ruleset></communication-diversion>`
}

func barWith(svc, conds string) string {
	return `<` + svc + ` active="true"><cp:ruleset><cp:rule id="b1"><cp:conditions>` + conds +
		`</cp:conditions><cp:actions><allow>false</allow></cp:actions></cp:rule></cp:ruleset></` + svc + `>`
}

func TestCharacterizeReadStandardConditions(t *testing.T) {
	s := Read(charDoc(t, cdivWith(`<busy/><media>video</media><anonymous/><rule-deactivated/>`)))
	r := s.CDIV.Rules[0]
	if !r.Cond.Busy || !r.Cond.Anonymous || !r.Cond.Deactivated || len(r.Cond.Media) != 1 || r.Cond.Media[0] != "video" || len(r.Cond.Unsupported) != 0 {
		t.Fatalf("%+v", r.Cond)
	}
	if !r.Forward || r.Target != "tel:+15551230009" || !r.NotifyCaller {
		t.Fatalf("%+v", r)
	}
}

func TestCharacterizeReadIdentityOne(t *testing.T) {
	s := Read(charDoc(t, cdivWith(`<cp:identity><cp:one id="sip:a@example.com"/><cp:one id="tel:+15551230001"/></cp:identity>`)))
	c := s.CDIV.Rules[0].Cond
	if len(c.Identities) != 2 || len(c.Unsupported) != 0 {
		t.Fatalf("%+v", c)
	}
}

// W1 as it is before phase 1: conditions the engine cannot evaluate land
// in Unsupported.
func TestCharacterizeReadUnsupportedAsIs(t *testing.T) {
	for name, conds := range map[string]string{
		"validity":        `<cp:validity><cp:from>2030-01-01T00:00:00Z</cp:from><cp:until>2030-02-01T00:00:00Z</cp:until></cp:validity>`,
		"sphere":          `<cp:sphere value="work"/>`,
		"presence-status": `<presence-status/>`,
		"external-list":   `<ocp:external-list><ocp:entry anc="http://example.com/list"/></ocp:external-list>`,
		"identity many":   `<cp:identity><cp:many domain="example.com"/></cp:identity>`,
	} {
		c := Read(charDoc(t, cdivWith(conds))).CDIV.Rules[0].Cond
		if len(c.Unsupported) != 1 {
			t.Errorf("%s: Unsupported = %v", name, c.Unsupported)
		}
	}
}

func TestCharacterizeCheckAcceptsUnsupportedAsIs(t *testing.T) {
	for name, conds := range map[string]string{
		"validity":      `<cp:validity><cp:from>2030-01-01T00:00:00Z</cp:from><cp:until>2030-02-01T00:00:00Z</cp:until></cp:validity>`,
		"sphere":        `<cp:sphere value="work"/>`,
		"external-list": `<ocp:external-list/>`,
	} {
		if err := Check(charDoc(t, cdivWith(conds)), nil, Policy{}); err != nil {
			t.Errorf("cdiv %s: %v", name, err)
		}
		if err := Check(charDoc(t, barWith(ICB, conds)), nil, Policy{}); err != nil {
			t.Errorf("icb %s: %v", name, err)
		}
	}
}

func TestCharacterizeCheckPolicyOrder(t *testing.T) {
	// A service the operator did not provision cannot be added over Ut.
	prev := charDoc(t, `<communication-waiting active="true"/>`)
	doc := charDoc(t, `<communication-waiting active="true"/><originating-identity-presentation active="true"/>`)
	var ce *CheckError
	if err := Check(doc, prev, Policy{}); !errors.As(err, &ce) || ce.Tag != "constraint-failure" {
		t.Fatalf("add service: %v", err)
	}
	// An attribute cannot be removed.
	doc = charDoc(t, `<communication-waiting/>`)
	if err := Check(doc, prev, Policy{}); !errors.As(err, &ce) || ce.Tag != "constraint-failure" {
		t.Fatalf("remove attribute: %v", err)
	}
	// Unknown services and other namespaces are stored untouched.
	doc = charDoc(t, `<some-future-service active="true"/><x:y xmlns:x="urn:x"/>`)
	if err := Check(doc, nil, Policy{}); err != nil {
		t.Fatalf("unknown content: %v", err)
	}
}

func TestCharacterizeRuleCap(t *testing.T) {
	var rules string
	for i := 0; i < 5; i++ {
		rules += `<cp:rule id="r` + string(rune('a'+i)) + `"><cp:conditions/><cp:actions><allow>false</allow></cp:actions></cp:rule>`
	}
	d := charDoc(t, `<incoming-communication-barring active="true"><cp:ruleset>`+rules+`</cp:ruleset></incoming-communication-barring>`)
	if err := Check(d, nil, Policy{MaxRules: 4}); err == nil {
		t.Error("five rules passed a cap of four")
	}
	if err := Check(d, nil, Policy{MaxRules: 5}); err != nil {
		t.Errorf("five rules, cap five: %v", err)
	}
	if err := Check(d, nil, Policy{}); err != nil {
		t.Errorf("default cap: %v", err)
	}
}

func TestCharacterizeDirectionalConditions(t *testing.T) {
	var ce *CheckError
	if err := Check(charDoc(t, barWith(OCB, `<anonymous/>`)), nil, Policy{}); !errors.As(err, &ce) {
		t.Errorf("anonymous on outgoing barring: %v", err)
	}
	if err := Check(charDoc(t, barWith(ICB, `<international/>`)), nil, Policy{}); !errors.As(err, &ce) {
		t.Errorf("international on incoming barring: %v", err)
	}
}

func TestCharacterizeMissingActiveMeansActive(t *testing.T) {
	s := Read(charDoc(t, `<communication-waiting/><originating-identity-presentation active="false"/>`))
	if !s.CW.Present || !s.CW.Active || !s.OIP.Present || s.OIP.Active {
		t.Fatalf("%+v %+v", s.CW, s.OIP)
	}
}
