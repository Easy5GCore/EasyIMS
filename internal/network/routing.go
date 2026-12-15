package network

// Dynamic routing (ADR-0023, docs/implementation/l3-routing-plan.md): OSPF
// and BGP with FRR, as part of the network model, so the same draft,
// review, apply and confirm-or-rollback cover it. The host announces its
// own prefixes and learns routes for its own traffic; it never forwards.

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Routing is the dynamic-routing part of the model. Absent (nil) means
// EasyIMS runs no routing daemon.
type Routing struct {
	RouterID  string       `json:"router_id" doc:"IPv4 router ID (dotted quad); empty picks one when the change is reviewed (first advertised /32, else the first transit address) and pins it"`
	Transits  []Transit    `json:"transits" doc:"Links that speak a routing protocol"`
	OSPF      *OSPF        `json:"ospf,omitempty" required:"false" doc:"Absent: OSPF off"`
	BGP       *BGP         `json:"bgp,omitempty" required:"false" doc:"Absent: BGP off"`
	BFD       BFDProfile   `json:"bfd" doc:"Timers of the BFD profile every neighbor and link with BFD on uses"`
	Advertise []Advertised `json:"advertise" doc:"What this host announces"`
	Import    ImportPolicy `json:"import" doc:"What this host accepts"`
	Advanced  string       `json:"advanced" doc:"Extra FRR lines appended last; changing them needs config.advanced. Validated like the rest"`
}

// Transit is a link that speaks a routing protocol. Its address and MTU are
// ordinary interface settings (networkd owns links).
type Transit struct {
	Interface string    `json:"interface" doc:"A model interface: ethernet, bond or VLAN"`
	OSPF      *OSPFLink `json:"ospf,omitempty" required:"false" doc:"Absent: no OSPF on this link (a BGP-only transit)"`
}

// OSPF authentication methods.
const (
	AuthNone = "none"
	AuthMD5  = "md5"
)

// OSPFAuths are the OSPF link authentication methods, HMAC-SHA ones through
// a key chain (RFC 5709).
var OSPFAuths = []string{AuthNone, AuthMD5, "hmac-sha-1", "hmac-sha-256", "hmac-sha-384", "hmac-sha-512"}

// OSPFLink is OSPF on one transit link.
type OSPFLink struct {
	Area      string `json:"area" doc:"Area ID: dotted quad (0.0.0.51) or a number; kept as entered"`
	Network   string `json:"network" enum:"point-to-point,broadcast" doc:"point-to-point: one router on the link; broadcast: a shared segment (DR election)"`
	Cost      int    `json:"cost" doc:"0 keeps FRR's default (from the link speed)"`
	Hello     int    `json:"hello" doc:"Hello interval in seconds; 0 is 10"`
	Dead      int    `json:"dead" doc:"Dead interval in seconds; 0 is 40"`
	Auth      string `json:"auth" enum:"none,md5,hmac-sha-1,hmac-sha-256,hmac-sha-384,hmac-sha-512"`
	KeyID     int    `json:"key_id" doc:"1-255; both ends use the same ID"`
	Key       string `json:"key,omitempty" required:"false" doc:"Write-only: a new key; never returned"`
	KeySet    bool   `json:"key_set" doc:"Read-only: a key is in the secret store"`
	BFD       bool   `json:"bfd" doc:"Detect a dead neighbor in under a second with BFD"`
	MTUIgnore bool   `json:"mtu_ignore" doc:"Form adjacencies even when the MTUs differ (advanced)"`
	Priority  int    `json:"priority" doc:"Router priority on a broadcast link, 0-255. 0 (the default) keeps this host out of the DR and BDR election, as a host should be; the router on the segment then needs a priority above 0. Ignored on point-to-point links"`
}

// OSPF is the OSPF instance.
type OSPF struct {
	GracefulRestart bool `json:"graceful_restart" doc:"Restarting-side graceful restart (helper mode is always on)"`
	IPv6            bool `json:"ipv6" doc:"Also run OSPFv3 (IPv6) on the transit links with the same area, timers and key chain"`
	// log-adjacency-changes and max-metric router-lsa administrative are
	// always rendered: the first feeds the events, the second keeps this
	// host from ever being a transit path.
}

// BGP graceful-restart modes.
var BGPGracefulModes = []string{"helper", "restart", "disable"}

// BGP is the BGP instance.
type BGP struct {
	ASN             uint32     `json:"asn" doc:"Local AS number, 1-4294967295 except 23456"`
	GracefulRestart string     `json:"graceful_restart" enum:"helper,restart,disable" doc:"helper (FRR's default): help restarting peers; restart: also announce our own restart capability; disable: neither"`
	Neighbors       []Neighbor `json:"neighbors"`
}

// Neighbor is one BGP neighbor.
type Neighbor struct {
	Address        string `json:"address" doc:"The peer's address; its family picks the address family exchanged (IPv4 or IPv6 unicast)"`
	RemoteASN      uint32 `json:"remote_asn" doc:"The peer's AS; the local AS makes it iBGP"`
	Description    string `json:"description,omitempty" required:"false"`
	Auth           string `json:"auth" enum:"none,md5" doc:"md5: a TCP-MD5 password (RFC 2385), kept in the secret store"`
	Password       string `json:"password,omitempty" required:"false" doc:"Write-only: a new password; never returned"`
	PasswordSet    bool   `json:"password_set" doc:"Read-only: a password is in the secret store"`
	Keepalive      int    `json:"keepalive" doc:"Seconds; 0 keeps FRR's default (60)"`
	Hold           int    `json:"hold" doc:"Seconds; 0 keeps FRR's default (180)"`
	BFD            bool   `json:"bfd"`
	BFDStrict      bool   `json:"bfd_strict" doc:"Keep the session down until BFD is up"`
	Multihop       int    `json:"multihop" doc:"0: the neighbor is on a transit link; 2-255: it is that many hops away (needs an update source)"`
	UpdateSource   string `json:"update_source,omitempty" required:"false" doc:"Local address the session comes from; required with multihop"`
	MaxPrefix      int    `json:"max_prefix" doc:"Most routes accepted from this neighbor, counting filtered ones; 0 is 1000"`
	MaxPrefixMode  string `json:"max_prefix_mode" enum:"restart,warning-only" doc:"restart: drop the session and retry later; warning-only: only log"`
	MaxPrefixRetry int    `json:"max_prefix_retry" doc:"Minutes before retrying after the limit tripped; 0 is 15"`
	Shutdown       bool   `json:"shutdown" doc:"Keep the configuration but bring the session down"`
	// Import is this neighbor's own import policy. Absent, the host's
	// applies (the one OSPF uses). The guard always applies first.
	Import *ImportPolicy `json:"import,omitempty" required:"false" doc:"What this host accepts from this neighbor; absent: the host's import policy (the one OSPF uses). The guard always applies first. For a packet core that announces its UE pools only to EasyIMS while OSPF keeps rejecting them"`
}

