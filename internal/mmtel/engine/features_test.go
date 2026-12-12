package engine

import (
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
)

func featureCfg() Config {
	c := cfg
	c.FeatureCodes = DefaultFeatureCodes
	c.FeatureAnswer = 603
	c.Emergency = []string{"911"}
	return c
}

func TestFeatureChangeCodes(t *testing.T) {
	c := featureCfg()
	s := subWith(t, func(*simservs.Form) {})
	for _, tc := range []struct {
		ruri, feature, number string
		code                  int
	}{
		{"sip:*7215125550199@" + dom + ";user=phone", FeatureCFUOn, "15125550199", 0},
		{"tel:*72+15125550199;phone-context=" + dom, FeatureCFUOn, "+15125550199", 0},
		{"sip:*72*512-555-0199%23@" + dom, FeatureCFUOn, "5125550199", 0},
		{"sip:*72@" + dom, FeatureCFUOn, "", 0}, // the last target again
		{"sip:*73@" + dom + ";user=phone", FeatureCFUOff, "", 0},
		{"sip:*73%23@" + dom, FeatureCFUOff, "", 0},
		{"sip:*735551234@" + dom, FeatureCFUOff, "", 484},
		{"sip:*72abc@" + dom, FeatureCFUOn, "", 484},
		{"sip:*90555@" + dom, FeatureCFBOn, "555", 0},
		{"sip:*93@" + dom, FeatureCFNROff, "", 0},
		{"sip:*78@" + dom, FeatureDNDOn, "", 0},
		{"sip:*87@" + dom, FeatureACROff, "", 0},
		{"sip:*67@" + dom, FeatureHideOnce, "", 484},
	} {
		d, err := Decide(c, orig(tc.ruri), lookupOf(s))
		if err != nil {
			t.Fatal(err)
		}
		if d.Action != "feature" || d.Feature != tc.feature || d.Number != tc.number || d.Code != tc.code || d.RURI != "" {
			t.Errorf("%s: %+v", tc.ruri, d)
		}
	}
	// Unknown subscribers still get the change code (easyims-mmtel creates
	// the document from the HSS or refuses).
	d, _ := Decide(c, orig("sip:*78@"+dom), lookupOf(Subscriber{MSISDN: "none"}))
	if d.Action != "feature" || d.Known {
		t.Errorf("unknown caller: %+v", d)
	}
	// A family switched off network-wide is refused.
	off := c
	off.DisableCDIV = true
	if d, _ := Decide(off, orig("sip:*7215125550199@"+dom), lookupOf(s)); d.Code != 403 {
		t.Errorf("CDIV off: %+v", d)
	}
	// Codes are only for the caller: terminating requests, diverted legs
	// and configurations without codes pass.
	if d, _ := Decide(c, term("sip:*78@"+dom), lookupOf(s)); d.Action == "feature" {
		t.Errorf("term: %+v", d)
	}
	r := orig("sip:*78@" + dom)
	r.History = "<sip:x@" + dom + ">;index=1,<sip:*78@" + dom + "?Reason=SIP%3Bcause%3D302>;index=1.1;cause=302"
	if d, _ := Decide(c, r, lookupOf(s)); d.Action == "feature" {
		t.Errorf("diverted: %+v", d)
	}
	if d, _ := Decide(cfg, orig("sip:*78@"+dom), lookupOf(s)); d.Action == "feature" {
		t.Errorf("no codes: %+v", d)
	}
	// Other star codes (the PSTN gateway's) are not touched.
	if d, _ := Decide(c, orig("sip:*999@"+dom), lookupOf(s)); d.Action != "continue" || d.RURI != "" {
		t.Errorf("*999: %+v", d)
	}
}

