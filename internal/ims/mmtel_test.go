package ims

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/daemon"
	"github.com/paulmataruso/easyims/internal/network"
)

func mmtelSite() Site {
	s := Defaults()
	s.PCSCF.IP = "192.0.2.10"
	s.MCC, s.MNC = "001", "01"
	s.Rx.Enabled = false
	s.MMTel.Enabled = true
	s.MMTel.Ut.Enabled = true
	s.MMTel.Ut.TLS = true
	s.Normalize()
	return s
}

func renderMap(t *testing.T, s Site) map[string]File {
	t.Helper()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]File{}
	for _, f := range files {
		out[f.Path] = f
	}
	return out
}

var placeholderRe = regexp.MustCompile(`«secret:[^»]+»`)

func TestMMTelRender(t *testing.T) {
	s := mmtelSite()
	if err := s.Validate(); err != nil {
		t.Fatalf("valid site refused: %v", err)
	}
	got := renderMap(t, s)

	y, ok := got[mmtelConfig]
	if !ok || y.Mode != 0o600 || y.Component != MMTelComponent {
		t.Fatalf("mmtel.yaml: %+v", y)
	}
	cfg, err := daemon.Parse([]byte(placeholderRe.ReplaceAllString(y.Content, "x")))
	if err != nil {
		t.Fatalf("rendered mmtel.yaml does not load: %v\n%s", err, y.Content)
	}
	if cfg.Control != "127.0.0.1:9166" || !slices.Equal(cfg.Ut.Listen, []string{"192.0.2.10:80"}) ||
		!slices.Equal(cfg.Ut.TLSListen, []string{"192.0.2.10:443"}) || cfg.Ut.Names[0] != "xcap.ims.mnc001.mcc001.pub.3gppnetwork.org" {
		t.Errorf("daemon config: %+v", cfg)
	}
	if !strings.Contains(y.Content, "«secret:"+MMTelDBSecret()+"»") {
		t.Error("the database password is not a secret placeholder")
	}
	if !slices.Contains(cfg.Engine.Forbidden, "911") {
		t.Errorf("emergency numbers are forwarding targets: %v", cfg.Engine.Forbidden)
	}
	// Feature codes are off by default; on, the daemon gets them all.
	if len(cfg.Engine.FeatureCodes) != 0 || strings.Contains(y.Content, "feature_codes") {
		t.Errorf("feature codes on by default: %v", cfg.Engine.FeatureCodes)
	}
	fs := mmtelSite()
	fs.MMTel.FeatureCodes.Enabled = true
	fs.MMTel.FeatureCodes.ACROff = ""
	fy := renderMap(t, fs)[mmtelConfig]
	fcfg, err := daemon.Parse([]byte(placeholderRe.ReplaceAllString(fy.Content, "x")))
	if err != nil {
		t.Fatalf("mmtel.yaml with feature codes: %v", err)
	}
	if len(fcfg.Engine.FeatureCodes) != 11 || fcfg.Engine.FeatureCodes["cfu_on"] != "*72" || fcfg.Engine.FeatureCodes["acr_off"] != "" ||
		fcfg.Engine.FeatureAnswer != 603 {
		t.Errorf("feature codes: %v %d", fcfg.Engine.FeatureCodes, fcfg.Engine.FeatureAnswer)
	}

	tas := got["/etc/kamailio_tas/tas.cfg"].Content
	for _, want := range []string{"listen=udp:127.0.1.6:5060", `#!define MMTEL_URL "mmtel=>http://127.0.0.1:9166"`,
		"#!define DECISION_TIMEOUT_MS 800", "#!define HEP_CAPTURE_ID 105", "alias=tas." + s.Domain, "##!define WITH_CONFERENCE"} {
		if !strings.Contains(tas, want) {
			t.Errorf("tas.cfg lacks %q:\n%s", want, tas)
		}
	}
	main := got["/etc/kamailio_tas/kamailio_tas.cfg"].Content
	for _, want := range []string{`include_file "tas.cfg"`, "route[MMTEL]", "failure_route[MMTEL_FAILURE]", "route[THIRD_PARTY_REGISTER]",
		`http_connect("mmtel"`, `loadmodule "http_client.so"`, `modparam("siptrace", "hep_capture_id", HEP_CAPTURE_ID)`} {
		if !strings.Contains(main, want) {
			t.Errorf("kamailio_tas.cfg lacks %q", want)
		}
	}
	for _, u := range []string{"/etc/systemd/system/kamailio-tas.service", "/etc/systemd/system/easyims-mmtel.service"} {
		if f, ok := got[u]; !ok || !f.Unit && !strings.HasSuffix(u, "kamailio-tas.service") {
			t.Errorf("unit %s not rendered", u)
		}
	}

	ifc := got["/opt/pyhss/default_ifc.xml"].Content
	for _, want := range []string{"<ServerName>sip:tas." + s.Domain + ":5060</ServerName>", "<IncludeRegisterRequest/>",
		"<Method>REGISTER</Method>", "<SessionCase>0</SessionCase>", "<SessionCase>2</SessionCase>"} {
		if !strings.Contains(ifc, want) {
			t.Errorf("iFCs lack %q", want)
		}
	}
	if strings.Count(ifc, "sip:tas.") != 3 {
		t.Errorf("want 3 TAS iFCs, got %d", strings.Count(ifc, "sip:tas."))
	}

	names := map[string]string{}
	for _, h := range hostNames(s) {
		names[h.fqdn] = h.ip
	}
	for n, ip := range map[string]string{"tas." + s.Domain: "127.0.1.6", "xcap." + s.Domain: "192.0.2.10",
		"xcap.ims.mnc001.mcc001.pub.3gppnetwork.org": "192.0.2.10"} {
		if names[n] != ip {
			t.Errorf("%s resolves to %q, want %s", n, names[n], ip)
		}
	}
	if !slices.Contains(zones(s), "ims.mnc001.mcc001.pub.3gppnetwork.org") {
		t.Errorf("zones %v lack the 3GPP XCAP zone", zones(s))
	}

	var ut *network.Binding
	fw := FirewallBindings(s)
	for i := range fw {
		if fw[i].UsedBy == "Ut (XCAP) for phones" {
			ut = &fw[i]
		}
	}
	if ut == nil || ut.Ports != "80,443" || ut.From != network.FromUE {
		t.Errorf("Ut firewall opening: %+v", ut)
	}
	if !slices.Contains(startOrder(s), MMTelUnit) || !slices.Contains(managedUnits(s), TASUnit) {
		t.Error("MMTel units are not started or managed")
	}
	dbs := databases(s)
	if dbs[len(dbs)-1].req.Database != "mmtel" {
		t.Error("no mmtel database")
	}

	// Off: nothing MMTel is rendered, the iFCs are back to the base set.
	s.MMTel.Enabled = false
	got = renderMap(t, s)
	for p, f := range got {
		if f.Component == TASComponent || f.Component == MMTelComponent {
			t.Errorf("%s rendered with MMTel off", p)
		}
	}
	if strings.Contains(got["/opt/pyhss/default_ifc.xml"].Content, "sip:tas.") {
		t.Error("TAS iFCs with MMTel off")
	}
	if slices.Contains(managedUnits(s), "") || !slices.Contains(managedUnits(s), TASUnit) {
		t.Error("managed units must still list MMTel's (to stop them)")
	}
}

