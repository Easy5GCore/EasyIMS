package api

// Switching any pair of the EasyCore cluster from this HA page's diagram.
// POST /ha/cluster/switchover makes the named node of the named pair
// active. EasyIMS's own pair (ims) is switched here, by this node's HA
// controller; every other pair is the packet core's to reach (it owns the
// cluster): the request goes to the core over the link (POST
// /link/cluster-switchover, link token, the core's pinned CA, the active
// core node), with the user, this host and a one-off nonce. The other way,
// a switchover of this pair asked for on another product's diagram reaches
// this node through the core: the core hands it over in its answer to the
// pair-state post (corelink RunPair) and RunCoreSwitch runs it with the
// same checks. Every hop is audited as ha.cluster_switchover.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/cluster"
	"github.com/paulmataruso/easyims/internal/corelink"
)

// switchoverCode is the problem code of every refused cluster switchover;
// switchoverAction its audit action.
const (
	switchoverCode   = "ha.cluster_switchover"
	switchoverAction = "ha.cluster_switchover"
)

// ClusterSwitchoverInput is POST /ha/cluster/switchover.
type ClusterSwitchoverInput struct {
	Body struct {
		Pair string `json:"pair" enum:"core,ims,epdg,dns" doc:"The pair to switch over: core (the packet core), ims (this EasyIMS pair), epdg or dns (EasyDNS)"`
		Node string `json:"node" enum:"a,b" doc:"The node to make active: it must be the pair's standby, heard, eligible and caught up"`
	}
}

// switchOutcome is a local switchover's result: the link code (started,
// already_active, not_active, refused, error), the HTTP status the API
// answers with and the reason.
type switchOutcome struct {
	Code   string
	Status int
	Reason string
}

func thisHost() string {
	h, _ := os.Hostname()
	return h
}

func nodeName(id string) string { return "Node " + strings.ToUpper(id) }

func orUnknownRole(r string) string {
	if r == "" {
		return "unknown"
	}
	return r
}

// peerNotReady is why the active node's peer cannot be made active ("" when
// it can), from this node's own status.
func peerNotReady(st ha.Status, target string) string {
	p, n := st.Peer, nodeName(target)
	switch {
	case st.Action != nil:
		return "an action is in progress on the active node (" + st.Action.Kind + "); try again"
	case p.Lost:
		return n + " is not heard by the active node: it cannot take over"
	case p.Role != ha.RoleStandby:
		return n + " is " + orUnknownRole(string(p.Role)) + ", not standby"
	case !p.Eligible:
		return n + " is not eligible to take over (health, routing or data)"
	case !p.CaughtUp:
		return n + " has not caught up with the active node's databases"
	}
	return ""
}

// switchLocal makes target (a or b) of this EasyIMS pair active: only the
// active node switches, to a peer that can take over.
func (s *Server) switchLocal(ctx context.Context, target string) switchOutcome {
	refused := func(status int, format string, a ...any) switchOutcome {
		return switchOutcome{Code: "refused", Status: status, Reason: fmt.Sprintf(format, a...)}
	}
	if target != "a" && target != "b" {
		return refused(http.StatusUnprocessableEntity, "unknown node %q: a or b", target)
	}
	mode, err := s.d.HA.Mode()
	if err != nil || !mode.Paired {
		return refused(http.StatusConflict, "this EasyIMS is a single node: there is nothing to switch")
	}
	st, fresh, err := s.d.HA.ReadStatus()
	if err != nil || !fresh {
		return switchOutcome{Code: "error", Status: http.StatusServiceUnavailable, Reason: "this node's HA controller is not publishing its status"}
	}
	self := string(mode.Node.ID)
	if st.Role != ha.RoleActive {
		if target == self && st.Role == ha.RolePromoting {
			return switchOutcome{Code: "already_active", Status: http.StatusOK, Reason: "already active"}
		}
		return switchOutcome{Code: "not_active", Status: http.StatusServiceUnavailable,
			Reason: fmt.Sprintf("this EasyIMS node (%s) is %s, not active: switch from the active node", nodeName(self), orUnknownRole(string(st.Role)))}
	}
	if target == self {
		return switchOutcome{Code: "already_active", Status: http.StatusOK, Reason: "already active"}
	}
	if why := peerNotReady(st, target); why != "" {
		return refused(http.StatusConflict, "%s", why)
	}
	res, err := s.d.HA.Switchover(ctx)
	if err != nil {
		if errors.Is(err, hactl.ErrNoController) {
			return switchOutcome{Code: "error", Status: http.StatusServiceUnavailable, Reason: "the HA controller is not running on this node (easyims-ha.service)"}
		}
		return switchOutcome{Code: "error", Status: http.StatusBadGateway, Reason: "the HA controller: " + err.Error()}
	}
	if !res.Accepted {
		return refused(http.StatusConflict, "the HA controller refused: %s", res.Reason)
	}
	return switchOutcome{Code: "started", Status: http.StatusOK, Reason: res.Reason}
}

func randomNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var errNotLinked = problem(http.StatusConflict, switchoverCode, "this EasyIMS is not linked to a packet core: only its own pair can be switched here")

// sendToCore posts a switchover to the core with the link's client
// (Server.coreSwitch replaces it in tests).
func (s *Server) sendToCore(ctx context.Context, in corelink.ClusterSwitchRequest) (*corelink.ClusterSwitchResult, error) {
	if s.coreSwitch != nil {
		return s.coreSwitch(ctx, in)
	}
	if s.d.CoreLink == nil {
		return nil, errNotLinked
	}
	c, _, err := s.d.CoreLink.Client(ctx)
	if err != nil {
		if errors.Is(err, corelink.ErrNotLinked) {
			return nil, errNotLinked
		}
		return nil, problem(http.StatusBadGateway, switchoverCode, "the packet core link: "+err.Error())
	}
	defer s.d.CoreLink.Done(c)
	return c.ClusterSwitchover(ctx, in)
}

// forwardSwitch hands a switchover of a pair the core reaches to the core.
func (s *Server) forwardSwitch(ctx context.Context, pair, node, user string) (*HASwitchoverResult, error) {
	res, err := s.sendToCore(ctx, corelink.ClusterSwitchRequest{Pair: pair, Node: node, User: user, Host: thisHost(),
		Nonce: randomNonce(), IssuedAt: time.Now().UTC()})
	if err == nil {
		return &HASwitchoverResult{Accepted: res.Accepted, Reason: res.Reason}, nil
	}
	var pd *ProblemDetails
	if errors.As(err, &pd) {
		return nil, pd
	}
	return nil, coreSwitchErr(err)
}

// coreSwitchErr maps the core's answer to this API's problem: a refusal
// (4xx) keeps its status and reason, except the link's own 401/403 (this
// user is signed in; the link is what failed) and a 404 that is not the
// core's refusal (an older core without the call); the rest is 502.
func coreSwitchErr(err error) error {
	var e *corelink.Error
	if errors.As(err, &e) {
		switch {
		case e.Status == http.StatusNotFound && e.Code != switchoverCode:
			return problem(http.StatusConflict, switchoverCode, "the packet core does not take switchovers over the link (an older version): switch the pair on its own HA page")
		case e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden:
			return problem(http.StatusBadGateway, switchoverCode, "the packet core refused the link: "+e.Detail)
		case e.Status >= 400 && e.Status < 500:
			return problem(e.Status, switchoverCode, "packet core: "+e.Detail)
		}
		return problem(http.StatusBadGateway, switchoverCode, fmt.Sprintf("packet core (%d): %s", e.Status, e.Detail))
	}
	return problem(http.StatusBadGateway, switchoverCode, "the packet core did not answer: "+err.Error())
}

// RunCoreSwitch runs a switchover of this pair that the core handed over
// (corelink.Service.Switchover): the same checks as POST
// /ha/cluster/switchover's, audited with the core's user and origin.
func (s *Server) RunCoreSwitch(ctx context.Context, cmd corelink.SwitchCommand) corelink.SwitchOutcome {
	o := s.switchLocal(ctx, cmd.Node)
	out := corelink.SwitchOutcome{Accepted: o.Code == "started", Code: o.Code, Reason: o.Reason}
	d := map[string]any{"pair": cluster.KindIMS, "node": cmd.Node, "user": cmd.User, "origin": cmd.Origin, "hop": "core link", "command": cmd.ID,
		"accepted": out.Accepted, "reason": out.Reason}
	var err error
	if o.Code != "started" && o.Code != "already_active" {
		err = errors.New(o.Reason)
	}
	s.auditWrite(ctx, audit.Entry{Actor: audit.Actor{Type: "system", Name: "packet core link"}, Action: switchoverAction, TargetType: "ha",
		TargetID: cluster.KindIMS + "/" + cmd.Node, Result: resultOf(err), Error: errText(err), Details: d})
	return out
}

