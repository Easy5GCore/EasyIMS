package ims

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/daemon"
)

func voicemailSite() Site {
	s := mmtelSite()
	s.MMTel.Voicemail.Enabled = true
	s.Normalize()
	return s
}

func TestVoicemailDefaults(t *testing.T) {
	d := DefaultMMTel().Voicemail
	if d.Enabled || d.Pilot != "1234" || !d.MWISIP || !d.MWISMS || !d.OwnNumber || !d.DeclineIsBusy || d.RTPMin != 36000 {
		t.Fatalf("%+v", d)
	}
	// A site from before voicemail gets the defaults, off.
	s := mmtelSite()
	s.MMTel.Voicemail = Voicemail{}
	s.Normalize()
	if v := s.MMTel.Voicemail; v.Enabled || v.Pilot != "1234" || v.Port != 5060 || !v.MWISIP || !v.MWISMS || v.MinMessageSecs != 2 || v.RetentionDays != 30 {
		t.Fatalf("%+v", s.MMTel.Voicemail)
	}
	// Saved without a voicemail section (JSON from before voicemail): the
	// defaults; with one, its switches as saved.
	var m MMTel
	if err := json.Unmarshal([]byte(`{"enabled":true}`), &m); err != nil {
		t.Fatal(err)
	}
	m.Voicemail.normalize()
	if !m.Voicemail.MWISIP || !m.Voicemail.Envelope {
		t.Errorf("old site: %+v", m.Voicemail)
	}
	m = MMTel{}
	if err := json.Unmarshal([]byte(`{"voicemail":{"enabled":true,"mwi_sip":false}}`), &m); err != nil {
		t.Fatal(err)
	}
	m.Voicemail.normalize()
	if !m.Voicemail.Enabled || m.Voicemail.MWISIP || m.Voicemail.Pilot != "1234" {
		t.Errorf("saved section: %+v", m.Voicemail)
	}
}

