package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
)

// RebootResult answers POST /system/reboot.
type RebootResult struct {
	ScheduledAt     time.Time `json:"scheduled_at" doc:"When the reboot was scheduled."`
	SwitchedFirst   bool      `json:"switched_first" doc:"The pair was switched over before the reboot."`
	RebootInSeconds int       `json:"reboot_in_seconds" doc:"Seconds from scheduling until the host reboots."`
}

// rebootAgent is what the reboot operation needs from the root agent.
type rebootAgent interface {
	Reboot(ctx context.Context) (*agentapi.RebootResponse, error)
}

// runReboot validates the request, asks the agent to schedule the reboot and
// writes the audit entry. The agent's timer fires seconds later, so the
// audit write and the HTTP answer both finish before the host goes down.
func runReboot(ctx context.Context, ag rebootAgent, write func(audit.Entry), acknowledge bool, reason string, now time.Time) (*RebootResult, error) {
	if !acknowledge {
		return nil, huma.Error422UnprocessableEntity("acknowledge must be true: rebooting the host ends every active call and registration, and the web UI is unavailable until the host is back")
	}
	res, err := ag.Reboot(ctx)
	entry := audit.Entry{Action: "os.reboot", TargetType: "host", TargetID: "host", Result: audit.ResultSuccess,
		Details: map[string]any{"reason": reason}}
	if err != nil {
		entry.Result, entry.Error = audit.ResultFailure, err.Error()
		write(entry)
		return nil, huma.Error502BadGateway("the agent could not schedule the reboot: " + err.Error())
	}
	entry.Details["reboot_required"] = res.RebootRequired
	entry.Details["already_pending"] = !res.Scheduled
	write(entry)
	return &RebootResult{ScheduledAt: now.UTC(), RebootInSeconds: res.InSeconds}, nil
}

func (s *Server) registerReboot() { s.registerRebootWith(s.d.Agent) }

// registerRebootWith registers the reboot with an agent stand-in (tests).
func (s *Server) registerRebootWith(ag rebootAgent) {
	type rebootIn struct {
		Body struct {
			Acknowledge bool   `json:"acknowledge" doc:"Must be true: confirms you know the reboot ends every active call and registration, and the web UI is unavailable until the host is back."`
			Reason      string `json:"reason,omitempty" doc:"Recorded in the audit log." maxLength:"200"`
			SwitchFirst bool   `json:"switch_first,omitempty" doc:"On the ACTIVE node of a pair: switch over first, wait until the peer is active, then reboot. A single node has no peer to hand over to (409 power.no_peer)."`
			Force       bool   `json:"force,omitempty" doc:"On the ACTIVE node of a pair, reboot without switching over first: the service is down until the standby takes over. Ignored with switch_first."`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "rebootHost", Method: http.MethodPost, Path: "/system/reboot",
		Summary: "Reboot the host in five seconds",
		Description: "Asks the root agent to schedule `systemctl reboot` through a transient systemd unit (easyims-reboot) five seconds from now, " +
			"so this answer and the audit entry are written before the host goes down. Every call ends, every phone must register again, " +
			"and the web UI is unavailable until the host is back, usually one to two minutes. If a reboot is already pending, none is scheduled twice " +
			"and the call still succeeds. acknowledge must be true. " +
			"On the ACTIVE node of a pair the call is refused (409 power.active_node) unless switch_first (switch over, wait until the peer is active, then reboot) or force is set. " +
			"Audited as os.reboot with the reason and whether a reboot was pending. Needs system.power; works on a standby with the owner token.",
		Tags: []string{"system"}},
		func(ctx context.Context, in *rebootIn) (*struct{ Body RebootResult }, error) {
			if _, err := require(ctx, auth.PermSystemPower); err != nil {
				return nil, err
			}
			actor := actorOf(ctx)
			var dec oscfg.PowerDecision
			if in.Body.Acknowledge {
				var perr error
				dec, perr = s.prepPower(ctx, oscfg.Reboot, PowerBody{Acknowledge: true, Reason: in.Body.Reason, SwitchFirst: in.Body.SwitchFirst, Force: in.Body.Force})
				if perr != nil {
					s.auditWrite(ctx, audit.Entry{Actor: actor, Action: "os.reboot", TargetType: "host", TargetID: "host", Result: audit.ResultDenied, Error: perr.Error(),
						Details: map[string]any{"reason": in.Body.Reason, "switch_first": in.Body.SwitchFirst, "force": in.Body.Force}})
					return nil, perr
				}
			}
			out, err := runReboot(ctx, ag, func(e audit.Entry) {
				e.Actor = actor
				e.Details["switch_first"], e.Details["force"] = in.Body.SwitchFirst, in.Body.Force
				s.auditWrite(ctx, e)
			}, in.Body.Acknowledge, in.Body.Reason, time.Now())
			if err != nil {
				return nil, err
			}
			out.SwitchedFirst = dec.SwitchOverFirst
			return &struct{ Body RebootResult }{Body: *out}, nil
		})
}
