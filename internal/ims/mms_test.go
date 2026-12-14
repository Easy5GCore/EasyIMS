package ims

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mm1"
	"github.com/paulmataruso/easyims/internal/network"
)

func mmsSite() Site {
	s := testSite()
	s.MMS.Enabled = true
	s.Normalize()
	return s
}

func mmsProblems(s Site) []string {
	s.Normalize()
	var out []string
	for _, p := range s.Problems() {
		if strings.HasPrefix(p, "MMS: ") {
			out = append(out, p)
		}
	}
	return out
}

func TestMMSDefaults(t *testing.T) {
	s := testSite()
	s.Normalize()
	m := s.MMS
	if m.Enabled || m.Port != 8002 || m.Identity != MMSIdentityToken || m.InternalPort != 18002 || m.APIPort != 8093 || m.ControlPort != 9168 ||
		m.BackupContent || m.DNN != "internet" || m.MaxMessageKB != 1024 {
		t.Fatalf("defaults: %+v", m)
	}
	s = mmsSite()
	if p := mmsProblems(s); len(p) != 0 {
		t.Errorf("MMS on with defaults has problems: %v", p)
	}
	if got, want := MMSBaseURL(s), "http://"+s.PCSCF.IP+":8002/mms"; got != want {
		t.Errorf("base URL %q, want %q", got, want)
	}
	if got := MMSCURL(s, "abc"); got != MMSBaseURL(s)+"/abc" {
		t.Errorf("token URL %q", got)
	}
	s.MMS.Identity = MMSIdentityStaticIP
	if got := MMSCURL(s, "abc"); got != MMSBaseURL(s) {
		t.Errorf("static_ip URL carries a token: %q", got)
	}
	s.MMS.URLHost = "fqdn"
	if got := MMSHost(s); got != "mms."+s.Domain {
		t.Errorf("fqdn host %q", got)
	}
}

func TestMMSValidate(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Site)
		want string
	}{
		"needs built-in SMSC": {func(s *Site) { s.SMSC.Enabled = false }, "built-in SMSC"},
		"identity":            {func(s *Site) { s.MMS.Identity = "cookie" }, "identity"},
		"trusted, no proxies": {func(s *Site) { s.MMS.Identity = MMSIdentityTrustedHeader }, "proxies"},
		"header injection":    {func(s *Site) { s.MMS.TrustedHeader = "X-A\r\nB: c" }, "header"},
		"loopback MM1":        {func(s *Site) { s.MMS.IP = "127.0.0.1" }, "MM1 address"},
		"port clash SIP":      {func(s *Site) { s.MMS.Port = s.PCSCF.Port }, "port"},
		"loopback clash":      {func(s *Site) { s.MMS.APIPort = s.SMSC.APIPort }, "port"},
		"size":                {func(s *Site) { s.MMS.MaxMessageKB = 1 << 20 }, "KB"},
		"retention < expiry":  {func(s *Site) { s.MMS.RetentionHours = 2; s.MMS.ExpiryHours = 10 }, "at least as long as the expiry"},
		"dnn":                 {func(s *Site) { s.MMS.DNN = "bad dnn!" }, "DNN"},
	} {
		s := mmsSite()
		tc.edit(&s)
		got := strings.Join(mmsProblems(s), "; ")
		if !strings.Contains(strings.ToLower(got), strings.ToLower(tc.want)) {
			t.Errorf("%s: problems %q lack %q", name, got, tc.want)
		}
	}
	// Off: nothing is checked.
	s := testSite()
	s.MMS.Identity = "cookie"
	if p := mmsProblems(s); len(p) != 0 {
		t.Errorf("MMS off: %v", p)
	}
}

