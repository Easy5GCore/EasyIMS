package ims

import (
	"strings"
	"testing"
)

// EasyIMS has no presence server: a UE's PUBLISH (Event: presence) used to
// be routed as a terminating request back to the UE's own contact. The
// S-CSCF now answers it, and a presence SUBSCRIBE, with 489 Bad Event before
// any registrar or iFC routing, and leaves the reg, conference and
// message-summary events and MESSAGE alone.
func TestSCSCFAnswersPresenceWith489(t *testing.T) {
	b, err := templates.ReadFile("templates/kamailio_scscf/kamailio_scscf.cfg.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	main := s[strings.Index(s, "\nroute {\n"):]
	main = main[:strings.Index(main, "\n}\n")]

	rule := strings.Index(main, `is_method("PUBLISH") ||`)
	if rule < 0 {
		t.Fatal("no presence rule in the main route")
	}
	reply := strings.Index(main[rule:], `sl_send_reply("489", "Bad Event - no presence server");`)
	if reply < 0 {
		t.Fatal("the presence rule does not answer 489")
	}
	block := main[rule : rule+reply]
	if !strings.Contains(block, `is_method("SUBSCRIBE") && search("^(Event|o)([ \t]*):([ \t]*)presence([ \t;]|$)")`) {
		t.Errorf("only SUBSCRIBE for the presence event may be answered:\n%s", block)
	}
	if !strings.Contains(block, "Contact: <sip:$Ri:$Rp>") {
		t.Error("the reply needs a Contact so the P-CSCF can relay it over IPsec")
	}
	// The reg event keeps its own handling, ahead of the rule.
	for _, m := range []string{`is_method("SUBSCRIBE") && search("^(Event|o)([ \t]*):([ \t]*)reg")`, `is_method("PUBLISH") && search("^(Event|o)([ \t]*):([ \t]*)reg")`} {
		i := strings.Index(main, m)
		if i < 0 || i > rule {
			t.Errorf("%q must be handled before the presence rule", m)
		}
	}
	// Ahead of the registrar lookup and terminating routing.
	for _, later := range []string{"loose_route()", "route(term)", "route(orig)"} {
		if i := strings.Index(main, later); i >= 0 && i < rule {
			t.Errorf("the presence rule must come before %s", later)
		}
	}
	if strings.Contains(block, "MESSAGE") {
		t.Error("MESSAGE (SMS over IP) must stay untouched")
	}

	// The rule is in the rendered file too.
	got := renderMap(t, mmtelSite())
	var found bool
	for p, f := range got {
		if strings.HasSuffix(p, "kamailio_scscf.cfg") {
			found = strings.Contains(f.Content, `sl_send_reply("489", "Bad Event - no presence server");`)
		}
	}
	if !found {
		t.Error("rendered S-CSCF config lacks the presence rule")
	}
}
