package network

// Firewall (ADR-0016): EasyIMS's own nftables table, `table inet easyims`,
// generated from the services' bindings plus named address sets and custom
// rules, and applied through the same confirm-or-revert transaction.

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Firewall modes.
const (
	FirewallOff       = "off"
	FirewallAppliance = "appliance"
	FirewallScoped    = "scoped"
)

// FirewallPath is where the ruleset is kept; easyims-firewall.service loads it at boot.
const FirewallPath = "/etc/easyims/firewall.nft"

// Source classes a service is reachable from.
const (
	FromMgmt  = "mgmt"
	FromUE    = "ue"
	FromCore  = "core"
	FromAny   = "any"
	FromLocal = "local"
	// FromCarriers is the PSTN carriers' addresses. Unlike the other sets,
	// an empty carrier set means nobody: a trunk port is never open to
	// everyone.
	FromCarriers = "carriers"
)

// Firewall is the firewall part of the model.
type Firewall struct {
	Mode string `json:"mode" enum:"off,appliance,scoped" doc:"appliance: drop everything not allowed; scoped: only guard EasyIMS's own ports; off: no EasyIMS rules"`
	// Named address sets. Empty means "from anywhere".
	MgmtSources []string `json:"mgmt_sources" doc:"Who may reach the web UI and SSH (CIDRs); empty means anywhere"`
	UEPools     []string `json:"ue_pools" doc:"UE address pools that may reach the P-CSCF and media; empty means anywhere"`
	CorePeers   []string `json:"core_peers" doc:"Packet-core hosts (PCRF, SCP/PCF, DNS clients); the Rx/N5 peers are added automatically"`
	SSHPort     int      `json:"ssh_port" doc:"0 blocks SSH"`
	AllowPing   bool     `json:"allow_ping"`
	LogDrops    bool     `json:"log_drops" doc:"Log dropped packets (rate-limited)"`
	Rules       []Rule   `json:"rules" doc:"Custom rules, evaluated after the generated ones"`
}

// Rule is a custom firewall rule.
type Rule struct {
	Description string   `json:"description,omitempty" required:"false"`
	Action      string   `json:"action" enum:"accept,drop"`
	Protocol    string   `json:"protocol" enum:"tcp,udp,tcp+udp,sctp,icmp,any"`
	Ports       string   `json:"ports,omitempty" required:"false" doc:"e.g. 5060, 5060-5070, 80,443"`
	Sources     []string `json:"sources,omitempty" required:"false" doc:"CIDRs or set names (@mgmt, @ue, @core); empty means anywhere"`
	Interface   string   `json:"interface,omitempty" required:"false" doc:"Incoming interface; empty means any"`
}

// Binding is a service's listening address and who should reach it.
type Binding struct {
	Address string `json:"address"`
	UsedBy  string `json:"used_by"`
	Proto   string `json:"proto,omitempty" required:"false" doc:"tcp, udp, tcp+udp, sctp or esp"`
	Ports   string `json:"ports,omitempty" required:"false"`
	From    string `json:"from,omitempty" required:"false" enum:"mgmt,ue,core,carriers,any,local,"`
}

// DefaultFirewall is what a new installation starts with.
func DefaultFirewall() *Firewall {
	return &Firewall{Mode: FirewallAppliance, SSHPort: 22, AllowPing: true, MgmtSources: []string{}, UEPools: []string{}, CorePeers: []string{}, Rules: []Rule{}}
}

func (f *Firewall) normalize() {
	if f.Mode == "" {
		f.Mode = FirewallOff
	}
	f.MgmtSources = cleanList(f.MgmtSources)
	f.UEPools = cleanList(f.UEPools)
	f.CorePeers = cleanList(f.CorePeers)
	if f.Rules == nil {
		f.Rules = []Rule{}
	}
	for i := range f.Rules {
		r := &f.Rules[i]
		r.Ports = strings.ReplaceAll(strings.TrimSpace(r.Ports), " ", "")
		r.Sources = cleanList(r.Sources)
		r.Interface = strings.TrimSpace(r.Interface)
		if r.Action == "" {
			r.Action = "accept"
		}
		if r.Protocol == "" {
			r.Protocol = "tcp"
		}
	}
}

var portsRe = regexp.MustCompile(`^\d{1,5}(-\d{1,5})?(,\d{1,5}(-\d{1,5})?)*$`)

