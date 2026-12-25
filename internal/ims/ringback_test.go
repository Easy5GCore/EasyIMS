package ims

import (
	"regexp"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func TestRingbackDefaultsToTheNetwork(t *testing.T) {
	s := testSite()
	s.Normalize()
	if s.PSTN.Ringback != RingbackNetwork || s.PSTN.ToneZone != "us" {
		t.Fatalf("default ringback %q zone %q", s.PSTN.Ringback, s.PSTN.ToneZone)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestRingbackValidation(t *testing.T) {
	cases := []struct {
		name    string
		mut     func(*Site)
		wantErr string
	}{
		{"network, us", func(s *Site) {}, ""},
		{"network, uk", func(s *Site) { s.PSTN.ToneZone = "uk" }, ""},
		{"network, zone without a tone set", func(s *Site) { s.PSTN.ToneZone = "ca" }, `no tone for zone "ca"`},
		// The zone is checked with the gateway off too: the ringback is not the gateway's.
		{"network, gateway off, bad zone", func(s *Site) { s.PSTN.Enabled = false; s.PSTN.ToneZone = "ca" }, `no tone for zone "ca"`},
		{"phone's own tone, any zone", func(s *Site) { s.PSTN.Ringback = RingbackPhone; s.PSTN.ToneZone = "ca" }, ""},
		{"chosen tone, any zone", func(s *Site) { s.PSTN.ToneZone = "ca"; s.PSTN.RingbackTone = "au" }, ""},
		{"chosen tone, zone differs", func(s *Site) { s.PSTN.RingbackTone = "eu" }, ""},
		{"chosen tone unknown", func(s *Site) { s.PSTN.RingbackTone = "xx" }, `ringback tone "xx" must be one of`},
		{"chosen tone is a profile, not a zone", func(s *Site) { s.PSTN.RingbackTone = "de" }, `ringback tone "de" must be one of`},
		{"unknown mode", func(s *Site) { s.PSTN.Ringback = "both" }, `ringback "both" must be`},
	}
	for _, c := range cases {
		s := testSite()
		s.Normalize()
		c.mut(&s)
		err := s.Validate()
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%s: got %v, want %q", c.name, err, c.wantErr)
		}
	}
}

// ifBalance checks the preprocessor lines of a Kamailio script pair up.
func ifBalance(t *testing.T, name, cfg string) {
	t.Helper()
	depth := 0
	for i, l := range strings.Split(cfg, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "#!ifdef"), strings.HasPrefix(l, "#!ifndef"), strings.HasPrefix(l, "#!if "):
			depth++
		case strings.HasPrefix(l, "#!endif"):
			depth--
		}
		if depth < 0 {
			t.Fatalf("%s line %d: #!endif without #!if", name, i+1)
		}
	}
	if depth != 0 {
		t.Fatalf("%s: %d #!if without #!endif", name, depth)
	}
}

func TestRingbackScriptSwitches(t *testing.T) {
	rb := regexp.MustCompile(`(?m)^#!define RINGBACK_NETWORK$`)
	for _, c := range []struct {
		name         string
		site         func() Site
		ringback     bool
		playMedia    bool
		wantFileLine string
	}{
		{"default: network ringback, no charging", testSite, true, true, `#!define RINGBACK_FILE "` + agentapi.RingbackFile + `"`},
		{"phone's own tone, no charging", func() Site { s := testSite(); s.PSTN.Ringback = RingbackPhone; return s }, false, false, ""},
		// rtpengine is needed by the out-of-credit warning as well.
		{"phone's own tone, charging warning", func() Site { s := ocsSite(); s.PSTN.Ringback = RingbackPhone; return s }, false, true, ""},
		{"network ringback and the charging warning", ocsSite, true, true, ""},
	} {
		cfg := renderMap(t, c.site())[scscfCfg].Content
		if got := rb.MatchString(cfg); got != c.ringback {
			t.Errorf("%s: RINGBACK_NETWORK defined = %v", c.name, got)
		}
		if c.ringback {
			mustNotContain(t, c.name, cfg, "##!define RINGBACK_NETWORK")
		} else {
			mustContain(t, c.name, cfg, "##!define RINGBACK_NETWORK\n")
		}
		if got := strings.Contains(cfg, "\n#!define WITH_PLAY_MEDIA\n"); got != c.playMedia {
			t.Errorf("%s: WITH_PLAY_MEDIA defined = %v", c.name, got)
		}
		if c.wantFileLine != "" {
			mustContain(t, c.name, cfg, c.wantFileLine)
		}
		mustContain(t, c.name, cfg, `#!define RTPENGINE_SOCK "udp:ims-agw.`)
		ifBalance(t, c.name, cfg)
		ifBalance(t, c.name+" (main script)", mainScript(t))
	}
}

