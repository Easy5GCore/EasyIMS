package wire

import (
	"io"
	"net/netip"
	"os"
	"strings"
	"testing"
)

// The fixtures are real captures from the development IMS (Kamailio 6.0.5
// P-, I- and S-CSCF, pyHSS), taken with `tcpdump -i any` while a small test
// client sent:
//
//   - pcscf_register_invite.pcap: from a host on the LAN to the P-CSCF over
//     UDP: OPTIONS, a REGISTER for an unknown IMSI (001010000009999), a
//     REGISTER for a provisioned one (001010000000001) and an INVITE to
//     tel:15550000005 from the unregistered UE (rejected 403). The P-CSCF's
//     Rx peer was down, so both REGISTERs stall after 100 Trying. Also on
//     the wire: CSCF-to-HSS Diameter watchdogs, the S-CSCF's OPTIONS
//     keepalives towards the TAS, and siptrace's HEPv1 copies.
//   - icscf_register_cx.pcap: on the IMS host, the same REGISTERs sent
//     straight to the I-CSCF: UAR/UAA (DIAMETER_ERROR_USER_UNKNOWN) and 403
//     for the unknown IMSI; UAR/UAA, MAR/MAA and the S-CSCF's 401 challenge
//     (with ck=/ik=) for the provisioned one.
//
// Anonymised before committing: LAN addresses became documentation
// addresses (UE 192.0.2.145, P-CSCF 203.0.113.20), MAC addresses were
// zeroed, and the real authentication vector (MAA SIP-Authenticate,
// SIP-Authorization, Confidentiality-Key, Integrity-Key, and the same values
// in the 401's nonce/ck/ik) was replaced by synthetic bytes of equal length.

func readFixture(t *testing.T, name string) []Frame {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := NewPcapReader(f)
	if err != nil {
		t.Fatal(err)
	}
	if r.Link != LinkLinuxSLL2 {
		t.Fatalf("link type %d, want SLL2", r.Link)
	}
	var out []Frame
	for {
		fr, err := r.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fr)
	}
}

var diameterPorts = map[uint16]bool{3868: true, 3869: true, 3870: true, 3871: true}
var sipPorts = map[uint16]bool{5060: true, 4060: true, 6060: true}

func testClassifier(src, dst netip.AddrPort, tr string) Kind {
	if tr == "tcp" && (diameterPorts[src.Port()] || diameterPorts[dst.Port()]) {
		return KindDiameter
	}
	if sipPorts[src.Port()] || sipPorts[dst.Port()] {
		return KindSIP
	}
	return KindUnknown
}

func fixtureUnits(t *testing.T, name string) []*Unit {
	t.Helper()
	var units []*Unit
	a := NewAssembler(testClassifier, false)
	a.OnUnit = func(u *Unit) { units = append(units, u) }
	for i, fr := range readFixture(t, name) {
		a.Add(int64(i), &fr)
	}
	a.Flush()
	return units
}

func sipUnits(t *testing.T, units []*Unit) []*SIPMessage {
	t.Helper()
	var out []*SIPMessage
	for _, u := range units {
		if u.Kind != KindSIP || u.Partial {
			continue
		}
		m, err := ParseSIP(u.Data)
		if err != nil {
			t.Fatalf("%s→%s: %v", u.Src, u.Dst, err)
		}
		out = append(out, m)
	}
	return out
}

func findSIP(msgs []*SIPMessage, pred func(*SIPMessage) bool) *SIPMessage {
	for _, m := range msgs {
		if pred(m) {
			return m
		}
	}
	return nil
}