// BFDProfile is the BFD profile "easyims".
type BFDProfile struct {
	Multiplier int `json:"multiplier" doc:"Missed packets before the peer is down; 0 is 3"`
	RxMs       int `json:"rx_ms" doc:"Receive interval in ms; 0 is 300"`
	TxMs       int `json:"tx_ms" doc:"Transmit interval in ms; 0 is 300"`
}

// Advertised network kinds.
const (
	AdvServiceAddress   = "service-address"
	AdvInterfaceSubnet  = "interface-subnet"
	AdvCustom           = "custom"
	ProtoOSPF           = "ospf"
	ProtoBGP            = "bgp"
	defaultMaxPrefix    = 1000
	defaultMaxPrefixMin = 15
)

// Advertised is one prefix this host announces.
type Advertised struct {
	Prefix      string   `json:"prefix" doc:"CIDR"`
	Kind        string   `json:"kind" enum:"service-address,interface-subnet,custom" doc:"service-address: an address on an interface (usually a /32 on a dummy); interface-subnet: a connected subnet; custom: anything else, such as an aggregate"`
	Interface   string   `json:"interface,omitempty" required:"false" doc:"For service-address and interface-subnet"`
	Via         []string `json:"via" doc:"Protocols that announce it: ospf, bgp"`
	Anchor      bool     `json:"anchor" doc:"Custom only: add a discard route so the prefix exists to announce (traffic to its uncovered parts is dropped)"`
	Description string   `json:"description,omitempty" required:"false"`
}

// Import presets.
const (
	ImportAll            = "all"
	ImportDefaultAndPool = "default-and-ue-pools"
	ImportDefaultOnly    = "default-only"
	ImportUEPools        = "ue-pools"
	ImportNone           = "none"
	ImportCustom         = "custom"
)

// ImportPresets lists the presets, the owner's default first.
var ImportPresets = []string{ImportAll, ImportDefaultAndPool, ImportDefaultOnly, ImportUEPools, ImportNone, ImportCustom}

// ImportPolicy is what this host accepts from its neighbors. The guard
// (management sources, the admin's address, connected subnets, our own
// prefixes, host-local and special ranges) is always applied first and
// can't be edited.
type ImportPolicy struct {
	Preset               string   `json:"preset" enum:"all,default-and-ue-pools,default-only,ue-pools,none,custom" doc:"all (the default): everything the guard and max-prefix allow"`
	Accept               []string `json:"accept" doc:"custom: CIDR, optionally followed by 'le N' and/or 'ge N'"`
	PreferLearnedDefault bool     `json:"prefer_learned_default" doc:"Make the static default gateway a floating route (distance 250) so a learned default wins while it exists"`
	// Reject and RejectUEPools are checked after the guard and before the
	// preset: a route they match is never accepted, whatever the preset.
	Reject        []string `json:"reject,omitempty" required:"false" doc:"Never accepted, whatever the preset: CIDR, optionally followed by 'le N' and/or 'ge N' ('10.46.0.0/24 le 32' is the prefix and everything inside it)"`
	RejectUEPools bool     `json:"reject_ue_pools,omitempty" required:"false" doc:"Never accept a route equal to or inside a UE pool, for when another core announces the same pool subnets; the UE pools keep their static routes"`
}

// Route sources of a UE pool route (R2).
const (
	SourceStatic            = "static"
	SourceLearned           = "learned"
	SourceLearnedFallback   = "learned-with-fallback"
	floatingMetric          = 4194304000 // 250 << 24: zebra reads distance 250
	defaultBFDMultiplier    = 3
	defaultBFDIntervalMs    = 300
	defaultOSPFHello        = 10
	defaultOSPFDead         = 40
	defaultOSPFPriority     = 1 // FRR's; its running config leaves it out
	defaultBGPKeepalive     = 60
	defaultBGPHold          = 180
	maxAdvancedSnippetBytes = 64 << 10
)

// RoutingSecrets are the secret-store names a routing block uses, with
// what each is for.
func (r *Routing) SecretNames() map[string]string {
	out := map[string]string{}
	if r == nil {
		return out
	}
	if r.OSPF != nil {
		for _, t := range r.Transits {
			if t.OSPF != nil && t.OSPF.Auth != AuthNone {
				out[agentapi.RoutingSecretName("ospf", t.Interface)] = "OSPF key on " + t.Interface
			}
		}
	}
	if r.BGP != nil {
		for _, n := range r.BGP.Neighbors {
			if n.Auth == AuthMD5 {
				out[agentapi.RoutingSecretName("bgp", n.Address)] = "BGP password for " + n.Address
			}
		}
	}
	return out
}

// TakeSecrets returns the write-only secrets entered in m (keyed by their
// secret-store names) and removes them from m, so nothing downstream (the
// transaction's metadata, the saved model, history) ever holds them.
func (m *Model) TakeSecrets() map[string]string {
	out := map[string]string{}
	r := m.Routing
	if r == nil {
		return out
	}
	for i := range r.Transits {
		if l := r.Transits[i].OSPF; l != nil {
			if l.Key != "" {
				out[agentapi.RoutingSecretName("ospf", strings.TrimSpace(r.Transits[i].Interface))] = l.Key
			}
			l.Key = ""
		}
	}
	if r.BGP != nil {
		for i := range r.BGP.Neighbors {
			n := &r.BGP.Neighbors[i]
			if n.Password != "" {
				out[agentapi.RoutingSecretName("bgp", strings.TrimSpace(n.Address))] = n.Password
			}
			n.Password = ""
		}
	}
	return out
}

