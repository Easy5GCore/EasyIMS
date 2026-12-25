package agent

import (
	"bufio"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// networkd forgets the routes it made when it restarts (the boot's handover
// from the initrd's networkd counts, as does a systemd upgrade): the new
// instance finds them in the kernel and files them as foreign. EasyIMS sets
// ManageForeignRoutes=no, so that FRR's routes survive a reload, and a route
// dropped from a .network file then stays in the kernel for good. The agent
// removes those itself, after networkd has reconfigured the link.

// fileRoute is a route a .network file asks networkd for.
type fileRoute struct {
	Link        string
	Destination netip.Prefix
	Gateway     netip.Addr // invalid: no gateway
	Metric      uint32
	Table       int
}

func (r fileRoute) key() string {
	return r.Link + " " + r.Destination.String() + " " + r.Gateway.String() + " " +
		strconv.FormatUint(uint64(r.Metric), 10) + " " + strconv.Itoa(r.Table)
}

// networkRoutes lists the routes a .network file configures: its [Route]
// sections and the [Network] section's Gateway= (a default route). The link
// is the file's [Match] Name=; a file matching several links, or none by
// name, yields nothing (EasyIMS writes one name per file).
func networkRoutes(content string) []fileRoute {
	var (
		link    string
		section string
		out     []fileRoute
		cur     map[string]string
		pending []map[string]string
		gws     []string
	)
	flush := func() {
		if cur != nil {
			pending = append(pending, cur)
			cur = nil
		}
	}
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			flush()
			section = line[1 : len(line)-1]
			if section == "Route" {
				cur = map[string]string{}
			}
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch section {
		case "Match":
			if k == "Name" {
				link = v
			}
		case "Network":
			if k == "Gateway" {
				gws = append(gws, v)
			}
		case "Route":
			cur[k] = v
		}
	}
	flush()
	if link == "" || strings.ContainsAny(link, " *?[") {
		return nil
	}
	for _, g := range gws {
		pending = append(pending, map[string]string{"Gateway": g})
	}
	for _, kv := range pending {
		var r fileRoute
		r.Link = link
		if g := kv["Gateway"]; g != "" {
			a, err := netip.ParseAddr(g)
			if err != nil {
				continue // _dhcp4 and the like: networkd's own
			}
			r.Gateway = a
		}
		if d := kv["Destination"]; d != "" {
			p, err := netip.ParsePrefix(d)
			if err != nil {
				a, aerr := netip.ParseAddr(d)
				if aerr != nil {
					continue
				}
				p = netip.PrefixFrom(a, a.BitLen())
			}
			r.Destination = p.Masked()
		} else if r.Gateway.IsValid() {
			r.Destination = netip.PrefixFrom(netip.IPv4Unspecified(), 0)
			if r.Gateway.Is6() {
				r.Destination = netip.PrefixFrom(netip.IPv6Unspecified(), 0)
			}
		} else {
			continue
		}
		r.Table = unix.RT_TABLE_MAIN
		if t := kv["Table"]; t != "" {
			n, err := strconv.Atoi(t)
			if err != nil {
				continue // a named table: not one EasyIMS writes
			}
			r.Table = n
		}
		// networkd's default metric: 0 for IPv4, 1024 for IPv6.
		if r.Destination.Addr().Is6() {
			r.Metric = 1024
		}
		if m := kv["Metric"]; m != "" {
			n, err := strconv.ParseUint(m, 10, 32)
			if err != nil {
				continue
			}
			r.Metric = uint32(n)
		}
		out = append(out, r)
	}
	return out
}

// droppedRoutes lists the routes the .network files in before configure and
// those in after (file name -> content) no longer do.
func droppedRoutes(before, after map[string]string) []fileRoute {
	keep := map[string]bool{}
	for name, c := range after {
		if strings.HasSuffix(name, ".network") {
			for _, r := range networkRoutes(c) {
				keep[r.key()] = true
			}
		}
	}
	var out []fileRoute
	seen := map[string]bool{}
	for name, c := range before {
		if !strings.HasSuffix(name, ".network") {
			continue
		}
		for _, r := range networkRoutes(c) {
			if k := r.key(); !keep[k] && !seen[k] {
				seen[k] = true
				out = append(out, r)
			}
		}
	}
	return out
}

// staleRoute reports whether k is r as networkd made it: protocol static,
// on r's link, same destination, gateway, metric and table. Routes of FRR
// (bgp, ospf, zebra's statics) and routes added by hand (protocol boot) never
// match.
func staleRoute(k netlink.Route, r fileRoute, linkIndex int) bool {
	if k.Protocol != unix.RTPROT_STATIC || k.LinkIndex != linkIndex || k.Table != r.Table ||
		k.Priority != int(r.Metric) || k.Type != unix.RTN_UNICAST {
		return false
	}
	dst := netip.PrefixFrom(netip.IPv4Unspecified(), 0)
	if r.Destination.Addr().Is6() {
		dst = netip.PrefixFrom(netip.IPv6Unspecified(), 0)
	}
	if k.Dst != nil {
		p, ok := prefixOf(k.Dst)
		if !ok {
			return false
		}
		dst = p
	}
	if dst != r.Destination {
		return false
	}
	if !r.Gateway.IsValid() {
		return k.Gw == nil
	}
	g, ok := netip.AddrFromSlice(k.Gw)
	return ok && g.Unmap() == r.Gateway
}

func prefixOf(n *net.IPNet) (netip.Prefix, bool) {
	a, ok := netip.AddrFromSlice(n.IP)
	if !ok {
		return netip.Prefix{}, false
	}
	a = a.Unmap()
	ones, _ := n.Mask.Size()
	return netip.PrefixFrom(a, ones).Masked(), true
}

// removeStaleRoutes deletes the dropped routes networkd left in the kernel.
// It returns what it removed, for the log; failures are not fatal (the
// route only lingers, as it did before).
func removeStaleRoutes(dropped []fileRoute) (removed []string, errs []string) {
	for _, r := range dropped {
		l, err := netlink.LinkByName(r.Link)
		if err != nil {
			continue // the link is gone, and its routes with it
		}
		fam := netlink.FAMILY_V4
		if r.Destination.Addr().Is6() {
			fam = netlink.FAMILY_V6
		}
		ks, err := netlink.RouteListFiltered(fam, &netlink.Route{Table: r.Table, LinkIndex: l.Attrs().Index},
			netlink.RT_FILTER_TABLE|netlink.RT_FILTER_OIF)
		if err != nil {
			errs = append(errs, r.key()+": "+err.Error())
			continue
		}
		for _, k := range ks {
			if !staleRoute(k, r, l.Attrs().Index) {
				continue
			}
			if err := netlink.RouteDel(&k); err != nil && err != unix.ESRCH {
				errs = append(errs, r.key()+": "+err.Error())
				continue
			}
			removed = append(removed, r.key())
		}
	}
	return removed, errs
}

// readNetworkFiles reads the managed .network files (name -> content).
func readNetworkFiles(names []string, read func(string) ([]byte, error)) map[string]string {
	out := map[string]string{}
	for _, n := range names {
		if !strings.HasSuffix(n, ".network") {
			continue
		}
		if b, err := read(n); err == nil {
			out[n] = string(b)
		}
	}
	return out
}
