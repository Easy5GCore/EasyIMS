package api

// The packet core this IMS pair is linked to, as the High availability page
// shows it: the core's own nodes (a core can be a pair too), and each IMS
// node's BGP sessions to the core's speakers.
//
// Each IMS node reports its own FRR view. The standby has no database and no
// sign-in, so the active node asks it for a signed report (GET
// /ha/core-report, MAC under a key derived from the pair key) and puts both
// nodes' sessions in GET /ha/core. A single node answers with its own
// sessions only.

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/haendpoint"
	"github.com/paulmataruso/easyims/internal/hafiles"
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/version"
)

// haCoreReportPath is where a node serves its signed report (under
// /api/v1). haendpoint.FetchReport reads haendpoint.ReportPath, so the node
// answers there as well (see registerHACore).
const haCoreReportPath = "/ha/core-report"

// HACoreNeighbor is one BGP session of an IMS node, as its FRR reports it.
type HACoreNeighbor struct {
	Address    string `json:"address" doc:"The neighbor's address: a core node's BGP loopback"`
	RemoteAS   uint32 `json:"remote_as"`
	State      string `json:"state" doc:"Established, Active, Connect, OpenSent, OpenConfirm or Idle"`
	UpSeconds  int64  `json:"up_seconds" doc:"Seconds the session has been up (0 when it is not Established)"`
	Sent       int    `json:"sent" doc:"Prefixes this IMS node announces to the neighbor"`
	Received   int    `json:"received" doc:"Prefixes the neighbor announces to this IMS node"`
	ResetCause string `json:"reset_cause,omitempty" required:"false" doc:"Why the session last went down, as FRR reports it"`
}

// HAFileSync is a standby's file sync state (hafiles.Status).
type HAFileSync struct {
	Known   bool       `json:"known" doc:"False when this node has published no pass yet (an active node does not copy files)"`
	At      *time.Time `json:"at,omitempty" required:"false" doc:"The last pass"`
	LastOK  *time.Time `json:"last_ok,omitempty" required:"false" doc:"The last pass that succeeded"`
	OK      bool       `json:"ok"`
	Error   string     `json:"error,omitempty" required:"false"`
	Checked int        `json:"checked"`
	Written int        `json:"written"`
	Trashed int        `json:"trashed"`
	Refused []string   `json:"refused" doc:"Directory trees whose deletions the guard refused (too much would have vanished)"`
}

// fileSyncOf converts the published status.
func fileSyncOf(s hafiles.Status, ok bool) HAFileSync {
	out := HAFileSync{Refused: []string{}}
	if !ok {
		return out
	}
	out.Known, out.OK, out.Error, out.Checked, out.Written, out.Trashed = true, s.OK, s.Error, s.Checked, s.Written, s.Trashed
	if !s.At.IsZero() {
		t := s.At
		out.At = &t
	}
	if !s.LastOK.IsZero() {
		t := s.LastOK
		out.LastOK = &t
	}
	if s.Refused != nil {
		out.Refused = s.Refused
	}
	return out
}

// HACoreReport is what one IMS node sees (the signed answer of GET
// /ha/core-report).
type HACoreReport struct {
	Node      string           `json:"node" doc:"The reporting node: a or b"`
	At        time.Time        `json:"at" doc:"When the node read FRR"`
	Neighbors []HACoreNeighbor `json:"neighbors"`
	Error     string           `json:"error,omitempty" required:"false" doc:"Why the node could not read its sessions (FRR or BGP not running)"`
	Files     HAFileSync       `json:"files" doc:"The node's file sync state (what a standby copies from the active node)"`
	Version   string           `json:"version,omitempty" required:"false" doc:"The node's EasyIMS version"`
}

// HACoreReportSigned is the report with its MAC.
type HACoreReportSigned haendpoint.Signed

// coreReportMaxAge is how old a peer's report may be to be shown.
const coreReportMaxAge = 2 * time.Minute

