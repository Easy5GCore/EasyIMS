package ims

import (
	"strings"
	"testing"
)

// The call records (ADR-0036) read the gateway's internal CDR file, which is
// written whatever the user's PSTN.CDR setting says; that setting only loads
// the CSV backend.
func TestAsteriskInternalCDR(t *testing.T) {
	for _, csv := range []bool{false, true} {
		s := pstnSite()
		s.PSTN.CDR = csv
		files, err := Render(s)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, f := range files {
			got[f.Path] = f.Content
		}
		if !strings.Contains(got["/etc/asterisk/cdr.conf"], "\nenable=yes\n") {
			t.Errorf("csv=%v: CDRs are off", csv)
		}
		mods := got["/etc/asterisk/modules.conf"]
		for _, want := range []string{"load => cdr_custom.so", "load => func_cdr.so"} {
			if !strings.Contains(mods, want) {
				t.Errorf("csv=%v: modules.conf lacks %q", csv, want)
			}
		}
		if csv != strings.Contains(mods, "load => cdr_csv.so") {
			t.Errorf("csv=%v: cdr_csv loaded wrongly", csv)
		}
		if c := got["/etc/asterisk/cdr_custom.conf"]; !strings.Contains(c, CDRSpoolName+" =>") || !strings.Contains(c, "${CDR(carrier)}") || !strings.Contains(c, "${CDR(ims_callid)}") {
			t.Errorf("cdr_custom.conf: %q", c)
		}
		dp := got["/etc/asterisk/extensions.conf"]
		for _, want := range []string{"Set(CDR(ims_callid)=${CHANNEL(pjsip,call-id)})", "Set(CDR(carrier)=acme)", "Set(CDR(carrier)=backup)"} {
			if !strings.Contains(dp, want) {
				t.Errorf("csv=%v: extensions.conf lacks %q", csv, want)
			}
		}
	}
}