func TestMMTelValidate(t *testing.T) {
	s := mmtelSite()
	s.MMTel.IP = "192.0.2.10"
	s.MMTel.Ut.Port = s.PCSCF.Port
	s.MMTel.Ut.Auth = []string{"subnet", "gba"}
	s.MMTel.Services.DNDCode = 404
	s.MMTel.Conference.Enabled = true
	s.MMTel.Conference.EventsPort = s.MMTel.Conference.Port
	s.MMTel.Conference.RTPMax = s.MMTel.Conference.RTPMin + 9
	s.MMTel.FeatureCodes.Enabled = true
	s.MMTel.FeatureCodes.DNDOn = "*7"
	s.MMTel.FeatureCodes.CFBOn = "*99"
	s.MMTel.FeatureCodes.Answer = 200
	s.SCSCF.ASIP = "127.0.0.9"
	err := s.Validate()
	if err == nil {
		t.Fatal("accepted")
	}
	joined := err.Error()
	for _, want := range []string{"TAS address", "P-CSCF's port", `unknown Ut authentication method "gba"`, "trusted subnet",
		"Do Not Disturb", "events port must differ", "too few for conferences of 6", "replaces the external one",
		"cfu_off (*73) and dnd_on (*7): one code starts the other", "feature code *99 clashes with the PSTN gateway's short code *999",
		"answer after a feature code"} {
		if !strings.Contains(joined, want) {
			t.Errorf("no error about %q in:\n%s", want, joined)
		}
	}
}

