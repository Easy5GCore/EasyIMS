package network

import (
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// EASYIMS_UPDATE_GOLDEN=1 rewrites testdata/frr/*.conf from the renderer.
func TestRenderFRRGolden(t *testing.T) {
	for name, m := range routingFixtures() {
		t.Run(name, func(t *testing.T) {
			if p := m.Validate(); len(p) > 0 {
				t.Fatalf("fixture is invalid: %v", p)
			}
			got := RenderFRR(m, fixtureInput()).Conf
			path := filepath.Join("testdata", "frr", name+".conf")
			if os.Getenv("EASYIMS_UPDATE_GOLDEN") != "" {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with EASYIMS_UPDATE_GOLDEN=1 to create it)", err)
			}
			if string(want) != got {
				t.Errorf("render differs from %s:\n%s", path, lineDiff(string(want), got))
			}
		})
	}
}

func lineDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	var out []string
	for i := 0; i < len(al) || i < len(bl); i++ {
		var x, y string
		if i < len(al) {
			x = al[i]
		}
		if i < len(bl) {
			y = bl[i]
		}
		if x != y {
			out = append(out, "- "+x, "+ "+y)
		}
	}
	return strings.Join(out, "\n")
}

func TestRenderFRRSafetyRails(t *testing.T) {
	fx := routingFixtures()
	for name, m := range fx {
		conf := RenderFRR(m, fixtureInput()).Conf
		for _, never := range []string{`redistribute connected`, `redistribute kernel`, `(?m)^ ipv?6? address `, `hostname`, `forwarding`, `(?m)^write`} {
			if regexp.MustCompile(never).MatchString(conf) {
				t.Errorf("%s: renders %q", name, never)
			}
		}
		if m.Routing.OSPF != nil && !strings.Contains(conf, " max-metric router-lsa administrative\n") {
			t.Errorf("%s: OSPF without max-metric", name)
		}
		if m.Routing.OSPF != nil && !strings.Contains(conf, "ip protocol ospf route-map EASYIMS-IN\n") {
			t.Errorf("%s: OSPF routes not filtered at zebra", name)
		}
		if m.Routing.BGP != nil {
			for _, n := range m.Routing.BGP.Neighbors {
				for _, want := range []string{" route-map EASYIMS-IN", " soft-reconfiguration inbound", " maximum-prefix "} {
					if !strings.Contains(conf, "neighbor "+n.Address+want) {
						t.Errorf("%s: neighbor %s lacks %q", name, n.Address, want)
					}
				}
			}
		}
		if strings.Contains(conf, "route-map EASYIMS-IN ") && !strings.Contains(conf, "route-map EASYIMS-IN deny 5\n match ip address prefix-list EASYIMS-GUARD-V4") {
			t.Errorf("%s: the guard is not the first entry of EASYIMS-IN", name)
		}
		// No secret is ever in the rendered file.
		if strings.Contains(conf, "password ") && !strings.Contains(conf, "password «secret:") {
			t.Errorf("%s: a password without placeholder", name)
		}
	}
}

func TestGuardEntries(t *testing.T) {
	g := guardEntries([]netip.Prefix{netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("198.51.100.45/32"), netip.MustParsePrefix("10.250.0.1/32")})
	var s []string
	for _, e := range g {
		s = append(s, e.String())
	}
	for _, want := range []string{"198.51.100.0/24 le 32", "198.51.100.0/23", "128.0.0.0/1", "10.250.0.1/32 le 32", "10.250.0.0/31", "10.0.0.0/8", "0.0.0.0/1"} {
		if !slices.Contains(s, want) {
			t.Errorf("guard lacks %q: %v", want, s)
		}
	}
	for _, never := range []string{"198.51.100.45/32 le 32", "198.51.100.0/25", "0.0.0.0/0"} {
		if slices.Contains(s, never) {
			t.Errorf("guard has redundant or forbidden %q", never)
		}
	}
	// Sorted, no duplicates.
	for i := 1; i < len(g); i++ {
		if comparePrefix(g[i-1].p, g[i].p) >= 0 {
			t.Fatalf("not sorted at %d: %v", i, s)
		}
	}
}

