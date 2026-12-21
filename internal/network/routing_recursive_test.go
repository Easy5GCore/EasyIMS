package network

import (
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// recursiveFixture peers with both nodes of a high-availability core
// (loopbacks 198.51.100.47 and 198.51.100.130, multihop from this host's
// 10.250.0.1) and falls back to the core's floating UPF address
// 198.51.100.33, which OSPF carries: a gateway on no subnet of this host.
func recursiveFixture() Model {
	m := rtBase()
	nb := func(addr string) Neighbor {
		n := neighbor(addr, 65030)
		n.Multihop, n.UpdateSource, n.BFD = 2, "10.250.0.1", true
		n.Keepalive, n.Hold = 3, 9
		n.Import = &ImportPolicy{Preset: ImportUEPools}
		return n
	}
	m.Routes = []Route{{Destination: "10.45.0.0/16", Gateway: "198.51.100.33", Interface: "vlan100", Purpose: PurposeUEPool,
		Source: SourceLearnedFallback, Recursive: true, Description: "UE pool fallback via the core's UPF"}}
	m.Routing = &Routing{
		RouterID: "10.250.0.1",
		Transits: []Transit{{Interface: "vlan100", OSPF: ospfLink()}},
		OSPF:     &OSPF{},
		BGP:      &BGP{ASN: 65010, Neighbors: []Neighbor{nb("198.51.100.47"), nb("198.51.100.130")}},
		Advertise: []Advertised{
			{Prefix: "10.250.0.1/32", Kind: AdvServiceAddress, Interface: "ims0", Via: []string{ProtoOSPF}},
		},
		Import: ImportPolicy{Preset: ImportAll, RejectUEPools: true},
	}
	m.Normalize()
	return m
}

func hasProblem(ps []string, sub string) bool {
	for _, p := range ps {
		if strings.Contains(p, sub) {
			return true
		}
	}
	return false
}

func TestRecursiveFallbackValidation(t *testing.T) {
	if ps := recursiveFixture().Validate(); len(ps) != 0 {
		t.Fatalf("the fixture is invalid: %q", ps)
	}
	cases := []struct {
		name string
		edit func(r *Route)
		want string
	}{
		{"not a UE pool", func(r *Route) { r.Purpose, r.Source = "", "" }, "only for a UE pool's fallback"},
		{"a static UE pool route", func(r *Route) { r.Source = SourceStatic }, "only for a UE pool's fallback"},
		{"learned only", func(r *Route) { r.Source = SourceLearned }, "only for a UE pool's fallback"},
		{"on-link too", func(r *Route) { r.OnLink = true }, "not on-link"},
		{"a metric", func(r *Route) { r.Metric = 100 }, "leave the table and the metric empty"},
		{"a table", func(r *Route) { r.Table = 100 }, "leave the table and the metric empty"},
		{"no gateway", func(r *Route) { r.Gateway = "" }, "give the gateway to resolve"},
		{"gateway on a connected subnet", func(r *Route) { r.Gateway = "10.0.100.1" }, "reached directly"},
		{"gateway inside the pool", func(r *Route) { r.Gateway = "10.45.0.1" }, "inside the pool"},
		{"this host's address", func(r *Route) { r.Gateway = "10.250.0.2" }, "this host's own address"},
		{"family mismatch", func(r *Route) { r.Gateway = "2001:db8::1" }, "address family"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := recursiveFixture()
			c.edit(&m.Routes[0])
			m.Normalize()
			if ps := m.Validate(); !hasProblem(ps, c.want) {
				t.Errorf("problems %q, want one with %q", ps, c.want)
			}
		})
	}
	// Without 'resolve through routing', an off-subnet gateway says how to
	// get it.
	m := recursiveFixture()
	m.Routes[0].Recursive = false
	if ps := m.Validate(); !hasProblem(ps, "resolve the gateway through routing") {
		t.Errorf("problems %q", ps)
	}
}

