package wire

import "testing"

// Rx AVP codes, TS 29.214 table 5.3.0. These were once one code too low.
func TestRxAVPCodes(t *testing.T) {
	want := map[uint32]string{
		515: "Max-Requested-Bandwidth-DL",
		516: "Max-Requested-Bandwidth-UL",
		517: "Media-Component-Description",
		518: "Media-Component-Number",
		519: "Media-Sub-Component",
		520: "Media-Type",
		521: "RR-Bandwidth",
		522: "RS-Bandwidth",
		523: "SIP-Forking-Indication",
		524: "Codec-Data",
		525: "Service-URN",
		526: "Acceptable-Service-Info",
		533: "Rx-Request-Type",
		534: "Min-Requested-Bandwidth-DL",
		535: "Min-Requested-Bandwidth-UL",
		536: "Required-Access-Info",
	}
	for code, name := range want {
		if d, ok := avpDict[avpKey{Vendor3GPP, code}]; !ok || d.name != name {
			t.Errorf("3GPP AVP %d: got %q, want %q", code, d.name, name)
		}
	}
	if _, ok := avpDict[avpKey{Vendor3GPP, 514}]; ok {
		t.Error("3GPP AVP 514 is not an Rx AVP")
	}
}
