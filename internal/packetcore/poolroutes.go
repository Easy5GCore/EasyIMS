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
	// NextHopFloating, ASN and Peers come from newer cores (high-
	// availability pairs); an older core leaves them out.
	NextHopFloating bool       `json:"next_hop_floating,omitempty" required:"false" doc:"The core is a high-availability pair: next_hop is a floating address that only the active node holds and announces over OSPF, so the fallback to the pools resolves it through the routing table"`
	ASN             uint32     `json:"asn,omitempty" required:"false" doc:"The core's AS number"`
	Peers           []CorePeer `json:"peers,omitempty" required:"false" maxItems:"8" doc:"The core's BGP speakers this host peers with: both nodes of a high-availability pair, or the single node"`
	Revision        int64      `json:"revision,omitempty" required:"false" doc:"The manifest revision this was read from"`
	SeenAt          string     `json:"seen_at,omitempty" required:"false" doc:"When it was recorded (RFC 3339)"`
}

// CorePeer is one of the core's BGP speakers: a node of a high-
// availability pair, or the single node.
type CorePeer struct {
	Node     string `json:"node,omitempty" required:"false" enum:"a,b," doc:"The node's id in the core's high-availability pair; empty on a single node"`
	Hostname string `json:"hostname,omitempty" required:"false" maxLength:"253" doc:"The node's host name"`
	Address  string `json:"address" maxLength:"45" doc:"The address the node's BGP session comes from: this host's neighbor address for it"`
	Role     string `json:"role,omitempty" required:"false" enum:"single,floating,active,standby,promoting,demoting,fault,unknown," doc:"single: the core is not a pair; floating: one address that moves to the active node; otherwise the node's role in the pair when the manifest was read (only the active node announces the UE pools)"`
}

