package ims

import (
	"bufio"
	"os"
	"strings"
	"testing"
	"time"
)

func TestVoWiFiMetrics(t *testing.T) {
	now := time.Date(2026, 12, 15, 20, 0, 0, 0, time.UTC)
	a := &AccessState{Available: true, UEs: []UEAccess{
		{UEIP: "10.46.0.7", Access: AccessWiFi, IMPU: "sip:001010000000001@ims.example"},
		{UEIP: "10.46.0.10", Access: AccessWiFi, IMPU: "sip:001010000000002@ims.example"},
		{UEIP: "10.46.0.11", Access: AccessWiFi, IMPU: "sip:001010000000002@ims.example"},
		{UEIP: "10.46.0.71", Access: "", IMPU: "sip:001010000000010@ims.example"},
		{UEIP: "10.46.0.75", Access: AccessNR, IMPU: "sip:001010000000003@ims.example"},
	}, WrongAPN: []WrongAPN{{}}}
	r := &EPDGProbeResult{CheckedAt: now.Add(-40 * time.Second), Status: "ok", IKE: []IKEPing{
		{Address: "192.0.2.70:500", Result: "ok", RTTMs: 2},
		{Address: "192.0.2.71:500", Result: "no_answer"},
	}}
	var b strings.Builder
	writeVoWiFiMetrics(&b, a, r, now)
	out := b.String()
	for _, want := range []string{
		"easyims_vowifi_access_up 1\n",
		`easyims_vowifi_registered_ues{access="wifi"} 3` + "\n",
		`easyims_vowifi_registered_ues{access="lte"} 1` + "\n", // no access yet counts as LTE
		`easyims_vowifi_registered_ues{access="nr"} 1` + "\n",
		`easyims_vowifi_registered_impus{access="wifi"} 2` + "\n",
		"easyims_vowifi_wrong_apn_ues 1\n",
		"easyims_vowifi_epdg_checked 1\n",
		"easyims_vowifi_epdg_up 1\n",
		`easyims_vowifi_epdg_status{status="ok"} 1` + "\n",
		"easyims_vowifi_epdg_check_age_seconds 40\n",
		`easyims_vowifi_epdg_ike_ok{address="192.0.2.71:500"} 0` + "\n",
		`easyims_vowifi_epdg_ike_rtt_seconds{address="192.0.2.70:500"} 0.002` + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, `rtt_seconds{address="192.0.2.71:500"}`) {
		t.Error("an address that didn't answer has a round trip")
	}

	// Every easyims_vowifi_ name the dashboards may use is one this writes.
	f, err := os.Open("../observability/testdata/metrics.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if name := strings.TrimSpace(sc.Text()); strings.HasPrefix(name, "easyims_vowifi_") && !strings.Contains(out, "# TYPE "+name+" ") {
			t.Errorf("%s is listed as verified but never written", name)
		}
	}

	// P-CSCF unreadable, no ePDG check: only the two status gauges.
	b.Reset()
	writeVoWiFiMetrics(&b, nil, nil, now)
	if out := b.String(); !strings.Contains(out, "easyims_vowifi_access_up 0\n") || !strings.Contains(out, "easyims_vowifi_epdg_checked 0\n") ||
		strings.Contains(out, "registered_ues") || strings.Contains(out, "epdg_up") {
		t.Errorf("unreadable state:\n%s", out)
	}
}
