package network

// Routing status (l3-routing-plan §7, §10): FRR's JSON turned into API
// types, the reasons a route was filtered, RIB explanations, and the
// watcher that turns neighbor state changes into events.
//
// The JSON shapes are FRR 10.5.1's (testdata/frrjson, captured from two
// FRR containers peering over OSPF, BGP and BFD).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
)

// RoutingStatus is the live routing state.
type RoutingStatus struct {
	Service  RoutingService `json:"service"`
	RouterID string         `json:"router_id"`
	OSPF     *OSPFStatus    `json:"ospf,omitempty" required:"false"`
	BGP      *BGPStatus     `json:"bgp,omitempty" required:"false"`
	BFD      []BFDPeer      `json:"bfd"`
	Drift    RoutingDrift   `json:"drift"`
	Errors   []string       `json:"errors" doc:"FRR queries that failed"`
	Time     string         `json:"time"`
}

// OSPFStatus is OSPF's neighbors and interfaces.
type OSPFStatus struct {
	Neighbors  []OSPFNeighbor  `json:"neighbors"`
	Interfaces []OSPFInterface `json:"interfaces"`
}

// OSPFNeighbor is one OSPF neighbor.
type OSPFNeighbor struct {
	RouterID  string `json:"router_id"`
	Interface string `json:"interface"`
	Address   string `json:"address"`
	State     string `json:"state" doc:"Full, 2-Way, ExStart, Exchange, Loading, Init, Down"`
	Role      string `json:"role" doc:"The neighbor's role on the link: DR, Backup or DROther"`
	UpMs      int64  `json:"up_ms"`
	DeadMs    int64  `json:"dead_ms" doc:"Milliseconds until the neighbor is declared dead without a hello"`
	IPv6      bool   `json:"ipv6" doc:"An OSPFv3 neighbor"`
}

// OSPFInterface is one interface OSPF runs on.
type OSPFInterface struct {
	Name      string `json:"name"`
	Address   string `json:"address"`
	Area      string `json:"area"`
	Network   string `json:"network"`
	State     string `json:"state" doc:"DR, Backup, DROther, Point-To-Point, Waiting, Down"`
	Cost      int    `json:"cost"`
	HelloS    int    `json:"hello_s"`
	DeadS     int    `json:"dead_s"`
	Neighbors int    `json:"neighbors"`
	Adjacent  int    `json:"adjacent"`
	Auth      string `json:"auth"`
	Passive   bool   `json:"passive"`
	MTU       int    `json:"mtu" doc:"The interface's MTU as OSPF sees it (0 when FRR doesn't say); a neighbor with another MTU stays in ExStart/Exchange"`
}

// BGPStatus is BGP's neighbors.
type BGPStatus struct {
	ASN       uint32        `json:"asn"`
	Neighbors []BGPNeighbor `json:"neighbors"`
}

// BGPNeighbor is one BGP neighbor.
type BGPNeighbor struct {
	Address     string `json:"address"`
	Description string `json:"description"`
	RemoteAS    uint32 `json:"remote_as"`
	State       string `json:"state" doc:"Established, Active, Connect, OpenSent, OpenConfirm or Idle"`
	Reason      string `json:"reason,omitempty" required:"false" doc:"Why the session is held down (prefix limit reached, shut down)"`
	UpMs        int64  `json:"up_ms"`
	Received    int    `json:"received" doc:"Routes received, before the import policy"`
	Accepted    int    `json:"accepted" doc:"Routes accepted by the import policy"`
	Sent        int    `json:"sent"`
	LastReset   string `json:"last_reset,omitempty" required:"false"`
	MaxPrefix   int    `json:"max_prefix"`
	BFD         string `json:"bfd,omitempty" required:"false" doc:"BFD session state; empty when BFD is off"`
	Established int    `json:"established" doc:"Times the session came up"`
	Dropped     int    `json:"dropped" doc:"Times the session went down"`
}

// BFDPeer is one BFD session.
type BFDPeer struct {
	Peer       string `json:"peer"`
	Local      string `json:"local"`
	Interface  string `json:"interface"`
	Status     string `json:"status" doc:"up, down, init, shutdown"`
	Diagnostic string `json:"diagnostic"`
	Multihop   bool   `json:"multihop"`
	UptimeS    int64  `json:"uptime_s"`
	RxMs       int    `json:"rx_ms"`
	TxMs       int    `json:"tx_ms"`
	Multiplier int    `json:"multiplier"`
}

// RoutingEvent is one neighbor state change.
type RoutingEvent struct {
	Time     string `json:"time"`
	Protocol string `json:"protocol" enum:"bgp,ospf,ospf6,bfd"`
	Neighbor string `json:"neighbor"`
	From     string `json:"from"`
	To       string `json:"to"`
	Reason   string `json:"reason,omitempty" required:"false"`
}

// routingWatch is the watcher's state.
type routingWatch struct {
	mu     sync.Mutex
	last   *RoutingStatus
	lastAt time.Time
	states map[string]string
	events []RoutingEvent
	// The last frr-reload --test of the live file.
	running        ReloadDelta
	runningAt      time.Time
	runningDiffers bool
	// pendingLog receives transitions while a change waits for confirmation.
	pendingLog func(string)
}

