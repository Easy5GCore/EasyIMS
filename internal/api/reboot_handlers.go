package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
)

// RebootResult answers POST /system/reboot.
type RebootResult struct {
	ScheduledAt     time.Time `json:"scheduled_at" doc:"When the reboot was scheduled."`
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

func (s *Server) registerReboot() {
	type rebootIn struct {
		Body struct {
			Acknowledge bool   `json:"acknowledge" doc:"Must be true: confirms you know the reboot ends every active call and registration, and the web UI is unavailable until the host is back."`
			Reason      string `json:"reason,omitempty" doc:"Recorded in the audit log." maxLength:"200"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "rebootHost", Method: http.MethodPost, Path: "/system/reboot",
		Summary: "Reboot the host in five seconds",
		Description: "Asks the root agent to schedule `systemctl reboot` through a transient systemd unit (easyims-reboot) five seconds from now, " +
			"so this answer and the audit entry are written before the host goes down. Every call ends, every phone must register again, " +
			"and the web UI is unavailable until the host is back, usually one to two minutes. If a reboot is already pending, none is scheduled twice " +
			"and the call still succeeds. acknowledge must be true. Audited as os.reboot with the reason and whether a reboot was pending. Needs system.power.",
		Tags: []string{"system"}},
		func(ctx context.Context, in *rebootIn) (*struct{ Body RebootResult }, error) {
			if _, err := require(ctx, auth.PermSystemPower); err != nil {
				return nil, err
			}
			actor := actorOf(ctx)
			out, err := runReboot(ctx, s.d.Agent, func(e audit.Entry) {
				e.Actor = actor
				s.auditWrite(ctx, e)
			}, in.Body.Acknowledge, in.Body.Reason, time.Now())
			if err != nil {
				return nil, err
			}
			return &struct{ Body RebootResult }{Body: *out}, nil
		})
}
