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
	Via    []string `json:"via" doc:"All protocols that announce it after the change"`
	New    bool     `json:"new" doc:"The announcement is created by this change"`
	Added  []string `json:"added" doc:"Protocols this change adds to an announcement that already existed"`
}

// HostPlan is what the plan changes on the host.
type HostPlan struct {
	Model        Model          `json:"model" doc:"The network model with the plan applied: stage it on the Network page (review and apply)"`
	Interface    string         `json:"interface" doc:"The dummy interface that holds the /32s"`
	NewInterface bool           `json:"new_interface"`
	Addresses    []HostAddress  `json:"addresses"`
	Announce     []HostAnnounce `json:"announce"`
	Routing      string         `json:"routing" enum:"none,ospf,bgp,ospf+bgp" doc:"Which dynamic routing the model has (the plan uses all of it)"`
	NoRouting    bool           `json:"no_routing" doc:"Nothing can announce the /32s (no OSPF, no BGP with an IPv4 neighbor): the upstream router needs static routes to them"`
	Notes        []string       `json:"notes"`
	Problems     []string       `json:"problems" doc:"What the network model's own validation says about the result; a plan with problems can't be applied"`
	Changed      bool           `json:"changed" doc:"false: the model already has everything (nothing to stage)"`
}

func cloneModel(m Model) Model {
	b, _ := json.Marshal(m)
	var out Model
	_ = json.Unmarshal(b, &out)
	out.Normalize()
	return out
}

// announceVia are the protocols the model can announce a /32 over.
func announceVia(m Model) []string {
	var v []string
	if r := m.Routing; r != nil {
		if r.OSPF != nil {
			v = append(v, ProtoOSPF)
		}
		if r.BGP != nil && m.bgpFamily(true) {
			v = append(v, ProtoBGP)
		}
	}
	slices.Sort(v) // Normalize keeps announcements sorted
	return v
}

// PlanServiceHost derives the host changes for the plan's /32s. Addresses
// already on an interface of the model, and announcements already there,
// are left alone, so running it twice changes nothing the second time.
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

	// Announcements, over whatever routing the model already has.
	via := announceVia(m)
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
				plan.Announce = append(plan.Announce, HostAnnounce{Prefix: prefix, Via: slices.Clone(via), New: true, Added: []string{}})
				plan.Changed = true
				continue
			}
			ad := &r.Advertise[i]
			added := []string{}
			for _, v := range via {
				if !slices.Contains(ad.Via, v) {
					ad.Via = append(ad.Via, v)
					added = append(added, v)
				}
			}
			if len(added) > 0 {
				plan.Changed = true
			}
			plan.Announce = append(plan.Announce, HostAnnounce{Prefix: prefix, Via: slices.Clone(ad.Via), Added: added})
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
