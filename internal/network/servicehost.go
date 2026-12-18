package network

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Host side of an L3 addressing plan (ADR-0044, decision 5). The IMS setup
// wizard assigns each service a /32; PlanServiceHost derives the network
// model that makes those /32s real: one dummy interface that holds them
// and, where OSPF or BGP is configured, one announcement per /32. It only
// edits a copy of the model. Nothing is applied: the result goes through
// the same review, validation, apply and confirm-or-rollback as any change
// made on the Network page (ADR-0010).

// ServiceDummyName is the dummy interface that holds the service /32s. It
// is the name the Network page suggests for a new dummy.
const ServiceDummyName = "ims0"

// ServiceAddr is one service address of the plan.
type ServiceAddr struct {
	Address string `json:"address" doc:"IPv4 address, no prefix length"`
	Label   string `json:"label,omitempty" required:"false" doc:"The service, for the announcement's description"`
}

// HostAddress is one /32 of the plan and where it stands.
type HostAddress struct {
	Address   string `json:"address" doc:"CIDR, always a /32"`
	Interface string `json:"interface"`
	New       bool   `json:"new" doc:"Created by this change; false: already in the network model"`
}

// HostAnnounce is one announcement of the plan.
type HostAnnounce struct {
	Prefix string   `json:"prefix"`
	Via    []string `json:"via" doc:"The protocols that announce it"`
	New    bool     `json:"new" doc:"The announcement is created by this change; false: it already existed and is left as it is"`
}

// HostPlan is what the plan changes on the host.
type HostPlan struct {
	Model        Model          `json:"model" doc:"The network model with the plan applied: stage it on the Network page (review and apply)"`
	Interface    string         `json:"interface" doc:"The dummy interface that holds the /32s"`
	NewInterface bool           `json:"new_interface"`
	Addresses    []HostAddress  `json:"addresses"`
	Announce     []HostAnnounce `json:"announce"`
	Routing      string         `json:"routing" enum:"none,ospf,bgp,ospf+bgp" doc:"Which dynamic routing the model has"`
	NoRouting    bool           `json:"no_routing" doc:"Nothing can announce the /32s (no OSPF, no BGP with an IPv4 neighbor): the upstream router needs static routes to them"`
	Notes        []string       `json:"notes"`
	Problems     []string       `json:"problems" doc:"What the network model's own validation says about the result; a plan with problems can't be applied"`
	Changed      bool           `json:"changed" doc:"false: the model already has everything (nothing to stage)"`
}

// CloneModel is a deep copy of m.
func CloneModel(m Model) Model { return cloneModel(m) }

func cloneModel(m Model) Model {
	b, _ := json.Marshal(m)
	var out Model
	_ = json.Unmarshal(b, &out)
	out.Normalize()
	return out
}

// announceVia picks the protocols a new /32's announcement uses. The
// model's existing service-address announcements set the practice: a new
// one uses the protocols they use, of those the model can still announce
// over. With none yet: OSPF when it is set up (an interior protocol is
// what carries host routes; the BGP session is often only the one that
// learns the UE pools from the core), else BGP when it has an IPv4
// neighbor. Existing announcements are never changed. fromPractice is
// false when the choice was not taken from existing announcements.
func announceVia(m Model) (via []string, fromPractice bool) {
	r := m.Routing
	if r == nil {
		return nil, false
	}
	can := map[string]bool{ProtoOSPF: r.OSPF != nil, ProtoBGP: r.BGP != nil && m.bgpFamily(true)}
	for _, ad := range r.Advertise {
		if ad.Kind != AdvServiceAddress {
			continue
		}
		for _, p := range ad.Via {
			if can[p] && !slices.Contains(via, p) {
				via = append(via, p)
			}
		}
	}
	if len(via) > 0 {
		slices.Sort(via) // Normalize keeps announcements sorted
		return via, true
	}
	switch {
	case can[ProtoOSPF]:
		return []string{ProtoOSPF}, false
	case can[ProtoBGP]:
		return []string{ProtoBGP}, false
	}
	return nil, false
}