// MarkStoredSecrets sets the read-only KeySet/PasswordSet flags from has.
func (m *Model) MarkStoredSecrets(has func(name string) bool) {
	r := m.Routing
	if r == nil {
		return
	}
	for i := range r.Transits {
		if l := r.Transits[i].OSPF; l != nil {
			l.KeySet = has(agentapi.RoutingSecretName("ospf", r.Transits[i].Interface))
		}
	}
	if r.BGP != nil {
		for i := range r.BGP.Neighbors {
			n := &r.BGP.Neighbors[i]
			n.PasswordSet = has(agentapi.RoutingSecretName("bgp", n.Address))
		}
	}
}

func (r *Routing) normalize() {
	r.RouterID = strings.TrimSpace(r.RouterID)
	if r.Transits == nil {
		r.Transits = []Transit{}
	}
	for i := range r.Transits {
		t := &r.Transits[i]
		t.Interface = strings.TrimSpace(t.Interface)
		if l := t.OSPF; l != nil {
			l.Area = strings.TrimSpace(l.Area)
			if l.Area == "" {
				l.Area = "0.0.0.0"
			}
			if l.Network == "" {
				l.Network = "point-to-point"
			}
			if l.Auth == "" {
				l.Auth = AuthNone
			}
			if l.Auth != AuthNone && l.KeyID == 0 {
				l.KeyID = 1
			}
			if l.Auth == AuthNone {
				l.KeyID = 0
			}
		}
	}
	if r.BGP != nil {
		if r.BGP.GracefulRestart == "" {
			r.BGP.GracefulRestart = "helper"
		}
		if r.BGP.Neighbors == nil {
			r.BGP.Neighbors = []Neighbor{}
		}
		for i := range r.BGP.Neighbors {
			n := &r.BGP.Neighbors[i]
			n.Address = strings.TrimSpace(n.Address)
			if a, err := netip.ParseAddr(n.Address); err == nil {
				n.Address = a.String()
			}
			n.Description = oneLine(n.Description)
			n.UpdateSource = strings.TrimSpace(n.UpdateSource)
			if n.Auth == "" {
				n.Auth = AuthNone
			}
			if n.MaxPrefix == 0 {
				n.MaxPrefix = defaultMaxPrefix
			}
			if n.MaxPrefixMode == "" {
				n.MaxPrefixMode = "restart"
			}
			if n.MaxPrefixRetry == 0 && n.MaxPrefixMode == "restart" {
				n.MaxPrefixRetry = defaultMaxPrefixMin
			}
			if n.MaxPrefixMode != "restart" {
				n.MaxPrefixRetry = 0
			}
			if !n.BFD {
				n.BFDStrict = false
			}
			if n.Import != nil {
				n.Import.normalize()
				n.Import.PreferLearnedDefault = false
			}
		}
	}
	if r.BFD.Multiplier == 0 {
		r.BFD.Multiplier = defaultBFDMultiplier
	}
	if r.BFD.RxMs == 0 {
		r.BFD.RxMs = defaultBFDIntervalMs
	}
	if r.BFD.TxMs == 0 {
		r.BFD.TxMs = defaultBFDIntervalMs
	}
	if r.Advertise == nil {
		r.Advertise = []Advertised{}
	}
	for i := range r.Advertise {
		a := &r.Advertise[i]
		a.Prefix = strings.TrimSpace(a.Prefix)
		if p, err := netip.ParsePrefix(a.Prefix); err == nil {
			a.Prefix = p.String()
		} else if ad, err := netip.ParseAddr(a.Prefix); err == nil {
			a.Prefix = netip.PrefixFrom(ad, ad.BitLen()).String()
		}
		a.Interface = strings.TrimSpace(a.Interface)
		a.Description = oneLine(a.Description)
		via := []string{}
		for _, v := range a.Via {
			v = strings.ToLower(strings.TrimSpace(v))
			if v != "" && !slices.Contains(via, v) {
				via = append(via, v)
			}
		}
		slices.Sort(via)
		a.Via = via
		if a.Kind != AdvCustom {
			a.Anchor = false
		}
	}
	r.Import.normalize()
	r.Advanced = strings.TrimRight(strings.ReplaceAll(r.Advanced, "\r\n", "\n"), " \n\t")
}

// normalize fills an import policy's defaults and cleans its lists.
func (p *ImportPolicy) normalize() {
	if p.Preset == "" {
		p.Preset = ImportAll
	}
	p.Accept = cleanList(p.Accept)
	p.Reject = cleanList(p.Reject)
	if p.Preset != ImportCustom {
		p.Accept = []string{}
	}
}

// importFor is the import policy routes from neighbor n go through: its
// own, else the host's.
func (r *Routing) importFor(n Neighbor) *ImportPolicy {
	if n.Import != nil {
		return n.Import
	}
	return &r.Import
}

// importPaths are the import policies routes can arrive through: the
// host's for OSPF (and for a host with no protocol at all), and each BGP
// neighbor's.
func (r *Routing) importPaths() []*ImportPolicy {
	var out []*ImportPolicy
	if r.OSPF != nil || r.BGP == nil || len(r.BGP.Neighbors) == 0 {
		out = append(out, &r.Import)
	}
	if r.BGP != nil {
		for _, n := range r.BGP.Neighbors {
			out = append(out, r.importFor(n))
		}
	}
	return out
}

// transit returns the transit on interface n.
func (r *Routing) transit(n string) *Transit {
	for i := range r.Transits {
		if r.Transits[i].Interface == n {
			return &r.Transits[i]
		}
	}
	return nil
}

// IsTransit reports whether interface n is a routing transit.
func (r *Routing) IsTransit(n string) bool { return r != nil && r.transit(n) != nil }

// ospfOn reports whether OSPF runs on at least one transit.
func (r *Routing) ospfLinks() []Transit {
	var out []Transit
	if r.OSPF == nil {
		return out
	}
	for _, t := range r.Transits {
		if t.OSPF != nil {
			out = append(out, t)
		}
	}
	return out
}

