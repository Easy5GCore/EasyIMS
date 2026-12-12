package xcap

import (
	"errors"
	"strings"
	"testing"
)

const (
	nsSS = "http://uri.etsi.org/ngn/params/xml/simservs/xcap"
	nsCP = "urn:ietf:params:xml:ns:common-policy"
)

var wellKnown = map[string]string{"ss": nsSS, "cp": nsCP}

const doc = `<?xml version="1.0" encoding="UTF-8"?>
<simservs xmlns="http://uri.etsi.org/ngn/params/xml/simservs/xcap" xmlns:cp="urn:ietf:params:xml:ns:common-policy">
  <communication-diversion active="true">
    <NoReplyTimer>20</NoReplyTimer>
    <cp:ruleset>
      <cp:rule id="cfu">
        <cp:conditions><rule-deactivated/></cp:conditions>
        <cp:actions><forward-to><target>tel:+15125550100</target></forward-to></cp:actions>
      </cp:rule>
      <cp:rule id="cfb">
        <cp:conditions><busy/></cp:conditions>
        <cp:actions><forward-to><target/></forward-to></cp:actions>
      </cp:rule>
    </cp:ruleset>
  </communication-diversion>
  <originating-identity-presentation-restriction active="false">
    <default-behaviour>presentation-not-restricted</default-behaviour>
  </originating-identity-presentation-restriction>
</simservs>
`

