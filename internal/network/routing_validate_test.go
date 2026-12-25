package network

import (
	"strings"
	"testing"
)

func TestRoutingFixturesValid(t *testing.T) {
	for name, m := range routingFixtures() {
		if p := m.Validate(); len(p) > 0 {
			t.Errorf("%s: %v", name, p)
		}
	}
}

func TestRoutingValidation(t *testing.T) {
	cases := []struct {
		name, base string
		mut        func(m *Model)
		want       string
	}{
		{"no protocol", "bgp-only", func(m *Model) { m.Routing.BGP = nil }, "turn on OSPF or BGP"},
		{"router id not v4", "ospf-only", func(m *Model) { m.Routing.RouterID = "2001:db8::1" }, "is not an IPv4 address"},
		{"router id zero", "ospf-only", func(m *Model) { m.Routing.RouterID = "0.0.0.0" }, "can't be a router ID"},
		{"transit unmanaged", "bgp-only", func(m *Model) { m.Routing.Transits[0].Interface = "eth9" }, "is not a managed interface"},
		{"transit dummy", "bgp-only", func(m *Model) { m.Routing.Transits = append(m.Routing.Transits, Transit{Interface: "ims0"}) }, "a transit must be an ethernet, bond or VLAN"},
		{"transit dhcp", "bgp-only", func(m *Model) { m.Interfaces[2].DHCP4 = true }, "DHCP isn't allowed on a transit"},
		{"transit RA with OSPFv3", "dual-stack", func(m *Model) { m.Interfaces[2].AcceptRA = true }, "IPv6 routing (OSPFv3 or an IPv6 BGP neighbor) needs a static IPv6 address"},
		{"transit DHCPv6 with an IPv6 neighbor", "dual-stack", func(m *Model) {
			m.Routing.OSPF.IPv6 = false
			m.Interfaces[2].DHCP6 = true
		}, "IPv6 routing (OSPFv3 or an IPv6 BGP neighbor) needs a static IPv6 address"},
		{"ospf area", "ospf-only", func(m *Model) { m.Routing.Transits[0].OSPF.Area = "0.0.0.300" }, "is not an area ID"},
		{"dead vs hello", "ospf-only", func(m *Model) { m.Routing.Transits[0].OSPF.Hello, m.Routing.Transits[0].OSPF.Dead = 10, 10 }, "must be longer than the hello"},
		{"ospf priority", "ospf-md5-mgmt-transit", func(m *Model) { m.Routing.Transits[0].OSPF.Priority = 256 }, "priority must be 0-255"},
		{"md5 length", "ospf-md5-mgmt-transit", func(m *Model) { m.Routing.Transits[0].OSPF.Key = "12345678901234567" }, "at most 16 characters"},
		{"key spaces", "ospf-only", func(m *Model) { m.Routing.Transits[0].OSPF.Key = "a b" }, "can't contain spaces"},
		{"ospf link without ospf", "ospf-only", func(m *Model) {
			m.Routing.OSPF = nil
			m.Routing.BGP = &BGP{ASN: 65010, Neighbors: []Neighbor{neighbor("10.0.100.1", 65001)}}
		}, "OSPF is off"},
		{"as_trans", "bgp-only", func(m *Model) { m.Routing.BGP.ASN = 23456 }, "AS_TRANS"},
		{"neighbor off-link", "bgp-only", func(m *Model) { m.Routing.BGP.Neighbors[0].Address = "203.0.113.1" }, "set multihop and an update source"},
		{"neighbor self", "bgp-only", func(m *Model) { m.Routing.BGP.Neighbors[0].Address = "10.0.100.2" }, "this host's own address"},
		{"multihop no source", "bgp-multihop-ibgp", func(m *Model) { m.Routing.BGP.Neighbors[0].UpdateSource = "" }, "needs an update source"},
		{"update source foreign", "bgp-multihop-ibgp", func(m *Model) { m.Routing.BGP.Neighbors[0].UpdateSource = "10.9.9.9" }, "is not an address of this host"},
		{"keepalive vs hold", "bgp-only", func(m *Model) { m.Routing.BGP.Neighbors[0].Keepalive, m.Routing.BGP.Neighbors[0].Hold = 60, 90 }, "at most a third"},
		{"password spaces", "bgp-only", func(m *Model) {
			m.Routing.BGP.Neighbors[0].Auth = AuthMD5
			m.Routing.BGP.Neighbors[0].Password = "a b"
		}, "can't contain spaces"},
		{"advertise host bits", "bgp-only", func(m *Model) { m.Routing.Advertise[0].Prefix = "10.250.0.1/24" }, "has host bits set"},
		{"advertise default", "bgp-only", func(m *Model) {
			m.Routing.Advertise[0] = Advertised{Prefix: "0.0.0.0/0", Kind: AdvCustom, Anchor: true, Via: []string{ProtoBGP}}
		}, "can't be announced"},
		{"neighbor import preset", "bgp-only", func(m *Model) { m.Routing.BGP.Neighbors[0].Import = &ImportPolicy{Preset: "bogus"} }, `routing: neighbor 10.0.100.1: unknown import preset "bogus"`},
		{"neighbor import custom empty", "bgp-only", func(m *Model) { m.Routing.BGP.Neighbors[0].Import = &ImportPolicy{Preset: ImportCustom} }, "neighbor 10.0.100.1: the custom import list is empty"},
		{"neighbor import pools both ways", "bgp-only", func(m *Model) {
			m.Routing.BGP.Neighbors[0].Import = &ImportPolicy{Preset: ImportUEPools, RejectUEPools: true}
		}, "neighbor 10.0.100.1: the import preset accepts the UE pools while 'never learn the UE pools' is on"},
		{"neighbor import pools none declared", "bgp-only", func(m *Model) {
			m.Routes, m.Firewall.UEPools = nil, nil
			m.Routing.Import = ImportPolicy{Preset: ImportAll}
			m.Routing.BGP.Neighbors[0].Import = &ImportPolicy{Preset: ImportUEPools}
		}, "accepts only the UE pools, but no UE pool of its address family is declared"},
		{"advertise ue pool", "bgp-only", func(m *Model) {
			m.Routing.Advertise[0] = Advertised{Prefix: "10.45.0.0/16", Kind: AdvCustom, Anchor: true, Via: []string{ProtoBGP}}
		}, "UE pools are learned, never announced"},
		{"service address not on iface", "bgp-only", func(m *Model) { m.Routing.Advertise[0].Prefix = "10.250.0.9/32" }, "is not an address on ims0"},
		{"service address not /32", "bgp-only", func(m *Model) { m.Routing.Advertise[0].Prefix = "10.250.0.0/31" }, "is not an address on ims0"},
		{"ospf custom without anchor", "ospf-and-bgp", func(m *Model) { m.Routing.Advertise[2].Anchor = false }, "only with a discard route"},
		{"ospf6 all or none", "dual-stack", func(m *Model) {
			m.Interfaces[3].Addresses = append(m.Interfaces[3].Addresses, "2001:db8:250::2/128")
		}, "announce all 2 of them over OSPF, or none"},
		{"import custom empty", "bgp-only", func(m *Model) { m.Routing.Import = ImportPolicy{Preset: ImportCustom} }, "custom import list is empty"},
		{"import custom bad", "bgp-only", func(m *Model) {
			m.Routing.Import = ImportPolicy{Preset: ImportCustom, Accept: []string{"10.0.0.0/8 le 4"}}
		}, "routing: import:"},
		{"import reject bad", "bgp-only", func(m *Model) {
			m.Routing.Import.Reject = []string{"10.46.0.1/24 le 32"}
		}, "routing: import reject list:"},
		{"reject UE pools with a pool preset", "bgp-only", func(m *Model) {
			m.Routing.Import = ImportPolicy{Preset: ImportUEPools, RejectUEPools: true}
		}, "accepts the UE pools while 'never learn the UE pools' is on"},
		{"reject UE pools without pools", "ospf-only", func(m *Model) {
			m.Routes = nil
			if m.Firewall != nil {
				m.Firewall.UEPools = nil
			}
			m.Routing.Import.RejectUEPools = true
		}, "no UE pool is declared"},
		{"learned pool rejected", "bgp-only", func(m *Model) {
			m.Routing.Import = ImportPolicy{Preset: ImportAll, RejectUEPools: true}
			m.Routes[0].Source = SourceLearned
		}, "no import policy accepts it"},
		{"learned pool in the reject list", "bgp-only", func(m *Model) {
			m.Routing.Import = ImportPolicy{Preset: ImportAll, Reject: []string{"10.45.0.0/16 le 32"}}
			m.Routes[0].Source = SourceLearnedFallback
		}, "no import policy accepts it"},
		{"prefer learned default but default rejected", "bgp-only", func(m *Model) {
			m.Routing.Import = ImportPolicy{Preset: ImportAll, PreferLearnedDefault: true, Reject: []string{"0.0.0.0/0"}}
		}, "needs an import policy that accepts the default"},
		{"prefer learned default without default", "bgp-only", func(m *Model) { m.Routing.Import = ImportPolicy{Preset: ImportUEPools, PreferLearnedDefault: true} }, "needs an import policy that accepts the default"},
		{"learned pool not accepted", "bgp-only", func(m *Model) {
			m.Routing.Import = ImportPolicy{Preset: ImportDefaultOnly}
			m.Routes[0].Source = SourceLearned
		}, "no import policy accepts it"},
		{"learned pool without routing", "bgp-only", func(m *Model) {
			m.Routes[0].Source = SourceLearned
			m.Routing = nil
		}, "learned"},
		{"advanced address", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "interface vlan100\n ip address 10.9.9.9/24\nexit" }, "Advanced line 2"},
		{"advanced password", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "router bgp 65010\n neighbor 10.0.100.1 password x\nexit" }, "Advanced line 2"},
		{"advanced other asn", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "router bgp 65011\nexit" }, "must use the local AS"},
		{"advanced shutdown", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "interface vlan100\n shutdown\nexit" }, "networkd owns links"},
		// The snippet can't weaken the guard or announce more (L12, live).
		{"advanced guard bypass", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "route-map EASYIMS-IN permit 1\nexit" }, "are reserved"},
		{"advanced guard list", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "no ip prefix-list EASYIMS-GUARD-V4" }, "are reserved"},
		{"advanced inbound map", "advanced-snippet", func(m *Model) {
			m.Routing.Advanced = "router bgp 65010\n neighbor 10.0.100.1 route-map OPEN in\nexit"
		}, "import and export route-maps are EasyIMS's"},
		{"advanced default originate", "advanced-snippet", func(m *Model) {
			m.Routing.Advanced = "router bgp 65010\n address-family ipv4 unicast\n  neighbor 10.0.100.1 default-originate\n exit-address-family\nexit"
		}, "import and export route-maps are EasyIMS's"},
		{"advanced max-prefix", "advanced-snippet", func(m *Model) {
			m.Routing.Advanced = "router bgp 65010\n address-family ipv4 unicast\n  no neighbor 10.0.100.1 maximum-prefix 1000\n exit-address-family\nexit"
		}, "max-prefix limit is a neighbor setting"},
		{"advanced zebra filter", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "no ip protocol ospf route-map EASYIMS-IN" }, "zebra's import filter"},
		{"advanced redistribute", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "router ospf\n redistribute connected\nexit" }, "announces only its Advertised networks"},
		{"advanced bgp network", "advanced-snippet", func(m *Model) {
			m.Routing.Advanced = "router bgp 65010\n address-family ipv4 unicast\n  network 198.51.100.0/24\n exit-address-family\nexit"
		}, "announce prefixes under Advertised networks"},
		{"advanced max-metric", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "router ospf\n no max-metric router-lsa administrative\nexit" }, "max-metric keeps neighbors"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := routingFixtures()[c.base]
			c.mut(&m)
			m.Normalize()
			p := m.Validate()
			if !strings.Contains(strings.Join(p, "\n"), c.want) {
				t.Errorf("want a problem with %q, got %q", c.want, p)
			}
		})
	}
}

