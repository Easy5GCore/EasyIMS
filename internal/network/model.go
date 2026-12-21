// Package network is EasyIMS's host network model: interfaces (physical,
// dummy, VLAN, bridge, bond), addresses, routes and per-link DNS, rendered as
// systemd-networkd files and applied through the agent's transaction engine
// with automatic rollback (ADR-0010, docs/architecture/09-network-management.md).
package network

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// Interface kinds.
const (
	KindEthernet = "ethernet"
	KindDummy    = "dummy"
	KindVLAN     = "vlan"
	KindBridge   = "bridge"
	KindBond     = "bond"
)

// Kinds lists the interface kinds EasyIMS manages.
var Kinds = []string{KindEthernet, KindDummy, KindVLAN, KindBridge, KindBond}

// BondModes are the bonding modes networkd accepts.
var BondModes = []string{"balance-rr", "active-backup", "balance-xor", "broadcast", "802.3ad", "balance-tlb", "balance-alb"}

// Model is the desired network configuration.
type Model struct {
	Interfaces []Interface `json:"interfaces"`
	Routes     []Route     `json:"routes"`
	Firewall   *Firewall   `json:"firewall,omitempty" required:"false" doc:"Absent means EasyIMS doesn't manage the firewall"`
	// Routing is OSPF and BGP with FRR (ADR-0023).
	Routing *Routing `json:"routing,omitempty" required:"false" doc:"Dynamic routing (OSPF, BGP); absent means EasyIMS runs no routing daemon"`
}

// Interface is one managed link.
type Interface struct {
	Name        string `json:"name" doc:"Interface name (at most 15 characters)"`
	Kind        string `json:"kind" enum:"ethernet,dummy,vlan,bridge,bond"`
	Description string `json:"description,omitempty" required:"false"`
	// MAC pins an ethernet interface's name to its permanent MAC address.
	MAC     string `json:"mac,omitempty" required:"false" doc:"Ethernet only: permanent MAC address that keeps this name"`
	Enabled bool   `json:"enabled"`
	MTU     int    `json:"mtu,omitempty" required:"false" doc:"0 keeps the default"`

	// Parent and VLANID are for VLANs.
	Parent string `json:"parent,omitempty" required:"false"`
	VLANID int    `json:"vlan_id,omitempty" required:"false"`
	// Members are the ports of a bridge or bond.
	Members []string    `json:"members,omitempty" required:"false"`
	Bond    *BondOpts   `json:"bond,omitempty" required:"false"`
	Bridge  *BridgeOpts `json:"bridge,omitempty" required:"false"`

	DHCP4     bool     `json:"dhcp4"`
	DHCP6     bool     `json:"dhcp6"`
	AcceptRA  bool     `json:"accept_ra" doc:"Accept IPv6 router advertisements (SLAAC)"`
	Addresses []string `json:"addresses" doc:"Static addresses in CIDR form"`
	Gateway4  string   `json:"gateway4,omitempty" required:"false"`
	Gateway6  string   `json:"gateway6,omitempty" required:"false"`
	DNS       []string `json:"dns,omitempty" required:"false"`
	Domains   []string `json:"domains,omitempty" required:"false" doc:"Search domains; prefix with ~ for routing-only"`
}

// BondOpts are bonding options.
type BondOpts struct {
	Mode               string `json:"mode"`
	MIIMonitorMs       int    `json:"mii_monitor_ms,omitempty" required:"false"`
	LACPRate           string `json:"lacp_rate,omitempty" required:"false" enum:"slow,fast,"`
	TransmitHashPolicy string `json:"transmit_hash_policy,omitempty" required:"false" enum:"layer2,layer3+4,layer2+3,encap2+3,encap3+4,"`
	Primary            string `json:"primary,omitempty" required:"false"`
}

// BridgeOpts are bridge options.
type BridgeOpts struct {
	STP bool `json:"stp"`
}

