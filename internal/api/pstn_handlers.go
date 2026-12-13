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

// PSTNState is the PSTN gateway's saved settings with what the GUI needs
// to edit them.
type PSTNState struct {
	PSTN ims.PSTN `json:"pstn"`
	// Deployed says whether the IMS has been deployed at least once.
	Deployed bool `json:"deployed"`
	// Problems are the PSTN section's validation problems.
	Problems []string `json:"problems"`
	// Actions describes each short-code action.
	Actions map[string]string `json:"actions"`
	// Addresses are the host's addresses, for trunk bindings.
	Addresses []AddressOption `json:"addresses"`
	// Domain is the IMS home domain.
	Domain string `json:"domain"`
}

func (s *Server) pstnState(ctx context.Context) (*PSTNState, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return nil, err
	}
	eff := st.Site
	eff.Normalize()
	out := &PSTNState{PSTN: eff.PSTN, Deployed: st.Deployed, Problems: []string{}, Actions: ims.ShortCodeActions,
		Addresses: []AddressOption{}, Domain: eff.Domain}
	for _, p := range eff.Problems() {
		if strings.HasPrefix(p, "PSTN: ") {
			out.Problems = append(out.Problems, strings.TrimPrefix(p, "PSTN: "))
		}
	}
	if h, err := s.d.Agent.Host(ctx); err == nil {
		out.Addresses = hostAddresses(h)
	}
	return out, nil
}

type pstnDeployInput struct {
	Overwrite []string `query:"overwrite,explode" required:"false" doc:"Files where the new configuration replaces your conflicting edits. Repeat the parameter for several"`
}

type pstnDeployOutput struct {
	Body struct {
		JobID uint64 `json:"job_id"`
	}
}

func (s *Server) registerPSTN() {
	tags := []string{"pstn"}
	huma.Register(s.api, huma.Operation{OperationID: "getPSTN", Method: http.MethodGet, Path: "/pstn",
		Summary: "PSTN gateway settings: carriers, routes, numbers and short codes (passwords are never returned)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body PSTNState }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := s.pstnState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body PSTNState }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "savePSTN", Method: http.MethodPut, Path: "/pstn",
		Summary: "Save the PSTN gateway settings without deploying; a carrier password given here is stored encrypted", Tags: tags},
		func(ctx context.Context, in *struct{ Body ims.PSTN }) (*struct{ Body PSTNState }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			site := st.Site
			changedPW := []string{}
			for _, c := range in.Body.Carriers {
				if c.Password != "" {
					changedPW = append(changedPW, c.ID)
				}
			}
			site.PSTN = in.Body
			if err := s.d.IMS.SaveDraft(ctx, site); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "pstn.save", TargetType: "pstn", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "pstn.save", TargetType: "pstn", Result: audit.ResultSuccess,
				Details: map[string]any{"carriers": len(in.Body.Carriers), "routes": len(in.Body.Routes), "dids": len(in.Body.DIDs),
					"short_codes": len(in.Body.ShortCodes), "enabled": in.Body.Enabled, "passwords_set_for": changedPW}})
			out, err := s.pstnState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body PSTNState }{Body: *out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deployPSTN", Method: http.MethodPost, Path: "/pstn/deploy",
		Summary: "Deploy the saved settings. A change to the PSTN gateway alone reloads it and leaves the IMS running", Tags: tags, DefaultStatus: http.StatusAccepted},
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
				Source: ims.VersionPSTNDeploy, Trigger: "Deploy on the PSTN page"})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "pstn.deploy", TargetType: "pstn", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			out := &pstnDeployOutput{}
			out.Body.JobID = id
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getPSTNStatus", Method: http.MethodGet, Path: "/pstn/status",
		Summary: "Live PSTN gateway state: calls and each carrier's registration and reachability", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body ims.PSTNStatus }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			eff := st.Site
			eff.Normalize()
			return &struct{ Body ims.PSTNStatus }{Body: ims.PSTNState(ctx, s.d.Agent, eff.PSTN)}, nil
		})

	type testIn struct {
		Body struct {
			Number string `json:"number" maxLength:"64" doc:"A number as a subscriber would dial it"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "testPSTNNumber", Method: http.MethodPost, Path: "/pstn/test",
		Summary: "What the saved settings do with a dialled number: short code, emergency, a route and its carriers, or refused", Tags: tags},
		func(ctx context.Context, in *testIn) (*struct{ Body ims.RouteFor }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body ims.RouteFor }{Body: st.Site.PSTN.Test(in.Body.Number)}, nil
		})
}