// BFDUsed reports whether any neighbor or link uses BFD (bfdd runs only then).
func (r *Routing) BFDUsed() bool {
	for _, t := range r.ospfLinks() {
		if t.OSPF.BFD {
			return true
		}
	}
	if r.BGP != nil {
		for _, n := range r.BGP.Neighbors {
			if n.BFD {
				return true
			}
		}
	}
	return false
}

// ResolvedRouterID is the router ID FRR gets: the configured one, else the
// first advertised IPv4 /32, else the first IPv4 transit address.
func (m Model) ResolvedRouterID() string {
	r := m.Routing
	if r == nil {
		return ""
	}
	if r.RouterID != "" {
		return r.RouterID
	}
	for _, a := range r.Advertise {
		if p, err := netip.ParsePrefix(a.Prefix); err == nil && p.Addr().Is4() && p.Bits() == 32 {
			return p.Addr().String()
		}
	}
	for _, t := range r.Transits {
		if f := m.Find(t.Interface); f != nil {
			for _, s := range f.Addresses {
				if p, err := netip.ParsePrefix(s); err == nil && p.Addr().Is4() {
					return p.Addr().String()
				}
			}
		}
	}
	return ""
}

// PinRouterID makes an automatic router ID explicit when the model is
// applied, so a later change (withdrawing the service address it came
// from, say) doesn't change it: a new router ID resets every BGP session
// and restarts OSPF. The ID in force is kept while this host still has
// that address; otherwise it is resolved afresh.
func (m *Model) PinRouterID(old Model) {
	if m.Routing == nil || m.Routing.RouterID != "" {
		return
	}
	if id := old.ResolvedRouterID(); id != "" {
		if a, err := netip.ParseAddr(id); err == nil {
			if _, ok := m.hostAddrs()[a]; ok {
				m.Routing.RouterID = id
				return
			}
		}
	}
	m.Routing.RouterID = m.ResolvedRouterID()
}

// hostAddrs are every static address in the model.
func (m Model) hostAddrs() map[netip.Addr]string {
	out := map[netip.Addr]string{}
	for _, f := range m.Interfaces {
		for _, s := range f.Addresses {
			if p, err := netip.ParsePrefix(s); err == nil {
				out[p.Addr()] = f.Name
			}
		}
	}
	return out
}

// connected are the masked subnets of every static address.
func (m Model) connected() []netip.Prefix {
	var out []netip.Prefix
	for _, f := range m.Interfaces {
		if !f.Enabled {
			continue
		}
		for _, s := range f.Addresses {
			if p, err := netip.ParsePrefix(s); err == nil {
				if !slices.Contains(out, p.Masked()) {
					out = append(out, p.Masked())
				}
			}
		}
	}
	return out
}

// onTransit reports whether a is on the connected subnet of a transit link.
func (m Model) onTransit(a netip.Addr) string {
	for _, t := range m.Routing.Transits {
		if f := m.Find(t.Interface); f != nil && onSubnet(f.Addresses, a) {
			return t.Interface
		}
	}
	return ""
}

// UEPoolPrefixes are the UE pools EasyIMS knows: UE pool routes and the
// firewall's UE pool set.
func (m Model) UEPoolPrefixes() []netip.Prefix {
	var out []netip.Prefix
	add := func(s string) {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			if a, err2 := netip.ParseAddr(s); err2 == nil {
				p = netip.PrefixFrom(a, a.BitLen())
			} else {
				return
			}
		}
		p = p.Masked()
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, r := range m.Routes {
		if r.Purpose == PurposeUEPool {
			add(r.Destination)
		}
	}
	if m.Firewall != nil {
		for _, s := range m.Firewall.UEPools {
			add(s)
		}
	}
	return out
}

var areaRe = regexp.MustCompile(`^\d+(\.\d+\.\d+\.\d+)?$`)

func validArea(a string) bool {
	if !areaRe.MatchString(a) {
		return false
	}
	if strings.Contains(a, ".") {
		_, err := netip.ParseAddr(a)
		return err == nil
	}
	v, err := strconv.ParseUint(a, 10, 32)
	return err == nil && v <= 4294967295
}

// importEntryRe is "CIDR [ge N] [le N]".
var importEntryRe = regexp.MustCompile(`^(\S+)(?:\s+ge\s+(\d+))?(?:\s+le\s+(\d+))?$`)

// parseImportEntry parses one custom import entry.
func parseImportEntry(s string) (netip.Prefix, int, int, error) {
	mm := importEntryRe.FindStringSubmatch(strings.TrimSpace(s))
	if mm == nil {
		return netip.Prefix{}, 0, 0, fmt.Errorf("%q is not 'CIDR [ge N] [le N]'", s)
	}
	p, err := netip.ParsePrefix(mm[1])
	if err != nil {
		return netip.Prefix{}, 0, 0, fmt.Errorf("%q is not a prefix in CIDR form", mm[1])
	}
	if p != p.Masked() {
		return netip.Prefix{}, 0, 0, fmt.Errorf("%s has host bits set; did you mean %s?", mm[1], p.Masked())
	}
	ge, le := 0, 0
	if mm[2] != "" {
		ge, _ = strconv.Atoi(mm[2])
	}
	if mm[3] != "" {
		le, _ = strconv.Atoi(mm[3])
	}
	max := p.Addr().BitLen()
	if ge != 0 && (ge <= p.Bits() || ge > max) {
		return netip.Prefix{}, 0, 0, fmt.Errorf("%q: ge must be longer than /%d and at most %d", s, p.Bits(), max)
	}
	if le != 0 && (le < p.Bits() || le > max || (ge != 0 && le < ge)) {
		return netip.Prefix{}, 0, 0, fmt.Errorf("%q: le must be between /%d and %d (and not below ge)", s, p.Bits(), max)
	}
	return p, ge, le, nil
}

// importAcceptsDefault reports whether a path routes arrive through (OSPF
// or a BGP neighbor) can accept a default route.
func (r *Routing) importAcceptsDefault(v4 bool) bool {
	for _, p := range r.importPaths() {
		if p.acceptsDefault(v4) {
			return true
		}
	}
	return false
}

