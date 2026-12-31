package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-MMTel/admin"
	"github.com/Easy5GCore/EasyCore-MMTel/engine"
	"github.com/Easy5GCore/EasyCore-MMTel/store"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
)

// The fleet reads, the compiled services view and the dry-run "Test a call"
// of the MMTel module (EasyCore-MMTel v0.1.2). The dry run is answered in
// process: admin.Service.Simulate runs engine.Decide, the function the
// daemon runs, on the same database, with the engine configuration rendered
// from the live (deployed) site, which is what the daemon was given. That
// works on whichever node serves the API and does not depend on the
// daemon's loopback port; the daemon's own GET /v1/simulate stays a
// loopback tool for the host's shell.

// noFleet is ErrNoFleet as a 501 with a stable problem code.
func noFleet(err error) error {
	return problem(http.StatusNotImplemented, "mmtel.no_fleet", err.Error())
}

// fleetErr maps the module's errors to HTTP statuses.
func fleetErr(err error) error {
	if errors.Is(err, admin.ErrNoFleet) {
		return noFleet(err)
	}
	return mmtelErr(err)
}

// FleetRows is one page of a fleet read.
type FleetRows struct {
	Rows []store.FleetRow `json:"rows" doc:"Subscribers in IMSI order"`
	Next string           `json:"next,omitempty" required:"false" doc:"The cursor of the next page (an IMSI); absent at the end. Pass it back as after"`
}

// CompiledStatus is how much of the compiled services view is current.
type CompiledStatus struct {
	Documents int  `json:"documents" doc:"Subscribers with a stored services document"`
	Current   int  `json:"current" doc:"Documents whose compiled row is current"`
	Stale     int  `json:"stale" doc:"Documents whose compiled row is out of date (the document changed since)"`
	Missing   int  `json:"missing" doc:"Documents with no compiled row"`
	Complete  bool `json:"complete" doc:"Every document has a current compiled row"`
}

type fleetInput struct {
	View   string `query:"view" enum:"cfu,forwarding,unsupported" doc:"cfu: unconditional forwarding on; forwarding: an active forward to target; unsupported: rules with conditions the TAS cannot evaluate"`
	Target string `query:"target" maxLength:"256" doc:"The number or URI forwarded to, in any usual form (+1512..., tel:, sip:); required for view=forwarding"`
	After  string `query:"after" pattern:"^([0-9]{15})?$" doc:"The cursor: the last IMSI of the previous page"`
	Limit  int    `query:"limit" minimum:"1" maximum:"500" default:"50" doc:"Rows per page (1 to 500)"`
}

type rebuildInput struct {
	Body struct {
		Force bool `json:"force" doc:"Rebuild every row. Off: only the rows that are missing or stale"`
	}
}

// RebuildResult is what a rebuild did.
type RebuildResult struct {
	Documents   int            `json:"documents" doc:"Stored documents"`
	Compiled    int            `json:"compiled" doc:"Rows this run wrote"`
	Current     int            `json:"current" doc:"Rows that were already current"`
	Failed      int            `json:"failed" doc:"Documents that do not parse (they keep no compiled row)"`
	Orphans     int            `json:"orphans" doc:"Compiled rows whose subscriber is gone, removed"`
	FailedIMSIs []string       `json:"failed_imsis" doc:"Up to 20 of the documents that do not parse"`
	Counts      CompiledStatus `json:"counts" doc:"The counts after the rebuild"`
}

type simulateInput struct {
	IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
	Body struct {
		Caller    string `json:"caller,omitempty" maxLength:"256" doc:"The calling party: digits, +digits, or a tel: or sip: URI. Empty for an originating call: the subscriber"`
		Called    string `json:"called,omitempty" maxLength:"256" doc:"The called party, in the same forms. Empty for a terminating call: the subscriber"`
		State     string `json:"state,omitempty" enum:"idle,busy,no-answer,not-reachable,unregistered" doc:"The called party's state (default idle)"`
		Case      string `json:"case,omitempty" enum:"term,orig" doc:"term (default): the subscriber is the called party; orig: the subscriber is the caller"`
		Anonymous bool   `json:"anonymous,omitempty" doc:"The call comes with the caller's identity withheld"`
		Video     bool   `json:"video,omitempty" doc:"A video call"`
		History   string `json:"history,omitempty" maxLength:"1024" doc:"A History-Info value, to try a call that was already diverted"`
		At        string `json:"at,omitempty" maxLength:"64" doc:"RFC 3339 time for validity conditions (default now)"`
	}
}

// simulationScenario checks the body and turns it into the module's scenario.
func simulationScenario(msisdn string, in *simulateInput) (engine.Scenario, error) {
	b := &in.Body
	sc := engine.Scenario{Caller: strings.TrimSpace(b.Caller), Called: strings.TrimSpace(b.Called), State: b.State, Case: b.Case,
		Anonymous: b.Anonymous, Video: b.Video, History: b.History}
	// The dry run serves this subscriber: its number fills the party the
	// form leaves empty (the called one for a terminating call, the caller
	// for an originating one).
	if sc.Case == "orig" && sc.Caller == "" {
		sc.Caller = msisdn
	}
	if sc.Case != "orig" && sc.Called == "" {
		sc.Called = msisdn
	}
	if sc.Called == "" {
		return sc, huma.Error422UnprocessableEntity("called is required")
	}
	if sc.Case == "orig" && sc.Caller == "" {
		return sc, huma.Error422UnprocessableEntity("caller is required for an originating call (the subscriber has no number)")
	}
	if b.At != "" {
		t, err := time.Parse(time.RFC3339, b.At)
		if err != nil {
			return sc, huma.Error422UnprocessableEntity("at: " + err.Error())
		}
		sc.At = t
	}
	return sc, nil
}

