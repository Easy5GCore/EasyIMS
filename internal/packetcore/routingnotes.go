package packetcore

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// routingNotes says what is configured here: the declared UE pool routes,
// the BGP neighbors (up or not) and which pools the host learned.
func routingNotes(r UERouting) []string {
	var out []string
	for _, p := range r.Pools {
		var how string
		switch p.Source {
		case "learned":
			how = "declared as learned (no static route)"
		case "learned-with-fallback":
			how = "declared as learned, with a static fallback via " + orPlaceholder(p.Static, "the core")
		case "firewall":
			how = "named in the firewall's UE pools only, with no route declared"
		default:
			how = "declared as a static route via " + orPlaceholder(p.Static, "the core")
		}
		now := "no route in the routing table"
		switch p.Live {
		case "bgp":
			now = "learned over BGP (" + p.Via + ")"
		case "ospf":
			now = "learned over OSPF (" + p.Via + ")"
		case "static":
			now = "routed statically (" + p.Via + ")"
		case "connected":
			now = "directly connected (" + p.Via + ")"
		case "other":
			now = "routed (" + p.Via + ")"
		}
		if p.Learned != "" {
			now += ", as " + p.Learned
		}
		out = append(out, fmt.Sprintf("Configured here: %s is %s; now %s.", p.Pool, how, now))
	}
	if len(r.Neighbors) == 0 {
		if len(r.Pools) > 0 {
			out = append(out, "Configured here: no BGP neighbor, so the pools come from the static routes above.")
		}
		return out
	}
	for _, n := range r.Neighbors {
		st := "state unknown"
		switch {
		case n.Shutdown:
			st = "shut down"
		case n.State != "":
			st = strings.ToLower(n.State)
			if n.State == "Established" {
				st += fmt.Sprintf(", %d routes received, %d accepted", n.Received, n.Accepted)
			}
		}
		out = append(out, fmt.Sprintf("Configured here: BGP neighbor %s (AS %d, local AS %d) is %s.", n.Address, n.RemoteASN, r.ASN, st))
	}
	return out
}

// bgpSnippet is the core's side of a BGP session that announces the pools.
func bgpSnippet(in Inputs, pools []string) string {
	// The placeholder stays only when none of this host's addresses is in the
	// neighbor's subnet (no neighbor declared, or it is reached through a router).
	local := "<EasyIMS address on the transit>"
	placeholder := true
	if len(in.Routing.Neighbors) > 0 {
		if a := hostAddrFacing(in.HostAddrs, in.Routing.Neighbors[0].Address); a != "" {
			local, placeholder = a, false
		}
	}
	coreAS, easyAS := "<core AS>", "<EasyIMS AS>"
	if in.Routing.ASN != 0 {
		easyAS = strconv.FormatUint(uint64(in.Routing.ASN), 10)
	}
	if len(in.Routing.Neighbors) > 0 {
		n := in.Routing.Neighbors[0]
		coreAS = strconv.FormatUint(uint64(n.RemoteASN), 10)
	}
	var b strings.Builder
	if placeholder {
		b.WriteString("! No address of this EasyIMS host is in the BGP neighbor's subnet, so fill in the EasyIMS address the core can reach.\n")
	}
	for i, p := range pools {
		fmt.Fprintf(&b, "ip prefix-list UE_POOLS_TO_EASYIMS seq %d permit %s\n", (i+1)*5, p)
	}
	b.WriteString("route-map BGP_EASYIMS_OUT permit 10\n match ip address prefix-list UE_POOLS_TO_EASYIMS\nexit\nroute-map BGP_EASYIMS_OUT deny 100\nexit\n")
	b.WriteString("route-map BGP_EASYIMS_IN deny 100\nexit\n")
	fmt.Fprintf(&b, "router bgp %s\n no bgp default ipv4-unicast\n neighbor %s remote-as %s\n address-family ipv4 unicast\n", coreAS, local, easyAS)
	for _, p := range pools {
		fmt.Fprintf(&b, "  network %s\n", p)
	}
	fmt.Fprintf(&b, "  neighbor %s activate\n  neighbor %s route-map BGP_EASYIMS_IN in\n  neighbor %s route-map BGP_EASYIMS_OUT out\n exit-address-family\nexit", local, local, local)
	return b.String()
}

// hostAddrFacing is the host address (without prefix length) whose subnet
// contains the neighbor, or "" when there is none.
func hostAddrFacing(addrs []string, neighbor string) string {
	nb, err := netip.ParseAddr(neighbor)
	if err != nil {
		return ""
	}
	for _, c := range addrs {
		p, err := netip.ParsePrefix(c)
		if err == nil && p.Contains(nb) && p.Addr() != nb {
			return p.Addr().String()
		}
	}
	return ""
}