// importAccepts reports whether a path routes arrive through can accept
// prefix p.
func (r *Routing) importAccepts(p netip.Prefix, pools []netip.Prefix) bool {
	for _, ip := range r.importPaths() {
		if ip.accepts(p, pools) {
			return true
		}
	}
	return false
}

// acceptsDefault reports whether the import policy can accept a default
// route.
func (ip *ImportPolicy) acceptsDefault(v4 bool) bool {
	def := netip.MustParsePrefix("::/0")
	if v4 {
		def = netip.MustParsePrefix("0.0.0.0/0")
	}
	if ip.rejects(def, nil) {
		return false
	}
	switch ip.Preset {
	case ImportAll, ImportDefaultAndPool, ImportDefaultOnly:
		return true
	case ImportCustom:
		for _, e := range ip.Accept {
			if p, _, _, err := parseImportEntry(e); err == nil && p.Bits() == 0 && p.Addr().Is4() == v4 {
				return true
			}
		}
	}
	return false
}

// accepts reports whether the import policy can accept prefix p.
func (ip *ImportPolicy) accepts(p netip.Prefix, pools []netip.Prefix) bool {
	if ip.rejects(p, pools) {
		return false
	}
	switch ip.Preset {
	case ImportAll:
		return true
	case ImportDefaultAndPool, ImportUEPools:
		for _, u := range pools {
			if u.Contains(p.Addr()) && p.Bits() >= u.Bits() {
				return true
			}
		}
		return ip.Preset == ImportDefaultAndPool && p.Bits() == 0
	case ImportDefaultOnly:
		return p.Bits() == 0
	case ImportCustom:
		for _, e := range ip.Accept {
			if q, ge, le, err := parseImportEntry(e); err == nil && importEntryMatches(q, ge, le, p) {
				return true
			}
		}
	}
	return false
}

// importEntryMatches reports whether prefix p matches an import entry
// (prefix q with optional ge/le), as an FRR prefix-list would.
func importEntryMatches(q netip.Prefix, ge, le int, p netip.Prefix) bool {
	if q.Addr().Is4() != p.Addr().Is4() || !q.Contains(p.Addr()) || p.Bits() < q.Bits() {
		return false
	}
	lo, hi := q.Bits(), q.Bits()
	if ge != 0 {
		lo = ge
		hi = p.Addr().BitLen()
	}
	if le != 0 {
		hi = le
	}
	return p.Bits() >= lo && p.Bits() <= hi
}

// rejects reports whether the reject list or the UE pool rejection stops
// prefix p, whatever the preset.
func (ip *ImportPolicy) rejects(p netip.Prefix, pools []netip.Prefix) bool {
	for _, e := range ip.Reject {
		if q, ge, le, err := parseImportEntry(e); err == nil && importEntryMatches(q, ge, le, p) {
			return true
		}
	}
	if ip.RejectUEPools {
		for _, u := range pools {
			if u.Addr().Is4() == p.Addr().Is4() && u.Contains(p.Addr()) && p.Bits() >= u.Bits() {
				return true
			}
		}
	}
	return false
}

// advancedForbidden are lines the Advanced snippet may not contain:
// networkd owns links, EasyIMS owns forwarding, the hostname and the
// secrets (they would be stored in clear in the model and its history).
var advancedForbidden = []struct {
	re  *regexp.Regexp
	why string
}{
	{regexp.MustCompile(`^\s*(ip|ipv6) address\b`), "addresses belong to the interface settings (networkd owns links)"},
	{regexp.MustCompile(`^\s*(no\s+)?link-detect\b`), "link settings belong to networkd"},
	{regexp.MustCompile(`^\s*(no\s+)?(ip|ipv6) forwarding\b`), "this host never forwards (ADR-0023)"},
	{regexp.MustCompile(`^\s*hostname\b`), "the hostname is set in System settings"},
	{regexp.MustCompile(`\bpassword\b|\bkey-string\b|\bmessage-digest-key\b|\bauthentication-key\b`), "passwords and keys go in the neighbor and link settings, where they are kept in the secret store"},
	{regexp.MustCompile(`^\s*network\s+\S+\s+area\b`), "OSPF runs per interface here; mixing 'network … area' with it is unsupported by FRR"},
	{regexp.MustCompile(`^\s*frr\s+(version|defaults)\b`), "EasyIMS pins the FRR profile"},
	{regexp.MustCompile(`^\s*write\b|^\s*copy\b`), "EasyIMS never saves the running configuration"},
	// The guard and the host-only rules (ADR-0023) can't be weakened
	// from here: the snippet may add policy, never replace EasyIMS's.
	{regexp.MustCompile(`(?i)\bEASYIMS-|\bprofile\s+easyims\b`), "EasyIMS's own route-maps, prefix-lists, key chains and BFD profile are reserved (the import guard lives in them); use names of your own"},
	{regexp.MustCompile(`^\s*(no\s+)?neighbor\s+\S+\s+(route-map|unsuppress-map|default-originate)\b`), "a neighbor's import and export route-maps are EasyIMS's: the guard runs first in them, and only Advertised networks are announced"},
	{regexp.MustCompile(`^\s*(no\s+)?neighbor\s+\S+\s+maximum-prefix\b`), "the max-prefix limit is a neighbor setting"},
	{regexp.MustCompile(`^\s*(no\s+)?(ip|ipv6)\s+protocol\b`), "zebra's import filter applies the guard to OSPF routes"},
	{regexp.MustCompile(`^\s*(no\s+)?(redistribute|default-information|aggregate-address)\b`), "this host announces only its Advertised networks (it is not a router)"},
	{regexp.MustCompile(`^\s*(no\s+)?network\s+\S+\s*$`), "announce prefixes under Advertised networks"},
	{regexp.MustCompile(`^\s*(no\s+)?max-metric\b`), "max-metric keeps neighbors from routing through this host (ADR-0023)"},
}

var routerBGPRe = regexp.MustCompile(`^\s*router bgp\s+(\d+)`)
var ifaceShutdownCtxRe = regexp.MustCompile(`^\s*interface\s+(\S+)`)

