package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/testphone"
	"github.com/paulmataruso/easyims/internal/tracing"
)

// The built-in test phone (ADR-0037): two synthetic IMS lines that register,
// call each other through the P-CSCF and the media proxy, and report which
// step failed. Results name no real subscriber.

// TestPhoneRunList is a page of runs.
type TestPhoneRunList struct {
	Items []testphone.TestPhoneRun `json:"items"`
	Total int                      `json:"total"`
}

// TestPhoneRunView is a run with the SIP messages of its test lines and, where
// the SIP trace holds the dialog, its id there.
type TestPhoneRunView struct {
	testphone.TestPhoneRunDetail
	TraceLinks map[string]uint64 `json:"trace_links" doc:"SIP trace dialog id by Call-ID, for the dialogs the SIP trace captured"`
}

func (s *Server) testPhoneErr(err error) error {
	var ie testphone.InputError
	switch {
	case errors.As(err, &ie):
		return huma.Error422UnprocessableEntity(ie.Msg)
	case errors.Is(err, testphone.ErrNotFound):
		return huma.Error404NotFound("run not found")
	case errors.Is(err, testphone.ErrBusy):
		return huma.Error409Conflict(err.Error())
	}
	return s.internal(err)
}

func (s *Server) registerTestPhone() {
	svc := func() *testphone.Service { return s.d.TestPhone }
	tags := []string{"test phone"}

	huma.Register(s.api, huma.Operation{OperationID: "getTestPhone", Method: http.MethodGet, Path: "/testphone",
		Summary: "The built-in test phone: settings, state, the last run and the test lines (no keys)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body testphone.TestPhoneStatus }, error) {
			if _, err := require(ctx, auth.PermTestPhoneRead); err != nil {
				return nil, err
			}
			st, err := svc().Status(ctx)
			if err != nil {
				return nil, s.testPhoneErr(err)
			}
			return &struct{ Body testphone.TestPhoneStatus }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putTestPhone", Method: http.MethodPut, Path: "/testphone",
		Summary: "Change the test phone's settings; switching it on makes its two test lines in the HSS at the next run", Tags: tags},
		func(ctx context.Context, in *struct{ Body testphone.TestPhoneSettings }) (*struct{ Body testphone.TestPhoneStatus }, error) {
			if _, err := require(ctx, auth.PermTestPhoneManage); err != nil {
				return nil, err
			}
			before, err := svc().Settings(ctx)
			if err != nil {
				return nil, s.testPhoneErr(err)
			}
			if err := svc().SaveSettings(ctx, in.Body); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "testphone.settings", TargetType: "testphone", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.testPhoneErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "testphone.settings", TargetType: "testphone", Result: audit.ResultSuccess,
				Details: map[string]any{"enabled": in.Body.Enabled, "was_enabled": before.Enabled, "interval_minutes": in.Body.IntervalMinutes, "check_sms": in.Body.CheckSMS}})
			st, err := svc().Status(ctx)
			if err != nil {
				return nil, s.testPhoneErr(err)
			}
			return &struct{ Body testphone.TestPhoneStatus }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "runTestPhone", Method: http.MethodPost, Path: "/testphone/run",
		Summary: "Run the test call now (in the background; read the result from the status and the run list)", Tags: tags,
		DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, _ *struct{}) (*struct{ Body testphone.TestPhoneStatus }, error) {
			p, err := require(ctx, auth.PermTestPhoneManage)
			if err != nil {
				return nil, err
			}
			if err := svc().RunNow(p.Username); err != nil {
				return nil, s.testPhoneErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "testphone.run", TargetType: "testphone", Result: audit.ResultSuccess})
			st, err := svc().Status(ctx)
			if err != nil {
				return nil, s.testPhoneErr(err)
			}
			return &struct{ Body testphone.TestPhoneStatus }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "resetTestPhoneLines", Method: http.MethodPost, Path: "/testphone/reset-lines",
		Summary: "Delete the two test lines from the HSS and their keys from the secret store; the next run makes new ones", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body testphone.TestPhoneStatus }, error) {
			if _, err := require(ctx, auth.PermTestPhoneManage); err != nil {
				return nil, err
			}
			if err := svc().Reprovision(ctx); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "testphone.reset", TargetType: "testphone", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.testPhoneErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "testphone.reset", TargetType: "testphone", Result: audit.ResultSuccess})
			st, err := svc().Status(ctx)
			if err != nil {
				return nil, s.testPhoneErr(err)
			}
			return &struct{ Body testphone.TestPhoneStatus }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "removeTestPhoneLines", Method: http.MethodDelete, Path: "/testphone/lines",
		Summary: "Switch the test phone off and remove its test lines from the HSS and the secret store", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body testphone.TestPhoneStatus }, error) {
			if _, err := require(ctx, auth.PermTestPhoneManage); err != nil {
				return nil, err
			}
			set, err := svc().Settings(ctx)
			if err == nil && set.Enabled {
				set.Enabled = false
				err = svc().SaveSettings(ctx, set)
			}
			if err == nil {
				err = svc().Remove(ctx)
			}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "testphone.remove", TargetType: "testphone", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.testPhoneErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "testphone.remove", TargetType: "testphone", Result: audit.ResultSuccess})
			st, err := svc().Status(ctx)
			if err != nil {
				return nil, s.testPhoneErr(err)
			}
			return &struct{ Body testphone.TestPhoneStatus }{Body: *st}, nil
		})

	type listInput struct {
		Offset     int  `query:"offset" minimum:"0" maximum:"1000000" default:"0"`
		Limit      int  `query:"limit" minimum:"1" maximum:"200" default:"30"`
		OnlyFailed bool `query:"failed" doc:"Only runs that failed"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listTestPhoneRuns", Method: http.MethodGet, Path: "/testphone/runs",
		Summary: "Runs of the test phone, newest first, with each step's result and timing", Tags: tags},
		func(ctx context.Context, in *listInput) (*struct{ Body TestPhoneRunList }, error) {
			if _, err := require(ctx, auth.PermTestPhoneRead); err != nil {
				return nil, err
			}
			items, total, err := svc().Runs(ctx, in.Limit, in.Offset, in.OnlyFailed)
			if err != nil {
				return nil, s.testPhoneErr(err)
			}
			return &struct{ Body TestPhoneRunList }{Body: TestPhoneRunList{Items: items, Total: total}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getTestPhoneRun", Method: http.MethodGet, Path: "/testphone/runs/{id}",
		Summary: "One run: its steps and the SIP messages the test lines sent and received (digest responses masked)", Tags: tags},
		func(ctx context.Context, in *struct {
			ID uint64 `path:"id"`
		}) (*struct{ Body TestPhoneRunView }, error) {
			if _, err := require(ctx, auth.PermTestPhoneRead); err != nil {
				return nil, err
			}
			d, err := svc().Run(ctx, in.ID)
			if err != nil {
				return nil, s.testPhoneErr(err)
			}
			v := TestPhoneRunView{TestPhoneRunDetail: *d, TraceLinks: map[string]uint64{}}
			if s.d.Trace != nil {
				for _, st := range d.Steps {
					if st.CallID == "" || v.TraceLinks[st.CallID] != 0 {
						continue
					}
					if ds, err := s.d.Trace.Dialogs(ctx, tracing.ListQuery{Q: st.CallID, Limit: 1}); err == nil && len(ds) > 0 {
						v.TraceLinks[st.CallID] = ds[0].ID
					}
				}
			}
			return &struct{ Body TestPhoneRunView }{Body: v}, nil
		})
}
