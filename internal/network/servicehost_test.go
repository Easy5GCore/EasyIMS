package network

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func svcAddrs() []ServiceAddr {
	return []ServiceAddr{
		{Address: "10.100.0.1", Label: "P-CSCF"},
		{Address: "10.100.0.2", Label: "RTP media"},
		{Address: "10.100.0.3", Label: "Ut"},
	}
}

// plainModel has no routing and no dummy.
func plainModel() Model {
	m := rtBase()
	m.Interfaces = slices.DeleteFunc(m.Interfaces, func(f Interface) bool { return f.Name == "ims0" })
	return m
}

func TestServiceHostNoRouting(t *testing.T) {
	p := PlanServiceHost(plainModel(), svcAddrs(), nil)
	if !p.Changed || !p.NewInterface || p.Interface != "ims0" {
		t.Fatalf("want a new ims0: %+v", p)
	}
	if !p.NoRouting || p.Routing != "none" || len(p.Announce) != 0 {
		t.Fatalf("no routing must be said, with no announcements: %+v", p)
	}
	f := p.Model.Find("ims0")
	if f == nil || f.Kind != KindDummy || !f.Enabled || !reflect.DeepEqual(f.Addresses, []string{"10.100.0.1/32", "10.100.0.2/32", "10.100.0.3/32"}) {
		t.Fatalf("dummy: %+v", f)
	}
	if len(p.Problems) != 0 {
		t.Fatalf("problems: %v", p.Problems)
	}
	if p.Model.Routing != nil {
		t.Fatal("routing must stay absent")
	}
	joined := strings.Join(p.Notes, " ")
	if !strings.Contains(joined, "static routes") {
		t.Fatalf("notes must say static routes are needed: %v", p.Notes)
	}
}

func TestServiceHostOSPF(t *testing.T) {
	m := plainModel()
	m.Routing = &Routing{RouterID: "10.0.100.2", Transits: []Transit{{Interface: "vlan100", OSPF: ospfLink()}}, OSPF: &OSPF{}}
	p := PlanServiceHost(m, svcAddrs(), nil)
	if p.Routing != "ospf" || p.NoRouting || len(p.Announce) != 3 {
		t.Fatalf("%+v", p)
	}
	for _, a := range p.Model.Routing.Advertise {
		if a.Kind != AdvServiceAddress || a.Interface != "ims0" || !reflect.DeepEqual(a.Via, []string{ProtoOSPF}) {
			t.Fatalf("announcement: %+v", a)
		}
	}
	if len(p.Problems) != 0 {
		t.Fatalf("the derived model must validate: %v", p.Problems)
	}
}

func TestServiceHostBGP(t *testing.T) {
	m := plainModel()
	m.Routing = &Routing{Transits: []Transit{{Interface: "vlan100"}}, BGP: &BGP{ASN: 64512, Neighbors: []Neighbor{neighbor("10.0.100.1", 65001)}}, Import: ImportPolicy{Preset: ImportDefaultAndPool}}
	p := PlanServiceHost(m, svcAddrs(), nil)
	if p.Routing != "bgp" || len(p.Announce) != 3 || !reflect.DeepEqual(p.Announce[0].Via, []string{ProtoBGP}) {
		t.Fatalf("%+v", p)
	}
	if len(p.Problems) != 0 {
		t.Fatalf("problems: %v", p.Problems)
	}
}

func TestServiceHostBGPWithoutIPv4NeighborIsNotRouted(t *testing.T) {
	m := plainModel()
	m.Routing = &Routing{Transits: []Transit{{Interface: "vlan100"}}, BGP: &BGP{ASN: 64512}}
	p := PlanServiceHost(m, svcAddrs(), nil)
	if !p.NoRouting || len(p.Announce) != 0 {
		t.Fatalf("%+v", p)
	}
}

func TestServiceHostBoth(t *testing.T) {
	m := rtFixtureFor(t, "ospf-and-bgp")
	p := PlanServiceHost(m, []ServiceAddr{{Address: "10.250.0.1"}, {Address: "10.250.0.9", Label: "Ut"}}, nil)
	// 10.250.0.1 is already announced over both: untouched. 10.250.0.9 is new.
	if len(p.Announce) != 2 || p.Announce[0].New || !p.Announce[1].New {
		t.Fatalf("%+v", p.Announce)
	}
	if !reflect.DeepEqual(p.Announce[1].Via, []string{ProtoBGP, ProtoOSPF}) {
		t.Fatalf("via: %v", p.Announce[1].Via)
	}
	if p.NewInterface || p.Interface != "ims0" {
		t.Fatalf("must reuse ims0: %+v", p)
	}
	if len(p.Problems) != 0 {
		t.Fatalf("problems: %v", p.Problems)
	}
}

func rtFixtureFor(t *testing.T, name string) Model {
	t.Helper()
	m, ok := routingFixtures()[name]
	if !ok {
		t.Fatalf("no fixture %s", name)
	}
	return m
}

