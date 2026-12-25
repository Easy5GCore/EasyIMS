package packetcore

import (
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/network"
)

// pairModel peers with node a of a high-availability core (loopback
// 203.0.113.47) from its own loopback, and falls back to node a's transit
// address for the three pools: the setup that loses the phones when node
// b becomes active.
func pairModel() network.Model {
	nb := network.Neighbor{Address: "203.0.113.47", RemoteASN: 65030, Description: "core a", Auth: network.AuthNone,
		Multihop: 2, UpdateSource: "203.0.113.36", BFD: true, Keepalive: 3, Hold: 9, MaxPrefix: 100, MaxPrefixMode: "warning-only",
		Import: &network.ImportPolicy{Preset: network.ImportUEPools}}
	m := network.Model{
		Interfaces: []network.Interface{
			{Name: "ens18", Kind: network.KindEthernet, Enabled: true, Addresses: []string{"192.0.2.10/25"}, Gateway4: "192.0.2.1"},
			{Name: "ens19", Kind: network.KindEthernet, Enabled: true, Addresses: []string{"192.0.2.220/25"}},
			{Name: "dummy-bgp", Kind: network.KindDummy, Enabled: true, Addresses: []string{"203.0.113.36/32"}},
		},
		Routing: &network.Routing{
			RouterID: "192.0.2.220",
			Transits: []network.Transit{{Interface: "ens19", OSPF: &network.OSPFLink{Area: "0.0.0.0", Network: "broadcast", Auth: network.AuthNone}}},
			OSPF:     &network.OSPF{},
			BGP:      &network.BGP{ASN: 65010, Neighbors: []network.Neighbor{nb}},
			Advertise: []network.Advertised{
				{Prefix: "203.0.113.36/32", Kind: network.AdvServiceAddress, Interface: "dummy-bgp", Via: []string{network.ProtoOSPF}},
			},
			Import: network.ImportPolicy{Preset: network.ImportAll, RejectUEPools: true},
		},
	}
	for i, p := range []string{"198.51.100.0/26", "198.51.100.64/26", "198.51.100.128/26"} {
		m.Routes = append(m.Routes, network.Route{Destination: p, Gateway: "192.0.2.229", Interface: "ens19", Purpose: network.PurposeUEPool,
			Source: network.SourceLearnedFallback, Description: "pool " + string(rune('1'+i))})
	}
	m.Normalize()
	return m
}

func pairCore() CoreRouting {
	return CoreRouting{Mode: "l3", AnnouncesBGP: true, NextHop: "203.0.113.33", NextHopFloating: true, ASN: 65030,
		Pools: []string{"198.51.100.0/26", "198.51.100.64/26", "198.51.100.128/26"},
		Peers: []CorePeer{{Node: "a", Hostname: "core-a", Address: "203.0.113.47", Role: "active"},
			{Node: "b", Hostname: "core-b", Address: "203.0.113.130", Role: "standby"}}}
}

func peerActions(p PoolRoutePlan) map[string]string {
	out := map[string]string{}
	for _, c := range p.Peers {
		out[c.Address] = c.Action
	}
	return out
}

func TestPlanPairPeersAndFloatingFallback(t *testing.T) {
	m := pairModel()
	if ps := m.Validate(); len(ps) != 0 {
		t.Fatalf("fixture: %q", ps)
	}
	p := PlanPoolRoutes(m, pairCore())
	if !p.Pair || p.Needed || !p.Changed || p.InSync || len(p.Problems) != 0 {
		t.Fatalf("plan pair=%v needed=%v changed=%v in_sync=%v problems=%q", p.Pair, p.Needed, p.Changed, p.InSync, p.Problems)
	}
	if a := peerActions(p); a["203.0.113.47"] != PeerOK || a["203.0.113.130"] != PeerAdd {
		t.Errorf("peer actions %v", a)
	}
	ns := p.Model.Routing.BGP.Neighbors
	if len(ns) != 2 {
		t.Fatalf("neighbors %+v", ns)
	}
	b := ns[1]
	if b.Address != "203.0.113.130" || b.RemoteASN != 65030 || b.Multihop != 2 || b.UpdateSource != "203.0.113.36" || !b.BFD ||
		b.Keepalive != 3 || b.Hold != 9 || b.MaxPrefix != 100 || b.Import == nil || b.Import.Preset != network.ImportUEPools ||
		b.Description != "Packet core node b (core-b): UE pools" {
		t.Errorf("node b's neighbor %+v", b)
	}
	if b.Import == ns[0].Import {
		t.Error("the new neighbor shares its import policy with the template")
	}
	for _, c := range p.Changes {
		if c.Action != ActionUpdate || c.Gateway != "203.0.113.33" || c.Current != "192.0.2.229" {
			t.Errorf("change %+v", c)
		}
	}
	for i, r := range p.Model.Routes {
		if r.Gateway != "203.0.113.33" || !r.Recursive || r.Source != network.SourceLearnedFallback || r.Interface != "ens19" ||
			r.Description != m.Routes[i].Description {
			t.Errorf("route %+v", r)
		}
	}
	conf := network.RenderFRR(p.Model, network.FRRInput{}).Conf
	for _, want := range []string{"ip route 198.51.100.0/26 203.0.113.33 250", "neighbor 203.0.113.130 remote-as 65030", "neighbor 203.0.113.130 update-source 203.0.113.36"} {
		if !strings.Contains(conf, want) {
			t.Errorf("frr.conf lacks %q", want)
		}
	}
	// Applied, the next plan has nothing to do.
	if q := PlanPoolRoutes(p.Model, pairCore()); !q.InSync || q.Changed || len(q.Model.Routing.BGP.Neighbors) != 2 {
		t.Errorf("second plan in_sync=%v changed=%v peers=%v changes=%v", q.InSync, q.Changed, q.Peers, q.Changes)
	}
}

