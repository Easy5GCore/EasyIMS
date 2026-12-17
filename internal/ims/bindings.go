package ims

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/network"
)

// Service addresses (ADR-0011): one slot per address an IMS component
// listens on, with the side it faces and who must reach it. The slots are
// a view over the site; changing one changes the site field behind it.

// Faces of a slot: who has to reach it.
const (
	FaceUE       = "ue"       // phones, through the packet core's UPF
	FaceCore     = "core"     // the packet core's PCRF, PCF or SCP
	FaceCarrier  = "carrier"  // SIP trunk providers
	FaceOAM      = "oam"      // administrators
	FaceInternal = "internal" // other components on this host only
)

// BindingSlot is one address a component listens on or advertises.
type BindingSlot struct {
	ID        string `json:"id"`
	Component string `json:"component"`
	Purpose   string `json:"purpose"`
	Face      string `json:"face" enum:"ue,core,carrier,oam,internal"`
	// Address is the address in force; Addresses is set instead for slots
	// that answer on several addresses (DNS).
	Address   string   `json:"address"`
	Addresses []string `json:"addresses,omitempty" required:"false"`
	Multi     bool     `json:"multi" doc:"The component answers on several addresses"`
	Port      int      `json:"port,omitempty" required:"false"`
	Ports     string   `json:"ports" doc:"Ports for display and checks, such as 5060, 20000-30000 or 5100-5109,6100-6109"`
	Proto     string   `json:"proto" doc:"udp, tcp, tls, sctp, esp joined with +"`
	Editable  bool     `json:"editable" doc:"The address can be changed here"`
	// PortEditable says the single Port can be changed here.
	PortEditable bool `json:"port_editable"`
	// Follows names the slot this one moves with (same address).
	Follows string `json:"follows,omitempty" required:"false"`
	// Inherit names the slot whose address is used while Address is blank.
	Inherit string `json:"inherit,omitempty" required:"false"`
	// Inherited is true when the address comes from Inherit.
	Inherited bool `json:"inherited"`
	// Public is the address advertised to the far end when the slot is
	// behind NAT, for components that support one.
	Public          string `json:"public,omitempty" required:"false"`
	PublicSupported bool   `json:"public_supported"`
	PublicLabel     string `json:"public_label,omitempty" required:"false"`
	// Active is false for a slot whose component is configured but off
	// (a disabled carrier).
	Active bool   `json:"active"`
	Note   string `json:"note,omitempty" required:"false"`
}

// BindingHost is one of the host's addresses, a candidate for slots.
type BindingHost struct {
	Interface  string `json:"interface"`
	Address    string `json:"address"`
	Prefix     int    `json:"prefix"`
	Family     string `json:"family" enum:"ipv4,ipv6"`
	Up         bool   `json:"up"`
	Management bool   `json:"management" doc:"The interface carries the web UI's address or the address this browser connected to"`
	Kind       string `json:"kind,omitempty" required:"false" doc:"The interface's kind: ethernet, dummy, vlan, bridge, bond"`
	Gateway    string `json:"gateway,omitempty" required:"false" doc:"The interface's default gateway, when it has one"`
}

// BindingIssue is a problem (blocks saving) or a warning about a slot.
type BindingIssue struct {
	Slot     string `json:"slot"`
	Severity string `json:"severity" enum:"error,warning"`
	Message  string `json:"message"`
}

// BindingChange moves one slot. Nil fields are unchanged.
type BindingChange struct {
	ID        string   `json:"id"`
	Address   *string  `json:"address,omitempty" required:"false" doc:"New address; blank makes an inheriting slot follow its parent again"`
	Addresses []string `json:"addresses,omitempty" required:"false" doc:"New address list for multi-address slots (DNS); [] for none"`
	Port      *int     `json:"port,omitempty" required:"false"`
	Public    *string  `json:"public,omitempty" required:"false" doc:"Public (NAT) address; blank for none"`
}

