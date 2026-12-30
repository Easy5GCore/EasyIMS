package xcap

import (
	"bytes"
	"testing"
)

// Fuzz targets for the parsers a phone's request reaches. Run with, for
// example, go test -fuzz=FuzzParse ./internal/mmtel/xcap. The seeds are in
// testdata/fuzz; go test replays them on every run.

func FuzzParseRef(f *testing.F) {
	f.Add("/simservs.ngn.etsi.org/users/sip%3A%2B15551230001%40example.com/simservs.xml", "")
	f.Add("/simservs.ngn.etsi.org/users/tel%3A%2B15551230001/simservs.xml/~~/simservs/communication-diversion/cp:ruleset/cp:rule%5B@id=%22x%22%5D", "xmlns(cp=urn:ietf:params:xml:ns:common-policy)")
	f.Add("/xcap-caps/global/index", "")
	f.Add("/a/users/u/d/~~", "xmlns(a=b)xmlns(c=d)")
	f.Add("/a/users/%zz/d/~~/x", "xmlns(")
	f.Fuzz(func(t *testing.T, path, query string) {
		r, err := ParseRef(path, query, "")
		if err != nil {
			return
		}
		if r.AUID == "" && r.Doc == "" && r.XUI == "" {
			t.Fatalf("an empty reference without an error: %q", path)
		}
		if r.Selector != "" {
			_, _ = ParseSelector(r.Selector, r.NS, nsSS, wellKnown)
		}
	})
}

func FuzzParseSelector(f *testing.F) {
	for _, s := range []string{
		"simservs/communication-diversion",
		"simservs/communication-diversion/cp:ruleset/cp:rule[@id=\"a/b\"]",
		"simservs/ss:communication-diversion/ss:NoReplyTimer",
		"simservs/*/cp:rule[2]",
		"simservs/originating-identity-presentation/@active",
		"simservs/namespace::*",
		"a[@b='c'][1]",
		"a/b[",
		"//",
	} {
		f.Add(s)
	}
	doc, err := Parse([]byte(`<simservs xmlns="`+nsSS+`" xmlns:cp="`+nsCP+`"><communication-diversion active="true"><cp:ruleset><cp:rule id="a"/></cp:ruleset></communication-diversion></simservs>`), nil)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, sel string) {
		s, err := ParseSelector(sel, nil, nsSS, wellKnown)
		if err != nil {
			return
		}
		_ = s.String()
		// Evaluating a parsed selector must not panic or change the document.
		before := Marshal(doc)
		_, _, _ = Get(doc, s, true)
		c := doc.Clone()
		_, _ = PutAttribute(c, s, []byte("v"), true)
		_ = Delete(c, s, true)
		if !bytes.Equal(before, Marshal(doc)) {
			t.Fatalf("selector %q changed the original document", sel)
		}
	})
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{
		`<a/>`,
		`<?xml version="1.0"?><simservs xmlns="` + nsSS + `"><x a="1">t<!--c--></x></simservs>`,
		`<cp:rule xmlns:cp="` + nsCP + `" id="a"><cp:conditions><busy/></cp:conditions></cp:rule>`,
		`<a xmlns:p="urn:p" p:b="1"><p:c/></a>`,
		`<!DOCTYPE a [<!ENTITY x "y">]><a>&x;</a>`,
		`<a><b></a>`,
		"<a>\x00</a>",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		e, err := Parse(data, map[string]string{"cp": nsCP})
		if err != nil {
			return
		}
		// Whatever parses must serialise, and the output must parse to the
		// same thing (a round trip is stable after the first pass).
		first := Marshal(e)
		e2, err := Parse(first, nil)
		if err != nil {
			t.Fatalf("output does not parse: %v\n%s", err, first)
		}
		if second := Marshal(e2); !bytes.Equal(first, second) {
			t.Fatalf("round trip not stable:\n%s\n%s", first, second)
		}
		if Depth(e) > MaxDepth {
			t.Fatalf("depth %d over the limit", Depth(e))
		}
	})
}