func TestMMSRender(t *testing.T) {
	s := mmsSite()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	var yml, unit, mm1yml, mm1unit, prom string
	for _, f := range files {
		switch {
		case f.Path == MMSCConfig:
			yml = f.Content
			if f.Group != "vectorcore-mmsc" || f.Mode != 0o640 || f.Component != MMSComponent {
				t.Errorf("mmsc.yaml owner/mode %s %o %s", f.Group, f.Mode, f.Component)
			}
		case f.Path == "/etc/systemd/system/"+MMSCUnit:
			unit = f.Content
		case f.Path == mm1Config:
			mm1yml = f.Content
			if f.Mode != 0o600 || f.Component != MM1Component {
				t.Errorf("mm1.yaml mode %o %s", f.Mode, f.Component)
			}
		case f.Path == "/etc/systemd/system/"+MM1Unit:
			mm1unit = f.Content
		case strings.HasSuffix(f.Path, "prometheus.yml"):
			prom = f.Content
		}
	}
	for _, want := range []string{`listen: "127.0.0.1:18002"`, `retrieve_base_url: "` + MMSBaseURL(s) + `/retrieve"`, "trust_msisdn_header: true",
		`listen: "127.0.0.1:8093"`, `dsn: "` + mmscDatabase, `root: "` + MMSCStoreDir} {
		if !strings.Contains(yml, want) {
			t.Errorf("mmsc.yaml lacks %s:\n%s", want, yml)
		}
	}
	// No MMSC listener faces anything but loopback.
	for _, l := range strings.Split(yml, "\n") {
		if strings.Contains(l, "listen:") && !strings.Contains(l, "127.0.0.1:") {
			t.Errorf("non-loopback listener: %s", l)
		}
	}
	if !strings.Contains(unit, "ExecStartPre="+MMSCBinary+" -check") || !strings.Contains(unit, "User=vectorcore-mmsc") || !strings.Contains(unit, "StateDirectory=vectorcore-mmsc") {
		t.Errorf("mmsc unit:\n%s", unit)
	}
	if !strings.Contains(mm1unit, "DynamicUser=yes") || !strings.Contains(mm1unit, "LoadCredential=mm1.yaml:"+mm1Config) || !strings.Contains(mm1unit, "CAP_NET_BIND_SERVICE") {
		t.Errorf("mm1 unit:\n%s", mm1unit)
	}
	if !strings.Contains(mm1yml, "«secret:") || strings.Contains(mm1yml, "password: \"\"") {
		t.Errorf("mm1.yaml password is not a secret placeholder:\n%s", mm1yml)
	}
	// The daemon's own parser accepts what EasyIMS renders.
	c := mm1DaemonConfig(s)
	c.Database.Password = "x"
	if err := c.Validate(); err != nil {
		t.Errorf("mm1 config: %v", err)
	}
	if c.Identity.Mode != mm1.ModeToken || c.Listen[0] != netJoin(s.PCSCF.IP, 8002) || c.Upstream != "http://127.0.0.1:18002" {
		t.Errorf("mm1 config %+v", c)
	}
	if !strings.Contains(prom, "job_name: mmsc") || !strings.Contains(prom, "127.0.0.1:9168") {
		t.Errorf("prometheus.yml lacks the MMS jobs")
	}

	// Off: nothing of MMS is rendered.
	s.MMS.Enabled = false
	if fs, _ := mmsFiles(s); len(fs) != 0 || len(mmsSlots(s)) != 0 || len(mmsFirewall(s)) != 0 || len(mmsHostNames(s)) != 0 {
		t.Errorf("MMS off but rendered")
	}
}

func TestMMSBindingsFirewallDNS(t *testing.T) {
	s := mmsSite()
	var public []BindingSlot
	for _, b := range mmsSlots(s) {
		if b.ID == "mms" {
			public = append(public, b)
		}
	}
	if len(public) != 1 || !public[0].Editable || public[0].Face != "ue" {
		t.Fatalf("MM1 slot %+v", public)
	}
	fw := mmsFirewall(s)
	if len(fw) == 0 || fw[0].From != network.FromUE || fw[0].Ports != "8002" || fw[0].Address != s.PCSCF.IP {
		t.Fatalf("MM1 firewall %+v", fw)
	}
	for _, b := range fw[1:] {
		if b.From != network.FromLocal {
			t.Errorf("internal port open beyond the host: %+v", b)
		}
	}
	if hn := mmsHostNames(s); len(hn) != 1 || hn[0].fqdn != "mms."+s.Domain {
		t.Errorf("host names %+v", hn)
	}
	// Moving MM1 off the P-CSCF address.
	addr := "192.0.2.80"
	if err := applyMMSBinding(&s, BindingChange{ID: "mms", Address: &addr}); err != nil || s.MMS.IP != addr {
		t.Errorf("apply: %v %q", err, s.MMS.IP)
	}
	if !slices.Contains(startOrder(s), MMSCUnit) {
		t.Errorf("start order lacks the MMSC")
	}
}

// Turning MMS on adds mms.<domain> to the zone: BIND reloads and the MMS
// services start, but no CSCF, gateway or TAS restarts for a name only
// phones look up. Moving another name still restarts them.
func TestMMSOnRestartsNoCSCF(t *testing.T) {
	off := ocsSite()
	off.SMSC.Enabled = true
	on := off
	on.MMS.Enabled = true
	on.Normalize()
	plan := chargingPlan(t, off, on)
	if a := plan["named.service"].Action; a != actReload {
		t.Errorf("BIND: %q, want reload", a)
	}
	for _, u := range []string{"kamailio-pcscf.service", "kamailio-icscf.service", "kamailio-scscf.service", TASUnit, AsteriskUnit} {
		if a := plan[u].Action; a != actNone {
			t.Errorf("%s: %q (%s), want none", u, a, plan[u].Reason)
		}
	}
	for _, u := range []string{MMSCUnit, MM1Unit} {
		if a := plan[u].Action; a != actStart {
			t.Errorf("%s: %q, want start", u, a)
		}
	}
	zone := renderMap(t, on)["/etc/bind/zones/db."+on.Domain].Content
	if !strings.Contains(zone, "; "+mmsMark) {
		t.Errorf("the zone's mms record is not marked:\n%s", zone)
	}
	moved := on
	moved.SMSC.IP = "127.0.1.9"
	if a := chargingPlan(t, off, moved)["kamailio-pcscf.service"].Action; a != actRestart {
		t.Errorf("another name moved too: P-CSCF %q, want restart", a)
	}
}
