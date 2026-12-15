package ims

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestN5RegistrationSessionDefault(t *testing.T) {
	if !Defaults().N5.RegistrationSession {
		t.Fatal("the N5 registration session is off by default")
	}
	for name, c := range map[string]struct {
		raw  string
		want bool
	}{
		"saved before the setting": {`{"site":{"n5":{"enabled":true,"scp_ip":"192.0.2.40"}}}`, true},
		"saved before N5":          {`{"site":{}}`, true},
		"switched off":             {`{"site":{"n5":{"enabled":true,"registration_session":false}}}`, false},
		"switched on":              {`{"site":{"n5":{"enabled":true,"registration_session":true}}}`, true},
	} {
		var st State
		if err := json.Unmarshal([]byte(c.raw), &st); err != nil {
			t.Fatal(err)
		}
		backfillSite(&st.Site, []byte(c.raw))
		if st.Site.N5.RegistrationSession != c.want {
			t.Errorf("%s: registration session %v, want %v", name, st.Site.N5.RegistrationSession, c.want)
		}
	}
}

// Kamailio creates an empty route for a name that is called but never
// defined, and kamailio -c does not complain: every route the P-CSCF calls
// (or an rtimer runs) must be defined.
func TestPCSCFRoutesDefined(t *testing.T) {
	s := Defaults()
	s.PCSCF.IP, s.Rx.PeerIP = "203.0.113.20", "192.0.2.30"
	s.N5.Enabled, s.N5.SCPIP = true, "192.0.2.40"
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	defRe := regexp.MustCompile(`(?m)^\s*route\[(\w+)\]`)
	callRe := regexp.MustCompile(`\broute\((\w+)\)|route=(\w+)"`)
	defs, calls := map[string]bool{}, map[string]string{}
	for _, f := range files {
		if !strings.Contains(f.Path, "/kamailio_pcscf/") {
			continue
		}
		for _, l := range strings.Split(f.Content, "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "#") && !strings.HasPrefix(strings.TrimSpace(l), "#!") {
				continue // a comment
			}
			for _, m := range defRe.FindAllStringSubmatch(l, -1) {
				defs[m[1]] = true
			}
			for _, m := range callRe.FindAllStringSubmatch(l, -1) {
				calls[m[1]+m[2]] = f.Path
			}
		}
	}
	for _, want := range []string{"N5_REG_SIGNALLING", "N5_REG_NOTIFY", "N5_REG_NOTIFY_HOSTS", "N5_DELETE", "N5_REAPER",
		"N5_SBI_HEADERS", "N5_FIND_SESSION", "N5_SESSION_GONE", "N5_END_CALL", "N5_EVENT", "N5_TRACE_REQ", "N5_TRACE_RSP", "N5_TRACE_FROM"} {
		if _, ok := calls[want]; !ok {
			t.Errorf("route %s is never called", want)
		}
	}
	for name, path := range calls {
		if !defs[name] {
			t.Errorf("%s calls route %s, which is not defined", path, name)
		}
	}
}

// The P-CSCF's n5_reg and ue_acc htables are saved to tables of their own,
// which the database provisioning creates.
func TestPCSCFDatabaseHasN5RegTable(t *testing.T) {
	for _, d := range databases(Defaults()) {
		if d.req.Database == "pcscf" {
			if !slices.Contains(d.req.Fixups, "pcscf_n5_reg_table") || !slices.Contains(d.req.Fixups, "pcscf_ue_acc_table") {
				t.Errorf("pcscf fixups %v", d.req.Fixups)
			}
			return
		}
	}
	t.Fatal("no pcscf database")
}