// FRR holds the fallback (distance 250, no interface: resolved through the
// routing table); systemd-networkd writes no route for it.
func TestRecursiveFallbackRender(t *testing.T) {
	m := recursiveFixture()
	conf := RenderFRR(m, fixtureInput()).Conf
	if !strings.Contains(conf, "\nip route 10.45.0.0/16 198.51.100.33 250\n") {
		t.Errorf("frr.conf lacks the recursive fallback:\n%s", conf)
	}
	for _, f := range Render(m) {
		if strings.Contains(f.Content, "10.45.0.0/16") {
			t.Errorf("%s routes the pool too:\n%s", f.Name, f.Content)
		}
	}
	// A fallback through a connected gateway stays with networkd.
	m.Routes[0].Recursive, m.Routes[0].Gateway = false, "10.0.100.1"
	if conf := RenderFRR(m, fixtureInput()).Conf; strings.Contains(conf, "ip route 10.45.0.0/16") {
		t.Errorf("a connected fallback went into frr.conf:\n%s", conf)
	}
	found := false
	for _, f := range Render(m) {
		if strings.Contains(f.Content, "Destination=10.45.0.0/16") && strings.Contains(f.Content, "Metric=4194304000") {
			found = true
		}
	}
	if !found {
		t.Error("the connected fallback is not a networkd route at distance 250")
	}
}

// A neighbor that is only added starts a session; one only removed ends
// its own; neither resets the others.
func TestClassifyNewAndRemovedNeighbor(t *testing.T) {
	d := ReloadDelta{
		Add: []string{
			"router bgp 65010 > neighbor 198.51.100.130 remote-as 65030",
			"router bgp 65010 > neighbor 198.51.100.130 update-source 10.250.0.1",
			"router bgp 65010 > neighbor 198.51.100.130 ebgp-multihop 2",
			"router bgp 65010 > address-family ipv4 unicast > neighbor 198.51.100.130 activate",
			"router bgp 65010 > neighbor 198.51.100.47 update-source 10.250.0.2",
		},
		Delete: []string{
			"router bgp 65010 > neighbor 198.51.100.9 remote-as 65030",
			"router bgp 65010 > neighbor 198.51.100.47 update-source 10.250.0.1",
		},
	}
	imps := ClassifyDelta(d, []string{"vlan100"})
	for line, want := range map[string]string{
		"router bgp 65010 > neighbor 198.51.100.130 remote-as 65030":                        ImpactHitless,
		"router bgp 65010 > neighbor 198.51.100.130 update-source 10.250.0.1":               ImpactHitless,
		"router bgp 65010 > address-family ipv4 unicast > neighbor 198.51.100.130 activate": ImpactHitless,
		"router bgp 65010 > neighbor 198.51.100.9 remote-as 65030":                          ImpactBGPResetMaybe,
		"router bgp 65010 > neighbor 198.51.100.47 update-source 10.250.0.2":                ImpactBGPResetMaybe,
	} {
		if got := impactOf(imps, line); got != want {
			t.Errorf("%s: got %q, want %q", line, got, want)
		}
	}
	for _, i := range imps {
		if i.Target == "198.51.100.130" && !strings.Contains(i.Text, "adds the neighbor") {
			t.Errorf("new neighbor text %q", i.Text)
		}
	}
}

func TestRecursiveFallbackRisks(t *testing.T) {
	st := &agentapi.NetState{}
	admin := Admin{ServerAddr: "192.0.2.220", ClientAddr: "192.0.2.77"}
	old := recursiveFixture()
	old.Routes[0].Recursive, old.Routes[0].Gateway = false, "10.0.100.1"
	m := recursiveFixture()
	w := strings.Join(routingRisks(st, old, m, admin, nil, false), "\n")
	if !strings.Contains(w, "resolved through the routing table") || !strings.Contains(w, "while FRR is stopped or restarting") {
		t.Errorf("no warning for the new recursive fallback: %q", w)
	}
	if strings.Contains(w, "no import policy accepts a route to") {
		t.Errorf("the host's import accepts the UPF address: %q", w)
	}
	// Once applied, it isn't repeated.
	if w := strings.Join(routingRisks(st, m, m, admin, nil, false), "\n"); strings.Contains(w, "resolved through the routing table") {
		t.Errorf("warned again: %q", w)
	}
	// An import policy that can't learn the gateway is always flagged.
	m.Routing.Import = ImportPolicy{Preset: ImportUEPools}
	if w := strings.Join(routingRisks(st, m, m, admin, nil, false), "\n"); !strings.Contains(w, "no import policy accepts a route to 198.51.100.33") {
		t.Errorf("no warning for an unreachable gateway: %q", w)
	}
}

// The Addressing plan's UE route list says when a fallback resolves
// through routing.
func TestStaticUERoutesRecursive(t *testing.T) {
	rs := StaticUERoutes(recursiveFixture())
	if len(rs) != 1 || !rs[0].Recursive || rs[0].Source != SourceLearnedFallback || rs[0].Gateway != "198.51.100.33" {
		t.Errorf("ue routes %+v", rs)
	}
}