func TestVoicemailRender(t *testing.T) {
	s := voicemailSite()
	if err := s.Validate(); err != nil {
		t.Fatalf("valid site refused: %v", err)
	}
	v := s.MMTel.Voicemail
	got := renderMap(t, s)
	for _, want := range []string{"asterisk.conf", "modules.conf", "pjsip.conf", "extensions.conf", "voicemail.conf", "extconfig.conf", "easyims-hook.conf", "rtp.conf", "logger.conf"} {
		f, ok := got[voicemailDir+want]
		if !ok {
			t.Errorf("%s not rendered", want)
			continue
		}
		if f.Mode != 0o640 || f.Group != "asterisk" || f.Component != VoicemailComponent {
			t.Errorf("%s: mode %o group %s component %s", want, f.Mode, f.Group, f.Component)
		}
	}
	unit := got["/etc/systemd/system/"+VoicemailUnit]
	if !unit.Unit || !strings.Contains(unit.Content, "-C /etc/asterisk-voicemail/asterisk.conf") || !strings.Contains(unit.Content, "StateDirectory=asterisk-voicemail") {
		t.Errorf("unit:\n%s", unit.Content)
	}
	for path, wants := range map[string][]string{
		"asterisk.conf":     {"astetcdir => /etc/asterisk-voicemail", "astspooldir => /var/lib/asterisk-voicemail/spool"},
		"modules.conf":      {"autoload=no", "load => app_voicemail.so", "load => res_config_curl.so", "load => func_shell.so", "load => res_smdi.so", "load => codec_amr.so"},
		"pjsip.conf":        {"bind=" + v.IP + ":" + strconv.Itoa(v.Port), "match=" + s.MMTel.IP, "context=voicemail", "allow_transfer=no"},
		"extensions.conf":   {"exten => vm,1,", "VoiceMail(${BOX}@easyims,${WHY})", "VoiceMailMain(${BOX}@easyims,s)", "pin-check ${LBOX} ${LPIN}"},
		"voicemail.conf":    {"format=wav16", "maxmsg=100", "maxsecs=180", "externnotify=/usr/bin/easyims-mmtel -vm-hook /etc/asterisk-voicemail/easyims-hook.conf notify", "externpass=", "externpasscheck="},
		"extconfig.conf":    {"voicemail => curl,http://127.0.0.1:" + strconv.Itoa(s.MMTel.ControlPort) + "/v1/vm/rt"},
		"easyims-hook.conf": {"url=http://127.0.0.1:" + strconv.Itoa(s.MMTel.ControlPort), "token=«secret:" + VoicemailHookSecret() + "»"},
		"rtp.conf":          {"rtpstart=36000", "rtpend=36999"},
	} {
		c := got[voicemailDir+path].Content
		for _, w := range wants {
			if !strings.Contains(c, w) {
				t.Errorf("%s lacks %q:\n%s", path, w, c)
			}
		}
	}
	// No passwords in voicemail.conf: mailboxes come from easyims-mmtel.
	if strings.Contains(got[voicemailDir+"voicemail.conf"].Content, "=>") {
		t.Error("voicemail.conf lists mailboxes")
	}

	y := got[mmtelConfig].Content
	cfg, err := daemon.Parse([]byte(placeholderRe.ReplaceAllString(y, "x1234567890abcdefgh")))
	if err != nil {
		t.Fatalf("mmtel.yaml: %v", err)
	}
	vc := cfg.Voicemail
	if !vc.Enabled || vc.Host != "vm."+s.Domain || vc.Pilot != "1234" || !vc.OwnNumber || vc.Context != "easyims" ||
		!vc.MWI.SIP || vc.MWI.Listen != v.IP+":"+strconv.Itoa(v.MWIPort) || vc.MWI.Account != "sip:1234@"+s.Domain {
		t.Errorf("daemon voicemail config: %+v", vc)
	}
	if ec := cfg.EngineConfig(); !ec.Voicemail.Enabled || ec.Voicemail.Host != "vm."+s.Domain || ec.Voicemail.Pilot != "1234" {
		t.Errorf("engine voicemail: %+v", ec.Voicemail)
	}
	if !strings.Contains(y, "«secret:"+MMTelHookSecret()+"»") || secretCopies()[MMTelHookSecret()] != VoicemailHookSecret() {
		t.Error("the hook token is not the voicemail instance's under mmtel.yaml's placeholder")
	}
	// The SMS indication needs the built-in SMSC.
	if vc.MWI.SMS != s.SMSC.Builtin() {
		t.Errorf("SMS indication %v with the SMSC built in %v", vc.MWI.SMS, s.SMSC.Builtin())
	}

	tas := got["/etc/kamailio_tas/tas.cfg"].Content
	for _, want := range []string{"#!define WITH_VOICEMAIL", `#!define VM_DOMAIN "vm.` + s.Domain + `"`,
		`#!define VM_URI "sip:vm@` + v.IP + ":" + strconv.Itoa(v.Port) + `"`, "#!define WITH_VM_DECLINE_BUSY", "#!define WITH_MWI",
		`#!define MWI_EVENTS "sip:` + v.IP + ":" + strconv.Itoa(v.MWIPort) + `"`, "#!define WITH_LOCAL_UA"} {
		if !strings.Contains(tas, want) {
			t.Errorf("tas.cfg lacks %q:\n%s", want, tas)
		}
	}
	main := got["/etc/kamailio_tas/kamailio_tas.cfg"].Content
	for _, want := range []string{"route[VOICEMAIL]", "$du = MWI_EVENTS;", `remove_hf_re("^X-EasyIMS-VM")`} {
		if !strings.Contains(main, want) {
			t.Errorf("kamailio_tas.cfg lacks %q", want)
		}
	}
	ifc := got["/opt/pyhss/default_ifc.xml"].Content
	if !strings.Contains(ifc, "<Priority>47</Priority>") || !strings.Contains(ifc, "<Content>message-summary</Content>") {
		t.Errorf("no MWI iFC:\n%s", ifc)
	}
	// vm.<domain> is not in DNS.
	if strings.Contains(got[zonePath(s.Domain)].Content, "vm."+s.Domain) || strings.Contains(got[zonePath(s.Domain)].Content, "\nvm ") {
		t.Error("the voicemail domain is in DNS")
	}
	if i, j := slices.Index(startOrder(s), MMTelUnit), slices.Index(startOrder(s), VoicemailUnit); j < 0 || j < i {
		t.Errorf("start order %v", startOrder(s))
	}
	slots := map[string]BindingSlot{}
	for _, b := range Bindings(s) {
		slots[b.ID] = b
	}
	if b := slots["vm.mwi"]; b.Address != v.IP || b.Ports != strconv.Itoa(v.MWIPort) {
		t.Errorf("vm.mwi slot %+v", b)
	}

	// SIP MWI off: no iFC, no MWI route.
	s.MMTel.Voicemail.MWISIP = false
	got = renderMap(t, s)
	if strings.Contains(got["/opt/pyhss/default_ifc.xml"].Content, "message-summary") || strings.Contains(got["/etc/kamailio_tas/tas.cfg"].Content, "\n#!define WITH_MWI") {
		t.Error("MWI iFC or route with SIP MWI off")
	}

	// Off: nothing rendered, the unit stopped but managed.
	s.MMTel.Voicemail.Enabled = false
	got = renderMap(t, s)
	for p, f := range got {
		if f.Component == VoicemailComponent {
			t.Errorf("%s rendered with voicemail off", p)
		}
	}
	if strings.Contains(got["/etc/kamailio_tas/tas.cfg"].Content, "\n#!define WITH_VOICEMAIL") {
		t.Error("TAS voicemail with voicemail off")
	}
	if slices.Contains(startOrder(s), VoicemailUnit) || !slices.Contains(managedUnits(s), VoicemailUnit) {
		t.Error("voicemail unit started, or not managed, with voicemail off")
	}
}

