package ims

import (
	"strconv"
	"strings"
	"testing"
)

// A renewal REGISTER arrives over the UE's IPsec security association. The
// 401 that challenges it (and any other error reply) must go back over that
// association, as the 200 does: sent the default way it left on the UE's
// client SA and the UE never saw it, so every challenged renewal stalled for
// about three minutes and ended in a fresh registration. An initial
// REGISTER, on the P-CSCF's own SIP port, has no SA and is left alone.
func TestRegisterErrorRepliesGoOverTheIPsecSA(t *testing.T) {
	s := testSite()
	s.PCSCF.Port = 5070
	m := renderMap(t, s)

	pcscf, ok := m["/etc/kamailio_pcscf/pcscf.cfg"]
	if !ok {
		t.Fatal("pcscf.cfg not rendered")
	}
	mustContain(t, "pcscf.cfg", pcscf.Content, "#!define PCSCF_SIP_PORT "+strconv.Itoa(s.PCSCF.Port)+"\n")

	reg, ok := m["/etc/kamailio_pcscf/route/register.cfg"]
	if !ok {
		t.Fatal("route/register.cfg not rendered")
	}
	r := reg.Content
	i := strings.Index(r, "onreply_route[REGISTER_reply]")
	if i < 0 {
		t.Fatal("no onreply_route[REGISTER_reply]")
	}
	r = r[i:]
	r = r[:strings.Index(r, "\n}\n")]

	// The forward sits in the branch for replies other than 200, after the
	// 401's ipsec_create(), and only for a REGISTER that came over an SA.
	other := strings.Index(r, "\telse {\n")
	if other < 0 {
		t.Fatal("REGISTER_reply has no branch for replies other than 200")
	}
	nb := r[other:]
	guard := strings.Index(nb, "if ($rs >= 300 && $T_req($Rp) != PCSCF_SIP_PORT) {")
	if guard < 0 {
		t.Fatal("replies other than 200 are not sent over the IPsec SA of a REGISTER that came over one")
	}
	create := strings.Index(nb, `ipsec_create("pcscf_location"`)
	if create < 0 || create > guard {
		t.Error("the 401's new SAs must be created before the reply is sent over the old ones")
	}
	if !strings.Contains(nb[guard:], `ipsec_forward("pcscf_location", IPSEC_FORWARD_FLAGS)`) {
		t.Error("the guarded block does not call ipsec_forward")
	}
}
