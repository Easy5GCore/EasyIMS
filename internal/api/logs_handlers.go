package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/logs"
)

// LogFilterParams are the filter query parameters shared by the log view,
// the export and (encoded as the topic) the live stream.
type LogFilterParams struct {
	Fn     string `query:"fn" maxLength:"2048" doc:"Comma-separated function IDs (see /logs/functions); empty means all"`
	Unit   string `query:"unit" maxLength:"4096" doc:"Comma-separated unit names"`
	Prio   int    `query:"prio" minimum:"0" maximum:"7" default:"7" doc:"Highest priority to include (0 emerg … 7 debug)"`
	Since  string `query:"since" doc:"RFC 3339 start time"`
	Until  string `query:"until" doc:"RFC 3339 end time"`
	Q      string `query:"q" maxLength:"512" doc:"Text to find (case-insensitive), or an RE2 expression with re=1"`
	Re     bool   `query:"re" doc:"Treat q as a regular expression"`
	CallID string `query:"callid" maxLength:"512" doc:"Quick filter: SIP Call-ID"`
	Sub    string `query:"sub" maxLength:"512" doc:"Quick filter: IMSI, MSISDN or IMPU"`
	IP     string `query:"ip" maxLength:"64" doc:"Quick filter: IP address"`
}

func (p LogFilterParams) filter() (logs.Filter, error) {
	v := url.Values{}
	v.Set("fn", p.Fn)
	v.Set("unit", p.Unit)
	v.Set("prio", fmt.Sprint(p.Prio))
	v.Set("since", p.Since)
	v.Set("until", p.Until)
	v.Set("q", p.Q)
	if p.Re {
		v.Set("re", "1")
	}
	v.Set("callid", p.CallID)
	v.Set("sub", p.Sub)
	v.Set("ip", p.IP)
	f, err := logs.ParseFilter(v)
	if err != nil {
		return f, huma.Error422UnprocessableEntity(err.Error())
	}
	return f, nil
}

// logsErr maps logging errors to HTTP errors.
func (s *Server) logsErr(err error) error {
	var inv *logs.InvalidError
	var je *logs.JournalError
	switch {
	case errors.As(err, &je):
		return huma.Error502BadGateway(je.Error())
	case errors.As(err, &inv):
		return huma.Error422UnprocessableEntity(inv.Error())
	case errors.Is(err, logs.ErrNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, logs.ErrDuplicateName), errors.Is(err, logs.ErrRunning), errors.Is(err, logs.ErrHostKeyChanged):
		return huma.Error409Conflict(err.Error())
	case strings.Contains(err.Error(), "agent unavailable"):
		return s.agentErr(err)
	}
	var se huma.StatusError
	if errors.As(err, &se) {
		return err
	}
	return s.agentErr(err)
}

type destIDPath struct {
	ID uint64 `path:"id"`
}