func TestVoicemailValidate(t *testing.T) {
	for name, tc := range map[string]struct {
		mod  func(*Site)
		want string
	}{
		"pilot letters":     {func(s *Site) { s.MMTel.Voicemail.Pilot = "vm" }, "voicemail number"},
		"pilot emergency":   {func(s *Site) { s.MMTel.Voicemail.Pilot = "9110" }, "emergency number"},
		"pilot feature":     {func(s *Site) { s.MMTel.FeatureCodes.Enabled = true; s.MMTel.Voicemail.Pilot = "*72" }, "feature code"},
		"rtp overlap media": {func(s *Site) { s.MMTel.Voicemail.RTPMin, s.MMTel.Voicemail.RTPMax = 29000, 29999 }, "media ports"},
		"rtp overlap focus": {func(s *Site) {
			s.MMTel.Conference.Enabled = true
			s.MMTel.Voicemail.RTPMin, s.MMTel.Voicemail.RTPMax = 31500, 32500
		}, "conference focus"},
		"not loopback":    {func(s *Site) { s.MMTel.Voicemail.IP = "192.0.2.1" }, "loopback"},
		"same ports":      {func(s *Site) { s.MMTel.Voicemail.MWIPort = s.MMTel.Voicemail.Port }, "MWI port"},
		"shares tas":      {func(s *Site) { s.MMTel.Voicemail.IP = s.MMTel.IP }, "share"},
		"pin too short":   {func(s *Site) { s.MMTel.Voicemail.PINMin = 3 }, "PIN"},
		"retention":       {func(s *Site) { s.MMTel.Voicemail.RetentionDays = -1 }, "retention"},
		"too many msgs":   {func(s *Site) { s.MMTel.Voicemail.MaxMessages = 10000 }, "messages"},
		"messages length": {func(s *Site) { s.MMTel.Voicemail.MaxMessageSecs = 5 }, "longest"},
	} {
		s := voicemailSite()
		tc.mod(&s)
		err := s.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A star code is allowed.
	s := voicemailSite()
	s.MMTel.Voicemail.Pilot = "*86"
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if a := voicemailDaemon(s).MWI.Account; a != "sip:%2A86@"+s.Domain {
		t.Errorf("account %q", a)
	}
}