// The P-CSCF subscribes to the reg event (TS 24.229 5.2.3), so the S-CSCF's
// NOTIFYs reach route[NOTIFY] and the network's de-registrations end the
// UEs' N5 registration sessions.
func TestPCSCFSubscribesToRegEvent(t *testing.T) {
	files, err := Render(testSite())
	if err != nil {
		t.Fatal(err)
	}
	var cfg, main string
	for _, f := range files {
		switch f.Path {
		case "/etc/kamailio_pcscf/pcscf.cfg":
			cfg = f.Content
		case "/etc/kamailio_pcscf/kamailio_pcscf.cfg":
			main = f.Content
		}
	}
	if !regexp.MustCompile(`(?m)^#!define WITH_REGINFO$`).MatchString(cfg) {
		t.Error("pcscf.cfg does not define WITH_REGINFO")
	}
	for _, want := range []string{
		`modparam("ims_registrar_pcscf", "subscribe_to_reginfo", 1)`,
		`modparam("ims_registrar_pcscf", "publish_reginfo", 0)`,
		`modparam("ims_registrar_pcscf", "pcscf_uri", "sip:HOSTNAME")`,
		`append_hf("Path: <sip:term@HOSTNAME;lr>\r\n");`,
	} {
		if !strings.Contains(main, want) && !strings.Contains(cfgRoutes(files), want) {
			t.Errorf("missing %s", want)
		}
	}
}

func cfgRoutes(files []File) string {
	var b strings.Builder
	for _, f := range files {
		if strings.HasPrefix(f.Path, "/etc/kamailio_pcscf/route/") {
			b.WriteString(f.Content)
		}
	}
	return b.String()
}

// The reg-event NOTIFY body is read tag by tag: a regex replacement that
// returned the body before a contact overflowed Kamailio 6.0.5's
// replacement buffer once the body held three public identities.
func TestRegNotifyScanAvoidsLargeReplacements(t *testing.T) {
	b, err := templates.ReadFile("templates/kamailio_pcscf/route/register.cfg")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "route[N5_REG_NOTIFY_HOSTS] {")
	if i < 0 {
		t.Fatal("no route N5_REG_NOTIFY_HOSTS")
	}
	r := s[i:]
	r = r[:strings.Index(r, "\n}\n")]
	if !strings.Contains(r, "{s.select,$var(n5x_j),<}") || strings.Contains(r, `\1#`) {
		t.Errorf("N5_REG_NOTIFY_HOSTS must split the body at < and not capture its prefix")
	}
}

// ims_dialog's $dlg(h_entry) is compiled out and returns the reference
// count, so dlg2.end_dlg found no dialog (seen live). N5_END_CALL hashes the
// Call-ID over the table size set for ims_dialog instead.
func TestN5EndCallComputesDialogEntry(t *testing.T) {
	b, err := templates.ReadFile("templates/kamailio_pcscf/kamailio_pcscf.cfg")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `modparam("ims_dialog", "hash_size", DLG_HASH_SIZE)`) {
		t.Errorf("ims_dialog hash_size must be set from DLG_HASH_SIZE")
	}
	i := strings.Index(s, "route[N5_END_CALL] {")
	if i < 0 {
		t.Fatal("no route N5_END_CALL")
	}
	r := s[i:]
	r = r[:strings.Index(r, "\n}\n")]
	if strings.Contains(r, "$dlg(h_entry)") {
		t.Errorf("N5_END_CALL must not use $dlg(h_entry)")
	}
	if !strings.Contains(r, "$var(n5e_size) = DLG_HASH_SIZE;") || !strings.Contains(r, "{s.corehash,$var(n5e_size)}") {
		t.Errorf("N5_END_CALL must hash the Call-ID over DLG_HASH_SIZE")
	}
}

// ims_registrar_scscf answers a reg SUBSCRIBE with the IMPU as Contact; the
// P-CSCF's own subscription gets the S-CSCF as route set so its in-dialog
// SUBSCRIBEs do not go through the I-CSCF (which loops on them once the
// IMPU is de-registered).
func TestSCSCFRouteSetForRegSubscription(t *testing.T) {
	b, err := templates.ReadFile("templates/kamailio_scscf/kamailio_scscf.cfg")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "route[SUBSCRIBE]\n{")
	if i < 0 {
		t.Fatal("no route SUBSCRIBE")
	}
	r := s[i:]
	r = r[:strings.Index(r, "\n}\n")]
	j := strings.Index(r, `if (!is_present_hf("Record-Route")) {`)
	k := strings.Index(r, `append_to_reply("$var(sub_rr)");`)
	if j < 0 || k < j || !strings.Contains(r, `$var(sub_rr) = "Record-Route: <" + URI + ";lr>\r\n";`) {
		t.Errorf("route SUBSCRIBE must add this S-CSCF's Record-Route to the 200 when the request has none")
	}
	if strings.Index(r, "can_subscribe_to_reg") > j {
		t.Errorf("the Record-Route must only be added after can_subscribe_to_reg")
	}
}

