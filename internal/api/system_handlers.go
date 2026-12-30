package api

import (
	"context"
	"errors"
	"fmt"
	"github.com/paulmataruso/easyims/internal/live"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/mmtelnode"
	"github.com/paulmataruso/easyims/internal/version"
	"github.com/paulmataruso/easyims/internal/ws"
)

func versionString() string {
	if version.Commit != "" && version.Commit != "unknown" {
		return version.Version + " (" + version.Commit + ")"
	}
	return version.Version
}

// SystemInfo is the dashboard's system summary.
type SystemInfo struct {
	Version  string             `json:"version"`
	Host     *agentapi.HostInfo `json:"host,omitempty"`
	AgentErr string             `json:"agent_error,omitempty"`
	DBOK     bool               `json:"db_ok"`
}

func (s *Server) registerSystem() {
	s.registerSystemVersions()
	huma.Register(s.api, huma.Operation{OperationID: "getSystem", Method: http.MethodGet, Path: "/system", Summary: "Version, host and health summary", Tags: []string{"system"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body SystemInfo }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			out := SystemInfo{Version: versionString(), DBOK: s.d.DB != nil && s.d.DB.PingContext(ctx) == nil}
			if h, err := s.d.Agent.Host(ctx); err != nil {
				out.AgentErr = err.Error()
			} else {
				out.Host = h
			}
			return &struct{ Body SystemInfo }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listSecrets", Method: http.MethodGet, Path: "/secrets", Summary: "List stored secrets (names only)", Tags: []string{"system"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body any }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			ms, err := s.d.Secrets.List(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body any }{Body: ms}, nil
		})

	type setSecretInput struct {
		Name string `path:"name" pattern:"^[A-Za-z0-9_.\\-]+$" maxLength:"128"`
		Body struct {
			Value       string `json:"value" minLength:"1" maxLength:"4096"`
			Description string `json:"description,omitempty" maxLength:"255"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "setSecret", Method: http.MethodPut, Path: "/secrets/{name}",
		Summary: "Set a secret's value (takes effect at the next apply of a file that uses it)", Tags: []string{"system"}, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *setSecretInput) (*struct{}, error) {
			if _, err := require(ctx, auth.PermConfigAdvanced); err != nil {
				return nil, err
			}
			if configengine.ReservedSecret(in.Name) {
				return nil, huma.Error422UnprocessableEntity(in.Name + " belongs to EasyIMS; change it where it is set up (log shipping, Open5GS import, Network → Dynamic routing)")
			}
			changed, err := s.d.Secrets.Put(ctx, in.Name, in.Body.Value, in.Body.Description)
			if err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "secret.set", TargetType: "secret", TargetID: in.Name, Details: map[string]any{"changed": changed}})
			return nil, nil
		})
}

// ServiceInfo is a managed unit with its component.
type ServiceInfo struct {
	agentapi.UnitStatus
	Component string `json:"component"`
	Title     string `json:"title"`
	Group     string `json:"group"`
}

func (s *Server) knownUnits() map[string][3]string {
	out := map[string][3]string{}
	comps := configengine.DefaultComponents()
	if s.d.Config2 != nil {
		comps = s.d.Config2.Components()
	}
	for _, c := range comps {
		for _, u := range c.Units {
			out[u] = [3]string{c.Name, c.Title, c.Group}
		}
	}
	for _, u := range []string{"easyims-api.service", "easyims-agent.service"} {
		out[u] = [3]string{"easyims", "EasyIMS", "management"}
	}
	return out
}

func (s *Server) registerServices() {
	tags := []string{"services"}
	huma.Register(s.api, huma.Operation{OperationID: "listServices", Method: http.MethodGet, Path: "/services", Summary: "Status of every managed service", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []ServiceInfo }, error) {
			if _, err := require(ctx, auth.PermServicesRead); err != nil {
				return nil, err
			}
			known := s.knownUnits()
			names := make([]string, 0, len(known))
			for u := range known {
				names = append(names, u)
			}
			slices.Sort(names)
			us, err := s.d.Agent.Units(ctx, names)
			if err != nil {
				return nil, s.agentErr(err)
			}
			out := make([]ServiceInfo, 0, len(us))
			for _, u := range us {
				k := known[u.Name]
				out = append(out, ServiceInfo{UnitStatus: u, Component: k[0], Title: k[1], Group: k[2]})
			}
			return &struct{ Body []ServiceInfo }{Body: out}, nil
		})

	type actionInput struct {
		Unit string `path:"unit"`
		Body struct {
			Action string `json:"action" enum:"start,stop,restart,reload,enable,disable"`
			Reason string `json:"reason,omitempty" maxLength:"512"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "serviceAction", Method: http.MethodPost, Path: "/services/{unit}/action", Summary: "Start, stop, restart, reload, enable or disable a service", Tags: tags},
		func(ctx context.Context, in *actionInput) (*struct{ Body *agentapi.UnitActionResponse }, error) {
			if _, err := require(ctx, auth.PermServicesControl); err != nil {
				return nil, err
			}
			if _, ok := s.knownUnits()[in.Unit]; !ok {
				return nil, huma.Error404NotFound("not a managed service")
			}
			if in.Unit == "easyims-agent.service" || in.Unit == "easyims-api.service" {
				if in.Body.Action == "stop" || in.Body.Action == "disable" {
					return nil, huma.Error409Conflict("EasyIMS can't stop its own services from the UI")
				}
			}
			if why := s.standbyUnitRefused(in.Unit, in.Body.Action); why != "" {
				return nil, huma.Error409Conflict(why)
			}
			res, err := s.d.Agent.UnitAction(ctx, in.Unit, in.Body.Action)
			result := audit.ResultSuccess
			errStr := ""
			if err != nil {
				result, errStr = audit.ResultFailure, err.Error()
			} else if res.Result != "done" {
				result, errStr = audit.ResultFailure, res.Result
			}
			s.auditWrite(ctx, audit.Entry{Action: "service." + in.Body.Action, TargetType: "service", TargetID: in.Unit, Result: result, Error: errStr,
				Details: map[string]any{"reason": in.Body.Reason}})
			if err != nil {
				return nil, s.agentErr(err)
			}
			return &struct{ Body *agentapi.UnitActionResponse }{Body: res}, nil
		})

	type logsInput struct {
		Unit  string `path:"unit"`
		Lines int    `query:"lines" default:"200" minimum:"1" maximum:"5000"`
		Grep  string `query:"grep" maxLength:"128"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "serviceLogs", Method: http.MethodGet, Path: "/services/{unit}/logs",
		Summary: "Recent log lines for a service (secrets redacted). Follow live over the WebSocket topic logs:<unit>.", Tags: tags},
		func(ctx context.Context, in *logsInput) (*struct{ Body []agentapi.JournalEntry }, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			if _, ok := s.knownUnits()[in.Unit]; !ok {
				return nil, huma.Error404NotFound("not a managed service")
			}
			out := []agentapi.JournalEntry{}
			g := strings.ToLower(in.Grep)
			err := s.d.Agent.Journal(ctx, in.Unit, in.Lines, false, func(e agentapi.JournalEntry) {
				if g == "" || strings.Contains(strings.ToLower(e.Message), g) {
					out = append(out, e)
				}
			})
			if err != nil {
				return nil, s.agentErr(err)
			}
			return &struct{ Body []agentapi.JournalEntry }{Body: out}, nil
		})
}

// jobRefPath is a job id: a number, or a host job's id.
type jobRefPath struct {
	ID string `path:"id" pattern:"^([0-9]+|[0-9A-HJKMNP-TV-Z]{26})$" doc:"A job number, or the id of a node-local host job (an MMTel Server upgrade)"`
}

// hostJob reads a node-local host job of this node.
func (s *Server) hostJob(id string) (*hostjob.Job, error) {
	if s.d.MMTelNode == nil {
		return nil, huma.Error404NotFound("job not found")
	}
	hj, err := s.d.MMTelNode.Job(id)
	if errors.Is(err, hostjob.ErrNotFound) || (err == nil && !mmtelnode.IsKind(hj.Request.Kind)) {
		return nil, huma.Error404NotFound("job not found")
	}
	if err != nil {
		return nil, s.internal(err)
	}
	return hj, nil
}

func (s *Server) registerJobs() {
	tags := []string{"jobs"}
	type listInput struct {
		Kind  string `query:"kind"`
		Limit int    `query:"limit" default:"50" maximum:"200"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listJobs", Method: http.MethodGet, Path: "/jobs", Summary: "Recent jobs", Tags: tags},
		func(ctx context.Context, in *listInput) (*struct{ Body []jobs.Job }, error) {
			if _, err := require(ctx, auth.PermJobsRead); err != nil {
				return nil, err
			}
			js, err := s.d.Jobs.List(ctx, in.Kind, in.Limit)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []jobs.Job }{Body: js}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "getJob", Method: http.MethodGet, Path: "/jobs/{id}", Tags: tags,
		Summary: "A job with its steps",
		Description: "A job of the database (a number), or a node-local host job such as an MMTel Server upgrade (its 26-character job id, which is also the ref field of the answer; works on a standby). " +
			"status is pending, running, succeeded, failed, rolled_back or partial in both cases."},
		func(ctx context.Context, in *jobRefPath) (*struct{ Body *jobs.Job }, error) {
			if _, err := require(ctx, auth.PermJobsRead); err != nil {
				return nil, err
			}
			if hostjob.ValidID(in.ID) {
				hj, err := s.hostJob(in.ID)
				if err != nil {
					return nil, err
				}
				return &struct{ Body *jobs.Job }{Body: hostJobView(hj)}, nil
			}
			id, err := strconv.ParseUint(in.ID, 10, 64)
			if err != nil || s.d.Jobs == nil {
				return nil, huma.Error404NotFound("job not found")
			}
			j, err := s.d.Jobs.Get(ctx, id)
			if errors.Is(err, jobs.ErrNotFound) {
				return nil, huma.Error404NotFound("job not found")
			}
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body *jobs.Job }{Body: j}, nil
		})

	type eventsInput struct {
		ID    string `path:"id" pattern:"^([0-9]+|[0-9A-HJKMNP-TV-Z]{26})$" doc:"A job number, or the id of a node-local host job"`
		After uint64 `query:"after" doc:"Return events with IDs above this one"`
		Limit int    `query:"limit" default:"1000" minimum:"1" maximum:"5000"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getJobEvents", Method: http.MethodGet, Path: "/jobs/{id}/events",
		Summary: "A job's detailed event log (oldest first; page with after)", Tags: tags},
		func(ctx context.Context, in *eventsInput) (*struct{ Body *jobs.EventPage }, error) {
			if _, err := require(ctx, auth.PermJobsRead); err != nil {
				return nil, err
			}
			if hostjob.ValidID(in.ID) {
				hj, err := s.hostJob(in.ID)
				if err != nil {
					return nil, err
				}
				return &struct{ Body *jobs.EventPage }{Body: hostJobEvents(hj, in.After, in.Limit)}, nil
			}
			id, perr := strconv.ParseUint(in.ID, 10, 64)
			if perr != nil || s.d.Jobs == nil {
				return nil, huma.Error404NotFound("job not found")
			}
			page, err := s.d.Jobs.Events(ctx, id, in.After, in.Limit)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body *jobs.EventPage }{Body: page}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "getJobFiles", Method: http.MethodGet, Path: "/jobs/{id}/files",
		Summary: "The configuration files a job wrote, removed or left unchanged (without content)", Tags: tags},
		func(ctx context.Context, in *idPath) (*struct{ Body []jobs.ChangedFile }, error) {
			if _, err := require(ctx, auth.PermJobsRead); err != nil {
				return nil, err
			}
			fs, err := s.d.Jobs.Files(ctx, in.ID)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []jobs.ChangedFile }{Body: fs}, nil
		})
	type fileInput struct {
		ID     uint64 `path:"id"`
		FileID uint64 `path:"file"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getJobFile", Method: http.MethodGet, Path: "/jobs/{id}/files/{file}",
		Summary: "A file a job changed, with its content before and after (secrets as placeholders)", Tags: tags},
		func(ctx context.Context, in *fileInput) (*struct{ Body *jobs.ChangedFileContent }, error) {
			// Configuration content needs the configuration permission too.
			if _, err := require(ctx, auth.PermJobsRead); err != nil {
				return nil, err
			}
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			f, err := s.d.Jobs.File(ctx, in.ID, in.FileID)
			if errors.Is(err, jobs.ErrNotFound) {
				return nil, huma.Error404NotFound("file change not found")
			}
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body *jobs.ChangedFileContent }{Body: f}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "downloadJobLog", Method: http.MethodGet, Path: "/jobs/{id}/log",
		Summary: "Download a job's full log as text (with diffs of the files it changed for users who may read configuration)", Tags: tags},
		func(ctx context.Context, in *idPath) (*huma.StreamResponse, error) {
			p, err := require(ctx, auth.PermJobsRead)
			if err != nil {
				return nil, err
			}
			if _, err := s.d.Jobs.Get(ctx, in.ID); errors.Is(err, jobs.ErrNotFound) {
				return nil, huma.Error404NotFound("job not found")
			} else if err != nil {
				return nil, s.internal(err)
			}
			withDiffs := p.Can(auth.PermConfigRead)
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				hc.SetHeader("Content-Type", "text/plain; charset=utf-8")
				hc.SetHeader("Content-Disposition", fmt.Sprintf(`attachment; filename="easyims-job-%d.log"`, in.ID))
				hc.SetHeader("Cache-Control", "no-store")
				w := hc.BodyWriter()
				if err := s.d.Jobs.WriteText(hc.Context(), w, in.ID, withDiffs); err != nil {
					_, _ = fmt.Fprintf(w, "\n# log incomplete: %s\n", err)
				}
			}}, nil
		})
}

