package api

// The EasyCore cluster view on this HA page: GET /ha/cluster answers the
// cluster model (schema easycore.cluster/v1, the same JSON as the packet
// core's own GET /ha/cluster) so every UI of the stack draws the same
// diagram. The packet core builds the whole model and sends it in its link
// manifest; this EasyIMS replaces only its own pair (kind ims) with this
// node's view of now. The standby has no database and no link, so it reads
// the active node's answer from its signed report (GET
// /ha/cluster-report) and serves it without a sign-in.

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/cluster"
	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/haendpoint"
	"github.com/paulmataruso/easyims/internal/version"
)

// clusterReportPath is the active node's signed cluster view, for its standby.
const clusterReportPath = "/api/v1/ha/cluster-report"

// clusterTTL is how long the core's model is kept: pages poll every 3 s and
// the standby asks through the active node.
const clusterTTL = 3 * time.Second

// HAClusterReport is the active node's cluster view, signed for its standby.
type HAClusterReport struct {
	Node string        `json:"node" doc:"The reporting node: a or b"`
	At   time.Time     `json:"at"`
	Body cluster.Model `json:"body"`
}

// HAClusterReportSigned is HAClusterReport with its MAC.
type HAClusterReportSigned haendpoint.Signed

type clusterCache struct {
	mu      sync.Mutex
	core    *cluster.Model
	reason  string
	state   coreState
	at      time.Time
	peer    *cluster.Model
	peerErr error
	peerAt  time.Time
}

var clusters clusterCache

// clusterProducts names the products of the pairs the core builds.
var clusterProducts = map[string]string{
	cluster.KindCore: "EasyOpen5GS", cluster.KindIMS: "EasyIMS", cluster.KindEPDG: "EasyCore-ePDG", cluster.KindDNS: "EasyDNS",
}

// localIMS is what this node knows of its own pair.
type localIMS struct {
	// Pair is the heartbeat's status.pair; nil on a single node or when the
	// controller has published no status yet.
	Pair   *corelink.Pair
	Paired bool
	// Node is this node's identity in its pair (zero on a single node).
	Node hanode.Node
	// Hostname is this host's name (a single node's).
	Hostname string
	// Single is a single node's addresses (from its network model).
	Single singleIdent
	// PeerSeen is when the peer was last heard (zero: never or unknown).
	PeerSeen time.Time
	Now      time.Time
}