// TS 29.214 §5.3.8 (used by N5 fDescs, TS 29.514): "out" is downlink, so its
// source is the far end and its destination the UE; "in" is uplink, from the
// UE. Open5GS keeps a "permit out" rule as the downlink filter and turns a
// "permit in" rule into "permit out" with source and destination swapped.
// Rules the other way round gave the QoS flow packet filters naming the UE's
// own address as the remote end: on 2026-12-13 a real iPhone rejected the
// PDU session modification (5GSM 205) and a Pixel's gNB answered
// semantic-error, so every 5G call lost its voice flow.
func TestN5FlowDescriptionsPointAtTheUE(t *testing.T) {
	s := Defaults()
	s.PCSCF.IP, s.Rx.PeerIP = "203.0.113.20", "192.0.2.30"
	s.N5.Enabled, s.N5.SCPIP = true, "192.0.2.40"
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	cfg := cfgRoutes(files)
	rule := regexp.MustCompile(`"permit (out|in) 17 from ' \+ (\$var\(\w+\)) \+ ' ' \+ \$var\(\w+\) \+ ' to ' \+ (\$var\(\w+\)) \+ `)
	n := 0
	for _, m := range rule.FindAllStringSubmatch(cfg, -1) {
		n++
		dir, from, to := m[1], m[2], m[3]
		if dir == "out" && to != "$var(ue_ip)" {
			t.Errorf("downlink rule goes from %s to %s, want to the UE ($var(ue_ip))", from, to)
		}
		if dir == "in" && from != "$var(ue_ip)" {
			t.Errorf("uplink rule goes from %s to %s, want from the UE ($var(ue_ip))", from, to)
		}
	}
	if n < 16 {
		t.Fatalf("found %d N5 flow rules in the P-CSCF routes, want at least 16 (audio and video, RTP and RTCP, both directions, MO and MT)", n)
	}
	if strings.Contains(cfg, `"permit out 17 from ' + $var(ue_ip)`) {
		t.Error("a downlink rule starts at the UE")
	}
}

// A UE that moves from NR to Wi-Fi or LTE keeps its address, so with Rx on
// the end of its 5G PDU session must not de-register it: its re-REGISTER
// ends the NR-era registration session, and a late PCF notice leaves a UE
// that is now on another access alone (pvedev 2026-12-15: a Pixel's 5G to
// Wi-Fi handover was de-registered 90 s later).
func TestN5RegistrationSessionOnAccessChange(t *testing.T) {
	s := Defaults()
	s.PCSCF.IP, s.Rx.PeerIP = "203.0.113.20", "192.0.2.30"
	s.Rx.Enabled = true
	s.N5.Enabled, s.N5.SCPIP = true, "192.0.2.40"
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, f := range files {
		if strings.Contains(f.Path, "pcscf") {
			all.WriteString(f.Content)
		}
	}
	cfg := all.String()
	block := func(start string) string {
		i := strings.Index(cfg, start)
		if i < 0 {
			t.Fatalf("%s not found", start)
		}
		j := strings.Index(cfg[i+1:], "\nroute[")
		if j < 0 {
			return cfg[i:]
		}
		return cfg[i : i+1+j]
	}
	reg := block("route[N5_REG_SIGNALLING]")
	if !strings.Contains(reg, `$var(n5r_have) == 1 && ($var(ue_acc) == 2 || $var(pani) != "")`) ||
		!strings.Contains(reg, `$var(n5d_why) = "the UE registered again from $var(ue_acc_name)";`) {
		t.Error("a re-REGISTER from Wi-Fi or LTE does not end the NR-era registration session")
	}
	un := block("route[N5_REG_UNREGISTER_UE]")
	keep := strings.Index(un, `$var(ur_have) == 1 && $var(ur_acc) != "1"`)
	drop := strings.Index(un, "pcscf_unregister(")
	if keep < 0 || drop < 0 || keep > drop {
		t.Error("the end of a 5G registration session de-registers a UE that has moved to Wi-Fi or LTE")
	}
}