// validateAdvanced checks the Advanced snippet.
func (r *Routing) validateAdvanced(bad func(string, ...any)) {
	if len(r.Advanced) > maxAdvancedSnippetBytes {
		bad("routing: the Advanced snippet is larger than 64 KiB")
		return
	}
	if strings.ContainsRune(r.Advanced, 0) {
		bad("routing: the Advanced snippet contains a NUL byte")
		return
	}
	inIface := false
	for i, line := range strings.Split(r.Advanced, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "!") {
			continue
		}
		if ifaceShutdownCtxRe.MatchString(line) {
			inIface = true
		} else if !strings.HasPrefix(line, " ") && t != "exit" {
			inIface = false
		}
		if inIface && (t == "shutdown" || strings.HasPrefix(t, "shutdown ")) {
			bad("routing: Advanced line %d: an interface's shutdown belongs to the interface settings (networkd owns links)", i+1)
		}
		for _, f := range advancedForbidden {
			if f.re.MatchString(line) {
				bad("routing: Advanced line %d (%s): %s", i+1, t, f.why)
			}
		}
		if mm := routerBGPRe.FindStringSubmatch(line); mm != nil {
			if r.BGP == nil || mm[1] != strconv.FormatUint(uint64(r.BGP.ASN), 10) {
				bad("routing: Advanced line %d: 'router bgp %s' must use the local AS of the BGP settings", i+1, mm[1])
			}
		}
	}
}

// AdvancedLines are the snippet's non-empty, non-comment lines, trimmed.
func (r *Routing) AdvancedLines() []string {
	var out []string
	if r == nil {
		return out
	}
	for _, l := range strings.Split(r.Advanced, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "!") {
			out = append(out, t)
		}
	}
	return out
}

func validASN(a uint32) bool { return a != 0 && a != 23456 }