// buildLocalIMS words this node's own pair with the core's rules (the core
// builds its copy from the same heartbeat): degraded when no node is active
// or the heartbeat or the replication is down, else ok; plus what only this
// node knows: each node's transit and pair-link addresses, that this node
// answers and whether the peer is heard.
func buildLocalIMS(in localIMS) cluster.Pair {
	now := in.Now.UTC()
	p := cluster.Pair{Kind: cluster.KindIMS, Product: "EasyIMS", Source: "local", At: &now}
	if !in.Paired {
		p.Name = in.Hostname
		p.Active = "a"
		p.Nodes = []cluster.Node{{ID: "a", Hostname: in.Hostname, Management: in.Single.Management, Transit: in.Single.Transit,
			Loopback: in.Single.Loopback, Role: "single", Version: version.Version, Answering: cluster.Bool(true), LastHeard: &now}}
		for _, a := range in.Single.Service {
			p.Floating = append(p.Floating, cluster.Address{Address: a, Purpose: "ims", Holder: "a"})
		}
		p.State = "ok"
		p.Normalize()
		return p
	}
	p.Paired = true
	self, peer := in.Node.ID, in.Node.Peer.ID
	ident := func(id hanode.ID) (transit, link string) {
		switch id {
		case self:
			return addrString(in.Node.Transit), addrString(in.Node.Link)
		case peer:
			return addrString(in.Node.Peer.Transit), addrString(in.Node.Peer.Link)
		}
		return "", ""
	}
	pr := in.Pair
	if pr == nil {
		// The controller has published no status yet: the identity alone.
		for _, n := range []struct {
			id hanode.ID
			h  string
			m  string
			l  string
		}{
			{self, in.Node.Hostname, addrString(in.Node.Management), addrString(in.Node.Loopback)},
			{peer, in.Node.Peer.Hostname, addrString(in.Node.Peer.Management), addrString(in.Node.Peer.Loopback)},
		} {
			tr, lk := ident(n.id)
			cn := cluster.Node{ID: string(n.id), Hostname: n.h, Management: n.m, Loopback: n.l, Transit: tr, Link: lk, Role: "unknown"}
			if n.id == self {
				cn.Version, cn.Answering, cn.LastHeard = version.Version, cluster.Bool(true), &now
			}
			p.Nodes = append(p.Nodes, cn)
		}
		p.Normalize()
		p.Name = firstHostname(p.Nodes)
		p.State, p.Reason = "unknown", "this node's HA controller has not published its status yet"
		return p
	}
	var heard *bool
	if h := pr.Health; h != nil {
		heard = h.HeartbeatUp
	}
	holder := ""
	for _, n := range pr.Nodes {
		cn := cluster.Node{ID: n.ID, Hostname: n.Hostname, Management: n.Management, Loopback: n.BGPAddress, Role: n.Role, Version: n.Version}
		cn.Transit, cn.Link = ident(hanode.ID(n.ID))
		if cn.Role == "" {
			cn.Role = "unknown"
		}
		if cn.Role == "active" {
			p.Active = cn.ID
		}
		if n.Holds != nil && *n.Holds {
			holder = cn.ID
		}
		if n.ID == pr.Node {
			cn.Answering, cn.LastHeard = cluster.Bool(true), &now
		} else {
			cn.Answering = heard
			if !in.PeerSeen.IsZero() {
				seen := in.PeerSeen.UTC()
				cn.LastHeard = &seen
			}
		}
		p.Nodes = append(p.Nodes, cn)
	}
	if holder == "" {
		holder = p.Active
	}
	for _, a := range pr.Service {
		p.Floating = append(p.Floating, cluster.Address{Address: a, Purpose: "ims", Holder: holder})
	}
	if h := pr.Health; h != nil {
		p.Health = &cluster.Health{LinkUp: h.LinkUp, HeartbeatUp: h.HeartbeatUp, ReplicationOK: h.ReplicationOK, ReplicationLagSeconds: h.ReplicationLag}
		if !in.PeerSeen.IsZero() {
			seen := in.PeerSeen.UTC()
			p.Health.LastPulse = &seen
		}
	}
	p.Normalize()
	p.Name = firstHostname(p.Nodes)
	switch {
	case p.Active == "":
		p.State, p.Degraded, p.Reason = "degraded", true, "no EasyIMS node reports itself active"
	case p.Health != nil && ((p.Health.HeartbeatUp != nil && !*p.Health.HeartbeatUp) || (p.Health.ReplicationOK != nil && !*p.Health.ReplicationOK)):
		p.State, p.Degraded, p.Reason = "degraded", true, "the EasyIMS nodes do not hear each other, or its standby does not follow"
	default:
		p.State = "ok"
	}
	return p
}

func firstHostname(nodes []cluster.Node) string {
	for _, n := range nodes {
		if n.Hostname != "" {
			return n.Hostname
		}
	}
	return ""
}

// assembleCluster puts own in the core's model (its schema, time and
// reporter kept; only the ims pair is replaced, appended when missing). A
// nil core model gives the fallback: the four pairs, the other three
// unknown with the reason.
func assembleCluster(core *cluster.Model, reason string, own cluster.Pair, now time.Time) cluster.Model {
	if core == nil {
		m := cluster.Model{SchemaID: cluster.Schema, At: now.UTC(), Pairs: []cluster.Pair{}}
		for _, k := range cluster.Kinds {
			if k == cluster.KindIMS {
				m.Pairs = append(m.Pairs, own)
				continue
			}
			p := cluster.Pair{Kind: k, Product: clusterProducts[k], State: "unknown", Source: "none", Reason: reason}
			p.Normalize()
			m.Pairs = append(m.Pairs, p)
		}
		m.NormalizeBGP()
		return m
	}
	m := *core
	if m.SchemaID == "" {
		m.SchemaID = cluster.Schema
	}
	m.Pairs = append([]cluster.Pair{}, core.Pairs...)
	replaced := false
	for i := range m.Pairs {
		if m.Pairs[i].Kind == cluster.KindIMS {
			m.Pairs[i], replaced = own, true
		}
	}
	if !replaced {
		m.Pairs = append(m.Pairs, own)
	}
	for i := range m.Pairs {
		m.Pairs[i].Normalize()
	}
	m.BGP = append([]cluster.BGPSession{}, core.BGP...)
	return m
}

