package network

import (
	"os"
	"strings"
	"testing"
)

func fwFixture() (Model, []Binding, map[string][]string) {
	m, _, _ := ImportNetplan(vm110Netplan, nil)
	m.Firewall = DefaultFirewall()
	m.Firewall.MgmtSources = []string{"172.16.0.0/24", "2001:db8::/32"}
	m.Firewall.UEPools = []string{"10.45.0.0/16"}
	m.Firewall.Rules = []Rule{{Description: "SNMP from NMS", Action: "accept", Protocol: "udp", Ports: "161", Sources: []string{"192.0.2.50"}},
		{Action: "drop", Protocol: "tcp", Ports: "111"}}
	m.Normalize()
	b := []Binding{
		{Address: "172.16.0.220", UsedBy: "The EasyIMS web UI", Proto: "tcp", Ports: "8443", From: FromMgmt},
		{Address: "172.16.0.220", UsedBy: "The P-CSCF", Proto: "tcp+udp", Ports: "5060", From: FromUE},
		{Address: "172.16.0.220", UsedBy: "The P-CSCF (IPsec ports)", Proto: "tcp+udp", Ports: "5100-5109,6100-6109", From: FromUE},
		{Address: "172.16.0.220", UsedBy: "The P-CSCF (IPsec ESP)", Proto: "esp", From: FromUE},
		{Address: "172.16.0.220", UsedBy: "The P-CSCF (Rx Diameter)", Proto: "tcp+sctp", Ports: "3871", From: FromCore},
		{Address: "172.16.0.220", UsedBy: "rtpengine (media)", Proto: "udp", Ports: "20000-30000", From: FromUE},
		{Address: "127.0.1.1", UsedBy: "The I-CSCF", Proto: "tcp+udp", Ports: "4060", From: FromLocal},
	}
	return m, b, map[string][]string{"core": {"172.16.0.168"}}
}

func TestRenderFirewall(t *testing.T) {
	m, b, auto := fwFixture()
	if p := m.Validate(); len(p) > 0 {
		t.Fatal(p)
	}
	r := RenderFirewall(m, b, auto)
	if dump := os.Getenv("EASYIMS_FW_DUMP"); dump != "" {
		_ = os.WriteFile(dump, []byte(r), 0o644)
	}
	for _, want := range []string{
		"policy drop;",
		"set mgmt_v4 {", "elements = { 172.16.0.0/24 }", "set mgmt_v6 {",
		"elements = { 172.16.0.168 }",
		`ip daddr 172.16.0.220 ip saddr @ue_v4 udp dport 5060 accept comment "The P-CSCF"`,
		"udp dport { 5100-5109, 6100-6109 }",
		"meta l4proto esp accept",
		`ip saddr @core_v4 sctp dport 3871 accept`,
		`tcp dport 22 accept comment "SSH"`[0:0] + `ip saddr @mgmt_v4 tcp dport 22 accept comment "SSH"`,
		`ip saddr { 192.0.2.50 } udp dport 161 accept comment "SNMP from NMS"`,
		`tcp dport 111 drop comment "custom rule 2"`,
	} {
		if !strings.Contains(r, want) {
			t.Errorf("ruleset lacks %q", want)
		}
	}
	if strings.Contains(r, "4060") {
		t.Error("loopback-only services must not get rules")
	}
	m.Firewall.Mode = FirewallOff
	if RenderFirewall(m, b, auto) != "" {
		t.Error("off renders nothing")
	}
}

// Overlapping entries are normal: the UE pool hint's 10.45.0.0/16 plus the
// routed 10.45.0.0/24 that "Use the UE pool routes" adds, or a core subnet
// holding an automatic peer. nft refuses overlapping elements in an
// interval set ("conflicting intervals specified") unless it auto-merges.
func TestRenderFirewallOverlappingSets(t *testing.T) {
	m, b, _ := fwFixture()
	m.Firewall.UEPools = []string{"10.45.0.0/16", "10.45.0.0/24", "10.46.0.0/24"}
	m.Firewall.CorePeers = []string{"172.16.0.0/24", "2001:db8::/32", "2001:db8::1"}
	m.Normalize()
	if p := m.Validate(); len(p) > 0 {
		t.Fatal(p)
	}
	r := RenderFirewall(m, b, map[string][]string{"core": {"172.16.0.168"}})
	for _, set := range []string{"ue_v4", "core_v4", "core_v6", "mgmt_v4", "mgmt_v6"} {
		i := strings.Index(r, "set "+set+" {")
		if i < 0 {
			t.Fatalf("ruleset lacks set %s", set)
		}
		body := r[i : i+strings.Index(r[i:], "}")]
		if !strings.Contains(body, "flags interval\n\t\tauto-merge\n") {
			t.Errorf("set %s doesn't auto-merge:\n%s", set, body)
		}
	}
	if !strings.Contains(r, "elements = { 10.45.0.0/16, 10.45.0.0/24, 10.46.0.0/24 }") {
		t.Error("the UE pools keep every entry; nft merges them")
	}
}

func TestAudit(t *testing.T) {
	m, b, auto := fwFixture()
	ls := []Listener{
		{Proto: "tcp", Address: "0.0.0.0", Port: 22, Process: "sshd"},
		{Proto: "tcp", Address: "0.0.0.0", Port: 111, Process: "rpcbind"},
		{Proto: "udp", Address: "0.0.0.0", Port: 111, Process: "rpcbind"},
		{Proto: "udp", Address: "172.16.0.220", Port: 5060, Process: "kamailio"},
		{Proto: "tcp", Address: "127.0.0.1", Port: 3306, Process: "mariadbd"},
	}
	got := map[string]string{}
	for _, e := range Audit(m, b, auto, ls) {
		got[e.Proto+e.Process] = e.Reach
	}
	want := map[string]string{"tcpsshd": "restricted", "tcprpcbind": "blocked", "udprpcbind": "blocked", "udpkamailio": "restricted", "tcpmariadbd": "local"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %s, want %s", k, got[k], v)
		}
	}
	m.Firewall.UEPools = nil
	for _, e := range Audit(m, b, auto, ls) {
		if e.Process == "kamailio" && e.Reach != "anywhere" {
			t.Errorf("no UE pools means anywhere, got %s", e.Reach)
		}
	}
}