// validateRouting adds the routing problems to bad. hasSecret reports
// whether a secret is stored (or entered in this change).
func (m Model) validateRouting(bad func(string, ...any)) {
	r := m.Routing
	if r == nil {
		return
	}
	if r.OSPF == nil && r.BGP == nil {
		bad("routing: turn on OSPF or BGP, or turn dynamic routing off")
	}
	if r.RouterID != "" {
		a, err := netip.ParseAddr(r.RouterID)
		switch {
		case err != nil || !a.Is4():
			bad("routing: router ID %q is not an IPv4 address", r.RouterID)
		case a.IsUnspecified() || a.IsMulticast() || a.IsLoopback() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}):
			bad("routing: %s can't be a router ID", a)
		}
	} else if m.ResolvedRouterID() == "" {
		bad("routing: set a router ID: there is no IPv4 /32 advertised and no IPv4 transit address to take one from")
	}
	// Transits.
	seen := map[string]bool{}
	for _, t := range r.Transits {
		w := "routing: transit " + t.Interface
		if seen[t.Interface] {
			bad("%s is listed twice", w)
			continue
		}
		seen[t.Interface] = true
		f := m.Find(t.Interface)
		switch {
		case f == nil:
			bad("%s is not a managed interface", w)
			continue
		case !f.Enabled:
			bad("%s is disabled", w)
		case f.Kind != KindEthernet && f.Kind != KindBond && f.Kind != KindVLAN:
			bad("%s: a transit must be an ethernet, bond or VLAN interface", w)
		case m.MasterOf(f.Name) != "":
			bad("%s is a port of %s; use %s", w, m.MasterOf(f.Name), m.MasterOf(f.Name))
		}
		if f.DHCP4 {
			bad("%s: DHCP isn't allowed on a transit link; give it a static IPv4 address", w)
		}
		v4, v6 := false, false
		var nets6 []netip.Prefix
		for _, s := range f.Addresses {
			if p, err := netip.ParsePrefix(s); err == nil {
				v4 = v4 || p.Addr().Is4()
				v6 = v6 || p.Addr().Is6()
				if p.Addr().Is6() {
					nets6 = append(nets6, p.Masked())
				}
			}
		}
		// IPv6 routing on the link (OSPFv3, or an IPv6 BGP neighbor on its
		// subnet) needs a fixed IPv6 address; IPv4-only routing doesn't
		// care whether the link also takes router advertisements (a
		// management interface usually does).
		routes6 := t.OSPF != nil && r.OSPF != nil && r.OSPF.IPv6
		if r.BGP != nil {
			for _, n := range r.BGP.Neighbors {
				if a, err := netip.ParseAddr(n.Address); err == nil && a.Is6() {
					for _, p := range nets6 {
						routes6 = routes6 || p.Contains(a)
					}
				}
			}
		}
		if routes6 && (f.DHCP6 || f.AcceptRA) {
			bad("%s: IPv6 routing (OSPFv3 or an IPv6 BGP neighbor) needs a static IPv6 address; turn off DHCPv6 and router advertisements on it", w)
		}
		if t.OSPF != nil {
			if r.OSPF == nil {
				bad("%s: OSPF is off; turn it on or remove the link's OSPF settings", w)
			}
			if !v4 {
				bad("%s: OSPF needs a static IPv4 address on the link", w)
			}
			l := t.OSPF
			if !validArea(l.Area) {
				bad("%s: area %q is not an area ID (0.0.0.51 or 51)", w, l.Area)
			}
			if l.Network != "point-to-point" && l.Network != "broadcast" {
				bad("%s: link type must be point-to-point or broadcast", w)
			}
			if l.Cost < 0 || l.Cost > 65535 {
				bad("%s: cost must be 1-65535 (0 keeps FRR's default)", w)
			}
			if l.Hello < 0 || l.Hello > 65535 {
				bad("%s: hello interval must be 1-65535 seconds", w)
			}
			if l.Priority < 0 || l.Priority > 255 {
				bad("%s: priority must be 0-255", w)
			}
			hello, dead := l.Hello, l.Dead
			if hello == 0 {
				hello = defaultOSPFHello
			}
			if dead == 0 {
				dead = defaultOSPFDead
			}
			if l.Dead < 0 || l.Dead > 65535 || dead <= hello {
				bad("%s: the dead interval (%d s) must be longer than the hello interval (%d s)", w, dead, hello)
			}
			if !slices.Contains(OSPFAuths, l.Auth) {
				bad("%s: unknown OSPF authentication %q", w, l.Auth)
			}
			if l.Auth != AuthNone && (l.KeyID < 1 || l.KeyID > 255) {
				bad("%s: key ID must be 1-255", w)
			}
			if l.Auth == AuthMD5 && len(l.Key) > 16 {
				bad("%s: an OSPF MD5 key is at most 16 characters", w)
			}
			if l.Auth != AuthNone && len(l.Key) > 80 {
				bad("%s: the key is longer than 80 characters", w)
			}
			if strings.ContainsAny(l.Key, " \t\r\n\x00") {
				bad("%s: the key can't contain spaces or line breaks", w)
			}
			if r.OSPF != nil && r.OSPF.IPv6 && l.Auth == AuthMD5 {
				bad("%s: OSPFv3 has no MD5 authentication; use an HMAC-SHA key chain or turn OSPFv3 off", w)
			}
			if r.OSPF != nil && r.OSPF.IPv6 && !v6 {
				bad("%s: OSPFv3 needs a static IPv6 address on the link", w)
			}
		}
	}
	if r.OSPF != nil && len(r.ospfLinks()) == 0 {
		bad("routing: OSPF is on but no transit link runs it")
	}
	if len(r.Transits) == 0 {
		bad("routing: add a transit link")
	}
	own := m.hostAddrs()
	// BGP.
	if b := r.BGP; b != nil {
		if !validASN(b.ASN) {
			bad("routing: the local AS must be 1-4294967295 and not 23456 (AS_TRANS)")
		}
		if !slices.Contains(BGPGracefulModes, b.GracefulRestart) {
			bad("routing: BGP graceful restart must be helper, restart or disable")
		}
		if len(b.Neighbors) == 0 {
			bad("routing: BGP is on but has no neighbor")
		}
		seenN := map[string]bool{}
		for _, n := range b.Neighbors {
			w := "routing: neighbor " + n.Address
			a, err := netip.ParseAddr(n.Address)
			if err != nil {
				bad("routing: neighbor %q is not an IP address", n.Address)
				continue
			}
			if seenN[a.String()] {
				bad("%s is listed twice", w)
			}
			seenN[a.String()] = true
			switch {
			case a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast():
				bad("%s can't be a BGP neighbor", w)
			case own[a] != "":
				bad("%s is this host's own address (on %s)", w, own[a])
			}
			if !validASN(n.RemoteASN) {
				bad("%s: the remote AS must be 1-4294967295 and not 23456", w)
			}
			if n.Multihop == 0 {
				if m.onTransit(a) == "" {
					bad("%s is not on a transit link's subnet; set multihop and an update source", w)
				}
			} else {
				if n.Multihop < 2 || n.Multihop > 255 {
					bad("%s: multihop must be 2-255 hops", w)
				}
				if n.UpdateSource == "" {
					bad("%s: a multihop neighbor needs an update source", w)
				}
			}
			if n.UpdateSource != "" {
				us, err := netip.ParseAddr(n.UpdateSource)
				switch {
				case err != nil:
					bad("%s: update source %q is not an address", w, n.UpdateSource)
				case own[us] == "":
					bad("%s: update source %s is not an address of this host", w, us)
				case us.Is4() != a.Is4():
					bad("%s: the update source must be of the same address family", w)
				}
			}
			if n.Hold != 0 && (n.Hold < 3 || n.Hold > 65535) {
				bad("%s: hold time must be 0 or 3-65535 seconds", w)
			}
			hold := n.Hold
			if hold == 0 {
				hold = defaultBGPHold
			}
			if n.Keepalive < 0 || n.Keepalive > 65535 || (n.Keepalive > hold/3) {
				bad("%s: keepalive must be at most a third of the hold time (%d s)", w, hold)
			}
			if n.Auth != AuthNone && n.Auth != AuthMD5 {
				bad("%s: authentication must be none or md5", w)
			}
			if len(n.Password) > 80 {
				bad("%s: a TCP-MD5 password is at most 80 bytes", w)
			}
			if strings.ContainsAny(n.Password, " \t\r\n\x00") {
				bad("%s: the password can't contain spaces or line breaks", w)
			}
			if n.MaxPrefix < 1 {
				bad("%s: max prefixes must be at least 1", w)
			}
			if n.MaxPrefixMode != "restart" && n.MaxPrefixMode != "warning-only" {
				bad("%s: the max-prefix action must be restart or warning-only", w)
			}
			if n.MaxPrefixMode == "restart" && (n.MaxPrefixRetry < 1 || n.MaxPrefixRetry > 65535) {
				bad("%s: retry after 1-65535 minutes", w)
			}
			if a.Is6() && !m.hasV6Transit() && n.Multihop == 0 {
				bad("%s: an IPv6 neighbor needs an IPv6 address on a transit link", w)
			}
		}
	}
	// Advertised networks.
	pools := m.UEPoolPrefixes()
	seenA := map[string]bool{}
	for _, adv := range r.Advertise {
		w := "routing: advertised " + adv.Prefix
		p, err := netip.ParsePrefix(adv.Prefix)
		if err != nil {
			bad("routing: advertised %q is not a prefix in CIDR form", adv.Prefix)
			continue
		}
		if p != p.Masked() {
			bad("%s has host bits set; did you mean %s?", w, p.Masked())
		}
		if seenA[p.String()] {
			bad("%s is listed twice", w)
		}
		seenA[p.String()] = true
		if p.Addr().IsLoopback() || p.Addr().IsLinkLocalUnicast() || p.Addr().IsMulticast() || p.Bits() == 0 {
			bad("%s can't be announced (host-local, link-local, multicast or default)", w)
		}
		for _, u := range pools {
			if u.Overlaps(p) {
				bad("%s overlaps the UE pool %s: UE pools are learned, never announced (this host is not a transit router)", w, u)
			}
		}
		if len(adv.Via) == 0 {
			bad("%s: choose OSPF, BGP or both", w)
		}
		for _, v := range adv.Via {
			switch v {
			case ProtoOSPF:
				if r.OSPF == nil {
					bad("%s: OSPF is off", w)
				} else if p.Addr().Is6() && !r.OSPF.IPv6 {
					bad("%s: an IPv6 prefix needs OSPFv3 (turn on IPv6 in the OSPF settings)", w)
				}
				if adv.Kind == AdvCustom && !adv.Anchor {
					bad("%s: OSPF can announce a custom prefix only with a discard route (Anchor)", w)
				}
			case ProtoBGP:
				if r.BGP == nil {
					bad("%s: BGP is off", w)
				} else if !m.bgpFamily(p.Addr().Is4()) {
					bad("%s: no BGP neighbor of that address family", w)
				}
			default:
				bad("%s: unknown protocol %q", w, v)
			}
		}
		switch adv.Kind {
		case AdvServiceAddress:
			f := m.Find(adv.Interface)
			if f == nil {
				bad("%s: interface %q is not managed", w, adv.Interface)
				break
			}
			if !p.IsSingleIP() || !hasAddr(f.Addresses, p.Addr()) {
				bad("%s is not an address on %s", w, f.Name)
			}
		case AdvInterfaceSubnet:
			f := m.Find(adv.Interface)
			if f == nil {
				bad("%s: interface %q is not managed", w, adv.Interface)
				break
			}
			found := false
			for _, s := range f.Addresses {
				if q, err := netip.ParsePrefix(s); err == nil && q.Masked() == p {
					found = true
				}
			}
			if !found {
				bad("%s is not the subnet of an address on %s", w, f.Name)
			}
		case AdvCustom:
		default:
			bad("%s: unknown kind %q", w, adv.Kind)
		}
	}
	// OSPFv3 announces every IPv6 prefix of an interface: all or none.
	if r.OSPF != nil && r.OSPF.IPv6 {
		for _, f := range m.Interfaces {
			if r.IsTransit(f.Name) {
				continue
			}
			var v6, adv6 int
			for _, s := range f.Addresses {
				if q, err := netip.ParsePrefix(s); err == nil && q.Addr().Is6() {
					v6++
					for _, a := range r.Advertise {
						if a.Interface == f.Name && slices.Contains(a.Via, ProtoOSPF) && a.Kind != AdvCustom &&
							(a.Prefix == netip.PrefixFrom(q.Addr(), 128).String() || a.Prefix == q.Masked().String()) {
							adv6++
							break
						}
					}
				}
			}
			if adv6 > 0 && adv6 < v6 {
				bad("routing: OSPFv3 announces every IPv6 address of %s; announce all %d of them over OSPF, or none", f.Name, v6)
			}
		}
	}
	// Import.
	r.Import.validate("routing: ", pools, bad)
	if r.BGP != nil {
		for _, n := range r.BGP.Neighbors {
			if n.Import == nil {
				continue
			}
			w := fmt.Sprintf("routing: neighbor %s: ", n.Address)
			n.Import.validate(w, pools, bad)
			if n.Import.PreferLearnedDefault {
				bad("%s'prefer a learned default' is set on the host's import policy, not a neighbor's", w)
			}
			if a, err := netip.ParseAddr(n.Address); err == nil && n.Import.Preset == ImportUEPools && !slices.ContainsFunc(pools, func(u netip.Prefix) bool { return u.Addr().Is4() == a.Is4() }) {
				bad("%saccepts only the UE pools, but no UE pool of its address family is declared (Network > Routes, purpose UE pool)", w)
			}
		}
	}
	if r.Import.PreferLearnedDefault && !r.importAcceptsDefault(true) {
		bad("routing: 'prefer a learned default' needs an import policy that accepts the default route")
	}
	for _, rt := range m.Routes {
		if rt.Source == SourceLearned || rt.Source == SourceLearnedFallback {
			p, err := netip.ParsePrefix(rt.Destination)
			if err == nil && !r.importAccepts(p, pools) {
				bad("routing: UE pool %s is to be learned, but no import policy accepts it (the host's, used by OSPF, or a BGP neighbor's own)", rt.Destination)
			}
		}
	}
	r.validateAdvanced(bad)
}