func TestGuardCoversManagementAndConnected(t *testing.T) {
	m := routingFixtures()["ospf-and-bgp"]
	in := fixtureInput()
	gp := GuardPrefixes(m, in.Guard)
	entries := guardEntries(gp)
	matches := func(p netip.Prefix) bool {
		for _, e := range entries {
			if e.p.Addr().Is4() != p.Addr().Is4() {
				continue
			}
			if e.inside && e.p.Contains(p.Addr()) && p.Bits() >= e.p.Bits() {
				return true
			}
			if !e.inside && e.p == p {
				return true
			}
		}
		return false
	}
	for _, hijack := range []string{"198.51.100.0/25", "198.51.0.0/16", "192.0.2.77/32", "192.0.2.0/24", "10.0.100.0/30", "10.250.0.0/16", "127.0.0.1/32", "224.0.0.0/8", "10.20.30.128/25"} {
		if !matches(netip.MustParsePrefix(hijack)) {
			t.Errorf("the guard lets %s through", hijack)
		}
	}
	for _, ok := range []string{"0.0.0.0/0", "10.45.0.0/16", "203.0.113.0/24", "10.199.45.0/24"} {
		if matches(netip.MustParsePrefix(ok)) {
			t.Errorf("the guard blocks %s", ok)
		}
	}
}

// The reject list and the UE pool rejection render one prefix-list that the
// import route-map denies right after the guard, before the preset.
func TestImportRejectRender(t *testing.T) {
	m := routingFixtures()["ospf-and-bgp"]
	m.Routing.Import.Reject = []string{"192.0.2.0/24 le 32", "198.18.0.0/15 ge 24 le 28"}
	m.Routing.Import.RejectUEPools = true
	m.Normalize()
	if p := m.Validate(); len(p) > 0 {
		t.Fatalf("model invalid: %v", p)
	}
	conf := RenderFRR(m, fixtureInput()).Conf
	for _, w := range []string{
		"ip prefix-list EASYIMS-REJECT-V4 seq 5 permit 192.0.2.0/24 le 32\n",
		"ip prefix-list EASYIMS-REJECT-V4 seq 10 permit 198.18.0.0/15 ge 24 le 28\n",
		"ip prefix-list EASYIMS-REJECT-V4 seq 15 permit 10.45.0.0/16 le 32\n",
		"route-map EASYIMS-IN deny 7\n match ip address prefix-list EASYIMS-REJECT-V4\n",
	} {
		if !strings.Contains(conf, w) {
			t.Errorf("lacks %q", w)
		}
	}
	g, r, p := strings.Index(conf, "route-map EASYIMS-IN deny 5"), strings.Index(conf, "route-map EASYIMS-IN deny 7"), strings.Index(conf, "route-map EASYIMS-IN permit 10")
	if !(g >= 0 && g < r && r < p) {
		t.Errorf("route-map order: guard %d, reject %d, import %d", g, r, p)
	}
	// The status view names the reject list as the reason.
	if why := filterReason(conf, 65010, "", frrBGPRoute{Network: "10.45.3.0/24"}); !strings.Contains(why, "reject list") {
		t.Errorf("filter reason %q", why)
	}
	if !m.Routing.Import.rejects(netip.MustParsePrefix("10.45.3.0/24"), m.UEPoolPrefixes()) || m.Routing.Import.rejects(netip.MustParsePrefix("10.44.0.0/16"), m.UEPoolPrefixes()) {
		t.Error("rejects disagrees with the rendered list")
	}
	// Without rejections nothing is rendered.
	plain := RenderFRR(routingFixtures()["ospf-and-bgp"], fixtureInput()).Conf
	if strings.Contains(plain, "EASYIMS-REJECT") {
		t.Error("an empty reject list renders a prefix-list")
	}
}

func TestImportPresetsRender(t *testing.T) {
	fx := routingFixtures()
	cases := map[string][]string{
		"import-default-only": {"ip prefix-list EASYIMS-IMPORT-V4 seq 5 permit 0.0.0.0/0\n"},
		"import-ue-pools":     {"ip prefix-list EASYIMS-IMPORT-V4 seq 5 permit 10.45.0.0/16 le 32\n"},
		"bgp-only":            {"seq 5 permit 0.0.0.0/0\n", "seq 10 permit 10.45.0.0/16 le 32\n"},
		"ospf-and-bgp":        {"ip prefix-list EASYIMS-IMPORT-V4 seq 5 permit 0.0.0.0/0 le 32\n"},
		"bgp-multihop-ibgp":   {"permit 10.45.0.0/16 le 24\n", "permit 198.18.0.0/15 ge 24 le 28\n"},
	}
	for name, wants := range cases {
		conf := RenderFRR(fx[name], fixtureInput()).Conf
		for _, w := range wants {
			if !strings.Contains(conf, w) {
				t.Errorf("%s lacks %q", name, w)
			}
		}
	}
	conf := RenderFRR(fx["ospf-md5-mgmt-transit"], fixtureInput()).Conf
	if strings.Contains(conf, "EASYIMS-IMPORT-V4") || strings.Contains(conf, "route-map EASYIMS-IN permit") {
		t.Error("preset none must accept nothing")
	}
}

