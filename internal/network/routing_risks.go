package network

// Routing warnings (l3-routing-plan §5): risks the admin must acknowledge
// before a change is applied. Lock-out risks are raised on every change;
// risks that describe a standing choice (an import policy, iBGP, the
// management link as transit) only when the change introduces them, so
// the review isn't a wall of repeats.

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// docASN reports documentation ASNs (RFC 5398).
func docASN(a uint32) bool {
	return a >= 64496 && a <= 64511 || a >= 65536 && a <= 65551
}

// carriesManagement reports why interface n carries management traffic,
// or "" when it doesn't.
// announcesManagement says why announcing p touches the management network
// (it overlaps a subnet of a link that carries management traffic), or "".
func announcesManagement(m Model, p netip.Prefix, admin Admin) string {
	for _, f := range m.Interfaces {
		if !f.Enabled {
			continue
		}
		for _, c := range f.Addresses {
			cp, err := netip.ParsePrefix(c)
			if err != nil || cp.Bits() == cp.Addr().BitLen() || !cp.Masked().Overlaps(p) {
				continue
			}
			if why := carriesManagement(m, f.Name, admin); why != "" {
				return why
			}
		}
	}
	return ""
}

func carriesManagement(m Model, n string, admin Admin) string {
	f := m.Find(n)
	if f == nil {
		return ""
	}
	if sa, err := netip.ParseAddr(admin.ServerAddr); err == nil && hasAddr(f.Addresses, sa.Unmap()) {
		return fmt.Sprintf("your browser is connected to %s, an address on %s", sa.Unmap(), n)
	}
	if ca, err := netip.ParseAddr(admin.ClientAddr); err == nil && onSubnet(f.Addresses, ca.Unmap()) {
		return fmt.Sprintf("your browser (%s) is on %s's subnet", ca.Unmap(), n)
	}
	if m.Firewall != nil {
		for _, s := range m.Firewall.MgmtSources {
			p, err := netip.ParsePrefix(s)
			if err != nil {
				if a, err2 := netip.ParseAddr(s); err2 == nil {
					p = netip.PrefixFrom(a, a.BitLen())
				} else {
					continue
				}
			}
			for _, c := range f.Addresses {
				if cp, err := netip.ParsePrefix(c); err == nil && cp.Masked().Overlaps(p) {
					return fmt.Sprintf("the management sources (%s) are on %s", s, n)
				}
			}
		}
	}
	if f.Gateway4 != "" {
		return fmt.Sprintf("%s holds the default gateway, the way back to management clients on other networks", n)
	}
	return ""
}

func oldTransit(old Model, n string) bool { return old.Routing != nil && old.Routing.IsTransit(n) }

func oldNeighbor(old Model, addr string) *Neighbor {
	if old.Routing == nil || old.Routing.BGP == nil {
		return nil
	}
	for i := range old.Routing.BGP.Neighbors {
		if old.Routing.BGP.Neighbors[i].Address == addr {
			return &old.Routing.BGP.Neighbors[i]
		}
	}
	return nil
}