// validate checks one import policy; w prefixes the messages.
func (ip *ImportPolicy) validate(w string, pools []netip.Prefix, bad func(string, ...any)) {
	if !slices.Contains(ImportPresets, ip.Preset) {
		bad("%sunknown import preset %q", w, ip.Preset)
	}
	for _, e := range ip.Accept {
		if _, _, _, err := parseImportEntry(e); err != nil {
			bad("%simport: %v", w, err)
		}
	}
	if ip.Preset == ImportCustom && len(ip.Accept) == 0 {
		bad("%sthe custom import list is empty; choose Nothing to accept nothing", w)
	}
	for _, e := range ip.Reject {
		if _, _, _, err := parseImportEntry(e); err != nil {
			bad("%simport reject list: %v", w, err)
		}
	}
	if ip.RejectUEPools {
		switch {
		case len(pools) == 0:
			bad("%s'never learn the UE pools' is on, but no UE pool is declared (Network > Routes, purpose UE pool, or the firewall's UE pools)", w)
		case ip.Preset == ImportUEPools || ip.Preset == ImportDefaultAndPool:
			bad("%sthe import preset accepts the UE pools while 'never learn the UE pools' is on; choose one", w)
		}
	}
}

func hasAddr(addrs []string, a netip.Addr) bool {
	for _, s := range addrs {
		if p, err := netip.ParsePrefix(s); err == nil && p.Addr() == a {
			return true
		}
	}
	return false
}

func (m Model) hasV6Transit() bool {
	for _, t := range m.Routing.Transits {
		if f := m.Find(t.Interface); f != nil {
			for _, s := range f.Addresses {
				if p, err := netip.ParsePrefix(s); err == nil && p.Addr().Is6() {
					return true
				}
			}
		}
	}
	return false
}

func (m Model) bgpFamily(v4 bool) bool {
	if m.Routing.BGP == nil {
		return false
	}
	for _, n := range m.Routing.BGP.Neighbors {
		if a, err := netip.ParseAddr(n.Address); err == nil && a.Is4() == v4 {
			return true
		}
	}
	return false
}