func TestDaemonsAndExporter(t *testing.T) {
	f := RenderFRR(routingFixtures()["ospf-and-bgp"], fixtureInput())
	for _, want := range []string{"bgpd=yes\n", "ospfd=yes\n", "bfdd=yes\n", "ospf6d=no\n", "vtysh_enable=yes\n", `bgpd_options="   -A 127.0.0.1"`} {
		if !strings.Contains(f.Daemons, want) {
			t.Errorf("daemons lacks %q", want)
		}
	}
	if !strings.Contains(f.Exporter, `--web.listen-address=127.0.0.1:9342`) || !strings.Contains(f.Exporter, "--collector.bgp.peer-descriptions.plain-text --collector.bgp.accepted-filtered-prefixes") {
		t.Errorf("exporter not on loopback: %s", f.Exporter)
	}
	if !strings.Contains(f.PromTargets, `"127.0.0.1:9342"`) || PromTargets(9342, false) != "[]\n" {
		t.Errorf("prometheus targets: %s", f.PromTargets)
	}
	f = RenderFRR(routingFixtures()["bgp-only"], fixtureInput())
	if !strings.Contains(f.Daemons, "ospfd=no\n") || !strings.Contains(f.Daemons, "bfdd=no\n") {
		t.Error("unused daemons must stay off")
	}
}

func TestSubstituteSecrets(t *testing.T) {
	conf := RenderFRR(routingFixtures()["ospf-and-bgp"], fixtureInput()).Conf
	names := SecretPlaceholders(conf)
	if len(names) != 2 || !slices.Contains(names, "network.routing.bgp.10.0.100.1") || !slices.Contains(names, "network.routing.ospf.vlan100") {
		t.Fatalf("placeholders: %v", names)
	}
	out, missing := SubstituteSecrets(conf, map[string]string{"network.routing.bgp.10.0.100.1": "pw1"})
	if len(missing) != 1 || missing[0] != "network.routing.ospf.vlan100" {
		t.Errorf("missing: %v", missing)
	}
	if !strings.Contains(out, "neighbor 10.0.100.1 password pw1\n") {
		t.Error("not substituted")
	}
}

func TestTakeSecrets(t *testing.T) {
	m := routingFixtures()["ospf-and-bgp"]
	m.Routing.Transits[0].OSPF.Key = "k1"
	m.Routing.BGP.Neighbors[0].Password = "p1"
	s := m.TakeSecrets()
	if s["network.routing.ospf.vlan100"] != "k1" || s["network.routing.bgp.10.0.100.1"] != "p1" {
		t.Errorf("secrets: %v", s)
	}
	if m.Routing.Transits[0].OSPF.Key != "" || m.Routing.BGP.Neighbors[0].Password != "" {
		t.Error("the model still holds a secret")
	}
}

// networkdFile returns one rendered networkd file's content.
func networkdFile(t *testing.T, m Model, name string) string {
	t.Helper()
	for _, r := range Render(m) {
		if r.Name == FilePrefix+name {
			return r.Content
		}
	}
	t.Fatalf("no %s rendered", name)
	return ""
}

func TestNetworkdLearnedRoutes(t *testing.T) {
	m := rtBase()
	eth0 := networkdFile(t, m, "eth0.network")
	if !strings.Contains(eth0, "Gateway=198.51.100.1\n") || strings.Contains(eth0, "4194304000") {
		t.Fatalf("without routing the default is a plain Gateway:\n%s", eth0)
	}

	m = routingFixtures()["bgp-only"]
	m.Routing.Import.PreferLearnedDefault = true
	m.Routes[0].Source = SourceLearnedFallback
	eth0 = networkdFile(t, m, "eth0.network")
	if strings.Contains(eth0, "[Network]\n") && strings.Contains(strings.SplitN(eth0, "[Route]", 2)[0], "Gateway=") {
		t.Fatalf("the floating default must not be a [Network] Gateway:\n%s", eth0)
	}
	// zebra reads metric 250<<24 as distance 250 (checked on FRR 10.5.1).
	for _, want := range []string{
		"[Route]\nGateway=198.51.100.1\nMetric=4194304000\n",
		"[Route]\nDestination=10.45.0.0/16\nGateway=198.51.100.168\nMetric=4194304000\n",
	} {
		if !strings.Contains(eth0, want) {
			t.Errorf("missing %q in:\n%s", want, eth0)
		}
	}

	m.Routes[0].Source = SourceLearned
	eth0 = networkdFile(t, m, "eth0.network")
	if strings.Contains(eth0, "10.45.0.0/16") {
		t.Fatalf("a learned UE pool has no static route:\n%s", eth0)
	}
}

