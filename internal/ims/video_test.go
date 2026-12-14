package ims

import (
	"strings"
	"testing"
)

func TestVideoRenders(t *testing.T) {
	cfg := func(s Site) string {
		files, err := Render(s)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if f.Path == "/etc/kamailio_pcscf/pcscf.cfg" {
				return f.Content
			}
		}
		t.Fatal("no pcscf.cfg")
		return ""
	}
	tas := func(s Site) string {
		m := mmtelSite()
		m.Video = s.Video
		if f, ok := renderMap(t, m)["/etc/kamailio_tas/tas.cfg"]; ok {
			return f.Content
		}
		t.Fatal("no tas.cfg")
		return ""
	}
	s := testSite()
	c, tc := cfg(s), tas(s)
	if !strings.Contains(tc, "##!define VIDEO_BLOCK") || !strings.Contains(c, "##!define VIDEO_MAX_KBPS 0") {
		t.Fatalf("default site must pass video untouched:\n%s", c)
	}
	s.Video = Video{Block: true, MaxKbps: 512}
	c, tc = cfg(s), tas(s)
	if !strings.Contains(tc, "\n#!define VIDEO_BLOCK\n") || !strings.Contains(c, "\n#!define VIDEO_MAX_KBPS 512\n") {
		t.Fatalf("block and cap not rendered:\n%s\n%s", tc, c)
	}
}

func TestVideoValidate(t *testing.T) {
	for _, kbps := range []int{0, 64, 384, 20000} {
		if errs := (Video{MaxKbps: kbps}).validate(); len(errs) != 0 {
			t.Errorf("%d kbit/s: %v", kbps, errs)
		}
	}
	for _, kbps := range []int{1, 63, 20001} {
		if errs := (Video{MaxKbps: kbps}).validate(); len(errs) != 1 {
			t.Errorf("%d kbit/s should be refused", kbps)
		}
	}
	s := testSite()
	s.Video.MaxKbps = 5
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), VideoProblem) {
		t.Fatalf("site validate: %v", err)
	}
}

// The PSTN gateway and the conference focus are audio only (ADR-0038):
// with no video codec allowed, Asterisk answers an audio+video offer with
// the video stream refused (port 0) and audio goes on.
func TestAsteriskInstancesAreAudioOnly(t *testing.T) {
	check := func(name, content string) {
		t.Helper()
		allows := 0
		for _, l := range strings.Split(content, "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
			if !ok || (k != "allow" && k != "endpoint/allow") {
				continue
			}
			allows++
			for _, c := range strings.Split(v, ",") {
				switch strings.TrimSpace(c) {
				case "h261", "h263", "h263p", "h264", "vp8", "vp9", "h265", "all", "video":
					t.Errorf("%s allows the video codec %q", name, c)
				}
			}
		}
		if allows == 0 {
			t.Errorf("%s has no allow lines", name)
		}
	}
	files := renderMap(t, pstnSite())
	check("the PSTN gateway", files["/etc/asterisk/pjsip.conf"].Content)
	check("the carriers", files["/etc/asterisk/pjsip_wizard.conf"].Content)
	cf := renderMap(t, conferenceSite())
	check("the conference focus", cf[conferenceDir+"pjsip.conf"].Content)
}
