package ims

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// Addressing plans (the IMS setup wizard's Addressing card): from one
// subnet, give every service that phones, the packet core or carriers must
// reach its own address. Two layouts:
//
//   - L3: every service is a /32 on a dummy interface and the routing
//     daemon (OSPF, BGP) announces it. The operator names one subnet and
//     each service gets the next free address of it.
//   - L2: the services share an existing interface's subnet. The plan
//     suggests free addresses of that subnet.
//
// The plan only edits the Site it is given; it never touches the host.
// Whoever applies it still has to put the addresses on an interface.

// Addressing modes.
const (
	AddrL3 = "l3"
	AddrL2 = "l2"
)

// AddrPlanInput is what the plan needs to know.
type AddrPlanInput struct {
	Site Site
	Mode string
	// Subnet is the pool: for L3 the subnet the operator reserved for the
	// service /32s, for L2 the interface's subnet.
	Subnet netip.Prefix
	// Gateway is the subnet's router (L2), never handed out.
	Gateway netip.Addr
	// Start is where handing out begins, required in both modes. It is never
	// the subnet's first host (.1, the router's usual address), the network
	// or broadcast address, or the gateway. Services that already have an
	// address in the subnet keep it, wherever it is.
	Start netip.Addr
	Hosts []BindingHost
	// Used are addresses seen answering on the network (a probe), never
	// handed out.
	Used []netip.Addr
	// UEPools are the declared UE address pools; the subnet must not touch
	// them and no address may fall in one.
	UEPools []netip.Prefix
	// Assign fills the services that have no address in the subnet. False
	// only checks what the site has.
	Assign bool
}

// AddrAssignment is one service's address in the plan.
type AddrAssignment struct {
	Slot      string `json:"slot"`
	Component string `json:"component"`
	Purpose   string `json:"purpose"`
	Face      string `json:"face"`
	Address   string `json:"address"`
	Prefix    int    `json:"prefix" doc:"32 in L3; the subnet's length in L2"`
	// Kept is true when the service already had that address in the subnet.
	Kept bool `json:"kept"`
	// OnHost is true when the address is already configured on this host.
	OnHost bool `json:"on_host"`
}

// AddrPlan is the result.
type AddrPlan struct {
	Mode        string           `json:"mode" enum:"l3,l2"`
	Subnet      string           `json:"subnet"`
	Start       string           `json:"start" doc:"Where handing out began (the operator's choice)"`
	Uses        int              `json:"uses" doc:"How many addresses the plan consumes, including the ones services already had in the subnet"`
	First       string           `json:"first,omitempty" required:"false" doc:"Lowest address the plan consumes"`
	Last        string           `json:"last,omitempty" required:"false" doc:"Highest address the plan consumes"`
	Assignments []AddrAssignment `json:"assignments"`
	// Configure are the addresses (CIDR) still to put on an interface.
	Configure []string `json:"configure"`
	// Free are the next free addresses of the subnet, for editing by hand.
	Free   []string       `json:"free"`
	Issues []BindingIssue `json:"issues"`
	Site   Site           `json:"site" doc:"The site with the plan applied (unchanged when assign is false)"`
}

// ErrAddrPlan is a plan that can't be made at all (bad input, pool full).
var ErrAddrPlan = errors.New("addressing plan")

// routableSlots are the slots with an address phones, the core or carriers
// reach, and that the plan places: editable, on, and not host-only. DNS
// takes an address list and is placed by hand.
func routableSlots(s Site) []BindingSlot {
	var out []BindingSlot
	for _, sl := range Bindings(s) {
		if sl.Editable && sl.Active && (sl.Face != FaceInternal || sl.ID == "pstn.media") && sl.Face != FaceOAM && sl.ID != "dns" {
			out = append(out, sl)
		}
	}
	return out
}

// planOrder puts the slots in the order they take addresses: the P-CSCF
// first, so the same site always gets the same plan.
func planOrder(slots []BindingSlot) []BindingSlot {
	rank := func(id string) int {
		switch id {
		case "pcscf":
			return 0
		case "media":
			return 1
		case "pcscf.rx":
			return 2
		case "pcscf.n5":
			return 3
		case "ut":
			return 4
		case "mms":
			return 5
		case "pstn.media":
			return 6
		}
		return 7 // trunks, in site order
	}
	out := make([]BindingSlot, 0, len(slots))
	for r := 0; r <= 7; r++ {
		for _, sl := range slots {
			if rank(sl.ID) == r {
				out = append(out, sl)
			}
		}
	}
	return out
}

// siteForeign are the addresses of other machines the site names (packet
// core peers, the OCS): they may sit in the subnet and must not be reused.
func siteForeign(s Site) []netip.Addr {
	var out []netip.Addr
	for _, v := range []string{s.Rx.PeerIP, s.N5.SCPIP, s.N5.PCFIP, s.OCS.IP, s.SCSCF.ASIP} {
		if a, err := netip.ParseAddr(strings.TrimSpace(v)); err == nil {
			out = append(out, a.Unmap())
		}
	}
	return out
}