// A host stays out of the DR election on broadcast links unless told
// otherwise; FRR's default (1) is left out, as FRR's running config does.
func TestOSPFPriority(t *testing.T) {
	for _, c := range []struct {
		fixture, network string
		priority         int
		want, wantV6     string
	}{
		{"ospf-md5-mgmt-transit", "broadcast", 0, " ip ospf priority 0\n", ""},
		{"ospf-md5-mgmt-transit", "broadcast", 1, "", ""},
		{"ospf-md5-mgmt-transit", "broadcast", 7, " ip ospf priority 7\n", ""},
		{"ospf-only", "point-to-point", 0, "", ""},
		{"dual-stack", "broadcast", 0, " ip ospf priority 0\n", " ipv6 ospf6 priority 0\n"},
		{"dual-stack", "point-to-point", 0, "", ""},
	} {
		m := routingFixtures()[c.fixture]
		l := m.Routing.Transits[0].OSPF
		l.Network, l.Priority = c.network, c.priority
		conf := RenderFRR(m, fixtureInput()).Conf
		for _, p := range []struct{ prefix, want string }{{"ip ospf priority", c.want}, {"ipv6 ospf6 priority", c.wantV6}} {
			has := strings.Contains(conf, " "+p.prefix+" ")
			if p.want == "" && has {
				t.Errorf("%s %s priority %d: unexpected %q", c.fixture, c.network, c.priority, p.prefix)
			}
			if p.want != "" && !strings.Contains(conf, p.want) {
				t.Errorf("%s %s priority %d: lacks %q", c.fixture, c.network, c.priority, p.want)
			}
		}
	}
}

// A neighbor with its own import policy: OSPF keeps the host's policy (here
// everything but the UE pools) while the packet core's BGP session accepts
// only the UE pools. Seen in the lab: the core announces its pools to
// EasyIMS alone because other cores announce the same subnets into OSPF.
func TestNeighborOwnImport(t *testing.T) {
	m := routingFixtures()["ospf-and-bgp"]
	m.Routing.Import = ImportPolicy{Preset: ImportAll, RejectUEPools: true}
	m.Routing.BGP.Neighbors[0].Import = &ImportPolicy{Preset: ImportUEPools}
	m.Routes[0].Source = SourceLearnedFallback
	m.Normalize()
	if p := m.Validate(); len(p) > 0 {
		t.Fatalf("model invalid: %v", p)
	}
	conf := RenderFRR(m, fixtureInput()).Conf
	for _, w := range []string{
		"ip prefix-list EASYIMS-IMPORT-V4-10-0-100-1 seq 5 permit 10.45.0.0/16 le 32\n",
		"route-map EASYIMS-IN-10-0-100-1 deny 5\n match ip address prefix-list EASYIMS-GUARD-V4\n",
		"route-map EASYIMS-IN-10-0-100-1 permit 10\n match ip address prefix-list EASYIMS-IMPORT-V4-10-0-100-1\n",
		"route-map EASYIMS-IN-10-0-100-1 deny 100\n",
		"  neighbor 10.0.100.1 route-map EASYIMS-IN-10-0-100-1 in\n",
		// OSPF keeps the host's policy, which rejects the pools.
		"ip prefix-list EASYIMS-REJECT-V4 seq 5 permit 10.45.0.0/16 le 32\n",
		"ip protocol ospf route-map EASYIMS-IN\n",
	} {
		if !strings.Contains(conf, w) {
			t.Errorf("lacks %q", w)
		}
	}
	if strings.Contains(conf, "neighbor 10.0.100.1 route-map EASYIMS-IN in") {
		t.Error("the neighbor still uses the host's route-map")
	}
	if strings.Contains(conf, "EASYIMS-REJECT-V4-10-0-100-1") {
		t.Error("an empty per-neighbor reject list renders a prefix-list")
	}
	// The status view explains a filtered route with the neighbor's lists.
	if why := filterReason(conf, 65010, "10.0.100.1", frrBGPRoute{Network: "203.0.113.0/24"}); why != "not accepted by the import policy" {
		t.Errorf("filter reason %q", why)
	}
	if why := filterReason(conf, 65010, "", frrBGPRoute{Network: "10.45.3.0/24"}); !strings.Contains(why, "reject list") {
		t.Errorf("host filter reason %q", why)
	}
	// Without the neighbor's policy the learned pool has no path in.
	m.Routing.BGP.Neighbors[0].Import = nil
	if p := m.Validate(); !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, "no import policy accepts it") }) {
		t.Errorf("want the learned pool refused, got %v", p)
	}
}
