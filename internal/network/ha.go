package network

// High availability of the core (EasyCore-HA, internal/hanet): how a node of
// a pair differs in what is rendered. A host without /etc/easyims/node.yaml
// is a single node and renders exactly as before.
//
// On an HA node:
//   - the floating service addresses (the /32s on the dummies) are never in
//     the persistent .network files: they live in networkd drop-ins under
//     /run that the controller writes only while the node is active;
//   - this node's own identity (router ID, transit address, BGP loopback)
//     is node.yaml's, whatever the replicated model says;
//   - FRR keeps the per-address OSPF configuration of every floating /32 on
//     both roles (the address being on the link is what announces it), with
//     the role's OSPF cost (active: 60000 - term from the applied file,
//     standby: 65535; these lines are the HA controller's, a hand edit is
//     undone), and announces the UE pools over BGP only while active;
//   - FRR never runs OSPF graceful restart (the upstream router is a GR
//     helper: grace-LSAs would keep a dead node routed), and VM-side OSPF
//     BFD on the transit links needs node.yaml transit_bfd;
//   - the encrypted pair link ha0 (WireGuard) is rendered, and the firewall
//     opens it to the peer only.

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"

	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

// FileSyncPort is the file sync's port on the pair link (ha0 only): the
// active node serves the voicemail spool and the SQLite stores to the
// standby there (internal/hafiles).
const FileSyncPort = 7845

// HALoopbackInterface carries the node's BGP loopback when the model has no
// interface for it.
const HALoopbackInterface = "dummy-loopback"

// HA is one node's view of its pair, for rendering.
type HA struct {
	Node hanode.Node
	// Active is true while the node holds the floating addresses.
	Active bool
	// Cost is the OSPF cost of the floating interfaces while active
	// (ha.FloatingCost of the term); 0 renders ha.CostStandby.
	Cost int
}

// HAPaths are where LoadHA reads from (overridden by tests).
var (
	HANodePath    = hanode.Path
	HAAppliedPath = hanode.AppliedFile
)

// LoadHA reads this host's HA identity and the role the network was last
// made to match. nil for a single node. A node.yaml that exists but is not
// usable is an error: rendering it as a single node would put the floating
// addresses into persistent files.
func LoadHA() (*HA, error) {
	n, err := hanode.LoadOrNil(HANodePath)
	if err != nil || n == nil {
		return nil, err
	}
	if _, err := wgPeerKey(*n); err != nil {
		return nil, err
	}
	h := &HA{Node: *n}
	if a, ok := hanode.ReadApplied(HAAppliedPath); ok {
		h.Active, h.Cost = a.Active, a.Cost
	}
	return h, nil
}

func wgPeerKey(n hanode.Node) (string, error) {
	if k := strings.TrimSpace(n.Peer.WireGuardKey); k != "" {
		return k, nil
	}
	return "", errors.New("node.yaml: peer.wireguard_public_key is required (the pair link ha0 accepts only the peer's key)")
}

func (h *HA) cost() int {
	if h.Cost > 0 {
		return h.Cost
	}
	return ha.CostStandby
}

func prefix32(a netip.Addr) string { return netip.PrefixFrom(a, 32).String() }

// identity returns m with this node's own addresses: an address of the peer
// (management, transit, loopback: the model replicated from it) becomes this
// node's (hanode.Node.Own), the router ID is the transit address, the BGP
// update sources are the node's loopback, and the loopback exists. m is not
// changed.
func (h *HA) identity(m Model) Model {
	n := h.Node
	m = cloneHA(m)
	for i := range m.Interfaces {
		f := &m.Interfaces[i]
		// An ethernet interface is pinned to this node's own NIC of that
		// name; one this node has no NIC for gets no pin (never the
		// peer's MAC). A node file from before MACs were recorded keeps
		// the model's.
		if f.Kind == KindEthernet && f.MAC != "" && len(n.MACs) > 0 {
			f.MAC = strings.ToLower(n.MACs[f.Name])
		}
		for j, a := range f.Addresses {
			if p, err := netip.ParsePrefix(a); err == nil {
				if to := n.Own(p.Addr()); to != p.Addr() {
					f.Addresses[j] = netip.PrefixFrom(to, p.Bits()).String()
				}
			}
		}
	}
	if r := m.Routing; r != nil {
		r.RouterID = n.Transit.String()
		if b := r.BGP; b != nil {
			for i := range b.Neighbors {
				nb := &b.Neighbors[i]
				if a, err := netip.ParseAddr(nb.Address); err == nil && a.Is4() && nb.UpdateSource != "" {
					if u, err := netip.ParseAddr(nb.UpdateSource); err == nil && u.Is4() {
						nb.UpdateSource = n.Loopback.String()
					}
				}
			}
		}
		for i := range r.Advertise {
			if p, err := netip.ParsePrefix(r.Advertise[i].Prefix); err == nil && p.Addr() == n.Peer.Loopback {
				r.Advertise[i].Prefix = prefix32(n.Loopback)
			}
		}
		if r.OSPF != nil && !slices.ContainsFunc(m.Interfaces, func(f Interface) bool { return slices.Contains(f.Addresses, prefix32(n.Loopback)) }) {
			m.Interfaces = append(m.Interfaces, Interface{Name: HALoopbackInterface, Kind: KindDummy, Enabled: true,
				Description: "EasyIMS HA node loopback", Addresses: []string{prefix32(n.Loopback)}})
			r.Advertise = append(r.Advertise, Advertised{Prefix: prefix32(n.Loopback), Kind: AdvServiceAddress,
				Interface: HALoopbackInterface, Via: []string{ProtoOSPF}, Description: "EasyIMS HA node loopback"})
		}
	}
	return m
}

