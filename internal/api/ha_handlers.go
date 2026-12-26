package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
)

// HARoleInfo is GET /ha/role: public, so the standby page, the links and
// other clients can find the active node without signing in.
type HARoleInfo struct {
	Paired         bool   `json:"paired" doc:"True when this host is one node of a high-availability pair (it has a node identity). A single node answers false and the rest is empty."`
	Node           string `json:"node" doc:"This node's id in the pair: a or b."`
	Role           string `json:"role" doc:"active, standby, promoting, demoting or fault; unknown when the controller's status is missing or older than five seconds (a node in that state is treated as not active)."`
	Term           uint64 `json:"term" doc:"The pair's term: raised by every promotion."`
	PeerManagement string `json:"peer_management" doc:"The other node's management address (its web UI and API), where the active node is when this one is standby."`
	// The answer to a node that is leaving the pair (ha leave): whether this
	// node still counts it as its peer, and whether it hears it.
	PeerWireGuardKey  string `json:"peer_wireguard_key,omitempty" doc:"The WireGuard public key this node accepts from its peer (public; never the private key). A node that leaves the pair compares it with its own: another key means this node replaced it."`
	PeerLost          bool   `json:"peer_lost" doc:"True when this node's controller hears its peer on neither heartbeat path (false when the status is stale)."`
	PeerSilentSeconds *int64 `json:"peer_silent_seconds,omitempty" doc:"Seconds since this node's controller last heard its peer on either path; absent when it never did since it started, or the status is stale."`
}

// HAStatusBody is GET /ha/status.
type HAStatusBody struct {
	Paired bool      `json:"paired" doc:"False on a single node: there is no status."`
	Stale  bool      `json:"stale" doc:"True when the controller did not answer and the status is the last one it published (or none): the figures may be old."`
	Detail string    `json:"detail,omitempty" doc:"Why the status is missing or stale."`
	Status ha.Status `json:"status" doc:"This node's own view, including what it last heard from its peer."`
}

// HASwitchoverResult is POST /ha/switchover.
type HASwitchoverResult struct {
	Accepted bool   `json:"accepted" doc:"True when the controller started the switchover. The standby takes over within seconds; follow it on GET /ha/status."`
	Reason   string `json:"reason" doc:"Why a switchover was refused (peer not caught up or not eligible, not active...), or a note when accepted."`
}

// HAMaintenanceInput is POST /ha/maintenance.
type HAMaintenanceInput struct {
	On bool `json:"on" doc:"True: no automatic failover and no promotion while you work on the pair (upgrades). False: back to normal."`
	// Reason is kept in the audit log (the History tab shows it).
	Reason string `json:"reason,omitempty" required:"false" maxLength:"200" doc:"Why (kept in the audit log with the change; the High availability page shows it while maintenance is on)"`
	// Force also clears the installer's marker.
	Force bool `json:"force,omitempty" required:"false" doc:"With on=false: also clear the marker a stuck upgrade left (the installer holds the pair in maintenance mode and lifts it at its end; an install that died leaves the marker behind). Without it the marker stays and the next install lifts the mode at its end"`
}

// haStatusBody builds GET /ha/status for a node (shared with the standby API).
func haStatusBody(ctx context.Context, c hactl.Control) HAStatusBody {
	if !c.Paired() {
		return HAStatusBody{}
	}
	st, stale, err := c.Status(ctx)
	b := HAStatusBody{Paired: true, Stale: stale, Status: st}
	if err != nil {
		b.Stale, b.Detail = true, err.Error()
	} else if stale {
		b.Detail = "the controller is not publishing a status; this is the last one"
	}
	return b
}

func haRoleInfo(c hactl.Control) HARoleInfo {
	r := c.Role()
	return HARoleInfo{Paired: r.Paired, Node: r.Node, Role: r.Role, Term: r.Term, PeerManagement: r.PeerManagement,
		PeerWireGuardKey: r.PeerWireGuardKey, PeerLost: r.PeerLost, PeerSilentSeconds: r.PeerSilentSeconds}
}

// haErr maps a controller error to an HTTP error.
func haErr(err error) error {
	if errors.Is(err, hactl.ErrNoController) {
		return huma.Error503ServiceUnavailable("the HA controller is not running on this node (easyims-ha.service)")
	}
	return huma.Error502BadGateway(err.Error())
}

