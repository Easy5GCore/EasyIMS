package ims

import (
	"strings"
	"testing"
)

// The PSTN gateway (Asterisk) answers on a loopback address. Its Contact
// must never reach a phone: route[GW_CONTACT] swaps it for the S-CSCF, and
// the phone's in-dialog requests are sent back to the real address.
func TestSCSCFHidesGatewayContact(t *testing.T) {
	b, err := templates.ReadFile("templates/kamailio_scscf/kamailio_scscf.cfg.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "route[GW_CONTACT]\n{")
	if i < 0 {
		t.Fatal("no route[GW_CONTACT]")
	}
	body := s[i:]
	body = body[:strings.Index(body, "\n}\n")]
	for _, want := range []string{
		"!= GW_IP",
		"$dlg_var(gw_contact) =",
		"remove_hf(\"Contact\")",
		"sip:gw@\" + SCSCF_CONTACT",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("route[GW_CONTACT] lacks %q", want)
		}
	}
	// The reply route calls it, before the reply leaves for the phone.
	r := s[strings.Index(s, "onreply_route[pstn_reply]"):]
	r = r[:strings.Index(r, "route(apply_privacy)")]
	if !strings.Contains(r, "route(GW_CONTACT)") {
		t.Error("pstn_reply does not call route[GW_CONTACT]")
	}
	// The phone's request comes back to sip:gw@S-CSCF: restored before the
	// ACK/CANCEL handling and the registrar/iFC dispatch.
	rec := strings.Index(s, "$rU == \"gw\" && uri == myself && $dlg_var(gw_contact) != $null")
	ack := strings.Index(s, "if (is_method(\"ACK\")) {\n\t\tt_relay();")
	if rec < 0 || ack < 0 || rec > ack {
		t.Errorf("gateway Contact recovery missing or after ACK handling (%d, %d)", rec, ack)
	}
	if !strings.Contains(s[rec:rec+300], "$ru = $dlg_var(gw_contact);") {
		t.Error("recovery does not restore the real Contact")
	}
}
