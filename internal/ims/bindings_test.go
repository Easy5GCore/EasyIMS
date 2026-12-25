package ims

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/network"
)

func strp(s string) *string { return &s }
func intp(i int) *int       { return &i }

var testHosts = []BindingHost{
	{Interface: "ens18", Address: "192.0.2.10", Prefix: 24, Family: "ipv4", Up: true, Management: true},
	{Interface: "ens19", Address: "198.51.100.10", Prefix: 24, Family: "ipv4", Up: true},
	{Interface: "ens20", Address: "203.0.113.10", Prefix: 24, Family: "ipv4", Up: false},
}

func slotByID(slots []BindingSlot, id string) *BindingSlot {
	for i := range slots {
		if slots[i].ID == id {
			return &slots[i]
		}
	}
	return nil
}

func TestBindingsSlots(t *testing.T) {
	s := pstnSite()
	s.Rx.Enabled, s.Rx.PeerIP = true, "192.0.2.20"
	s.N5.Enabled, s.N5.SCPIP = true, "192.0.2.21"
	slots := Bindings(s)
	want := map[string]string{
		"pcscf": FaceUE, "pcscf.ipsec": FaceUE, "pcscf.rx": FaceCore, "pcscf.n5": FaceCore, "media": FaceUE, "dns": FaceUE,
		"pstn.media": FaceInternal, "trunk:acme": FaceCarrier, "trunk:acme:rtp": FaceCarrier, "trunk:backup": FaceCarrier,
		"pstn.ims": FaceInternal, "icscf": FaceInternal, "scscf": FaceInternal, "hss": FaceInternal,
	}
	for id, face := range want {
		sl := slotByID(slots, id)
		if sl == nil {
			t.Errorf("no slot %s", id)
			continue
		}
		if sl.Face != face {
			t.Errorf("%s faces %s, want %s", id, sl.Face, face)
		}
	}
	if sl := slotByID(slots, "pcscf.rx"); !sl.Inherited || sl.Inherit != "pcscf" || !sl.Editable || sl.Address != "192.0.2.10" || sl.Port != 3871 {
		t.Errorf("Rx inherits the P-CSCF's address: %+v", sl)
	}
	if sl := slotByID(slots, "pstn.media"); !sl.Inherited || sl.Address != s.Media.IP {
		t.Errorf("gateway media inherits rtpengine's address: %+v", sl)
	}
	if sl := slotByID(slots, "media"); !sl.PublicSupported || !sl.Editable {
		t.Errorf("media slot: %+v", sl)
	}
	for _, id := range []string{"icscf", "scscf", "hss", "pstn.ims"} {
		if slotByID(slots, id).Editable {
			t.Errorf("%s must not be editable here", id)
		}
	}
	// Off features have no slots.
	s.PSTN.Enabled, s.Rx.Enabled, s.N5.Enabled, s.DNS.Mode = false, false, false, "hosts"
	for _, sl := range Bindings(s) {
		if strings.HasPrefix(sl.ID, "trunk:") || strings.HasPrefix(sl.ID, "pstn") || sl.ID == "pcscf.rx" || sl.ID == "pcscf.n5" || sl.ID == "dns" {
			t.Errorf("unexpected slot %s", sl.ID)
		}
	}
}

