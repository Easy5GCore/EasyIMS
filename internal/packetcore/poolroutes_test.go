package packetcore

import (
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/network"
)

func poolModel() network.Model {
	m := network.Model{
		Interfaces: []network.Interface{{Name: "ens18", Kind: "ethernet", Enabled: true, Addresses: []string{"10.10.51.10/24"}, Gateway4: "10.10.51.1"}},
		Routes:     []network.Route{},
	}
	m.Normalize()
	return m
}

func l2Core() CoreRouting {
	return CoreRouting{Mode: "l2", NextHop: "10.10.51.33", Pools: []string{"10.45.0.0/24", "10.46.0.0/24", "10.47.0.0/24"}}
}

func actions(p PoolRoutePlan) map[string]string {
	out := map[string]string{}
	for _, c := range p.Changes {
		out[c.Pool] = c.Action
	}
	return out
}

func TestPlanL2OnLink(t *testing.T) {
	p := PlanPoolRoutes(poolModel(), l2Core())
	if !p.Needed || p.Reach != ReachOnLink || !p.Changed || p.InSync || len(p.Problems) != 0 {
		t.Fatalf("plan %+v", p)
	}
	if len(p.Model.Routes) != 3 || len(p.RouterNeeds) != 0 {
		t.Fatalf("routes %v needs %v", p.Model.Routes, p.RouterNeeds)
	}
	for _, r := range p.Model.Routes {
		if r.Gateway != "10.10.51.33" || r.Interface != "ens18" || r.Purpose != network.PurposeUEPool || (r.Source != "static" && r.Source != "") {
			t.Errorf("route %+v", r)
		}
	}
	// A second plan on the result changes nothing.
	if q := PlanPoolRoutes(p.Model, l2Core()); !q.InSync || q.Changed || len(q.Model.Routes) != 3 {
		t.Errorf("second plan %+v", q)
	}
}

func TestPlanL3WithoutBGPViaGateway(t *testing.T) {
	c := CoreRouting{Mode: "l3", NextHop: "203.0.113.101", Pools: []string{"198.51.100.128/26"}}
	p := PlanPoolRoutes(poolModel(), c)
	if p.Reach != ReachGateway || len(p.Model.Routes) != 1 || p.Model.Routes[0].Gateway != "10.10.51.1" {
		t.Fatalf("plan %+v", p)
	}
	if len(p.RouterNeeds) != 1 || p.RouterNeeds[0].NextHop != "203.0.113.101" || p.RouterNeeds[0].Pool != "198.51.100.128/26" {
		t.Errorf("router needs %v", p.RouterNeeds)
	}
}

func TestPlanDefaultRouteOnly(t *testing.T) {
	m := poolModel()
	m.Interfaces[0].Gateway4 = ""
	m.Interfaces[0].DHCP4 = false
	c := CoreRouting{Mode: "l3", NextHop: "203.0.113.101", Pools: []string{"198.51.100.128/26"}}
	p := PlanPoolRoutes(m, c)
	if p.Reach != ReachDefault || p.Changed || len(p.Model.Routes) != 0 || len(p.RouterNeeds) != 1 {
		t.Fatalf("plan %+v", p)
	}
	if !strings.Contains(strings.Join(p.Notes, " "), "default route") {
		t.Errorf("notes %v", p.Notes)
	}
}

func TestPlanL3WithBGPProposesNothing(t *testing.T) {
	c := l2Core()
	c.Mode, c.AnnouncesBGP = "l3", true
	p := PlanPoolRoutes(poolModel(), c)
	if p.Needed || !p.InSync || p.Changed || len(p.Changes) != 0 || len(p.Model.Routes) != 0 || len(p.RouterNeeds) != 0 {
		t.Fatalf("plan %+v", p)
	}
}