func mustDoc(t *testing.T) *Element {
	t.Helper()
	e, err := Parse([]byte(doc), nil)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func sel(t *testing.T, s string, ns map[string]string) Selector {
	t.Helper()
	out, err := ParseSelector(s, ns, nsSS, wellKnown)
	if err != nil {
		t.Fatalf("ParseSelector(%q): %v", s, err)
	}
	return out
}

func TestRoundTrip(t *testing.T) {
	e := mustDoc(t)
	out := string(MarshalDocument(e))
	if out != doc {
		t.Fatalf("round trip changed the document:\n%s", out)
	}
	if e.Space != nsSS || e.Child(nsSS, "communication-diversion") == nil {
		t.Fatal("namespaces not resolved")
	}
}

func TestParseRejects(t *testing.T) {
	for _, in := range []string{
		``, `<a>`, `<a/><b/>`, `text<a/>`, `<x:a/>`, `<a b="1" b="2"/>`,
		`<!DOCTYPE a [<!ENTITY e "x">]><a/>`, `<a><?pi x?></a>`,
	} {
		if _, err := Parse([]byte(in), nil); err == nil {
			t.Errorf("Parse(%q) accepted", in)
		}
	}
}

func TestSelectorParse(t *testing.T) {
	s := sel(t, `simservs/communication-diversion/cp:ruleset/cp:rule[@id="cfu"]/cp:conditions`, nil)
	if len(s.Steps) != 5 || s.Steps[3].AttrValue != "cfu" || s.Steps[3].Space != nsCP || s.Steps[1].Space != nsSS {
		t.Fatalf("bad parse %+v", s)
	}
	if got := s.String(); got != `simservs/communication-diversion/cp:ruleset/cp:rule[@id="cfu"]/cp:conditions` {
		t.Fatalf("String() = %s", got)
	}
	s = sel(t, `simservs/communication-diversion/@active`, nil)
	if s.Term != TermAttribute || s.AttrLocal != "active" {
		t.Fatalf("bad attribute selector %+v", s)
	}
	s = sel(t, `simservs/*[2]`, nil)
	if s.Steps[1].Local != "*" || s.Steps[1].Pos != 2 {
		t.Fatalf("bad positional %+v", s)
	}
	s = sel(t, `simservs/a/b[2][@id='x/y']`, nil)
	if s.Steps[2].Pos != 2 || s.Steps[2].AttrValue != "x/y" {
		t.Fatalf("bad pos+attr %+v", s)
	}
	for _, bad := range []string{``, `simservs//x`, `simservs/x[`, `simservs/x[@id=cfu]`, `simservs/zz:x`, `simservs/x[0]`, `simservs/@a/b`} {
		if _, err := ParseSelector(bad, nil, nsSS, wellKnown); err == nil {
			t.Errorf("ParseSelector(%q) accepted", bad)
		}
	}
	// A query binding overrides the well-known prefix.
	s = sel(t, `simservs/communication-diversion/x:ruleset`, map[string]string{"x": nsCP})
	if s.Steps[2].Space != nsCP {
		t.Fatal("query binding ignored")
	}
}

func TestGet(t *testing.T) {
	e := mustDoc(t)
	b, ct, err := Get(e, sel(t, `simservs/communication-diversion/cp:ruleset/cp:rule[@id="cfu"]`, nil), false)
	if err != nil || ct != TypeElement {
		t.Fatal(err, ct)
	}
	got := string(b)
	if !strings.HasPrefix(got, `<cp:rule xmlns="`+nsSS+`" xmlns:cp="`+nsCP+`" id="cfu">`) {
		t.Fatalf("fragment lacks inherited declarations: %s", got)
	}
	if _, err := Parse(b, nil); err != nil {
		t.Fatalf("fragment does not parse standalone: %v", err)
	}
	b, ct, err = Get(e, sel(t, `simservs/communication-diversion/@active`, nil), false)
	if err != nil || ct != TypeAttribute || string(b) != "true" {
		t.Fatal(err, ct, string(b))
	}
	b, _, err = Get(e, sel(t, `simservs/communication-diversion/NoReplyTimer`, nil), false)
	if err != nil || !strings.Contains(string(b), ">20<") {
		t.Fatal(err, string(b))
	}
	// Positional and wildcard.
	b, _, err = Get(e, sel(t, `simservs/*[2]/@active`, nil), false)
	if err != nil || string(b) != "false" {
		t.Fatal(err, string(b))
	}
	for _, s := range []string{
		`simservs/communication-diversion/cp:ruleset/cp:rule[@id="nope"]`,
		`simservs/communication-diversion/@nope`,
		`other/communication-diversion`,
		`simservs/communication-diversion/cp:ruleset/cp:rule`, // two rules: not one node
	} {
		var xe *Error
		if _, _, err := Get(e, sel(t, s, nil), false); !errors.As(err, &xe) || xe.Status != 404 {
			t.Errorf("Get(%s) = %v, want 404", s, err)
		}
	}
	b, ct, err = Get(e, sel(t, `simservs/namespace::*`, nil), false)
	if err != nil || ct != TypeNamespace || !strings.Contains(string(b), `xmlns:cp="`+nsCP+`"`) {
		t.Fatal(err, string(b))
	}
}

func TestLenientPrefixes(t *testing.T) {
	e := mustDoc(t)
	s := sel(t, `simservs/communication-diversion/ruleset/rule[@id="cfb"]`, nil)
	if _, _, err := Get(e, s, false); err == nil {
		t.Fatal("strict lookup matched elements in another namespace")
	}
	if _, _, err := Get(e, s, true); err != nil {
		t.Fatalf("lenient lookup: %v", err)
	}
}

func TestPutReplaceElement(t *testing.T) {
	e := mustDoc(t)
	s := sel(t, `simservs/communication-diversion/cp:ruleset/cp:rule[@id="cfb"]`, nil)
	body := `<cp:rule id="cfb" xmlns:cp="urn:ietf:params:xml:ns:common-policy"><cp:conditions><busy/></cp:conditions><cp:actions><forward-to><target>tel:+15125550111</target></forward-to></cp:actions></cp:rule>`
	created, err := PutElement(e, s, []byte(body), false)
	if err != nil || created {
		t.Fatal(err, created)
	}
	b, _, _ := Get(e, sel(t, `simservs/communication-diversion/cp:ruleset/cp:rule[@id="cfb"]/cp:actions/forward-to/target`, nil), false)
	if !strings.Contains(string(b), "tel:+15125550111") {
		t.Fatalf("not replaced: %s", b)
	}
	// The default namespace is inherited by a fragment that declares only cp.
	if rs := e.Child(nsSS, "communication-diversion").Child(nsCP, "ruleset"); len(rs.Elements()) != 2 {
		t.Fatal("rule count changed")
	}
	// A fragment relying on the document's cp prefix is accepted too.
	if _, err := PutElement(e, s, []byte(`<cp:rule id="cfb"><cp:conditions><busy/></cp:conditions></cp:rule>`), false); err != nil {
		t.Fatalf("undeclared but in-scope prefix: %v", err)
	}
}

func TestPutCreateAndErrors(t *testing.T) {
	e := mustDoc(t)
	s := sel(t, `simservs/communication-diversion/cp:ruleset/cp:rule[@id="cfnr"]`, nil)
	created, err := PutElement(e, s, []byte(`<cp:rule id="cfnr"><cp:conditions><no-answer/></cp:conditions></cp:rule>`), false)
	if err != nil || !created {
		t.Fatal(err, created)
	}
	rules := e.Child(nsSS, "communication-diversion").Child(nsCP, "ruleset").Elements()
	if len(rules) != 3 {
		t.Fatalf("want 3 rules, got %d", len(rules))
	}
	check := func(name string, s Selector, body string, tag string) {
		t.Helper()
		var xe *Error
		_, err := PutElement(e, s, []byte(body), false)
		if !errors.As(err, &xe) || xe.Status != 409 || xe.Tag != tag {
			t.Errorf("%s: got %v, want 409 %s", name, err, tag)
		}
	}
	check("id mismatch", s, `<cp:rule id="other"/>`, "cannot-insert")
	check("name mismatch", s, `<cp:conditions/>`, "cannot-insert")
	check("not xml", s, `<cp:rule id="cfnr">`, "not-xml-frag")
	check("no parent", sel(t, `simservs/nope/cp:ruleset/cp:rule[@id="x"]`, nil), `<cp:rule id="x"/>`, "no-parent")
	check("bad position", sel(t, `simservs/communication-diversion/NoReplyTimer[3]`, nil), `<NoReplyTimer>5</NoReplyTimer>`, "cannot-insert")
	var xe *Error
	_, err = PutElement(e, sel(t, `simservs/communication-diversion/cp:ruleset/cp:rule`, nil), []byte(`<cp:rule id="z"/>`), false)
	if !errors.As(err, &xe) || xe.Tag != "cannot-insert" {
		t.Errorf("ambiguous selector: %v", err)
	}
	if b := (&Error{Status: 409, Tag: "no-parent", Ancestor: "/simservs"}).Body(); !strings.Contains(string(b), "<ancestor>/simservs</ancestor>") {
		t.Errorf("no-parent body: %s", b)
	}
}

func TestPutAndDeleteAttribute(t *testing.T) {
	e := mustDoc(t)
	s := sel(t, `simservs/communication-diversion/@active`, nil)
	if created, err := PutAttribute(e, s, []byte("false"), false); err != nil || created {
		t.Fatal(err, created)
	}
	if v, _ := e.Child(nsSS, "communication-diversion").Attr("", "active"); v != "false" {
		t.Fatal("attribute not set")
	}
	if _, err := PutAttribute(e, s, []byte(`a"b`), false); err == nil {
		t.Fatal("quote accepted in an attribute value")
	}
	if _, err := PutAttribute(e, s, []byte(`a&amp;b`), false); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.Child(nsSS, "communication-diversion").Attr("", "active"); v != "a&b" {
		t.Fatalf("entity not decoded: %q", v)
	}
	if err := Delete(e, s, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.Child(nsSS, "communication-diversion").Attr("", "active"); ok {
		t.Fatal("attribute not deleted")
	}
	var xe *Error
	if err := Delete(e, s, false); !errors.As(err, &xe) || xe.Status != 404 {
		t.Fatalf("second delete: %v", err)
	}
}

func TestDeleteElement(t *testing.T) {
	e := mustDoc(t)
	if err := Delete(e, sel(t, `simservs/communication-diversion/cp:ruleset/cp:rule[@id="cfu"]`, nil), false); err != nil {
		t.Fatal(err)
	}
	if n := len(e.Child(nsSS, "communication-diversion").Child(nsCP, "ruleset").Elements()); n != 1 {
		t.Fatalf("want 1 rule, got %d", n)
	}
	var xe *Error
	// Deleting rule[1] would make the other rule rule[1]: cannot-delete.
	e = mustDoc(t)
	if err := Delete(e, sel(t, `simservs/communication-diversion/cp:ruleset/cp:rule[1]`, nil), false); !errors.As(err, &xe) || xe.Tag != "cannot-delete" {
		t.Fatalf("positional delete: %v", err)
	}
}

func TestParseRef(t *testing.T) {
	r, err := ParseRef(`/simservs.ngn.etsi.org/users/sip:%2B15125550100@ims.mnc001.mcc001.3gppnetwork.org/simservs.xml/~~/simservs/communication-diversion/cp:ruleset/cp:rule%5B@id=%22cfu%22%5D`,
		`xmlns(cp=urn:ietf:params:xml:ns:common-policy)`, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.AUID != "simservs.ngn.etsi.org" || r.XUI != "sip:+15125550100@ims.mnc001.mcc001.3gppnetwork.org" || r.Doc != "simservs.xml" ||
		r.Selector != `simservs/communication-diversion/cp:ruleset/cp:rule[@id="cfu"]` || r.NS["cp"] != nsCP {
		t.Fatalf("bad ref %+v", r)
	}
	r, err = ParseRef(`/xcap-root/simservs.ngn.etsi.org/users/tel:+15125550100/simservs.xml`, "", "/xcap-root")
	if err != nil || r.XUI != "tel:+15125550100" || r.Selector != "" {
		t.Fatal(err, r)
	}
	r, err = ParseRef(`/xcap-caps/global/index`, "", "/")
	if err != nil || !r.Global || r.Doc != "index" {
		t.Fatal(err, r)
	}
	for _, bad := range []string{`/simservs.ngn.etsi.org/users/x`, `/a/other/x/y`, `/x`} {
		if _, err := ParseRef(bad, "", ""); err == nil {
			t.Errorf("ParseRef(%q) accepted", bad)
		}
	}
	if _, err := ParseRef(`/a/users/x/d`, "", "/root"); err == nil {
		t.Error("path outside the root accepted")
	}
}

func TestIndent(t *testing.T) {
	e, _ := Parse([]byte(`<a><b><c/></b><d>text</d></a>`), nil)
	Indent(e)
	want := "<a>\n  <b>\n    <c/>\n  </b>\n  <d>text</d>\n</a>"
	if got := string(Marshal(e)); got != want {
		t.Fatalf("Indent:\n%s", got)
	}
}