func portRange(lo, hi int) string {
	if hi <= lo {
		return strconv.Itoa(lo)
	}
	return fmt.Sprintf("%d-%d", lo, hi)
}

// TrunkSlotID is a carrier trunk's slot.
func TrunkSlotID(carrier string) string { return "trunk:" + carrier }

// Bindings lists the site's service addresses, UE-facing first.
func Bindings(s Site) []BindingSlot {
	s.Normalize()
	var out []BindingSlot
	pc := s.PCSCF
	out = append(out, BindingSlot{ID: "pcscf", Component: "P-CSCF", Purpose: "SIP from phones (Gm)", Face: FaceUE,
		Address: pc.IP, Port: pc.Port, Ports: strconv.Itoa(pc.Port), Proto: "udp+tcp", Editable: true, PortEditable: true, Active: true,
		Note: "Phones learn this address from your packet core (the SMF or PGW P-CSCF address list, sent in PCO): change it there too. The packet core's UPF must route the UE pool to it without NAT. IPv4 only: an IPv6 P-CSCF address isn't supported yet."})
	if pc.IPsec {
		ports := portRange(pc.IPsecClientPort, pc.IPsecClientPort+pc.IPsecMaxConn-1) + "," + portRange(pc.IPsecServerPort, pc.IPsecServerPort+pc.IPsecMaxConn-1)
		out = append(out, BindingSlot{ID: "pcscf.ipsec", Component: "P-CSCF", Purpose: "IPsec-protected SIP from phones", Face: FaceUE,
			Address: pc.IP, Ports: ports, Proto: "udp+tcp+esp", Follows: "pcscf", Active: true})
	}
	// Rx and N5 share one core-facing address (PCSCF.CoreIP): the P-CSCF
	// address unless set. With both on, N5 moves with Rx.
	core, inherited := pc.CoreAddr(), pc.CoreIP == ""
	coreNote := " Rx and N5 share this address; by default it is the P-CSCF's own. IPv4 only."
	if s.Rx.Enabled {
		out = append(out, BindingSlot{ID: "pcscf.rx", Component: "P-CSCF", Purpose: "Diameter Rx towards the PCRF", Face: FaceCore,
			Address: core, Port: pc.DiameterPort, Ports: strconv.Itoa(pc.DiameterPort), Proto: "tcp+sctp", Editable: true,
			Inherited: inherited, Inherit: "pcscf", Active: true,
			Note: fmt.Sprintf("The P-CSCF connects to the PCRF (%s) from this address and accepts Diameter on it.", orDash(s.Rx.PeerIP)) + coreNote})
	}
	if s.N5.Enabled {
		slot := BindingSlot{ID: "pcscf.n5", Component: "P-CSCF", Purpose: "N5 towards the PCF (notifications in)", Face: FaceCore,
			Address: core, Port: s.N5.BindPort, Ports: strconv.Itoa(s.N5.BindPort), Proto: "tcp", Active: true,
			Note: fmt.Sprintf("Requests go to the SCP (%s) from this address; the PCF sends its notifications to it.", orDash(s.N5.SCPIP)) + coreNote}
		if s.Rx.Enabled {
			slot.Follows = "pcscf.rx"
		} else {
			slot.Editable, slot.Inherited, slot.Inherit = true, inherited, "pcscf"
		}
		out = append(out, slot)
	}
	out = append(out, BindingSlot{ID: "media", Component: "rtpengine", Purpose: "RTP media from phones", Face: FaceUE,
		Address: s.Media.IP, Ports: portRange(s.Media.PortMin, s.Media.PortMax), Proto: "udp", Editable: true, Active: true,
		Public: s.Media.AdvertisedIP, PublicSupported: true, PublicLabel: "Advertised address (NAT)",
		Note: "Phones send voice here. Set an advertised address only when phones reach this address through NAT."})
	if s.DNS.Mode == "bind" {
		out = append(out, BindingSlot{ID: "dns", Component: "DNS (BIND)", Purpose: "DNS for phones and the core", Face: FaceUE,
			Addresses: append([]string{}, s.DNS.ServeIPs...), Multi: true, Port: 53, Ports: "53", Proto: "udp+tcp", Editable: true, Active: true,
			Note: "Always answers on 127.0.0.1 for this host. Add an address only if your packet core hands it to phones as their DNS server, or queries it itself."})
	}
	if s.PSTN.Enabled {
		p := s.PSTN
		media := p.MediaIP
		out = append(out, BindingSlot{ID: "pstn.media", Component: "PSTN gateway (Asterisk)", Purpose: "Media towards rtpengine (IMS leg)", Face: FaceInternal,
			Address: firstNonEmpty(media, s.Media.IP), Inherited: media == "", Inherit: "media", Ports: portRange(p.RTPMin, p.RTPMax), Proto: "udp",
			Editable: true, Active: true,
			Note: "Advertised to rtpengine in SDP; it must be a real address of this host, never loopback. Blank uses rtpengine's address."})
		for _, c := range p.Carriers {
			id := TrunkSlotID(c.ID)
			allow := firstNonEmpty(c.ExternalIP, c.BindIP)
			out = append(out, BindingSlot{ID: id, Component: "PSTN gateway (Asterisk)", Purpose: "SIP trunk to " + firstNonEmpty(c.Name, c.ID), Face: FaceCarrier,
				Address: c.BindIP, Port: c.BindPort, Ports: strconv.Itoa(c.BindPort), Proto: c.Transport, Editable: true, PortEditable: true,
				Public: c.ExternalIP, PublicSupported: true, PublicLabel: "Public address (NAT)", Active: c.Enabled,
				Note: fmt.Sprintf("The carrier must allow-list %s. Carriers on the same address, port and transport share one listener.", orDash(allow))})
			out = append(out, BindingSlot{ID: id + ":rtp", Component: "PSTN gateway (Asterisk)", Purpose: "RTP to " + firstNonEmpty(c.Name, c.ID), Face: FaceCarrier,
				Address: c.BindIP, Ports: portRange(p.RTPMin, p.RTPMax), Proto: "udp", Follows: id, Active: c.Enabled})
		}
		out = append(out, BindingSlot{ID: "pstn.ims", Component: "PSTN gateway (Asterisk)", Purpose: "SIP from the S-CSCF and I-CSCF (ibcf." + s.Domain + ")", Face: FaceInternal,
			Address: p.IP, Port: p.Port, Ports: strconv.Itoa(p.Port), Proto: "udp+tcp", Active: true})
	}
	out = append(out, smscSlots(s)...)
	out = append(out, mmtelSlots(s)...)
	out = append(out, mmsSlots(s)...)
	out = append(out,
		BindingSlot{ID: "icscf", Component: "I-CSCF", Purpose: "SIP between the CSCFs", Face: FaceInternal,
			Address: s.ICSCF.IP, Port: s.ICSCF.Port, Ports: strconv.Itoa(s.ICSCF.Port), Proto: "udp+tcp", Active: true},
		BindingSlot{ID: "icscf.cx", Component: "I-CSCF", Purpose: "Diameter Cx to the HSS", Face: FaceInternal,
			Address: s.ICSCF.IP, Port: s.ICSCF.DiameterPort, Ports: strconv.Itoa(s.ICSCF.DiameterPort), Proto: "tcp+sctp", Follows: "icscf", Active: true},
		BindingSlot{ID: "scscf", Component: "S-CSCF", Purpose: "SIP between the CSCFs", Face: FaceInternal,
			Address: s.SCSCF.IP, Port: s.SCSCF.Port, Ports: strconv.Itoa(s.SCSCF.Port), Proto: "udp+tcp", Active: true},
		BindingSlot{ID: "scscf.cx", Component: "S-CSCF", Purpose: "Diameter Cx to the HSS", Face: FaceInternal,
			Address: s.SCSCF.IP, Port: s.SCSCF.DiameterPort, Ports: strconv.Itoa(s.SCSCF.DiameterPort), Proto: "tcp+sctp", Follows: "scscf", Active: true},
		BindingSlot{ID: "hss", Component: "HSS (PyHSS)", Purpose: "Diameter Cx from the CSCFs", Face: FaceInternal,
			Address: s.HSS.IP, Port: s.HSS.DiameterPort, Ports: strconv.Itoa(s.HSS.DiameterPort), Proto: "tcp+sctp", Active: true},
	)
	return out
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func firstNonEmpty(v ...string) string {
	for _, x := range v {
		if x != "" {
			return x
		}
	}
	return ""
}

// ErrBindingNotEditable means a change named a slot that can't be moved here.
var ErrBindingNotEditable = errors.New("this address can't be changed here")

// ApplyBindings returns the site with the changes made. It does not
// validate: call CheckBindings and Validate on the result.
func ApplyBindings(s Site, changes []BindingChange) (Site, error) {
	// The site's slices are shared with the caller's copy.
	s.PSTN.Carriers = append([]Carrier(nil), s.PSTN.Carriers...)
	s.DNS.ServeIPs = append([]string(nil), s.DNS.ServeIPs...)
	trim := func(p *string) string { return strings.TrimSpace(*p) }
	carrier := func(id string) *Carrier {
		for i := range s.PSTN.Carriers {
			if TrunkSlotID(s.PSTN.Carriers[i].ID) == id {
				return &s.PSTN.Carriers[i]
			}
		}
		return nil
	}
	for _, ch := range changes {
		unsupported := func(what string) error {
			return fmt.Errorf("%s: %w (%s)", ch.ID, ErrBindingNotEditable, what)
		}
		if ch.Addresses != nil && ch.ID != "dns" {
			return s, unsupported("only DNS takes an address list")
		}
		switch {
		case ch.ID == "pcscf":
			if ch.Public != nil {
				return s, unsupported("the P-CSCF has no NAT address")
			}
			if ch.Address != nil {
				s.PCSCF.IP = trim(ch.Address)
			}
			if ch.Port != nil {
				s.PCSCF.Port = *ch.Port
			}
		case ch.ID == "pcscf.rx" || ch.ID == "pcscf.n5":
			if ch.Port != nil || ch.Public != nil {
				return s, unsupported("only the address can be changed (blank: the P-CSCF's own)")
			}
			if ch.Address != nil {
				s.PCSCF.CoreIP = trim(ch.Address)
			}
		case ch.ID == "media":
			if ch.Port != nil {
				return s, unsupported("the media port range is set in IMS setup")
			}
			if ch.Address != nil {
				s.Media.IP = trim(ch.Address)
			}
			if ch.Public != nil {
				s.Media.AdvertisedIP = trim(ch.Public)
			}
		case ch.ID == "dns":
			if ch.Address != nil || ch.Port != nil || ch.Public != nil {
				return s, unsupported("DNS takes an address list only")
			}
			if ch.Addresses != nil {
				list := []string{}
				seen := map[string]bool{}
				for _, a := range ch.Addresses {
					a = strings.TrimSpace(a)
					if a != "" && !seen[a] {
						seen[a] = true
						list = append(list, a)
					}
				}
				s.DNS.ServeIPs = list
			}
		case ch.ID == "ut":
			if err := applyMMTelBinding(&s, ch); err != nil {
				return s, err
			}
		case ch.ID == "mms":
			if err := applyMMSBinding(&s, ch); err != nil {
				return s, err
			}
		case ch.ID == "pstn.media":
			if ch.Port != nil || ch.Public != nil {
				return s, unsupported("only the address can be changed")
			}
			if ch.Address != nil {
				s.PSTN.MediaIP = trim(ch.Address)
			}
		case strings.HasPrefix(ch.ID, "trunk:") && !strings.HasSuffix(ch.ID, ":rtp"):
			c := carrier(ch.ID)
			if c == nil {
				return s, fmt.Errorf("%s: there is no such carrier", ch.ID)
			}
			if ch.Address != nil {
				c.BindIP = trim(ch.Address)
			}
			if ch.Port != nil {
				c.BindPort = *ch.Port
			}
			if ch.Public != nil {
				c.ExternalIP = trim(ch.Public)
			}
		default:
			return s, unsupported("internal or derived address")
		}
	}
	return s, nil
}

// endpoint is one listening address, port range and transport protocol.
type endpoint struct {
	slot   string
	addr   netip.Addr
	proto  string
	lo, hi int
	// shared endpoints with the same key belong to one listener (carriers
	// sharing a transport, the gateway's single RTP range).
	shared string
}

func parsePorts(p string) [][2]int {
	var out [][2]int
	for _, part := range strings.Split(p, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lo, hi, ok := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			continue
		}
		b := a
		if ok {
			if b, err = strconv.Atoi(hi); err != nil {
				continue
			}
		}
		out = append(out, [2]int{a, b})
	}
	return out
}