func (s *Server) registerLogs() {
	tags := []string{"logs"}

	huma.Register(s.api, huma.Operation{OperationID: "listLogFunctions", Method: http.MethodGet, Path: "/logs/functions",
		Summary: "Log sources grouped by function", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []logs.Function }, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			return &struct{ Body []logs.Function }{Body: s.d.Logs.Catalog().Functions}, nil
		})

	type queryInput struct {
		LogFilterParams
		Before string `query:"before" maxLength:"512" doc:"Return entries older than this cursor (scroll back)"`
		After  string `query:"after" maxLength:"512" doc:"Return entries newer than this cursor (catch up)"`
		Limit  int    `query:"limit" minimum:"1" maximum:"5000" default:"500"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "queryLogs", Method: http.MethodGet, Path: "/logs",
		Summary: "The central log: entries of every function, filtered, newest page by default (secrets redacted). Follow live over the WebSocket topic logs:?<filter>.",
		Tags:    tags},
		func(ctx context.Context, in *queryInput) (*struct{ Body *logs.Page }, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, err
			}
			page, err := s.d.Logs.Query(ctx, f, in.Before, in.After, in.Limit)
			if err != nil {
				return nil, s.logsErr(err)
			}
			return &struct{ Body *logs.Page }{Body: page}, nil
		})

	type exportInput struct {
		LogFilterParams
		Format string `query:"format" enum:"jsonl,syslog" default:"jsonl"`
		Limit  int    `query:"limit" minimum:"1" maximum:"1000000" default:"100000" doc:"Most entries; without since, the newest ones"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "exportLogs", Method: http.MethodGet, Path: "/logs/export",
		Summary: "Download the entries matching a filter as JSON lines or syslog-style text", Tags: tags},
		func(ctx context.Context, in *exportInput) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			f, err := in.filter()
			if err != nil {
				return nil, err
			}
			ext := logs.FileExt(in.Format, false)
			name := fmt.Sprintf("easyims-logs-%s.%s", time.Now().UTC().Format("20060102T150405Z"), ext)
			actor := actorOf(ctx)
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				ct := "text/plain; charset=utf-8"
				if in.Format == logs.FormatJSONL {
					ct = "application/x-ndjson"
				}
				hc.SetHeader("Content-Type", ct)
				hc.SetHeader("Content-Disposition", `attachment; filename="`+name+`"`)
				hc.SetHeader("Cache-Control", "no-store")
				w := hc.BodyWriter()
				n, err := s.d.Logs.Export(hc.Context(), f, in.Format, in.Limit, w)
				if err != nil {
					// Headers are sent; note the problem at the end of the file.
					_, _ = fmt.Fprintf(w, "# export incomplete: %s\n", err)
				}
				e := audit.Entry{Actor: actor, Action: "logs.export", TargetType: "logs",
					Details: map[string]any{"filter": f.Values().Encode(), "format": in.Format, "lines": n}}
				if err != nil {
					e.Result, e.Error = audit.ResultFailure, err.Error()
				}
				s.auditWrite(context.WithoutCancel(hc.Context()), e)
			}}, nil
		})

	// Shipping destinations.
	type destBody struct{ Body *logs.Destination }
	huma.Register(s.api, huma.Operation{OperationID: "listLogDestinations", Method: http.MethodGet, Path: "/logs/destinations",
		Summary: "Log shipping destinations with their status", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []*logs.Destination }, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			ds, err := s.d.Logs.Destinations(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []*logs.Destination }{Body: ds}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getLogDestination", Method: http.MethodGet, Path: "/logs/destinations/{id}",
		Summary: "A log shipping destination", Tags: tags},
		func(ctx context.Context, in *destIDPath) (*destBody, error) {
			if _, err := require(ctx, auth.PermLogsRead); err != nil {
				return nil, err
			}
			d, err := s.d.Logs.Destination(ctx, in.ID)
			if err != nil {
				return nil, s.logsErr(err)
			}
			return &destBody{Body: d}, nil
		})

	destDetails := func(d *logs.Destination) map[string]any {
		return map[string]any{"name": d.Name, "host": d.Host, "port": d.Port, "user": d.User, "remote_dir": d.RemoteDir,
			"functions": d.Functions, "max_priority": d.MaxPriority, "interval_seconds": d.IntervalSeconds,
			"format": d.Format, "gzip": d.Gzip, "enabled": d.Enabled}
	}

	huma.Register(s.api, huma.Operation{OperationID: "createLogDestination", Method: http.MethodPost, Path: "/logs/destinations",
		Summary: "Add a log shipping destination (EasyIMS generates its SSH key pair)", Tags: tags, DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *struct{ Body logs.DestinationInput }) (*destBody, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			before, _ := s.logShipValue(ctx)
			d, err := s.d.Logs.CreateDestination(ctx, in.Body)
			if err != nil {
				return nil, s.logsErr(err)
			}
			s.recordLogShip(ctx, before, fmt.Sprintf("added %q", d.Name))
			det := destDetails(d)
			det["public_key_fingerprint"] = d.PublicKeyFingerprint
			s.auditWrite(ctx, audit.Entry{Action: "logship.create", TargetType: "log_destination", TargetID: fmt.Sprint(d.ID), Details: det})
			return &destBody{Body: d}, nil
		})

	type updateInput struct {
		ID   uint64 `path:"id"`
		Body logs.DestinationInput
	}
	huma.Register(s.api, huma.Operation{OperationID: "updateLogDestination", Method: http.MethodPut, Path: "/logs/destinations/{id}",
		Summary: "Change a log shipping destination (a new host or port clears the accepted host key)", Tags: tags},
		func(ctx context.Context, in *updateInput) (*destBody, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			before, err := s.d.Logs.Destination(ctx, in.ID)
			if err != nil {
				return nil, s.logsErr(err)
			}
			snap, _ := s.logShipValue(ctx)
			d, cleared, err := s.d.Logs.UpdateDestination(ctx, in.ID, in.Body)
			if err != nil {
				return nil, s.logsErr(err)
			}
			s.recordLogShip(ctx, snap, "")
			s.auditWrite(ctx, audit.Entry{Action: "logship.update", TargetType: "log_destination", TargetID: fmt.Sprint(d.ID),
				Details: map[string]any{"before": destDetails(before), "after": destDetails(d), "host_key_cleared": cleared}})
			return &destBody{Body: d}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteLogDestination", Method: http.MethodDelete, Path: "/logs/destinations/{id}",
		Summary: "Remove a log shipping destination and its key pair", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *destIDPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			d, err := s.d.Logs.Destination(ctx, in.ID)
			if err != nil {
				return nil, s.logsErr(err)
			}
			before, _ := s.logShipValue(ctx)
			if err := s.d.Logs.DeleteDestination(ctx, in.ID); err != nil {
				return nil, s.logsErr(err)
			}
			s.recordLogShip(ctx, before, fmt.Sprintf("removed %q", d.Name))
			s.auditWrite(ctx, audit.Entry{Action: "logship.delete", TargetType: "log_destination", TargetID: fmt.Sprint(in.ID), Details: destDetails(d)})
			return nil, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "rotateLogDestinationKey", Method: http.MethodPost, Path: "/logs/destinations/{id}/rotate-key",
		Summary: "Replace the destination's SSH key pair (add the new public key to the remote before the next run)", Tags: tags},
		func(ctx context.Context, in *destIDPath) (*destBody, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			before, err := s.d.Logs.Destination(ctx, in.ID)
			if err != nil {
				return nil, s.logsErr(err)
			}
			d, err := s.d.Logs.RotateKey(ctx, in.ID)
			if err != nil {
				return nil, s.logsErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "logship.rotate_key", TargetType: "log_destination", TargetID: fmt.Sprint(d.ID),
				Details: map[string]any{"name": d.Name, "old_fingerprint": before.PublicKeyFingerprint, "new_fingerprint": d.PublicKeyFingerprint}})
			return &destBody{Body: d}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "fetchLogDestinationHostKey", Method: http.MethodPost, Path: "/logs/destinations/{id}/host-key/fetch",
		Summary: "Connect to the destination and show its SSH host key (nothing is stored)", Tags: tags},
		func(ctx context.Context, in *destIDPath) (*struct{ Body *logs.HostKeyInfo }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			info, err := s.d.Logs.FetchHostKey(ctx, in.ID)
			if errors.Is(err, logs.ErrNotFound) {
				return nil, s.logsErr(err)
			}
			if err != nil {
				return nil, huma.Error502BadGateway(err.Error())
			}
			return &struct{ Body *logs.HostKeyInfo }{Body: info}, nil
		})

	type acceptHostKeyInput struct {
		ID   uint64 `path:"id"`
		Body struct {
			Fingerprint string `json:"fingerprint" minLength:"1" maxLength:"128" doc:"The SHA256 fingerprint the administrator verified"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "acceptLogDestinationHostKey", Method: http.MethodPost, Path: "/logs/destinations/{id}/host-key/accept",
		Summary: "Pin the destination's host key; the server must still present the key with this fingerprint", Tags: tags},
		func(ctx context.Context, in *acceptHostKeyInput) (*destBody, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			before, err := s.d.Logs.Destination(ctx, in.ID)
			if err != nil {
				return nil, s.logsErr(err)
			}
			d, info, err := s.d.Logs.AcceptHostKey(ctx, in.ID, in.Body.Fingerprint)
			e := audit.Entry{Action: "logship.accept_host_key", TargetType: "log_destination", TargetID: fmt.Sprint(in.ID),
				Details: map[string]any{"name": before.Name, "fingerprint": in.Body.Fingerprint, "previous": before.HostKeyFingerprint}}
			if info != nil {
				e.Details["type"] = info.Type
			}
			if err != nil {
				e.Result, e.Error = audit.ResultFailure, err.Error()
				s.auditWrite(ctx, e)
				if errors.Is(err, logs.ErrHostKeyChanged) || errors.Is(err, logs.ErrNotFound) {
					return nil, s.logsErr(err)
				}
				return nil, huma.Error502BadGateway(err.Error())
			}
			s.auditWrite(ctx, e)
			return &destBody{Body: d}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "testLogDestination", Method: http.MethodPost, Path: "/logs/destinations/{id}/test",
		Summary: "Connect with the pinned host key and the destination's key, and write a test file", Tags: tags},
		func(ctx context.Context, in *destIDPath) (*struct{ Body *logs.TestResult }, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			res, err := s.d.Logs.Test(ctx, in.ID)
			if err != nil {
				return nil, s.logsErr(err)
			}
			return &struct{ Body *logs.TestResult }{Body: res}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "shipLogDestination", Method: http.MethodPost, Path: "/logs/destinations/{id}/ship",
		Summary: "Ship now instead of waiting for the interval (runs in the background)", Tags: tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *destIDPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if err := s.d.Logs.ShipNow(ctx, in.ID); err != nil {
				return nil, s.logsErr(err)
			}
			return nil, nil
		})
}