func TestMMTelBindings(t *testing.T) {
	s := mmtelSite()
	var ut *BindingSlot
	for _, b := range Bindings(s) {
		if b.ID == "ut" {
			ut = &b
		}
	}
	if ut == nil || !ut.Inherited || ut.Address != "192.0.2.10" || ut.Ports != "80,443" {
		t.Fatalf("ut slot: %+v", ut)
	}
	ip, port := "192.0.2.20", 8080
	ns, err := ApplyBindings(s, []BindingChange{{ID: "ut", Address: &ip, Port: &port}})
	if err != nil {
		t.Fatal(err)
	}
	if ns.MMTel.Ut.IP != ip || ns.MMTel.Ut.Port != port {
		t.Errorf("ut change not applied: %+v", ns.MMTel.Ut)
	}
	back := "192.0.2.10"
	ns, _ = ApplyBindings(ns, []BindingChange{{ID: "ut", Address: &back}})
	if ns.MMTel.Ut.IP != "" {
		t.Errorf("the P-CSCF address should mean inherit, got %q", ns.MMTel.Ut.IP)
	}
}

// The Ut condition options default to off and UTC, and then leave
// mmtel.yaml as it was (the golden render tests); set, the daemon gets them.
func TestMMTelUnsupportedConditionOptions(t *testing.T) {
	s := mmtelSite()
	if sv := s.MMTel.Services; sv.TimeZone != "UTC" || sv.UnknownBarringMatch || s.MMTel.Ut.StoreUnsupported {
		t.Fatalf("defaults: %+v %v", sv, s.MMTel.Ut.StoreUnsupported)
	}
	y := renderMap(t, s)[mmtelConfig].Content
	for _, k := range []string{"time_zone", "unknown_barring_match", "store_unsupported"} {
		if strings.Contains(y, k) {
			t.Errorf("the default render has %s", k)
		}
	}
	s.MMTel.Services.TimeZone = "Europe/Berlin"
	s.MMTel.Services.UnknownBarringMatch = true
	s.MMTel.Ut.StoreUnsupported = true
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	y = renderMap(t, s)[mmtelConfig].Content
	cfg, err := daemon.Parse([]byte(placeholderRe.ReplaceAllString(y, "x")))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Engine.TimeZone != "Europe/Berlin" || !cfg.Engine.UnknownBarringMatch || !cfg.Ut.StoreUnsupported {
		t.Errorf("daemon config: %+v %+v", cfg.Engine, cfg.Ut)
	}
	if !MMTelSettings(s).StoreUnsupported {
		t.Error("the GUI's rules do not follow the site option")
	}
	s.MMTel.Services.TimeZone = "Mars/Olympus"
	found := false
	for _, p := range s.Problems() {
		found = found || strings.Contains(p, "time zone")
	}
	if !found {
		t.Error("a bad time zone is not a problem")
	}
}