func slotEndpoints(sl BindingSlot) []endpoint {
	addrs := []string{sl.Address}
	if sl.Multi {
		addrs = sl.Addresses
	}
	var out []endpoint
	for _, as := range addrs {
		a, err := netip.ParseAddr(as)
		if err != nil {
			continue
		}
		for _, pr := range strings.Split(sl.Proto, "+") {
			switch pr {
			case "tls":
				pr = "tcp"
			case "udp", "tcp", "sctp":
			default:
				continue
			}
			for _, r := range parsePorts(sl.Ports) {
				e := endpoint{slot: sl.ID, addr: a.Unmap(), proto: pr, lo: r[0], hi: r[1]}
				if sl.ID == "pstn.media" {
					e.shared = "asterisk-rtp" // one RTP range for both legs
				}
				if strings.HasPrefix(sl.ID, "trunk:") {
					if strings.HasSuffix(sl.ID, ":rtp") {
						e.shared = "asterisk-rtp"
					} else {
						e.shared = fmt.Sprintf("asterisk-transport %s:%d/%s", a.Unmap(), sl.Port, sl.Proto)
					}
				}
				out = append(out, e)
			}
		}
	}
	return out
}

func sameAddr(a, b netip.Addr) bool {
	if a.IsUnspecified() || b.IsUnspecified() {
		// A wildcard listener takes the port on every address of its
		// family; "::" usually takes IPv4 as well.
		return a.Is4() == b.Is4() || a == netip.IPv6Unspecified() || b == netip.IPv6Unspecified()
	}
	return a == b
}

