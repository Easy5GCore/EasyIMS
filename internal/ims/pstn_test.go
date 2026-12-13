package ims

import (
	"strings"
	"testing"
)

func pstnSite() Site {
	s := Defaults()
	s.PCSCF.IP = "192.0.2.10"
	s.Rx.Enabled = false
	s.PSTN.Carriers = []Carrier{
		{ID: "acme", Name: "Acme", Enabled: true, Auth: "registration", BindIP: "192.0.2.10", Hosts: []string{"sip.acme.example:5060"},
			Username: "4155550100", HasPassword: true, Qualify: 30, MaxChannels: 10},
		{ID: "backup", Name: "Backup", Enabled: true, Auth: "ip", BindIP: "192.0.2.10", Hosts: []string{"198.51.100.7"}, Egress: "national"},
	}
	s.PSTN.Routes = []PSTNRoute{{Name: "NANP", Enabled: true, Prefix: "1", MinLen: 11, MaxLen: 11, Carriers: []string{"acme", "backup"}}}
	s.PSTN.DIDs = []DID{{Number: "15125550100", MSISDN: "15550001234", OutboundCLI: true}}
	s.Normalize()
	return s
}

func TestNumberingNormalise(t *testing.T) {
	n := DefaultPSTN().Numbering
	for in, want := range map[string]string{
		"+1 (512) 555-0100": "15125550100", "5125550100": "15125550100", "15125550100": "15125550100",
		"011442071234567": "442071234567", "*999": "*999", "999": "999", "#123": "#123",
	} {
		if got := n.Normalise(in); got != want {
			t.Errorf("Normalise(%q) = %q, want %q", in, got, want)
		}
	}
	uk := NumberingPlan{CountryCode: "44", NationalLength: 10, TrunkPrefix: "0", IntlPrefix: "00"}
	if got := uk.Normalise("02071234567"); got != "442071234567" {
		t.Errorf("UK national: %q", got)
	}
	if got := n.Format("15125550100", "national"); got != "5125550100" {
		t.Errorf("national format: %q", got)
	}
	if got := n.Format("442071234567", "national"); got != "011442071234567" {
		t.Errorf("international in national format: %q", got)
	}
}

func TestPSTNTest(t *testing.T) {
	s := pstnSite()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{"911": "emergency", "*999": "short_code", "999": "short_code", "(512) 555-0100": "route", "+442071234567": "unrouted"}
	for in, want := range cases {
		if got := s.PSTN.Test(in); got.Result != want {
			t.Errorf("Test(%q) = %s (%s), want %s", in, got.Result, got.Detail, want)
		}
	}
	r := s.PSTN.Test("5125550100")
	if len(r.Carriers) != 2 || r.Carriers[0] != "acme → +15125550100" || r.Carriers[1] != "backup → 5125550100" {
		t.Errorf("carriers %v", r.Carriers)
	}
}

func TestPSTNValidateTollFraud(t *testing.T) {
	bad := func(name string, mut func(*Site), want string) {
		t.Helper()
		s := pstnSite()
		mut(&s)
		err := s.Validate()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", name, err, want)
		}
	}
	bad("catch-all", func(s *Site) { s.PSTN.Routes[0].Prefix, s.PSTN.Routes[0].MinLen = "", 1 }, "at least 7 digits")
	bad("emergency route", func(s *Site) { s.PSTN.Routes[0].Prefix, s.PSTN.Routes[0].MinLen, s.PSTN.Routes[0].MaxLen = "9", 3, 3 }, "emergency number 911")
	bad("short-code route", func(s *Site) { s.PSTN.Routes[0].Prefix, s.PSTN.Routes[0].MinLen, s.PSTN.Routes[0].MaxLen = "99", 3, 3 }, "short code 999")
	bad("no password", func(s *Site) { s.PSTN.Carriers[0].HasPassword = false }, "needs a password")
	bad("P-CSCF port", func(s *Site) { s.PSTN.Carriers[0].BindPort = 5060 }, "P-CSCF's SIP port")
	bad("RTP overlap", func(s *Site) { s.PSTN.RTPMin, s.PSTN.RTPMax = 25000, 26000 }, "overlap the media ports")
	bad("loopback gateway media", func(s *Site) { s.PSTN.MediaIP = "127.0.0.1" }, "not loopback")
	bad("two caller IDs", func(s *Site) {
		s.PSTN.DIDs = append(s.PSTN.DIDs, DID{Number: "15125550101", MSISDN: "15550001234", OutboundCLI: true})
	}, "more than one DID")
	bad("unknown carrier", func(s *Site) { s.PSTN.Routes[0].Carriers = []string{"nope"} }, "doesn't exist")
}

