package network

// The FRR renderer (ADR-0023 §3). frr.conf is written in FRR 10.5's
// canonical `show running-config` form: `frr defaults traditional` pinned,
// no hostname, no line whose value is FRR's default, contexts in running-
// config order. frr-reload.py then computes an empty delta for an unchanged
// model, so an apply never resets a session by accident; the golden test
// (routing_canon_test.go) proves it against FRR containers.

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Files EasyIMS writes for FRR.
const (
	FRRConfPath        = "/etc/frr/frr.conf"
	FRRDaemonsPath     = "/etc/frr/daemons"
	FRRExporterPath    = "/etc/default/prometheus-frr-exporter"
	FRRPromTargetsPath = "/etc/prometheus/easyims-frr-targets.json"
	// DefaultFRRExporterPort is prometheus-frr-exporter's usual port; EasyIMS
	// binds it to 127.0.0.1.
	DefaultFRRExporterPort = 9342
	bfdProfileName         = "easyims"
)

// Names of the generated FRR objects.
const (
	plExport     = "EASYIMS-EXPORT-V4"
	plImport     = "EASYIMS-IMPORT-V4"
	plGuard      = "EASYIMS-GUARD-V4"
	plReject     = "EASYIMS-REJECT-V4"
	plOSPFExport = "EASYIMS-OSPF-EXPORT-V4"
	plExport6    = "EASYIMS-EXPORT-V6"
	plImport6    = "EASYIMS-IMPORT-V6"
	plGuard6     = "EASYIMS-GUARD-V6"
	plReject6    = "EASYIMS-REJECT-V6"
	plOSPF6Exp   = "EASYIMS-OSPF6-EXPORT-V6"
	rmIn         = "EASYIMS-IN"
	rmOut        = "EASYIMS-OUT"
	rmIn6        = "EASYIMS-IN-V6"
	rmOut6       = "EASYIMS-OUT-V6"
	rmOSPFExp    = "EASYIMS-OSPF-EXPORT"
	rmOSPF6Exp   = "EASYIMS-OSPF6-EXPORT"
)

// neighborSuffix names a neighbor's own import objects: its address with
// the dots and colons as dashes.
func neighborSuffix(addr string) string {
	return strings.NewReplacer(".", "-", ":", "-").Replace(addr)
}

// neighborImportNames are the prefix-lists and route-map of a neighbor
// with its own import policy (the guard's list is shared).
func neighborImportNames(addr string, v4 bool) (imp, rej, rm string) {
	sfx := "-" + neighborSuffix(addr)
	if v4 {
		return plImport + sfx, plReject + sfx, rmIn + sfx
	}
	return plImport6 + sfx, plReject6 + sfx, rmIn6 + sfx
}

// KeyChainName is the key chain of a transit link's OSPF HMAC key.
func KeyChainName(iface string) string { return "EASYIMS-OSPF-" + iface }

// FRRInput is what the renderer needs besides the model.
type FRRInput struct {
	// Guard are prefixes a learned route may never be inside or cover,
	// besides the ones the model gives (connected subnets, our own
	// prefixes): the management sources and the admin's address.
	Guard []netip.Prefix
	// ExporterPort is prometheus-frr-exporter's port on 127.0.0.1.
	ExporterPort int
	// HA, set on a node of an HA pair, renders the node's own identity,
	// the role's OSPF cost on the floating interfaces and the BGP network
	// statements for the active role only.
	HA *HA
	// CorePools are the packet core's current UE address pools, learned
	// from the core. They are always accepted from the BGP neighbours, on
	// top of the import preset, so the pools the core announces are tracked
	// without a frozen accept list: a pool added to the core is accepted on
	// the next render. Empty: nothing is added (the render is then identical
	// to before this field existed).
	CorePools []netip.Prefix
}

// FRRFiles are the rendered FRR files. Conf has «secret:…» placeholders.
type FRRFiles struct {
	Conf        string
	Daemons     string
	Exporter    string
	PromTargets string
	// Running are the protocol daemons that run besides watchfrr, zebra,
	// mgmtd and staticd.
	Running []string
}