func validPorts(s string) bool {
	if !portsRe.MatchString(s) {
		return false
	}
	for _, part := range strings.Split(s, ",") {
		lo, hi, _ := strings.Cut(part, "-")
		a, _ := strconv.Atoi(lo)
		b := a
		if hi != "" {
			b, _ = strconv.Atoi(hi)
		}
		if a < 1 || b > 65535 || b < a {
			return false
		}
	}
	return true
}

func validSource(s string) bool {
	if s == "@mgmt" || s == "@ue" || s == "@core" {
		return true
	}
	if _, err := netip.ParsePrefix(s); err == nil {
		return true
	}
	_, err := netip.ParseAddr(s)
	return err == nil
}

func (f *Firewall) validate(m Model) []string {
	var p []string
	bad := func(s string, a ...any) { p = append(p, "firewall: "+fmt.Sprintf(s, a...)) }
	if !slices.Contains([]string{FirewallOff, FirewallAppliance, FirewallScoped}, f.Mode) {
		bad("unknown mode %q", f.Mode)
	}
	for name, l := range map[string][]string{"management sources": f.MgmtSources, "UE pools": f.UEPools, "core peers": f.CorePeers} {
		for _, s := range l {
			if s == "" || strings.HasPrefix(s, "@") || !validSource(s) {
				bad("%s: %q is not an address or CIDR", name, s)
			}
		}
	}
	if f.SSHPort < 0 || f.SSHPort > 65535 {
		bad("SSH port must be 0-65535")
	}
	for i, r := range f.Rules {
		w := fmt.Sprintf("rule %d", i+1)
		if r.Action != "accept" && r.Action != "drop" {
			bad("%s: action must be accept or drop", w)
		}
		if !slices.Contains([]string{"tcp", "udp", "tcp+udp", "sctp", "icmp", "any"}, r.Protocol) {
			bad("%s: unknown protocol %q", w, r.Protocol)
		}
		portProto := r.Protocol == "tcp" || r.Protocol == "udp" || r.Protocol == "tcp+udp" || r.Protocol == "sctp"
		if r.Ports != "" && (!portProto || !validPorts(r.Ports)) {
			bad("%s: ports %q are not valid for %s", w, r.Ports, r.Protocol)
		}
		for _, s := range r.Sources {
			if !validSource(s) {
				bad("%s: source %q is not an address, CIDR, @mgmt, @ue or @core", w, s)
			}
		}
		if r.Interface != "" && !nameRe.MatchString(r.Interface) {
			bad("%s: %q is not an interface name", w, r.Interface)
		}
	}
	return p
}

// --- rendering ---

type addrSet struct {
	v4, v6 []string
}

