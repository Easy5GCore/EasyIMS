package ims

import (
	"encoding/json"
	"strings"
	"testing"
)

// Accepting AKAv2-MD5 phones is on by default, also for a site saved
// before the setting existed, and stays off once switched off.
func TestAllowAKAv2Default(t *testing.T) {
	if !Defaults().SCSCF.AllowAKAv2 {
		t.Fatal("AKAv2-MD5 is refused by default")
	}
	for name, c := range map[string]struct {
		raw  string
		want bool
	}{
		"saved before the setting": {`{"site":{"scscf":{"auth_algorithm":"AKAv1-MD5"}}}`, true},
		"saved without an S-CSCF":  {`{"site":{}}`, true},
		"switched off":             {`{"site":{"scscf":{"auth_algorithm":"AKAv1-MD5","allow_akav2":false}}}`, false},
		"switched on":              {`{"site":{"scscf":{"auth_algorithm":"AKAv1-MD5","allow_akav2":true}}}`, true},
	} {
		var st State
		if err := json.Unmarshal([]byte(c.raw), &st); err != nil {
			t.Fatal(err)
		}
		backfillSite(&st.Site, []byte(c.raw))
		if st.Site.SCSCF.AllowAKAv2 != c.want {
			t.Errorf("%s: allow AKAv2 %v, want %v", name, st.Site.SCSCF.AllowAKAv2, c.want)
		}
	}
}

// The setting switches REG_AUTH_ALLOW_AKAV2, and route[REGISTER] uses it to
// challenge an AKAv2-MD5 REGISTER with AKAv2-MD5 rather than refuse it.
func TestAllowAKAv2Renders(t *testing.T) {
	for _, on := range []bool{true, false} {
		s := Defaults()
		s.PCSCF.IP, s.Rx.PeerIP = "203.0.113.20", "192.0.2.30"
		s.SCSCF.AllowAKAv2 = on
		files, err := Render(s)
		if err != nil {
			t.Fatal(err)
		}
		var site, cfg string
		for _, f := range files {
			switch {
			case strings.HasSuffix(f.Path, "/kamailio_scscf/scscf.cfg"):
				site = f.Content
			case strings.HasSuffix(f.Path, "/kamailio_scscf/kamailio_scscf.cfg"):
				cfg = f.Content
			}
		}
		if site == "" || cfg == "" {
			t.Fatal("S-CSCF configuration not rendered")
		}
		defined := strings.Contains(site, "\n#!define REG_AUTH_ALLOW_AKAV2\n")
		if defined != on {
			t.Errorf("allow_akav2=%v: REG_AUTH_ALLOW_AKAV2 defined=%v", on, defined)
		}
		if on && strings.Contains(site, "##!define REG_AUTH_ALLOW_AKAV2") {
			t.Error("REG_AUTH_ALLOW_AKAV2 both defined and commented out")
		}
	}
	s := Defaults()
	s.PCSCF.IP, s.Rx.PeerIP = "203.0.113.20", "192.0.2.30"
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Path, "/kamailio_scscf/kamailio_scscf.cfg") {
			continue
		}
		i := strings.Index(f.Content, "route[REGISTER] {")
		j := strings.Index(f.Content[i:], "ims_www_authenticate(")
		if i < 0 || j < 0 {
			t.Fatal("route[REGISTER] not found")
		}
		body := f.Content[i : i+j]
		for _, want := range []string{
			"#!ifdef REG_AUTH_ALLOW_AKAV2",
			`if ($(aa{s.tolower}) == "akav2-md5") {`,
			`$avp(alg) = "AKAv2-MD5";`,
			`send_reply("403", "Authentication scheme not supported");`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("route[REGISTER] lacks %q before ims_www_authenticate", want)
			}
		}
	}
}

// The HSS profile lists the number in global form too, after the default
// public identity, so a phone that registers as sip:+<MSISDN> is filed.
func TestProfileListsGlobalNumberForms(t *testing.T) {
	s := Defaults()
	s.PCSCF.IP, s.Rx.PeerIP = "203.0.113.20", "192.0.2.30"
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Path != "/opt/pyhss/default_ifc.xml" {
			continue
		}
		var got []string
		for _, l := range strings.Split(f.Content, "\n") {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "<Identity>") {
				got = append(got, strings.TrimSuffix(strings.TrimPrefix(l, "<Identity>"), "</Identity>"))
			}
		}
		d := "ims.mnc001.mcc001.3gppnetwork.org" // the default site (MCC 001, MNC 01)
		want := []string{
			"sip:{{ iFC_vars.msisdn }}@" + d, "tel:{{ iFC_vars.msisdn }}", "sip:{{ iFC_vars.imsi }}@" + d,
			"sip:+{{ iFC_vars.msisdn }}@" + d, "tel:+{{ iFC_vars.msisdn }}",
			"sip:{{ extra }}@" + d, "tel:{{ extra }}", "sip:+{{ extra }}@" + d, "tel:+{{ extra }}",
		}
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("public identities\n got %q\nwant %q", got, want)
		}
		// Additional MSISDNs: pyHSS renders the loop (Jinja) over msisdn_list.
		for _, w := range []string{
			"{%- for listed in (iFC_vars.msisdn_list or '').split(',') %}",
			"{%- if extra and extra != iFC_vars.msisdn %}",
			"<Identity>sip:{{ extra }}@" + d + "</Identity>", "<Identity>tel:{{ extra }}</Identity>",
			"<Identity>sip:+{{ extra }}@" + d + "</Identity>", "<Identity>tel:+{{ extra }}</Identity>",
		} {
			if !strings.Contains(f.Content, w) {
				t.Errorf("default_ifc.xml lacks %q", w)
			}
		}
		return
	}
	t.Fatal("default_ifc.xml not rendered")
}