// TestTransitAcceptsRAForIPv4Routing: IPv4-only routing may use a link that
// also takes IPv6 router advertisements, such as a management interface
// (found live on the dev VM: its eth0 has SLAAC).
func TestTransitAcceptsRAForIPv4Routing(t *testing.T) {
	for _, base := range []string{"ospf-only", "bgp-only", "ospf-and-bgp"} {
		m := routingFixtures()[base]
		for i := range m.Interfaces {
			if m.Routing.IsTransit(m.Interfaces[i].Name) {
				m.Interfaces[i].AcceptRA = true
			}
		}
		m.Normalize()
		for _, p := range m.Validate() {
			if strings.Contains(p, "IPv6") || strings.Contains(p, "DHCP") {
				t.Errorf("%s: unexpected problem %q", base, p)
			}
		}
	}
}

func TestPinRouterID(t *testing.T) {
	fx := routingFixtures()
	// The fixture's automatic ID is its advertised /32.
	old := fx["ospf-and-bgp"]
	old.Routing.RouterID = ""
	want := old.ResolvedRouterID()
	if want == "" {
		t.Fatal("fixture has no automatic router ID")
	}
	// Withdrawing every advertised prefix keeps the ID while the host
	// still has the address.
	m := routingFixtures()["ospf-and-bgp"]
	m.Routing.RouterID = ""
	m.Routing.Advertise = nil
	m.PinRouterID(old)
	if m.Routing.RouterID != want {
		t.Errorf("kept: got %q, want %q", m.Routing.RouterID, want)
	}
	// First setup (no routing in force): resolved from the new model.
	m = routingFixtures()["ospf-and-bgp"]
	m.Routing.RouterID = ""
	m.PinRouterID(Model{})
	if m.Routing.RouterID != want {
		t.Errorf("first: got %q, want %q", m.Routing.RouterID, want)
	}
	// An explicit ID is never changed.
	m = routingFixtures()["ospf-and-bgp"]
	m.Routing.RouterID = "192.0.2.9"
	m.PinRouterID(old)
	if m.Routing.RouterID != "192.0.2.9" {
		t.Errorf("explicit: got %q", m.Routing.RouterID)
	}
}
