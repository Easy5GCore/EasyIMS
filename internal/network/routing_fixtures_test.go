package network

import (
	"net/netip"
)

// Routing fixtures for the renderer's golden files and the FRR canonical
// check. Each is a complete, valid model.

func rtBase() Model {
	m := Model{
		Interfaces: []Interface{
			{Name: "eth0", Kind: KindEthernet, Enabled: true, Addresses: []string{"198.51.100.220/24"}, Gateway4: "198.51.100.1"},
			{Name: "eth1", Kind: KindEthernet, Enabled: true},
			{Name: "vlan100", Kind: KindVLAN, Parent: "eth1", VLANID: 100, Enabled: true, Addresses: []string{"10.0.100.2/30"}},
			{Name: "ims0", Kind: KindDummy, Enabled: true, Addresses: []string{"10.250.0.1/32", "10.250.0.2/32"}},
			{Name: "vlan30", Kind: KindVLAN, Parent: "eth1", VLANID: 30, Enabled: true, Addresses: []string{"10.20.30.1/24"}},
		},
		Routes: []Route{
			{Destination: "10.45.0.0/16", Gateway: "198.51.100.168", Interface: "eth0", Purpose: PurposeUEPool},
		},
		Firewall: DefaultFirewall(),
	}
	m.Firewall.MgmtSources = []string{"198.51.100.0/24"}
	m.Firewall.UEPools = []string{"10.45.0.0/16"}
	return m
}

func ospfLink() *OSPFLink {
	return &OSPFLink{Area: "0.0.0.0", Network: "point-to-point", Auth: "hmac-sha-256", KeyID: 1}
}

func neighbor(addr string, asn uint32) Neighbor {
	return Neighbor{Address: addr, RemoteASN: asn, Auth: AuthNone}
}

