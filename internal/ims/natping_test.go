package ims

import (
	"strings"
	"testing"
)

// The keepalive mode decides which P-CSCF defines are rendered, and a site
// saved before the mode existed keeps its old on/off meaning.
func TestNATPingModeRender(t *testing.T) {
	cases := []struct {
		name      string
		mode      string
		legacy    bool
		natping   bool
		skipIPsec bool
	}{
		{"off", NATPingOff, true, false, false},
		{"auto", NATPingAuto, false, true, true},
		{"all", NATPingAll, false, true, false},
		{"legacy on", "", true, true, false},
		{"legacy off", "", false, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := testSite()
			s.PCSCF.NATPingMode = c.mode
			s.PCSCF.NATPing = c.legacy
			files, err := Render(s)
			if err != nil {
				t.Fatal(err)
			}
			var cfg string
			for _, f := range files {
				if f.Path == "/etc/kamailio_pcscf/pcscf.cfg" {
					cfg = f.Content
				}
			}
			if cfg == "" {
				t.Fatal("pcscf.cfg not rendered")
			}
			has := func(d string) bool {
				for _, l := range strings.Split(cfg, "\n") {
					if l == "#!define "+d {
						return true
					}
				}
				return false
			}
			if has("WITH_NATPING") != c.natping {
				t.Errorf("WITH_NATPING defined = %v, want %v", has("WITH_NATPING"), c.natping)
			}
			if has("NATPING_SKIP_IPSEC") != c.skipIPsec {
				t.Errorf("NATPING_SKIP_IPSEC defined = %v, want %v", has("NATPING_SKIP_IPSEC"), c.skipIPsec)
			}
		})
	}
}

func TestNATPingModeValidate(t *testing.T) {
	s := testSite()
	s.PCSCF.NATPingMode = "sometimes"
	s.Normalize()
	if err := s.Validate(); err == nil {
		t.Fatal("an unknown keepalive mode was accepted")
	}
	d := Defaults()
	if d.PCSCF.NATPingMode != NATPingAuto || !d.PCSCF.NATPing {
		t.Fatalf("default keepalive mode = %q (nat_ping %v), want auto", d.PCSCF.NATPingMode, d.PCSCF.NATPing)
	}
}