func (s *Server) registerMMTelFleet() {
	tags := []string{"mmtel"}

	huma.Register(s.api, huma.Operation{OperationID: "getMMTelFleet", Method: http.MethodGet, Path: "/mmtel/services/fleet",
		Summary: "Fleet services: subscribers with unconditional forwarding on, with a forward to a number, or with rules the TAS cannot evaluate, a page at a time (IMSI cursor)", Tags: tags},
		func(ctx context.Context, in *fleetInput) (*struct{ Body FleetRows }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			var (
				page admin.FleetPage
				err  error
			)
			switch in.View {
			case "cfu":
				page, err = s.d.MMTel.WithCFU(ctx, in.After, in.Limit)
			case "forwarding":
				if strings.TrimSpace(in.Target) == "" {
					return nil, huma.Error422UnprocessableEntity("target is required for view=forwarding")
				}
				page, err = s.d.MMTel.ForwardingTo(ctx, strings.TrimSpace(in.Target), in.After, in.Limit)
			case "unsupported":
				page, err = s.d.MMTel.WithUnsupported(ctx, in.After, in.Limit)
			default:
				return nil, huma.Error422UnprocessableEntity("view is one of cfu, forwarding, unsupported")
			}
			if err != nil {
				return nil, fleetErr(err)
			}
			if page.Rows == nil {
				page.Rows = []store.FleetRow{}
			}
			return &struct{ Body FleetRows }{Body: FleetRows{Rows: page.Rows, Next: page.Next}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getMMTelCompiled", Method: http.MethodGet, Path: "/mmtel/services/compiled",
		Summary: "The compiled services view: how many subscribers' documents have a current, a stale or no compiled row", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body CompiledStatus }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			c, err := s.d.MMTel.CompiledCounts(ctx)
			if err != nil {
				return nil, fleetErr(err)
			}
			return &struct{ Body CompiledStatus }{Body: compiledStatus(c)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "rebuildMMTelCompiled", Method: http.MethodPost, Path: "/mmtel/services/compiled/rebuild",
		Summary: "Rebuild the compiled services view from the documents (the rows that are missing or stale, or all with force). Decisions are the same either way; this is for after a restore or a doubt", Tags: tags},
		func(ctx context.Context, in *rebuildInput) (*struct{ Body RebuildResult }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			st, err := s.d.MMTel.RebuildCompiled(ctx, in.Body.Force)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "mmtel.compiled_rebuild", TargetType: "mmtel", Result: audit.ResultFailure, Error: err.Error(),
					Details: map[string]any{"force": in.Body.Force}})
				return nil, fleetErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "mmtel.compiled_rebuild", TargetType: "mmtel",
				Details: map[string]any{"force": in.Body.Force, "documents": st.Documents, "compiled": st.Compiled, "current": st.Current, "failed": st.Failed, "orphans": st.Orphans}})
			out := RebuildResult{Documents: st.Documents, Compiled: st.Compiled, Current: st.Current, Failed: st.Failed, Orphans: st.Orphans, FailedIMSIs: st.FailedIMSIs}
			if c, err := s.d.MMTel.CompiledCounts(ctx); err == nil {
				out.Counts = compiledStatus(c)
			}
			if out.FailedIMSIs == nil {
				out.FailedIMSIs = []string{}
			}
			return &struct{ Body RebuildResult }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "simulateSubscriberCall", Method: http.MethodPost, Path: "/subscribers/{imsi}/services/simulate",
		Summary: "Test a call: what the TAS would decide for a call to or from this subscriber, and which rules matched, from the stored services. Nothing is changed or carried out", Tags: []string{"subscribers"}},
		func(ctx context.Context, in *simulateInput) (*struct{ Body engine.Simulation }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			msisdn, _, err := s.mmtelTarget(ctx, in.IMSI)
			if err != nil {
				return nil, mmtelErr(err)
			}
			sc, err := simulationScenario(msisdn, in)
			if err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			if !st.Deployed {
				return nil, huma.Error409Conflict("the IMS has not been deployed")
			}
			live := st.Live()
			live.Normalize()
			if !live.MMTel.Enabled {
				return nil, huma.Error409Conflict("MMTel services are off")
			}
			sim, err := s.d.MMTel.Simulate(ctx, ims.MMTelEngineConfig(live), sc)
			if err != nil {
				return nil, fleetErr(err)
			}
			if sim.Matched == nil {
				sim.Matched = []string{}
			}
			return &struct{ Body engine.Simulation }{Body: sim}, nil
		})
}

func compiledStatus(c store.CompiledCounts) CompiledStatus {
	return CompiledStatus{Documents: c.Documents, Current: c.Current, Stale: c.Stale, Missing: c.Missing, Complete: c.Stale == 0 && c.Missing == 0}
}
