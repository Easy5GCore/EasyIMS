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

// The AVPs of the online charging flows (the S-CSCF's and SMSC's Ro, the
// OCS's answers) are named, not shown as "AVP <code>": RFC 4006 and
// TS 32.299 table 7.2.0.
func TestChargingAVPNames(t *testing.T) {
	want := map[avpKey]string{
		{0, 418}:           "CC-Session-Failover",
		{0, 430}:           "Final-Unit-Indication",
		{0, 433}:           "Redirect-Address-Type",
		{0, 434}:           "Redirect-Server",
		{0, 435}:           "Redirect-Server-Address",
		{0, 449}:           "Final-Unit-Action",
		{0, 454}:           "CC-Unit-Type",
		{Vendor3GPP, 830}:  "User-Session-Id",
		{Vendor3GPP, 834}:  "SIP-Request-Timestamp",
		{Vendor3GPP, 837}:  "Application-Provided-Called-Party-Address",
		{Vendor3GPP, 838}:  "Inter-Operator-Identifier",
		{Vendor3GPP, 839}:  "Originating-IOI",
		{Vendor3GPP, 850}:  "Application-Server-Information",
		{Vendor3GPP, 868}:  "Time-Quota-Threshold",
		{Vendor3GPP, 872}:  "Reporting-Reason",
		{Vendor3GPP, 1251}: "Requested-Party-Address",
		{Vendor3GPP, 2000}: "SMS-Information",
		{Vendor3GPP, 2016}: "SMS-Node",
		{Vendor3GPP, 2301}: "SIP-Request-Timestamp-Fraction",
	}
	for k, name := range want {
		if d, ok := avpDict[k]; !ok || d.name != name {
			t.Errorf("AVP %d (vendor %d): got %q, want %q", k.code, k.vendor, d.name, name)
		}
	}
	fua := avpDict[avpKey{0, 449}]
	if got := renderAVP(fua, []byte{0, 0, 0, 0}); got != "TERMINATE (0)" {
		t.Errorf("Final-Unit-Action 0 renders %q", got)
	}
	vd := avpDict[avpKey{0, 447}]
	if got := renderAVP(vd, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xfe}); got != "-2" {
		t.Errorf("Value-Digits -2 renders %q", got)
	}
	// The SMSC puts its address as an E.164 Address (family 8), seen on the reference lab.
	sa := avpDict[avpKey{Vendor3GPP, 2017}]
	if got := renderAVP(sa, append([]byte{0, 8}, "15550000000"...)); got != "15550000000" {
		t.Errorf("SMSC-Address renders %q", got)
	}
}