func mainScript(t *testing.T) string {
	t.Helper()
	b, err := templates.ReadFile("templates/kamailio_scscf/kamailio_scscf.cfg.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestRingbackScriptLogic pins the S-CSCF script's handling of the called
// phone's replies: what starts and stops the ringback, and that nothing
// else tells a phone to expect network audio.
func TestRingbackScriptLogic(t *testing.T) {
	cfg := mainScript(t)
	i := strings.Index(cfg, "route[RINGBACK_REPLY]")
	j := strings.Index(cfg, "route[RINGBACK_STOP]")
	if i < 0 || j < i {
		t.Fatal("route[RINGBACK_REPLY] and route[RINGBACK_STOP] are missing")
	}
	rr := cfg[i:j]
	mustContain(t, "route[RINGBACK_REPLY]", rr,
		// Only INVITEs that went to a subscriber (set in route[FINAL_ORIG]).
		`$rm != "INVITE" || $avp(s:eims_rb) != 1`,
		// A final reply, whatever it is (answer, refusal, a CANCEL's 487), ends it.
		`$rs >= 200`,
		// The early media session comes from a reply with SDP: the 180 alone does not make one.
		`has_body("application/sdp")`, `$avp(s:eims_rb_early) = 1`,
		`$rs != 180 || $avp(s:eims_rb_early) != 1`,
		// Voicemail brings its own early media.
		`== VM_IP`,
		// The caller is the From tag; the file is the zone's tone.
		`"call-id=" + $ci + " from-tag=" + $ft + " file=" + RINGBACK_FILE`,
		`play_media("$var(f)")`,
		`append_hf("P-Early-Media: sendonly\r\n")`)
	// The header is added only after rtpengine accepted the media, and
	// only by this route and the PSTN gateway's reply route.
	if strings.Index(rr, `play_media(`) > strings.Index(rr, `append_hf("P-Early-Media`) {
		t.Error("P-Early-Media is added before play_media succeeded: a phone told to expect network audio that never comes rings silently")
	}
	mustContain(t, "route[RINGBACK_STOP]", cfg[j:j+400], `stop_media("$var(f)")`)
	if n := strings.Count(cfg, `append_hf("P-Early-Media`); n != 2 {
		t.Errorf("%d places add P-Early-Media; want the gateway's reply route and the ringback", n)
	}
	// The stop runs on a final reply and when a reply with SDP replaces the tone.
	if n := strings.Count(rr, "route(RINGBACK_STOP)"); n != 2 {
		t.Errorf("%d stops in route[RINGBACK_REPLY]; want 2", n)
	}
	// orig_reply (the caller side of an on-net call) must not give a callee's
	// 183 a P-Early-Media of its own.
	o := cfg[strings.Index(cfg, "onreply_route[orig_reply]"):]
	o = o[:strings.Index(o, "\n}\n")]
	mustNotContain(t, "onreply_route[orig_reply]", o, "append_hf")
	mustContain(t, "onreply_route[orig_reply]", o, "route(RINGBACK_REPLY)")
	// Only a call that reaches the I-CSCF is marked, after the PSTN handling.
	f := cfg[strings.Index(cfg, "route[FINAL_ORIG]"):]
	f = f[:strings.Index(f, "\n}\n")]
	if a, b := strings.Index(f, "route(PSTN_handling)"), strings.Index(f, "$avp(s:eims_rb) = 1"); a < 0 || b < a {
		t.Error("the ringback mark must come after route(PSTN_handling), which sends PSTN-bound calls elsewhere")
	}
}

func TestRingbackToneZone(t *testing.T) {
	p := PSTN{ToneZone: "uk"}
	if p.RingbackZone() != "uk" {
		t.Fatalf("no choice: %q, want the tone zone's", p.RingbackZone())
	}
	p.RingbackTone = "eu"
	if p.RingbackZone() != "de" {
		t.Fatalf("eu plays zone %q", p.RingbackZone())
	}
}

// A new ringback tone is only a new WAV that rtpengine reads when it plays
// it: no rendered file changes, so no service restarts or reloads.
func TestRingbackToneChangeRestartsNothing(t *testing.T) {
	a := planSite()
	b := planSite()
	b.PSTN.RingbackTone = "au"
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
	fa, err := Render(a)
	if err != nil {
		t.Fatal(err)
	}
	fb, err := Render(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(fa) != len(fb) {
		t.Fatalf("%d files with the default tone, %d with another", len(fa), len(fb))
	}
	for i := range fa {
		if fa[i].Path != fb[i].Path || fa[i].Content != fb[i].Content {
			t.Errorf("%s differs with the ringback tone: the tone must not reach any file", fa[i].Path)
		}
	}
	// Nothing changed on disk, so the plan has no restart or reload.
	for u, act := range planFor(t, b) {
		if act.Action != actNone {
			t.Errorf("%s: %s (%s), want none", u, act.Action, act.Reason)
		}
	}
}