func splitFamilies(l []string) addrSet {
	var s addrSet
	for _, x := range l {
		p, err := netip.ParsePrefix(x)
		if err != nil {
			a, err2 := netip.ParseAddr(x)
			if err2 != nil {
				continue
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		p = p.Masked()
		str := p.String()
		if p.IsSingleIP() {
			str = p.Addr().String()
		}
		if p.Addr().Is4() {
			s.v4 = append(s.v4, str)
		} else {
			s.v6 = append(s.v6, str)
		}
	}
	return s
}

func (s addrSet) empty() bool { return len(s.v4) == 0 && len(s.v6) == 0 }

// FirewallSets are the effective sets: configured entries plus automatic ones.
func FirewallSets(f *Firewall, auto map[string][]string) map[string]addrSet {
	return map[string]addrSet{
		"mgmt":     splitFamilies(f.MgmtSources),
		"ue":       splitFamilies(f.UEPools),
		"core":     splitFamilies(append(slices.Clone(f.CorePeers), auto["core"]...)),
		"carriers": splitFamilies(auto["carriers"]),
	}
}

// ServiceRule is one generated rule, shown read-only in the UI.
type ServiceRule struct {
	Service string `json:"service"`
	Proto   string `json:"proto"`
	Ports   string `json:"ports"`
	From    string `json:"from"`
	Address string `json:"address,omitempty" required:"false"`
}

// ServiceRules derives the allow rules from the bindings.
func ServiceRules(f *Firewall, bindings []Binding) []ServiceRule {
	var out []ServiceRule
	if f.SSHPort > 0 {
		out = append(out, ServiceRule{Service: "SSH", Proto: "tcp", Ports: strconv.Itoa(f.SSHPort), From: FromMgmt})
	}
	seen := map[string]bool{}
	for _, b := range bindings {
		if b.Proto == "" || b.From == FromLocal {
			continue
		}
		if a, err := netip.ParseAddr(b.Address); err == nil && a.IsLoopback() {
			continue
		}
		k := b.UsedBy + b.Proto + b.Ports + b.From + b.Address
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, ServiceRule{Service: b.UsedBy, Proto: b.Proto, Ports: b.Ports, From: b.From, Address: b.Address})
	}
	return out
}

func nftPorts(p string) string {
	if strings.Contains(p, ",") {
		return "{ " + strings.ReplaceAll(p, ",", ", ") + " }"
	}
	return p
}

func protoMatches(proto, ports string) []string {
	var out []string
	for _, pr := range strings.Split(proto, "+") {
		switch pr {
		case "tcp", "udp", "sctp":
			if ports != "" {
				out = append(out, fmt.Sprintf("%s dport %s", pr, nftPorts(ports)))
			} else {
				out = append(out, "meta l4proto "+pr)
			}
		case "esp":
			out = append(out, "meta l4proto esp")
		case "icmp":
			out = append(out, "meta l4proto { icmp, ipv6-icmp }")
		case "any":
			out = append(out, "")
		}
	}
	return out
}

// sourceMatches returns saddr matches; one empty string means "any".
func sourceMatches(sources []string, sets map[string]addrSet) []string {
	if len(sources) == 0 {
		return []string{""}
	}
	var out []string
	var literal []string
	for _, s := range sources {
		if strings.HasPrefix(s, "@") {
			name := strings.TrimPrefix(s, "@")
			set := sets[name]
			if set.empty() && name == FromCarriers {
				continue // no carrier addresses: nobody
			}
			if set.empty() {
				return []string{""} // an empty set means anywhere
			}
			if len(set.v4) > 0 {
				out = append(out, fmt.Sprintf("ip saddr @%s_v4", name))
			}
			if len(set.v6) > 0 {
				out = append(out, fmt.Sprintf("ip6 saddr @%s_v6", name))
			}
			continue
		}
		literal = append(literal, s)
	}
	lit := splitFamilies(literal)
	if len(lit.v4) > 0 {
		out = append(out, "ip saddr { "+strings.Join(lit.v4, ", ")+" }")
	}
	if len(lit.v6) > 0 {
		out = append(out, "ip6 saddr { "+strings.Join(lit.v6, ", ")+" }")
	}
	return out
}

func daddrMatch(addr string) string {
	a, err := netip.ParseAddr(addr)
	if err != nil || a.IsUnspecified() {
		return ""
	}
	if a.Is4() {
		return "ip daddr " + a.String()
	}
	return "ip6 daddr " + a.String()
}

func join(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " ")
}

// RenderFirewall returns the nftables ruleset, or "" when the firewall is off.
func RenderFirewall(m Model, bindings []Binding, auto map[string][]string) string {
	return RenderFirewallHA(m, bindings, auto, nil)
}