// The operator's choices stand: learned-only and plain static routes are
// left alone (noted); a pool without a route gets a marked fallback.
func TestPlanPairLeavesOperatorChoices(t *testing.T) {
	m := pairModel()
	m.Routes[0].Source = network.SourceLearned
	m.Routes[1].Source = ""
	m.Routes = m.Routes[:2]
	p := PlanPoolRoutes(m, pairCore())
	got := actions(p)
	if got["198.51.100.0/26"] != ActionOK || got["198.51.100.64/26"] != ActionOK || got["198.51.100.128/26"] != ActionAdd {
		t.Fatalf("actions %v", got)
	}
	r := p.Model.Routes[2]
	if !r.Recursive || r.Gateway != "203.0.113.33" || r.Interface != "ens19" || !strings.HasPrefix(r.Description, PoolRouteMarker) {
		t.Errorf("added route %+v", r)
	}
	if p.Model.Routes[0].Recursive || p.Model.Routes[1].Gateway != "192.0.2.229" {
		t.Errorf("operator routes changed: %+v", p.Model.Routes[:2])
	}
	// A pool the core dropped: only a marked fallback goes.
	c := pairCore()
	c.Pools = c.Pools[:2]
	q := PlanPoolRoutes(p.Model, c)
	if actions(q)["198.51.100.128/26"] != ActionRemove || len(q.Model.Routes) != 2 {
		t.Errorf("removal: %v", q.Changes)
	}
}

func TestPlanPairManualPeers(t *testing.T) {
	note := func(p PoolRoutePlan, addr string) string {
		for _, c := range p.Peers {
			if c.Address == addr {
				return c.Action + ": " + c.Note
			}
		}
		return ""
	}
	// A password can't be copied.
	m := pairModel()
	m.Routing.BGP.Neighbors[0].Auth, m.Routing.BGP.Neighbors[0].PasswordSet = network.AuthMD5, true
	if n := note(PlanPoolRoutes(m, pairCore()), "203.0.113.130"); !strings.HasPrefix(n, PeerManual+": ") || !strings.Contains(n, "TCP-MD5") {
		t.Errorf("md5: %q", n)
	}
	// No neighbor of the core to copy.
	m = pairModel()
	m.Routing.BGP.Neighbors[0].RemoteASN = 64999
	m.Routing.BGP.Neighbors[0].Address = "192.0.2.1"
	p := PlanPoolRoutes(m, pairCore())
	if n := note(p, "203.0.113.47"); !strings.HasPrefix(n, PeerManual) || !strings.Contains(n, "no settings to copy") {
		t.Errorf("no template: %q", n)
	}
	if p.InSync {
		t.Error("a manual peer is not in sync")
	}
	// BGP off.
	m = pairModel()
	m.Routing.BGP = nil
	if n := note(PlanPoolRoutes(m, pairCore()), "203.0.113.130"); !strings.Contains(n, "BGP is off") {
		t.Errorf("bgp off: %q", n)
	}
}

// A single core announcing over BGP: as before, nothing for the routes;
// its one speaker is checked.
func TestPlanSingleBGPCore(t *testing.T) {
	c := pairCore()
	c.NextHopFloating = false
	c.Peers = []CorePeer{{Address: "203.0.113.47", Role: "single"}}
	p := PlanPoolRoutes(pairModel(), c)
	if p.Pair || !p.InSync || p.Changed || len(p.Changes) != 0 || !strings.Contains(strings.Join(p.Notes, " "), "Nothing is proposed") {
		t.Errorf("plan %+v", p)
	}
	// An older core: no peers at all, same answer.
	c.Peers = nil
	if p := PlanPoolRoutes(pairModel(), c); !p.InSync || len(p.Peers) != 0 {
		t.Errorf("older core: %+v", p.Peers)
	}
}

func TestValidateCoreRoutingPeers(t *testing.T) {
	c := pairCore()
	if err := ValidateCoreRouting(c); err != nil {
		t.Fatal(err)
	}
	c.Peers = append(c.Peers, CorePeer{Address: "203.0.113.47"})
	if err := ValidateCoreRouting(c); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("duplicate: %v", err)
	}
	c = pairCore()
	c.Peers[0].Node = "c"
	if err := ValidateCoreRouting(c); err == nil {
		t.Error("node c accepted")
	}
	c = pairCore()
	c.Peers[0].Address = "core-a"
	if err := ValidateCoreRouting(c); err == nil {
		t.Error("a name accepted as an address")
	}
}

func TestRoutingNotesCorePair(t *testing.T) {
	r := UERouting{CorePair: true, CorePeers: pairCore().Peers, ASN: 65010,
		Pools:     []PoolRoute{{Pool: "198.51.100.0/26", Source: "learned-with-fallback", Static: "203.0.113.33", Recursive: true, Live: "bgp", Via: "192.0.2.229"}},
		Neighbors: []BGPPeer{{Address: "203.0.113.47", RemoteASN: 65030, State: "Established", Received: 3, Accepted: 3, CoreNode: "a", CoreRole: "active"}}}
	notes := strings.Join(routingNotes(r), "\n")
	for _, want := range []string{
		"resolved through the routing table",
		"only its active node announces the UE pools",
		"no BGP neighbor for the core's node b (core-b) (203.0.113.130)",
		"203.0.113.47 (the core's node a, active)",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}
}