// fixedGuard4 and fixedGuard6 are never accepted: host-local, link-local,
// multicast and "this network".
var fixedGuard4 = []string{"0.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "224.0.0.0/4"}
var fixedGuard6 = []string{"::/8", "fe80::/10", "ff00::/8"}

// GuardPrefixes are the prefixes the guard protects for model m (besides
// the extra ones in in): the fixed ranges, connected subnets and every
// prefix this host advertises.
func GuardPrefixes(m Model, extra []netip.Prefix) []netip.Prefix {
	var out []netip.Prefix
	add := func(p netip.Prefix) {
		p = p.Masked()
		if p.Bits() == 0 || slices.Contains(out, p) {
			return
		}
		out = append(out, p)
	}
	for _, s := range append(slices.Clone(fixedGuard4), fixedGuard6...) {
		add(netip.MustParsePrefix(s))
	}
	for _, p := range m.connected() {
		if p.Addr().Is6() && p.Addr().IsLinkLocalUnicast() {
			continue
		}
		add(p)
	}
	if m.Routing != nil {
		for _, a := range m.Routing.Advertise {
			if p, err := netip.ParsePrefix(a.Prefix); err == nil {
				add(p)
			}
		}
	}
	for _, p := range extra {
		add(p)
	}
	return out
}

// guardEntry is one prefix-list entry of the guard.
type guardEntry struct {
	p      netip.Prefix
	inside bool // "le max": the prefix and everything inside it
}

// GuardEntries enumerates the guard as prefix-list entries: each guarded
// prefix with everything inside it, and each of its covering supernets
// (down to /1) as an exact entry. Entries another entry already matches are
// left out.
func guardEntries(guarded []netip.Prefix) []guardEntry {
	var inside []netip.Prefix
	for _, g := range guarded {
		inside = append(inside, g.Masked())
	}
	// Drop a guarded prefix inside another one.
	var keep []netip.Prefix
	for i, a := range inside {
		redundant := false
		for j, b := range inside {
			if i != j && b.Bits() <= a.Bits() && b.Contains(a.Addr()) && (b.Bits() < a.Bits() || j < i) {
				redundant = true
				break
			}
		}
		if !redundant {
			keep = append(keep, a)
		}
	}
	covered := func(p netip.Prefix) bool {
		for _, k := range keep {
			if k.Addr().Is4() == p.Addr().Is4() && k.Bits() <= p.Bits() && k.Contains(p.Addr()) {
				return true
			}
		}
		return false
	}
	var out []guardEntry
	seen := map[netip.Prefix]bool{}
	for _, k := range keep {
		out = append(out, guardEntry{p: k, inside: true})
		seen[k] = true
		for l := k.Bits() - 1; l >= 1; l-- {
			s, _ := k.Addr().Prefix(l)
			if seen[s] || covered(s) {
				continue
			}
			seen[s] = true
			out = append(out, guardEntry{p: s})
		}
	}
	slices.SortFunc(out, func(a, b guardEntry) int {
		if c := a.p.Addr().Compare(b.p.Addr()); c != 0 {
			return c
		}
		return a.p.Bits() - b.p.Bits()
	})
	return out
}

func (e guardEntry) String() string {
	if e.inside {
		return fmt.Sprintf("%s le %d", e.p, e.p.Addr().BitLen())
	}
	return e.p.String()
}

// GuardDescription explains the guard in plain words, for the wizard.
func GuardDescription(m Model, in FRRInput) []string {
	var out []string
	if in.HA != nil {
		m = in.HA.identity(m)
		in.Guard = append(slices.Clone(in.Guard), in.HA.guardExtra()...)
	}
	for _, p := range GuardPrefixes(m, in.Guard) {
		why := ""
		switch {
		case slices.Contains(fixedGuard4, p.String()) || slices.Contains(fixedGuard6, p.String()):
			why = "host-local, link-local, multicast or reserved"
		case slices.Contains(in.Guard, p):
			why = "management sources or your browser's address"
		case slices.Contains(m.connected(), p):
			why = "a connected subnet"
		default:
			why = "a prefix this host announces"
		}
		out = append(out, fmt.Sprintf("%s (and anything inside or covering it): %s", p, why))
	}
	return out
}

// importEntries turns the import policy into prefix-list entries for one
// family. A nil result means the list is empty (accept nothing).
func importEntries(ip *ImportPolicy, pools, corePools []netip.Prefix, v4 bool) []string {
	def, all := "0.0.0.0/0", "0.0.0.0/0 le 32"
	if !v4 {
		def, all = "::/0", "::/0 le 128"
	}
	var poolEntries []string
	for _, u := range pools {
		if u.Addr().Is4() != v4 {
			continue
		}
		poolEntries = append(poolEntries, poolEntry(u))
	}
	switch ip.Preset {
	case ImportAll:
		return []string{all}
	case ImportDefaultAndPool:
		return append([]string{def}, poolEntries...)
	case ImportDefaultOnly:
		return []string{def}
	case ImportUEPools:
		return poolEntries
	case ImportCustom:
		var out []string
		seen := map[string]bool{}
		for _, e := range ip.Accept {
			p, ge, le, err := parseImportEntry(e)
			if err != nil || p.Addr().Is4() != v4 {
				continue
			}
			s := p.String()
			if ge != 0 {
				s += " ge " + strconv.Itoa(ge)
			}
			if le != 0 {
				s += " le " + strconv.Itoa(le)
			}
			out = append(out, s)
			seen[p.String()] = true
		}
		// The core's own UE pools are always accepted, on top of the list.
		for _, u := range corePools {
			if u.Addr().Is4() != v4 || seen[u.Masked().String()] {
				continue
			}
			out = append(out, poolEntry(u.Masked()))
			seen[u.Masked().String()] = true
		}
		return out
	}
	return nil
}

// poolEntry renders one pool prefix as a prefix-list entry (a /32 or /128
// exactly, anything else with "le <max>").
func poolEntry(u netip.Prefix) string {
	if u.Bits() == u.Addr().BitLen() {
		return u.String()
	}
	return fmt.Sprintf("%s le %d", u, u.Addr().BitLen())
}

// unionPrefixes returns a then b, each network once (masked). When b is
// empty it returns a unchanged, so a render without core pools is identical.
func unionPrefixes(a, b []netip.Prefix) []netip.Prefix {
	if len(b) == 0 {
		return a
	}
	out := make([]netip.Prefix, 0, len(a)+len(b))
	seen := map[netip.Prefix]bool{}
	add := func(p netip.Prefix) {
		m := p.Masked()
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	for _, p := range a {
		add(p)
	}
	for _, p := range b {
		add(p)
	}
	return out
}

// rejectEntries are the prefix-list entries of the import reject list for
// one family: the reject entries as written, then every UE pool with
// everything inside it when the UE pools are rejected.
func rejectEntries(ip *ImportPolicy, pools []netip.Prefix, v4 bool) []string {
	var out []string
	add := func(s string) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for _, e := range ip.Reject {
		p, ge, le, err := parseImportEntry(e)
		if err != nil || p.Addr().Is4() != v4 {
			continue
		}
		s := p.String()
		if ge != 0 {
			s += " ge " + strconv.Itoa(ge)
		}
		if le != 0 {
			s += " le " + strconv.Itoa(le)
		}
		add(s)
	}
	if ip.RejectUEPools {
		for _, u := range pools {
			if u.Addr().Is4() != v4 {
				continue
			}
			if u.Bits() == u.Addr().BitLen() {
				add(u.String())
			} else {
				add(fmt.Sprintf("%s le %d", u, u.Addr().BitLen()))
			}
		}
	}
	return out
}

type confWriter struct{ b strings.Builder }

func (w *confWriter) l(format string, a ...any) { fmt.Fprintf(&w.b, format+"\n", a...) }
func (w *confWriter) bang()                     { w.l("!") }

// stubArea is the area stub (advertised) addresses go into: the first
// OSPF transit's.
func (r *Routing) stubArea() string {
	for _, t := range r.ospfLinks() {
		return t.OSPF.Area
	}
	return "0.0.0.0"
}

// prefixes returns the advertised prefixes of one family announced via proto.
func (r *Routing) advertised(proto string, v4 bool, kinds ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, a := range r.Advertise {
		p, err := netip.ParsePrefix(a.Prefix)
		if err != nil || p.Addr().Is4() != v4 || !slices.Contains(a.Via, proto) {
			continue
		}
		if len(kinds) > 0 && !slices.Contains(kinds, a.Kind) {
			continue
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, comparePrefix)
	return out
}

func comparePrefix(a, b netip.Prefix) int {
	if c := a.Addr().Compare(b.Addr()); c != 0 {
		return c
	}
	return a.Bits() - b.Bits()
}

func (r *Routing) anchors(v4 bool) []netip.Prefix {
	var out []netip.Prefix
	for _, a := range r.Advertise {
		p, err := netip.ParsePrefix(a.Prefix)
		if err == nil && a.Kind == AdvCustom && a.Anchor && p.Addr().Is4() == v4 && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, comparePrefix)
	return out
}

// FallbackDistance is the administrative distance of a UE pool's fallback:
// above every learned route (OSPF 110, eBGP 20, iBGP 200).
const FallbackDistance = 250

// RecursiveFallbacks are the UE pool fallbacks of one address family whose
// gateway FRR resolves through the routing table (Route.Recursive), in
// the model's order.
func RecursiveFallbacks(m Model, v4 bool) []Route {
	var out []Route
	for _, r := range m.Routes {
		if !r.Recursive || r.Purpose != PurposeUEPool || r.Source != SourceLearnedFallback {
			continue
		}
		p, err := netip.ParsePrefix(r.Destination)
		g, gerr := netip.ParseAddr(r.Gateway)
		if err != nil || gerr != nil || p.Addr().Is4() != v4 || g.Is4() != v4 {
			continue
		}
		out = append(out, r)
	}
	return out
}

func (r *Routing) neighbors(v4 bool) []Neighbor {
	var out []Neighbor
	if r.BGP == nil {
		return out
	}
	for _, n := range r.BGP.Neighbors {
		if a, err := netip.ParseAddr(n.Address); err == nil && a.Is4() == v4 {
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(a, b Neighbor) int {
		return netip.MustParseAddr(a.Address).Compare(netip.MustParseAddr(b.Address))
	})
	return out
}

// RenderFRR renders the FRR files for m (normalized and valid, Routing set).
func RenderFRR(m Model, in FRRInput) FRRFiles {
	var costs map[string]string
	if in.HA != nil {
		m = in.HA.routingPolicy(in.HA.identity(m))
		costs = in.HA.costLines(m)
		in.Guard = append(slices.Clone(in.Guard), in.HA.guardExtra()...)
	}
	r := m.Routing
	if in.ExporterPort == 0 {
		in.ExporterPort = DefaultFRRExporterPort
	}
	pools := unionPrefixes(m.UEPoolPrefixes(), in.CorePools)
	ospf6 := r.OSPF != nil && r.OSPF.IPv6
	bgp6 := len(r.neighbors(false)) > 0
	bgp4 := len(r.neighbors(true)) > 0
	ospf4 := r.OSPF != nil
	rid := m.ResolvedRouterID()

	w := &confWriter{}
	w.l("frr defaults traditional")
	w.l("log syslog informational")
	w.l("service integrated-vtysh-config")
	w.bang()

	guard := guardEntries(GuardPrefixes(m, in.Guard))
	plist := func(name string, entries []string) {
		for i, e := range entries {
			kw := "ip"
			if strings.Contains(strings.Fields(e)[0], ":") {
				kw = "ipv6"
			}
			w.l("%s prefix-list %s seq %d permit %s", kw, name, (i+1)*5, e)
		}
	}
	strs := func(ps []netip.Prefix) []string {
		var out []string
		for _, p := range ps {
			out = append(out, p.String())
		}
		return out
	}
	var g4, g6 []string
	for _, e := range guard {
		if e.p.Addr().Is4() {
			g4 = append(g4, e.String())
		} else {
			g6 = append(g6, e.String())
		}
	}
	use4 := bgp4 || ospf4
	use6 := bgp6 || ospf6
	imp4, imp6 := importEntries(&r.Import, pools, in.CorePools, true), importEntries(&r.Import, pools, in.CorePools, false)
	rej4, rej6 := rejectEntries(&r.Import, pools, true), rejectEntries(&r.Import, pools, false)
	// Neighbors with their own import policy get their own lists.
	type ownImport struct {
		n            Neighbor
		v4           bool
		imp, rej     []string
		pli, plr, rm string
	}
	var own []ownImport
	for _, v4 := range []bool{true, false} {
		for _, n := range r.neighbors(v4) {
			if n.Import == nil {
				continue
			}
			o := ownImport{n: n, v4: v4, imp: importEntries(n.Import, pools, in.CorePools, v4), rej: rejectEntries(n.Import, pools, v4)}
			o.pli, o.plr, o.rm = neighborImportNames(n.Address, v4)
			own = append(own, o)
		}
	}
	exp4, exp6 := strs(r.advertised(ProtoBGP, true)), strs(r.advertised(ProtoBGP, false))
	ospfExp4 := strs(r.advertised(ProtoOSPF, true, AdvCustom))
	ospfExp6 := strs(r.advertised(ProtoOSPF, false, AdvCustom))
	n4 := 0
	if bgp4 {
		plist(plExport, exp4)
		n4 += len(exp4)
	}
	if use4 {
		plist(plImport, imp4)
		plist(plGuard, g4)
		plist(plReject, rej4)
		n4 += len(imp4) + len(g4) + len(rej4)
		for _, o := range own {
			if o.v4 {
				plist(o.pli, o.imp)
				plist(o.plr, o.rej)
				n4 += len(o.imp) + len(o.rej)
			}
		}
	}
	if ospf4 {
		plist(plOSPFExport, ospfExp4)
		n4 += len(ospfExp4)
	}
	if n4 > 0 {
		w.bang()
	}
	n6 := 0
	if bgp6 {
		plist(plExport6, exp6)
		n6 += len(exp6)
	}
	if use6 {
		plist(plImport6, imp6)
		plist(plGuard6, g6)
		plist(plReject6, rej6)
		n6 += len(imp6) + len(g6) + len(rej6)
		for _, o := range own {
			if !o.v4 {
				plist(o.pli, o.imp)
				plist(o.plr, o.rej)
				n6 += len(o.imp) + len(o.rej)
			}
		}
	}
	if ospf6 {
		plist(plOSPF6Exp, ospfExp6)
		n6 += len(ospfExp6)
	}
	if n6 > 0 {
		w.bang()
	}

	// Route maps: export through the prefix-list with a final deny; import
	// through the guard (deny 5), the reject list (deny 7), then the import
	// list, then a final deny.
	rmap := func(name, action string, seq int, match string) {
		w.l("route-map %s %s %d", name, action, seq)
		if match != "" {
			w.l(" %s", match)
		}
		w.l("exit")
		w.bang()
	}
	inMap := func(name, kw, guardPL, rejectPL, importPL string, guard, reject, imp []string) {
		if len(guard) > 0 {
			rmap(name, "deny", 5, fmt.Sprintf("match %s address prefix-list %s", kw, guardPL))
		}
		if len(reject) > 0 {
			rmap(name, "deny", 7, fmt.Sprintf("match %s address prefix-list %s", kw, rejectPL))
		}
		if len(imp) > 0 {
			rmap(name, "permit", 10, fmt.Sprintf("match %s address prefix-list %s", kw, importPL))
		}
		rmap(name, "deny", 100, "")
	}
	outMap := func(name, kw, pl string, exp []string) {
		if len(exp) > 0 {
			rmap(name, "permit", 10, fmt.Sprintf("match %s address prefix-list %s", kw, pl))
		}
		rmap(name, "deny", 100, "")
	}
	if bgp4 {
		outMap(rmOut, "ip", plExport, exp4)
	}
	if use4 {
		inMap(rmIn, "ip", plGuard, plReject, plImport, g4, rej4, imp4)
	}
	if bgp6 {
		outMap(rmOut6, "ipv6", plExport6, exp6)
	}
	if use6 {
		inMap(rmIn6, "ipv6", plGuard6, plReject6, plImport6, g6, rej6, imp6)
	}
	for _, o := range own {
		if o.v4 {
			inMap(o.rm, "ip", plGuard, o.plr, o.pli, g4, o.rej, o.imp)
		} else {
			inMap(o.rm, "ipv6", plGuard6, o.plr, o.pli, g6, o.rej, o.imp)
		}
	}
	if ospf4 && len(ospfExp4) > 0 {
		outMap(rmOSPFExp, "ip", plOSPFExport, ospfExp4)
	}
	if ospf6 && len(ospfExp6) > 0 {
		outMap(rmOSPF6Exp, "ipv6", plOSPF6Exp, ospfExp6)
	}

	// Key chains for HMAC-SHA OSPF keys.
	links := r.ospfLinks()
	slices.SortFunc(links, func(a, b Transit) int { return strings.Compare(a.Interface, b.Interface) })
	for _, t := range links {
		l := t.OSPF
		if l.Auth == AuthNone || l.Auth == AuthMD5 {
			continue
		}
		w.l("key chain %s", KeyChainName(t.Interface))
		w.l(" key %d", l.KeyID)
		w.l("  cryptographic-algorithm %s", l.Auth)
		w.l("  key-string «secret:%s»", agentapi.RoutingSecretName("ospf", t.Interface))
		w.l(" exit")
		w.l("exit")
		w.bang()
	}

	// Discard routes that anchor advertised aggregates.
	an4, an6 := r.anchors(true), r.anchors(false)
	for _, p := range an4 {
		w.l("ip route %s blackhole", p)
	}
	if len(an4) > 0 {
		w.bang()
	}
	for _, p := range an6 {
		w.l("ipv6 route %s blackhole", p)
	}
	if len(an6) > 0 {
		w.bang()
	}

	// UE pool fallbacks through a gateway resolved over the routing table
	// (a high-availability core's floating UPF address): distance 250, so
	// a learned route to the pool wins while it exists, and zebra moves the
	// fallback to wherever the gateway is learned from.
	fb4, fb6 := RecursiveFallbacks(m, true), RecursiveFallbacks(m, false)
	for _, f := range fb4 {
		w.l("ip route %s %s %d", f.Destination, f.Gateway, FallbackDistance)
	}
	if len(fb4) > 0 {
		w.bang()
	}
	for _, f := range fb6 {
		w.l("ipv6 route %s %s %d", f.Destination, f.Gateway, FallbackDistance)
	}
	if len(fb6) > 0 {
		w.bang()
	}

	// Interfaces: the transits, then the stub (passive) announcements.
	type ifConf struct{ lines []string }
	ifs := map[string]*ifConf{}
	ifLine := func(n, f string, a ...any) {
		c := ifs[n]
		if c == nil {
			c = &ifConf{}
			ifs[n] = c
		}
		c.lines = append(c.lines, fmt.Sprintf(f, a...))
	}
	for _, t := range links {
		l, n := t.OSPF, t.Interface
		ifLine(n, "ip ospf area %s", l.Area)
		switch {
		case l.Auth == AuthMD5:
			ifLine(n, "ip ospf authentication message-digest")
		case l.Auth != AuthNone:
			ifLine(n, "ip ospf authentication key-chain %s", KeyChainName(n))
		}
		if l.BFD {
			ifLine(n, "ip ospf bfd")
			ifLine(n, "ip ospf bfd profile %s", bfdProfileName)
		}
		if l.Cost > 0 {
			ifLine(n, "ip ospf cost %d", l.Cost)
		}
		if l.Dead > 0 {
			ifLine(n, "ip ospf dead-interval %d", l.Dead)
		}
		if l.Hello > 0 && l.Hello != defaultOSPFHello {
			ifLine(n, "ip ospf hello-interval %d", l.Hello)
		}
		if l.Auth == AuthMD5 {
			ifLine(n, "ip ospf message-digest-key %d md5 «secret:%s»", l.KeyID, agentapi.RoutingSecretName("ospf", n))
		}
		if l.MTUIgnore {
			ifLine(n, "ip ospf mtu-ignore")
		}
		ifLine(n, "ip ospf network %s", l.Network)
		if l.Network == "broadcast" && l.Priority != defaultOSPFPriority {
			ifLine(n, "ip ospf priority %d", l.Priority)
		}
		if ospf6 {
			ifLine(n, "ipv6 ospf6 area %s", l.Area)
			if l.Auth != AuthNone && l.Auth != AuthMD5 {
				ifLine(n, "ipv6 ospf6 authentication keychain %s", KeyChainName(n))
			}
			if l.BFD {
				ifLine(n, "ipv6 ospf6 bfd")
				ifLine(n, "ipv6 ospf6 bfd profile %s", bfdProfileName)
			}
			if l.Cost > 0 {
				ifLine(n, "ipv6 ospf6 cost %d", l.Cost)
			}
			if l.Dead > 0 {
				ifLine(n, "ipv6 ospf6 dead-interval %d", l.Dead)
			}
			if l.Hello > 0 && l.Hello != defaultOSPFHello {
				ifLine(n, "ipv6 ospf6 hello-interval %d", l.Hello)
			}
			if l.MTUIgnore {
				ifLine(n, "ipv6 ospf6 mtu-ignore")
			}
			ifLine(n, "ipv6 ospf6 network %s", l.Network)
			if l.Network == "broadcast" && l.Priority != defaultOSPFPriority {
				ifLine(n, "ipv6 ospf6 priority %d", l.Priority)
			}
		}
	}
	if ospf4 {
		// Stub announcements per address on non-transit interfaces: an
		// intra-area stub link, no Type-5 LSA, and only the chosen address
		// (lab-verified: `ip ospf area A` alone floods every address).
		type stub struct {
			iface string
			addr  netip.Addr
		}
		var stubs []stub
		for _, a := range r.Advertise {
			if a.Kind == AdvCustom || !slices.Contains(a.Via, ProtoOSPF) || r.IsTransit(a.Interface) {
				continue
			}
			p, err := netip.ParsePrefix(a.Prefix)
			if err != nil || !p.Addr().Is4() {
				continue
			}
			f := m.Find(a.Interface)
			if f == nil {
				continue
			}
			for _, s := range f.Addresses {
				q, err := netip.ParsePrefix(s)
				if err != nil || !q.Addr().Is4() {
					continue
				}
				if (a.Kind == AdvServiceAddress && q.Addr() == p.Addr()) || (a.Kind == AdvInterfaceSubnet && q.Masked() == p) {
					st := stub{a.Interface, q.Addr()}
					if !slices.Contains(stubs, st) {
						stubs = append(stubs, st)
					}
				}
			}
		}
		slices.SortFunc(stubs, func(a, b stub) int {
			if c := strings.Compare(a.iface, b.iface); c != 0 {
				return c
			}
			return a.addr.Compare(b.addr)
		})
		area := r.stubArea()
		for _, s := range stubs {
			ifLine(s.iface, "ip ospf area %s %s", area, s.addr)
		}
		// An HA node's floating interfaces carry the role's cost, rendered
		// so that a later deployment's delta keeps it.
		for _, iface := range slices.Sorted(maps.Keys(costs)) {
			if slices.ContainsFunc(stubs, func(s stub) bool { return s.iface == iface }) {
				ifLine(iface, "%s", costs[iface])
			}
		}
		for _, s := range stubs {
			ifLine(s.iface, "ip ospf passive %s", s.addr)
		}
	}
	if ospf6 {
		// OSPFv3 announces every IPv6 prefix of an interface (validation
		// requires all of them to be ticked).
		var v6ifs []string
		for _, a := range r.Advertise {
			p, err := netip.ParsePrefix(a.Prefix)
			if err != nil || p.Addr().Is4() || a.Kind == AdvCustom || !slices.Contains(a.Via, ProtoOSPF) || r.IsTransit(a.Interface) {
				continue
			}
			if !slices.Contains(v6ifs, a.Interface) {
				v6ifs = append(v6ifs, a.Interface)
			}
		}
		for _, n := range v6ifs {
			ifLine(n, "ipv6 ospf6 area %s", r.stubArea())
			ifLine(n, "ipv6 ospf6 passive")
		}
	}
	var names []string
	for n := range ifs {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		w.l("interface %s", n)
		lines := ifs[n].lines
		// FRR writes interface settings sorted: ip before ipv6, then by
		// command; per-address area lines before the passive ones.
		slices.SortStableFunc(lines, func(a, b string) int { return strings.Compare(ifSortKey(a), ifSortKey(b)) })
		for _, l := range lines {
			w.l(" %s", l)
		}
		w.l("exit")
		w.bang()
	}

	// BGP.
	if b := r.BGP; b != nil {
		w.l("router bgp %d", b.ASN)
		w.l(" bgp router-id %s", rid)
		w.l(" bgp log-neighbor-changes")
		w.l(" no bgp default ipv4-unicast")
		switch b.GracefulRestart {
		case "restart":
			w.l(" bgp graceful-restart")
		case "disable":
			w.l(" bgp graceful-restart-disable")
		}
		all := append(r.neighbors(true), r.neighbors(false)...)
		for _, n := range all {
			a := n.Address
			w.l(" neighbor %s remote-as %d", a, n.RemoteASN)
			if n.Description != "" {
				w.l(" neighbor %s description %s", a, n.Description)
			}
			if n.Shutdown {
				w.l(" neighbor %s shutdown", a)
			}
			if n.BFD {
				w.l(" neighbor %s bfd", a)
				w.l(" neighbor %s bfd profile %s", a, bfdProfileName)
				if n.BFDStrict {
					w.l(" neighbor %s bfd strict", a)
				}
			}
			if n.Auth == AuthMD5 {
				w.l(" neighbor %s password «secret:%s»", a, agentapi.RoutingSecretName("bgp", a))
			}
			if n.Multihop > 0 && n.RemoteASN != b.ASN {
				w.l(" neighbor %s ebgp-multihop %d", a, n.Multihop)
			}
			if n.UpdateSource != "" {
				w.l(" neighbor %s update-source %s", a, n.UpdateSource)
			}
			// With BFD the timers are always written: FRR 10.5's bgpd
			// answers a BFD Down on a neighbor without its own timers
			// by starting the 180 s strict hold timer instead of
			// dropping the session (bgp_bfd.c, fixed in 10.7), which
			// makes BFD useless. Found by lab case L9.
			if n.Keepalive > 0 || n.Hold > 0 || n.BFD {
				k, h := n.Keepalive, n.Hold
				if k == 0 {
					k = defaultBGPKeepalive
				}
				if h == 0 {
					h = defaultBGPHold
				}
				w.l(" neighbor %s timers %d %d", a, k, h)
			}
		}
		af := func(name string, v4 bool, in, out string, nets []netip.Prefix) {
			ns := r.neighbors(v4)
			if len(ns) == 0 {
				return
			}
			w.l(" !")
			w.l(" address-family %s unicast", name)
			for _, p := range nets {
				w.l("  network %s", p)
			}
			for _, n := range ns {
				a := n.Address
				w.l("  neighbor %s activate", a)
				w.l("  neighbor %s soft-reconfiguration inbound", a)
				if n.MaxPrefixMode == "warning-only" {
					w.l("  neighbor %s maximum-prefix %d warning-only force", a, n.MaxPrefix)
				} else {
					w.l("  neighbor %s maximum-prefix %d restart %d force", a, n.MaxPrefix, n.MaxPrefixRetry)
				}
				if n.Import != nil {
					_, _, own := neighborImportNames(a, v4)
					w.l("  neighbor %s route-map %s in", a, own)
				} else {
					w.l("  neighbor %s route-map %s in", a, in)
				}
				w.l("  neighbor %s route-map %s out", a, out)
			}
			w.l(" exit-address-family")
		}
		// A standby announces nothing over BGP: the network statements
		// exist only on the active node.
		nets4, nets6 := r.advertised(ProtoBGP, true), r.advertised(ProtoBGP, false)
		if in.HA != nil && !in.HA.Active {
			nets4, nets6 = nil, nil
		}
		af("ipv4", true, rmIn, rmOut, nets4)
		af("ipv6", false, rmIn6, rmOut6, nets6)
		w.l("exit")
		w.bang()
	}

	// OSPF: max-metric keeps this host from ever being a transit path.
	if ospf4 {
		w.l("router ospf")
		w.l(" ospf router-id %s", rid)
		w.l(" log-adjacency-changes")
		w.l(" max-metric router-lsa administrative")
		// Originate a changed router-LSA within 100 ms, not FRR's 5 s
		// default: an HA release's withdrawal reaches the peer at once.
		w.l(" timers throttle lsa all 100")
		if len(ospfExp4) > 0 {
			w.l(" redistribute static route-map %s", rmOSPFExp)
		}
		if r.OSPF.GracefulRestart {
			w.l(" graceful-restart")
		}
		w.l("exit")
		w.bang()
	}
	if ospf6 {
		w.l("router ospf6")
		w.l(" ospf6 router-id %s", rid)
		w.l(" log-adjacency-changes")
		w.l(" stub-router administrative")
		if len(ospfExp6) > 0 {
			w.l(" redistribute static route-map %s", rmOSPF6Exp)
		}
		if r.OSPF.GracefulRestart {
			w.l(" graceful-restart")
		}
		w.l("exit")
		w.bang()
	}
	// zebra installs only what the import policy (with the guard) allows:
	// OSPF can't filter LSAs, so this is where its import applies.
	if ospf4 {
		w.l("ip protocol ospf route-map %s", rmIn)
		w.bang()
	}
	if ospf6 {
		w.l("ipv6 protocol ospf6 route-map %s", rmIn6)
		w.bang()
	}
	bfd := r.BFDUsed()
	if bfd {
		w.l("bfd")
		w.l(" profile %s", bfdProfileName)
		if r.BFD.Multiplier != defaultBFDMultiplier {
			w.l("  detect-multiplier %d", r.BFD.Multiplier)
		}
		if r.BFD.TxMs != defaultBFDIntervalMs {
			w.l("  transmit-interval %d", r.BFD.TxMs)
		}
		if r.BFD.RxMs != defaultBFDIntervalMs {
			w.l("  receive-interval %d", r.BFD.RxMs)
		}
		w.l(" exit")
		w.l(" !")
		w.l("exit")
		w.bang()
	}
	if lines := strings.TrimSpace(r.Advanced); lines != "" {
		w.l("! Advanced (entered in EasyIMS)")
		w.l("%s", lines)
		w.bang()
	}

	running := []string{}
	if r.BGP != nil {
		running = append(running, "bgpd")
	}
	if ospf4 {
		running = append(running, "ospfd")
	}
	if ospf6 {
		running = append(running, "ospf6d")
	}
	if bfd {
		running = append(running, "bfdd")
	}
	return FRRFiles{
		Conf:        w.b.String(),
		Daemons:     RenderDaemons(running),
		Exporter:    renderExporter(in.ExporterPort, bgp6),
		PromTargets: PromTargets(in.ExporterPort, true),
		Running:     running,
	}
}

// ifSortKey orders interface lines like FRR's running config.
func ifSortKey(l string) string {
	f := strings.Fields(l)
	// "ip ospf area A ADDR" lines sort before "ip ospf passive ADDR".
	return strings.Join(f, " ")
}

// frrDaemons are every daemon the daemons file names, in its order.
var frrDaemons = []string{"bgpd", "ospfd", "ospf6d", "ripd", "ripngd", "isisd", "pimd", "pim6d", "ldpd", "nhrpd", "eigrpd", "babeld", "sharpd", "pbrd", "bfdd", "fabricd", "vrrpd", "pathd"}

// frrDaemonOptions are Ubuntu's: every daemon's VTY bound to loopback.
var frrDaemonOptions = [][2]string{
	{"zebra", "  -A 127.0.0.1 -s 90000000"}, {"mgmtd", "  -A 127.0.0.1"}, {"bgpd", "   -A 127.0.0.1"},
	{"ospfd", "  -A 127.0.0.1"}, {"ospf6d", " -A ::1"}, {"ripd", "   -A 127.0.0.1"}, {"ripngd", " -A ::1"},
	{"isisd", "  -A 127.0.0.1"}, {"pimd", "   -A 127.0.0.1"}, {"pim6d", "  -A ::1"}, {"ldpd", "   -A 127.0.0.1"},
	{"nhrpd", "  -A 127.0.0.1"}, {"eigrpd", " -A 127.0.0.1"}, {"babeld", " -A 127.0.0.1"}, {"sharpd", " -A 127.0.0.1"},
	{"pbrd", "   -A 127.0.0.1"}, {"staticd", "-A 127.0.0.1"}, {"bfdd", "   -A 127.0.0.1"}, {"fabricd", "-A 127.0.0.1"},
	{"vrrpd", "  -A 127.0.0.1"}, {"pathd", "  -A 127.0.0.1"},
}

// RenderDaemons renders /etc/frr/daemons with the given protocol daemons on.
func RenderDaemons(on []string) string {
	var b strings.Builder
	b.WriteString("# Managed by EasyIMS (Network > Dynamic routing). Edits here are overwritten.\n")
	b.WriteString("# watchfrr, zebra, mgmtd and staticd always run; a protocol daemon runs only\n")
	b.WriteString("# while EasyIMS's configuration uses it. Every VTY listens on loopback only.\n")
	for _, d := range frrDaemons {
		fmt.Fprintf(&b, "%s=%s\n", d, yn(slices.Contains(on, d)))
	}
	b.WriteString("vtysh_enable=yes\n")
	for _, o := range frrDaemonOptions {
		fmt.Fprintf(&b, "%s_options=%q\n", o[0], o[1])
	}
	return b.String()
}

func renderExporter(port int, bgp6 bool) string {
	// Descriptions are plain text (the Description field), not JSON; the
	// accepted count is what the Routing dashboard compares with received.
	args := fmt.Sprintf("--web.listen-address=127.0.0.1:%d --collector.bgp.peer-descriptions --collector.bgp.peer-descriptions.plain-text --collector.bgp.accepted-filtered-prefixes", port)
	if bgp6 {
		args += " --collector.bgp6"
	}
	return "# Managed by EasyIMS (Network > Dynamic routing). Edits here are overwritten.\n" +
		"# The exporter listens on loopback only; Prometheus scrapes it as job frr.\n" +
		"ARGS=\"" + args + "\"\n"
}

// PromTargets is Prometheus's file_sd list for the FRR exporter.
func PromTargets(port int, on bool) string {
	type group struct {
		Targets []string          `json:"targets"`
		Labels  map[string]string `json:"labels"`
	}
	g := []group{}
	if on {
		g = append(g, group{Targets: []string{fmt.Sprintf("127.0.0.1:%d", port)}, Labels: map[string]string{"source": "easyims-routing"}})
	}
	b, _ := json.MarshalIndent(g, "", "  ")
	return string(b) + "\n"
}

var secretPlaceholderRe = regexp.MustCompile(`«secret:([A-Za-z0-9_.\-]+)»`)

// SubstituteSecrets replaces «secret:name» placeholders with values. It
// returns the names it had no value for.
func SubstituteSecrets(conf string, values map[string]string) (string, []string) {
	var missing []string
	out := secretPlaceholderRe.ReplaceAllStringFunc(conf, func(m string) string {
		name := secretPlaceholderRe.FindStringSubmatch(m)[1]
		if v, ok := values[name]; ok {
			return v
		}
		if !slices.Contains(missing, name) {
			missing = append(missing, name)
		}
		return m
	})
	return out, missing
}

// SecretPlaceholders lists the secret names a rendered file references.
func SecretPlaceholders(conf string) []string {
	var out []string
	for _, m := range secretPlaceholderRe.FindAllStringSubmatch(conf, -1) {
		if !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}