func TestApplyBindings(t *testing.T) {
	s := pstnSite()
	got, err := ApplyBindings(s, []BindingChange{
		{ID: "pcscf", Address: strp("198.51.100.10"), Port: intp(5062)},
		{ID: "media", Address: strp(" 198.51.100.10 "), Public: strp("203.0.113.99")},
		{ID: "dns", Addresses: []string{"198.51.100.10", "198.51.100.10", ""}},
		{ID: "pstn.media", Address: strp("192.0.2.10")},
		{ID: "trunk:acme", Address: strp("203.0.113.10"), Port: intp(5090), Public: strp("203.0.113.200")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.PCSCF.IP != "198.51.100.10" || got.PCSCF.Port != 5062 {
		t.Errorf("P-CSCF: %s:%d", got.PCSCF.IP, got.PCSCF.Port)
	}
	if got.Media.IP != "198.51.100.10" || got.Media.AdvertisedIP != "203.0.113.99" {
		t.Errorf("media: %+v", got.Media)
	}
	if len(got.DNS.ServeIPs) != 1 || got.DNS.ServeIPs[0] != "198.51.100.10" {
		t.Errorf("DNS: %v", got.DNS.ServeIPs)
	}
	if got.PSTN.MediaIP != "192.0.2.10" {
		t.Errorf("gateway media: %q", got.PSTN.MediaIP)
	}
	c := got.PSTN.Carriers[0]
	if c.BindIP != "203.0.113.10" || c.BindPort != 5090 || c.ExternalIP != "203.0.113.200" {
		t.Errorf("trunk: %+v", c)
	}
	if s.PCSCF.IP != "192.0.2.10" || s.PSTN.Carriers[0].BindIP != "192.0.2.10" {
		t.Error("the input site was changed")
	}
	// Blank makes the gateway media follow rtpengine again.
	got, _ = ApplyBindings(got, []BindingChange{{ID: "pstn.media", Address: strp("")}})
	if sl := slotByID(Bindings(got), "pstn.media"); !sl.Inherited {
		t.Error("blank gateway media address should inherit")
	}
	for _, ch := range []BindingChange{
		{ID: "icscf", Address: strp("192.0.2.10")},
		{ID: "pcscf.rx", Port: intp(3870)},
		{ID: "trunk:acme:rtp", Address: strp("192.0.2.10")},
		{ID: "pcscf", Public: strp("203.0.113.1")},
		{ID: "media", Addresses: []string{"192.0.2.10"}},
	} {
		if _, err := ApplyBindings(s, []BindingChange{ch}); !errors.Is(err, ErrBindingNotEditable) {
			t.Errorf("%+v: err %v, want not editable", ch, err)
		}
	}
	if _, err := ApplyBindings(s, []BindingChange{{ID: "trunk:nope", Address: strp("192.0.2.10")}}); err == nil {
		t.Error("unknown carrier accepted")
	}
}

func issues(t *testing.T, s Site, sev string) []string {
	t.Helper()
	var out []string
	for _, i := range CheckBindings(Bindings(s), testHosts) {
		if i.Severity == sev {
			out = append(out, i.Slot+": "+i.Message)
		}
	}
	return out
}

func hasIssue(l []string, sub string) bool {
	for _, x := range l {
		if strings.Contains(x, sub) {
			return true
		}
	}
	return false
}

func TestCheckBindings(t *testing.T) {
	s := pstnSite()
	s.PSTN.Carriers[0].BindPort, s.PSTN.Carriers[1].BindPort = 5080, 5080
	if errs := issues(t, s, "error"); len(errs) > 0 {
		t.Fatalf("a valid site has problems: %v", errs)
	}
	// Two carriers on one transport share it; the P-CSCF is on the
	// management interface: a warning only.
	if w := issues(t, s, "warning"); !hasIssue(w, "pcscf: ") || !hasIssue(w, "management interface ens18") {
		t.Errorf("expected a management-interface warning: %v", w)
	}

	cases := []struct {
		name   string
		change []BindingChange
		want   string
	}{
		{"not on this host", []BindingChange{{ID: "media", Address: strp("192.0.2.99")}}, "media: rtpengine (RTP media from phones): 192.0.2.99 is not an address of this host"},
		{"UE side on loopback", []BindingChange{{ID: "pcscf", Address: strp("127.0.0.5")}}, "loopback address that phones can't reach"},
		{"trunk on loopback", []BindingChange{{ID: "trunk:acme", Address: strp("127.0.0.1")}}, "carriers can't reach"},
		{"gateway media on loopback", []BindingChange{{ID: "pstn.media", Address: strp("127.0.1.9")}}, "pstn.media"},
		{"wildcard", []BindingChange{{ID: "media", Address: strp("0.0.0.0")}}, "every address"},
		{"not an address", []BindingChange{{ID: "dns", Addresses: []string{"dns.example"}}}, "not an IP address"},
		{"trunk on the P-CSCF port", []BindingChange{{ID: "trunk:acme", Port: intp(5060)}}, "both use 192.0.2.10 port 5060/udp"},
		{"trunk on the IPsec ports", []BindingChange{{ID: "trunk:backup", Port: intp(5101)}}, "both use 192.0.2.10 port 5101/udp"},
		{"bad public address", []BindingChange{{ID: "media", Public: strp("127.0.0.1")}}, "public address 127.0.0.1 is not usable"},
		{"P-CSCF on the DNS port", []BindingChange{{ID: "dns", Addresses: []string{"192.0.2.10"}}, {ID: "pcscf", Port: intp(53)}}, "port 53/udp"},
	}
	for _, c := range cases {
		got, err := ApplyBindings(s, c.change)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if errs := issues(t, got, "error"); !hasIssue(errs, c.want) {
			t.Errorf("%s: want a problem containing %q, got %v", c.name, c.want, errs)
		}
	}
	// A carrier on its own NIC that is down: a warning, not a problem.
	got, _ := ApplyBindings(s, []BindingChange{{ID: "trunk:acme", Address: strp("203.0.113.10")}})
	if errs := issues(t, got, "error"); len(errs) > 0 {
		t.Errorf("own NIC: %v", errs)
	}
	if w := issues(t, got, "warning"); !hasIssue(w, "ens20, which is down") {
		t.Errorf("want a down-interface warning: %v", w)
	}
	// The web UI's listener takes part in clash checks.
	slots := append(Bindings(s), BindingSlot{ID: "webui", Face: FaceOAM, Component: "EasyIMS", Purpose: "Web UI", Address: "192.0.2.10", Port: 5060, Ports: "5060", Proto: "tcp"})
	found := false
	for _, i := range CheckBindings(slots, testHosts) {
		found = found || (i.Severity == "error" && strings.Contains(i.Message, "5060/tcp"))
	}
	if !found {
		t.Error("a clash with the web UI's port is not reported")
	}
}

func TestDiffBindings(t *testing.T) {
	s := pstnSite()
	got, _ := ApplyBindings(s, []BindingChange{{ID: "media", Address: strp("198.51.100.10")}, {ID: "trunk:acme", Public: strp("203.0.113.200")}})
	d := map[string]BindingDiff{}
	for _, x := range DiffBindings(s, got) {
		d[x.Slot] = x
	}
	// The gateway's IMS-leg media follows rtpengine, so it moves too.
	if len(d) != 3 || d["media"].From != "192.0.2.10" || d["media"].To != "198.51.100.10" || d["pstn.media"].To != "198.51.100.10" {
		t.Fatalf("diff: %+v", d)
	}
	if !strings.Contains(d["trunk:acme"].To, "public 203.0.113.200") {
		t.Errorf("trunk diff: %+v", d["trunk:acme"])
	}
	if len(DiffBindings(s, s)) != 0 {
		t.Error("no change should give no diff")
	}
}

// A binding change moves the firewall's generated rules: the new address
// is opened and the old one closed, for every slot the editor changes.
func TestBindingChangeMovesFirewallRules(t *testing.T) {
	s := pstnSite()
	s.Rx.Enabled, s.Rx.PeerIP = true, "192.0.2.20"
	got, _ := ApplyBindings(s, []BindingChange{
		{ID: "pcscf", Address: strp("198.51.100.10")},
		{ID: "media", Address: strp("198.51.100.10")},
		{ID: "dns", Addresses: []string{"198.51.100.10"}},
		{ID: "trunk:acme", Address: strp("203.0.113.10"), Port: intp(5090)},
		{ID: "trunk:backup", Address: strp("203.0.113.10"), Port: intp(5090)},
	})
	fw := &network.Firewall{Mode: network.FirewallAppliance, SSHPort: 22}
	ch := network.DiffServiceRules(fw, FirewallBindings(s), FirewallBindings(got))
	key := func(c network.RuleChange) string { return c.Change + " " + c.Service + " " + c.Address + " " + c.Ports }
	have := map[string]bool{}
	for _, c := range ch {
		have[key(c)] = true
	}
	for _, w := range []string{
		"close The P-CSCF 192.0.2.10 5060", "open The P-CSCF 198.51.100.10 5060",
		"close The P-CSCF (IPsec ports) 192.0.2.10 5100-5109,6100-6109", "open The P-CSCF (IPsec ports) 198.51.100.10 5100-5109,6100-6109",
		"close The P-CSCF (Rx Diameter) 192.0.2.10 3871", "open The P-CSCF (Rx Diameter) 198.51.100.10 3871",
		"close rtpengine (media) 192.0.2.10 20000-30000", "open rtpengine (media) 198.51.100.10 20000-30000",
		"open The DNS server 198.51.100.10 53",
		"close PSTN trunk to Acme 192.0.2.10 5080", "open PSTN trunk to Acme 203.0.113.10 5090",
		"close PSTN gateway media (trunks) 192.0.2.10 32000-35999", "open PSTN gateway media (trunks) 203.0.113.10 32000-35999",
	} {
		if !have[w] {
			t.Errorf("missing rule change %q in %v", w, ch)
		}
	}
	for _, c := range ch {
		if c.Address == "127.0.1.4" || strings.Contains(c.Service, "IMS side") {
			t.Errorf("local-only binding got a rule: %+v", c)
		}
	}
	if len(network.DiffServiceRules(fw, FirewallBindings(s), FirewallBindings(s))) != 0 {
		t.Error("no change should change no rule")
	}
}

func TestRtpengineAdvertisedAddress(t *testing.T) {
	s := testSite()
	render := func() string {
		files, err := Render(s)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f.Path, "rtpengine.conf") {
				return f.Content
			}
		}
		t.Fatal("no rtpengine.conf")
		return ""
	}
	if c := render(); !strings.Contains(c, "interface = 192.0.2.10\n") {
		t.Errorf("plain interface expected:\n%s", c)
	}
	s.Media.AdvertisedIP = "203.0.113.5"
	if c := render(); !strings.Contains(c, "interface = 192.0.2.10!203.0.113.5\n") {
		t.Errorf("advertised interface expected:\n%s", c)
	}
	s.Media.AdvertisedIP = "127.0.0.1"
	s.Normalize()
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "advertised") {
		t.Errorf("a loopback advertised address must be refused: %v", err)
	}
}

