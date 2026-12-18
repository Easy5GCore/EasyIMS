package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/osupdate"
)

// OSUpdateUnit is one service running on outdated libraries.
type OSUpdateUnit struct {
	Unit  string `json:"unit" doc:"The systemd unit."`
	Title string `json:"title,omitempty" doc:"The component that owns the unit (empty for host services EasyIMS does not manage)."`
	// Managed is set for units EasyIMS controls.
	Managed bool `json:"managed" doc:"True for a unit EasyIMS manages."`
	// Restartable is set when 'Restart affected services' includes the unit.
	Restartable bool   `json:"restartable" doc:"True when the restart action includes this unit."`
	Why         string `json:"why" doc:"Why the unit is listed."`
	Note        string `json:"note,omitempty" doc:"Why the restart action leaves the unit alone, or what to do instead."`
}

// OSUpdates is the System page's operating-system update status.
type OSUpdates struct {
	osupdate.Report
	Units []OSUpdateUnit `json:"units" doc:"Services on outdated libraries, with what can be done about each."`
	// RestartOrder is the order the restart action uses.
	RestartOrder []string `json:"restart_order" doc:"The units the restart action would restart, in the order it restarts them."`
}

const outdatedWhy = "Running since before an update replaced a library or its own program file, so it still uses the old copy until it restarts."

// classifyOSUpdates adds, to the host's report, what EasyIMS can do about
// each listed unit. known are the units EasyIMS manages.
func classifyOSUpdates(rep osupdate.Report, known map[string][3]string) OSUpdates {
	out := OSUpdates{Report: rep, Units: []OSUpdateUnit{}, RestartOrder: []string{}}
	var restartable []string
	for _, u := range rep.Services {
		k, managed := known[u]
		item := OSUpdateUnit{Unit: u, Title: k[1], Managed: managed, Why: outdatedWhy}
		switch {
		case !managed:
			item.Note = "Not managed by EasyIMS: restart it from the console, or let the next reboot do it."
		default:
			if why := osupdate.NeverBatch(u); why != "" {
				item.Note = "Left out of the restart action: " + why + "."
			} else {
				item.Restartable = true
				restartable = append(restartable, u)
			}
		}
		out.Units = append(out.Units, item)
	}
	out.RestartOrder = osupdate.OrderRestart(restartable)
	return out
}

func (s *Server) osUpdates(ctx context.Context) (OSUpdates, error) {
	rep, err := s.d.Agent.OSUpdates(ctx)
	if err != nil {
		return OSUpdates{}, s.agentErr(err)
	}
	return classifyOSUpdates(*rep, s.knownUnits()), nil
}

func (s *Server) registerOSUpdates() {
	tags := []string{"system"}
	huma.Register(s.api, huma.Operation{OperationID: "getOSUpdates", Method: http.MethodGet, Path: "/system/os-updates",
		Summary: "Services running on outdated libraries and whether a reboot is pending",
		Description: "Ubuntu installs security updates by itself, but EasyIMS stops it from restarting services or rebooting: " +
			"a needrestart drop-in lists instead of restarting, and unattended-upgrades never reboots. This reports what is waiting: " +
			"the root agent runs `needrestart -b -r l` (list only) and reads /var/run/reboot-required. Needs system.read.", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body OSUpdates }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			out, err := s.osUpdates(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body OSUpdates }{Body: out}, nil
		})

	type restartIn struct {
		Body struct {
			Acknowledge bool     `json:"acknowledge" doc:"Must be true: confirms you know the restart drops every active call and registration until the phones register again."`
			Units       []string `json:"units,omitempty" doc:"Units to restart (default: every restartable unit in the report). Each must be in the report's restart_order." maxItems:"64"`
			Reason      string   `json:"reason,omitempty" doc:"Recorded in the audit log." maxLength:"512"`
		}
	}
	type jobOut struct {
		Body struct {
			JobID uint64   `json:"job_id"`
			Units []string `json:"units" doc:"The units the job restarts, in order."`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "restartOSUpdateServices", Method: http.MethodPost, Path: "/system/os-updates/restart",
		Summary: "Restart the services that run on outdated libraries (a job)",
		Description: "Starts a job (kind os.restart) that restarts the units in the report's restart_order one by one, " +
			"databases before the functions that use them, and stops at the first failure. Subscribers' calls end and registrations are lost, " +
			"until the phones register again; acknowledge must be true. The unit list is checked against a fresh report, so only services that " +
			"really run on outdated libraries and that the action covers can be restarted. Audited as os.restart. Needs services.control.", Tags: tags},
		func(ctx context.Context, in *restartIn) (*jobOut, error) {
			p, err := require(ctx, auth.PermServicesControl)
			if err != nil {
				return nil, err
			}
			if !in.Body.Acknowledge {
				return nil, huma.Error422UnprocessableEntity("acknowledge must be true: restarting the IMS drops every call and registration until the phones register again")
			}
			cur, err := s.osUpdates(ctx)
			if err != nil {
				return nil, err
			}
			units, err := pickRestartUnits(cur.RestartOrder, in.Body.Units)
			if err != nil {
				return nil, huma.Error409Conflict(err.Error())
			}
			actor := actorOf(ctx)
			reason := in.Body.Reason
			steps := make([]jobs.Step, 0, len(units))
			for _, u := range units {
				steps = append(steps, jobs.Step{Name: "Restart " + u, Do: func(sc *jobs.StepContext) error {
					res, err := s.d.Agent.UnitAction(sc, u, "restart")
					result, errStr := audit.ResultSuccess, ""
					if err != nil {
						result, errStr = audit.ResultFailure, err.Error()
					} else if res.Result != "done" {
						result, errStr = audit.ResultFailure, res.Result
						err = fmt.Errorf("systemd reported %q restarting %s", res.Result, u)
					}
					s.auditWrite(ctx, audit.Entry{Actor: actor, Action: "os.restart", TargetType: "service", TargetID: u, Result: result, Error: errStr,
						Details: map[string]any{"reason": reason}})
					if err == nil {
						sc.Detail(u + " restarted")
					}
					return err
				}})
			}
			id, err := s.d.Jobs.Start(ctx, jobs.Spec{Kind: "os.restart", Title: "Restart services on outdated libraries", CreatedBy: p.UserID,
				Trigger: "System, Host, Operating system updates", Input: map[string]any{"units": units, "reason": reason}, Steps: steps})
			if err != nil {
				return nil, s.internal(err)
			}
			out := &jobOut{}
			out.Body.JobID, out.Body.Units = id, units
			return out, nil
		})
}

// pickRestartUnits returns the units to restart, in restart order: all of
// allowed when asked is empty, otherwise asked, each of which must be allowed.
func pickRestartUnits(allowed, asked []string) ([]string, error) {
	if len(allowed) == 0 {
		return nil, fmt.Errorf("no service runs on outdated libraries right now")
	}
	if len(asked) == 0 {
		return slices.Clone(allowed), nil
	}
	var bad []string
	for _, u := range asked {
		if !slices.Contains(allowed, u) {
			bad = append(bad, u)
		}
	}
	if len(bad) > 0 {
		return nil, fmt.Errorf("not restartable now (not in the report, or left out of the action): %s", strings.Join(bad, ", "))
	}
	return osupdate.OrderRestart(asked), nil
}
