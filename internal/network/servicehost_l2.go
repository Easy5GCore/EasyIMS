package network

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Host side of an L2 ("shared subnet") addressing plan. The services share
// the subnet of an interface the host already has, so the plan adds each
// service address to that interface with the subnet's prefix length (not a
// /32) and creates nothing else: no dummy interface, no announcements. Like
// PlanServiceHost it only edits a copy of the model; the Network page
// reviews, validates and applies it.

// UERoute is a static UE pool route of the model, shown with an L2 plan
// because the site needs it to reach the phones.
type UERoute struct {
	Destination string `json:"destination" doc:"The UE address pool (CIDR)"`
	Gateway     string `json:"gateway,omitempty" required:"false" doc:"The core's UPF address the pool is routed through"`
	Interface   string `json:"interface"`
	Source      string `json:"source" doc:"static, or learned-with-fallback (this route is only a floating static)"`
	Recursive   bool   `json:"recursive,omitempty" required:"false" doc:"The fallback's gateway is resolved through the routing table (FRR holds the route)"`
}

// L2HostPlan is what an L2 plan changes on the host.
type L2HostPlan struct {
	Model     Model         `json:"model" doc:"The network model with the plan applied: stage it on the Network page (review and apply)"`
	Interface string        `json:"interface" doc:"The interface that holds the service addresses"`
	Addresses []HostAddress `json:"addresses" doc:"Each service address in CIDR form with the subnet's prefix length"`
	UERoutes  []UERoute     `json:"ue_routes" doc:"The static UE pool routes the model already has (Purpose ue_pool, Source static), via the core's UPF address"`
	Notes     []string      `json:"notes"`
	Problems  []string      `json:"problems" doc:"What the network model's own validation says about the result; a plan with problems can't be applied"`
	Changed   bool          `json:"changed" doc:"false: the model already has every address (nothing to stage)"`
}

// StaticUERoutes lists the model's UE pool routes that are static or a
// floating fallback (a route a learned one replaces is not "needed").
func StaticUERoutes(m Model) []UERoute {
	out := []UERoute{}
	for _, r := range m.Routes {
		if r.Purpose != PurposeUEPool || r.Source == "learned" {
			continue
		}
		src := r.Source
		if src == "" {
			src = "static"
		}
		out = append(out, UERoute{Destination: r.Destination, Gateway: r.Gateway, Interface: r.Interface, Source: src, Recursive: r.Recursive})
	}
	return out
}

// PlanServiceHostL2 puts addrs on iface (an interface of the model) with
// prefixLen. Addresses already in the model are left where they are, so
// running it twice changes nothing the second time. outside lists plan
// addresses on the host but not in the model (never added twice).
func PlanServiceHostL2(m Model, iface string, prefixLen int, addrs []ServiceAddr, outside map[string]bool) L2HostPlan {
	m = cloneModel(m)
	plan := L2HostPlan{Interface: iface, Addresses: []HostAddress{}, UERoutes: StaticUERoutes(m), Notes: []string{}, Problems: []string{}}
	f := m.Find(iface)
	if f == nil {
		plan.Problems = append(plan.Problems, fmt.Sprintf("The interface %s is not in the network model (EasyIMS does not manage it), so the addresses can't be added to it from here. Add the addresses to it yourself.", iface))
		plan.Model = m
		return plan
	}
	if prefixLen < 1 || prefixLen > 31 {
		plan.Problems = append(plan.Problems, fmt.Sprintf("The prefix length /%d is not one a shared subnet uses", prefixLen))
		plan.Model = m
		return plan
	}
	holder := func(a netip.Addr) string {
		for _, x := range m.Interfaces {
			if hasAddr(x.Addresses, a) {
				return x.Name
			}
		}
		return ""
	}
	seen := map[netip.Addr]bool{}
	var wanted []netip.Addr
	for _, sa := range addrs {
		a, err := netip.ParseAddr(strings.TrimSpace(sa.Address))
		if err != nil || !a.Is4() {
			plan.Problems = append(plan.Problems, fmt.Sprintf("%q is not an IPv4 address", sa.Address))
			continue
		}
		if !seen[a] {
			seen[a] = true
			wanted = append(wanted, a)
		}
	}
	slices.SortFunc(wanted, func(x, y netip.Addr) int { return x.Compare(y) })
	for _, a := range wanted {
		if on := holder(a); on != "" {
			for _, ad := range m.Find(on).Addresses {
				if p, err := netip.ParsePrefix(ad); err == nil && p.Addr() == a {
					plan.Addresses = append(plan.Addresses, HostAddress{Address: ad, Interface: on})
				}
			}
			if on != iface {
				plan.Notes = append(plan.Notes, fmt.Sprintf("%s is already an address of %s in the network model, so it is left there.", a, on))
			}
			continue
		}
		if outside[a.String()] {
			plan.Notes = append(plan.Notes, fmt.Sprintf("%s is already on this host, on an interface EasyIMS does not manage, so it is not added.", a))
			continue
		}
		cidr := netip.PrefixFrom(a, prefixLen).String()
		f.Addresses = append(f.Addresses, cidr)
		plan.Addresses = append(plan.Addresses, HostAddress{Address: cidr, Interface: iface, New: true})
		plan.Changed = true
	}
	m.Normalize()
	if plan.Changed {
		plan.Problems = append(plan.Problems, m.Validate()...)
	}
	plan.Model = m
	return plan
}