// Identity is m as this node runs it (identity): what the network service
// reads from the replicated model on an HA node.
func (h *HA) Identity(m Model) Model { return h.identity(m) }

// cloneHA copies what identity changes.
func cloneHA(m Model) Model {
	out := m
	out.Interfaces = make([]Interface, len(m.Interfaces))
	for i, f := range m.Interfaces {
		f.Addresses = slices.Clone(f.Addresses)
		out.Interfaces[i] = f
	}
	if m.Routing != nil {
		r := *m.Routing
		r.Advertise = slices.Clone(m.Routing.Advertise)
		if m.Routing.BGP != nil {
			b := *m.Routing.BGP
			b.Neighbors = slices.Clone(m.Routing.BGP.Neighbors)
			r.BGP = &b
		}
		out.Routing = &r
	}
	return out
}

// floating returns the floating service addresses of an identity-applied
// model by interface: every IPv4 /32 on a dummy except the node's own
// loopback and link address (fail-closed: nothing but those stays on a
// standby).
func (h *HA) floating(m Model) map[string][]string {
	out := map[string][]string{}
	for _, f := range m.Interfaces {
		if f.Kind != KindDummy {
			continue
		}
		for _, a := range f.Addresses {
			p, err := netip.ParsePrefix(a)
			if err != nil || !p.Addr().Is4() || p.Bits() != 32 || p.Addr() == h.Node.Loopback || p.Addr() == h.Node.Link {
				continue
			}
			out[f.Name] = append(out[f.Name], a)
		}
	}
	return out
}

// FloatingFiles are the floating addresses by the name of the persistent
// .network file of their interface: what the controller writes as drop-ins
// while the node is active.
func (h *HA) FloatingFiles(m Model) map[string][]string {
	out := map[string][]string{}
	for iface, as := range h.floating(h.identity(m)) {
		out[FilePrefix+iface+".network"] = as
	}
	return out
}

