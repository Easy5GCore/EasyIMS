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
		{"transit dhcp", "bgp-only", func(m *Model) { m.Interfaces[2].DHCP4 = true }, "DHCP and router advertisements aren't allowed on a transit"},
		{"ospf area", "ospf-only", func(m *Model) { m.Routing.Transits[0].OSPF.Area = "0.0.0.300" }, "is not an area ID"},
		{"dead vs hello", "ospf-only", func(m *Model) { m.Routing.Transits[0].OSPF.Hello, m.Routing.Transits[0].OSPF.Dead = 10, 10 }, "must be longer than the hello"},
		{"md5 length", "ospf-md5-mgmt-transit", func(m *Model) { m.Routing.Transits[0].OSPF.Key = "12345678901234567" }, "at most 16 characters"},
		{"key spaces", "ospf-only", func(m *Model) { m.Routing.Transits[0].OSPF.Key = "a b" }, "can't contain spaces"},
		{"ospf link without ospf", "ospf-only", func(m *Model) {
			m.Routing.OSPF = nil
			m.Routing.BGP = &BGP{ASN: 65010, Neighbors: []Neighbor{neighbor("10.0.100.1", 65001)}}
		}, "OSPF is off"},
		{"as_trans", "bgp-only", func(m *Model) { m.Routing.BGP.ASN = 23456 }, "AS_TRANS"},
		{"neighbor off-link", "bgp-only", func(m *Model) { m.Routing.BGP.Neighbors[0].Address = "198.51.100.1" }, "set multihop and an update source"},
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
		{"prefer learned default without default", "bgp-only", func(m *Model) { m.Routing.Import = ImportPolicy{Preset: ImportUEPools, PreferLearnedDefault: true} }, "needs an import policy that accepts the default"},
		{"learned pool not accepted", "bgp-only", func(m *Model) {
			m.Routing.Import = ImportPolicy{Preset: ImportDefaultOnly}
			m.Routes[0].Source = SourceLearned
		}, "doesn't accept it"},
		{"learned pool without routing", "bgp-only", func(m *Model) {
			m.Routes[0].Source = SourceLearned
			m.Routing = nil
		}, "learned"},
		{"advanced address", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "interface vlan100\n ip address 10.9.9.9/24\nexit" }, "Advanced line 2"},
		{"advanced password", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "router bgp 65010\n neighbor 10.0.100.1 password x\nexit" }, "Advanced line 2"},
		{"advanced other asn", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "router bgp 65011\nexit" }, "must use the local AS"},
		{"advanced shutdown", "advanced-snippet", func(m *Model) { m.Routing.Advanced = "interface vlan100\n shutdown\nexit" }, "networkd owns links"},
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