// RenderFirewallHA is RenderFirewall for a node of an HA pair (h nil: a
// single node): the pair link's rules are added.
func RenderFirewallHA(m Model, bindings []Binding, auto map[string][]string, h *HA) string {
	f := m.Firewall
	if f == nil || f.Mode == FirewallOff {
		return ""
	}
	sets := FirewallSets(f, auto)
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	w("#!/usr/sbin/nft -f")
	w("# Managed by EasyIMS. Edits here are overwritten: use the web UI (Network > Firewall).")
	w("# Mode: %s", f.Mode)
	w("table inet easyims")
	w("delete table inet easyims")
	w("table inet easyims {")
	names := []string{"mgmt", "ue", "core", "carriers"}
	for _, n := range names {
		s := sets[n]
		// auto-merge: entries may overlap (a typed 10.45.0.0/16 and the
		// routed 10.45.0.0/24, a core subnet and an automatic peer in it);
		// without it nft refuses the whole ruleset ("conflicting intervals").
		if len(s.v4) > 0 {
			w("\tset %s_v4 {\n\t\ttype ipv4_addr\n\t\tflags interval\n\t\tauto-merge\n\t\telements = { %s }\n\t}", n, strings.Join(s.v4, ", "))
		}
		if len(s.v6) > 0 {
			w("\tset %s_v6 {\n\t\ttype ipv6_addr\n\t\tflags interval\n\t\tauto-merge\n\t\telements = { %s }\n\t}", n, strings.Join(s.v6, ", "))
		}
	}
	renderRoutingSets(m, w)
	policy := "drop"
	if f.Mode == FirewallScoped {
		policy = "accept"
	}
	w("\tchain input {")
	w("\t\ttype filter hook input priority filter - 10; policy %s;", policy)
	w("\t\tct state established,related accept")
	w("\t\tct state invalid drop")
	w("\t\tiifname \"lo\" accept")
	if f.Mode == FirewallAppliance {
		w("\t\ticmpv6 type { destination-unreachable, packet-too-big, time-exceeded, parameter-problem, nd-router-solicit, nd-router-advert, nd-neighbor-solicit, nd-neighbor-advert, mld-listener-query, mld-listener-report, mld2-listener-report } accept")
		w("\t\ticmp type { destination-unreachable, time-exceeded, parameter-problem } accept")
		if f.AllowPing {
			w("\t\ticmp type echo-request limit rate 20/second accept")
			w("\t\ticmpv6 type echo-request limit rate 20/second accept")
		}
		w("\t\tudp sport 67 udp dport 68 accept comment \"DHCPv4 client\"")
		w("\t\tip6 saddr fe80::/10 udp sport 547 udp dport 546 accept comment \"DHCPv6 client\"")
	}
	rule := func(comment string, matches []string, action string) {
		for _, m := range matches {
			w("\t\t%s %s comment %q", m, action, comment)
		}
	}
	for _, sr := range ServiceRules(f, bindings) {
		var ms []string
		src := sourceMatches(fromToSources(sr.From), sets)
		da := daddrMatch(sr.Address)
		for _, pm := range protoMatches(sr.Proto, sr.Ports) {
			for _, s := range src {
				if sameFamily(da, s) {
					ms = append(ms, join(da, s, pm))
				}
			}
		}
		rule(sr.Service, ms, "accept")
		if f.Mode == FirewallScoped && !(len(src) == 1 && src[0] == "") {
			var drops []string
			for _, pm := range protoMatches(sr.Proto, sr.Ports) {
				drops = append(drops, join(daddrMatch(sr.Address), pm))
			}
			rule(sr.Service+": everyone else", drops, "drop")
		}
	}
	renderRoutingRules(m, f.Mode, w)
	if h != nil {
		renderHARules(h, w)
	}
	for i, r := range f.Rules {
		c := r.Description
		if c == "" {
			c = fmt.Sprintf("custom rule %d", i+1)
		}
		var ms []string
		iif := ""
		if r.Interface != "" {
			iif = fmt.Sprintf("iifname %q", r.Interface)
		}
		for _, pm := range protoMatches(r.Protocol, r.Ports) {
			for _, s := range sourceMatches(r.Sources, sets) {
				ms = append(ms, join(iif, s, pm))
			}
		}
		rule(c, ms, r.Action)
	}
	if f.LogDrops && f.Mode == FirewallAppliance {
		w("\t\tlimit rate 5/second log prefix \"easyims-drop: \" level info")
	}
	w("\t}")
	w("}")
	return b.String()
}

// sameFamily is false when a destination and a source match name different IP families.
func sameFamily(daddr, saddr string) bool {
	fam := func(m string) string {
		switch {
		case strings.HasPrefix(m, "ip6 "):
			return "6"
		case strings.HasPrefix(m, "ip "):
			return "4"
		}
		return ""
	}
	a, b := fam(daddr), fam(saddr)
	return a == "" || b == "" || a == b
}

func fromToSources(from string) []string {
	switch from {
	case FromMgmt:
		return []string{"@mgmt"}
	case FromUE:
		return []string{"@ue"}
	case FromCore:
		return []string{"@core"}
	case FromCarriers:
		return []string{"@carriers"}
	}
	return nil
}

// --- exposure audit ---

