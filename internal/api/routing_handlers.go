package api

// Dynamic routing endpoints (l3-routing-plan §7). Configuration changes
// go through the network preview/apply/confirm endpoints; these read FRR's
// live state, explain it, and help the wizard.

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/network"
)

func validNeighbor(a string) error {
	if _, err := netip.ParseAddr(a); err != nil {
		return huma.Error422UnprocessableEntity("not an IP address: " + a)
	}
	return nil
}

func (s *Server) registerRouting() {
	tags := []string{"network"}
	svc := s.d.Network
	read := func(ctx context.Context) error {
		_, err := require(ctx, auth.PermNetworkRead)
		return err
	}

	huma.Register(s.api, huma.Operation{OperationID: "getRoutingStatus", Method: http.MethodGet, Path: "/network/routing/status",
		Summary: "Dynamic routing: FRR service, OSPF and BGP neighbors, BFD sessions and drift", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body network.RoutingStatus }, error) {
			if err := read(ctx); err != nil {
				return nil, err
			}
			st, err := svc.CachedRoutingStatus(ctx, 1500*time.Millisecond)
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body network.RoutingStatus }{Body: *st}, nil
		})

	type routesIn struct {
		Address string `path:"address" doc:"The neighbor's IP address"`
		View    string `query:"view" enum:"advertised,received,accepted" default:"received" doc:"advertised: what this host sends; received: everything the neighbor sent, filtered routes marked with why; accepted: what the import policy let in"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getBGPNeighborRoutes", Method: http.MethodGet, Path: "/network/routing/bgp/neighbors/{address}/routes",
		Summary: "A BGP neighbor's routes", Tags: tags},
		func(ctx context.Context, in *routesIn) (*struct{ Body []network.BGPRoute }, error) {
			if err := read(ctx); err != nil {
				return nil, err
			}
			if err := validNeighbor(in.Address); err != nil {
				return nil, err
			}
			rs, err := svc.BGPRoutes(ctx, in.Address, in.View)
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body []network.BGPRoute }{Body: rs}, nil
		})

	type refreshIn struct {
		Address string `path:"address" doc:"The neighbor's IP address"`
		Body    struct {
			Direction string `json:"direction" enum:"in,out" doc:"in: ask the neighbor to send its routes again; out: send ours again"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "refreshBGPNeighbor", Method: http.MethodPost, Path: "/network/routing/bgp/neighbors/{address}/refresh",
		Summary: "Soft-refresh a BGP session (the session stays up)", Tags: tags},
		func(ctx context.Context, in *refreshIn) (*struct{}, error) {
			if _, err := require(ctx, auth.PermNetworkWrite); err != nil {
				return nil, err
			}
			if err := validNeighbor(in.Address); err != nil {
				return nil, err
			}
			if err := svc.RefreshNeighbor(ctx, in.Address, in.Body.Direction, actorOf(ctx)); err != nil {
				return nil, netErr(err)
			}
			return nil, nil
		})

	type mtuIn struct {
		Body struct {
			Address   string `json:"address" doc:"The OSPF neighbor's interface address"`
			Interface string `json:"interface" doc:"Our interface it is on"`
			MTU       int    `json:"mtu" minimum:"0" maximum:"65535" doc:"Packet size to test; 0 uses the interface's MTU"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "testOSPFMTU", Method: http.MethodPost, Path: "/network/routing/ospf/mtu-test",
		Summary: "Ping an OSPF neighbor with the don't-fragment bit at the interface MTU (an MTU mismatch keeps OSPF in ExStart)", Tags: tags},
		func(ctx context.Context, in *mtuIn) (*struct{ Body agentapi.PMTUResponse }, error) {
			if _, err := require(ctx, auth.PermNetworkWrite); err != nil {
				return nil, err
			}
			if err := validNeighbor(in.Body.Address); err != nil {
				return nil, err
			}
			out, err := svc.TestOSPFMTU(ctx, in.Body.Address, in.Body.Interface, in.Body.MTU)
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body agentapi.PMTUResponse }{Body: *out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getOSPFRoutes", Method: http.MethodGet, Path: "/network/routing/ospf/routes",
		Summary: "Routes OSPF computed, and whether each is in use", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []network.OSPFRoute }, error) {
			if err := read(ctx); err != nil {
				return nil, err
			}
			rs, err := svc.OSPFRoutes(ctx)
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body []network.OSPFRoute }{Body: rs}, nil
		})

	type ribIn struct {
		Protocol string `query:"protocol" enum:"bgp,ospf,all" default:"all"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getRoutingRIB", Method: http.MethodGet, Path: "/network/routing/rib",
		Summary: "FRR's routing table, with why each route is or isn't used", Tags: tags},
		func(ctx context.Context, in *ribIn) (*struct{ Body []network.RIBRoute }, error) {
			if err := read(ctx); err != nil {
				return nil, err
			}
			rs, err := svc.RIB(ctx, in.Protocol)
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body []network.RIBRoute }{Body: rs}, nil
		})

	type eventsIn struct {
		Limit int `query:"limit" default:"100" minimum:"1" maximum:"500"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getRoutingEvents", Method: http.MethodGet, Path: "/network/routing/events",
		Summary: "Recent routing neighbor state changes, newest first", Tags: tags},
		func(ctx context.Context, in *eventsIn) (*struct{ Body []network.RoutingEvent }, error) {
			if err := read(ctx); err != nil {
				return nil, err
			}
			return &struct{ Body []network.RoutingEvent }{Body: svc.RoutingEvents(in.Limit)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getRoutingConfig", Method: http.MethodGet, Path: "/network/routing/config",
		Summary: "FRR's files: EasyIMS's last applied render, the live files (secrets masked), and the drift", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body network.RoutingConfig }, error) {
			if err := read(ctx); err != nil {
				return nil, err
			}
			c, err := svc.RoutingConfigFiles(ctx)
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body network.RoutingConfig }{Body: *c}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "captureRoutingDrift", Method: http.MethodPost, Path: "/network/routing/drift/capture",
		Summary: "A draft network model with FRR's out-of-band changes appended to the Advanced snippet (no side effects)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body network.DriftCapture }, error) {
			if _, err := require(ctx, auth.PermNetworkRead); err != nil {
				return nil, err
			}
			c, err := svc.CaptureDrift(ctx)
			if errors.Is(err, network.ErrNoRouting) {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body network.DriftCapture }{Body: *c}, nil
		})

	type suggestIn struct {
		Interface string `query:"interface" doc:"The transit interface"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "suggestRouting", Method: http.MethodGet, Path: "/network/routing/suggest",
		Summary: "Wizard defaults for a transit interface", Tags: tags},
		func(ctx context.Context, in *suggestIn) (*struct{ Body network.RoutingSuggestion }, error) {
			if err := read(ctx); err != nil {
				return nil, err
			}
			sg, err := svc.SuggestRouting(ctx, in.Interface, adminOf(ctx))
			if err != nil {
				return nil, netErr(err)
			}
			return &struct{ Body network.RoutingSuggestion }{Body: *sg}, nil
		})
}

// requireAdvanced asks for config.advanced when a model changes the
// routing Advanced snippet.
func (s *Server) requireAdvanced(ctx context.Context, m network.Model) error {
	adv := func(m *network.Model) string {
		if m == nil || m.Routing == nil {
			return ""
		}
		return m.Routing.Advanced
	}
	saved, err := s.d.Network.Saved(ctx)
	if err != nil {
		return netErr(err)
	}
	if adv(&m) != adv(saved) {
		if _, err := require(ctx, auth.PermConfigAdvanced); err != nil {
			return err
		}
	}
	return nil
}