// ------------------------------------------------------------ availability

// localSwitch is whether this node can switch its own pair now.
func (s *Server) localSwitch() cluster.Switch {
	mode, err := s.d.HA.Mode()
	if err != nil || !mode.Paired {
		return cluster.NoSwitch(cluster.SwitchSingle)
	}
	st, fresh, err := s.d.HA.ReadStatus()
	if err != nil || !fresh {
		return cluster.NoSwitch("HA Controller Not Answering")
	}
	if st.Role != ha.RoleActive {
		return cluster.NoSwitch(cluster.SwitchStandby)
	}
	return cluster.CanSwitch()
}

// coreState is how the core's model was read.
type coreState int

const (
	coreNotLinked coreState = iota // no link: no model
	coreLive                       // read live from the core now
	coreKept                       // the last model the link kept, or none
	coreOld                        // the core sends no cluster view (an older core)
)

// annotateSwitch sets every pair's switch for this node: its own pair from
// its controller, the others the core's own verdict while the core answers.
func annotateSwitch(m *cluster.Model, cs coreState, local cluster.Switch) {
	for i := range m.Pairs {
		p := &m.Pairs[i]
		switch {
		case p.Kind == cluster.KindIMS:
			p.Switch = local
		case p.State == "absent":
			p.Switch = cluster.NoSwitch(cluster.SwitchAbsent)
		case cs == coreNotLinked:
			p.Switch = cluster.NoSwitch("Packet Core Not Linked")
		case cs == coreOld:
			p.Switch = cluster.NoSwitch("Packet Core Too Old To Switch")
		case cs != coreLive:
			p.Switch = cluster.NoSwitch("Packet Core Not Answering")
		case !p.Switch.Available && p.Switch.Reason == "":
			p.Switch = cluster.NoSwitch("Packet Core Too Old To Switch")
		}
	}
}

// noSwitchHere marks every pair as not switchable from this node.
func noSwitchHere(m *cluster.Model, reason string) {
	for i := range m.Pairs {
		m.Pairs[i].Switch = cluster.NoSwitch(reason)
	}
}

// ------------------------------------------------------------ operation

func (s *Server) registerClusterSwitchover() {
	type swOut struct{ Body HASwitchoverResult }
	huma.Register(s.api, huma.Operation{OperationID: "switchoverHACluster", Method: http.MethodPost, Path: "/ha/cluster/switchover", Tags: []string{"high-availability"},
		Summary: "Make a node of any pair of the cluster active",
		Description: "Switches the named pair (core, ims, epdg or dns) over so that the named node becomes active: the pair's active node checks that the node is its " +
			"standby, heard, eligible and caught up, and releases; the standby promotes. This EasyIMS pair (ims) is switched by this node's HA controller; every other " +
			"pair through the linked packet core, which reaches them all (POST /link/cluster-switchover on the core, with the link token). GET /ha/cluster says per pair " +
			"whether this node can (switch.available). The node already active answers 200 with accepted false and the reason \"already active\"; any other refusal is " +
			"a problem with the code ha.cluster_switchover that says why. Audited as ha.cluster_switchover. Needs ha.write (admin role only)."},
		func(ctx context.Context, in *ClusterSwitchoverInput) (*swOut, error) {
			p, err := require(ctx, auth.PermHAWrite)
			if err != nil {
				return nil, err
			}
			pair, node := in.Body.Pair, in.Body.Node
			hop := "core link"
			var res *HASwitchoverResult
			if pair == cluster.KindIMS {
				hop = "local"
				o := s.switchLocal(ctx, node)
				switch o.Code {
				case "started":
					res = &HASwitchoverResult{Accepted: true, Reason: o.Reason}
				case "already_active":
					res = &HASwitchoverResult{Accepted: false, Reason: "already active"}
				default:
					err = problem(o.Status, switchoverCode, o.Reason)
				}
			} else {
				res, err = s.forwardSwitch(ctx, pair, node, p.Username)
			}
			d := map[string]any{"pair": pair, "node": node, "user": p.Username, "origin": "EasyIMS " + thisHost(), "hop": hop}
			if res != nil {
				d["accepted"], d["reason"] = res.Accepted, res.Reason
			}
			s.auditWrite(ctx, audit.Entry{Action: switchoverAction, TargetType: "ha", TargetID: pair + "/" + node, Result: resultOf(err), Error: errText(err), Details: d})
			if err != nil {
				return nil, err
			}
			return &swOut{Body: *res}, nil
		})
}
