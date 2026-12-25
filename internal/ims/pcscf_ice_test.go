package ims

import (
	"strings"
	"testing"
)

// Phones on UDP/TCP (route ENC_RTP towards the UE, DEC_RTP from it) never
// get ICE: VoLTE and VoWiFi do not use it, and ICE candidates in an answer
// to an offer without ICE break RFC 8445 (a Pixel 7 hung up every call the
// IMS answered itself). Neither route may ask rtpengine to add ICE.
func TestPCSCFNoICETowardsPhones(t *testing.T) {
	b, err := templates.ReadFile("templates/kamailio_pcscf/route/rtp.cfg")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, r := range []string{"ENC_RTP", "DEC_RTP"} {
		i := strings.Index(s, "route["+r+"] {")
		if i < 0 {
			t.Fatalf("no route[%s]", r)
		}
		body := s[i:]
		body = body[:strings.Index(body, "\n}\n")+1]
		for _, avp := range []string{"rtpproxy_offer_flags", "rtpproxy_answer_flags"} {
			j := strings.Index(body, "$avp("+avp+") = \"")
			if j < 0 {
				t.Fatalf("route[%s] sets no %s", r, avp)
			}
			line := body[j:]
			line = line[:strings.Index(line, "\n")]
			if !strings.Contains(line, "ICE=remove") || strings.Contains(line, "ICE=force") {
				t.Errorf("route[%s] %s must strip ICE: %s", r, avp, line)
			}
		}
	}
}
