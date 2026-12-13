package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/settingsver"
	"github.com/paulmataruso/easyims/internal/tracing"
)

func (s *Server) traceErr(err error) error {
	var ie tracing.InputError
	var re *agentapi.RemoteError
	switch {
	case errors.Is(err, tracing.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.As(err, &ie):
		return huma.Error422UnprocessableEntity(ie.Msg)
	case errors.As(err, &re) && (re.Status == http.StatusUnprocessableEntity || re.Status == http.StatusBadRequest):
		return huma.Error422UnprocessableEntity(re.Msg)
	case errors.As(err, &re) || strings.Contains(err.Error(), "agent unavailable"):
		return s.agentErr(err)
	}
	return s.internal(err)
}

type traceIDPath struct {
	ID uint64 `path:"id"`
}

func (s *Server) registerTrace() {
	tags := []string{"trace"}
	svc := s.d.Trace

	type statusOut struct{ Body tracing.Status }
	huma.Register(s.api, huma.Operation{OperationID: "getTraceStatus", Method: http.MethodGet, Path: "/trace/status",
		Summary: "SIP trace: session, siptrace state per CSCF, HEP collector, captures and storage", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*statusOut, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			st, err := svc.Status(ctx)
			if err != nil {
				return nil, s.traceErr(err)
			}
			return &statusOut{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "startTrace", Method: http.MethodPost, Path: "/trace/start",
		Summary: "Start tracing: switch Kamailio siptrace on (at runtime, no restart) and/or start a masked packet capture", Tags: tags},
		func(ctx context.Context, in *struct{ Body tracing.StartRequest }) (*statusOut, error) {
			p, err := require(ctx, auth.PermServicesControl)
			if err != nil {
				return nil, err
			}
			st, err := svc.Start(ctx, in.Body, p.Username)
			res := audit.ResultSuccess
			if err != nil {
				res = audit.ResultFailure
			}
			s.auditWrite(ctx, audit.Entry{Action: "trace.start", TargetType: "trace", Result: res,
				Details: map[string]any{"sources": in.Body.Sources, "roles": in.Body.Roles, "interfaces": in.Body.Interfaces,
					"scope": in.Body.Scope, "value": in.Body.Value, "duration_min": in.Body.DurationMin}})
			if err != nil {
				return nil, s.traceErr(err)
			}
			return &statusOut{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "stopTrace", Method: http.MethodPost, Path: "/trace/stop",
		Summary: "Stop tracing (collected messages are kept)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*statusOut, error) {
			if _, err := require(ctx, auth.PermServicesControl); err != nil {
				return nil, err
			}
			st, err := svc.Stop(ctx)
			s.auditWrite(ctx, audit.Entry{Action: "trace.stop", TargetType: "trace", Result: audit.ResultSuccess})
			if err != nil {
				return nil, s.traceErr(err)
			}
			return &statusOut{Body: *st}, nil
		})

	type listIn struct {
		Q        string   `query:"q" required:"false" doc:"Number, IMPU, IMSI, IP address, Call-ID or method (all words must match)"`
		Method   string   `query:"method" required:"false" maxLength:"32" doc:"Only this method; !METHOD for every method but it (the UI hides OPTIONS keepalives by default)"`
		Kind     string   `query:"kind" required:"false" enum:"call,registration,message,subscription,other,diameter"`
		Status   string   `query:"status" required:"false" doc:"failed, incomplete, ok or a final status code"`
		Access   []string `query:"access,explode" required:"false" enum:"lte,nr,wifi" maxItems:"3" doc:"Only dialogs with a UE on one of these accesses, on either side (a call from Wi-Fi to NR has both): lte (VoLTE), nr (VoNR), wifi (VoWiFi: Wi-Fi or another non-3GPP access). Repeat the parameter for several"`
		Since    string   `query:"since" required:"false" doc:"RFC 3339: only dialogs active since"`
		BeforeID uint64   `query:"before_id" required:"false" doc:"Paging: dialogs older than this id"`
		Limit    int      `query:"limit" required:"false" minimum:"1" maximum:"500"`
	}
	type listOut struct {
		Body struct {
			Dialogs []tracing.Dialog `json:"dialogs"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "listTraceDialogs", Method: http.MethodGet, Path: "/trace/dialogs",
		Summary: "Traced calls, registrations and other dialogs, newest first", Tags: tags},
		func(ctx context.Context, in *listIn) (*listOut, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			q := tracing.ListQuery{Q: in.Q, Method: in.Method, Kind: in.Kind, Status: in.Status, Access: in.Access, BeforeID: in.BeforeID, Limit: in.Limit}
			if in.Since != "" {
				t, err := time.Parse(time.RFC3339, in.Since)
				if err != nil {
					return nil, huma.Error422UnprocessableEntity("since must be an RFC 3339 time")
				}
				q.Since = t
			}
			ds, err := svc.Dialogs(ctx, q)
			if err != nil {
				return nil, s.traceErr(err)
			}
			out := &listOut{}
			out.Body.Dialogs = ds
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getTraceFlow", Method: http.MethodGet, Path: "/trace/dialogs/{id}/flow",
		Summary: "A dialog's ladder: participants labelled with IMS functions and messages, with related Diameter interleaved", Tags: tags},
		func(ctx context.Context, in *traceIDPath) (*struct{ Body tracing.Flow }, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			f, err := svc.Flow(ctx, in.ID)
			if err != nil {
				return nil, s.traceErr(err)
			}
			return &struct{ Body tracing.Flow }{Body: *f}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getTraceAnalysis", Method: http.MethodGet, Path: "/trace/dialogs/{id}/analysis",
		Summary: "Where and why a call or registration failed, the path it took and the logs of the units involved", Tags: tags},
		func(ctx context.Context, in *traceIDPath) (*struct{ Body tracing.Analysis }, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			a, err := svc.Analysis(ctx, in.ID)
			if err != nil {
				return nil, s.traceErr(err)
			}
			return &struct{ Body tracing.Analysis }{Body: *a}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getTraceMessage", Method: http.MethodGet, Path: "/trace/messages/{id}",
		Summary: "One message: raw text and decoded fields (keys and authentication vectors are masked)", Tags: tags},
		func(ctx context.Context, in *traceIDPath) (*struct{ Body tracing.MessageDetail }, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			m, err := svc.Message(ctx, in.ID)
			if err != nil {
				return nil, s.traceErr(err)
			}
			return &struct{ Body tracing.MessageDetail }{Body: *m}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getTraceDialogPcap", Method: http.MethodGet, Path: "/trace/dialogs/{id}/pcap",
		Summary: "Download a dialog (with related Diameter) as pcap, built from the stored masked messages", Tags: tags},
		func(ctx context.Context, in *traceIDPath) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			if _, err := svc.Dialog(ctx, in.ID); err != nil {
				return nil, s.traceErr(err)
			}
			id := in.ID
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "application/vnd.tcpdump.pcap")
				hctx.SetHeader("Content-Disposition", fmt.Sprintf(`attachment; filename="easyims-trace-%d.pcap"`, id))
				if err := svc.DialogPcap(hctx.Context(), id, hctx.BodyWriter()); err != nil {
					s.d.Log.Warn("trace pcap export", "err", err)
				}
			}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getTraceCapturePcap", Method: http.MethodGet, Path: "/trace/captures/{id}/pcap",
		Summary: "Download a packet capture as pcap (frames were masked by the agent before they were stored)", Tags: tags},
		func(ctx context.Context, in *struct {
			ID string `path:"id" pattern:"^[0-9]{8}-[0-9]{6}-[0-9a-f]{6}$"`
		}) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			body, _, err := s.d.Agent.CapturePcap(ctx, in.ID, 0)
			if err != nil {
				return nil, s.traceErr(err)
			}
			id := in.ID
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer body.Close()
				hctx.SetHeader("Content-Type", "application/vnd.tcpdump.pcap")
				hctx.SetHeader("Content-Disposition", `attachment; filename="easyims-capture-`+id+`.pcap"`)
				_, _ = io.Copy(hctx.BodyWriter(), body)
			}}, nil
		})

	type settingsOut struct{ Body tracing.Settings }
	huma.Register(s.api, huma.Operation{OperationID: "getTraceSettings", Method: http.MethodGet, Path: "/trace/settings",
		Summary: "Trace retention", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*settingsOut, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			st, err := svc.Settings(ctx)
			if err != nil {
				return nil, s.traceErr(err)
			}
			return &settingsOut{Body: st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putTraceSettings", Method: http.MethodPut, Path: "/trace/settings",
		Summary: "Set trace retention (message count and age)", Tags: tags},
		func(ctx context.Context, in *struct{ Body tracing.Settings }) (*settingsOut, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			before, err := svc.Settings(ctx)
			if err != nil {
				return nil, s.traceErr(err)
			}
			if err := svc.SaveSettings(ctx, in.Body); err != nil {
				return nil, s.traceErr(err)
			}
			s.recordSetting(ctx, histTracing, before, in.Body, settingsver.SourceSave, actorOf(ctx), "")
			s.auditWrite(ctx, audit.Entry{Action: "trace.settings", TargetType: "trace", Result: audit.ResultSuccess,
				Details: map[string]any{"max_messages": in.Body.MaxMessages, "max_age_hours": in.Body.MaxAgeHours}})
			return &settingsOut{Body: in.Body}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "clearTrace", Method: http.MethodDelete, Path: "/trace/messages",
		Summary: "Delete every stored trace message", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if err := svc.Clear(ctx); err != nil {
				return nil, s.traceErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "trace.clear", TargetType: "trace", Result: audit.ResultSuccess})
			return nil, nil
		})
}
