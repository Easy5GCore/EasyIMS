package network

import (
	"strings"
	"testing"
)

func l2Model() Model {
	return Model{
		Interfaces: []Interface{{Name: "ens19", Kind: KindEthernet, Enabled: true, Addresses: []string{"10.10.50.10/24"}, Gateway4: "10.10.50.254"}},
		Routes: []Route{
			{Destination: "10.45.0.0/16", Gateway: "10.10.50.40", Interface: "ens19", Purpose: PurposeUEPool, Source: "static"},
			{Destination: "192.168.0.0/16", Gateway: "10.10.50.254", Interface: "ens19"},
		},
	}
}

func TestPlanServiceHostL2PutsAddressesWithSubnetPrefix(t *testing.T) {
	addrs := []ServiceAddr{{Address: "10.10.50.30"}, {Address: "10.10.50.31"}, {Address: "10.10.50.30"}}
	p := PlanServiceHostL2(l2Model(), "ens19", 24, addrs, nil)
	if !p.Changed || len(p.Problems) > 0 {
		t.Fatalf("changed=%v problems=%v", p.Changed, p.Problems)
	}
	f := p.Model.Find("ens19")
	got := strings.Join(f.Addresses, ",")
	if got != "10.10.50.10/24,10.10.50.30/24,10.10.50.31/24" {
		t.Errorf("addresses = %s", got)
	}
	if len(p.Addresses) != 2 || !p.Addresses[0].New || p.Addresses[0].Address != "10.10.50.30/24" {
		t.Errorf("plan addresses %+v", p.Addresses)
	}
	if len(p.Model.Interfaces) != 1 {
		t.Error("an L2 plan creates no interface")
	}
	// The input model is untouched, and a second run changes nothing.
	if len(l2Model().Interfaces[0].Addresses) != 1 {
		t.Error("input changed")
	}
	again := PlanServiceHostL2(p.Model, "ens19", 24, addrs, nil)
	if again.Changed {
		t.Error("second run should change nothing")
	}
}

func TestPlanServiceHostL2UERoutesAndProblems(t *testing.T) {
	p := PlanServiceHostL2(l2Model(), "ens19", 24, []ServiceAddr{{Address: "10.10.50.30"}}, nil)
	if len(p.UERoutes) != 1 || p.UERoutes[0].Destination != "10.45.0.0/16" || p.UERoutes[0].Gateway != "10.10.50.40" {
		t.Errorf("ue routes %+v: want only the static pool route", p.UERoutes)
	}
	if q := PlanServiceHostL2(l2Model(), "ens99", 24, []ServiceAddr{{Address: "10.10.50.30"}}, nil); len(q.Problems) == 0 || q.Changed {
		t.Errorf("an unmanaged interface is a problem: %+v", q)
	}
	if q := PlanServiceHostL2(l2Model(), "ens19", 24, []ServiceAddr{{Address: "nope"}}, nil); len(q.Problems) == 0 {
		t.Error("a bad address is a problem")
	}
	q := PlanServiceHostL2(l2Model(), "ens19", 24, []ServiceAddr{{Address: "10.10.50.30"}}, map[string]bool{"10.10.50.30": true})
	if q.Changed || len(q.Notes) == 0 {
		t.Errorf("an address on an unmanaged link is not added: %+v", q)
	}
}