// Label names the peer for people: "node b (core-b)", or its address.
func (p CorePeer) Label() string {
	switch {
	case p.Node != "" && p.Hostname != "":
		return "node " + p.Node + " (" + p.Hostname + ")"
	case p.Node != "":
		return "node " + p.Node
	}
	return p.Address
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

// Peer plan actions.
const (
	PeerAdd    = "add"
	PeerOK     = "ok"
	PeerManual = "manual"
)

// PeerChange is one of the core's BGP speakers and this host's neighbor for
// it.
type PeerChange struct {
	Address string `json:"address" doc:"The core node's session address: the neighbor address"`
	Node    string `json:"node,omitempty" required:"false" doc:"The node's id in the core's high-availability pair"`
	Label   string `json:"label" doc:"The node for people: node a (host name), or the address"`
	Role    string `json:"role,omitempty" required:"false" doc:"The node's role when the manifest was read"`
	Action  string `json:"action" enum:"add,ok,manual" doc:"add: the neighbor is proposed (its settings copied from the neighbor this host has for the core's other node); ok: configured; manual: add it by hand on the Network page (the note says why)"`
	Note    string `json:"note,omitempty" required:"false"`
}

// RouterNeed is a route the site router must carry, shown read-only.
type RouterNeed struct {
	Pool    string `json:"pool"`
	NextHop string `json:"next_hop" doc:"The UPF's address"`
}

// PoolRoutePlan is the proposal and how it compares with the model.
type PoolRoutePlan struct {
	Needed      bool              `json:"needed" doc:"The core does not announce its pools, so EasyIMS needs static routes for them"`
	Pair        bool              `json:"pair" doc:"The core is a high-availability pair: a BGP neighbor per node, and the fallback to the pools through the UPF's floating address, resolved through the routing table"`
	Peers       []PeerChange      `json:"peers" doc:"For a core that announces its pools over BGP: one line per core node and this host's neighbor for it"`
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
	plan := PoolRoutePlan{Changes: []PoolRouteChange{}, Peers: []PeerChange{}, RouterNeeds: []RouterNeed{}, Notes: []string{}, Problems: []string{}, NextHop: c.NextHop}
	if c.AnnouncesBGP {
		return planBGP(cm, c, plan)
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
	removeGone(&cm, want, &plan)
	return finish(cm, plan)
}

// removeGone drops the routes this feature made for pools the core no
// longer has (want: the core's pools).
func removeGone(cm *network.Model, want map[string]bool, plan *PoolRoutePlan) {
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
}

// finish sets the plan's flags, validates the proposed model and puts it
// in the plan.
func finish(cm network.Model, plan PoolRoutePlan) PoolRoutePlan {
	plan.InSync = true
	for _, ch := range plan.Changes {
		if ch.Action != ActionOK {
			plan.InSync = false
			plan.Changed = true
		}
	}
	for _, p := range plan.Peers {
		switch p.Action {
		case PeerAdd:
			plan.InSync, plan.Changed = false, true
		case PeerManual:
			plan.InSync = false
		}
	}
	cm.Normalize()
	if plan.Changed {
		plan.Problems = append(plan.Problems, cm.Validate()...)
	}
	plan.Model = cm
	return plan
}

// poolIndex is the index of the main-table route to pool in m, a UE pool
// route preferred; -1 when there is none.
func poolIndex(m network.Model, pool string) int {
	idx := -1
	for i, r := range m.Routes {
		if cd, ok := canon(r.Destination); ok && cd == pool && hostRoute(r) {
			idx = i
			if r.Purpose == network.PurposeUEPool {
				break
			}
		}
	}
	return idx
}

// planBGP is the proposal for a core that announces its pools over BGP: a
// neighbor for each of the core's BGP speakers (both nodes of a high-
// availability pair), and, for a pair, the pools' fallback through the
// UPF's floating address resolved through the routing table. A single
// core's pool routes are left to the BGP settings, as before.
func planBGP(cm network.Model, c CoreRouting, plan PoolRoutePlan) PoolRoutePlan {
	plan.Pair = c.NextHopFloating || len(c.Peers) > 1
	planPeers(&cm, c, &plan)
	if !c.NextHopFloating {
		if len(plan.Peers) == 0 || !slices.ContainsFunc(plan.Peers, func(p PeerChange) bool { return p.Action != PeerOK }) {
			plan.Notes = append(plan.Notes, "The core announces its UE pools over BGP: EasyIMS learns them, and the BGP settings own those routes. Nothing is proposed.")
		}
		return finish(cm, plan)
	}
	planFloatingFallbacks(&cm, c, &plan)
	return finish(cm, plan)
}

// planPeers adds a neighbor for each core speaker this host has no
// neighbor for. Its settings are copied from the neighbor it has for
// another of the core's speakers (else from one in the core's AS): the
// same update source, multihop, BFD, timers, limits and import policy.
// Nothing is guessed: without such a neighbor, or when its session has a
// password (which can't be copied), the line says to add it by hand.
func planPeers(cm *network.Model, c CoreRouting, plan *PoolRoutePlan) {
	if len(c.Peers) == 0 {
		return
	}
	var bgp *network.BGP
	if cm.Routing != nil {
		bgp = cm.Routing.BGP
	}
	var tmpl *network.Neighbor
	if bgp != nil {
		for _, p := range c.Peers {
			if i := slices.IndexFunc(bgp.Neighbors, func(n network.Neighbor) bool { return n.Address == p.Address }); i >= 0 {
				tmpl = &bgp.Neighbors[i]
				break
			}
		}
		if tmpl == nil && c.ASN != 0 {
			if i := slices.IndexFunc(bgp.Neighbors, func(n network.Neighbor) bool { return n.RemoteASN == c.ASN }); i >= 0 {
				tmpl = &bgp.Neighbors[i]
			}
		}
	}
	var tc network.Neighbor
	if tmpl != nil {
		tc = *tmpl
		if tmpl.Import != nil {
			imp := *tmpl.Import
			imp.Accept, imp.Reject = slices.Clone(imp.Accept), slices.Clone(imp.Reject)
			tc.Import = &imp
		}
	}
	for _, p := range c.Peers {
		pc := PeerChange{Address: p.Address, Node: p.Node, Label: p.Label(), Role: p.Role}
		switch {
		case bgp != nil && slices.ContainsFunc(bgp.Neighbors, func(n network.Neighbor) bool { return n.Address == p.Address }):
			pc.Action = PeerOK
		case cm.Routing == nil || bgp == nil:
			pc.Action, pc.Note = PeerManual, "BGP is off on this host: turn on dynamic routing with BGP (Network, Dynamic routing) and add a neighbor for it"
		case tmpl == nil:
			pc.Action, pc.Note = PeerManual, "No neighbor of this host peers with the core yet, so there are no settings to copy: add it on the Network page (Dynamic routing, BGP)"
		case tmpl.Auth == network.AuthMD5:
			pc.Action, pc.Note = PeerManual, "The session with "+tmpl.Address+" has a TCP-MD5 password, which isn't copied: add this neighbor by hand with the core's password"
		default:
			n := tc
			if n.Import != nil {
				imp := *n.Import
				imp.Accept, imp.Reject = slices.Clone(imp.Accept), slices.Clone(imp.Reject)
				n.Import = &imp
			}
			n.Address, n.Shutdown, n.Password, n.PasswordSet = p.Address, false, "", false
			if c.ASN != 0 {
				n.RemoteASN = c.ASN
			}
			n.Description = "Packet core " + p.Label() + ": UE pools"
			if p.Label() == p.Address {
				n.Description = "Packet core: UE pools"
			}
			bgp.Neighbors = append(bgp.Neighbors, n)
			pc.Action, pc.Note = PeerAdd, "Settings copied from the neighbor "+tmpl.Address
		}
		if plan.Pair && pc.Action != PeerOK {
			pc.Note = strings.TrimSpace(pc.Note + ". Without it, no UE pool is learned while this node is the active one")
		}
		plan.Peers = append(plan.Peers, pc)
	}
}

// planFloatingFallbacks points each pool's fallback at the UPF's floating
// address, resolved through the routing table: a fallback through one
// node's own address reaches the phones only while that node is active.
// Only fallbacks (learned-with-fallback) are changed; a pool without any
// route gets one; a pool the operator set to learned-only, or to a plain
// static route, is left as it is.
func planFloatingFallbacks(cm *network.Model, c CoreRouting, plan *PoolRoutePlan) {
	next, err := netip.ParseAddr(strings.TrimSpace(c.NextHop))
	if err != nil {
		plan.Problems = append(plan.Problems, "The core did not give a UPF address to route the UE pools' fallback through")
		return
	}
	plan.NextHop = next.String()
	if cm.Routing == nil {
		plan.Notes = append(plan.Notes, "Dynamic routing is off on this host, so the pools can't be learned and no fallback through the UPF's floating address is proposed.")
		return
	}
	plan.Notes = append(plan.Notes, fmt.Sprintf("The core is a high-availability pair: only its active node announces the UE pools, and the UPF's address %s moves with it (OSPF carries it). Each pool's fallback goes through %s, resolved through the routing table, so it follows the active node.", next, next))
	gw := next.String()
	var pools []string
	for _, p := range c.Pools {
		if cp, ok := canon(p); ok && !slices.Contains(pools, cp) {
			pools = append(pools, cp)
		}
	}
	iface := fallbackInterface(*cm, pools)
	want := map[string]bool{}
	for _, pool := range pools {
		want[pool] = true
		ch := PoolRouteChange{Pool: pool, Gateway: gw, Interface: iface}
		idx := poolIndex(*cm, pool)
		if idx < 0 {
			if iface == "" {
				ch.Action, ch.Gateway, ch.Note = ActionOK, "", "No transit interface to list a fallback on: learned over BGP only"
				plan.Changes = append(plan.Changes, ch)
				continue
			}
			ch.Action, ch.Note = ActionAdd, "Learned over BGP, with a fallback through the UPF's floating address"
			cm.Routes = append(cm.Routes, network.Route{Destination: pool, Gateway: gw, Interface: iface, Purpose: network.PurposeUEPool,
				Source: network.SourceLearnedFallback, Recursive: true, Description: PoolRouteMarker + " fallback via the core's floating UPF " + gw})
			plan.Changes = append(plan.Changes, ch)
			continue
		}
		r := &cm.Routes[idx]
		ch.Current, ch.Interface = r.Gateway, r.Interface
		switch {
		case r.Purpose != network.PurposeUEPool:
			ch.Action, ch.Gateway, ch.Note = ActionOK, "", "A static route you made reaches the pool through "+orPlaceholder(r.Gateway, r.Interface)+": left as it is (with a high-availability core, a static route reaches one node only)"
		case r.Source == network.SourceLearned:
			ch.Action, ch.Gateway, ch.Note = ActionOK, "", "Learned only, with no fallback: left as you set it"
		case r.Source != network.SourceLearnedFallback:
			ch.Action, ch.Gateway, ch.Note = ActionOK, "", "A static UE pool route through "+orPlaceholder(r.Gateway, r.Interface)+": left as you set it (it reaches one node only, and it wins over BGP)"
		case r.Recursive && r.Gateway == gw:
			ch.Action = ActionOK
		default:
			ch.Action = ActionUpdate
			ch.Note = "The fallback goes through " + orPlaceholder(r.Gateway, "no gateway") + ", which reaches one node only"
			r.Gateway, r.Recursive, r.OnLink, r.Metric = gw, true, false, 0
			if strings.HasPrefix(r.Description, PoolRouteMarker) || r.Description == "" {
				r.Description = PoolRouteMarker + " fallback via the core's floating UPF " + gw
			}
		}
		plan.Changes = append(plan.Changes, ch)
	}
	removeGone(cm, want, plan)
}

// fallbackInterface is where a new fallback is listed: the interface of a
// UE pool route of the core's pools, else the first transit.
func fallbackInterface(m network.Model, pools []string) string {
	for _, r := range m.Routes {
		if cd, ok := canon(r.Destination); ok && r.Purpose == network.PurposeUEPool && slices.Contains(pools, cd) && m.Find(r.Interface) != nil {
			return r.Interface
		}
	}
	if m.Routing != nil && len(m.Routing.Transits) > 0 {
		return m.Routing.Transits[0].Interface
	}
	return ""
}

func cloneModelRoutes(m network.Model) network.Model { return network.CloneModel(m) }