func TestDecodeFixtureSIP(t *testing.T) {
	msgs := sipUnits(t, fixtureUnits(t, "pcscf_register_invite.pcap"))
	inv := findSIP(msgs, func(m *SIPMessage) bool { return m.Request && m.Method == "INVITE" })
	if inv == nil {
		t.Fatal("no INVITE decoded")
	}
	if inv.RequestURI != "tel:15550000005" {
		t.Errorf("R-URI %q", inv.RequestURI)
	}
	if n, meth := inv.CSeq(); n != 1 || meth != "INVITE" {
		t.Errorf("CSeq %d %s", n, meth)
	}
	from := ParseNameAddr(inv.Header("From"))
	if URIUser(from.URI) != "001010000000001" || from.Params["tag"] == "" {
		t.Errorf("From %+v", from)
	}
	if URIUser(ParseNameAddr(inv.Header("To")).URI) != "15550000005" {
		t.Errorf("To user %q", URIUser(ParseNameAddr(inv.Header("To")).URI))
	}
	if h := ViaHost(inv.HeaderValues("Via")[0]); h != "192.0.2.145" {
		t.Errorf("Via host %q", h)
	}
	sdp := ParseSDP(inv.Body)
	if sdp == nil || sdp.ConnIP != "192.0.2.145" || len(sdp.Media) != 1 {
		t.Fatalf("SDP %+v", sdp)
	}
	m := sdp.Media[0]
	if m.Type != "audio" || m.Port != 40000 || m.Direction != "sendrecv" || len(m.Codecs) != 3 || m.Codecs[0] != "AMR-WB/16000" || m.Codecs[2] != "telephone-event/8000" {
		t.Errorf("media %+v", m)
	}
	rej := findSIP(msgs, func(m *SIPMessage) bool { return m.Status == 403 })
	if rej == nil || rej.CallID() != inv.CallID() || !strings.Contains(rej.Reason, "register first") {
		t.Fatalf("403 %+v", rej)
	}
	// The stalled REGISTERs: a 100 Trying and nothing else.
	regs := 0
	for _, m := range msgs {
		if m.Request && m.Method == "REGISTER" {
			regs++
			for _, r := range msgs {
				if !r.Request && r.CallID() == m.CallID() && r.Status >= 200 {
					t.Errorf("REGISTER %s got a final response %d", m.CallID(), r.Status)
				}
			}
		}
	}
	if regs != 2 {
		t.Errorf("%d REGISTERs, want 2", regs)
	}
}

func TestDecodeFixtureCx(t *testing.T) {
	units := fixtureUnits(t, "icscf_register_cx.pcap")
	var diam []*DiameterMessage
	for _, u := range units {
		if u.Kind == KindDiameter && !u.Partial {
			m, err := ParseDiameter(u.Data)
			if err != nil {
				t.Fatal(err)
			}
			if m.Command != 280 {
				diam = append(diam, m)
			}
		}
	}
	want := []string{"UAR", "UAA", "UAR", "UAA", "MAR", "MAA"}
	if len(diam) != len(want) {
		t.Fatalf("%d Cx messages, want %d", len(diam), len(want))
	}
	for i, m := range diam {
		if m.Short != want[i] || m.AppName != "Cx" {
			t.Errorf("message %d: %s %s, want %s Cx", i, m.Short, m.AppName, want[i])
		}
	}
	if diam[1].ExperimentalResult != 5001 || ExperimentalResultName(5001) != "DIAMETER_ERROR_USER_UNKNOWN" {
		t.Errorf("first UAA experimental result %d", diam[1].ExperimentalResult)
	}
	if diam[0].SessionID != diam[1].SessionID || diam[0].UserName != "001010000009999@ims.mnc001.mcc001.3gppnetwork.org" {
		t.Errorf("UAR/UAA %q %q %q", diam[0].SessionID, diam[1].SessionID, diam[0].UserName)
	}
	maa := diam[5]
	if maa.ResultCode != 2001 || maa.AuthItems != 1 || maa.OriginHost != "hss.ims.mnc001.mcc001.3gppnetwork.org" {
		t.Errorf("MAA %+v", maa)
	}
	if len(maa.PublicIdentities) != 1 || maa.PublicIdentities[0] != "sip:001010000000001@ims.mnc001.mcc001.3gppnetwork.org" {
		t.Errorf("Public-Identity %v", maa.PublicIdentities)
	}
	// Secret AVPs are never rendered.
	var item *DiameterAVP
	for i := range maa.AVPs {
		if maa.AVPs[i].Name == "SIP-Auth-Data-Item" {
			item = &maa.AVPs[i]
		}
	}
	if item == nil {
		t.Fatal("no SIP-Auth-Data-Item")
	}
	hidden := 0
	for _, c := range item.Children {
		if c.Masked {
			hidden++
			if strings.Contains(c.Value, "0x") {
				t.Errorf("%s shows its value %q", c.Name, c.Value)
			}
		}
	}
	if hidden != 4 {
		t.Errorf("%d hidden AVPs in SIP-Auth-Data-Item, want 4", hidden)
	}
	msgs := sipUnits(t, units)
	if r := findSIP(msgs, func(m *SIPMessage) bool { return m.Status == 403 }); r == nil || r.Reason != "Forbidden - HSS User Unknown" {
		t.Errorf("403 %+v", r)
	}
	if r := findSIP(msgs, func(m *SIPMessage) bool { return m.Status == 401 }); r == nil || !strings.Contains(r.Header("WWW-Authenticate"), "AKAv1-MD5") {
		t.Errorf("401 %+v", r)
	}
}
