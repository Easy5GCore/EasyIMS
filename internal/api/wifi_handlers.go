package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
)

// Wi-Fi calling (VoWiFi, ADR-0028): how the IMS treats phones that reach
// it through the packet core's ePDG. The settings are the IMS site's wifi
// section (saved to the draft, live once deployed); whether the core
// offers Wi-Fi calling and which ePDG it runs are the packet core
// profile's (PUT /packet-core/profile). The status comes from
// GET /ims/health.

// WiFiState is the Wi-Fi calling settings with what the GUI needs to edit
// them.
type WiFiState struct {
	WiFi ims.WiFi `json:"wifi"`
	// Deployed says whether the IMS has been deployed at least once.
	Deployed bool `json:"deployed"`
	// Applied says whether the settings in force match the saved ones.
	Applied bool `json:"applied" doc:"The deployed Wi-Fi calling settings are the saved ones"`
	// Live is the Wi-Fi settings in force (the P-CSCF's QoS and the ePDG
	// check use these); absent until the IMS is deployed.
	Live *ims.WiFi `json:"live,omitempty" required:"false" doc:"The deployed Wi-Fi calling settings; absent until the IMS is deployed"`
	// Problems are the Wi-Fi calling section's validation problems.
	Problems []string `json:"problems"`
	// EPDGName is the ePDG name phones build from the PLMN.
	EPDGName string `json:"epdg_name" doc:"The ePDG name phones build from the MCC and MNC (TS 23.003 19.4.2.9); empty until both are set"`
	// RxEnabled and N5Enabled: per-call QoS on Wi-Fi needs one of them.
	RxEnabled bool   `json:"rx_enabled" doc:"Rx to the PCRF is on (IMS setup → Packet core)"`
	N5Enabled bool   `json:"n5_enabled" doc:"N5 to the PCF is on (IMS setup → Packet core)"`
	Domain    string `json:"domain"`
	// PCSCFIP is the address phones on Wi-Fi register with.
	PCSCFIP string `json:"pcscf_ip"`
}

func (s *Server) wifiState(ctx context.Context) (*WiFiState, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return nil, err
	}
	eff := st.Site
	eff.Normalize()
	out := &WiFiState{WiFi: eff.WiFi, Deployed: st.Deployed, Problems: []string{}, EPDGName: eff.EPDGName(),
		RxEnabled: eff.Rx.Enabled, N5Enabled: eff.N5.Enabled, Domain: eff.Domain, PCSCFIP: eff.PCSCF.IP}
	if st.Deployed {
		live := st.Live()
		live.Normalize()
		out.Live = &live.WiFi
		out.Applied = live.WiFi == eff.WiFi
	}
	for _, p := range eff.Problems() {
		if strings.HasPrefix(p, ims.WiFiProblem) {
			out.Problems = append(out.Problems, strings.TrimPrefix(p, ims.WiFiProblem))
		}
	}
	return out, nil
}

func (s *Server) registerWiFi() {
	tags := []string{"wifi"}

	huma.Register(s.api, huma.Operation{OperationID: "getWiFi", Method: http.MethodGet, Path: "/wifi",
		Summary: "Wi-Fi calling settings: QoS for phones on Wi-Fi and the ePDG check", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body WiFiState }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := s.wifiState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body WiFiState }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "saveWiFi", Method: http.MethodPut, Path: "/wifi",
		Summary: "Save the Wi-Fi calling settings without deploying", Tags: tags},
		func(ctx context.Context, in *struct{ Body ims.WiFi }) (*struct{ Body WiFiState }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			site := st.Site
			site.WiFi = in.Body
			if err := s.d.IMS.SaveDraft(ctx, site); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "wifi.save", TargetType: "wifi", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "wifi.save", TargetType: "wifi", Result: audit.ResultSuccess,
				Details: map[string]any{"qos": in.Body.QoS, "epdg_check": in.Body.Probe.Enabled, "epdg_address": in.Body.Probe.Address, "epdg_resolver": in.Body.Probe.Resolver}})
			out, err := s.wifiState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body WiFiState }{Body: *out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deployWiFi", Method: http.MethodPost, Path: "/wifi/deploy",
		Summary: "Deploy the saved settings. A change to Wi-Fi QoS alone restarts only the P-CSCF; the ePDG check's settings restart nothing",
		Tags:    tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *pstnDeployInput) (*pstnDeployOutput, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			id, err := s.d.IMS.Deploy(ctx, ims.DeployRequest{Site: st.Site, Overwrite: in.Overwrite, ActorID: p.UserID, ActorName: p.Username, ActorIP: clientIP(ctx),
				Source: ims.VersionWiFiDeploy, Trigger: "Deploy on the Wi-Fi Calling page"})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "wifi.deploy", TargetType: "wifi", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			out := &pstnDeployOutput{}
			out.Body.JobID = id
			return out, nil
		})
}
