package packetcore

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/paulmataruso/easyims/internal/network"
)

// Static UE pool routes for a core that does not announce its pools over BGP
// (an L2 core, or an L3 core with BGP off). The proposal is worked out on a
// copy of the network model; the Network page reviews and applies it, so
// nothing changes without the operator's review.

// PoolRouteMarker starts the description of every route this feature
// creates. Only routes with it are ever removed or rewritten by a plan: a
// route the operator wrote is never touched.
const PoolRouteMarker = "Core UE pool"

// Plan actions.
const (
	ActionAdd    = "add"
	ActionOK     = "ok"
	ActionUpdate = "update"
	ActionRemove = "remove"
)

// Reach says how the host gets to the core's UPF.
const (
	ReachOnLink  = "on-link"
	ReachGateway = "gateway"
	ReachDefault = "default"
)

// CoreRouting is what the core's manifest says about its UE pools
// (ue_routing, plus the mode), as last seen on a heartbeat or a manifest
// refresh.
type CoreRouting struct {
	Mode         string   `json:"mode" enum:"l2,l3" doc:"The core's networking mode"`
	AnnouncesBGP bool     `json:"announces_bgp" doc:"The core announces its UE pools to this host over BGP; no static routes are proposed"`
	NextHop      string   `json:"next_hop" maxLength:"45" doc:"The core's UPF address: the next hop for every pool"`
	Pools        []string `json:"pools" maxItems:"64" doc:"The core's UE pools (CIDR)"`
	Revision     int64    `json:"revision,omitempty" required:"false" doc:"The manifest revision this was read from"`
	SeenAt       string   `json:"seen_at,omitempty" required:"false" doc:"When it was recorded (RFC 3339)"`
}

// PoolRouteChange is one line of the proposal.
type PoolRouteChange struct {
	Pool      string `json:"pool" doc:"The UE pool"`
	Action    string `json:"action" enum:"add,ok,update,remove" doc:"add: no route yet; ok: already routed as proposed; update: routed through another next hop; remove: the core no longer has the pool"`
	Gateway   string `json:"gateway,omitempty" required:"false" doc:"The proposed next hop"`
	Interface string `json:"interface,omitempty" required:"false" doc:"The interface the route leaves from"`
	Current   string `json:"current,omitempty" required:"false" doc:"The next hop of the route that exists now"`
	Note      string `json:"note,omitempty" required:"false" doc:"Why, when it needs saying"`
}

// RouterNeed is a route the site router must carry, shown read-only.
type RouterNeed struct {
	Pool    string `json:"pool"`
	NextHop string `json:"next_hop" doc:"The UPF's address"`
}

// PoolRoutePlan is the proposal and how it compares with the model.
type PoolRoutePlan struct {
	Needed      bool              `json:"needed" doc:"The core does not announce its pools, so EasyIMS needs static routes for them"`
	Reach       string            `json:"reach,omitempty" required:"false" enum:"on-link,gateway,default," doc:"How the UPF is reached: directly on a subnet of this host, through this host's gateway, or only by the default route"`
	NextHop     string            `json:"next_hop,omitempty" required:"false"`
	Changes     []PoolRouteChange `json:"changes" doc:"One line per pool, and per route to remove"`
	InSync      bool              `json:"in_sync" doc:"Nothing to add, update or remove"`
	Changed     bool              `json:"changed" doc:"The model differs from the saved one: stage it on the Network page"`
	RouterNeeds []RouterNeed      `json:"router_needs" doc:"What the site router (not this host) must route: each UE pool via the UPF. Read-only"`
	Notes       []string          `json:"notes"`
	Problems    []string          `json:"problems" doc:"What the network model's validation says about the result; a plan with problems can't be applied"`
	Model       network.Model     `json:"model" doc:"The network model with the proposal applied: stage it on the Network page (review and apply)"`
}

func hostRoute(r network.Route) bool { return r.Table == 0 }

// poolReach decides how the host reaches next: the interface and gateway of
// the routes to propose, and how that is described.
func poolReach(m network.Model, next netip.Addr) (reach, iface, gw string) {
	for _, in := range m.Interfaces {
		if !in.Enabled {
			continue
		}
		for _, a := range in.Addresses {
			if p, err := netip.ParsePrefix(a); err == nil && p.Addr().Is4() && p.Masked().Contains(next) {
				return ReachOnLink, in.Name, next.String()
			}
		}
	}
	for _, r := range m.Routes {
		if hostRoute(r) && (r.Destination == "0.0.0.0/0" || r.Destination == "default") && r.Gateway != "" && r.Purpose == "" {
			return ReachGateway, r.Interface, r.Gateway
		}
	}
	for _, in := range m.Interfaces {
		if in.Enabled && in.Gateway4 != "" {
			return ReachGateway, in.Name, in.Gateway4
		}
	}
	return ReachDefault, "", ""
}

func canon(p string) (string, bool) {
	x, err := netip.ParsePrefix(strings.TrimSpace(p))
	if err != nil || !x.Addr().Is4() {
		return "", false
	}
	return x.Masked().String(), true
}