// topicAllowed maps WebSocket topics to permissions.
func topicAllowed(p *auth.Principal, topic string) bool {
	if p == nil {
		return false
	}
	head, _, _ := strings.Cut(topic, ":")
	switch head {
	case "jobs", "job":
		return p.Can(auth.PermJobsRead)
	case "config":
		return p.Can(auth.PermConfigRead)
	case "logs", "trace":
		return p.Can(auth.PermLogsRead)
	case "services":
		return p.Can(auth.PermServicesRead)
	case "testphone":
		// "update" only, with no data: the page reads the call itself.
		return p.Can(auth.PermTestPhoneRead)
	}
	return false
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p == nil {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	s.d.Hub.Serve(w, r, func(topic string) bool {
		if live.Handles(topic) {
			return s.d.Live != nil && s.d.Live.Allowed(topic, func(perm string) bool { return p.Can(auth.Permission(perm)) })
		}
		return topicAllowed(p, topic)
	})
}

// LogStreamStarter streams journald for "logs:<unit>" topics and, when
// central is set, the central log for "logs:?<filter>" topics.
func LogStreamStarter(agent *agentapi.Client, allowed func(unit string) bool, central ws.StreamStarter) ws.StreamStarter {
	return func(ctx context.Context, topic string, emit func(ws.Event)) (func(), error) {
		if central != nil && strings.HasPrefix(topic, "logs:?") {
			return central(ctx, topic, emit)
		}
		unit, ok := strings.CutPrefix(topic, "logs:")
		if !ok || !allowed(unit) {
			return nil, errors.New("no stream for this topic")
		}
		ctx, cancel := context.WithCancel(ctx)
		go func() {
			_ = agent.Journal(ctx, unit, 0, true, func(e agentapi.JournalEntry) {
				emit(ws.Event{Topic: topic, Type: "log", TS: e.TS, Data: e})
			})
		}()
		return cancel, nil
	}
}