// CheckBindings reports problems and warnings with the slots against the
// host's addresses. Problems: an address that isn't on this host, a
// loopback address where something outside the host must reach it, and
// two listeners on the same address, port and protocol. Warnings: a
// service on the management interface or on an interface that is down.
func CheckBindings(slots []BindingSlot, hosts []BindingHost) []BindingIssue {
	out := []BindingIssue{}
	bad := func(slot, f string, a ...any) {
		out = append(out, BindingIssue{Slot: slot, Severity: "error", Message: fmt.Sprintf(f, a...)})
	}
	warn := func(slot, f string, a ...any) {
		out = append(out, BindingIssue{Slot: slot, Severity: "warning", Message: fmt.Sprintf(f, a...)})
	}
	host := map[netip.Addr]BindingHost{}
	for _, h := range hosts {
		if a, err := netip.ParseAddr(h.Address); err == nil {
			host[a.Unmap()] = h
		}
	}
	who := map[string]string{FaceUE: "phones", FaceCore: "the packet core", FaceCarrier: "carriers", FaceOAM: "administrators", FaceInternal: "the other components"}
	mgmtWarned := map[string]bool{}
	for _, sl := range slots {
		if sl.Follows != "" || sl.Face == FaceOAM {
			continue // checked with the slot it follows; OAM is set at install
		}
		addrs := []string{sl.Address}
		if sl.Multi {
			addrs = sl.Addresses
		}
		label := sl.Component + " (" + sl.Purpose + ")"
		if len(addrs) == 1 && addrs[0] == "" {
			if sl.Editable && sl.Inherit == "" {
				bad(sl.ID, "%s needs an address", label)
			}
			continue
		}
		for _, as := range addrs {
			a, err := netip.ParseAddr(as)
			if err != nil {
				bad(sl.ID, "%s: %q is not an IP address", label, as)
				continue
			}
			a = a.Unmap()
			switch {
			case a.IsUnspecified():
				bad(sl.ID, "%s: %s would listen on every address; choose one", label, a)
				continue
			case a.IsLoopback():
				if sl.Face != FaceInternal || sl.ID == "pstn.media" {
					bad(sl.ID, "%s: %s is a loopback address that %s can't reach; choose an address of this host's interfaces", label, a, who[sl.Face])
				}
				continue
			}
			h, ok := host[a]
			if !ok {
				bad(sl.ID, "%s: %s is not an address of this host", label, a)
				continue
			}
			if !h.Up {
				warn(sl.ID, "%s: %s is on %s, which is down", label, a, h.Interface)
			}
			// An inherited address is warned about with the slot it comes from.
			if h.Management && sl.Face != FaceInternal && !sl.Inherited && !mgmtWarned[sl.ID] {
				mgmtWarned[sl.ID] = true
				warn(sl.ID, "%s shares the management interface %s; a dedicated interface or VLAN keeps phone and carrier traffic apart from administration", label, h.Interface)
			}
		}
		if sl.Public != "" {
			p, err := netip.ParseAddr(sl.Public)
			switch {
			case err != nil:
				bad(sl.ID, "%s: the public address %q is not an IP address", label, sl.Public)
			case p.IsLoopback() || p.IsUnspecified():
				bad(sl.ID, "%s: the public address %s is not usable", label, p)
			case p.Unmap().String() == sl.Address:
				warn(sl.ID, "%s: the public address is the same as the address; leave it blank", label)
			}
		}
	}
	// Clashes.
	var eps []endpoint
	for _, sl := range slots {
		eps = append(eps, slotEndpoints(sl)...)
	}
	byID := map[string]BindingSlot{}
	for _, sl := range slots {
		byID[sl.ID] = sl
	}
	reported := map[string]bool{}
	for i := 0; i < len(eps); i++ {
		for j := i + 1; j < len(eps); j++ {
			a, b := eps[i], eps[j]
			if a.slot == b.slot || a.proto != b.proto || !sameAddr(a.addr, b.addr) || a.hi < b.lo || b.hi < a.lo {
				continue
			}
			if a.shared != "" && a.shared == b.shared {
				continue
			}
			k := a.slot + "|" + b.slot
			if reported[k] {
				continue
			}
			reported[k] = true
			port := strconv.Itoa(max(a.lo, b.lo))
			if a.lo != a.hi || b.lo != b.hi {
				port = portRange(max(a.lo, b.lo), min(a.hi, b.hi))
			}
			sa, sb := byID[a.slot], byID[b.slot]
			bad(a.slot, "%s (%s) and %s (%s) both use %s port %s/%s", sa.Component, sa.Purpose, sb.Component, sb.Purpose,
				addrText(a.addr, b.addr), port, a.proto)
		}
	}
	return out
}

