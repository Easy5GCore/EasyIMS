package ims

import (
	"os"
	"strings"
	"testing"
)

// The P-CSCF keeps the IMEI TAC of each registration (ue_imei) beside the
// User-Agent (ue_dev): it is declared, filled from the Contact's
// +sip.instance, and removed with the registration.
func TestPCSCFKeepsIMEITAC(t *testing.T) {
	b, err := os.ReadFile("templates/kamailio_pcscf/kamailio_pcscf.cfg")
	if err != nil {
		t.Fatal(err)
	}
	cfg := string(b)
	for _, want := range []string{
		`"ue_imei=>size=8;autoexpire=UE_REGISTRATION_EXPIRES;"`,
		`urn:gsma:imei:([0-9]{8})`,
		`$sht(ue_imei=>$var(uar_ip))`,
		`$shtex(ue_imei=>$var(uar_ip))`,
		`sht_rm("ue_imei", "$var(uf_ip)");`,
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("the P-CSCF config lacks %s", want)
		}
	}
}