// Route is a static route.
type Route struct {
	Destination string `json:"destination" doc:"CIDR; 0.0.0.0/0 or ::/0 (or 'default') for a default route"`
	Gateway     string `json:"gateway,omitempty" required:"false"`
	Interface   string `json:"interface"`
	Metric      int    `json:"metric,omitempty" required:"false"`
	Table       int    `json:"table,omitempty" required:"false" doc:"0 means the main table"`
	OnLink      bool   `json:"on_link,omitempty" required:"false" doc:"Gateway is reachable without a matching subnet"`
	Description string `json:"description,omitempty" required:"false"`
	// Purpose marks routes with a role: ue_pool sends a packet core's UE
	// address pool (phones' addresses, which live on the core's UPF/PGW)
	// to the core host that owns it, so the IMS can reach the phones.
	Purpose string `json:"purpose,omitempty" required:"false" enum:"ue_pool," doc:"ue_pool: a packet core UE address pool routed to the core host"`
	// Source says where a UE pool's route comes from (ADR-0023): static
	// (this route), learned (OSPF or BGP; no static route) or
	// learned-with-fallback (this route as a floating static, distance 250,
	// used only while no learned route exists).
	Source string `json:"source,omitempty" required:"false" enum:"static,learned,learned-with-fallback," doc:"UE pools: static (default), learned (from OSPF/BGP) or learned-with-fallback (this route as a floating static)"`
	// Recursive: the fallback's gateway is not on a subnet of this host and
	// is resolved through the routing table, by FRR (a high-availability
	// core's floating UPF address moves to whichever node is active).
	Recursive bool `json:"recursive,omitempty" required:"false" doc:"UE pool fallbacks (source learned-with-fallback) only: the gateway is not on a subnet of this host but is reached through a learned route, such as a high-availability packet core's floating UPF /32 learned over OSPF. FRR holds the fallback (distance 250) and resolves the gateway through the routing table, so the fallback follows that address to whichever node announces it. systemd-networkd writes no route for it, so while FRR is stopped the pool has no fallback. The interface only says where the route is listed"`
}

// PurposeUEPool marks a UE address pool route.
const PurposeUEPool = "ue_pool"

var nameRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,14}$`)
var macRe = regexp.MustCompile(`^([0-9a-f]{2}:){5}[0-9a-f]{2}$`)
var domainRe = regexp.MustCompile(`^~?(\.|([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)$`)

// Reserved names EasyIMS never manages.
func reservedName(n string) bool {
	if n == "lo" {
		return true
	}
	for _, p := range []string{"docker", "br-", "veth", "virbr"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// Normalize cleans user input in place.
func (m *Model) Normalize() {
	for i := range m.Interfaces {
		f := &m.Interfaces[i]
		f.Name = strings.TrimSpace(f.Name)
		f.MAC = strings.ToLower(strings.TrimSpace(f.MAC))
		f.Description = strings.TrimSpace(f.Description)
		f.Addresses = cleanList(f.Addresses)
		f.DNS = cleanList(f.DNS)
		f.Domains = cleanList(f.Domains)
		f.Members = cleanList(f.Members)
		f.Gateway4 = strings.TrimSpace(f.Gateway4)
		f.Gateway6 = strings.TrimSpace(f.Gateway6)
		if f.Kind == KindBond && f.Bond == nil {
			f.Bond = &BondOpts{Mode: "active-backup", MIIMonitorMs: 100}
		}
		if f.Kind == KindBridge && f.Bridge == nil {
			f.Bridge = &BridgeOpts{}
		}
		if f.Kind != KindBond {
			f.Bond = nil
		}
		if f.Kind != KindBridge {
			f.Bridge = nil
		}
		if f.Kind != KindVLAN {
			f.Parent, f.VLANID = "", 0
		}
		if f.Kind != KindEthernet {
			f.MAC = ""
		}
		if f.Kind != KindBond && f.Kind != KindBridge {
			f.Members = nil
		}
		for j, a := range f.Addresses {
			if p, err := netip.ParsePrefix(a); err == nil {
				f.Addresses[j] = p.String()
			}
		}
	}
	for i := range m.Routes {
		r := &m.Routes[i]
		r.Destination = strings.TrimSpace(strings.ToLower(r.Destination))
		r.Gateway = strings.TrimSpace(r.Gateway)
		r.Interface = strings.TrimSpace(r.Interface)
		r.Purpose = strings.TrimSpace(strings.ToLower(r.Purpose))
		r.Description = strings.TrimSpace(r.Description)
		r.Source = strings.TrimSpace(strings.ToLower(r.Source))
		if r.Purpose != PurposeUEPool || r.Source == SourceStatic {
			r.Source = ""
		}
		if r.Destination == "default" {
			r.Destination = "0.0.0.0/0"
			if g, err := netip.ParseAddr(r.Gateway); err == nil && g.Is6() {
				r.Destination = "::/0"
			}
		}
		if p, err := netip.ParsePrefix(r.Destination); err == nil && p == p.Masked() {
			r.Destination = p.String()
		}
	}
	if m.Firewall != nil {
		m.Firewall.normalize()
	}
	if m.Routing != nil {
		m.Routing.normalize()
	}
	if m.Interfaces == nil {
		m.Interfaces = []Interface{}
	}
	if m.Routes == nil {
		m.Routes = []Route{}
	}
}

func cleanList(in []string) []string {
	out := []string{}
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// Find returns the interface with the given name.
func (m Model) Find(name string) *Interface {
	for i := range m.Interfaces {
		if m.Interfaces[i].Name == name {
			return &m.Interfaces[i]
		}
	}
	return nil
}

// MasterOf returns the bridge or bond a link is a port of, or "".
func (m Model) MasterOf(name string) string {
	for _, f := range m.Interfaces {
		if slices.Contains(f.Members, name) {
			return f.Name
		}
	}
	return ""
}

// VLANsOn returns the VLANs whose parent is name.
func (m Model) VLANsOn(name string) []string {
	var out []string
	for _, f := range m.Interfaces {
		if f.Kind == KindVLAN && f.Parent == name {
			out = append(out, f.Name)
		}
	}
	return out
}

// Validate returns every problem with the model; nil means valid.
func (m Model) Validate() []string {
	var p []string
	bad := func(f string, a ...any) { p = append(p, fmt.Sprintf(f, a...)) }
	seen := map[string]bool{}
	addrOwner := map[netip.Addr]string{}
	for _, f := range m.Interfaces {
		n := f.Name
		switch {
		case !nameRe.MatchString(n):
			bad("%q is not a valid interface name (a letter, then up to 14 letters, digits, '.', '_' or '-')", n)
			continue
		case reservedName(n):
			bad("%s is reserved and can't be managed", n)
			continue
		case seen[n]:
			bad("interface %s is defined twice", n)
			continue
		}
		seen[n] = true
		if !slices.Contains(Kinds, f.Kind) {
			bad("%s: unknown kind %q", n, f.Kind)
			continue
		}
		if f.MAC != "" && !macRe.MatchString(f.MAC) {
			bad("%s: %q is not a MAC address", n, f.MAC)
		}
		if f.MTU != 0 && (f.MTU < 576 || f.MTU > 9216) {
			bad("%s: MTU must be between 576 and 9216", n)
		}
		switch f.Kind {
		case KindVLAN:
			if f.VLANID < 1 || f.VLANID > 4094 {
				bad("%s: VLAN ID must be 1-4094", n)
			}
			par := m.Find(f.Parent)
			switch {
			case f.Parent == "":
				bad("%s: a VLAN needs a parent interface", n)
			case par == nil:
				bad("%s: parent %s is not a managed interface", n, f.Parent)
			case par.Kind == KindVLAN || par.Kind == KindDummy:
				bad("%s: a VLAN's parent must be an ethernet, bond or bridge interface", n)
			case par.MTU != 0 && f.MTU > par.MTU:
				bad("%s: MTU %d is larger than its parent's (%d)", n, f.MTU, par.MTU)
			}
			for _, o := range m.Interfaces {
				if o.Name != n && o.Kind == KindVLAN && o.Parent == f.Parent && o.VLANID == f.VLANID && f.VLANID != 0 {
					bad("%s and %s are both VLAN %d on %s", n, o.Name, f.VLANID, f.Parent)
				}
			}
		case KindBond:
			if f.Bond == nil || !slices.Contains(BondModes, f.Bond.Mode) {
				bad("%s: unknown bond mode", n)
			} else {
				if f.Bond.LACPRate != "" && f.Bond.Mode != "802.3ad" {
					bad("%s: LACP rate only applies to 802.3ad", n)
				}
				if f.Bond.Primary != "" && !slices.Contains(f.Members, f.Bond.Primary) {
					bad("%s: primary %s is not a member", n, f.Bond.Primary)
				}
			}
		}
		if f.Kind == KindBond || f.Kind == KindBridge {
			for _, mem := range f.Members {
				mi := m.Find(mem)
				switch {
				case mem == n:
					bad("%s can't be a member of itself", n)
				case mi == nil:
					bad("%s: member %s is not a managed interface", n, mem)
				case f.Kind == KindBond && mi.Kind != KindEthernet:
					bad("%s: bond members must be ethernet interfaces", n)
				case mi.Kind == KindBridge || mi.Kind == KindDummy:
					bad("%s: %s can't be a port", n, mem)
				}
			}
		}
		if master := m.MasterOf(n); master != "" {
			for _, o := range m.Interfaces {
				if o.Name != master && slices.Contains(o.Members, n) {
					bad("%s is a member of both %s and %s", n, master, o.Name)
				}
			}
			if len(f.Addresses) > 0 || f.DHCP4 || f.DHCP6 || f.Gateway4 != "" || f.Gateway6 != "" {
				bad("%s is a port of %s, so its addresses belong on %s", n, master, master)
			}
			if len(m.VLANsOn(n)) > 0 && slices.Contains([]string{KindBond}, m.Find(master).Kind) {
				bad("%s is a bond member, so VLANs belong on %s", n, master)
			}
		}
		for _, a := range f.Addresses {
			pfx, err := netip.ParsePrefix(a)
			if err != nil {
				bad("%s: %q is not an address in CIDR form (e.g. 10.0.0.1/24)", n, a)
				continue
			}
			ad := pfx.Addr()
			switch {
			case ad.IsUnspecified() || ad.IsMulticast():
				bad("%s: %s can't be assigned", n, a)
			case ad.Is4() && ad.IsLoopback():
				bad("%s: loopback addresses belong on lo", n)
			case ad.Is4() && ad == pfx.Masked().Addr() && pfx.Bits() < 31:
				bad("%s: %s is a network address, not a host address", n, a)
			case ad.Is4() && pfx.Bits() < 31 && ad == lastAddr(pfx):
				bad("%s: %s is the broadcast address", n, a)
			}
			if o, dup := addrOwner[ad]; dup {
				bad("%s is on both %s and %s", ad, o, n)
			}
			addrOwner[ad] = n
		}
		for _, g := range []struct {
			v  string
			v4 bool
		}{{f.Gateway4, true}, {f.Gateway6, false}} {
			if g.v == "" {
				continue
			}
			ga, err := netip.ParseAddr(g.v)
			if err != nil || ga.Is4() != g.v4 {
				bad("%s: %q is not an IPv%s gateway", n, g.v, map[bool]string{true: "4", false: "6"}[g.v4])
				continue
			}
			if !g.v4 && ga.IsLinkLocalUnicast() {
				continue
			}
			if !f.DHCP4 && g.v4 && !onSubnet(f.Addresses, ga) {
				bad("%s: gateway %s is not in any of its subnets", n, ga)
			}
		}
		for _, d := range f.DNS {
			if _, err := netip.ParseAddr(d); err != nil {
				bad("%s: DNS server %q is not an IP address", n, d)
			}
		}
		for _, d := range f.Domains {
			if !domainRe.MatchString(strings.ToLower(d)) {
				bad("%s: %q is not a domain", n, d)
			}
		}
	}
	// Default gateways: one per family per table.
	def := map[string]string{}
	addDef := func(fam, who string) {
		if o, ok := def[fam]; ok {
			bad("two IPv%s default gateways (%s and %s); keep one, or use metrics on routes", fam, o, who)
		}
		def[fam] = who
	}
	for _, f := range m.Interfaces {
		if f.Gateway4 != "" {
			addDef("4", f.Name)
		}
		if f.Gateway6 != "" {
			addDef("6", f.Name)
		}
	}
	type rkey struct {
		dst    string
		table  int
		metric int
	}
	routes := map[rkey]bool{}
	for i, r := range m.Routes {
		where := fmt.Sprintf("route %d", i+1)
		f := m.Find(r.Interface)
		if f == nil {
			bad("%s: interface %q is not managed", where, r.Interface)
			continue
		}
		dst := r.Destination
		p, err := netip.ParsePrefix(dst)
		if err != nil {
			bad("%s: %q is not a destination in CIDR form", where, dst)
			continue
		}
		if p != p.Masked() {
			bad("%s: %s has host bits set; did you mean %s?", where, dst, p.Masked())
		}
		v4 := p.Addr().Is4()
		isDefault := p.Bits() == 0
		switch r.Purpose {
		case "":
		case PurposeUEPool:
			where = fmt.Sprintf("UE pool %s", dst)
			if isDefault {
				bad("%s: a UE pool can't be the default route", where)
			}
			if r.Gateway == "" {
				bad("%s: give the packet core host that owns the pool", where)
			}
			for _, g := range m.Interfaces {
				for _, a := range g.Addresses {
					if q, err := netip.ParsePrefix(a); err == nil && q.Masked().Overlaps(p) {
						bad("%s overlaps %s on %s: the pool must be a network of its own", where, a, g.Name)
					}
				}
			}
		default:
			bad("%s: unknown purpose %q", where, r.Purpose)
		}
		switch r.Source {
		case "":
		case SourceLearned, SourceLearnedFallback:
			if m.Routing == nil {
				bad("%s: a learned route needs dynamic routing (Network, Dynamic routing)", where)
			}
		default:
			bad("%s: unknown source %q", where, r.Source)
		}
		if r.Recursive {
			switch {
			case r.Purpose != PurposeUEPool || r.Source != SourceLearnedFallback:
				bad("%s: 'resolve the gateway through routing' is only for a UE pool's fallback (source learned-with-fallback)", where)
			case r.OnLink:
				bad("%s: a gateway resolved through routing is not on-link: untick one of them", where)
			case r.Table != 0 || r.Metric != 0:
				bad("%s: a fallback resolved through routing is in the main table at distance 250: leave the table and the metric empty", where)
			}
		}
		if r.Gateway != "" {
			ga, err := netip.ParseAddr(r.Gateway)
			switch {
			case err != nil || ga.Is4() != v4:
				bad("%s: gateway %q doesn't match the destination's address family", where, r.Gateway)
			case r.Recursive:
				if p.Contains(ga) {
					bad("%s: gateway %s is inside the pool it routes", where, ga)
				} else if own := m.hostAddrs()[ga]; own != "" {
					bad("%s: gateway %s is this host's own address (on %s)", where, ga, own)
				} else if on := m.onSubnetOf(ga); on != "" {
					bad("%s: gateway %s is on a subnet of %s, so it is reached directly: untick 'resolve the gateway through routing'", where, ga, on)
				}
			case v4 && !r.OnLink && !f.DHCP4 && !onSubnet(f.Addresses, ga):
				bad("%s: gateway %s is not in a subnet of %s (tick on-link, or for a UE pool fallback through a learned address, 'resolve the gateway through routing')", where, ga, f.Name)
			}
		} else if r.Recursive {
			bad("%s: give the gateway to resolve through routing", where)
		}
		if r.Table < 0 || r.Table > 2147483647 || r.Table == 253 || r.Table == 255 {
			bad("%s: table %d can't be used", where, r.Table)
		}
		if isDefault && r.Table == 0 && r.Metric == 0 {
			addDef(map[bool]string{true: "4", false: "6"}[v4], f.Name+" (route)")
		}
		k := rkey{dst, r.Table, r.Metric}
		if routes[k] {
			bad("%s: another route to %s has the same table and metric", where, dst)
		}
		routes[k] = true
	}
	if m.Firewall != nil {
		p = append(p, m.Firewall.validate(m)...)
	}
	m.validateRouting(bad)
	return p
}

// onSubnetOf names the enabled interface with a (non-host) subnet that
// contains a, or "".
func (m Model) onSubnetOf(a netip.Addr) string {
	for _, f := range m.Interfaces {
		if !f.Enabled {
			continue
		}
		for _, c := range f.Addresses {
			if p, err := netip.ParsePrefix(c); err == nil && p.Bits() < p.Addr().BitLen() && p.Masked().Contains(a) {
				return f.Name
			}
		}
	}
	return ""
}

func onSubnet(addrs []string, a netip.Addr) bool {
	for _, s := range addrs {
		if p, err := netip.ParsePrefix(s); err == nil && p.Masked().Contains(a) {
			return true
		}
	}
	return false
}

func lastAddr(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().As4()
	host := 32 - p.Bits()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v |= (1 << host) - 1
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}