// localIMSNow reads this node's own pair now.
func (s *Server) localIMSNow(ctx context.Context) cluster.Pair {
	in := localIMS{Now: time.Now()}
	if mode, err := s.d.HA.Mode(); err == nil && mode.Paired {
		in.Paired, in.Node = true, mode.Node
		if st, _, err := s.d.HA.ReadStatus(); err == nil {
			in.PeerSeen = latestSeen(st)
			in.Pair = s.CorePair(ctx)
		}
	}
	if !in.Paired {
		in.Hostname, _ = os.Hostname()
		in.Single = s.singleIdentNow(ctx)
	}
	return buildLocalIMS(in)
}

func latestSeen(st ha.Status) time.Time {
	if st.Peer.SeenMgmt.After(st.Peer.SeenLink) {
		return st.Peer.SeenMgmt
	}
	return st.Peer.SeenLink
}

// coreCluster reads the core's model: live from its manifest (kept
// clusterTTL), else the last one kept by the link. The reason says why
// there is none; the state how it was read (a switch goes through the core
// only while it answers).
func (s *Server) coreCluster(ctx context.Context) (*cluster.Model, string, coreState) {
	clusters.mu.Lock()
	if !clusters.at.IsZero() && time.Since(clusters.at) < clusterTTL {
		m, r, st := clusters.core, clusters.reason, clusters.state
		clusters.mu.Unlock()
		return m, r, st
	}
	clusters.mu.Unlock()
	m, reason, st := s.readCoreCluster(ctx)
	clusters.mu.Lock()
	clusters.core, clusters.reason, clusters.state, clusters.at = m, reason, st, time.Now()
	clusters.mu.Unlock()
	return m, reason, st
}

