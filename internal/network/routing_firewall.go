package network

// Firewall rules dynamic routing needs (l3-routing-plan §4.4): OSPF from
// each transit's subnet, BGP and BFD from the configured neighbors only.
// They sit between markers so `easyimsctl routing disable` can strip them
// from the live ruleset without the renderer.

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// routingRule is one accept rule for routing.
type routingRule struct {
	Service string // shown in the UI
	Iface   string
	Saddr   []string // nft saddr matches
	Match   string   // nft protocol match
	Proto   string   // for the UI and the audit: tcp, udp, ospf
	Ports   string
	From    string // shown in the UI
}

// bgpPeers splits the neighbors by family; multihop are those with BFD
// and multihop (BFD port 4784).
func bgpPeers(r *Routing) (all, bfd1, bfdMulti addrSet) {
	if r == nil || r.BGP == nil {
		return
	}
	for _, n := range r.BGP.Neighbors {
		a, err := netip.ParseAddr(n.Address)
		if err != nil {
			continue
		}
		add := func(s *addrSet) {
			if a.Is4() {
				s.v4 = append(s.v4, a.String())
			} else {
				s.v6 = append(s.v6, a.String())
			}
		}
		add(&all)
		if n.BFD && n.Multihop > 0 {
			add(&bfdMulti)
		} else if n.BFD {
			add(&bfd1)
		}
	}
	return
}

func transitSubnets(m Model, iface string) []string {
	f := m.Find(iface)
	if f == nil {
		return nil
	}
	var out []string
	for _, a := range f.Addresses {
		p, err := netip.ParsePrefix(a)
		if err == nil && p.Addr().Is4() {
			out = append(out, p.Masked().String())
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func setOrList(name string, l []string, v6 bool) string {
	if len(l) == 0 {
		return ""
	}
	fam := "ip"
	if v6 {
		fam = "ip6"
	}
	if name != "" {
		return fmt.Sprintf("%s saddr @%s", fam, name)
	}
	return fmt.Sprintf("%s saddr { %s }", fam, strings.Join(l, ", "))
}

// routingRules are the accept rules, in render order.
func routingRules(m Model) []routingRule {
	r := m.Routing
	if r == nil {
		return nil
	}
	var out []routingRule
	if r.OSPF != nil {
		for _, t := range r.Transits {
			if t.OSPF == nil {
				continue
			}
			subs := transitSubnets(m, t.Interface)
			if len(subs) > 0 {
				out = append(out, routingRule{Service: "OSPF on " + t.Interface, Iface: t.Interface, Saddr: []string{setOrList("", subs, false)},
					Match: "meta l4proto 89", Proto: "ospf", From: strings.Join(subs, ", ")})
			}
			if r.OSPF.IPv6 {
				out = append(out, routingRule{Service: "OSPFv3 on " + t.Interface, Iface: t.Interface, Saddr: []string{"ip6 saddr fe80::/10"},
					Match: "meta l4proto 89", Proto: "ospf", From: "fe80::/10"})
			}
			if t.OSPF.BFD {
				s := []string{}
				if len(subs) > 0 {
					s = append(s, setOrList("", subs, false))
				}
				if r.OSPF.IPv6 {
					s = append(s, "ip6 saddr fe80::/10")
				}
				out = append(out, routingRule{Service: "BFD for OSPF on " + t.Interface, Iface: t.Interface, Saddr: s,
					Match: "udp dport { 3784, 3785 }", Proto: "udp", Ports: "3784-3785", From: strings.Join(subs, ", ")})
			}
		}
	}
	all, bfd1, bfdm := bgpPeers(r)
	both := func(s addrSet, name string) []string {
		var out []string
		if len(s.v4) > 0 {
			out = append(out, setOrList(name+"_v4", s.v4, false))
		}
		if len(s.v6) > 0 {
			out = append(out, setOrList(name+"_v6", s.v6, true))
		}
		return out
	}
	if !all.empty() {
		out = append(out, routingRule{Service: "BGP", Saddr: both(all, "bgp_peers"), Match: "tcp dport 179", Proto: "tcp", Ports: "179", From: "BGP neighbors"})
	}
	lit := func(s addrSet) []string {
		var out []string
		if len(s.v4) > 0 {
			out = append(out, setOrList("", s.v4, false))
		}
		if len(s.v6) > 0 {
			out = append(out, setOrList("", s.v6, true))
		}
		return out
	}
	if !bfd1.empty() {
		out = append(out, routingRule{Service: "BFD for BGP (single-hop)", Saddr: lit(bfd1), Match: "udp dport { 3784, 3785 }", Proto: "udp", Ports: "3784-3785", From: "BGP neighbors with BFD"})
	}
	if !bfdm.empty() {
		out = append(out, routingRule{Service: "BFD for BGP (multihop)", Saddr: lit(bfdm), Match: "udp dport 4784", Proto: "udp", Ports: "4784", From: "multihop BGP neighbors with BFD"})
	}
	return out
}

// renderRoutingSets writes the BGP peer sets (inside the table).
func renderRoutingSets(m Model, w func(string, ...any)) {
	all, _, _ := bgpPeers(m.Routing)
	if all.empty() {
		return
	}
	w("\t%s", agentapi.RoutingFirewallBegin)
	if len(all.v4) > 0 {
		w("\tset bgp_peers_v4 {\n\t\ttype ipv4_addr\n\t\telements = { %s }\n\t}", strings.Join(all.v4, ", "))
	}
	if len(all.v6) > 0 {
		w("\tset bgp_peers_v6 {\n\t\ttype ipv6_addr\n\t\telements = { %s }\n\t}", strings.Join(all.v6, ", "))
	}
	w("\t%s", agentapi.RoutingFirewallEnd)
}

// renderRoutingRules writes the accept rules (and, in scoped mode, the
// drops for everyone else) inside the input chain.
func renderRoutingRules(m Model, mode string, w func(string, ...any)) {
	rules := routingRules(m)
	if len(rules) == 0 {
		return
	}
	w("\t\t%s", agentapi.RoutingFirewallBegin)
	for _, r := range rules {
		iif := ""
		if r.Iface != "" {
			iif = fmt.Sprintf("iifname %q", r.Iface)
		}
		for _, s := range r.Saddr {
			w("\t\t%s accept comment %q", join(iif, s, r.Match), r.Service)
		}
	}
	if mode == FirewallScoped {
		w("\t\ttcp dport 179 drop comment %q", "BGP: everyone else")
		w("\t\tmeta l4proto 89 drop comment %q", "OSPF: everyone else")
		w("\t\tudp dport { 3784, 3785, 4784 } drop comment %q", "BFD: everyone else")
	}
	w("\t\t%s", agentapi.RoutingFirewallEnd)
}

// RoutingServiceRules are the routing rules as read-only rows for the
// Firewall tab.
func RoutingServiceRules(m Model) []ServiceRule {
	var out []ServiceRule
	for _, r := range routingRules(m) {
		from := r.From
		if r.Iface != "" {
			from += " on " + r.Iface
		}
		out = append(out, ServiceRule{Service: "Dynamic routing: " + r.Service, Proto: r.Proto, Ports: r.Ports, From: from})
	}
	return out
}

// routingExposure tells the audit about routing listeners: bgpd on 179,
// bfdd on 3784, 3785 and 4784.
func routingExposure(m Model, l Listener) (service, detail string, ok bool) {
	for _, r := range routingRules(m) {
		if r.Proto == l.Proto && portIn(r.Ports, l.Port) {
			return "Dynamic routing (" + r.Service + ")", "allowed for dynamic routing from the " + r.From, true
		}
	}
	return "", "", false
}
