package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/tones"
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
	// RingbackTones are the ringback tones to pick from, each with its
	// cadence. The same definitions render the sample the Listen button plays.
	RingbackTones []tones.Profile `json:"ringback_tones"`
}

func (s *Server) pstnState(ctx context.Context) (*PSTNState, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return nil, err
	}
	eff := st.Site
	eff.Normalize()
	out := &PSTNState{PSTN: eff.PSTN, Deployed: st.Deployed, Problems: []string{}, Actions: ims.ShortCodeActions,
		Addresses: []AddressOption{}, Domain: eff.Domain, RingbackTones: tones.Profiles()}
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

	type toneSampleInput struct {
		ID string `path:"id" pattern:"^[a-z]{2}$" doc:"A ringback tone id (us, uk, eu...) or a tone zone code"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getRingbackToneSample", Method: http.MethodGet, Path: "/pstn/ringback-tones/{id}/sample",
		Summary: "A few seconds of a ringback tone as a WAV, to listen to before choosing it", Tags: tags,
		Responses: map[string]*huma.Response{"200": {Description: "audio/wav", Content: map[string]*huma.MediaType{"audio/wav": {Schema: &huma.Schema{Type: "string", Format: "binary"}}}}}},
		func(ctx context.Context, in *toneSampleInput) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			zone := in.ID
			if z, ok := tones.ProfileZone(in.ID); ok {
				zone = z
			}
			wav, err := tones.SampleWAV(zone, 10)
			if err != nil {
				return nil, huma.Error404NotFound("no ringback tone " + in.ID)
			}
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				hc.SetHeader("Content-Type", "audio/wav")
				hc.SetHeader("Cache-Control", "private, max-age=3600")
				_, _ = hc.BodyWriter().Write(wav)
			}}, nil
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
				Details: map[string]any{"carriers": len(in.Body.Carriers), "routes": len(in.Body.Routes), "rules": len(in.Body.Rules), "dids": len(in.Body.DIDs),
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
			Number  string  `json:"number" maxLength:"64" doc:"A number as a subscriber would dial it"`
			Caller  string  `json:"caller,omitempty" required:"false" maxLength:"20" doc:"The calling subscriber's MSISDN, for rules that depend on the caller and for the caller ID"`
			At      string  `json:"at,omitempty" required:"false" doc:"The time of the call as RFC 3339, for rules with a time window; now by default"`
			Minutes float64 `json:"minutes,omitempty" required:"false" minimum:"0" maximum:"1440" doc:"Call length for the cost estimate; 1 by default"`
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
			at := time.Now()
			if in.Body.At != "" {
				t, err := time.Parse(time.RFC3339, in.Body.At)
				if err != nil {
					return nil, huma.Error422UnprocessableEntity("at must be an RFC 3339 time such as 2026-12-14T10:00:00Z")
				}
				at = t
			}
			return &struct{ Body ims.RouteFor }{Body: st.Site.PSTN.TestWith(ims.TestInput{Number: in.Body.Number, Caller: in.Body.Caller, At: at, Minutes: in.Body.Minutes})}, nil
		})
}
