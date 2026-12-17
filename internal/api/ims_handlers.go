package api

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/network"
)

// AddressOption is a host address the wizard offers for UE-facing roles.
type AddressOption struct {
	Interface string `json:"interface"`
	Address   string `json:"address"`
	Prefix    int    `json:"prefix"`
	Family    string `json:"family" enum:"ipv4,ipv6"`
	Up        bool   `json:"up"`
}

// IMSSiteState is the saved site with derived values and host context.
type IMSSiteState struct {
	ims.State
	// Effective is the site with derived defaults filled in.
	Effective     ims.Site                `json:"effective"`
	Problems      []string                `json:"problems"`
	Names         []ims.NameRecord        `json:"names"`
	Addresses     []AddressOption         `json:"addresses"`
	Prerequisites []agentapi.Prerequisite `json:"prerequisites"`
}

func hostAddresses(h *agentapi.HostInfo) []AddressOption {
	out := []AddressOption{}
	if h == nil {
		return out
	}
	for _, i := range h.Interfaces {
		if i.Loopback {
			continue
		}
		for _, a := range i.Addresses {
			p, err := netip.ParsePrefix(a)
			if err != nil {
				continue
			}
			ad := p.Addr()
			if ad.IsLinkLocalUnicast() || ad.IsLoopback() {
				continue
			}
			fam := "ipv4"
			if ad.Is6() {
				fam = "ipv6"
			}
			out = append(out, AddressOption{Interface: i.Name, Address: ad.String(), Prefix: p.Bits(), Family: fam, Up: i.Up})
		}
	}
	return out
}

func (s *Server) imsErr(err error) error {
	var ae *agentapi.RemoteError
	if errors.As(err, &ae) {
		return s.agentErr(err)
	}
	if strings.Contains(err.Error(), "already running") || errors.Is(err, network.ErrOtherChangePending) {
		return huma.Error409Conflict(err.Error())
	}
	return huma.Error422UnprocessableEntity(err.Error())
}

// splitIdentities flattens the identity query values: each may be one
// identity or several separated by commas. Empty ones are dropped.
func splitIdentities(in []string) []string {
	var out []string
	for _, v := range in {
		for _, id := range strings.Split(v, ",") {
			if id = strings.TrimSpace(id); id != "" {
				out = append(out, id)
			}
		}
	}
	return out
}

