package ims

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/daemon"
)

func conferenceSite() Site {
	s := mmtelSite()
	s.MMTel.Conference.Enabled = true
	s.Normalize()
	return s
}

func TestConferenceRender(t *testing.T) {
	s := conferenceSite()
	if err := s.Validate(); err != nil {
		t.Fatalf("valid site refused: %v", err)
	}
	cf := s.MMTel.Conference
	got := renderMap(t, s)

	var focus []string
	for p, f := range got {
		if f.Component == ConferenceComponent {
			focus = append(focus, p)
			if !f.Unit && (f.Mode != 0o640 || f.Group != "asterisk") {
				t.Errorf("%s: mode %o group %s", p, f.Mode, f.Group)
			}
		}
	}
	for _, want := range []string{"asterisk.conf", "modules.conf", "pjsip.conf", "extensions.conf", "rtp.conf", "http.conf", "ari.conf", "logger.conf"} {
		if !slices.Contains(focus, conferenceDir+want) {
			t.Errorf("%s not rendered (have %v)", want, focus)
		}
	}
	unit := got["/etc/systemd/system/"+ConferenceUnit]
	if !unit.Unit || !strings.Contains(unit.Content, "-C /etc/asterisk-conference/asterisk.conf") || !strings.Contains(unit.Content, "User=asterisk") {
		t.Errorf("unit:\n%s", unit.Content)
	}

	for path, wants := range map[string][]string{
		"asterisk.conf": {"astetcdir => /etc/asterisk-conference", "astrundir => /run/asterisk-conference"},
		"modules.conf":  {"autoload=no", "load => codec_amr.so", "load => res_ari_channels.so", "load => bridge_softmix.so", "load => res_pjsip_refer.so", "load => chan_bridge_media.so"},
		"pjsip.conf": {"bind=" + cf.IP + ":" + strconv.Itoa(cf.Port), "allow=amrwb,amr,g722,ulaw,alaw", "outbound_proxy=sip:" + s.MMTel.IP + ":" + strconv.Itoa(s.MMTel.Port) + "\\;lr",
			"match=" + s.MMTel.IP, "from_domain=conf." + s.Domain},
		"extensions.conf": {"Set(PJSIP_TRANSFER_HANDLING()=ari-only)", "Stasis(easyims-conf,${EXTEN},${PJSIP_HEADER(read,X-EasyIMS-Conf)})"},
		"http.conf":       {"bindaddr=127.0.0.1", "bindport=" + strconv.Itoa(cf.ARIPort)},
		"ari.conf":        {"[easyims-mmtel]", "password=«secret:" + ConferenceARISecret() + "»"},
		"rtp.conf":        {"rtpstart=" + strconv.Itoa(cf.RTPMin), "rtpend=" + strconv.Itoa(cf.RTPMax)},
	} {
		c := got[conferenceDir+path].Content
		for _, w := range wants {
			if !strings.Contains(c, w) {
				t.Errorf("%s lacks %q:\n%s", path, w, c)
			}
		}
	}
	if strings.Contains(got[conferenceDir+"ari.conf"].Content, "password_format") {
		t.Error("ari.conf names a password format")
	}

	// easyims-mmtel drives the focus over ARI with the same secret.
	y := got[mmtelConfig].Content
	cfg, err := daemon.Parse([]byte(placeholderRe.ReplaceAllString(y, "x")))
	if err != nil {
		t.Fatalf("mmtel.yaml: %v", err)
	}
	if !cfg.Conference.Enabled || cfg.Conference.ARI != "http://127.0.0.1:"+strconv.Itoa(cf.ARIPort) || cfg.Conference.Events != cf.IP+":"+strconv.Itoa(cf.EventsPort) ||
		cfg.Conference.App != "easyims-conf" || cfg.Conference.Endpoint != "tas" || !cfg.Engine.Conference {
		t.Errorf("daemon conference config: %+v", cfg.Conference)
	}
	// Under mmtel.yaml's own name, a copy of the focus's secret.
	if !strings.Contains(y, "«secret:"+mmtelARISecret()+"»") || secretCopies()[mmtelARISecret()] != ConferenceARISecret() {
		t.Error("the ARI password is not the focus's secret under mmtel.yaml's placeholder")
	}

	tas := got["/etc/kamailio_tas/tas.cfg"].Content
	for _, want := range []string{"#!define WITH_CONFERENCE", `#!define CONF_DOMAIN "conf.` + s.Domain + `"`,
		`#!define CONF_IP "` + cf.IP + `"`, `#!define CONF_EVENTS "sip:` + cf.IP + ":" + strconv.Itoa(cf.EventsPort) + `"`,
		`#!define SCSCF_ORIG "sip:orig@` + s.SCSCF.IP + ":" + strconv.Itoa(s.SCSCF.Port) + `;lr"`} {
		if !strings.Contains(tas, want) {
			t.Errorf("tas.cfg lacks %q:\n%s", want, tas)
		}
	}
	if strings.Contains(tas, "alias=conf.") {
		t.Error("conf.<domain> is an alias of the TAS: in-dialog requests to the focus would not route")
	}
	main := got["/etc/kamailio_tas/kamailio_tas.cfg"].Content
	for _, want := range []string{"route[CONF_DIAL_OUT]", "route[CONF_WITHINDLG]", "route[CONF_OUT_OF_DIALOG]", `loadmodule "htable.so"`} {
		if !strings.Contains(main, want) {
			t.Errorf("kamailio_tas.cfg lacks %q", want)
		}
	}

	ifc := got["/opt/pyhss/default_ifc.xml"].Content
	if !strings.Contains(ifc, `<RequestURI>@conf\.`+strings.ReplaceAll(s.Domain, ".", `\.`)+`</RequestURI>`) ||
		!strings.Contains(ifc, "<Method>SUBSCRIBE</Method>") || !strings.Contains(ifc, "<Method>REFER</Method>") {
		t.Errorf("no conference iFC:\n%s", ifc)
	}

	if i, j := slices.Index(startOrder(s), MMTelUnit), slices.Index(startOrder(s), ConferenceUnit); j < 0 || j < i {
		t.Errorf("start order %v", startOrder(s))
	}
	zone := got[zonePath(s.Domain)].Content
	if !strings.Contains(zone, "_sip._udp.conf") {
		t.Errorf("no SRV for conference URIs in the zone")
	}

	slots := map[string]BindingSlot{}
	for _, b := range Bindings(s) {
		slots[b.ID] = b
	}
	if b := slots["conf.events"]; b.Address != cf.IP || b.Ports != strconv.Itoa(cf.EventsPort) {
		t.Errorf("conf.events slot %+v", b)
	}
	if b := slots["conf.ari"]; b.Address != "127.0.0.1" || b.Ports != strconv.Itoa(cf.ARIPort) {
		t.Errorf("conf.ari slot %+v", b)
	}

	// Off: no focus files, no conference iFC, the unit is still managed
	// (to stop it).
	s.MMTel.Conference.Enabled = false
	got = renderMap(t, s)
	for p, f := range got {
		if f.Component == ConferenceComponent {
			t.Errorf("%s rendered with conferences off", p)
		}
	}
	if strings.Contains(got["/opt/pyhss/default_ifc.xml"].Content, "@conf") {
		t.Error("conference iFC with conferences off")
	}
	if slices.Contains(startOrder(s), ConferenceUnit) || !slices.Contains(managedUnits(s), ConferenceUnit) {
		t.Error("conference unit started, or not managed, with conferences off")
	}
}