func TestServiceHostIdempotent(t *testing.T) {
	for _, fx := range []string{"ospf-only", "bgp-only", "ospf-and-bgp"} {
		m := rtFixtureFor(t, fx)
		first := PlanServiceHost(m, svcAddrs(), nil)
		if !first.Changed || len(first.Problems) != 0 {
			t.Fatalf("%s first: %+v", fx, first)
		}
		second := PlanServiceHost(first.Model, svcAddrs(), nil)
		if second.Changed || second.NewInterface {
			t.Fatalf("%s: running the plan again must change nothing: %+v", fx, second)
		}
		if !reflect.DeepEqual(second.Model, first.Model) {
			t.Fatalf("%s: model changed on the second run", fx)
		}
		for _, a := range second.Addresses {
			if a.New {
				t.Fatalf("%s: address recreated: %+v", fx, a)
			}
		}
	}
	// No routing too.
	first := PlanServiceHost(plainModel(), svcAddrs(), nil)
	if second := PlanServiceHost(first.Model, svcAddrs(), nil); second.Changed || !reflect.DeepEqual(second.Model, first.Model) {
		t.Fatalf("no-routing second run changed: %+v", second)
	}
}

func TestServiceHostDoesNotMutateInput(t *testing.T) {
	m := rtFixtureFor(t, "ospf-only")
	before := cloneModel(m)
	PlanServiceHost(m, svcAddrs(), nil)
	if !reflect.DeepEqual(cloneModel(m), before) {
		t.Fatal("the input model was edited")
	}
}

func TestServiceHostLeavesExistingAnnouncement(t *testing.T) {
	m := rtFixtureFor(t, "ospf-and-bgp")
	m.Routing.Advertise[0].Via = []string{ProtoOSPF}
	p := PlanServiceHost(m, []ServiceAddr{{Address: "10.250.0.1"}}, nil)
	if p.Changed || len(p.Announce) != 1 || p.Announce[0].New || !reflect.DeepEqual(p.Announce[0].Via, []string{ProtoOSPF}) {
		t.Fatalf("an existing announcement is never changed: %+v", p.Announce)
	}
	if !reflect.DeepEqual(p.Model.Routing.Advertise[0].Via, []string{ProtoOSPF}) {
		t.Fatalf("model changed: %v", p.Model.Routing.Advertise[0].Via)
	}
}

func TestServiceHostNewFollowsExistingPractice(t *testing.T) {
	// OSPF and BGP are both set up, but the existing service addresses are
	// announced over OSPF only: a new one follows them.
	m := rtFixtureFor(t, "ospf-and-bgp")
	for i := range m.Routing.Advertise {
		if m.Routing.Advertise[i].Kind == AdvServiceAddress {
			m.Routing.Advertise[i].Via = []string{ProtoOSPF}
		}
	}
	p := PlanServiceHost(m, []ServiceAddr{{Address: "10.250.0.9"}}, nil)
	if len(p.Announce) != 1 || !p.Announce[0].New || !reflect.DeepEqual(p.Announce[0].Via, []string{ProtoOSPF}) {
		t.Fatalf("%+v", p.Announce)
	}
	if len(p.Notes) != 0 {
		t.Fatalf("no note when following existing announcements: %v", p.Notes)
	}
}

func TestServiceHostBothWithoutPracticeUsesOSPF(t *testing.T) {
	m := rtFixtureFor(t, "ospf-and-bgp")
	var keep []Advertised
	for _, a := range m.Routing.Advertise {
		if a.Kind != AdvServiceAddress {
			keep = append(keep, a)
		}
	}
	m.Routing.Advertise = keep
	p := PlanServiceHost(m, []ServiceAddr{{Address: "10.250.0.9"}}, nil)
	if len(p.Announce) != 1 || !reflect.DeepEqual(p.Announce[0].Via, []string{ProtoOSPF}) {
		t.Fatalf("%+v", p.Announce)
	}
	if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "OSPF only") {
		t.Fatalf("notes: %v", p.Notes)
	}
}

func TestServiceHostOtherInterfaceAndOutside(t *testing.T) {
	m := plainModel()
	onEth0, _, _ := strings.Cut(m.Find("eth0").Addresses[0], "/")
	p := PlanServiceHost(m, []ServiceAddr{{Address: onEth0}, {Address: "10.100.0.5"}}, map[string]bool{"10.100.0.5": true})
	if p.Changed || len(p.Notes) < 2 {
		t.Fatalf("an address already on eth0 or outside the model is never added: %+v", p)
	}
	if p.Model.Find("ims0") != nil {
		t.Fatal("no interface needed")
	}
}

func TestServiceHostNameTakenByNonDummy(t *testing.T) {
	m := plainModel()
	m.Interfaces = append(m.Interfaces, Interface{Name: "ims0", Kind: KindVLAN, Parent: "eth1", VLANID: 200, Enabled: true})
	p := PlanServiceHost(m, svcAddrs(), nil)
	if p.Interface != "ims1" || !p.NewInterface {
		t.Fatalf("%+v", p)
	}
}

func TestServiceHostBadAddress(t *testing.T) {
	p := PlanServiceHost(plainModel(), []ServiceAddr{{Address: "nope"}}, nil)
	if len(p.Problems) == 0 || p.Changed {
		t.Fatalf("%+v", p)
	}
}
