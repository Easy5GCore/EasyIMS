package xcap

import (
	"errors"
	"strings"
	"testing"
)

// Characterization tests: they pin what the XCAP code does today, so a
// refactor shows what it changed. A failure here is a behaviour change to
// decide on, not necessarily a bug.

func TestCharacterizeParseRef(t *testing.T) {
	cases := []struct {
		name, path, query string
		want              Ref
		err               bool
	}{
		{"document", "/simservs.ngn.etsi.org/users/sip%3A%2B15551230001%40example.com/simservs.xml", "",
			Ref{AUID: "simservs.ngn.etsi.org", XUI: "sip:+15551230001@example.com", Doc: "simservs.xml", NS: map[string]string{}}, false},
		{"element", "/simservs.ngn.etsi.org/users/tel%3A%2B15551230001/simservs.xml/~~/simservs/communication-waiting", "",
			Ref{AUID: "simservs.ngn.etsi.org", XUI: "tel:+15551230001", Doc: "simservs.xml", Selector: "simservs/communication-waiting", NS: map[string]string{}}, false},
		{"query binding", "/a/users/u/d/~~/x/cp:y", "xmlns(cp=urn:ietf:params:xml:ns:common-policy)",
			Ref{AUID: "a", XUI: "u", Doc: "d", Selector: "x/cp:y", NS: map[string]string{"cp": "urn:ietf:params:xml:ns:common-policy"}}, false},
		{"global", "/xcap-caps/global/index", "", Ref{AUID: "xcap-caps", Global: true, Doc: "index", NS: map[string]string{}}, false},
		{"trailing marker", "/a/users/u/d/~~", "", Ref{AUID: "a", XUI: "u", Doc: "d", NS: map[string]string{}}, false},
		{"too short", "/a/users", "", Ref{}, true},
		{"bad tree", "/a/people/u/d", "", Ref{}, true},
		{"bad query", "/a/users/u/d", "foo=bar", Ref{}, true},
		{"bad escape", "/a/users/%zz/d", "", Ref{}, true},
		{"global too deep", "/a/global/d/e", "", Ref{}, true},
	}
	for _, c := range cases {
		got, err := ParseRef(c.path, c.query, "")
		if (err != nil) != c.err {
			t.Errorf("%s: err = %v, want error %v", c.name, err, c.err)
			continue
		}
		if c.err {
			continue
		}
		if got.AUID != c.want.AUID || got.Global != c.want.Global || got.XUI != c.want.XUI || got.Doc != c.want.Doc || got.Selector != c.want.Selector {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
		for k, v := range c.want.NS {
			if got.NS[k] != v {
				t.Errorf("%s: NS[%s] = %q, want %q", c.name, k, got.NS[k], v)
			}
		}
	}
}

func TestCharacterizeParseRefRoot(t *testing.T) {
	if _, err := ParseRef("/xcap-root/a/users/u/d", "", "/xcap-root"); err != nil {
		t.Errorf("under the root: %v", err)
	}
	if _, err := ParseRef("/a/users/u/d", "", "/xcap-root"); err == nil {
		t.Error("a path outside the root was accepted")
	}
}

func TestCharacterizeSelectorForms(t *testing.T) {
	for _, s := range []string{
		"simservs/communication-diversion",
		"simservs/ss:communication-diversion/ss:NoReplyTimer",
		"simservs/communication-diversion/cp:ruleset/cp:rule[@id=\"call-diversion-unconditional\"]",
		"simservs/communication-diversion/cp:ruleset/cp:rule[@id='x']/cp:conditions",
		"simservs/communication-diversion/cp:ruleset/cp:rule[2]",
		"simservs/originating-identity-presentation/@active",
		"simservs/*",
		"simservs/namespace::*",
	} {
		if _, err := ParseSelector(s, nil, nsSS, wellKnown); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	for _, s := range []string{"", "/", "simservs/", "simservs//x", "simservs/x[", "simservs/zz:x", "@active", "simservs/1bad"} {
		if _, err := ParseSelector(s, nil, nsSS, wellKnown); err == nil {
			t.Errorf("%q was accepted", s)
		}
	}
}

func TestCharacterizeParseRejects(t *testing.T) {
	for name, in := range map[string]string{
		"empty":        "",
		"text":         "hello",
		"two roots":    "<a/><b/>",
		"unbalanced":   "<a><b></a>",
		"doctype":      `<!DOCTYPE a [<!ENTITY x "y">]><a/>`,
		"pi inside":    "<a><?pi x?></a>",
		"undeclared":   "<x:a/>",
		"dup attr":     `<a b="1" b="2"/>`,
		"text outside": "<a/>junk",
		"unterminated": "<a",
	} {
		if _, err := Parse([]byte(in), nil); !errors.Is(err, ErrNotXML) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestCharacterizeParseAccepts(t *testing.T) {
	for name, in := range map[string]string{
		"prolog":      `<?xml version="1.0"?><a/>`,
		"comment":     "<!-- c --><a/>",
		"whitespace":  "  \n<a/>\n ",
		"cdata":       "<a><![CDATA[<x>]]></a>",
		"ctx prefix":  "<cp:a/>",
		"entity text": "<a>&amp;&lt;</a>",
	} {
		ctx := map[string]string{"cp": nsCP}
		if _, err := Parse([]byte(in), ctx); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCharacterizeNamespaceAndPrefixKept(t *testing.T) {
	in := `<a xmlns="urn:x" xmlns:p="urn:y"><p:b p:c="1" d="2"/></a>`
	e, err := Parse([]byte(in), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := e.Elements()[0]
	if b.Space != "urn:y" || b.Prefix != "p" || b.Local != "b" {
		t.Fatalf("%+v", b)
	}
	if v, ok := b.Attr("urn:y", "c"); !ok || v != "1" {
		t.Errorf("namespaced attribute: %q %v", v, ok)
	}
	if v, ok := b.Attr("", "d"); !ok || v != "2" {
		t.Errorf("plain attribute: %q %v", v, ok)
	}
	if got := string(Marshal(e)); got != in {
		t.Errorf("round trip: %s", got)
	}
}

// The DOM parser refuses nesting past MaxDepth (and documents past the
// size and node limits) instead of building them.
func TestParseLimits(t *testing.T) {
	nest := func(n int) string { return strings.Repeat("<a>", n) + strings.Repeat("</a>", n) }
	if _, err := Parse([]byte(nest(MaxDepth)), nil); err != nil {
		t.Errorf("depth %d: %v", MaxDepth, err)
	}
	for name, in := range map[string]string{
		"deep":      nest(MaxDepth + 1),
		"very deep": nest(100000),
		"big":       "<a>" + strings.Repeat("x", MaxBytes) + "</a>",
		"many":      "<a>" + strings.Repeat("<b/>", MaxNodes) + "</a>",
	} {
		err := func() error { _, err := Parse([]byte(in), nil); return err }()
		if !errors.Is(err, ErrNotXML) || !errors.Is(err, ErrTooBig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ParseSelector(strings.Repeat("a/", MaxDepth+1)+"b", nil, nsSS, wellKnown); err == nil {
		t.Error("a selector with too many steps was accepted")
	}
	if _, err := ParseSelector("a/"+strings.Repeat("b", MaxSelector), nil, nsSS, wellKnown); err == nil {
		t.Error("a very long selector was accepted")
	}
	if _, err := ParseRef("/a/users/u/d/"+strings.Repeat("x", MaxPath), "", ""); err == nil {
		t.Error("a very long path was accepted")
	}
}

func TestCharacterizeErrorBody(t *testing.T) {
	e := Conflict("constraint-failure", `a "quoted" <phrase>`)
	body := string(e.Body())
	for _, want := range []string{`<xcap-error xmlns="` + NSError + `">`, `<constraint-failure phrase="a &quot;quoted&quot; &lt;phrase&gt;"`} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %s:\n%s", want, body)
		}
	}
	if (&Error{Status: 404}).Body() != nil {
		t.Error("a 404 carries no body")
	}
}