func addrText(a, b netip.Addr) string {
	if a.IsUnspecified() {
		return b.String()
	}
	return a.String()
}

// BindingDiff is a slot whose address, port or public address changes.
type BindingDiff struct {
	Slot    string `json:"slot"`
	Purpose string `json:"purpose"`
	Face    string `json:"face"`
	From    string `json:"from"`
	To      string `json:"to"`
}

func slotText(sl BindingSlot) string {
	addr := sl.Address
	if sl.Multi {
		addr = strings.Join(sl.Addresses, ", ")
		if addr == "" {
			addr = "127.0.0.1 only"
		}
	}
	if addr == "" {
		addr = "—"
	}
	if sl.Port > 0 && !sl.Multi {
		addr += ":" + strconv.Itoa(sl.Port)
	}
	if sl.Public != "" {
		addr += " (public " + sl.Public + ")"
	}
	return addr
}

// DiffBindings lists the slots that differ between two sites; slots that
// only exist in one of them are listed as added or removed.
func DiffBindings(before, after Site) []BindingDiff {
	b := map[string]BindingSlot{}
	for _, sl := range Bindings(before) {
		b[sl.ID] = sl
	}
	out := []BindingDiff{}
	seen := map[string]bool{}
	for _, sl := range Bindings(after) {
		seen[sl.ID] = true
		if sl.Follows != "" {
			continue
		}
		old, ok := b[sl.ID]
		from := "—"
		if ok {
			from = slotText(old)
		}
		if to := slotText(sl); to != from {
			out = append(out, BindingDiff{Slot: sl.ID, Purpose: sl.Component + ": " + sl.Purpose, Face: sl.Face, From: from, To: to})
		}
	}
	for _, sl := range Bindings(before) {
		if !seen[sl.ID] && sl.Follows == "" {
			out = append(out, BindingDiff{Slot: sl.ID, Purpose: sl.Component + ": " + sl.Purpose, Face: sl.Face, From: slotText(sl), To: "—"})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return faceOrder(out[i].Face) < faceOrder(out[j].Face) })
	return out
}