// coreReporter reads this node's own report and fetches the peer's.
type coreReporter struct {
	d Deps
	// key reads the pair-derived key (the agent's HAEndpointKey).
	key func(ctx context.Context) ([]byte, error)
	// bgp reads this node's neighbors from FRR through the agent alone.
	bgp func(ctx context.Context) ([]network.BGPNeighbor, error)
	// files reads the file sync status.
	files func() (hafiles.Status, bool)
	// peerURL, when set, is where the peer's API answers (tests).
	peerURL string
	// fetch reads the peer's signed report (tests replace it).
	fetch func(ctx context.Context, base string, key []byte, out any) error

	mu   sync.Mutex
	k    []byte
	peer *HACoreReport
	perr error
	pat  time.Time
}

func newCoreReporter(d Deps) *coreReporter {
	r := &coreReporter{d: d, files: hafiles.ReadStatus, fetch: haendpoint.FetchReport}
	if d.Agent != nil {
		r.key = d.Agent.HAEndpointKey
		r.bgp = func(ctx context.Context) ([]network.BGPNeighbor, error) { return network.BGPNeighborsNow(ctx, d.Agent) }
	}
	return r
}

var errCoreNotPaired = errors.New("this node is not part of a high-availability pair")

func (r *coreReporter) pairKey(ctx context.Context) ([]byte, error) {
	r.mu.Lock()
	k := r.k
	r.mu.Unlock()
	if k != nil {
		return k, nil
	}
	if r.key == nil {
		return nil, errors.New("no agent")
	}
	k, err := r.key(ctx)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.k = k
	r.mu.Unlock()
	return k, nil
}

// local reads this node's sessions; it works on a single node too (the
// node id is then empty).
func (r *coreReporter) local(ctx context.Context) HACoreReport {
	rep := HACoreReport{At: time.Now().UTC(), Neighbors: []HACoreNeighbor{}, Version: version.Version}
	if mode, err := r.d.HA.Mode(); err == nil && mode.Paired {
		rep.Node = string(mode.Node.ID)
	}
	rep.Files = fileSyncOf(r.files())
	if r.bgp == nil {
		rep.Error = "this node cannot read FRR"
		return rep
	}
	ns, err := r.bgp(ctx)
	if err != nil {
		rep.Error = err.Error()
		return rep
	}
	for _, n := range ns {
		rep.Neighbors = append(rep.Neighbors, HACoreNeighbor{Address: n.Address, RemoteAS: n.RemoteAS, State: n.State,
			UpSeconds: n.UpMs / 1000, Sent: n.Sent, Received: n.Received, ResetCause: n.LastReset})
	}
	return rep
}

// signed is the local report with its MAC, for the peer (paired nodes only).
func (r *coreReporter) signed(ctx context.Context) (haendpoint.Signed, error) {
	if mode, err := r.d.HA.Mode(); err != nil || !mode.Paired {
		return haendpoint.Signed{}, errCoreNotPaired
	}
	key, err := r.pairKey(ctx)
	if err != nil {
		return haendpoint.Signed{}, err
	}
	return haendpoint.SignReport(key, r.local(ctx))
}

// peerBase is where the peer's API answers: its management address on this
// node's API port (both nodes install the same way).
func (r *coreReporter) peerBase() (base, node string, ok bool) {
	mode, err := r.d.HA.Mode()
	if err != nil || !mode.Paired || !mode.Node.Peer.Management.IsValid() {
		return "", "", false
	}
	if r.peerURL != "" {
		return r.peerURL, string(mode.Node.Peer.ID), true
	}
	_, port, err := net.SplitHostPort(r.d.Config.HTTP.Listen)
	if err != nil {
		return "", "", false
	}
	return "https://" + net.JoinHostPort(mode.Node.Peer.Management.String(), port), string(mode.Node.Peer.ID), true
}