// routingFixtures are named models covering the renderer's branches.
func routingFixtures() map[string]Model {
	fx := map[string]Model{}

	m := rtBase()
	m.Routing = &Routing{
		RouterID: "10.250.0.1",
		Transits: []Transit{{Interface: "vlan100", OSPF: ospfLink()}},
		OSPF:     &OSPF{},
		Advertise: []Advertised{
			{Prefix: "10.250.0.1/32", Kind: AdvServiceAddress, Interface: "ims0", Via: []string{ProtoOSPF}},
		},
	}
	fx["ospf-only"] = m

	m = rtBase()
	n := neighbor("10.0.100.1", 65001)
	n.Description = "core-router-a"
	m.Routing = &Routing{
		Transits:  []Transit{{Interface: "vlan100"}},
		BGP:       &BGP{ASN: 65010, Neighbors: []Neighbor{n}},
		Advertise: []Advertised{{Prefix: "10.250.0.1/32", Kind: AdvServiceAddress, Interface: "ims0", Via: []string{ProtoBGP}}},
		Import:    ImportPolicy{Preset: ImportDefaultAndPool},
	}
	fx["bgp-only"] = m

	m = rtBase()
	n = neighbor("10.0.100.1", 65001)
	n.Description = "core-router-a"
	n.Auth = AuthMD5
	n.Keepalive, n.Hold = 30, 90
	n.BFD = true
	l := ospfLink()
	l.BFD = true
	l.Cost = 100
	m.Routing = &Routing{
		Transits: []Transit{{Interface: "vlan100", OSPF: l}},
		OSPF:     &OSPF{GracefulRestart: true},
		BGP:      &BGP{ASN: 65010, GracefulRestart: "restart", Neighbors: []Neighbor{n}},
		BFD:      BFDProfile{Multiplier: 5, RxMs: 200, TxMs: 200},
		Advertise: []Advertised{
			{Prefix: "10.250.0.1/32", Kind: AdvServiceAddress, Interface: "ims0", Via: []string{ProtoOSPF, ProtoBGP}},
			{Prefix: "10.20.30.0/24", Kind: AdvInterfaceSubnet, Interface: "vlan30", Via: []string{ProtoOSPF, ProtoBGP}},
			{Prefix: "10.250.0.0/24", Kind: AdvCustom, Anchor: true, Via: []string{ProtoOSPF, ProtoBGP}},
		},
		Import: ImportPolicy{Preset: ImportAll},
	}
	fx["ospf-and-bgp"] = m

	m = rtBase()
	n = neighbor("192.0.2.1", 65001)
	n.Multihop, n.UpdateSource = 3, "10.250.0.1"
	n.Auth = AuthMD5
	n.BFD, n.BFDStrict = true, true
	n.Shutdown = true
	n.MaxPrefix, n.MaxPrefixMode = 500, "warning-only"
	ib := neighbor("10.0.100.1", 65010)
	m.Routing = &Routing{
		RouterID:  "10.250.0.1",
		Transits:  []Transit{{Interface: "vlan100"}},
		BGP:       &BGP{ASN: 4200000000, GracefulRestart: "disable", Neighbors: []Neighbor{n, ib}},
		Advertise: []Advertised{{Prefix: "10.250.0.2/32", Kind: AdvServiceAddress, Interface: "ims0", Via: []string{ProtoBGP}}},
		Import:    ImportPolicy{Preset: ImportCustom, Accept: []string{"0.0.0.0/0", "10.45.0.0/16 le 24", "198.18.0.0/15 ge 24 le 28"}},
	}
	m.Routing.BGP.Neighbors[1].RemoteASN = 4200000000
	fx["bgp-multihop-ibgp"] = m

	m = rtBase()
	l = ospfLink()
	l.Auth, l.KeyID = AuthMD5, 7
	l.Network = "broadcast"
	l.Hello, l.Dead = 5, 20
	l.MTUIgnore = true
	m.Routing = &Routing{
		Transits:  []Transit{{Interface: "eth0", OSPF: l}},
		OSPF:      &OSPF{},
		Advertise: []Advertised{{Prefix: "10.250.0.1/32", Kind: AdvServiceAddress, Interface: "ims0", Via: []string{ProtoOSPF}}, {Prefix: "10.250.0.2/32", Kind: AdvServiceAddress, Interface: "ims0", Via: []string{ProtoOSPF}}},
		Import:    ImportPolicy{Preset: ImportNone},
	}
	m.Routing.Transits[0].OSPF.Area = "51"
	fx["ospf-md5-mgmt-transit"] = m

	for _, preset := range []string{ImportDefaultOnly, ImportUEPools} {
		m = rtBase()
		m.Routing = &Routing{
			Transits:  []Transit{{Interface: "vlan100"}},
			BGP:       &BGP{ASN: 65010, Neighbors: []Neighbor{neighbor("10.0.100.1", 65001)}},
			Advertise: []Advertised{},
			Import:    ImportPolicy{Preset: preset},
		}
		fx["import-"+preset] = m
	}

	m = rtBase()
	m.Interfaces[2].Addresses = append(m.Interfaces[2].Addresses, "2001:db8:100::2/64")
	m.Interfaces[3].Addresses = append(m.Interfaces[3].Addresses, "2001:db8:250::1/128")
	l = ospfLink()
	m.Routing = &Routing{
		RouterID: "10.250.0.1",
		Transits: []Transit{{Interface: "vlan100", OSPF: l}},
		OSPF:     &OSPF{IPv6: true},
		BGP:      &BGP{ASN: 65010, Neighbors: []Neighbor{neighbor("10.0.100.1", 65001), neighbor("2001:db8:100::1", 65001)}},
		Advertise: []Advertised{
			{Prefix: "10.250.0.1/32", Kind: AdvServiceAddress, Interface: "ims0", Via: []string{ProtoOSPF, ProtoBGP}},
			{Prefix: "2001:db8:250::1/128", Kind: AdvServiceAddress, Interface: "ims0", Via: []string{ProtoOSPF, ProtoBGP}},
			{Prefix: "2001:db8:251::/48", Kind: AdvCustom, Anchor: true, Via: []string{ProtoOSPF, ProtoBGP}},
		},
	}
	fx["dual-stack"] = m

	m = rtBase()
	m.Routing = &Routing{
		Transits:  []Transit{{Interface: "vlan100"}},
		BGP:       &BGP{ASN: 65010, Neighbors: []Neighbor{neighbor("10.0.100.1", 65001)}},
		Advertise: []Advertised{{Prefix: "10.250.0.1/32", Kind: AdvServiceAddress, Interface: "ims0", Via: []string{ProtoBGP}}},
		Advanced:  "router bgp 65010\n address-family ipv4 unicast\n  neighbor 10.0.100.1 weight 100\n exit-address-family\nexit",
	}
	fx["advanced-snippet"] = m

	fx["ue-pool-recursive-fallback"] = recursiveFixture()

	for k, v := range fx {
		v.Normalize()
		fx[k] = v
	}
	return fx
}

// fixtureInput is the renderer input the fixtures use: the admin browses
// from 192.0.2.77.
func fixtureInput() FRRInput {
	return FRRInput{Guard: []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("192.0.2.77/32")}}
}

// fixtureSecrets are stand-in values for the canonical check.
func fixtureSecrets(conf string) map[string]string {
	out := map[string]string{}
	for i, n := range SecretPlaceholders(conf) {
		out[n] = "TestKey" + string(rune('A'+i)) + "x9"
	}
	return out
}