func TestPlanPoolAddedAndRemoved(t *testing.T) {
	first := PlanPoolRoutes(poolModel(), l2Core())
	c := l2Core()
	c.Pools = []string{"10.45.0.0/24", "10.46.0.0/24", "10.48.0.0/24"} // xcap gone, a new pool
	p := PlanPoolRoutes(first.Model, c)
	a := actions(p)
	if a["10.45.0.0/24"] != ActionOK || a["10.46.0.0/24"] != ActionOK || a["10.47.0.0/24"] != ActionRemove || a["10.48.0.0/24"] != ActionAdd {
		t.Fatalf("actions %v", a)
	}
	if p.InSync || !p.Changed || len(p.Model.Routes) != 3 {
		t.Errorf("plan %+v", p)
	}
	for _, r := range p.Model.Routes {
		if r.Destination == "10.47.0.0/24" {
			t.Error("removed pool still routed")
		}
	}
}

func TestPlanUPFAddressChangedUpdates(t *testing.T) {
	first := PlanPoolRoutes(poolModel(), l2Core())
	c := l2Core()
	c.NextHop = "10.10.51.34"
	p := PlanPoolRoutes(first.Model, c)
	for pool, a := range actions(p) {
		if a != ActionUpdate {
			t.Errorf("%s: %s", pool, a)
		}
	}
	for _, r := range p.Model.Routes {
		if r.Gateway != "10.10.51.34" {
			t.Errorf("route %+v", r)
		}
	}
	if len(p.Model.Routes) != 3 {
		t.Errorf("routes %d", len(p.Model.Routes))
	}
}

func TestPlanNoDuplicateOfManualRoute(t *testing.T) {
	m := poolModel()
	m.Routes = []network.Route{
		{Destination: "10.45.0.0/24", Gateway: "10.10.51.33", Interface: "ens18", Purpose: network.PurposeUEPool, Source: "static", Description: "by hand"},
		{Destination: "10.46.0.0/24", Gateway: "10.10.51.33", Interface: "ens18"},                                 // plain static route
		{Destination: "10.47.0.0/24", Gateway: "10.10.51.99", Interface: "ens18", Purpose: network.PurposeUEPool}, // hand-made, other hop
	}
	m.Normalize()
	p := PlanPoolRoutes(m, l2Core())
	if len(p.Model.Routes) != 3 || p.Changed || !p.InSync {
		t.Fatalf("routes %v plan %+v", p.Model.Routes, p)
	}
	if p.Model.Routes[2].Gateway != "10.10.51.99" {
		t.Error("a hand-made route was rewritten")
	}
}

func TestPlanLeavesHandMadeRoutesWhenPoolGone(t *testing.T) {
	m := poolModel()
	m.Routes = []network.Route{{Destination: "10.99.0.0/24", Gateway: "10.10.51.33", Interface: "ens18", Purpose: network.PurposeUEPool, Source: "static", Description: "by hand"}}
	m.Normalize()
	p := PlanPoolRoutes(m, l2Core())
	if a := actions(p)["10.99.0.0/24"]; a != "" {
		t.Errorf("a hand-made route is in the plan: %s", a)
	}
	found := false
	for _, r := range p.Model.Routes {
		found = found || r.Destination == "10.99.0.0/24"
	}
	if !found {
		t.Error("hand-made route removed")
	}
}

func TestPlanNoUPFAddress(t *testing.T) {
	c := l2Core()
	c.NextHop = ""
	p := PlanPoolRoutes(poolModel(), c)
	if len(p.Problems) != 1 || p.Changed {
		t.Errorf("plan %+v", p)
	}
}

func TestValidateCoreRouting(t *testing.T) {
	ok := l2Core()
	if err := ValidateCoreRouting(ok); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]CoreRouting{
		"mode": {Mode: "l4"}, "hop": {Mode: "l2", NextHop: "nope"}, "pool": {Mode: "l2", Pools: []string{"10.1.0.0"}},
	} {
		if ValidateCoreRouting(c) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
