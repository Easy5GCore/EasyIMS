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

// ChargingState is the online-charging settings with what the GUI needs
// to edit them (ADR-0031). Secrets are never returned: has_client_secret
// and has_password say whether one is stored.
type ChargingState struct {
	Charging ims.Charging `json:"charging"`
	// Deployed says whether the IMS has been deployed at least once.
	Deployed bool `json:"deployed"`
	// Live says online charging is on in the deployed configuration.
	Live bool `json:"live"`
	// Problems are the Charging section's validation problems.
	Problems []string `json:"problems"`
	// Addresses are the host's addresses, for the source address.
	Addresses []AddressOption `json:"addresses"`
	Domain    string          `json:"domain"`
	// EPCRealm is the realm the OCS realm defaults to.
	EPCRealm string `json:"epc_realm"`
	// SCSCFHost and SMSCHost are the Diameter identities the charging
	// system sees (Origin-Host).
	SCSCFHost string `json:"scscf_host"`
	SMSCHost  string `json:"smsc_host"`
	// GatewayHost and GatewayRealm are easyims-chfgw's identity (CHF mode).
	GatewayHost  string `json:"gateway_host"`
	GatewayRealm string `json:"gateway_realm"`
	// NFInstanceID is the gateway's NF instance id as deployed when the
	// setting is blank.
	NFInstanceID string `json:"nf_instance_id"`
	// FixedExempt are the numbers that are never charged and can't be
	// changed here (emergency, the emergency routing test).
	FixedExempt []string `json:"fixed_exempt"`
	// ShortCodes are the PSTN gateway's enabled short codes that are exempt
	// while "exempt short codes" is on.
	ShortCodes []string `json:"short_codes"`
	// SMSAvailable: the built-in SMSC is on (SMS can be charged).
	SMSAvailable bool `json:"sms_available"`
	// AnnounceAvailable: the PSTN gateway is on (it plays the announcement).
	AnnounceAvailable bool `json:"announce_available"`
	// ConferenceAvailable: MMTel conferences are on (dial-outs can be charged).
	ConferenceAvailable bool `json:"conference_available"`
	// ForwardingAvailable: MMTel is on (forwarded legs can be charged).
	ForwardingAvailable bool `json:"forwarding_available"`
}

func (s *Server) chargingState(ctx context.Context) (*ChargingState, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return nil, err
	}
	eff := st.Site
	eff.Normalize()
	live := st.Live()
	live.Normalize()
	c := eff.Charging
	c.CHF.OAuth2.ClientSecret, c.SigScale.Password = "", ""
	on := eff
	on.Charging.Enabled = true
	out := &ChargingState{Charging: c, Deployed: st.Deployed, Live: st.Deployed && live.Charging.Enabled, Problems: []string{}, Addresses: []AddressOption{},
		Domain: eff.Domain, EPCRealm: eff.EPCRealm, SCSCFHost: "scscf." + eff.Domain, SMSCHost: "smsc." + eff.Domain,
		GatewayHost: eff.ChargingGatewayHost(), GatewayRealm: eff.ChargingGatewayRealm(), NFInstanceID: eff.ChargingNFInstanceID(),
		FixedExempt: eff.ChargingFixedExempt(), ShortCodes: []string{},
		SMSAvailable: eff.SMSC.Builtin(), AnnounceAvailable: eff.PSTN.Enabled, ConferenceAvailable: eff.MMTel.Enabled && eff.MMTel.Conference.Enabled,
		ForwardingAvailable: eff.MMTel.Enabled}
	for _, n := range on.ChargingExempt() {
		if !containsStr(out.FixedExempt, n) && !containsStr(eff.Charging.Scope.Exempt, n) {
			out.ShortCodes = append(out.ShortCodes, n)
		}
	}
	for _, p := range eff.Problems() {
		if strings.HasPrefix(p, "Charging: ") {
			out.Problems = append(out.Problems, strings.TrimPrefix(p, "Charging: "))
		}
	}
	if h, err := s.d.Agent.Host(ctx); err == nil {
		out.Addresses = hostAddresses(h)
	}
	return out, nil
}

