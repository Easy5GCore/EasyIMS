package ims

import (
	"strings"
	"testing"
)

func smsProblems(s Site) []string {
	s.Normalize()
	var out []string
	for _, p := range s.Problems() {
		if strings.HasPrefix(p, "SMS: ") {
			out = append(out, p)
		}
	}
	return out
}

func TestSMSCDefaults(t *testing.T) {
	s := testSite()
	s.Normalize()
	c := s.SMSC
	if !c.Builtin() || c.IP != "127.0.1.5" || c.Port != 5060 || c.APIPort != 8092 || c.SMPPPort != 2775 || c.RetentionDays != 30 {
		t.Fatalf("defaults: %+v", c)
	}
	if c.SCAddress != "+"+s.PSTN.Numbering.CountryCode+"5550000000" {
		t.Errorf("SC address %q", c.SCAddress)
	}
	if p := smsProblems(s); len(p) != 0 {
		t.Errorf("default site has SMS problems: %v", p)
	}
}

func TestSMSCValidate(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*SMSC)
		want string
	}{
		"builtin off loopback": {func(c *SMSC) { c.IP = "192.0.2.50" }, "must be a loopback address"},
		"bad mode":             {func(c *SMSC) { c.Mode = "cloud" }, "must be builtin or external"},
		"SC address":           {func(c *SMSC) { c.SCAddress = "5550000000" }, "E.164"},
		"API = SMPP":           {func(c *SMSC) { c.SMPPPort = c.APIPort }, "must differ"},
		"metrics clash":        {func(c *SMSC) { c.APIPort = 9100 }, "used by"},
		"disposition":          {func(c *SMSC) { c.MTRequestDisposition = "maybe" }, "Request-Disposition"},
		"header injection":     {func(c *SMSC) { c.AcceptContact = "*;+g.3gpp.smsip\r\nX: y" }, "Accept-Contact"},
		"queue":                {func(c *SMSC) { c.QueueHours = 0 }, ""}, // normalize restores the default
	} {
		s := testSite()
		s.Normalize()
		tc.edit(&s.SMSC)
		got := strings.Join(smsProblems(s), "; ")
		if tc.want == "" {
			if got != "" {
				t.Errorf("%s: unexpected problems: %s", name, got)
			}
			continue
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: problems %q lack %q", name, got, tc.want)
		}
	}
	// An external SMSC may be anywhere, and needs no built-in settings.
	s := testSite()
	s.SMSC = SMSC{Enabled: true, Mode: SMSCModeExternal, IP: "192.0.2.60", Port: 5060}
	if p := smsProblems(s); len(p) != 0 {
		t.Errorf("external SMSC: %v", p)
	}
}

func TestSMSCRender(t *testing.T) {
	s := testSite()
	s.Normalize()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	var yml, unit, prom, scscf string
	for _, f := range files {
		switch {
		case f.Path == SMSCConfig:
			yml = f.Content
			if f.Group != "vectorcore-smsc" || f.Mode != 0o640 {
				t.Errorf("smsc.yaml owner/mode %s %o", f.Group, f.Mode)
			}
		case f.Path == smscUnitFile:
			unit = f.Content
		case strings.HasSuffix(f.Path, "prometheus.yml"):
			prom = f.Content
		case f.Path == "/etc/kamailio_scscf/scscf.cfg":
			scscf = f.Content
		}
	}
	for _, want := range []string{`address: "+15550000000"`, `address: "127.0.1.5"`, "port: 2775", "retention: 720h",
		`accept_contact: "*;+g.3gpp.smsip;require;explicit"`, `mt_request_disposition: "no-fork"`, `submit_report_request_disposition: "fork"`,
		`fqdn: "smsc.` + s.Domain + `"`, `dsn: "/var/lib/vectorcore-smsc/smsc.db"`} {
		if !strings.Contains(yml, want) && !(strings.HasPrefix(want, `address: "+1`) && s.PSTN.Numbering.CountryCode != "1") {
			t.Errorf("smsc.yaml lacks %s", want)
		}
	}
	if !strings.Contains(unit, "ExecStartPre="+SMSCBinary+" -check") || !strings.Contains(unit, "User=vectorcore-smsc") ||
		!strings.Contains(unit, "AF_NETLINK") { // sipgo reads routes at start (found on the reference lab)
		t.Errorf("unit:\n%s", unit)
	}
	if !strings.Contains(prom, "job_name: smsc") || !strings.Contains(prom, "127.0.0.1:8092") {
		t.Errorf("prometheus.yml has no smsc job")
	}
	if !strings.Contains(scscf, `SMSC_SOURCE_IP "127.0.1.5"`) {
		t.Errorf("scscf.cfg lacks SMSC_SOURCE_IP")
	}
	ids := map[string]bool{}
	for _, b := range smscSlots(s) {
		ids[b.ID] = true
	}
	if len(ids) != 4 || !ids["smsc"] || !ids["smsc.api"] {
		t.Errorf("slots %v", ids)
	}

	// External or off: nothing of the built-in SMSC is rendered.
	for _, c := range []SMSC{{Enabled: true, Mode: SMSCModeExternal, IP: "192.0.2.60", Port: 5060}, {Enabled: false, Mode: SMSCModeBuiltin}} {
		s.SMSC = c
		if len(smscFiles(s)) != 0 || len(smscSlots(s)) != 0 || len(smscEndpoints(s)) != 0 {
			t.Errorf("%+v: built-in SMSC rendered", c)
		}
	}
}

func TestSMSCBackfill(t *testing.T) {
	// Saved before the built-in SMSC: an SMSC that was on stays external.
	s := testSite()
	s.SMSC = SMSC{Enabled: true, IP: "192.0.2.60", Port: 5060}
	backfillSite(&s, []byte(`{"site":{"smsc":{"enabled":true,"ip":"192.0.2.60","port":5060}}}`))
	if s.SMSC.Mode != SMSCModeExternal || s.SMSC.IP != "192.0.2.60" || s.SMSC.RetentionDays != 30 {
		t.Errorf("enabled: %+v", s.SMSC)
	}
	// SMS that was off gets the built-in SMSC.
	s = testSite()
	s.SMSC = SMSC{IP: "127.0.0.1", Port: 5065}
	backfillSite(&s, []byte(`{"site":{"smsc":{"enabled":false,"ip":"127.0.0.1","port":5065}}}`))
	if !s.SMSC.Builtin() || s.SMSC.Port != 5065 {
		t.Errorf("disabled: %+v", s.SMSC)
	}
	// A non-loopback address it had can't be the built-in SMSC's.
	s = testSite()
	s.SMSC = SMSC{IP: "192.0.2.60", Port: 5065}
	backfillSite(&s, []byte(`{"site":{"smsc":{"enabled":false,"ip":"192.0.2.60","port":5065}}}`))
	if !s.SMSC.Builtin() || s.SMSC.IP != "127.0.1.5" || s.SMSC.Port != 5060 {
		t.Errorf("disabled, external address: %+v", s.SMSC)
	}
	// A site that has a mode is left alone.
	s = testSite()
	s.SMSC = SMSC{Enabled: false, Mode: SMSCModeBuiltin, RetentionDays: 0}
	backfillSite(&s, []byte(`{"site":{"smsc":{"enabled":false,"mode":"builtin","retention_days":0}}}`))
	if s.SMSC.Enabled || s.SMSC.RetentionDays != 0 {
		t.Errorf("current: %+v", s.SMSC)
	}
}