func lastAddr(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().As4()
	n := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	n |= (uint32(1) << (32 - p.Bits())) - 1
	return netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)})
}

// usableIn says a is in p and, for subnets of /30 or larger, neither its
// network nor its broadcast address.
func usableIn(p netip.Prefix, a netip.Addr) bool {
	if !p.Contains(a) {
		return false
	}
	if p.Bits() >= 31 {
		return true
	}
	p = p.Masked()
	return a != p.Addr() && a != lastAddr(p)
}

// StartProblem says why start can't be the first address handed out of sub,
// or "" when it can. gateway may be the zero Addr.
func StartProblem(sub netip.Prefix, start, gateway netip.Addr) string {
	if !start.IsValid() {
		return "Enter the address to start from, such as 10.100.0.30: a plan never starts at the first address of the subnet"
	}
	start = start.Unmap()
	sub = sub.Masked()
	switch {
	case !start.Is4():
		return "The start address must be IPv4"
	case !sub.Contains(start):
		return fmt.Sprintf("The start address %s is outside %s", start, sub)
	case sub.Bits() < 31 && start == sub.Addr():
		return fmt.Sprintf("The start address %s is the network address of %s", start, sub)
	case sub.Bits() < 31 && start == lastAddr(sub):
		return fmt.Sprintf("The start address %s is the broadcast address of %s", start, sub)
	case sub.Bits() < 31 && start == sub.Addr().Next():
		return fmt.Sprintf("The start address %s is the first address (.1) of %s, which is normally the router's: choose a later address", start, sub)
	case gateway.IsValid() && start == gateway.Unmap():
		return fmt.Sprintf("The start address %s is the gateway", start)
	}
	return ""
}