// PlanServiceHost derives the host changes for the plan's /32s. Addresses
// already on an interface of the model, and announcements already there
// (whatever their protocols), are left alone, so running it twice changes
// nothing the second time.
// outside lists plan addresses that are on the host but not in the model
// (an interface EasyIMS does not manage): they are not added, to never put
// one address on two links.
//
// One shared dummy holds every /32 (the existing "ims0" when the model has
// it): the model gives each dummy its own addresses, a service moving to
// another address needs no new interface, and the Network page's lanes
// view already shows them as one group.
func PlanServiceHost(m Model, addrs []ServiceAddr, outside map[string]bool) HostPlan {
	m = cloneModel(m)
	plan := HostPlan{Addresses: []HostAddress{}, Announce: []HostAnnounce{}, Notes: []string{}, Problems: []string{}, Routing: "none"}

	// The interface: the model's dummy of that name, or a new one. A name
	// taken by another kind of link gets the next free number.
	name := ServiceDummyName
	for n := 1; ; n++ {
		f := m.Find(name)
		if f == nil || f.Kind == KindDummy {
			break
		}
		name = fmt.Sprintf("ims%d", n)
	}
	plan.Interface = name
	holder := func(a netip.Addr) string {
		for _, f := range m.Interfaces {
			if hasAddr(f.Addresses, a) {
				return f.Name
			}
		}
		return ""
	}

	seen := map[netip.Addr]bool{}
	label := map[netip.Addr]string{}
	var wanted []netip.Addr
	for _, sa := range addrs {
		a, err := netip.ParseAddr(strings.TrimSpace(sa.Address))
		if err != nil || !a.Is4() {
			plan.Problems = append(plan.Problems, fmt.Sprintf("%q is not an IPv4 address", sa.Address))
			continue
		}
		if seen[a] {
			if sa.Label != "" && !strings.Contains(label[a], sa.Label) {
				label[a] += ", " + sa.Label
			}
			continue
		}
		seen[a] = true
		label[a] = sa.Label
		wanted = append(wanted, a)
	}
	slices.SortFunc(wanted, func(x, y netip.Addr) int { return x.Compare(y) })

	var hold []netip.Addr // /32s that end up on a dummy (new or existing)
	for _, a := range wanted {
		cidr := netip.PrefixFrom(a, 32).String()
		if on := holder(a); on != "" {
			if f := m.Find(on); f != nil && f.Kind == KindDummy {
				hold = append(hold, a)
			} else {
				plan.Notes = append(plan.Notes, fmt.Sprintf("%s is already an address of %s in the network model, so it is left there and not announced from here.", a, on))
			}
			plan.Addresses = append(plan.Addresses, HostAddress{Address: cidr, Interface: on})
			continue
		}
		if outside[a.String()] {
			plan.Notes = append(plan.Notes, fmt.Sprintf("%s is already on this host, on an interface EasyIMS does not manage, so it is not added. Remove it there or move it into the network model first.", a))
			continue
		}
		f := m.Find(name)
		if f == nil {
			m.Interfaces = append(m.Interfaces, Interface{Name: name, Kind: KindDummy, Description: "IMS service addresses (/32)", Enabled: true, Addresses: []string{}})
			plan.NewInterface = true
			f = m.Find(name)
		}
		f.Addresses = append(f.Addresses, cidr)
		plan.Addresses = append(plan.Addresses, HostAddress{Address: cidr, Interface: name, New: true})
		hold = append(hold, a)
		plan.Changed = true
	}

	// Announcements, over the protocols announceVia picks.
	via, fromPractice := announceVia(m)
	if r := m.Routing; r != nil {
		switch {
		case r.OSPF != nil && r.BGP != nil:
			plan.Routing = "ospf+bgp"
		case r.OSPF != nil:
			plan.Routing = "ospf"
		case r.BGP != nil:
			plan.Routing = "bgp"
		}
		if r.BGP != nil && !m.bgpFamily(true) {
			plan.Notes = append(plan.Notes, "BGP is on but has no IPv4 neighbor, so the /32s are not announced over BGP.")
		}
		for _, a := range hold {
			if len(via) == 0 {
				break
			}
			prefix := netip.PrefixFrom(a, 32).String()
			i := slices.IndexFunc(r.Advertise, func(x Advertised) bool { return x.Prefix == prefix })
			if i < 0 {
				r.Advertise = append(r.Advertise, Advertised{Prefix: prefix, Kind: AdvServiceAddress, Interface: holder(a), Via: slices.Clone(via),
					Description: strings.TrimSpace("IMS " + label[a])})
				plan.Announce = append(plan.Announce, HostAnnounce{Prefix: prefix, Via: slices.Clone(via), New: true})
				plan.Changed = true
				continue
			}
			plan.Announce = append(plan.Announce, HostAnnounce{Prefix: prefix, Via: slices.Clone(r.Advertise[i].Via)})
		}
		if !fromPractice && r.OSPF != nil && r.BGP != nil && m.bgpFamily(true) && slices.ContainsFunc(plan.Announce, func(a HostAnnounce) bool { return a.New }) {
			plan.Notes = append(plan.Notes, "The new /32s are announced over OSPF only. If the BGP peer needs them too, add BGP to their announcements on the Network page's Routing tab.")
		}
	}
	if len(via) == 0 {
		plan.NoRouting = true
		plan.Notes = append(plan.Notes, "Nothing announces these /32s (no dynamic routing is configured). Add static routes to them on the upstream router, or set up OSPF or BGP on the Network page's Routing tab.")
	}

	m.Normalize()
	if plan.Changed {
		plan.Problems = append(plan.Problems, m.Validate()...)
	}
	plan.Model = m
	return plan
}