// PlanPoolRoutes proposes the static UE pool routes for the core c on top of
// m. m is not changed. A core that announces its pools (L3 with BGP) gets no
// proposal at all. A route for a pool that exists (made by hand or by an
// earlier plan) is reused, never duplicated; routes this feature made for
// pools the core no longer has are proposed for removal.
func PlanPoolRoutes(m network.Model, c CoreRouting) PoolRoutePlan {
	cm := cloneModelRoutes(m)
	plan := PoolRoutePlan{Changes: []PoolRouteChange{}, RouterNeeds: []RouterNeed{}, Notes: []string{}, Problems: []string{}, NextHop: c.NextHop}
	if c.AnnouncesBGP {
		plan.InSync = true
		plan.Notes = append(plan.Notes, "The core announces its UE pools over BGP: EasyIMS learns them, and the BGP settings own those routes. Nothing is proposed.")
		plan.Model = cm
		return plan
	}
	plan.Needed = true
	var pools []string
	for _, p := range c.Pools {
		if cp, ok := canon(p); ok && !slices.Contains(pools, cp) {
			pools = append(pools, cp)
		}
	}
	next, err := netip.ParseAddr(strings.TrimSpace(c.NextHop))
	if err != nil || !next.Is4() {
		plan.Problems = append(plan.Problems, "The core did not give a UPF address to route the UE pools through")
		plan.Model = cm
		return plan
	}
	plan.NextHop = next.String()
	reach, iface, gw := poolReach(cm, next)
	plan.Reach = reach
	switch reach {
	case ReachOnLink:
		plan.Notes = append(plan.Notes, fmt.Sprintf("The UPF %s is on a subnet of %s: each pool is routed straight to it.", next, iface))
	case ReachGateway:
		plan.Notes = append(plan.Notes, fmt.Sprintf("The UPF %s is not on a subnet of this host: each pool is routed through the gateway %s. The router must route the pools to the UPF (below).", next, gw))
	default:
		plan.Notes = append(plan.Notes, fmt.Sprintf("The UPF %s is not on a subnet of this host and no gateway is configured: no route is proposed and this host relies on its default route. The router must route the pools to the UPF (below).", next))
	}
	if reach != ReachOnLink {
		for _, p := range pools {
			plan.RouterNeeds = append(plan.RouterNeeds, RouterNeed{Pool: p, NextHop: next.String()})
		}
	}

	want := map[string]bool{}
	for _, pool := range pools {
		want[pool] = true
		idx := -1
		for i, r := range cm.Routes {
			if cd, ok := canon(r.Destination); ok && cd == pool && hostRoute(r) {
				idx = i
				if r.Purpose == network.PurposeUEPool {
					break
				}
			}
		}
		ch := PoolRouteChange{Pool: pool, Gateway: gw, Interface: iface}
		if reach == ReachDefault {
			ch.Action = ActionOK
			ch.Note = "Reached by the default route"
			plan.Changes = append(plan.Changes, ch)
			continue
		}
		if idx < 0 {
			ch.Action = ActionAdd
			cm.Routes = append(cm.Routes, network.Route{Destination: pool, Gateway: gw, Interface: iface, Purpose: network.PurposeUEPool,
				Source: "static", Description: PoolRouteMarker + " via the core's UPF " + next.String()})
			plan.Changes = append(plan.Changes, ch)
			continue
		}
		r := cm.Routes[idx]
		ch.Current = r.Gateway
		switch {
		case r.Source == "learned":
			ch.Action, ch.Gateway, ch.Note = ActionOK, "", "Learned over a routing protocol: left to it"
		case r.Gateway == gw && r.Interface == iface:
			ch.Action = ActionOK
			if r.Purpose != network.PurposeUEPool {
				ch.Note = "An existing static route already does this: no second route is added"
			}
		case !strings.HasPrefix(r.Description, PoolRouteMarker) && r.Purpose != network.PurposeUEPool:
			ch.Action, ch.Gateway, ch.Note = ActionOK, "", "A static route you made reaches the pool through "+r.Gateway+": left as it is"
		case !strings.HasPrefix(r.Description, PoolRouteMarker):
			ch.Action, ch.Gateway, ch.Note = ActionOK, "", "A UE pool route you made goes through "+r.Gateway+": left as it is"
		default:
			ch.Action = ActionUpdate
			cm.Routes[idx].Gateway, cm.Routes[idx].Interface = gw, iface
			cm.Routes[idx].Description = PoolRouteMarker + " via the core's UPF " + next.String()
		}
		plan.Changes = append(plan.Changes, ch)
	}
	// Routes this feature made for pools the core no longer has.
	kept := cm.Routes[:0:0]
	for _, r := range cm.Routes {
		cd, _ := canon(r.Destination)
		if r.Purpose == network.PurposeUEPool && strings.HasPrefix(r.Description, PoolRouteMarker) && !want[cd] {
			plan.Changes = append(plan.Changes, PoolRouteChange{Pool: cd, Action: ActionRemove, Current: r.Gateway, Interface: r.Interface,
				Note: "The core no longer has this pool"})
			continue
		}
		kept = append(kept, r)
	}
	cm.Routes = kept
	plan.InSync = true
	for _, ch := range plan.Changes {
		if ch.Action != ActionOK {
			plan.InSync = false
			plan.Changed = true
		}
	}
	cm.Normalize()
	if plan.Changed {
		plan.Problems = append(plan.Problems, cm.Validate()...)
	}
	plan.Model = cm
	return plan
}

func cloneModelRoutes(m network.Model) network.Model { return network.CloneModel(m) }