func containsStr(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

type chargingProbeOutput struct {
	Body struct {
		Results []ims.ChargingProbeResult `json:"results"`
	}
}

func (s *Server) registerCharging() {
	tags := []string{"charging"}

	huma.Register(s.api, huma.Operation{OperationID: "getCharging", Method: http.MethodGet, Path: "/charging",
		Summary: "Online charging settings: the charging system, scope, failure policy, timers and out-of-credit handling (secrets are never returned)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body ChargingState }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := s.chargingState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body ChargingState }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "saveCharging", Method: http.MethodPut, Path: "/charging",
		Summary: "Save the online charging settings without deploying; an OAuth2 client secret or SigScale password given here is stored encrypted and replaces the stored one", Tags: tags},
		func(ctx context.Context, in *struct{ Body ims.Charging }) (*struct{ Body ChargingState }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			site := st.Site
			secretsSet := []string{}
			if in.Body.CHF.OAuth2.ClientSecret != "" {
				secretsSet = append(secretsSet, "chf_oauth2_client_secret")
			}
			if in.Body.SigScale.Password != "" {
				secretsSet = append(secretsSet, "sigscale_password")
			}
			site.Charging = in.Body
			if err := s.d.IMS.SaveDraft(ctx, site); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "charging.save", TargetType: "charging", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "charging.save", TargetType: "charging", Result: audit.ResultSuccess,
				Details: map[string]any{"enabled": in.Body.Enabled, "mode": in.Body.Mode, "ocs_peers": len(in.Body.OCS.Peers), "chf_roots": len(in.Body.CHF.APIRoots),
					"setup_policy": in.Body.Failure.Setup, "midcall_policy": in.Body.Failure.MidCall, "terminating": in.Body.Scope.Terminating, "sms": in.Body.Scope.SMS,
					"secrets_set": secretsSet}})
			out, err := s.chargingState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body ChargingState }{Body: *out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deployCharging", Method: http.MethodPost, Path: "/charging/deploy",
		Summary: "Deploy the saved settings. A charging change restarts the S-CSCF (and the SMSC when SMS is charged); the CHF gateway starts, restarts or stops with CHF mode",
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
				Source: ims.VersionChargingDeploy, Trigger: "Deploy on the Charging page"})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "charging.deploy", TargetType: "charging", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			out := &pstnDeployOutput{}
			out.Body.JobID = id
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getChargingStatus", Method: http.MethodGet, Path: "/charging/status",
		Summary: "Live online-charging state: the S-CSCF's and the SMSC's charging peers and counters, and the CHF gateway in CHF mode", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body ims.ChargingStatus }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			out, err := s.d.IMS.ChargingState(ctx, s.d.Agent)
			if err != nil {
				return nil, err
			}
			return &struct{ Body ims.ChargingStatus }{Body: *out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "probeCharging", Method: http.MethodPost, Path: "/charging/probe",
		Summary: "Test the saved OCS peers: connect from the charging source address, send a CER and report the CEA (an unknown-peer refusal names the address to add to the OCS's client table). Changes nothing", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*chargingProbeOutput, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			site := st.Site
			site.Normalize()
			// The probe tests the saved peers whether charging is on or not:
			// an operator checks the OCS accepts this host before turning it on.
			site.Charging.Enabled = true
			if site.Charging.Mode != ims.ChargingModeOCS {
				return nil, huma.Error409Conflict("the probe tests Diameter OCS peers; in CHF mode the Status tab shows whether the CHF answers")
			}
			if len(site.ChargingPeers()) == 0 {
				return nil, huma.Error409Conflict("add an OCS peer and save first")
			}
			out := &chargingProbeOutput{}
			out.Body.Results = ims.ProbeCharging(ctx, site)
			s.auditWrite(ctx, audit.Entry{Action: "charging.probe", TargetType: "charging", Result: audit.ResultSuccess,
				Details: map[string]any{"peers": len(out.Body.Results)}})
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getChargingChecklist", Method: http.MethodGet, Path: "/charging/checklist",
		Summary: "What the charging system and the packet core need for the saved settings; with SigScale's API set, the client entry, the subscribers by MSISDN and their credit are checked (read-only)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body ims.ChargingChecklist }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			var msisdns []string
			if s.d.Subscribers != nil {
				if pg, err := s.d.Subscribers.List(ctx, "", 1000, 0); err == nil {
					for _, x := range pg.Items {
						if x.MSISDN != "" {
							msisdns = append(msisdns, x.MSISDN)
						}
					}
				}
			}
			var addrs []string
			if h, err := s.d.Agent.Host(ctx); err == nil {
				for _, a := range hostAddresses(h) {
					addrs = append(addrs, a.Address)
				}
			}
			out, err := s.d.IMS.ChargingChecklist(ctx, msisdns, addrs)
			if err != nil {
				return nil, err
			}
			return &struct{ Body ims.ChargingChecklist }{Body: *out}, nil
		})
}
