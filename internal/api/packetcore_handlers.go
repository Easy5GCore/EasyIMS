package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/packetcore"
	"github.com/paulmataruso/easyims/internal/settingsver"
)

func (s *Server) registerPacketCore() {
	tags := []string{"packet-core"}
	svc := s.d.PacketCore

	huma.Register(s.api, huma.Operation{OperationID: "getPacketCore", Method: http.MethodGet, Path: "/packet-core",
		Summary: "The packet core connection: profile, the core requirements sheet and the last check run", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body packetcore.State }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := svc.State(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body packetcore.State }{Body: *st}, nil
		})

	type profileIn struct {
		Body struct {
			Core    string                      `json:"core" enum:"open5gs,generic"`
			Version string                      `json:"version" enum:"2.7,2.8"`
			VoLTE   bool                        `json:"volte"`
			VoNR    bool                        `json:"vonr"`
			VoWiFi  *bool                       `json:"vowifi,omitempty" required:"false" doc:"Wi-Fi calling through an ePDG in the packet core; omitted keeps the saved value"`
			EPDG    string                      `json:"epdg,omitempty" required:"false" enum:"vectorcore,osmo,generic" doc:"The ePDG the Wi-Fi calling requirements are written for; omitted keeps the saved value"`
			Acks    []string                    `json:"acks" doc:"Manual requirements confirmed (ids from manual)"`
			Metrics *[]packetcore.MetricsTarget `json:"metrics,omitempty" required:"false" doc:"Where each core function's Prometheus metrics are read (read-only); omitted keeps the saved list"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "putPacketCoreProfile", Method: http.MethodPut, Path: "/packet-core/profile",
		Summary: "Set the core type, access types and confirmed manual requirements", Tags: tags},
		func(ctx context.Context, in *profileIn) (*struct{ Body packetcore.State }, error) {
			pr, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			old, err := svc.Profile(ctx)
			if err != nil {
				return nil, err
			}
			p := packetcore.Profile{Core: in.Body.Core, Version: in.Body.Version, VoLTE: in.Body.VoLTE, VoNR: in.Body.VoNR, VoWiFi: old.VoWiFi, EPDG: old.EPDG, Acks: map[string]packetcore.Ack{}, Metrics: old.Metrics}
			if in.Body.Metrics != nil {
				p.Metrics = *in.Body.Metrics
			}
			if in.Body.VoWiFi != nil {
				p.VoWiFi = *in.Body.VoWiFi
			}
			if in.Body.EPDG != "" {
				p.EPDG = in.Body.EPDG
			}
			if p.EPDG == "" {
				p.EPDG = packetcore.EPDGVectorCore
			}
			for _, id := range in.Body.Acks {
				if a, ok := old.Acks[id]; ok {
					p.Acks[id] = a
				} else {
					p.Acks[id] = packetcore.Ack{By: pr.Username, At: time.Now().UTC().Format(time.RFC3339)}
				}
			}
			if err := svc.SaveProfile(ctx, p); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			if saved, err := svc.Profile(ctx); err == nil {
				s.recordSetting(ctx, histPacketCore, old, saved, settingsver.SourceSave, actorOf(ctx), "")
			}
			s.auditWrite(ctx, audit.Entry{Action: "packetcore.profile", TargetType: "packet-core", Result: audit.ResultSuccess,
				Details: map[string]any{"core": p.Core, "version": p.Version, "volte": p.VoLTE, "vonr": p.VoNR, "vowifi": p.VoWiFi, "epdg": p.EPDG, "acks": in.Body.Acks, "metrics": len(p.Metrics)}})
			st, err := svc.State(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body packetcore.State }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getPacketCoreStatus", Method: http.MethodGet, Path: "/packet-core/status",
		Summary: "The packet core's live state from its Prometheus metrics: radios connected, UEs, PDN/PDU sessions. Read-only; each configured endpoint gets one GET of /metrics", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body packetcore.CoreStatus }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := svc.Status(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body packetcore.CoreStatus }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "checkPacketCore", Method: http.MethodPost, Path: "/packet-core/checks",
		Summary: "Verify the connection from the IMS side: routes, addresses, an Rx capabilities exchange with the PCRF and PCF discovery through the SCP. Changes nothing on the core", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body packetcore.Checks }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			c, err := svc.RunChecks(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body packetcore.Checks }{Body: *c}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getPacketCorePoolRoutes", Method: http.MethodGet, Path: "/packet-core/pool-routes",
		Summary: "The static UE pool routes proposed for a core that does not announce its pools over BGP (L2, or L3 with BGP off), compared with the network model, and the routes the site router must carry. Saves and applies nothing: stage the model on the Network page", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body packetcore.PoolRoutes }, error) {
			if _, err := require(ctx, auth.PermNetworkRead); err != nil {
				return nil, err
			}
			r, err := svc.PoolRoutes(ctx)
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body packetcore.PoolRoutes }{Body: *r}, nil
		})

	type coreRoutingIn struct {
		Body packetcore.CoreRouting
	}
	huma.Register(s.api, huma.Operation{OperationID: "putPacketCoreRouting", Method: http.MethodPut, Path: "/packet-core/core-routing",
		Summary: "Record the core's UE routing (mode, whether it announces its pools over BGP, the UPF address and the pools) as the link's manifest gives it. Changes no route: the proposal is read from /packet-core/pool-routes", Tags: tags},
		func(ctx context.Context, in *coreRoutingIn) (*struct{ Body packetcore.PoolRoutes }, error) {
			if _, err := require(ctx, auth.PermNetworkWrite); err != nil {
				return nil, err
			}
			if err := svc.SetCoreRouting(ctx, in.Body); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "packetcore.core_routing", TargetType: "packet-core", Result: audit.ResultSuccess,
				Details: map[string]any{"mode": in.Body.Mode, "announces_bgp": in.Body.AnnouncesBGP, "next_hop": in.Body.NextHop, "pools": in.Body.Pools}})
			r, err := svc.PoolRoutes(ctx)
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body packetcore.PoolRoutes }{Body: *r}, nil
		})
}