// Listener is a listening socket on the host.
type Listener struct {
	Proto   string `json:"proto"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	Process string `json:"process"`
}

// Exposure is one listener and who can reach it.
type Exposure struct {
	Listener
	PortEnd int    `json:"port_end,omitempty" required:"false" doc:"Last port when consecutive ports are grouped"`
	Service string `json:"service" doc:"The EasyIMS service using it, if any"`
	Reach   string `json:"reach" enum:"local,anywhere,restricted,blocked" doc:"Who can reach it from outside this host"`
	Detail  string `json:"detail"`
}

func portIn(ports string, p int) bool {
	if ports == "" {
		return true
	}
	for _, part := range strings.Split(ports, ",") {
		lo, hi, _ := strings.Cut(part, "-")
		a, _ := strconv.Atoi(lo)
		b := a
		if hi != "" {
			b, _ = strconv.Atoi(hi)
		}
		if p >= a && p <= b {
			return true
		}
	}
	return false
}

// Audit classifies every listener under the model's firewall.
func Audit(m Model, bindings []Binding, auto map[string][]string, listeners []Listener) []Exposure {
	f := m.Firewall
	if f == nil {
		f = &Firewall{Mode: FirewallOff}
	}
	sets := FirewallSets(f, auto)
	srules := ServiceRules(f, bindings)
	out := []Exposure{}
	for _, l := range listeners {
		e := Exposure{Listener: l}
		for _, b := range bindings {
			if b.Proto != "" && strings.Contains(b.Proto, l.Proto) && portIn(b.Ports, l.Port) && (b.Address == l.Address || l.Address == "0.0.0.0" || l.Address == "::") {
				e.Service = b.UsedBy
			}
		}
		if f.SSHPort > 0 && l.Proto == "tcp" && l.Port == f.SSHPort && e.Service == "" {
			e.Service = "SSH"
		}
		rsvc, rdetail, routed := routingExposure(m, l)
		if routed && e.Service == "" {
			e.Service = rsvc
		}
		a, _ := netip.ParseAddr(strings.Split(l.Address, "%")[0])
		switch {
		case a.IsLoopback():
			e.Reach, e.Detail = "local", "bound to loopback"
		case f.Mode == FirewallOff:
			e.Reach, e.Detail = "anywhere", "the firewall is off"
		default:
			var match *ServiceRule
			for i, r := range srules {
				if strings.Contains(r.Proto, l.Proto) && portIn(r.Ports, l.Port) && (r.Address == "" || r.Address == l.Address || l.Address == "0.0.0.0" || l.Address == "::") {
					match = &srules[i]
					break
				}
			}
			var custom *Rule
			for i, r := range f.Rules {
				if (r.Protocol == "any" || strings.Contains(r.Protocol, l.Proto)) && portIn(r.Ports, l.Port) {
					custom = &f.Rules[i]
					break
				}
			}
			switch {
			case routed && match == nil:
				e.Reach, e.Detail = "restricted", rdetail
			case match != nil:
				src := sourceMatches(fromToSources(match.From), sets)
				if len(src) == 1 && src[0] == "" {
					e.Reach, e.Detail = "anywhere", "allowed for "+match.Service+" from anywhere"
				} else {
					e.Reach, e.Detail = "restricted", "allowed for "+match.Service+" from the "+setLabel(match.From)
				}
			case custom != nil && custom.Action == "accept":
				src := sourceMatches(custom.Sources, sets)
				if len(src) == 1 && src[0] == "" {
					e.Reach = "anywhere"
				} else {
					e.Reach = "restricted"
				}
				e.Detail = "allowed by a custom rule"
			case custom != nil:
				e.Reach, e.Detail = "blocked", "dropped by a custom rule"
			case f.Mode == FirewallScoped:
				e.Reach, e.Detail = "anywhere", "scoped mode leaves ports EasyIMS doesn't use open"
			default:
				e.Reach, e.Detail = "blocked", "no rule allows it"
			}
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Reach != b.Reach {
			return reachOrder(a.Reach) < reachOrder(b.Reach)
		}
		if a.Process+a.Proto+a.Address != b.Process+b.Proto+b.Address {
			return a.Process+a.Proto+a.Address < b.Process+b.Proto+b.Address
		}
		return a.Port < b.Port
	})
	// Group consecutive ports with the same outcome (e.g. IPsec port ranges).
	grouped := []Exposure{}
	for _, e := range out {
		if n := len(grouped); n > 0 {
			g := &grouped[n-1]
			last := g.Port
			if g.PortEnd > 0 {
				last = g.PortEnd
			}
			if g.Process == e.Process && g.Proto == e.Proto && g.Address == e.Address && g.Service == e.Service &&
				g.Reach == e.Reach && g.Detail == e.Detail && e.Port == last+1 {
				g.PortEnd = e.Port
				continue
			}
		}
		grouped = append(grouped, e)
	}
	return grouped
}

func reachOrder(r string) int {
	return map[string]int{"anywhere": 0, "restricted": 1, "blocked": 2, "local": 3}[r]
}

func setLabel(from string) string {
	return map[string]string{FromMgmt: "management sources", FromUE: "UE pools", FromCore: "core peers"}[from]
}

// MgmtAllowed reports whether a client may reach the management UI under f.
func MgmtAllowed(f *Firewall, client netip.Addr) bool {
	if f == nil || f.Mode == FirewallOff || len(f.MgmtSources) == 0 {
		return true
	}
	for _, s := range f.MgmtSources {
		if p, err := netip.ParsePrefix(s); err == nil && p.Contains(client) {
			return true
		}
		if a, err := netip.ParseAddr(s); err == nil && a == client {
			return true
		}
	}
	return false
}