// RenderHA is Render for an HA node (h nil: Render). The floating
// addresses are left out of the persistent files, and the pair link's files
// are added.
func RenderHA(m Model, h *HA) []Rendered {
	if h == nil {
		return Render(m)
	}
	m = h.identity(m)
	out := render(m, h.floating(m))
	out = append(out, h.LinkFiles()...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// LinkFiles are the pair link's networkd files: WireGuard ha0 to the
// peer's transit address, with the node-unique link /32s inside.
func (h *HA) LinkFiles() []Rendered {
	n := h.Node
	key, _ := wgPeerKey(n)
	nd := &ini{}
	nd.section("NetDev")
	nd.kv("Name", hanode.LinkInterface)
	nd.kv("Kind", "wireguard")
	nd.kv("Description", "EasyIMS HA pair link (encrypted)")
	nd.section("WireGuard")
	nd.kv("PrivateKeyFile", hanode.WireGuardKeyFile)
	nd.kv("ListenPort", hanode.WireGuardPort)
	nd.section("WireGuardPeer")
	nd.kv("PublicKey", key)
	nd.kv("Endpoint", fmt.Sprintf("%s:%d", n.Peer.Transit, hanode.WireGuardPort))
	nd.kv("AllowedIPs", prefix32(n.Peer.Link))
	nd.kv("PersistentKeepalive", 10)
	nw := &ini{}
	nw.section("Match")
	nw.kv("Name", hanode.LinkInterface)
	nw.section("Link")
	nw.kv("RequiredForOnline", "no")
	nw.section("Network")
	nw.kv("Description", "EasyIMS HA pair link: heartbeat and database replication only; never announced")
	nw.kv("DHCP", "no")
	nw.kv("LinkLocalAddressing", "no")
	nw.kv("IPv6AcceptRA", "no")
	nw.kv("Address", prefix32(n.Link))
	nw.section("Route")
	nw.kv("Destination", prefix32(n.Peer.Link))
	f := func(kind string, w *ini) Rendered {
		return Rendered{Name: FilePrefix + hanode.LinkInterface + "." + kind, Content: header + strings.TrimPrefix(w.b.String(), "\n")}
	}
	return []Rendered{f("netdev", nd), f("network", nw)}
}

// renderRoutingHA are the FRR changes of an HA node: the interfaces' OSPF
// cost lines, by interface.
func (h *HA) costLines(m Model) map[string]string {
	out := map[string]string{}
	for iface := range h.floating(m) {
		out[iface] = fmt.Sprintf("ip ospf cost %d", h.costFor())
	}
	return out
}

// costFor is the cost of the floating interfaces: the active node's from
// the applied file (60000 - term), never a default; a standby's (and an
// active node without a recorded cost) is ha.CostStandby. The controller
// checks the active node's own router-LSA against its term and corrects it.
func (h *HA) costFor() int {
	if !h.Active {
		return ha.CostStandby
	}
	return h.cost()
}

// routingPolicy is the routing model as an HA node runs it: no OSPF
// graceful restart, and OSPF BFD on the transit links only when node.yaml
// says transit_bfd (and the model asks for it). m.Routing is replaced, not
// changed.
func (h *HA) routingPolicy(m Model) Model {
	if m.Routing == nil || m.Routing.OSPF == nil {
		return m
	}
	r := *m.Routing
	o := *r.OSPF
	o.GracefulRestart = false
	r.OSPF = &o
	r.Transits = slices.Clone(r.Transits)
	for i := range r.Transits {
		if t := r.Transits[i].OSPF; t != nil {
			c := *t
			c.BFD = c.BFD && h.Node.TransitBFD
			r.Transits[i].OSPF = &c
		}
	}
	m.Routing = &r
	return m
}

// guardExtra are the pair link's /32s: a learned route may never cover or
// sit inside them.
func (h *HA) guardExtra() []netip.Prefix {
	return []netip.Prefix{netip.PrefixFrom(h.Node.Link, 32), netip.PrefixFrom(h.Node.Peer.Link, 32)}
}

// renderHARules are the firewall rules of the pair link, inside the input
// chain: WireGuard from the peer's transit address; the heartbeat's
// management path from the peer's management address to this node's; on
// ha0 only the heartbeat, MariaDB and the file sync from the peer's link
// address.
func renderHARules(h *HA, w func(string, ...any)) {
	n := h.Node
	w("\t\tip saddr %s udp dport %d accept comment %q", n.Peer.Transit, hanode.WireGuardPort, "HA pair link (WireGuard)")
	w("\t\tip saddr %s ip daddr %s udp dport %d accept comment %q", n.Peer.Management, n.Management, ha.HeartbeatPort, "HA heartbeat (management path)")
	iif := fmt.Sprintf("iifname %q", hanode.LinkInterface)
	w("\t\t%s ip saddr %s udp dport %d accept comment %q", iif, n.Peer.Link, ha.HeartbeatPort, "HA heartbeat")
	w("\t\t%s ip saddr %s tcp dport 3306 accept comment %q", iif, n.Peer.Link, "HA MariaDB replication")
	w("\t\t%s ip saddr %s tcp dport %d accept comment %q", iif, n.Peer.Link, FileSyncPort, "HA file sync")
	w("\t\t%s drop comment %q", iif, "HA pair link: nothing else")
}

// RoleFiles are what a role of the pair needs on the host besides the
// networkd files: frr.conf and the floating addresses.
type RoleFiles struct {
	// FRRConf is the complete frr.conf (secrets in it) for the role; empty
	// when the model has no dynamic routing.
	FRRConf string
	// Daemons is /etc/frr/daemons for FRRConf (the protocol daemons it
	// needs), rendered as a deployment renders it: a freshly joined node b
	// never had a deployment turn ospfd on.
	Daemons string
	// Floating are the floating addresses by persistent .network file.
	Floating map[string][]string
	// Links are the persistent networkd files (.netdev and .network, by
	// base name in NetworkDir) of the interfaces that carry floating
	// addresses, as this node renders them (the floating addresses left
	// out). A standby renders them from the replicated plan within minutes
	// of a change (easyims-ha-render.timer); an address added on the
	// active node just before a failover (a new service /32) may not have
	// its interface on the standby yet, so the activation creates the
	// missing ones (never replaces one).
	Links map[string]string
}

// floatingLinks are the rendered files of the interfaces in floating.
func floatingLinks(rendered []Rendered, floating map[string][]string) map[string]string {
	out := map[string]string{}
	for _, r := range rendered {
		for name := range floating {
			if r.Name == name || r.Name == strings.TrimSuffix(name, ".network")+".netdev" {
				out[r.Name] = r.Content
			}
		}
	}
	return out
}