func (s *Server) readCoreCluster(ctx context.Context) (*cluster.Model, string, coreState) {
	if s.d.CoreLink == nil {
		return nil, "this EasyIMS is not linked to a packet core", coreNotLinked
	}
	kept := func(err error) (*cluster.Model, string, coreState) {
		if m, _ := s.d.CoreLink.Cluster(); m != nil {
			return m, "", coreKept
		}
		return nil, "the core's cluster view could not be read: " + err.Error(), coreKept
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	c, _, err := s.d.CoreLink.Client(cctx)
	if err != nil {
		if errors.Is(err, corelink.ErrNotLinked) {
			return nil, "this EasyIMS is not linked to a packet core", coreNotLinked
		}
		return kept(err)
	}
	info, err := c.Manifest(cctx)
	s.d.CoreLink.Done(c)
	if err != nil {
		return kept(err)
	}
	if info.Cluster == nil {
		return nil, "the core does not publish the cluster view (older version)", coreOld
	}
	return info.Cluster, "", coreLive
}

// clusterNow is the answer on the active (or a single) node, with each
// pair's switch for this node.
func (s *Server) clusterNow(ctx context.Context) cluster.Model {
	core, reason, st := s.coreCluster(ctx)
	m := assembleCluster(core, reason, s.localIMSNow(ctx), time.Now())
	annotateSwitch(&m, st, s.localSwitch())
	return m
}

// peerCluster reads the active node's cluster view on the standby (kept clusterTTL).
func (s *Server) peerCluster(ctx context.Context) (cluster.Model, error) {
	clusters.mu.Lock()
	if time.Since(clusters.peerAt) < clusterTTL {
		m, err := clusters.peer, clusters.peerErr
		clusters.mu.Unlock()
		if m != nil {
			return *m, nil
		}
		return cluster.Model{}, err
	}
	clusters.mu.Unlock()
	rep := s.haCore
	if rep == nil {
		rep = newCoreReporter(s.d)
	}
	base, node, ok := rep.peerBase()
	var out HAClusterReport
	err := errCoreNotPaired
	if ok {
		var key []byte
		if key, err = rep.pairKey(ctx); err == nil {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err = haendpoint.FetchReportAt(cctx, base, clusterReportPath, key, &out)
			cancel()
		}
	}
	if err == nil && out.Node != node {
		err = errors.New("the answer is not the peer's")
	}
	if err == nil && time.Since(out.At) > coreReportMaxAge {
		err = errors.New("the peer's report is stale")
	}
	clusters.mu.Lock()
	defer clusters.mu.Unlock()
	clusters.peerAt, clusters.peerErr, clusters.peer = time.Now(), err, nil
	if err != nil {
		return cluster.Model{}, err
	}
	clusters.peer = &out.Body
	return out.Body, nil
}

// standbyCluster serves GET /api/v1/ha/cluster on the standby: the active
// node's view, with this node's own pair of now in place of the active
// node's copy of it.
// It serves no signed-in API, so no pair can be switched from it.
func (s *Server) standbyCluster(w http.ResponseWriter, req *http.Request, writeJSON func(http.ResponseWriter, any)) {
	own := s.localIMSNow(req.Context())
	m, err := s.peerCluster(req.Context())
	var out cluster.Model
	if err != nil {
		out = assembleCluster(nil, "the active node's cluster view could not be read: "+strings.TrimSpace(err.Error()), own, time.Now())
	} else {
		out = assembleCluster(&m, "", own, time.Now())
	}
	noSwitchHere(&out, cluster.SwitchStandby)
	writeJSON(w, out)
}

// registerHACluster serves GET /ha/cluster and the active node's
// GET /ha/cluster-report.
func (s *Server) registerHACluster() {
	huma.Register(s.api, huma.Operation{OperationID: "getHACluster", Method: http.MethodGet, Path: "/ha/cluster", Tags: []string{"high-availability"},
		Summary: "The EasyCore cluster: every pair of the stack in one model (easycore.cluster/v1)",
		Description: "Always four pairs in the order core, ims, epdg, dns, each with its nodes, floating addresses and health, in the same JSON as the packet core's own " +
			"GET /ha/cluster. The core, ePDG and EasyDNS pairs come from the linked core's model (it sends it in its link manifest, read live and kept 3 s; the " +
			"last one read is used when the core does not answer). The ims pair is this node's own view of now (source local), not the core's copy of it. " +
			"Without a link, with a core that sends no cluster view, or when it cannot be read, the other three pairs are unknown (source none) with the reason; " +
			"lists are never null. Per pair, switch says whether this node can switch it over now (POST /ha/cluster/switchover): the ims pair by this node's HA " +
			"controller, the others through the core while it answers live (the core's own verdict). Needs ha.read; the standby serves it without a sign-in, read from the active node's signed report."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body cluster.Model }, error) {
			if _, err := require(ctx, auth.PermHARead); err != nil {
				return nil, err
			}
			return &struct{ Body cluster.Model }{Body: s.clusterNow(ctx)}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "getHAClusterReport", Method: http.MethodGet, Path: "/ha/cluster-report", Tags: []string{"high-availability"},
		Summary: "The active node's cluster view, signed for its standby (public)",
		Description: "Needs no sign-in; only the active node serves it (the standby has no link). GET /ha/cluster's answer with a MAC under a key both nodes " +
			"derive from the pair key: the standby reads it so its page draws the same diagram. A single node answers 404."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HAClusterReportSigned }, error) {
			rep := s.haCore
			if rep == nil {
				rep = newCoreReporter(s.d)
			}
			mode, err := s.d.HA.Mode()
			if err != nil || !mode.Paired {
				return nil, huma.NewError(http.StatusNotFound, errCoreNotPaired.Error())
			}
			key, err := rep.pairKey(ctx)
			if err != nil {
				return nil, huma.NewError(http.StatusServiceUnavailable, err.Error())
			}
			sg, err := haendpoint.SignReport(key, HAClusterReport{Node: string(mode.Node.ID), At: time.Now().UTC(), Body: s.clusterNow(ctx)})
			if err != nil {
				return nil, huma.NewError(http.StatusServiceUnavailable, err.Error())
			}
			return &struct{ Body HAClusterReportSigned }{Body: HAClusterReportSigned(sg)}, nil
		})
}