const maxRoutingEvents = 500

// ----- parsing -----

func parseOSPFNeighbors(raw json.RawMessage, v6 bool) ([]OSPFNeighbor, error) {
	out := []OSPFNeighbor{}
	if len(raw) == 0 || string(raw) == "{}" {
		return out, nil
	}
	if v6 {
		var v struct {
			Neighbors []struct {
				NeighborID    string `json:"neighborId"`
				State         string `json:"state"`
				InterfaceName string `json:"interfaceName"`
				IfState       string `json:"ifState"`
				Duration      string `json:"duration"`
				DeadTime      string `json:"deadTime"`
			} `json:"neighbors"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		for _, n := range v.Neighbors {
			out = append(out, OSPFNeighbor{RouterID: n.NeighborID, Interface: n.InterfaceName, State: n.State, Role: n.IfState,
				UpMs: hmsMs(n.Duration), DeadMs: hmsMs(n.DeadTime), IPv6: true})
		}
		return out, nil
	}
	var v struct {
		Neighbors map[string][]struct {
			NbrState  string `json:"nbrState"`
			Converged string `json:"converged"`
			Role      string `json:"role"`
			UpMs      int64  `json:"upTimeInMsec"`
			DeadMs    int64  `json:"routerDeadIntervalTimerDueMsec"`
			Address   string `json:"ifaceAddress"`
			IfaceName string `json:"ifaceName"`
		} `json:"neighbors"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	for id, l := range v.Neighbors {
		for _, n := range l {
			state := n.Converged
			if state == "" {
				state, _, _ = strings.Cut(n.NbrState, "/")
			}
			iface, _, _ := strings.Cut(n.IfaceName, ":")
			out = append(out, OSPFNeighbor{RouterID: id, Interface: iface, Address: n.Address, State: state, Role: n.Role, UpMs: n.UpMs, DeadMs: n.DeadMs})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Interface+out[i].RouterID < out[j].Interface+out[j].RouterID })
	return out, nil
}

// hmsMs reads FRR's "00:01:02" (or "1d02h03m") durations.
func hmsMs(s string) int64 {
	p := strings.Split(strings.TrimSpace(s), ":")
	if len(p) == 3 {
		h, _ := strconv.Atoi(p[0])
		m, _ := strconv.Atoi(p[1])
		sec, _ := strconv.ParseFloat(p[2], 64)
		return int64(h)*3600000 + int64(m)*60000 + int64(sec*1000)
	}
	return 0
}

func parseOSPFInterfaces(raw json.RawMessage) ([]OSPFInterface, error) {
	out := []OSPFInterface{}
	if len(raw) == 0 || string(raw) == "{}" {
		return out, nil
	}
	var v struct {
		Interfaces map[string]struct {
			OSPFEnabled bool   `json:"ospfEnabled"`
			IP          string `json:"ipAddress"`
			Len         int    `json:"ipAddressPrefixlen"`
			Area        string `json:"area"`
			NetworkType string `json:"networkType"`
			State       string `json:"state"`
			Cost        int    `json:"cost"`
			TimerMsecs  int    `json:"timerMsecs"`
			DeadSecs    int    `json:"timerDeadSecs"`
			NbrCount    int    `json:"nbrCount"`
			NbrAdj      int    `json:"nbrAdjacentCount"`
			Auth        string `json:"authentication"`
			Passive     bool   `json:"timerPassiveIface"`
			MTU         int    `json:"mtuBytes"`
		} `json:"interfaces"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	for name, i := range v.Interfaces {
		if !i.OSPFEnabled {
			continue
		}
		auth := map[string]string{"authenticationKeyChain": "key chain", "authenticationMessageDigest": "md5", "authenticationNone": "none", "": "none"}[i.Auth]
		if auth == "" {
			auth = i.Auth
		}
		addr := i.IP
		if i.Len > 0 {
			addr = fmt.Sprintf("%s/%d", i.IP, i.Len)
		}
		out = append(out, OSPFInterface{Name: name, Address: addr, Area: i.Area, Network: strings.ToLower(i.NetworkType), State: i.State, Cost: i.Cost,
			HelloS: i.TimerMsecs / 1000, DeadS: i.DeadSecs, Neighbors: i.NbrCount, Adjacent: i.NbrAdj, Auth: auth, Passive: i.Passive, MTU: i.MTU})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

type frrBGPNeighbor struct {
	RemoteAs      uint32 `json:"remoteAs"`
	Desc          string `json:"nbrDesc"`
	State         string `json:"bgpState"`
	UpMs          int64  `json:"bgpTimerUpMsec"`
	LastReset     string `json:"lastResetDueTo"`
	Established   int    `json:"connectionsEstablished"`
	Dropped       int    `json:"connectionsDropped"`
	ExceedMax     bool   `json:"prefixesConfigExceedMax"`
	AdminShutdown bool   `json:"adminShutDown"`
	PeerBfdInfo   *struct {
		Status string `json:"status"`
	} `json:"peerBfdInfo"`
	AF map[string]struct {
		Accepted int `json:"acceptedPrefixCounter"`
		Sent     int `json:"sentPrefixCounter"`
		Max      int `json:"prefixAllowedMax"`
	} `json:"addressFamilyInfo"`
}

func parseBGPNeighbors(raw json.RawMessage) ([]BGPNeighbor, error) {
	out := []BGPNeighbor{}
	if len(raw) == 0 || string(raw) == "{}" {
		return out, nil
	}
	var v map[string]json.RawMessage
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	for addr, b := range v {
		if _, err := netip.ParseAddr(addr); err != nil {
			continue // not a neighbor entry
		}
		var n frrBGPNeighbor
		if err := json.Unmarshal(b, &n); err != nil {
			return nil, fmt.Errorf("neighbor %s: %w", addr, err)
		}
		bn := BGPNeighbor{Address: addr, Description: n.Desc, RemoteAS: n.RemoteAs, State: n.State, UpMs: n.UpMs,
			LastReset: n.LastReset, Established: n.Established, Dropped: n.Dropped}
		if n.State != "Established" {
			bn.UpMs = 0
		}
		for _, af := range n.AF {
			bn.Accepted += af.Accepted
			bn.Sent += af.Sent
			if af.Max > bn.MaxPrefix {
				bn.MaxPrefix = af.Max
			}
		}
		// Received comes from prefix-counts (prefixStats are cumulative
		// over session resets).
		bn.Received = bn.Accepted
		switch {
		case n.AdminShutdown:
			bn.Reason = "shut down in EasyIMS"
		case n.ExceedMax || n.LastReset == "Reached received prefix count":
			if n.State != "Established" {
				bn.Reason = "the neighbor sent more routes than its max-prefix limit; it retries after the configured time"
			}
		}
		if n.PeerBfdInfo != nil {
			bn.BFD = strings.ToLower(n.PeerBfdInfo.Status)
		}
		out = append(out, bn)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out, nil
}

// parsePrefixCounts returns the routes a neighbor sent (Adj-RIB-In, before
// the import policy).
func parsePrefixCounts(raw json.RawMessage) (int, error) {
	var v struct {
		Walk map[string]int `json:"ribTableWalkCounters"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, err
	}
	return v.Walk["Adj-in"], nil
}

func parseBFDPeers(raw json.RawMessage) ([]BFDPeer, error) {
	out := []BFDPeer{}
	if len(raw) == 0 || string(raw) == "{}" {
		return out, nil
	}
	var v []struct {
		Multihop   bool   `json:"multihop"`
		Peer       string `json:"peer"`
		Local      string `json:"local"`
		Interface  string `json:"interface"`
		Status     string `json:"status"`
		Uptime     int64  `json:"uptime"`
		Diagnostic string `json:"diagnostic"`
		Rx         int    `json:"receive-interval"`
		Tx         int    `json:"transmit-interval"`
		Mult       int    `json:"detect-multiplier"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	for _, p := range v {
		out = append(out, BFDPeer{Peer: p.Peer, Local: p.Local, Interface: p.Interface, Status: p.Status, Diagnostic: p.Diagnostic,
			Multihop: p.Multihop, UptimeS: p.Uptime, RxMs: p.Rx, TxMs: p.Tx, Multiplier: p.Mult})
	}
	return out, nil
}

// ----- routes -----

// BGPRoute is one route a neighbor sent or was sent.
type BGPRoute struct {
	Prefix       string `json:"prefix"`
	NextHop      string `json:"next_hop"`
	ASPath       string `json:"as_path"`
	Origin       string `json:"origin"`
	Filtered     bool   `json:"filtered"`
	FilterReason string `json:"filter_reason,omitempty" required:"false"`
}

type frrBGPRoute struct {
	Network string `json:"network"`
	NextHop string `json:"nextHop"`
	Path    string `json:"path"`
	Origin  string `json:"origin"`
}

func parseBGPRouteTable(raw json.RawMessage, key string) (map[string]frrBGPRoute, error) {
	out := map[string]frrBGPRoute{}
	if len(raw) == 0 || string(raw) == "{}" {
		return out, nil
	}
	if key == "routes" {
		var v struct {
			Routes map[string][]struct {
				Network  string `json:"network"`
				Path     string `json:"path"`
				Origin   string `json:"origin"`
				Best     bool   `json:"bestpath"`
				Nexthops []struct {
					IP string `json:"ip"`
				} `json:"nexthops"`
			} `json:"routes"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		for p, paths := range v.Routes {
			for _, r := range paths {
				nh := ""
				if len(r.Nexthops) > 0 {
					nh = r.Nexthops[0].IP
				}
				out[p] = frrBGPRoute{Network: p, NextHop: nh, Path: r.Path, Origin: r.Origin}
			}
		}
		return out, nil
	}
	var v map[string]json.RawMessage
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	if t, ok := v[key]; ok {
		if err := json.Unmarshal(t, &out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// prefixListEntry is one parsed "ip prefix-list NAME seq N permit P [ge G] [le L]".
type prefixListEntry struct {
	p      netip.Prefix
	ge, le int
}

var prefixListRe = regexp.MustCompile(`(?m)^ipv?6? ?prefix-list (\S+) seq \d+ permit (\S+)(?: ge (\d+))?(?: le (\d+))?\s*$`)

// prefixLists reads the prefix-lists of an frr.conf.
func prefixLists(conf string) map[string][]prefixListEntry {
	out := map[string][]prefixListEntry{}
	for _, mm := range prefixListRe.FindAllStringSubmatch(conf, -1) {
		p, err := netip.ParsePrefix(mm[2])
		if err != nil {
			continue
		}
		e := prefixListEntry{p: p}
		e.ge, _ = strconv.Atoi(mm[3])
		e.le, _ = strconv.Atoi(mm[4])
		out[mm[1]] = append(out[mm[1]], e)
	}
	return out
}

func (e prefixListEntry) matches(r netip.Prefix) bool {
	if e.p.Addr().Is4() != r.Addr().Is4() || !e.p.Contains(r.Addr()) || r.Bits() < e.p.Bits() {
		return false
	}
	if e.ge == 0 && e.le == 0 {
		return r.Bits() == e.p.Bits()
	}
	lo, hi := e.p.Bits(), r.Addr().BitLen()
	if e.ge != 0 {
		lo = e.ge
	}
	if e.le != 0 {
		hi = e.le
	}
	return r.Bits() >= lo && r.Bits() <= hi
}

func listMatches(l []prefixListEntry, r netip.Prefix) (prefixListEntry, bool) {
	for _, e := range l {
		if e.matches(r) {
			return e, true
		}
	}
	return prefixListEntry{}, false
}

// filterReason explains why a received route was not accepted, from the
// prefix-lists of the live frr.conf.
func filterReason(conf string, localAS uint32, neighbor string, r frrBGPRoute) string {
	if slices.Contains(strings.Fields(r.Path), strconv.FormatUint(uint64(localAS), 10)) {
		return fmt.Sprintf("this host's own AS (%d) is in the path: a loop", localAS)
	}
	p, err := netip.ParsePrefix(r.Network)
	if err != nil {
		return "rejected by the import policy"
	}
	lists := prefixLists(conf)
	guard, reject, imp := lists[plGuard], lists[plReject], lists[plImport]
	if p.Addr().Is6() {
		guard, reject, imp = lists[plGuard6], lists[plReject6], lists[plImport6]
	}
	// A neighbor with its own import policy has its own route-map.
	if pli, plr, rm := neighborImportNames(neighbor, p.Addr().Is4()); neighbor != "" && strings.Contains(conf, "route-map "+rm+" ") {
		reject, imp = lists[plr], lists[pli]
	}
	if e, ok := listMatches(guard, p); ok {
		if e.le != 0 {
			return fmt.Sprintf("the import guard: it is inside %s (management, a connected subnet or this host's own prefix)", e.p)
		}
		return fmt.Sprintf("the import guard: it covers protected addresses (%s would draw traffic for them away)", e.p)
	}
	if e, ok := listMatches(reject, p); ok {
		return fmt.Sprintf("the import reject list: it matches %s (a UE pool or a prefix never to accept)", e.p)
	}
	if _, ok := listMatches(imp, p); !ok {
		return "not accepted by the import policy"
	}
	return "rejected by the import policy"
}

// BGPRoutes returns a neighbor's routes: advertised (what this host sends),
// received (everything it sent, filtered ones marked) or accepted.
func (s *Service) BGPRoutes(ctx context.Context, addr, view string) ([]BGPRoute, error) {
	m, err := s.saved(ctx)
	if err != nil {
		return nil, err
	}
	var asn uint32
	if m != nil && m.Routing != nil && m.Routing.BGP != nil {
		asn = m.Routing.BGP.ASN
	}
	q := func(v string) (map[string]frrBGPRoute, error) {
		res, err := s.agent.RoutingQuery(ctx, agentapi.RoutingQueryRequest{Query: "bgp_routes", Args: []string{addr, v}})
		if err != nil {
			return nil, err
		}
		key := map[string]string{"advertised-routes": "advertisedRoutes", "received-routes": "receivedRoutes", "routes": "routes"}[v]
		return parseBGPRouteTable(res.JSON, key)
	}
	out := []BGPRoute{}
	add := func(r frrBGPRoute, filtered bool, reason string) {
		out = append(out, BGPRoute{Prefix: r.Network, NextHop: r.NextHop, ASPath: r.Path, Origin: r.Origin, Filtered: filtered, FilterReason: reason})
	}
	switch view {
	case "advertised":
		rs, err := q("advertised-routes")
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			add(r, false, "")
		}
	case "accepted":
		rs, err := q("routes")
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			add(r, false, "")
		}
	case "received":
		rcv, err := q("received-routes")
		if err != nil {
			return nil, err
		}
		acc, err := q("routes")
		if err != nil {
			return nil, err
		}
		st, err := s.agent.NetState(ctx)
		if err != nil {
			return nil, err
		}
		for p, r := range rcv {
			if _, ok := acc[p]; ok {
				add(r, false, "")
			} else {
				add(r, true, filterReason(st.Routing.FRRConf, asn, addr, r))
			}
		}
	default:
		return nil, fmt.Errorf("unknown view %q", view)
	}
	sortRoutes(out, func(r BGPRoute) string { return r.Prefix })
	return out, nil
}

func sortRoutes[T any](l []T, key func(T) string) {
	sort.SliceStable(l, func(i, j int) bool {
		a, ea := netip.ParsePrefix(key(l[i]))
		b, eb := netip.ParsePrefix(key(l[j]))
		if ea != nil || eb != nil {
			return key(l[i]) < key(l[j])
		}
		return comparePrefix(a, b) < 0
	})
}

// RIBRoute is one route in zebra's routing table.
type RIBRoute struct {
	Prefix      string   `json:"prefix"`
	Protocol    string   `json:"protocol"`
	Distance    int      `json:"distance"`
	Metric      int      `json:"metric"`
	Selected    bool     `json:"selected"`
	Installed   bool     `json:"installed"`
	NextHops    []string `json:"next_hops"`
	Explanation string   `json:"explanation"`
}

type frrRIBEntry struct {
	Prefix    string `json:"prefix"`
	Protocol  string `json:"protocol"`
	Distance  int    `json:"distance"`
	Metric    int    `json:"metric"`
	Selected  bool   `json:"selected"`
	Installed bool   `json:"installed"`
	Nexthops  []struct {
		IP     string `json:"ip"`
		Iface  string `json:"interfaceName"`
		Active bool   `json:"active"`
		FIB    bool   `json:"fib"`
	} `json:"nexthops"`
}

var protoTitles = map[string]string{"kernel": "a kernel route (networkd)", "connected": "the connected subnet", "local": "a local address",
	"static": "a static route", "bgp": "a BGP route", "ospf": "an OSPF route", "ospf6": "an OSPFv3 route"}

// parseRIB turns zebra's table into routes with explanations.
func parseRIB(raw json.RawMessage) ([]RIBRoute, error) {
	out := []RIBRoute{}
	if len(raw) == 0 || string(raw) == "{}" {
		return out, nil
	}
	var v map[string][]frrRIBEntry
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	for prefix, entries := range v {
		var sel *frrRIBEntry
		for i := range entries {
			if entries[i].Selected {
				sel = &entries[i]
			}
		}
		for _, e := range entries {
			r := RIBRoute{Prefix: prefix, Protocol: e.Protocol, Distance: e.Distance, Metric: e.Metric, Selected: e.Selected, Installed: e.Installed, NextHops: []string{}}
			active := false
			for _, nh := range e.Nexthops {
				h := nh.IP
				if h == "" {
					h = nh.Iface
				} else if nh.Iface != "" {
					h += " via " + nh.Iface
				}
				r.NextHops = append(r.NextHops, h)
				active = active || nh.Active
			}
			switch {
			case e.Installed:
				// Also an installed route zebra didn't select: a local
				// route, or one connected subnet on two interfaces.
				r.Explanation = "in use"
			case e.Selected:
				r.Explanation = "selected, but not installed in the kernel"
			case sel != nil && sel.Distance < e.Distance:
				r.Explanation = fmt.Sprintf("%s wins (distance %d against %d)", protoTitles[sel.Protocol], sel.Distance, e.Distance)
			case sel != nil:
				r.Explanation = fmt.Sprintf("%s wins", protoTitles[sel.Protocol])
			case !active && (e.Protocol == "ospf" || e.Protocol == "ospf6"):
				r.Explanation = "filtered by the import policy (not installed)"
			case !active:
				r.Explanation = "its next hop is not reachable"
			default:
				r.Explanation = "not selected"
			}
			if r.Explanation == "" {
				r.Explanation = "not selected"
			}
			out = append(out, r)
		}
	}
	sortRoutes(out, func(r RIBRoute) string { return r.Prefix })
	return out, nil
}

// RIB returns zebra's routes for a protocol (bgp, ospf or all), IPv4 and
// IPv6.
func (s *Service) RIB(ctx context.Context, protocol string) ([]RIBRoute, error) {
	out := []RIBRoute{}
	for _, q := range []string{"rib", "rib6"} {
		res, err := s.agent.RoutingQuery(ctx, agentapi.RoutingQueryRequest{Query: q})
		if err != nil {
			return nil, err
		}
		rs, err := parseRIB(res.JSON)
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			if protocol == "" || protocol == "all" || r.Protocol == protocol || protocol == "ospf" && r.Protocol == "ospf6" {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// OSPFRoute is one route OSPF computed.
type OSPFRoute struct {
	Prefix    string   `json:"prefix"`
	Type      string   `json:"type" enum:"intra-area,inter-area,external-1,external-2"`
	Area      string   `json:"area,omitempty" required:"false"`
	Cost      int      `json:"cost"`
	NextHops  []string `json:"next_hops"`
	Installed bool     `json:"installed"`
	Note      string   `json:"note,omitempty" required:"false"`
}

func parseOSPFRoutes(raw json.RawMessage, rib []RIBRoute) ([]OSPFRoute, error) {
	out := []OSPFRoute{}
	if len(raw) == 0 || string(raw) == "{}" {
		return out, nil
	}
	var v map[string]struct {
		Type      string `json:"routeType"`
		Cost      int    `json:"cost"`
		Type2Cost int    `json:"type2cost"`
		Area      string `json:"area"`
		Nexthops  []struct {
			IP       string `json:"ip"`
			Via      string `json:"via"`
			Attached string `json:"directlyAttachedTo"`
		} `json:"nexthops"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	for p, r := range v {
		t := map[string]string{"N": "intra-area", "N IA": "inter-area", "N E1": "external-1", "N E2": "external-2"}[strings.TrimSpace(r.Type)]
		if t == "" {
			continue // router entries
		}
		o := OSPFRoute{Prefix: p, Type: t, Area: r.Area, Cost: r.Cost, NextHops: []string{}}
		if t == "external-2" {
			o.Cost = r.Type2Cost
		}
		for _, nh := range r.Nexthops {
			switch {
			case strings.TrimSpace(nh.IP) != "":
				o.NextHops = append(o.NextHops, strings.TrimSpace(nh.IP)+" via "+nh.Via)
			case nh.Attached != "":
				o.NextHops = append(o.NextHops, "connected on "+nh.Attached)
			}
		}
		for _, rr := range rib {
			if rr.Prefix == p && rr.Protocol == "ospf" {
				o.Installed = rr.Selected && rr.Installed
				if !o.Installed {
					o.Note = rr.Explanation
				}
			}
		}
		out = append(out, o)
	}
	sortRoutes(out, func(r OSPFRoute) string { return r.Prefix })
	return out, nil
}

// OSPFRoutes returns OSPF's routes and whether each is in use.
func (s *Service) OSPFRoutes(ctx context.Context) ([]OSPFRoute, error) {
	res, err := s.agent.RoutingQuery(ctx, agentapi.RoutingQueryRequest{Query: "ospf_routes"})
	if err != nil {
		return nil, err
	}
	rib, err := s.RIB(ctx, "ospf")
	if err != nil {
		return nil, err
	}
	return parseOSPFRoutes(res.JSON, rib)
}

// RefreshNeighbor asks a BGP neighbor to resend its routes (in) or resends
// ours (out); sessions stay up.
func (s *Service) RefreshNeighbor(ctx context.Context, addr, dir string, actor audit.Actor) error {
	_, err := s.agent.RoutingQuery(ctx, agentapi.RoutingQueryRequest{Query: "clear_soft", Args: []string{addr, dir}})
	result, errText := audit.ResultSuccess, ""
	if err != nil {
		result, errText = audit.ResultFailure, err.Error()
	}
	_ = s.audit.Write(context.WithoutCancel(ctx), audit.Entry{Actor: actor, Action: "network.routing.refresh", TargetType: "bgp_neighbor", TargetID: addr,
		Result: result, Error: errText, Details: map[string]any{"direction": dir}})
	return err
}

// PMTUAgent is the agent's don't-fragment ping test (the agent client has it).
type PMTUAgent interface {
	PingPMTU(ctx context.Context, req agentapi.PMTURequest) (*agentapi.PMTUResponse, error)
}

// TestOSPFMTU pings an OSPF neighbor on a connected interface with the
// don't-fragment bit at the interface's MTU (or mtu), by way of the agent.
// OSPF neighbors stuck in ExStart/Exchange are usually an MTU mismatch:
// the database description packets of the larger side never get through.
func (s *Service) TestOSPFMTU(ctx context.Context, addr, iface string, mtu int) (*agentapi.PMTUResponse, error) {
	pa, ok := s.agent.(PMTUAgent)
	if !ok {
		return nil, errors.New("the agent can't run the MTU test")
	}
	return pa.PingPMTU(ctx, agentapi.PMTURequest{Address: addr, Interface: iface, MTU: mtu})
}

// ----- status and the watcher -----

func (s *Service) query(ctx context.Context, q string, errs *[]string) json.RawMessage {
	res, err := s.agent.RoutingQuery(ctx, agentapi.RoutingQueryRequest{Query: q})
	if err != nil {
		*errs = append(*errs, q+": "+err.Error())
		return nil
	}
	return res.JSON
}

// RoutingStatus polls FRR for the live state.
func (s *Service) RoutingStatus(ctx context.Context) (*RoutingStatus, error) {
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return nil, err
	}
	m, _, _, err := s.current(ctx, st)
	if err != nil {
		return nil, err
	}
	out := &RoutingStatus{Service: routingService(st.Routing), BFD: []BFDPeer{}, Errors: []string{}, Time: time.Now().UTC().Format(time.RFC3339)}
	if m.Routing != nil {
		out.RouterID = m.ResolvedRouterID()
	}
	if !st.Routing.Active {
		out.Drift = s.drift(st)
		return out, nil
	}
	running := func(d string) bool { return slices.Contains(st.Routing.Daemons, d) }
	if running("ospfd") || running("ospf6d") {
		out.OSPF = &OSPFStatus{Neighbors: []OSPFNeighbor{}, Interfaces: []OSPFInterface{}}
		if running("ospfd") {
			if n, err := parseOSPFNeighbors(s.query(ctx, "ospf_neighbors", &out.Errors), false); err == nil {
				out.OSPF.Neighbors = append(out.OSPF.Neighbors, n...)
			} else {
				out.Errors = append(out.Errors, "ospf_neighbors: "+err.Error())
			}
			if i, err := parseOSPFInterfaces(s.query(ctx, "ospf_interfaces", &out.Errors)); err == nil {
				out.OSPF.Interfaces = i
			} else {
				out.Errors = append(out.Errors, "ospf_interfaces: "+err.Error())
			}
		}
		if running("ospf6d") && m.Routing != nil && m.Routing.OSPF != nil && m.Routing.OSPF.IPv6 {
			if n, err := parseOSPFNeighbors(s.query(ctx, "ospf6_neighbors", &out.Errors), true); err == nil {
				out.OSPF.Neighbors = append(out.OSPF.Neighbors, n...)
			} else {
				out.Errors = append(out.Errors, "ospf6_neighbors: "+err.Error())
			}
		}
	}
	if running("bgpd") {
		out.BGP = &BGPStatus{Neighbors: []BGPNeighbor{}}
		if m.Routing != nil && m.Routing.BGP != nil {
			out.BGP.ASN = m.Routing.BGP.ASN
		}
		if n, err := parseBGPNeighbors(s.query(ctx, "bgp_neighbors", &out.Errors)); err == nil {
			out.BGP.Neighbors = n
			for i := range n {
				if n[i].State != "Established" {
					continue
				}
				res, err := s.agent.RoutingQuery(ctx, agentapi.RoutingQueryRequest{Query: "bgp_prefix_counts", Args: []string{n[i].Address}})
				if err != nil {
					out.Errors = append(out.Errors, "bgp_prefix_counts "+n[i].Address+": "+err.Error())
					continue
				}
				if c, err := parsePrefixCounts(res.JSON); err == nil {
					n[i].Received = c
				}
			}
		} else {
			out.Errors = append(out.Errors, "bgp_neighbors: "+err.Error())
		}
		if m.Routing != nil && m.Routing.BGP != nil {
			for i, n := range out.BGP.Neighbors {
				for _, mn := range m.Routing.BGP.Neighbors {
					if mn.Address == n.Address && mn.Shutdown {
						out.BGP.Neighbors[i].Reason = "shut down in EasyIMS"
					}
				}
			}
		}
	}
	if running("bfdd") {
		if p, err := parseBFDPeers(s.query(ctx, "bfd_peers", &out.Errors)); err == nil {
			out.BFD = p
		} else {
			out.Errors = append(out.Errors, "bfd_peers: "+err.Error())
		}
	}
	s.checkRunning(ctx, st, false)
	out.Drift = s.drift(st)
	s.observe(ctx, out)
	return out, nil
}

// checkRunning runs frr-reload --test on the live file at most once a
// minute (force: now).
func (s *Service) checkRunning(ctx context.Context, st *agentapi.NetState, force bool) {
	s.rt.mu.Lock()
	fresh := time.Since(s.rt.runningAt) < time.Minute
	s.rt.mu.Unlock()
	if (fresh && !force) || !st.Routing.Active || !st.Routing.Managed {
		return
	}
	res, err := s.agent.RoutingQuery(ctx, agentapi.RoutingQueryRequest{Query: "running_delta"})
	if err != nil {
		return
	}
	d := ParseReloadOutput(res.Text)
	s.rt.mu.Lock()
	s.rt.running, s.rt.runningAt = d, time.Now()
	s.rt.runningDiffers = len(d.Add)+len(d.Delete) > 0
	s.rt.mu.Unlock()
}

func (s *Service) drift(st *agentapi.NetState) RoutingDrift {
	d := RoutingDrift{FileChanged: st.Routing.Managed && st.Routing.FileChanged}
	s.rt.mu.Lock()
	defer s.rt.mu.Unlock()
	if !s.rt.runningAt.IsZero() && st.Routing.Active && st.Routing.Managed {
		d.RunningDiffers = s.rt.runningDiffers
		d.Checked = s.rt.runningAt.UTC().Format(time.RFC3339)
	}
	return d
}

// observe records neighbor state changes as events.
func (s *Service) observe(ctx context.Context, st *RoutingStatus) {
	now := time.Now().UTC().Format(time.RFC3339)
	cur := map[string]string{}
	reason := map[string]string{}
	if st.OSPF != nil {
		for _, n := range st.OSPF.Neighbors {
			proto := "ospf"
			if n.IPv6 {
				proto = "ospf6"
			}
			cur[proto+" "+n.RouterID+" on "+n.Interface] = n.State
		}
	}
	if st.BGP != nil {
		for _, n := range st.BGP.Neighbors {
			k := "bgp " + n.Address
			cur[k] = n.State
			reason[k] = n.Reason
			if n.State != "Established" && n.Reason == "" {
				reason[k] = n.LastReset
			}
		}
	}
	for _, p := range st.BFD {
		cur["bfd "+p.Peer] = p.Status
		reason["bfd "+p.Peer] = p.Diagnostic
	}
	s.rt.mu.Lock()
	first := s.rt.states == nil
	prev := s.rt.states
	s.rt.states = cur
	s.rt.last, s.rt.lastAt = st, time.Now()
	logf := s.rt.pendingLog
	var evs []RoutingEvent
	keys := make([]string, 0, len(cur)+len(prev))
	for k := range cur {
		keys = append(keys, k)
	}
	for k := range prev {
		if _, ok := cur[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		from, to := prev[k], cur[k]
		if first || from == to {
			continue
		}
		if from == "" {
			from = "absent"
		}
		if to == "" {
			to = "gone"
		}
		proto, nb, _ := strings.Cut(k, " ")
		evs = append(evs, RoutingEvent{Time: now, Protocol: proto, Neighbor: nb, From: from, To: to, Reason: reason[k]})
	}
	s.rt.events = append(s.rt.events, evs...)
	if over := len(s.rt.events) - maxRoutingEvents; over > 0 {
		s.rt.events = slices.Clone(s.rt.events[over:])
	}
	s.rt.mu.Unlock()
	for _, e := range evs {
		msg := fmt.Sprintf("%s %s: %s → %s", strings.ToUpper(e.Protocol), e.Neighbor, e.From, e.To)
		if e.Reason != "" {
			msg += " (" + e.Reason + ")"
		}
		if logf != nil {
			logf(msg)
		}
		up := func(x string) bool { return x == "Established" || x == "Full" }
		if s.audit != nil && (e.Protocol == "bgp" || e.Protocol == "ospf" || e.Protocol == "ospf6") && up(e.From) != up(e.To) {
			_ = s.audit.Write(context.WithoutCancel(ctx), audit.Entry{Actor: audit.SystemActor, Action: "network.routing.neighbor", TargetType: e.Protocol + "_neighbor",
				TargetID: e.Neighbor, Result: audit.ResultSuccess, Details: map[string]any{"from": e.From, "to": e.To, "reason": e.Reason}})
		}
	}
}

// RoutingEvents returns the latest neighbor state changes, newest first.
func (s *Service) RoutingEvents(limit int) []RoutingEvent {
	s.rt.mu.Lock()
	defer s.rt.mu.Unlock()
	out := []RoutingEvent{}
	for i := len(s.rt.events) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		out = append(out, s.rt.events[i])
	}
	return out
}

// CachedRoutingStatus returns the watcher's last status if it is younger
// than maxAge, else polls.
func (s *Service) CachedRoutingStatus(ctx context.Context, maxAge time.Duration) (*RoutingStatus, error) {
	s.rt.mu.Lock()
	last, at := s.rt.last, s.rt.lastAt
	s.rt.mu.Unlock()
	if last != nil && time.Since(at) < maxAge {
		return last, nil
	}
	return s.RoutingStatus(ctx)
}

// WatchRouting polls FRR every 10 s while routing is on (every 2 s while a
// network change waits for confirmation), recording neighbor events.
func (s *Service) WatchRouting(ctx context.Context) {
	for {
		wait := 10 * time.Second
		st, err := s.agent.NetState(ctx)
		if err == nil {
			if st.Pending != nil {
				wait = 2 * time.Second
			}
			if st.Routing.Active && st.Routing.Managed {
				_, _ = s.RoutingStatus(ctx)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// RunningDelta returns the last frr-reload --test of the live file.
func (s *Service) runningDelta(ctx context.Context, st *agentapi.NetState) ReloadDelta {
	s.checkRunning(ctx, st, true)
	s.rt.mu.Lock()
	defer s.rt.mu.Unlock()
	d := s.rt.running
	if d.Add == nil {
		d = ReloadDelta{Add: []string{}, Delete: []string{}}
	}
	return d
}

// BGPNeighborsNow reads FRR's BGP neighbors through the agent alone (no
// database): the sessions' state, uptime and the prefixes sent and received.
// The standby node of a pair has no database, and still answers for its own
// sessions this way. A router without bgpd answers an error.
func BGPNeighborsNow(ctx context.Context, q interface {
	RoutingQuery(ctx context.Context, req agentapi.RoutingQueryRequest) (*agentapi.RoutingQueryResponse, error)
}) ([]BGPNeighbor, error) {
	res, err := q.RoutingQuery(ctx, agentapi.RoutingQueryRequest{Query: "bgp_neighbors"})
	if err != nil {
		return nil, err
	}
	n, err := parseBGPNeighbors(res.JSON)
	if err != nil {
		return nil, err
	}
	for i := range n {
		if n[i].State != "Established" {
			continue
		}
		pc, err := q.RoutingQuery(ctx, agentapi.RoutingQueryRequest{Query: "bgp_prefix_counts", Args: []string{n[i].Address}})
		if err != nil {
			continue
		}
		if c, err := parsePrefixCounts(pc.JSON); err == nil {
			n[i].Received = c
		}
	}
	return n, nil
}