func (s *Server) registerHA() {
	tags := []string{"high-availability"}
	type roleOut struct{ Body HARoleInfo }
	type statusOut struct{ Body HAStatusBody }
	type swOut struct{ Body HASwitchoverResult }
	ctl := func() hactl.Control { return s.d.HA }

	huma.Register(s.api, huma.Operation{OperationID: "getHARole", Method: http.MethodGet, Path: "/ha/role", Tags: tags,
		Summary: "This node's role in its high-availability pair (public)",
		Description: "Needs no sign-in. A single node answers paired=false. On a pair the answer comes from the controller's published status; " +
			"a missing or stale status reads as role unknown (not active). The standby's web UI and API clients that store both node addresses use it to find the active node."},
		func(ctx context.Context, _ *struct{}) (*roleOut, error) {
			return &roleOut{Body: haRoleInfo(ctl())}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "getHAStatus", Method: http.MethodGet, Path: "/ha/status", Tags: tags,
		Summary: "This node's high-availability status, with its view of the peer",
		Description: "Role, term and floating cost, data term, this node's OSPF reading (attached to the upstream router, DR, who holds the floating addresses, exclusive), eligibility, " +
			"the action in progress, health and failing units, the watchdog, alerts, heartbeats per path, replication position, maintenance mode and the last transition with its reason. " +
			"The standby serves the same answer read-only without a sign-in (it holds no secrets). Needs ha.read."},
		func(ctx context.Context, _ *struct{}) (*statusOut, error) {
			if _, err := require(ctx, auth.PermHARead); err != nil {
				return nil, err
			}
			return &statusOut{Body: haStatusBody(ctx, ctl())}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "switchoverHA", Method: http.MethodPost, Path: "/ha/switchover", Tags: tags,
		Summary: "Switch the pair over to the other node",
		Description: "Asks the controller for a planned switchover: this active node releases (the IMS services stop, the service addresses move) and the standby takes over once it is eligible and exclusive. " +
			"Allowed in maintenance mode. Calls in progress end; phones re-register on the new node. Audited as ha.switchover. Needs ha.write (admin role only)."},
		func(ctx context.Context, _ *struct{}) (*swOut, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			res, err := ctl().Switchover(ctx)
			d := map[string]any{"accepted": res.Accepted, "reason": res.Reason}
			s.auditWrite(ctx, audit.Entry{Action: "ha.switchover", TargetType: "ha", Result: resultOf(err), Error: errText(err), Details: d})
			if err != nil {
				return nil, haErr(err)
			}
			return &swOut{Body: HASwitchoverResult{Accepted: res.Accepted, Reason: res.Reason}}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "setHAMaintenance", Method: http.MethodPost, Path: "/ha/maintenance", Tags: tags,
		Summary:     "Turn maintenance mode on or off",
		Description: "In maintenance mode the controller makes no automatic failover decisions (the pair is being upgraded). Audited as ha.maintenance. With on=false and force=true it also clears the marker a stuck installer left (/var/lib/easyims/ha-maintenance-by-install), which otherwise needs a unix-socket curl. Needs ha.write (admin role only)."},
		func(ctx context.Context, in *struct{ Body HAMaintenanceInput }) (*statusOut, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			if in.Body.Force && in.Body.On {
				return nil, huma.Error422UnprocessableEntity("force clears a stuck installer marker: it goes with on=false")
			}
			st, err := ctl().Maintenance(ctx, in.Body.On)
			d := map[string]any{"on": in.Body.On, "reason": in.Body.Reason, "force": in.Body.Force}
			if err == nil && in.Body.Force {
				// The installer's marker, through the root agent.
				if s.d.Agent == nil {
					err = errors.New("the agent is not available to clear the installer's marker")
				} else {
					d["marker_cleared"], err = s.d.Agent.HAMaintenanceMarkerClear(ctx)
				}
			}
			s.auditWrite(ctx, audit.Entry{Action: "ha.maintenance", TargetType: "ha", Result: resultOf(err), Error: errText(err), Details: d})
			if err != nil {
				return nil, haErr(err)
			}
			return &statusOut{Body: HAStatusBody{Paired: true, Status: st}}, nil
		})
	s.registerHAPage()
}

func resultOf(err error) string {
	if err != nil {
		return audit.ResultFailure
	}
	return audit.ResultSuccess
}

func errText(err error) string {
	if err != nil {
		return err.Error()
	}
	return ""
}
