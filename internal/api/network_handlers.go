package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/network"
)

func netErr(err error) error {
	var re *agentapi.RemoteError
	if errors.As(err, &re) {
		switch re.Status {
		case http.StatusUnprocessableEntity:
			return huma.Error422UnprocessableEntity(re.Msg)
		case http.StatusConflict:
			return huma.Error409Conflict(re.Msg)
		case http.StatusTooManyRequests:
			return huma.Error429TooManyRequests(re.Msg)
		}
		return huma.Error502BadGateway(re.Msg)
	}
	if errors.Is(err, network.ErrConfirmAddress) {
		return problem(http.StatusConflict, "network.confirm_wrong_address", err.Error())
	}
	return huma.Error503ServiceUnavailable(err.Error())
}

// adminOf returns the browser's connection addresses for the lock-out check.
func adminOf(ctx context.Context) network.Admin {
	a := network.Admin{ClientAddr: clientIP(ctx)}
	if la, ok := ctx.Value(http.LocalAddrContextKey).(net.Addr); ok {
		if host, _, err := net.SplitHostPort(la.String()); err == nil {
			a.ServerAddr = host
		}
	}
	return a
}

type txPath struct {
	ID string `path:"id" pattern:"^[0-9]{8}t[0-9]{6}-[0-9a-f]{6}$"`
}

func (s *Server) registerNetwork() {
	tags := []string{"network"}
	svc := s.d.Network

	huma.Register(s.api, huma.Operation{OperationID: "getNetwork", Method: http.MethodGet, Path: "/network", Summary: "Network model and live state", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body network.State }, error) {
			if _, err := require(ctx, auth.PermNetworkRead); err != nil {
				return nil, err
			}
			st, err := svc.State(ctx)
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body network.State }{Body: *st}, nil
		})

	type modelBody struct {
		Body network.Model
	}
	huma.Register(s.api, huma.Operation{OperationID: "previewNetwork", Method: http.MethodPost, Path: "/network/preview", Summary: "Validate a network model and show the file changes (no side effects)", Tags: tags},
		func(ctx context.Context, in *modelBody) (*struct{ Body network.Preview }, error) {
			if _, err := require(ctx, auth.PermNetworkRead); err != nil {
				return nil, err
			}
			p, err := svc.Preview(ctx, in.Body, adminOf(ctx))
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body network.Preview }{Body: *p}, nil
		})

	type applyBody struct {
		Body struct {
			Model       network.Model `json:"model"`
			Acknowledge bool          `json:"acknowledge" required:"false" doc:"The preview's warnings were shown and accepted"`
			TimeoutSec  int           `json:"timeout_sec" required:"false" minimum:"30" maximum:"900" default:"180" doc:"Seconds to confirm before the change is reverted"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "applyNetwork", Method: http.MethodPost, Path: "/network/apply",
		Summary: "Apply a network model; it is reverted unless confirmed before the deadline", Tags: tags,
		Description: "When the change moves the management address the web UI and API listen on, the API follows it: it opens the new address (while keeping the old one until the confirm), and the confirm must arrive on the NEW address (409 network.confirm_wrong_address otherwise). A revert drops the new listener. After the change has settled the API restarts itself (exit 75) to read the new address."},
		func(ctx context.Context, in *applyBody) (*struct{ Body network.Tx }, error) {
			if _, err := require(ctx, auth.PermNetworkWrite); err != nil {
				return nil, err
			}
			in.Body.Model.Normalize()
			if err := s.requireAdvanced(ctx, in.Body.Model); err != nil {
				return nil, err
			}
			t, p, err := svc.Apply(ctx, network.ApplyRequest{Model: in.Body.Model, Acknowledge: in.Body.Acknowledge,
				TimeoutSec: in.Body.TimeoutSec, Admin: adminOf(ctx), Actor: actorOf(ctx)})
			switch {
			case errors.Is(err, network.ErrProblems):
				return nil, huma.Error422UnprocessableEntity(err.Error() + ": " + strings.Join(p.Problems, "; "))
			case errors.Is(err, network.ErrWarnings):
				return nil, huma.Error409Conflict(err.Error() + ": " + strings.Join(p.Warnings, "; "))
			case errors.Is(err, network.ErrNoChange):
				return nil, huma.Error422UnprocessableEntity(err.Error())
			case errors.Is(err, network.ErrOtherChangePending):
				return nil, huma.Error409Conflict(err.Error())
			case err != nil:
				return nil, netErr(err)
			}
			return &struct{ Body network.Tx }{Body: *t}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "dismissRestoredNetwork", Method: http.MethodDelete, Path: "/network/restored",
		Summary: "Forget a restored backup's network settings (this host keeps its own)", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			if _, err := require(ctx, auth.PermNetworkWrite); err != nil {
				return nil, err
			}
			if err := svc.DismissRestored(ctx); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "network.restored.dismiss", TargetType: "network", TargetID: "restored"})
			return nil, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "confirmNetwork", Method: http.MethodPost, Path: "/network/transactions/{id}/confirm", Summary: "Keep a pending network change", Tags: tags,
		Description: "Keeps the change. If it moved the management address the API listens on, this call must arrive on the new address: confirming on the old one is refused with 409 network.confirm_wrong_address (the change then reverts at the deadline unless confirmed on the new address)."},
		func(ctx context.Context, in *txPath) (*struct{ Body network.Tx }, error) {
			if _, err := require(ctx, auth.PermNetworkWrite); err != nil {
				return nil, err
			}
			t, err := svc.Confirm(ctx, in.ID, actorOf(ctx))
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body network.Tx }{Body: *t}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "revertNetwork", Method: http.MethodPost, Path: "/network/transactions/{id}/revert", Summary: "Revert a pending network change now", Tags: tags},
		func(ctx context.Context, in *txPath) (*struct{ Body network.Tx }, error) {
			if _, err := require(ctx, auth.PermNetworkWrite); err != nil {
				return nil, err
			}
			t, err := svc.Revert(ctx, in.ID, actorOf(ctx))
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body network.Tx }{Body: *t}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listNetworkTransactions", Method: http.MethodGet, Path: "/network/transactions", Summary: "Recent network changes, newest first", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []network.Tx }, error) {
			if _, err := require(ctx, auth.PermNetworkRead); err != nil {
				return nil, err
			}
			ts, err := svc.Transactions(ctx)
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body []network.Tx }{Body: ts}, nil
		})
}
