package simservs

import (
	"errors"
	"strings"
	"testing"
	"time"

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

// Conditions the engine cannot evaluate land in Unsupported; validity and
// identity lists are evaluated (phase 1, W1).
func TestReadConditionsW1(t *testing.T) {
	for name, conds := range map[string]string{
		"sphere":          `<cp:sphere value="work"/>`,
		"presence-status": `<presence-status/>`,
		"external-list":   `<ocp:external-list><ocp:entry anc="http://example.com/list"/></ocp:external-list>`,
		"other-identity":  `<ocp:other-identity/>`,
	} {
		c := Read(charDoc(t, cdivWith(conds))).CDIV.Rules[0].Cond
		if len(c.Unsupported) != 1 {
			t.Errorf("%s: Unsupported = %v", name, c.Unsupported)
		}
	}
	c := Read(charDoc(t, cdivWith(`<cp:validity><cp:from>2030-01-01T00:00:00Z</cp:from><cp:until>2030-02-01T00:00:00Z</cp:until><cp:from>2031-01-01T00:00:00Z</cp:from><cp:until>2031-02-01T00:00:00Z</cp:until></cp:validity>`))).CDIV.Rules[0].Cond
	if !c.HasValidity || len(c.Validity) != 2 || c.Validity[1].From != "2031-01-01T00:00:00Z" || len(c.Unsupported) != 0 {
		t.Errorf("validity: %+v", c)
	}
	c = Read(charDoc(t, cdivWith(`<cp:identity><cp:many domain="example.com"><cp:except id="sip:x@example.com"/><cp:except domain="sub.example.com"/></cp:many></cp:identity>`))).CDIV.Rules[0].Cond
	if !c.HasIdentity || len(c.Many) != 1 || c.Many[0].Domain != "example.com" || len(c.Many[0].ExceptIDs) != 1 || len(c.Many[0].ExceptDomains) != 1 || len(c.Unsupported) != 0 {
		t.Errorf("many: %+v", c)
	}
}

// Unsupported conditions are refused at write, unless the site stores
// them; validity is accepted when its times read.
func TestCheckUnsupportedConditions(t *testing.T) {
	for name, conds := range map[string]string{
		"sphere":        `<cp:sphere value="work"/>`,
		"external-list": `<ocp:external-list/>`,
	} {
		for svc, doc := range map[string]string{"cdiv": cdivWith(conds), "icb": barWith(ICB, conds)} {
			var ce *CheckError
			err := Check(charDoc(t, doc), nil, Policy{})
			if !errors.As(err, &ce) || ce.Tag != "constraint-failure" || !strings.HasPrefix(ce.Phrase, UnsupportedPhrase) {
				t.Errorf("%s %s: %v", svc, name, err)
			}
			if err := Check(charDoc(t, doc), nil, Policy{StoreUnsupported: true}); err != nil {
				t.Errorf("%s %s with the site option: %v", svc, name, err)
			}
		}
	}
	// presence-status is a diversion condition only; other-identity a barring one.
	if err := Check(charDoc(t, cdivWith(`<presence-status/>`)), nil, Policy{}); err == nil {
		t.Error("presence-status accepted")
	}
	if err := Check(charDoc(t, barWith(ICB, `<ocp:other-identity/>`)), nil, Policy{}); err == nil {
		t.Error("other-identity accepted")
	}
	ok := `<cp:validity><cp:from>2030-01-01T00:00:00Z</cp:from><cp:until>2030-02-01T00:00:00+01:00</cp:until></cp:validity>`
	if err := Check(charDoc(t, cdivWith(ok)), nil, Policy{}); err != nil {
		t.Errorf("validity: %v", err)
	}
	for _, bad := range []string{`<cp:validity/>`, `<cp:validity><cp:from>tomorrow</cp:from></cp:validity>`, `<cp:validity><cp:x/></cp:validity>`} {
		var ce *CheckError
		if err := Check(charDoc(t, cdivWith(bad)), nil, Policy{}); !errors.As(err, &ce) || ce.Tag != "schema-validation-error" {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// A rule that already has an unsupported condition does not block changes
// to the rest of the document.
func TestCheckToleratesStoredUnsupported(t *testing.T) {
	stored := charDoc(t, cdivWith(`<cp:sphere value="work"/>`)+barWith(ICB, ``))
	next := stored.Clone()
	next.Child(NS, ICB).SetAttr("", "active", "false")
	if err := Check(next, stored, Policy{}); err != nil {
		t.Errorf("Ut change: %v", err)
	}
	if err := Check(next, nil, Policy{Existing: stored}); err != nil {
		t.Errorf("operator change: %v", err)
	}
	if err := Check(next, nil, Policy{}); err == nil {
		t.Error("a new document with the condition was accepted")
	}
	// A new rule with one is still refused.
	added := charDoc(t, cdivWith(`<cp:sphere value="work"/>`)+barWith(ICB, `<cp:sphere value="home"/>`))
	if err := Check(added, stored, Policy{}); err == nil {
		t.Error("a new unsupported rule was accepted")
	}
}

func TestFindUnsupported(t *testing.T) {
	d := charDoc(t, cdivWith(`<cp:sphere value="work"/>`)+barWith(ICB, `<ocp:external-list/>`)+barWith(OCB, `<international/>`))
	got := FindUnsupported(d)
	if len(got) != 2 || got[0].Service != CDIV || got[0].Barring || got[1].Service != ICB || !got[1].Barring || got[1].Conditions[0] != "ocp:external-list" {
		t.Fatalf("%+v", got)
	}
}

func TestHoldsValidity(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no tz database")
	}
	r := []TimeRange{{From: "2030-01-10T08:00:00", Until: "2030-01-10T18:00:00"}}
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	for _, c := range []struct {
		now  string
		loc  *time.Location
		want bool
	}{
		{"2030-01-10T07:59:59Z", time.UTC, false},
		{"2030-01-10T08:00:00Z", time.UTC, true},
		{"2030-01-10T17:59:59Z", time.UTC, true},
		{"2030-01-10T18:00:00Z", time.UTC, false},
		{"2030-01-10T07:30:00Z", berlin, true}, // 08:30 in Berlin
		{"2030-01-10T17:30:00Z", berlin, false},
	} {
		if got := Holds(r, at(c.now), c.loc); got != c.want {
			t.Errorf("%s in %v: %v", c.now, c.loc, got)
		}
	}
	// An offset in the value wins over the site zone; open ends; bad values.
	if !Holds([]TimeRange{{From: "2030-01-10T08:00:00+05:00"}}, at("2030-01-10T03:00:00Z"), berlin) {
		t.Error("offset")
	}
	if !Holds([]TimeRange{{Until: "2030-01-10T08:00:00Z"}}, at("2020-01-01T00:00:00Z"), nil) {
		t.Error("open start")
	}
	if Holds([]TimeRange{{From: "soon"}}, at("2030-01-01T00:00:00Z"), nil) || Holds(nil, at("2030-01-01T00:00:00Z"), nil) {
		t.Error("unreadable or empty ranges hold")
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

var testNow = time.Date(2030, 1, 15, 12, 0, 0, 0, time.UTC)

func TestCheckRefusesDeepDocuments(t *testing.T) {
	deep := `<communication-waiting active="true">` + strings.Repeat("<x:a xmlns:x=\"urn:x\">", 60) + strings.Repeat("</x:a>", 60) + `</communication-waiting>`
	var ce *CheckError
	if err := Check(charDoc(t, deep), nil, Policy{}); err == nil || !errors.As(err, &ce) {
		// 60 + 2 levels is allowed; 70 is not (the parser refuses it first).
		t.Logf("60 levels: %v", err)
	}
	over := charDoc(t, `<communication-waiting active="true"/>`)
	e := over.Child(NS, CW)
	for i := 0; i < xcap.MaxDepth; i++ {
		n := &xcap.Element{Space: "urn:x", Local: "a"}
		e.Append(n)
		e = n
	}
	if err := Check(over, nil, Policy{}); !errors.As(err, &ce) || ce.Tag != "constraint-failure" {
		t.Errorf("deep tree: %v", err)
	}
}
