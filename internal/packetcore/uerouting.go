package packetcore

import (
	"context"
	"net/netip"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/network"
)

// UERouting says how EasyIMS reaches the UE IMS pools, as configured and as
// it is now: static routes on this host, or a BGP session where the core
// announces them. Requirement 3 of the sheet shows both.
type UERouting struct {
	Pools     []PoolRoute `json:"pools"`
	BGP       bool        `json:"bgp_configured" doc:"A BGP instance with at least one neighbor is configured"`
	ASN       uint32      `json:"asn,omitempty" required:"false" doc:"This host's AS number"`
	Neighbors []BGPPeer   `json:"neighbors" doc:"The configured BGP neighbors, with their live state when it is known"`
	LiveKnown bool        `json:"live_known" doc:"FRR's live state could be read"`
	CorePair  bool        `json:"core_pair" doc:"The linked core is a high-availability pair (from its manifest): only its active node announces the UE pools"`
	CorePeers []CorePeer  `json:"core_peers" doc:"The linked core's BGP speakers (from its manifest; empty without a link or from an older core)"`
}

// PoolRoute is one UE pool and the route that reaches it now.
type PoolRoute struct {
	Pool   string `json:"pool"`
	Source string `json:"source" enum:"static,learned,learned-with-fallback,firewall" doc:"How the pool is declared: static route, learned from OSPF/BGP, learned with a static fallback, or only named in the firewall's UE pools"`
	Static string `json:"static,omitempty" required:"false" doc:"The declared static route's next hop"`
	// Recursive: the fallback's next hop is resolved through the routing
	// table (network.Route.Recursive).
	Recursive bool   `json:"recursive,omitempty" required:"false" doc:"The fallback's next hop is resolved through the routing table (it follows that address to whichever node announces it)"`
	Live      string `json:"live" enum:"static,bgp,ospf,connected,other,none" doc:"What the main routing table has for the pool now"`
	Via       string `json:"via,omitempty" required:"false" doc:"The next hop of that route"`
	Learned   string `json:"learned,omitempty" required:"false" doc:"The prefix of the learned route that covers the pool"`
}

// BGPPeer is a configured BGP neighbor.
type BGPPeer struct {
	Address     string `json:"address"`
	RemoteASN   uint32 `json:"remote_asn"`
	Description string `json:"description,omitempty" required:"false"`
	State       string `json:"state,omitempty" required:"false" doc:"Established, Active, Connect... empty when the live state is unknown"`
	Received    int    `json:"received"`
	Accepted    int    `json:"accepted"`
	Shutdown    bool   `json:"shutdown"`
	CoreNode    string `json:"core_node,omitempty" required:"false" doc:"The linked core's node this neighbor is (a or b; empty: not a node of a pair, or not the core)"`
	CoreRole    string `json:"core_role,omitempty" required:"false" doc:"That node's role when the core's manifest was last read"`
}

// ueRouting builds the routing summary from the network model, the host's
// routing table and (when FRR runs) the live BGP state.
func (s *Service) ueRouting(ctx context.Context, ns *network.State, pools []string) UERouting {
	out := UERouting{Pools: []PoolRoute{}, Neighbors: []BGPPeer{}, CorePeers: []CorePeer{}}
	if c, ok, err := s.CoreRoutingView(ctx); err == nil && ok && c.AnnouncesBGP {
		out.CorePair = c.NextHopFloating || len(c.Peers) > 1
		out.CorePeers = append(out.CorePeers, c.Peers...)
	}
	var live *network.RoutingStatus
	if r := ns.Model.Routing; r != nil && r.BGP != nil && len(r.BGP.Neighbors) > 0 {
		out.BGP, out.ASN = true, r.BGP.ASN
		cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		if st, err := s.net.CachedRoutingStatus(cctx, 5*time.Second); err == nil && st.BGP != nil {
			live, out.LiveKnown = st, true
		}
		for _, n := range r.BGP.Neighbors {
			p := BGPPeer{Address: n.Address, RemoteASN: n.RemoteASN, Description: n.Description, Shutdown: n.Shutdown}
			for _, cp := range out.CorePeers {
				if cp.Address == n.Address {
					p.CoreNode, p.CoreRole = cp.Node, cp.Role
				}
			}
			if live != nil {
				for _, ln := range live.BGP.Neighbors {
					if ln.Address == n.Address {
						p.State, p.Received, p.Accepted = ln.State, ln.Received, ln.Accepted
					}
				}
			}
			out.Neighbors = append(out.Neighbors, p)
		}
	}
	declared := map[string]network.Route{}
	for _, r := range ns.Model.Routes {
		if r.Purpose == network.PurposeUEPool {
			declared[r.Destination] = r
		}
	}
	for _, pool := range pools {
		pr := PoolRoute{Pool: pool, Source: "firewall"}
		if r, ok := declared[pool]; ok {
			pr.Source = r.Source
			if pr.Source == "" {
				pr.Source = "static"
			}
			pr.Static, pr.Recursive = r.Gateway, r.Recursive
		}
		pr.Live, pr.Via, pr.Learned = liveRoute(pool, ns.Routes)
		out.Pools = append(out.Pools, pr)
	}
	return out
}

// liveRoute is the best main-table route covering the pool: what it was
// learned from, its next hop, and (for a route learned as a different
// prefix, e.g. an aggregate or a split) its destination.
func liveRoute(pool string, routes []agentapi.NetRoute) (kind, via, dst string) {
	pp, err := netip.ParsePrefix(pool)
	if err != nil {
		return "none", "", ""
	}
	target := pp.Masked().Addr().Next()
	best := -1
	var br agentapi.NetRoute
	for _, r := range routes {
		if r.Table != 0 && r.Table != 254 {
			continue
		}
		rp, err := netip.ParsePrefix(r.Destination)
		if err != nil || !rp.Contains(target) || rp.Bits() == 0 {
			continue
		}
		if rp.Bits() > best || rp.Bits() == best && r.Metric < br.Metric {
			best, br = rp.Bits(), r
		}
	}
	if best < 0 {
		return "none", "", ""
	}
	switch strings.ToLower(br.Protocol) {
	case "bgp":
		kind = "bgp"
	case "ospf":
		kind = "ospf"
	case "static", "boot", "zstatic":
		kind = "static"
	case "kernel":
		kind = "connected"
	default:
		kind = "other"
	}
	via = br.Gateway
	if via == "" {
		via = "dev " + br.Interface
	}
	if br.Destination != pool {
		dst = br.Destination
	}
	return kind, via, dst
}