func TestFeaturePerCall(t *testing.T) {
	c := featureCfg()
	plain := subWith(t, func(*simservs.Form) {})
	hidden := subWith(t, func(f *simservs.Form) { f.OIR = "restricted" })

	d, _ := Decide(c, orig("sip:*6715125550199@"+dom+";user=phone"), lookupOf(plain))
	if d.Action != "continue" || d.RURI != "sip:15125550199@"+dom+";user=phone" || d.Privacy != "id" || d.Anonymize != 1 || d.Service != "OIR" {
		t.Errorf("*67: %+v", d)
	}
	d, _ = Decide(c, orig("tel:*67*5550199;phone-context="+dom), lookupOf(plain))
	if d.RURI != "tel:5550199;phone-context="+dom || d.Privacy != "id" {
		t.Errorf("*67 tel: %+v", d)
	}
	// *82 shows the number of a subscriber who hides it by default, and
	// overrides the Privacy the phone set.
	r := orig("sip:*8215125550199@" + dom)
	r.Privacy = "id"
	d, _ = Decide(c, r, lookupOf(hidden))
	if d.RURI != "sip:15125550199@"+dom || d.Privacy != "none" || d.Anonymize != 0 {
		t.Errorf("*82: %+v", d)
	}
	// Without a code the default applies.
	if d, _ := Decide(c, orig("sip:15125550199@"+dom), lookupOf(hidden)); d.Privacy != "id" || d.RURI != "" {
		t.Errorf("OIR default: %+v", d)
	}
	// Per-call codes work for callers without a document.
	d, _ = Decide(c, orig("sip:*6715125550199@"+dom), lookupOf(Subscriber{MSISDN: "none"}))
	if d.RURI != "sip:15125550199@"+dom || d.Privacy != "id" || d.Known {
		t.Errorf("*67 unknown caller: %+v", d)
	}
	// Barring applies to the number after the code.
	barred := subWith(t, func(f *simservs.Form) { f.OCBActive, f.BOIC = true, true })
	if d, _ := Decide(c, orig("sip:*67011441234567890@"+dom), lookupOf(barred)); d.Action != "reject" || d.Service != "OCB" {
		t.Errorf("*67 to a barred number: %+v", d)
	}
	// An emergency number after the code is passed on untouched otherwise.
	if d, _ := Decide(c, orig("sip:*67911@"+dom), lookupOf(barred)); d.RURI != "sip:911@"+dom || d.Reason != "emergency" || d.Action != "continue" {
		t.Errorf("*67 911: %+v", d)
	}
	off := c
	off.DisableOIR = true
	if d, _ := Decide(off, orig("sip:*6715125550199@"+dom), lookupOf(plain)); d.Action != "feature" || d.Code != 403 {
		t.Errorf("*67 with OIR off: %+v", d)
	}
}

func TestCheckFeatureCodes(t *testing.T) {
	if errs := CheckFeatureCodes(DefaultFeatureCodes); len(errs) != 0 {
		t.Fatal(errs)
	}
	errs := CheckFeatureCodes(map[string]string{FeatureCFUOn: "*7", FeatureCFUOff: "*72", FeatureDNDOn: "*78", FeatureDNDOff: "*78",
		FeatureACROn: "72", "bogus": "*1", FeatureACROff: ""})
	var all []string
	for _, e := range errs {
		all = append(all, e.Error())
	}
	got := strings.Join(all, "\n")
	for _, want := range []string{`unknown feature "bogus"`, `acr_on: "72" is not`, "cfu_off (*72) and cfu_on (*7): one code starts the other",
		"dnd_off and dnd_on both use *78"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if len(errs) != 6 { // *7 also starts both *78s
		t.Errorf("%d errors:\n%s", len(errs), got)
	}
}

func TestSplitDialled(t *testing.T) {
	for _, tc := range []struct{ in, prefix, user, rest string }{
		{"sip:*72123@d;user=phone", "sip:", "*72123", "@d;user=phone"},
		{"<sips:%2367@d>", "sips:", "#67", "@d"},
		{"tel:*73", "tel:", "*73", ""},
		{"tel:*73;phone-context=d", "tel:", "*73", ";phone-context=d"},
		{"sip:*72;phone-context=d@d", "sip:", "*72", ";phone-context=d@d"},
	} {
		p, u, r, ok := splitDialled(tc.in)
		if !ok || p != tc.prefix || u != tc.user || r != tc.rest {
			t.Errorf("%s: %q %q %q %v", tc.in, p, u, r, ok)
		}
	}
	for _, bad := range []string{"sip:d", "urn:service:sos", "mailto:x@y", "sip:%zz@d"} {
		if _, _, _, ok := splitDialled(bad); ok {
			t.Errorf("%s accepted", bad)
		}
	}
}
