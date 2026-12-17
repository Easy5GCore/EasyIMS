package packetcore

import (
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/ims"
)

func TestWiFiSheet(t *testing.T) {
	site := ims.Defaults()
	site.PCSCF.IP = "192.0.2.10"
	site.Normalize()
	in := Inputs{Site: site, UEPools: []string{"10.45.0.0/16"}}
	p := DefaultProfile()
	base := len(Sheet(p, in))
	for _, epdg := range []string{EPDGVectorCore, EPDGOsmo, EPDGGeneric} {
		p := DefaultProfile()
		p.VoWiFi, p.EPDG = true, epdg
		if err := p.Validate(); err != nil {
			t.Fatal(err)
		}
		reqs := Sheet(p, in)
		if len(reqs) != base+6 {
			t.Fatalf("%s: %d requirements, want %d", epdg, len(reqs), base+6)
		}
		// The Wi-Fi Calling page's checklist finds its rows by key.
		var keys []string
		for _, r := range reqs {
			// The core rows carry keys too (they pick each row's diagram).
			if strings.HasPrefix(r.Key, "wifi_") {
				keys = append(keys, r.Key)
				if r.NeededFor != "VoWiFi" {
					t.Errorf("%s: row %q has a key but is for %s", epdg, r.Title, r.NeededFor)
				}
			}
		}
		if want := "wifi_core wifi_apn wifi_access wifi_epdg wifi_dns wifi_handsets"; strings.Join(keys, " ") != want {
			t.Errorf("%s: row keys %v, want %s", epdg, keys, want)
		}
		md := Markdown(p, in, reqs)
		for _, want := range []string{"Wi-Fi calling (ePDG)", site.EPDGName(), "ADR-0020", "001-01"} {
			if !strings.Contains(md, want) {
				t.Errorf("%s: sheet lacks %q", epdg, want)
			}
		}
		switch epdg {
		case EPDGOsmo:
			if !strings.Contains(md, "#665") {
				t.Error("osmo sheet lacks the forced-APN warning")
			}
		case EPDGVectorCore:
			if !strings.Contains(md, "include_apco: true") {
				t.Error("vectorcore sheet lacks the APCO setting")
			}
		}
		if len(manualFor(p)) != len(ManualItems)+len(WiFiManualItems) {
			t.Error("Wi-Fi manual items missing")
		}
	}
	p.EPDG = "strongswan"
	if p.Validate() == nil {
		t.Fatal("unknown ePDG accepted")
	}
}
