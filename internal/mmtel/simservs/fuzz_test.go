package simservs

import "testing"

// FuzzCheck feeds documents through the parser, the reader and the checks
// a Ut write goes through. Seeds are in testdata/fuzz.
func FuzzCheck(f *testing.F) {
	head := `<simservs xmlns="` + NS + `" xmlns:cp="` + NSCP + `" xmlns:ocp="` + NSOCP + `">`
	for _, body := range []string{
		``,
		`<communication-waiting active="true"/>`,
		cdivSeed(`<busy/><rule-deactivated/>`),
		cdivSeed(`<cp:validity><cp:from>2030-01-01T00:00:00Z</cp:from><cp:until>2030-02-01T00:00:00+01:00</cp:until></cp:validity>`),
		cdivSeed(`<cp:identity><cp:one id="tel:+15551230001"/><cp:many domain="example.com"><cp:except id="sip:a@example.com"/></cp:many></cp:identity>`),
		cdivSeed(`<cp:sphere value="work"/><presence-status/><ocp:external-list/>`),
		`<incoming-communication-barring active="true"><cp:ruleset><cp:rule id="b"><cp:conditions><anonymous/></cp:conditions><cp:actions><allow>false</allow></cp:actions></cp:rule></cp:ruleset></incoming-communication-barring>`,
		`<originating-identity-presentation-restriction active="true"><default-behaviour>presentation-restricted</default-behaviour></originating-identity-presentation-restriction>`,
	} {
		f.Add([]byte(head+body+`</simservs>`), true)
		f.Add([]byte(head+body+`</simservs>`), false)
	}
	f.Fuzz(func(t *testing.T, data []byte, store bool) {
		doc, err := ParseDocument(data)
		if err != nil {
			return
		}
		pol := Policy{StoreUnsupported: store, NumbersOnly: store, Forbidden: []string{"911"}, Own: []string{"15551230001"}}
		_ = Check(doc, nil, pol)
		_ = Check(doc, doc.Clone(), pol)
		s := Read(doc)
		_ = FormOf(doc)
		_ = FindUnsupported(doc)
		for _, r := range append(append(s.CDIV.Rules, s.ICB.Rules...), s.OCB.Rules...) {
			_ = Holds(r.Cond.Validity, testNow, nil)
		}
	})
}

func cdivSeed(conds string) string {
	return `<communication-diversion active="true"><cp:ruleset><cp:rule id="r"><cp:conditions>` + conds +
		`</cp:conditions><cp:actions><forward-to><target>tel:+15551230009</target></forward-to></cp:actions></cp:rule></cp:ruleset></communication-diversion>`
}

func FuzzParseDateTime(f *testing.F) {
	for _, s := range []string{"2030-01-31T08:00:00Z", "2030-01-31T08:00:00", "2030-01-31T08:00:00.5+05:30", "", "2030-13-45T99:00:00Z", "x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { _, _ = ParseDateTime(s, nil) })
}