// routingRisks are the warnings for a change from old to m. st is the live
// state; delta the classified FRR delta (nil when FRR isn't running).
func routingRisks(st *agentapi.NetState, old, m Model, admin Admin, impacts []RoutingImpact, restart bool) []string {
	var w []string
	r := m.Routing
	if r == nil {
		if old.Routing != nil && st.Routing.Active {
			w = append(w, "Dynamic routing turns off: FRR stops, every learned route is withdrawn, and this host's prefixes are no longer announced.")
		}
		return w
	}
	introduced := old.Routing == nil
	if st.Routing.Active && !st.Routing.Managed {
		w = append(w, "FRR is already running with a configuration EasyIMS didn't write. Applying replaces it; the original files are kept and put back when dynamic routing is turned off.")
	}
	// The management path.
	for _, t := range r.Transits {
		if why := carriesManagement(m, t.Interface, admin); why != "" && !oldTransit(old, t.Interface) {
			w = append(w, fmt.Sprintf("%s carries management traffic (%s). Routing on the management link works, but a routing mistake there can cut you off: a dedicated transit VLAN is recommended. The import guard always rejects routes to your management sources and this host's own subnets.", t.Interface, why))
		}
	}
	ca, caErr := netip.ParseAddr(admin.ClientAddr)
	ca = ca.Unmap()
	for _, a := range r.Advertise {
		p, err := netip.ParsePrefix(a.Prefix)
		if err != nil {
			continue
		}
		if a.Kind == AdvCustom && a.Anchor && caErr == nil && !ca.IsLoopback() && p.Contains(ca) {
			w = append(w, fmt.Sprintf("%s has a discard route and covers your browser's address (%s): unless a more specific route reaches you, replies to you are discarded and the change is reverted.", p, ca))
		}
		isNew := !slices.ContainsFunc(oldAdvertised(old), func(o Advertised) bool { return o.Prefix == a.Prefix })
		if a.Kind != AdvServiceAddress && isNew {
			if why := announcesManagement(m, p, admin); why != "" {
				w = append(w, fmt.Sprintf("%s covers the management network (%s). This host doesn't forward: a router that prefers this announcement sends traffic for the other hosts in it here, where it is dropped. Announce it only if you mean to.", p, why))
			}
		}
		if a.Kind == AdvServiceAddress {
			if f := m.Find(a.Interface); f != nil && f.Kind == KindDummy && isNew {
				w = append(w, fmt.Sprintf("%s on %s becomes routed: hosts beyond the neighbors can reach it. Check that the services on it allow only the sources they should (Firewall tab).", p.Addr(), a.Interface))
			}
		}
	}
	// The default route.
	hasStaticDefault := slices.ContainsFunc(m.Interfaces, func(f Interface) bool { return f.Enabled && f.Gateway4 != "" })
	if r.Import.PreferLearnedDefault {
		w = append(w, "'Prefer a learned default' is on: the static default gateway becomes a fallback (distance 250) and a learned default takes over. If your browser is reached through the default route and the learned path can't reach you, the change is reverted.")
	} else if r.importAcceptsDefault(true) && hasStaticDefault && (introduced || !old.Routing.importAcceptsDefault(true)) {
		w = append(w, "The import policy accepts a default route, but the static default gateway stays in use: the learned default is used only if the static one's link goes down.")
	}
	if r.Import.Preset == ImportAll && (introduced || old.Routing.Import.Preset != ImportAll) {
		msg := "Import policy 'everything': every route the neighbors send is accepted, except those the guard rejects (routes to the management sources, this host's subnets and its own prefixes)"
		if len(r.Import.Reject) > 0 || r.Import.RejectUEPools {
			msg += " and those the reject list names"
		}
		w = append(w, msg+". The neighbors' max-prefix limits bound how many.")
	}
	if m.Firewall == nil || m.Firewall.Mode == FirewallOff {
		if introduced || (old.Firewall != nil && old.Firewall.Mode != FirewallOff) {
			w = append(w, "The firewall is off: BGP (TCP 179), OSPF and BFD are open to everyone, not only the configured neighbors.")
		}
	}
	if r.BGP != nil {
		if docASN(r.BGP.ASN) && (introduced || old.Routing.BGP == nil || old.Routing.BGP.ASN != r.BGP.ASN) {
			w = append(w, fmt.Sprintf("AS %d is reserved for documentation (RFC 5398); use the AS your network assigns.", r.BGP.ASN))
		}
		for _, n := range r.BGP.Neighbors {
			o := oldNeighbor(old, n.Address)
			if n.MaxPrefix > 10000 && (o == nil || o.MaxPrefix != n.MaxPrefix) {
				w = append(w, fmt.Sprintf("%s: a max-prefix of %d is high for a host that only needs a default and UE pools; a misbehaving neighbor can fill the routing table.", n.Address, n.MaxPrefix))
			}
			if n.Import != nil && (o == nil || o.Import == nil || o.Import.Preset != n.Import.Preset) {
				msg := fmt.Sprintf("%s has its own import policy (%s): routes from it go through that policy instead of the host's, which OSPF and the other neighbors keep. The guard still applies.", n.Address, n.Import.Preset)
				if n.Import.Preset == ImportAll {
					msg += " 'Everything' accepts all it sends; its max-prefix limit bounds how many."
				}
				w = append(w, msg)
			}
			if o != nil {
				continue
			}
			if n.RemoteASN == r.BGP.ASN {
				w = append(w, fmt.Sprintf("%s is an iBGP neighbor (same AS %d): routes it passes on keep their original next hop, which must be reachable from here, and iBGP needs a full mesh or a route reflector.", n.Address, n.RemoteASN))
			}
			if docASN(n.RemoteASN) {
				w = append(w, fmt.Sprintf("%s: AS %d is reserved for documentation (RFC 5398).", n.Address, n.RemoteASN))
			}
		}
	}
	// UE pool fallbacks resolved through the routing table.
	pools := m.UEPoolPrefixes()
	for _, rt := range append(RecursiveFallbacks(m, true), RecursiveFallbacks(m, false)...) {
		g, err := netip.ParseAddr(rt.Gateway)
		if err != nil {
			continue
		}
		if !slices.ContainsFunc(RecursiveFallbacks(old, g.Is4()), func(o Route) bool {
			return o.Destination == rt.Destination && o.Gateway == rt.Gateway
		}) {
			w = append(w, fmt.Sprintf("UE pool %s falls back to %s, resolved through the routing table: the fallback goes wherever OSPF or BGP learn %s from (a high-availability core's UPF address moves to the active node) and is used only while no route to the pool itself is learned. FRR holds this fallback: while FRR is stopped or restarting, the pool has no route at all.", rt.Destination, g, g))
		}
		if !r.importAccepts(netip.PrefixFrom(g, g.BitLen()), pools) {
			w = append(w, fmt.Sprintf("UE pool %s falls back to %s, but no import policy accepts a route to %s (the host's, used by OSPF, or a BGP neighbor's own): unless a static or connected route reaches it, the fallback never takes over.", rt.Destination, g, g))
		}
	}
	for _, t := range r.Transits {
		if l := t.OSPF; l != nil && r.OSPF != nil {
			hello, dead := l.Hello, l.Dead
			if hello == 0 {
				hello = defaultOSPFHello
			}
			if dead == 0 {
				dead = defaultOSPFDead
			}
			if dead != 4*hello && (l.Hello != 0 || l.Dead != 0) {
				w = append(w, fmt.Sprintf("%s: the dead interval (%d s) is usually four times the hello interval (%d s); both ends must use the same values.", t.Interface, dead, hello))
			}
		}
	}
	// What applying does to running sessions.
	if restart {
		w = append(w, "FRR restarts to start or stop a protocol daemon: every BGP session and OSPF adjacency drops and re-establishes.")
	}
	for _, i := range impacts {
		if i.Disruptive() && i.Class != ImpactProcess {
			w = append(w, fmt.Sprintf("Applying %s (%s).", i.Text, strings.Join(i.Lines, "; ")))
		}
	}
	// Drift.
	if st.Routing.Managed && st.Routing.FileChanged {
		w = append(w, "frr.conf was changed outside EasyIMS since the last apply; applying overwrites those changes (see Network > Dynamic routing for the difference, or capture it into Advanced first).")
	}
	return w
}

func oldAdvertised(old Model) []Advertised {
	if old.Routing == nil {
		return nil
	}
	return old.Routing.Advertise
}