func faceOrder(f string) int {
	switch f {
	case FaceUE:
		return 0
	case FaceCore:
		return 1
	case FaceCarrier:
		return 2
	case FaceOAM:
		return 3
	}
	return 4
}

// FirewallBindings lists what the deployed site listens on, for the host
// firewall's generated rules (ADR-0016): every slot that something outside
// the host reaches opens its address, ports and protocols to its source
// set; the rest is marked local.
func FirewallBindings(site Site) []network.Binding {
	site.Normalize()
	var out []network.Binding
	add := func(b network.Binding) {
		if b.Address != "" {
			out = append(out, b)
		}
	}
	ports := func(base, n int) string {
		if n <= 1 {
			return fmt.Sprint(base)
		}
		return fmt.Sprintf("%d-%d", base, base+n-1)
	}
	pc := site.PCSCF
	add(network.Binding{Address: pc.IP, UsedBy: "The P-CSCF", Proto: "tcp+udp", Ports: fmt.Sprint(pc.Port), From: network.FromUE})
	if pc.IPsec {
		add(network.Binding{Address: pc.IP, UsedBy: "The P-CSCF (IPsec ports)", Proto: "tcp+udp",
			Ports: ports(pc.IPsecClientPort, pc.IPsecMaxConn) + "," + ports(pc.IPsecServerPort, pc.IPsecMaxConn), From: network.FromUE})
		add(network.Binding{Address: pc.IP, UsedBy: "The P-CSCF (IPsec ESP)", Proto: "esp", From: network.FromUE})
	}
	if site.Rx.Enabled {
		add(network.Binding{Address: pc.CoreAddr(), UsedBy: "The P-CSCF (Rx Diameter)", Proto: "tcp+sctp", Ports: fmt.Sprint(pc.DiameterPort), From: network.FromCore})
	}
	if site.N5.Enabled {
		add(network.Binding{Address: pc.CoreAddr(), UsedBy: "The P-CSCF (N5 notifications)", Proto: "tcp", Ports: fmt.Sprint(site.N5.BindPort), From: network.FromCore})
	}
	add(network.Binding{Address: site.Media.IP, UsedBy: "rtpengine (media)", Proto: "udp", Ports: fmt.Sprintf("%d-%d", site.Media.PortMin, site.Media.PortMax), From: network.FromUE})
	add(network.Binding{Address: site.ICSCF.IP, UsedBy: "The I-CSCF", Proto: "tcp+udp", Ports: fmt.Sprint(site.ICSCF.Port), From: network.FromLocal})
	add(network.Binding{Address: site.SCSCF.IP, UsedBy: "The S-CSCF", Proto: "tcp+udp", Ports: fmt.Sprint(site.SCSCF.Port), From: network.FromLocal})
	add(network.Binding{Address: site.HSS.IP, UsedBy: "The HSS", Proto: "tcp+sctp", Ports: fmt.Sprint(site.HSS.DiameterPort), From: network.FromLocal})
	if site.DNS.Mode == "bind" {
		for _, ip := range site.DNS.ServeIPs {
			add(network.Binding{Address: ip, UsedBy: "The DNS server", Proto: "tcp+udp", Ports: "53", From: network.FromAny})
		}
	}
	if site.PSTN.Enabled {
		p := site.PSTN
		// SIP trunks: signalling only from the carriers; media from
		// anywhere (carriers' media servers aren't listed), guarded by
		// Asterisk's strict RTP.
		for _, c := range p.Carriers {
			if !c.Enabled {
				continue
			}
			proto := "udp"
			if c.Transport != "udp" {
				proto = "tcp"
			}
			add(network.Binding{Address: c.BindIP, UsedBy: "PSTN trunk to " + c.Name, Proto: proto, Ports: fmt.Sprint(c.BindPort), From: network.FromCarriers})
			add(network.Binding{Address: c.BindIP, UsedBy: "PSTN gateway media (trunks)", Proto: "udp", Ports: fmt.Sprintf("%d-%d", p.RTPMin, p.RTPMax), From: network.FromAny})
		}
		add(network.Binding{Address: p.IP, UsedBy: "The PSTN gateway (IMS side)", Proto: "tcp+udp", Ports: fmt.Sprint(p.Port), From: network.FromLocal})
		// rtpengine and the gateway exchange the IMS leg's media on this
		// host; it never needs a rule (loopback traffic is accepted).
		add(network.Binding{Address: firstNonEmpty(p.MediaIP, site.Media.IP), UsedBy: "PSTN gateway media (IMS side)", Proto: "udp",
			Ports: fmt.Sprintf("%d-%d", p.RTPMin, p.RTPMax), From: network.FromLocal})
	}
	if c := site.SMSC; c.Builtin() {
		// All on loopback, reached from this host only: ISC from the
		// S-CSCF, the API and SMPP server for EasyIMS and Prometheus.
		add(network.Binding{Address: c.IP, UsedBy: "The SMSC (ISC)", Proto: c.Transport, Ports: fmt.Sprint(c.Port), From: network.FromLocal})
		add(network.Binding{Address: c.IP, UsedBy: "The SMSC (Diameter, no peers)", Proto: "tcp", Ports: fmt.Sprint(c.DiameterPort), From: network.FromLocal})
		add(network.Binding{Address: SMSCAPIAddr, UsedBy: "The SMSC (API and metrics)", Proto: "tcp", Ports: fmt.Sprint(c.APIPort), From: network.FromLocal})
		add(network.Binding{Address: SMSCAPIAddr, UsedBy: "The SMSC (SMPP)", Proto: "tcp", Ports: fmt.Sprint(c.SMPPPort), From: network.FromLocal})
	}
	for _, b := range mmtelFirewall(site) {
		add(b)
	}
	for _, b := range mmsFirewall(site) {
		add(b)
	}
	return out
}

// FirewallPeers are the packet-core and carrier addresses the firewall's
// "core" and "carriers" sets hold. Carrier host names are resolved.
func FirewallPeers(ctx context.Context, site Site) (core, carriers []string) {
	site.Normalize()
	if site.Rx.Enabled && site.Rx.PeerIP != "" {
		core = append(core, site.Rx.PeerIP)
	}
	if site.N5.Enabled {
		for _, a := range []string{site.N5.SCPIP, site.N5.PCFIP} {
			if a != "" {
				core = append(core, a)
			}
		}
	}
	if site.PSTN.Enabled {
		for _, c := range site.PSTN.Carriers {
			if c.Enabled {
				carriers = append(carriers, CarrierSources(ctx, c)...)
			}
		}
	}
	return core, carriers
}
