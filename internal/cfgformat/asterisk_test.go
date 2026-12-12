package cfgformat

import (
	"strings"
	"testing"
)

const astSample = `; Asterisk configuration file
;
[directories](!)
astetcdir => /etc/asterisk

[options]
;verbose = 3
;sounds_search_custom_dir = no;  This option, if enabled, will
                ; cause Asterisk to search for sounds files in
                ; AST_DATA_DIR/sounds/custom before searching the
                ; normal directories like AST_DATA_DIR/sounds/<lang>.
;channel_storage_backend = ao2_legacy ; Select the channel storage backend
                ; to use for live operation.
                ;   ao2_legacy:  Original implementation (default)
;
; RTP start and RTP end configure start and end addresses
;
rtpstart=10000
maxload = 0.9	; Stop accepting calls above this load
#include "extra.conf"

;[transport-udp]
;type=transport
;protocol=udp    ;udp,tcp,tls

[ims]
type=endpoint
outbound_proxy=sip:icscf.example.org:4060\;lr ; next hop
[ims]
type=aor
`

func TestAsteriskParse(t *testing.T) {
	got, err := Asterisk{}.Parse(astSample)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Setting{}
	for _, s := range got {
		by[s.Key] = s
	}
	want := map[string]string{
		"ini:directories.astetcdir":            "/etc/asterisk",
		"ini:options.verbose":                  "3",
		"ini:options.sounds_search_custom_dir": "no",
		"ini:options.channel_storage_backend":  "ao2_legacy",
		"ini:options.rtpstart":                 "10000",
		"ini:options.maxload":                  "0.9",
		"ini:ims.type":                         "endpoint",
		"ini:ims.outbound_proxy":               "sip:icscf.example.org:4060;lr",
		"ini:ims.type#1":                       "aor",
	}
	for k, v := range want {
		if by[k].Value != v {
			t.Errorf("%s = %q, want %q", k, by[k].Value, v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d settings, want %d (sample sections must not add settings): %+v", len(got), len(want), got)
	}
	s := by["ini:options.sounds_search_custom_dir"]
	if s.Enabled || s.Line != 8 ||
		s.Comment != "This option, if enabled, will cause Asterisk to search for sounds files in AST_DATA_DIR/sounds/custom before searching the normal directories like AST_DATA_DIR/sounds/<lang>." {
		t.Errorf("sounds_search_custom_dir: %+v", s)
	}
	if c := by["ini:options.rtpstart"].Comment; c != "RTP start and RTP end configure start and end addresses" {
		t.Errorf("rtpstart comment %q", c)
	}
	if c := by["ini:options.maxload"].Comment; c != "Stop accepting calls above this load" {
		t.Errorf("maxload comment %q", c)
	}
	if c := by["ini:options.verbose"].Comment; c != "" {
		t.Errorf("verbose comment %q", c)
	}
}

func TestAsteriskApply(t *testing.T) {
	out, err := Asterisk{}.Apply(astSample, []Change{
		{Key: "ini:options.sounds_search_custom_dir", Value: "yes", Enabled: true},
		{Key: "ini:ims.outbound_proxy", Value: "sip:icscf.example.org:5060;lr", Enabled: true},
		{Key: "ini:options.maxload", Value: "0.8", Enabled: false},
		{Key: "ini:ims.timers", Value: "yes", Enabled: true, Create: true, Kind: "ini", Section: "ims", Name: "timers"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		"sounds_search_custom_dir = yes ;  This option, if enabled, will\n                ; cause",
		`outbound_proxy=sip:icscf.example.org:5060\;lr ; next hop`,
		";maxload = 0.8\t; Stop accepting",
		"type=aor\ntimers = yes\n",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
}

func TestForPathAsterisk(t *testing.T) {
	if _, ok := ForPath("/etc/asterisk/pjsip.conf").(Asterisk); !ok {
		t.Error("pjsip.conf is not parsed as Asterisk")
	}
	if ForPath("/etc/asterisk/extensions.conf") != nil {
		t.Error("the dialplan must be Advanced mode only")
	}
}