// peerReport asks the peer for its report (kept for 5 s, so a page that
// polls does not call the peer on every refresh).
func (r *coreReporter) peerReport(ctx context.Context) (HACoreReport, error) {
	r.mu.Lock()
	if time.Since(r.pat) < 5*time.Second {
		rep, err := r.peer, r.perr
		r.mu.Unlock()
		if rep != nil {
			return *rep, err
		}
		return HACoreReport{}, err
	}
	r.mu.Unlock()
	base, node, ok := r.peerBase()
	if !ok {
		return HACoreReport{}, errCoreNotPaired
	}
	key, err := r.pairKey(ctx)
	var rep HACoreReport
	if err == nil {
		err = r.fetch(ctx, base, key, &rep)
		if errors.Is(err, haendpoint.ErrMAC) {
			r.mu.Lock()
			r.k = nil
			r.mu.Unlock()
		}
	}
	if err == nil && rep.Node != node {
		err = errors.New("the answer is not the peer's")
	}
	if err == nil && time.Since(rep.At) > coreReportMaxAge {
		err = errors.New("the peer's report is stale")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pat, r.perr = time.Now(), err
	if err != nil {
		r.peer = nil
		return HACoreReport{}, err
	}
	r.peer = &rep
	return rep, nil
}

// HACoreNode is one node of the linked core.
type HACoreNode struct {
	Node         string `json:"node" doc:"a or b on a core that is a pair; empty on a single core"`
	Hostname     string `json:"hostname,omitempty" required:"false"`
	Base         string `json:"base_url" doc:"The node's API address (link)"`
	Role         string `json:"role,omitempty" required:"false" doc:"The role in the core's last manifest: active or standby"`
	AnsweredLast bool   `json:"answered_last" doc:"This node answered the link's last call"`
	Serving      bool   `json:"serving" doc:"This is the core node serving (the active one; on a single core, the core)"`
	BGPAddress   string `json:"bgp_address,omitempty" required:"false" doc:"The node's BGP loopback: the neighbor address of the IMS nodes' sessions"`
}

// HACoreSession is one BGP session of an IMS node with a core speaker.
type HACoreSession struct {
	HACoreNeighbor
	CoreNode string `json:"core_node,omitempty" required:"false" doc:"The core node that owns the neighbor address, when the core's manifest says so (a or b)"`
}

// HACoreIMSNode is one IMS node's view of the core.
type HACoreIMSNode struct {
	Node     string          `json:"node" doc:"a or b; local on a single node"`
	Local    bool            `json:"local" doc:"The node that answered this request"`
	Reported bool            `json:"reported" doc:"False when the node could not be asked or could not read FRR: sessions is then empty and detail says why"`
	At       *time.Time      `json:"at,omitempty" required:"false" doc:"When the node read FRR"`
	Detail   string          `json:"detail,omitempty" required:"false"`
	Sessions []HACoreSession `json:"sessions"`
	Files    HAFileSync      `json:"files" doc:"This node's file sync (meaningful on the standby)"`
}

// HACoreBody is GET /ha/core.
type HACoreBody struct {
	Paired    bool            `json:"paired" doc:"This node is one node of an IMS pair"`
	Linked    bool            `json:"linked" doc:"EasyIMS is linked to a packet core"`
	CoreURL   string          `json:"core_url,omitempty" required:"false"`
	CoreUI    string          `json:"core_ui_url,omitempty" required:"false"`
	CorePair  bool            `json:"core_pair" doc:"The core is itself a high-availability pair (two nodes)"`
	CoreAS    uint32          `json:"core_asn,omitempty" required:"false" doc:"The core's BGP AS"`
	LastError string          `json:"last_error,omitempty" required:"false" doc:"Why the link's last call failed"`
	Core      []HACoreNode    `json:"core" doc:"The core's nodes, node a first (one entry for a single core; empty when not linked)"`
	Nodes     []HACoreIMSNode `json:"nodes" doc:"The IMS nodes' sessions, node a first (this node alone on a single node)"`
	// CorePairReport is the core's own pair report from its last manifest
	// read; the same shape as the pair this EasyIMS sends the core.
	CorePairReport   *corelink.Pair `json:"core_pair_report,omitempty" required:"false" doc:"The core's own pair report from its last manifest read: its nodes, roles, links and service addresses (absent when the core sent none, an older core or a single node)"`
	CorePairReportAt *time.Time     `json:"core_pair_report_at,omitempty" required:"false" doc:"When that report was read"`
}

func coreNodeView(node string, local bool, r *HACoreReport, why error, speakers map[string]string) HACoreIMSNode {
	v := HACoreIMSNode{Node: node, Local: local, Sessions: []HACoreSession{}, Files: HAFileSync{Refused: []string{}}}
	switch {
	case why != nil:
		v.Detail = "not reachable: " + why.Error()
		return v
	case r == nil:
		v.Detail = "no report"
		return v
	}
	v.At, v.Files = &r.At, r.Files
	if r.Error != "" {
		v.Detail = r.Error
		return v
	}
	v.Reported = true
	for _, n := range r.Neighbors {
		v.Sessions = append(v.Sessions, HACoreSession{HACoreNeighbor: n, CoreNode: speakers[n.Address]})
	}
	if len(v.Sessions) == 0 {
		v.Detail = "this node has no BGP neighbor"
	}
	return v
}

// coreBody builds GET /ha/core.
func (s *Server) coreBody(ctx context.Context) HACoreBody {
	out := HACoreBody{Core: []HACoreNode{}, Nodes: []HACoreIMSNode{}}
	mode, merr := s.d.HA.Mode()
	out.Paired = merr == nil && mode.Paired
	speakers := map[string]string{} // BGP address -> core node
	if s.d.CoreLink != nil {
		if l, err := s.d.CoreLink.Link(ctx); err == nil && l != nil {
			out.Linked, out.CoreURL, out.CoreUI, out.LastError = true, l.Base, l.CoreUI, l.LastError
			addr := map[string]string{}
			if s.d.PacketCore != nil {
				if rt, ok, err := s.d.PacketCore.CoreRoutingView(ctx); err == nil && ok {
					out.CoreAS = rt.ASN
					for _, p := range rt.Peers {
						speakers[p.Address] = p.Node
						if p.Node != "" {
							addr[p.Node] = p.Address
						}
					}
					if len(rt.Peers) == 1 && rt.Peers[0].Node == "" {
						addr[""] = rt.Peers[0].Address
					}
				}
			}
			for _, n := range l.Nodes {
				out.Core = append(out.Core, HACoreNode{Node: n.Node, Hostname: n.Hostname, Base: n.Base, Role: n.Role,
					AnsweredLast: n.Node == l.ActiveNode, Serving: n.Role == "active", BGPAddress: addr[n.Node]})
			}
			slices.SortFunc(out.Core, func(x, y HACoreNode) int { return strings.Compare(x.Node, y.Node) })
			out.CorePair = len(out.Core) > 1
			if p, at := s.d.CoreLink.CorePair(); p != nil {
				out.CorePairReport, out.CorePairReportAt = p, &at
			}
			if len(out.Core) == 0 {
				out.Core = append(out.Core, HACoreNode{Base: l.Base, AnsweredLast: l.LastError == "" && !l.LastContact.IsZero(), Serving: true, BGPAddress: addr[""]})
			}
		}
	}
	rep := s.haCore
	if rep == nil {
		rep = newCoreReporter(s.d)
	}
	local := rep.local(ctx)
	self := local.Node
	if !out.Paired {
		out.Nodes = []HACoreIMSNode{coreNodeView("local", true, &local, nil, speakers)}
		return out
	}
	peer, perr := rep.peerReport(ctx)
	views := []HACoreIMSNode{coreNodeView(self, true, &local, nil, speakers)}
	if perr != nil {
		views = append(views, coreNodeView(string(mode.Node.Peer.ID), false, nil, perr, speakers))
	} else {
		views = append(views, coreNodeView(string(mode.Node.Peer.ID), false, &peer, nil, speakers))
	}
	slices.SortFunc(views, func(x, y HACoreIMSNode) int { return strings.Compare(x.Node, y.Node) })
	out.Nodes = views
	return out
}

// HAFilesBody is GET /ha/files.
type HAFilesBody struct {
	Paired bool       `json:"paired"`
	Files  HAFileSync `json:"files"`
}

func (s *Server) registerHACore() {
	tags := []string{"high-availability"}
	type signedOut struct{ Body HACoreReportSigned }
	report := func(ctx context.Context) (*signedOut, error) {
		rep := s.haCore
		if rep == nil {
			rep = newCoreReporter(s.d)
		}
		r, err := rep.signed(ctx)
		if err != nil {
			if errors.Is(err, errCoreNotPaired) {
				return nil, huma.NewError(http.StatusNotFound, err.Error())
			}
			return nil, huma.NewError(http.StatusServiceUnavailable, err.Error())
		}
		return &signedOut{Body: HACoreReportSigned(r)}, nil
	}
	huma.Register(s.api, huma.Operation{OperationID: "getHACore", Method: http.MethodGet, Path: "/ha/core", Tags: tags,
		Summary: "The linked packet core and each IMS node's BGP sessions to it",
		Description: "The core's nodes (one, or two when the core is itself a pair): which answered the link last and which one serves, and each IMS node's own FRR view " +
			"of its BGP sessions with the core's speakers (state, uptime, prefixes sent and received, why a session went down), with each node's file sync state. " +
			"The peer's view is read from its signed report (GET /ha/core-report). A single node answers with its own sessions only. Needs ha.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HACoreBody }, error) {
			if _, err := require(ctx, auth.PermHARead); err != nil {
				return nil, err
			}
			return &struct{ Body HACoreBody }{Body: s.coreBody(ctx)}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "getHACoreReport", Method: http.MethodGet, Path: haCoreReportPath, Tags: tags,
		Summary: "This node's own view of its BGP sessions, signed for its peer (public)",
		Description: "Needs no sign-in; the standby serves it too. The BGP neighbors this node's FRR reports and its file sync state, with a MAC under a key both nodes " +
			"derive from the pair key. The active node reads its peer's report this way for GET /ha/core. A single node answers 404."},
		func(ctx context.Context, _ *struct{}) (*signedOut, error) { return report(ctx) })
	huma.Register(s.api, huma.Operation{OperationID: "getHAFiles", Method: http.MethodGet, Path: "/ha/files", Tags: tags,
		Summary: "This node's file sync state",
		Description: "The last pass of the standby's file sync (what it copies from the active node: the SMSC, MMSC and Asterisk databases, voicemail and MMS content): when, whether it " +
			"succeeded, what it checked, wrote and moved to the trash, and the trees whose deletions the guard refused. An active node publishes none (known=false). Needs ha.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body HAFilesBody }, error) {
			if _, err := require(ctx, auth.PermHARead); err != nil {
				return nil, err
			}
			st, ok := hafiles.ReadStatus()
			return &struct{ Body HAFilesBody }{Body: HAFilesBody{Paired: s.d.HA.Paired(), Files: fileSyncOf(st, ok)}}, nil
		})
}

// standbyCoreReport serves GET /api/v1/ha/core-report (and the path the
// fetcher reads) on the standby.
func (s *Server) standbyCoreReport(w http.ResponseWriter, req *http.Request, writeJSON func(http.ResponseWriter, any)) {
	rep := s.haCore
	if rep == nil {
		rep = newCoreReporter(s.d)
	}
	r, err := rep.signed(req.Context())
	if err != nil {
		if errors.Is(err, errCoreNotPaired) {
			writeProblem(w, problem(http.StatusNotFound, "ha.not_paired", err.Error()))
			return
		}
		writeProblem(w, problem(http.StatusServiceUnavailable, "ha.report", err.Error()))
		return
	}
	writeJSON(w, r)
}

// CorePair is this node's pair as the core link's heartbeat reports it
// (corelink.Service.HAPair): both nodes with their roles from the
// controller, their management, BGP loopback, transit and pair link (ha0)
// addresses from the node identity, this node's version and the peer's from its last signed report
// (empty when unknown). Nil on a single node or when the controller has
// published no status yet.
func (s *Server) CorePair(ctx context.Context) *corelink.Pair {
	mode, err := s.d.HA.Mode()
	if err != nil || !mode.Paired {
		return nil
	}
	n := mode.Node
	st, _, err := s.d.HA.ReadStatus()
	if err != nil {
		return nil
	}
	self := corelink.PairNode{ID: string(n.ID), Hostname: n.Hostname, Role: string(st.Role),
		Management: addrString(n.Management), BGPAddress: addrString(n.Loopback), Transit: addrString(n.Transit), Link: addrString(n.Link), Version: version.Version}
	peer := corelink.PairNode{ID: string(n.Peer.ID), Hostname: n.Peer.Hostname, Role: string(st.Peer.Role),
		Management: addrString(n.Peer.Management), BGPAddress: addrString(n.Peer.Loopback), Transit: addrString(n.Peer.Transit), Link: addrString(n.Peer.Link)}
	if st.Peer.Lost || peer.Role == "" {
		peer.Role = "unknown"
	}
	if s.haCore != nil {
		if rep, err := s.haCore.peerReport(ctx); err == nil {
			peer.Version = rep.Version
		}
	}
	service := pairService(st, &self, &peer)
	nodes := []corelink.PairNode{self, peer}
	slices.SortFunc(nodes, func(a, b corelink.PairNode) int { return strings.Compare(a.ID, b.ID) })
	return &corelink.Pair{Node: self.ID, Nodes: nodes, Health: pairHealth(st, time.Now()), Service: service}
}

// pairService returns the pair's floating service /32s (sorted, without
// duplicates, at most corelink.MaxPairService) and sets each node's Holds
// from the controller's routing view: this node holds them when its own
// announced cost is above 0, the peer when the walk shows it announcing
// them. Both stay nil while the routing view is not known.
func pairService(st ha.Status, self, peer *corelink.PairNode) []string {
	r := st.Routing
	var out []string
	for _, a := range r.Floating {
		if p, err := netip.ParseAddr(strings.TrimSpace(a)); err == nil {
			out = append(out, p.Unmap().String())
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > corelink.MaxPairService {
		out = out[:corelink.MaxPairService]
	}
	if r.Known {
		own, other := r.OwnCost > 0, r.PeerHolds
		self.Holds, peer.Holds = &own, &other
	}
	return out
}

// pairHeard is how recent a heartbeat must be for its path to count as up
// (the controller declares the peer lost after 3 s on both paths).
const pairHeard = 5 * time.Second

// pairHealth words the controller's status for the core: each heartbeat
// path up when heard within pairHeard, and the replication from the active
// node to the standby in step (the standby caught up or the same MariaDB
// position, and no re-seed pending). The lag is not measured: left out.
func pairHealth(st ha.Status, now time.Time) *corelink.PairHealth {
	heard := func(t time.Time) *bool {
		up := !t.IsZero() && now.Sub(t) < pairHeard
		return &up
	}
	h := &corelink.PairHealth{LinkUp: heard(st.Peer.SeenLink), HeartbeatUp: heard(st.Peer.SeenMgmt)}
	var standby, active ha.Role = "", ""
	switch {
	case st.Role == ha.RoleActive:
		h.ReplicationFrom, active, standby = st.Node, st.Role, st.Peer.Role
	case st.Peer.Role == ha.RoleActive:
		h.ReplicationFrom, active, standby = st.Peer.Node, st.Peer.Role, st.Role
	}
	if active == "" || st.Peer.Lost {
		return h
	}
	ok := standby == ha.RoleStandby && st.Peer.NeedReseed == 0 && st.NeedReseed == 0 && !st.Unseeded && !st.Peer.Unseeded
	if ok && st.Role == ha.RoleActive {
		ok = st.Peer.CaughtUp || (st.Position.MariaDB != "" && st.Position.MariaDB == st.Peer.Position.MariaDB)
	}
	h.ReplicationOK = &ok
	return h
}

func addrString(a interface {
	IsValid() bool
	String() string
}) string {
	if !a.IsValid() {
		return ""
	}
	return a.String()
}
