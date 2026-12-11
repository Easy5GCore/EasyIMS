package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/jobs"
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
	huma.Register(s.api, huma.Operation{OperationID: "getSystem", Method: http.MethodGet, Path: "/system", Summary: "Version, host and health summary", Tags: []string{"system"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body SystemInfo }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			out := SystemInfo{Version: versionString(), DBOK: s.d.DB.PingContext(ctx) == nil}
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
				return nil, huma.Error422UnprocessableEntity(in.Name + " belongs to EasyIMS; change it where it is set up (log shipping, Open5GS import)")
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
	for _, c := range s.d.Config2.Components() {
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
	huma.Register(s.api, huma.Operation{OperationID: "getJob", Method: http.MethodGet, Path: "/jobs/{id}", Summary: "A job with its steps", Tags: tags},
		func(ctx context.Context, in *idPath) (*struct{ Body *jobs.Job }, error) {
			if _, err := require(ctx, auth.PermJobsRead); err != nil {
				return nil, err
			}
			j, err := s.d.Jobs.Get(ctx, in.ID)
			if errors.Is(err, jobs.ErrNotFound) {
				return nil, huma.Error404NotFound("job not found")
			}
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body *jobs.Job }{Body: j}, nil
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
	}
	return false
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p == nil {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	s.d.Hub.Serve(w, r, func(topic string) bool { return topicAllowed(p, topic) })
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