func TestAsteriskRender(t *testing.T) {
	s := pstnSite()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range files {
		got[f.Path] = f.Content
	}
	wiz := got["/etc/asterisk/pjsip_wizard.conf"]
	for _, want := range []string{"[carrier-acme]", "outbound_auth/password=«secret:" + CarrierSecretName("acme") + "»",
		"identify/match=sip.acme.example", "[carrier-backup]", "sends_registrations=no", "identify/match=198.51.100.7"} {
		if !strings.Contains(wiz, want) {
			t.Errorf("pjsip_wizard.conf lacks %q", want)
		}
	}
	dp := got["/etc/asterisk/extensions.conf"]
	for _, want := range []string{"DID_15125550100=15550001234", "CLI_15550001234=15125550100", "exten => *999,1", "exten => 999,1",
		`REGEX("^1[0-9]{10,10}$" ${NUM})`, "Gosub(easyims-out-acme,s,1)", "[from-carrier-backup]", "exten => 911,1", "GROUP_COUNT(acme@pstn)} > 10",
		// A conference's dial-out shows the subscriber who added the participant.
		`ExecIf($["${c:0:5}" = "conf-" & ${LEN(${rb})} > 0]?Set(LOCAL(c)=${CUT(CUT(rb,@,1),:,2)}))`} {
		if !strings.Contains(dp, want) {
			t.Errorf("extensions.conf lacks %q", want)
		}
	}
	// Carriers reach subscribers only: their contexts never dial a carrier.
	in := dp[strings.Index(dp, "[easyims-inbound]"):]
	if strings.Contains(in, "easyims-out-") || strings.Contains(in, "easyims-routes") {
		t.Error("a carrier context can reach the outbound routes")
	}
	if !strings.Contains(got["/etc/asterisk/pjsip.conf"], "external_media_address=192.0.2.10") {
		t.Error("the gateway would advertise loopback media")
	}
	// The IMS endpoint keeps the route set as the CSCFs recorded it: with
	// rewrite_contact=yes a call from the PSTN's ACK and BYE skipped the
	// S-CSCF's first dialog, which then stayed open.
	pj := got["/etc/asterisk/pjsip.conf"]
	ims := pj[strings.Index(pj, "[ims]\ntype=endpoint"):]
	ims = ims[:strings.Index(ims, "\n[")]
	if !strings.Contains(ims, "\nrewrite_contact=no\n") || strings.Count(ims, "\nrewrite_contact=") != 1 {
		t.Error("the IMS endpoint rewrites the route set (rewrite_contact)")
	}
	if !strings.Contains(got["/etc/kamailio_scscf/dispatcher.list"], "1 sip:ibcf.") {
		t.Error("dispatcher set 1 is not the gateway")
	}
	pc := got["/etc/kamailio_scscf/pstn.cfg"]
	if !strings.Contains(pc, `"^\+?(911|933)$"`) || !strings.Contains(pc, `"^011[0-9]{7,}$"`) {
		t.Error("S-CSCF number handling not rendered")
	}

	s.PSTN.Enabled = false
	files, _ = Render(s)
	for _, f := range files {
		if f.Component == asteriskComponent {
			t.Fatalf("%s rendered with the gateway off", f.Path)
		}
		if f.Path == "/etc/kamailio_scscf/dispatcher.list" && strings.Contains(f.Content, "1 sip:") {
			t.Error("dispatcher set 1 with the gateway off")
		}
	}
}