// PlanAddresses checks the site's service addresses against the subnet
// and, when asked, gives the services without one the next free address.
func PlanAddresses(in AddrPlanInput) (AddrPlan, error) {
	if in.Mode != AddrL3 && in.Mode != AddrL2 {
		return AddrPlan{}, fmt.Errorf("%w: mode must be l3 or l2", ErrAddrPlan)
	}
	if !in.Subnet.IsValid() || !in.Subnet.Addr().Is4() {
		return AddrPlan{}, fmt.Errorf("%w: the subnet must be an IPv4 prefix such as 10.100.0.0/24", ErrAddrPlan)
	}
	if in.Subnet.Bits() < 16 {
		return AddrPlan{}, fmt.Errorf("%w: a subnet larger than a /16 is almost certainly a mistake", ErrAddrPlan)
	}
	sub := in.Subnet.Masked()
	if msg := StartProblem(sub, in.Start, in.Gateway); msg != "" {
		return AddrPlan{}, fmt.Errorf("%w: %s", ErrAddrPlan, msg)
	}
	plan := AddrPlan{Mode: in.Mode, Subnet: sub.String(), Start: in.Start.Unmap().String(), Assignments: []AddrAssignment{}, Configure: []string{}, Free: []string{}, Issues: []BindingIssue{}}
	bad := func(slot, f string, a ...any) {
		plan.Issues = append(plan.Issues, BindingIssue{Slot: slot, Severity: "error", Message: fmt.Sprintf(f, a...)})
	}
	warn := func(slot, f string, a ...any) {
		plan.Issues = append(plan.Issues, BindingIssue{Slot: slot, Severity: "warning", Message: fmt.Sprintf(f, a...)})
	}

	// The subnet against what is already there.
	for _, p := range in.UEPools {
		if p.Overlaps(sub) {
			bad("", "The subnet %s overlaps the UE pool %s: service addresses and phone addresses must be different networks", sub, p)
		}
	}
	hostAddr := map[netip.Addr]BindingHost{}
	for _, h := range in.Hosts {
		a, err := netip.ParseAddr(h.Address)
		if err != nil {
			continue
		}
		a = a.Unmap()
		hostAddr[a] = h
		if in.Mode == AddrL3 && a.Is4() && h.Kind != "dummy" && h.Prefix < 32 {
			if hp := netip.PrefixFrom(a, h.Prefix).Masked(); hp.Overlaps(sub) {
				bad("", "The subnet %s overlaps %s, the subnet of %s on %s: a routed /32 inside a directly connected network is never routed", sub, hp, h.Address, h.Interface)
			}
		}
	}
	if len(plan.Issues) > 0 {
		// A subnet that can't be used hands out nothing.
		plan.Site = in.Site
		return plan, nil
	}
	if in.Mode == AddrL2 && in.Gateway.IsValid() && !sub.Contains(in.Gateway) {
		warn("", "The gateway %s is not in %s", in.Gateway, sub)
	}

	taken := map[netip.Addr]string{} // address -> why it can't be handed out
	for a, h := range hostAddr {
		taken[a] = "an address of " + h.Interface
	}
	for _, a := range siteForeign(in.Site) {
		taken[a] = "the address of another machine in the site"
	}
	if in.Gateway.IsValid() {
		taken[in.Gateway.Unmap()] = "the gateway"
	}
	for _, a := range in.Used {
		taken[a.Unmap()] = "seen answering on the network"
	}

	s := in.Site
	s.Normalize()
	slots := planOrder(routableSlots(s))
	// Pass 1: what the services already have in the subnet stays.
	owner := map[netip.Addr]string{}
	keep := map[string]netip.Addr{}
	for _, sl := range slots {
		if sl.Inherited {
			continue
		}
		a, err := netip.ParseAddr(sl.Address)
		if err != nil {
			continue
		}
		a = a.Unmap()
		if !usableIn(sub, a) || (in.Mode == AddrL3 && owner[a] != "") {
			continue
		}
		if why, no := taken[a]; no {
			if _, mine := hostAddr[a]; !mine {
				warn(sl.ID, "%s (%s): %s is %s", sl.Component, sl.Purpose, a, why)
			}
		}
		keep[sl.ID] = a
		owner[a] = sl.ID
	}
	// Pass 2: the others take the next free address.
	start := func() netip.Addr { return in.Start.Unmap() }
	next := start()
	free := func() (netip.Addr, bool) {
		for n := 0; n < 1<<16 && sub.Contains(next); n++ {
			a := next
			next = next.Next()
			if !usableIn(sub, a) || taken[a] != "" || owner[a] != "" {
				continue
			}
			inPool := false
			for _, p := range in.UEPools {
				inPool = inPool || p.Contains(a)
			}
			if !inPool {
				return a, true
			}
		}
		return netip.Addr{}, false
	}
	var changes []BindingChange
	prefix := 32
	if in.Mode == AddrL2 {
		prefix = sub.Bits()
	}
	for _, sl := range slots {
		a, kept := keep[sl.ID]
		if !kept {
			if !in.Assign {
				continue
			}
			var ok bool
			if a, ok = free(); !ok {
				return AddrPlan{}, fmt.Errorf("%w: %s has no free address left for %s (%s)", ErrAddrPlan, sub, sl.Component, sl.Purpose)
			}
			owner[a] = sl.ID
			v := a.String()
			changes = append(changes, BindingChange{ID: sl.ID, Address: &v})
		}
		_, on := hostAddr[a]
		plan.Uses++
		if plan.First == "" || a.Less(netip.MustParseAddr(plan.First)) {
			plan.First = a.String()
		}
		if plan.Last == "" || netip.MustParseAddr(plan.Last).Less(a) {
			plan.Last = a.String()
		}
		plan.Assignments = append(plan.Assignments, AddrAssignment{Slot: sl.ID, Component: sl.Component, Purpose: sl.Purpose, Face: sl.Face,
			Address: a.String(), Prefix: prefix, Kept: kept, OnHost: on})
		if !on {
			plan.Configure = append(plan.Configure, fmt.Sprintf("%s/%d", a, prefix))
		}
	}
	// A few free addresses to pick from by hand.
	next = start()
	for len(plan.Free) < 24 {
		a, ok := free()
		if !ok {
			break
		}
		plan.Free = append(plan.Free, a.String())
	}

	site, err := ApplyBindings(s, changes)
	if err != nil {
		return AddrPlan{}, err
	}
	plan.Site = site

	// Validation of the site as it now stands.
	seen := map[netip.Addr]BindingSlot{}
	for _, sl := range planOrder(routableSlots(site)) {
		if sl.Inherited {
			continue
		}
		label := sl.Component + " (" + sl.Purpose + ")"
		a, err := netip.ParseAddr(sl.Address)
		if err != nil {
			continue // CheckBindings reports blanks and typos
		}
		a = a.Unmap()
		switch {
		case !sub.Contains(a):
			bad(sl.ID, "%s: %s is outside %s", label, a, sub)
		case !usableIn(sub, a):
			bad(sl.ID, "%s: %s is the subnet's network or broadcast address", label, a)
		case in.Gateway.IsValid() && a == in.Gateway.Unmap():
			bad(sl.ID, "%s: %s is the gateway", label, a)
		}
		for _, p := range in.UEPools {
			if p.Contains(a) {
				bad(sl.ID, "%s: %s is inside the UE pool %s", label, a, p)
			}
		}
		if o, dup := seen[a]; dup && in.Mode == AddrL3 {
			warn(sl.ID, "%s uses %s, the address of %s (%s): in a routed layout each service has its own /32", label, a, o.Component, o.Purpose)
		}
		seen[a] = sl
	}
	return plan, nil
}