// fakeNet records what the deployment asks of the host network.
type fakeNet struct {
	refreshed  int
	refreshErr error
	restored   []network.FirewallState
	snapshot   network.FirewallState
}

func (f *fakeNet) RefreshFirewall(context.Context, audit.Actor) (bool, error) {
	f.refreshed++
	return f.refreshErr == nil, f.refreshErr
}
func (f *fakeNet) FirewallSnapshot(context.Context) (network.FirewallState, error) {
	return f.snapshot, nil
}
func (f *fakeNet) RestoreFirewall(_ context.Context, fs network.FirewallState, _ audit.Actor) error {
	f.restored = append(f.restored, fs)
	return nil
}
func (f *fakeNet) PendingChange(context.Context) (string, error) { return "", nil }
func (f *fakeNet) PlanServices(context.Context, []network.Binding, []network.Binding, network.Admin) (*network.FirewallPlan, error) {
	return &network.FirewallPlan{}, nil
}

func stepNamed(t *testing.T, spec jobs.Spec, name string) jobs.Step {
	t.Helper()
	for _, s := range spec.Steps {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no step %q", name)
	return jobs.Step{}
}

// Every deployment, the PSTN page's included, refreshes the firewall
// through the provisioner's hook; a service-address change does it
// strictly and puts the previous ruleset back when it is rolled back.
func TestDeployRefreshesFirewall(t *testing.T) {
	fn := &fakeNet{snapshot: network.FirewallState{Managed: true, Ruleset: "old rules", Active: true}}
	p := &Provisioner{}
	p.SetNetwork(fn)
	sc := &jobs.StepContext{Context: context.Background(), Detail: func(string) {}, Values: map[string]any{}}
	s := pstnSite()

	for _, src := range []string{VersionPSTNDeploy, VersionIMSDeploy} {
		spec := p.deploySpec(DeployRequest{Site: s, Source: src}, s)
		if err := stepNamed(t, spec, "Refresh the firewall").Do(sc); err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		stepNamed(t, spec, "Record the deployed version")
	}
	if fn.refreshed != 2 {
		t.Fatalf("firewall refreshed %d times, want 2", fn.refreshed)
	}
	// Lenient by default: a refresh failure doesn't fail a deployment.
	fn.refreshErr = errors.New("agent down")
	spec := p.deploySpec(DeployRequest{Site: s, Source: VersionPSTNDeploy}, s)
	if err := stepNamed(t, spec, "Refresh the firewall").Do(sc); err != nil {
		t.Errorf("lenient refresh failed the deployment: %v", err)
	}
	// Strict for a service-address change, with the old ruleset put back
	// by the step's compensation.
	spec = p.deploySpec(DeployRequest{Site: s, Source: VersionAddresses, strictFirewall: true}, s)
	st := stepNamed(t, spec, "Refresh the firewall")
	if err := st.Do(sc); err == nil {
		t.Fatal("strict refresh failure must fail the step")
	}
	if err := st.Undo(sc); err != nil {
		t.Fatal(err)
	}
	if len(fn.restored) != 1 || fn.restored[0].Ruleset != "old rules" {
		t.Errorf("previous ruleset not restored: %+v", fn.restored)
	}
	// Before steps run first.
	spec = p.deploySpec(DeployRequest{Site: s, Before: []jobs.Step{{Name: "Record the configuration in force"}}}, s)
	if spec.Steps[0].Name != "Record the configuration in force" {
		t.Errorf("first step %q", spec.Steps[0].Name)
	}
}

// The lab layout: one NIC (also management) carries everything, the web
// UI included; no problems, only management-interface warnings.
func TestCheckBindingsSingleNIC(t *testing.T) {
	s := Defaults()
	s.PCSCF.IP, s.Rx.PeerIP = "198.51.100.220", "198.51.100.45"
	s.N5.Enabled, s.N5.SCPIP = true, "198.51.100.45"
	s.DNS.ServeIPs = []string{"198.51.100.220"}
	s.PSTN.Carriers = []Carrier{{ID: "lab", Name: "Lab", Enabled: true, Auth: "ip", Transport: "udp", BindIP: "198.51.100.220", BindPort: 5080, Hosts: []string{"198.51.100.50"}}}
	s.Normalize()
	hosts := []BindingHost{
		{Interface: "eth0", Address: "198.51.100.220", Prefix: 24, Family: "ipv4", Up: true, Management: true},
		{Interface: "eth0", Address: "2001:db8::220", Prefix: 64, Family: "ipv6", Up: true, Management: true},
	}
	slots := append(Bindings(s), BindingSlot{ID: "webui", Component: "EasyIMS", Purpose: "Web UI", Face: FaceOAM, Address: "198.51.100.220", Port: 8443, Ports: "8443", Proto: "tcp"})
	var warn int
	for _, i := range CheckBindings(slots, hosts) {
		if i.Severity == "error" {
			t.Errorf("unexpected problem: %s", i.Message)
		} else {
			warn++
		}
	}
	if warn != 4 { // P-CSCF, media, DNS, the trunk
		t.Errorf("%d warnings, want 4", warn)
	}
}

// The P-CSCF's core-facing address (Rx, N5): blank follows the P-CSCF; set
// through the Rx or N5 slot, it moves the Diameter acceptor and connection,
// the N5 listener and requests, and their firewall rules.
func TestPCSCFCoreAddress(t *testing.T) {
	s := testSite()
	s.Rx.Enabled, s.Rx.PeerFQDN, s.Rx.PeerIP = true, "pcrf.example.org", "198.51.100.20"
	s.N5.Enabled, s.N5.SCPIP = true, "198.51.100.21"
	file := func(s Site, suffix string) string {
		files, err := Render(s)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f.Path, suffix) {
				return f.Content
			}
		}
		t.Fatalf("no %s", suffix)
		return ""
	}
	xml, cfg := file(s, "kamailio_pcscf/pcscf.xml"), file(s, "kamailio_pcscf/pcscf.cfg")
	if !strings.Contains(xml, `bind="192.0.2.10"`) || strings.Contains(xml, "src_addr") {
		t.Errorf("default: the acceptor binds the P-CSCF address and the peer has no source:\n%s", xml)
	}
	if !strings.Contains(cfg, "/N5_BIND_IP/192.0.2.10/") || !strings.Contains(cfg, "##!define N5_SOURCE_IP") {
		t.Errorf("default: N5 on the P-CSCF address, no N5 source:\n%s", cfg)
	}
	if !strings.Contains(cfg, "tcp_source_ipv4=192.0.2.10\n") {
		t.Errorf("unforced TCP connections leave from the P-CSCF address:\n%s", cfg)
	}
	if sl := slotByID(Bindings(s), "pcscf.n5"); sl.Follows != "pcscf.rx" || sl.Editable {
		t.Errorf("with Rx on, N5 moves with Rx: %+v", sl)
	}

	got, err := ApplyBindings(s, []BindingChange{{ID: "pcscf.rx", Address: strp("198.51.100.10")}})
	if err != nil || got.PCSCF.CoreIP != "198.51.100.10" {
		t.Fatalf("core address not set: %v %+v", err, got.PCSCF)
	}
	slots := Bindings(got)
	if sl := slotByID(slots, "pcscf.rx"); sl.Inherited || sl.Address != "198.51.100.10" {
		t.Errorf("Rx slot: %+v", sl)
	}
	if sl := slotByID(slots, "pcscf.n5"); sl.Address != "198.51.100.10" {
		t.Errorf("N5 slot: %+v", sl)
	}
	if sl := slotByID(slots, "pcscf"); sl.Address != "192.0.2.10" {
		t.Errorf("the P-CSCF's SIP address must stay: %+v", sl)
	}
	xml, cfg = file(got, "kamailio_pcscf/pcscf.xml"), file(got, "kamailio_pcscf/pcscf.cfg")
	if !strings.Contains(xml, `bind="198.51.100.10"`) || !strings.Contains(xml, `src_addr="198.51.100.10"`) {
		t.Errorf("core: Diameter on the core address:\n%s", xml)
	}
	for _, w := range []string{"/N5_BIND_IP/198.51.100.10/", `#!define N5_SOURCE_IP "198.51.100.10"`, `#!define RX_AF_SIGNALING_IP "192.0.2.10"`, "listen=udp:192.0.2.10:5060"} {
		if !strings.Contains(cfg, w) {
			t.Errorf("core: missing %q in:\n%s", w, cfg)
		}
	}
	fw := &network.Firewall{Mode: network.FirewallAppliance, SSHPort: 22}
	have := map[string]bool{}
	for _, c := range network.DiffServiceRules(fw, FirewallBindings(s), FirewallBindings(got)) {
		have[c.Change+" "+c.Service+" "+c.Address+" "+c.Ports] = true
	}
	for _, w := range []string{
		"close The P-CSCF (Rx Diameter) 192.0.2.10 3871", "open The P-CSCF (Rx Diameter) 198.51.100.10 3871",
		"close The P-CSCF (N5 notifications) 192.0.2.10 7777", "open The P-CSCF (N5 notifications) 198.51.100.10 7777",
	} {
		if !have[w] {
			t.Errorf("missing rule change %q in %v", w, have)
		}
	}

	// With Rx off the N5 slot sets it; blank follows the P-CSCF again.
	got.Rx.Enabled = false
	if sl := slotByID(Bindings(got), "pcscf.n5"); !sl.Editable || sl.Follows != "" || sl.Inherited {
		t.Errorf("N5 slot without Rx: %+v", sl)
	}
	back, _ := ApplyBindings(got, []BindingChange{{ID: "pcscf.n5", Address: strp("")}})
	if sl := slotByID(Bindings(back), "pcscf.n5"); back.PCSCF.CoreIP != "" || !sl.Inherited || sl.Address != "192.0.2.10" {
		t.Errorf("blank should follow the P-CSCF: %+v", sl)
	}

	bad := s
	bad.PCSCF.CoreIP = "not-an-ip"
	bad.Normalize()
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "core-facing") {
		t.Errorf("a bad core address must be refused: %v", err)
	}
}