func TestConferenceValidate(t *testing.T) {
	s := conferenceSite()
	s.MMTel.Conference.IP, s.MMTel.Conference.Port = s.MMTel.IP, s.MMTel.Port
	s.MMTel.Conference.ARIPort = 80
	s.MMTel.Conference.MaxParticipants = 2
	err := s.Validate()
	if err == nil {
		t.Fatal("accepted")
	}
	for _, want := range []string{"the conference focus and the TAS share", "ARI port 80", "conference size must be 3–32"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no error about %q in:\n%s", want, err)
		}
	}
}

// Spoken confirmations of feature codes run the focus without conferences:
// its announce extension plays what the TAS's X-EasyIMS-Prompt says, the
// TAS knows where it is, easyims-mmtel knows the recordings.
func TestAnnounceRender(t *testing.T) {
	s := mmtelSite()
	s.MMTel.FeatureCodes.Enabled = true
	s.Normalize()
	if !s.MMTel.FeatureCodes.Announce || !s.MMTel.FeatureCodes.ReadBack || s.MMTel.Conference.Enabled {
		t.Fatalf("defaults: %+v", s.MMTel.FeatureCodes)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("valid site refused: %v", err)
	}
	cf := s.MMTel.Conference
	got := renderMap(t, s)
	ext := got[conferenceDir+"extensions.conf"].Content
	for _, want := range []string{"exten => " + announceExten + ",1,Answer()", "Playback(${PJSIP_HEADER(read,X-EasyIMS-Prompt)})", "Hangup(16)"} {
		if !strings.Contains(ext, want) {
			t.Errorf("extensions.conf lacks %q:\n%s", want, ext)
		}
	}
	if m := got[conferenceDir+"modules.conf"].Content; !strings.Contains(m, "load => app_playback.so") || !strings.Contains(m, "load => format_wav.so") {
		t.Errorf("modules.conf:\n%s", m)
	}
	tas := got["/etc/kamailio_tas/tas.cfg"].Content
	for _, want := range []string{"\n#!define WITH_ANNOUNCE", `#!define ANN_URI "sip:` + announceExten + `@` + cf.IP + ":" + strconv.Itoa(cf.Port) + `"`,
		"\n#!define WITH_LOCAL_UA", "##!define WITH_CONFERENCE"} {
		if !strings.Contains(tas, want) {
			t.Errorf("tas.cfg lacks %q:\n%s", want, tas)
		}
	}
	main := got["/etc/kamailio_tas/kamailio_tas.cfg"].Content
	for _, want := range []string{"route[ANNOUNCE]", `append_hf("X-EasyIMS-Prompt: $var(prompt)\r\n")`, `remove_hf("X-EasyIMS-Prompt")`} {
		if !strings.Contains(main, want) {
			t.Errorf("kamailio_tas.cfg lacks %q", want)
		}
	}
	cfg, err := daemon.Parse([]byte(placeholderRe.ReplaceAllString(got[mmtelConfig].Content, "x")))
	if err != nil {
		t.Fatalf("mmtel.yaml: %v", err)
	}
	if a := cfg.Announce; !a.Enabled || !a.ReadBack || a.Prompts["cfu_on"] != "call-fwd-unconditional&activated" ||
		a.Prompts["number"] != "telephone-number" || len(a.Prompts) != 17 || cfg.Conference.Enabled {
		t.Errorf("daemon announce config: %+v / conference %+v", a, cfg.Conference)
	}
	if !slices.Contains(startOrder(s), ConferenceUnit) {
		t.Errorf("the focus does not start: %v", startOrder(s))
	}
	slots := map[string]BindingSlot{}
	for _, b := range Bindings(s) {
		slots[b.ID] = b
	}
	if _, ok := slots["conf"]; !ok {
		t.Error("no slot for the focus")
	}
	if _, ok := slots["conf.events"]; ok {
		t.Error("conference events slot without conferences")
	}
	if strings.Contains(got[zonePath(s.Domain)].Content, "_sip._udp.conf") {
		t.Error("conference SRV without conferences")
	}

	// Off: no focus, nothing for the TAS to send there.
	s.MMTel.FeatureCodes.Announce = false
	got = renderMap(t, s)
	for p, f := range got {
		if f.Component == ConferenceComponent {
			t.Errorf("%s rendered with spoken confirmations and conferences off", p)
		}
	}
	if tas := got["/etc/kamailio_tas/tas.cfg"].Content; !strings.Contains(tas, "##!define WITH_ANNOUNCE") || !strings.Contains(tas, "##!define WITH_LOCAL_UA") {
		t.Errorf("tas.cfg with spoken confirmations off:\n%s", tas)
	}
	cfg, _ = daemon.Parse([]byte(placeholderRe.ReplaceAllString(got[mmtelConfig].Content, "x")))
	if cfg.Announce.Enabled {
		t.Error("easyims-mmtel announces with spoken confirmations off")
	}

	// Recordings are Asterisk sound names: nothing that could break the
	// SIP header or Playback's arguments.
	s.MMTel.FeatureCodes.Announce = true
	s.MMTel.FeatureCodes.Prompts.CFUOn = "call-fwd-unconditional,activated"
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "cfu_on recording") {
		t.Errorf("bad recording accepted: %v", err)
	}
}