func (s *Server) registerIMS() {
	tags := []string{"ims"}
	prov := s.d.IMS

	huma.Register(s.api, huma.Operation{OperationID: "getIMSHealth", Method: http.MethodGet, Path: "/ims/health",
		Summary: "Live state of every IMS function: services, registrations, Diameter peers, media and DNS names", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body ims.Health }, error) {
			if _, err := require(ctx, auth.PermServicesRead); err != nil {
				return nil, err
			}
			h, err := prov.Health(ctx, s.d.Agent)
			if err != nil {
				return nil, s.imsErr(err)
			}
			if fn := s.backupHealth(ctx); fn != nil {
				h.Functions = append(h.Functions, *fn)
			}
			return &struct{ Body ims.Health }{Body: *h}, nil
		})

	type crashAckOutput struct {
		Body struct {
			Acks []ims.CrashAck `json:"acks" doc:"The acknowledgement now in force for each service named"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "acknowledgeCrashes", Method: http.MethodPost, Path: "/ims/health/crash-ack",
		Summary: "Acknowledge services' crashes: crashes at or before the time given no longer make the function's status a warning; they still count, marked acknowledged, and a later crash warns again. Audited (ims.crash_ack)",
		Tags:    tags},
		func(ctx context.Context, in *struct{ Body ims.CrashAckInput }) (*crashAckOutput, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			acks, err := prov.AcknowledgeCrashes(ctx, in.Body, actorOf(ctx))
			if errors.Is(err, ims.ErrCrashAckInvalid) {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			if err != nil {
				return nil, s.internal(err)
			}
			out := &crashAckOutput{}
			out.Body.Acks = acks
			return out, nil
		})

	// Self-recovery (ADR-0043): the switches live in the database and are
	// pushed to the agent, which keeps a copy to work from while the API is down.
	huma.Register(s.api, huma.Operation{OperationID: "setWatchdog", Method: http.MethodPut, Path: "/ims/watchdog",
		Summary: "Turn automatic recovery of failed or stuck services on or off, globally and per service. Audited (ims.watchdog_config)",
		Tags:    tags},
		func(ctx context.Context, in *struct{ Body agentapi.WatchdogConfig }) (*struct{ Body agentapi.WatchdogState }, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			if in.Body.Off == nil {
				in.Body.Off = []string{}
			}
			var st *agentapi.WatchdogState
			if s.d.WatchdogSync != nil {
				st, err = s.d.WatchdogSync.Save(ctx, in.Body, p.Username)
			} else {
				st, err = s.d.Agent.SetWatchdog(ctx, in.Body)
			}
			e := audit.Entry{Actor: actorOf(ctx), Action: "ims.watchdog_config", TargetType: "watchdog", TargetID: "self-recovery",
				Details: map[string]any{"enabled": in.Body.Enabled, "off": in.Body.Off}, Result: audit.ResultSuccess}
			if err != nil {
				e.Result, e.Error = audit.ResultFailure, err.Error()
			}
			s.auditWrite(ctx, e)
			if err != nil {
				return nil, s.imsErr(err)
			}
			return &struct{ Body agentapi.WatchdogState }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "acceptHostChanges", Method: http.MethodPost, Path: "/ims/host-guard/accept",
		Summary: "Accept the host as it is now as the reference state: clears the host-change findings on Health (changed host name, new cloud-init instance, SSH host keys, packages EasyIMS owns, restored /etc/hosts block). Audited (ims.host_guard_accept)",
		Tags:    tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body agentapi.HostGuardState }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			st, err := s.d.Agent.HostGuardAccept(ctx)
			e := audit.Entry{Actor: actorOf(ctx), Action: "ims.host_guard_accept", TargetType: "host", TargetID: "host-guard", Result: audit.ResultSuccess}
			if err != nil {
				e.Result, e.Error = audit.ResultFailure, err.Error()
			}
			s.auditWrite(ctx, e)
			if err != nil {
				return nil, s.imsErr(err)
			}
			return &struct{ Body agentapi.HostGuardState }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getUEAccess", Method: http.MethodGet, Path: "/ims/ue-access",
		Summary: "Each registered UE's access (LTE, NR or Wi-Fi) as the P-CSCF saw its last REGISTER, and Wi-Fi registrations refused for coming from outside the UE pools",
		Tags:    tags},
		func(ctx context.Context, in *struct {
			// explode: the web client repeats the parameter (identity=a&identity=b);
			// without it huma read only the first one and split it at commas.
			Identity []string `query:"identity,explode" doc:"Only UEs registered with these identities: IMSI or MSISDN (the IMPU's user part). Repeat the parameter for several; comma-separated values are accepted too."`
		}) (*struct{ Body ims.AccessState }, error) {
			if _, err := require(ctx, auth.PermServicesRead); err != nil {
				return nil, err
			}
			st, err := prov.UEAccess(ctx, s.d.Agent)
			if err != nil {
				return nil, s.imsErr(err)
			}
			if ids := splitIdentities(in.Identity); len(ids) > 0 {
				st = st.ForIdentities(ids)
			}
			return &struct{ Body ims.AccessState }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getIMSSite", Method: http.MethodGet, Path: "/ims/site", Summary: "IMS site settings, host addresses and installed software", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body IMSSiteState }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := prov.Load(ctx)
			if err != nil {
				return nil, err
			}
			out := IMSSiteState{State: st, Addresses: []AddressOption{}, Prerequisites: []agentapi.Prerequisite{}}
			eff := st.Site
			eff.Normalize()
			out.Effective = eff
			out.Problems = eff.Problems()
			out.Names = ims.Names(eff)
			if h, err := s.d.Agent.Host(ctx); err == nil {
				out.Addresses = hostAddresses(h)
			}
			if pre, err := prov.Prerequisites(ctx); err == nil {
				out.Prerequisites = pre
			}
			return &struct{ Body IMSSiteState }{Body: out}, nil
		})

	type siteBody struct {
		Body ims.Site
	}
	huma.Register(s.api, huma.Operation{OperationID: "saveIMSSite", Method: http.MethodPut, Path: "/ims/site", Summary: "Save the wizard's site settings without deploying", Tags: tags},
		func(ctx context.Context, in *siteBody) (*struct{ Body IMSSiteState }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			if err := prov.SaveDraft(ctx, in.Body); err != nil {
				return nil, err
			}
			st, err := prov.Load(ctx)
			if err != nil {
				return nil, err
			}
			eff := st.Site
			eff.Normalize()
			return &struct{ Body IMSSiteState }{Body: IMSSiteState{State: st, Effective: eff, Problems: eff.Problems(), Names: ims.Names(eff),
				Addresses: []AddressOption{}, Prerequisites: []agentapi.Prerequisite{}}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "imsSiteNames", Method: http.MethodPost, Path: "/ims/site/names", Summary: "The DNS names a site defines (no side effects)", Tags: tags},
		func(ctx context.Context, in *siteBody) (*struct{ Body []ims.NameRecord }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			return &struct{ Body []ims.NameRecord }{Body: ims.Names(in.Body)}, nil
		})

	type previewInput struct {
		Validate  bool     `query:"validate" doc:"Also run kamailio -c on the rendered P-, I- and S-CSCF configuration"`
		Overwrite []string `query:"overwrite,explode" required:"false" doc:"Files where the new configuration replaces your conflicting edits. Repeat the parameter for several"`
		Body      ims.Site
	}
	huma.Register(s.api, huma.Operation{OperationID: "previewIMSSite", Method: http.MethodPost, Path: "/ims/site/preview", Summary: "Render the configuration and compare it with the live files", Tags: tags},
		func(ctx context.Context, in *previewInput) (*struct{ Body ims.Preview }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			p, err := prov.Preview(ctx, in.Body, in.Validate, in.Overwrite)
			if err != nil {
				return nil, s.imsErr(err)
			}
			return &struct{ Body ims.Preview }{Body: *p}, nil
		})

	// ADR-0020: the setup-time acknowledgement that there is no emergency
	// calling (risk R-27).
	huma.Register(s.api, huma.Operation{OperationID: "getEmergencyAck", Method: http.MethodGet, Path: "/ims/emergency-ack",
		Summary: "The acknowledgement that EasyIMS provides no emergency calling: the statement, and who acknowledged it and when", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body ims.EmergencyAck }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			a, err := prov.EmergencyAck(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body ims.EmergencyAck }{Body: a}, nil
		})
	type ackInput struct {
		Body struct {
			Version int `json:"version" minimum:"1" doc:"Version of the statement acknowledged, as returned by getEmergencyAck"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "acknowledgeEmergency", Method: http.MethodPost, Path: "/ims/emergency-ack",
		Summary: "Acknowledge that EasyIMS provides no emergency calling (needed before the IMS setup deploys); the first acknowledgement is kept", Tags: tags},
		func(ctx context.Context, in *ackInput) (*struct{ Body ims.EmergencyAck }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			a, err := prov.AcknowledgeEmergency(ctx, in.Body.Version, actorOf(ctx))
			if errors.Is(err, ims.ErrEmergencyAckInvalid) {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body ims.EmergencyAck }{Body: a}, nil
		})

	type deployInput struct {
		Overwrite []string `query:"overwrite,explode" required:"false" doc:"Files where the new configuration replaces your conflicting edits. Repeat the parameter for several"`
		Body      ims.Site
	}
	type deployOutput struct {
		Body struct {
			JobID uint64 `json:"job_id"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "deployIMS", Method: http.MethodPost, Path: "/ims/deploy",
		Summary: "Create databases, write all IMS configuration and start the services; restores the previous files on failure", Tags: tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *deployInput) (*deployOutput, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			if err := prov.SaveDraft(ctx, in.Body); err != nil {
				return nil, err
			}
			id, err := prov.Deploy(ctx, ims.DeployRequest{Site: in.Body, Overwrite: in.Overwrite, ActorID: p.UserID, ActorName: p.Username, ActorIP: clientIP(ctx), Setup: true})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "ims.deploy", TargetType: "ims", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			out := &deployOutput{}
			out.Body.JobID = id
			return out, nil
		})
}
