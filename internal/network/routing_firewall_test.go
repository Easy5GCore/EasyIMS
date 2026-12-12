package network

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func TestRoutingFirewallRules(t *testing.T) {
	fx := routingFixtures()
	m := fx["ospf-and-bgp"]
	r := RenderFirewall(m, nil, nil)
	for _, want := range []string{
		"set bgp_peers_v4 {\n\t\ttype ipv4_addr\n\t\telements = { 10.0.100.1 }\n\t}",
		`iifname "vlan100" ip saddr { 10.0.100.0/30 } meta l4proto 89 accept comment "OSPF on vlan100"`,
		`iifname "vlan100" ip saddr { 10.0.100.0/30 } udp dport { 3784, 3785 } accept comment "BFD for OSPF on vlan100"`,
		`ip saddr @bgp_peers_v4 tcp dport 179 accept comment "BGP"`,
		`ip saddr { 10.0.100.1 } udp dport { 3784, 3785 } accept comment "BFD for BGP (single-hop)"`,
	} {
		if !strings.Contains(r, want) {
			t.Errorf("ruleset lacks %q:\n%s", want, r)
		}
	}
	if strings.Count(r, agentapi.RoutingFirewallBegin) != 2 || strings.Count(r, agentapi.RoutingFirewallEnd) != 2 {
		t.Error("routing rules must sit between markers (sets and rules)")
	}
	if strings.Contains(r, "dport 179 drop") {
		t.Error("appliance mode needs no explicit drops")
	}
	// Scoped mode drops routing protocols from everyone else.
	m.Firewall.Mode = FirewallScoped
	r = RenderFirewall(m, nil, nil)
	for _, want := range []string{`tcp dport 179 drop comment "BGP: everyone else"`, `meta l4proto 89 drop comment "OSPF: everyone else"`, `udp dport { 3784, 3785, 4784 } drop`} {
		if !strings.Contains(r, want) {
			t.Errorf("scoped ruleset lacks %q", want)
		}
	}
	// Multihop BFD and IPv6.
	r = RenderFirewall(fx["bgp-multihop-ibgp"], nil, nil)
	if !strings.Contains(r, `ip saddr { 192.0.2.1 } udp dport 4784 accept comment "BFD for BGP (multihop)"`) {
		t.Errorf("multihop BFD:\n%s", r)
	}
	r = RenderFirewall(fx["dual-stack"], nil, nil)
	for _, want := range []string{"set bgp_peers_v6 {", `ip6 saddr @bgp_peers_v6 tcp dport 179 accept`, `iifname "vlan100" ip6 saddr fe80::/10 meta l4proto 89 accept comment "OSPFv3 on vlan100"`} {
		if !strings.Contains(r, want) {
			t.Errorf("dual-stack ruleset lacks %q", want)
		}
	}
	// No routing, no routing rules.
	m.Routing = nil
	if r := RenderFirewall(m, nil, nil); strings.Contains(r, "179") || strings.Contains(r, agentapi.RoutingFirewallBegin) {
		t.Error("rules without routing")
	}
}

func TestRoutingAudit(t *testing.T) {
	m := routingFixtures()["bgp-only"]
	ex := Audit(m, nil, nil, []Listener{{Proto: "tcp", Address: "0.0.0.0", Port: 179, Process: "bgpd"}, {Proto: "tcp", Address: "0.0.0.0", Port: 2605, Process: "bgpd"}})
	for _, e := range ex {
		switch e.Port {
		case 179:
			if e.Reach != "restricted" || !strings.Contains(e.Service, "BGP") {
				t.Errorf("179: %+v", e)
			}
		case 2605:
			if e.Reach != "blocked" {
				t.Errorf("2605: %+v", e)
			}
		}
	}
	rows := RoutingServiceRules(m)
	if len(rows) != 1 || rows[0].Ports != "179" || rows[0].From != "BGP neighbors" {
		t.Errorf("rows: %+v", rows)
	}
}

// TestRoutingFirewallNft checks every fixture's ruleset with nft -c (needs
// root and nft; EASYIMS_NFT_CHECK=1).
func TestRoutingFirewallNft(t *testing.T) {
	if os.Getenv("EASYIMS_NFT_CHECK") == "" {
		t.Skip("EASYIMS_NFT_CHECK is not set")
	}
	for name, m := range routingFixtures() {
		for _, mode := range []string{FirewallAppliance, FirewallScoped} {
			m.Firewall.Mode = mode
			r := RenderFirewall(m, nil, nil)
			f := filepath.Join(t.TempDir(), "fw.nft")
			if err := os.WriteFile(f, []byte(r), 0o600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("nft", "-c", "-f", f).CombinedOutput(); err != nil {
				t.Errorf("%s/%s: nft -c: %v\n%s\n%s", name, mode, err, out, r)
			}
		}
	}
}
