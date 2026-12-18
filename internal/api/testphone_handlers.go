package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/mmtel/admin"
	"github.com/paulmataruso/easyims/internal/subscribers"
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
	case errors.Is(err, testphone.ErrNoCall), errors.Is(err, testphone.ErrNoServicesTest):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, admin.ErrNotDeployed), errors.Is(err, admin.ErrConflict), errors.Is(err, admin.ErrInvalid),
		errors.Is(err, admin.ErrNotFound), errors.Is(err, subscribers.ErrNotFound):
		return mmtelErr(err)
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
		Offset     int    `query:"offset" minimum:"0" maximum:"1000000" default:"0"`
		Limit      int    `query:"limit" minimum:"1" maximum:"200" default:"30"`
		OnlyFailed bool   `query:"failed" doc:"Only runs that failed"`
		Kind       string `query:"kind" enum:"self_test,call,services" doc:"Only one kind: self_test (lines A and B call each other), call (a test line called a phone) or services (the supplementary-services test)"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listTestPhoneRuns", Method: http.MethodGet, Path: "/testphone/runs",
		Summary: "Runs of the test phone, newest first, with each step's result and timing", Tags: tags},
		func(ctx context.Context, in *listInput) (*struct{ Body TestPhoneRunList }, error) {
			p, err := require(ctx, auth.PermTestPhoneRead)
			if err != nil {
				return nil, err
			}
			items, total, err := svc().Runs(ctx, in.Limit, in.Offset, in.OnlyFailed, in.Kind)
			if err != nil {
				return nil, s.testPhoneErr(err)
			}
			if !p.Can(auth.PermSubscribersRead) {
				for i := range items {
					items[i].HideIdentities()
				}
			}
			return &struct{ Body TestPhoneRunList }{Body: TestPhoneRunList{Items: items, Total: total}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getTestPhoneRun", Method: http.MethodGet, Path: "/testphone/runs/{id}",
		Summary: "One run: its steps and the SIP messages the test lines sent and received (digest responses masked)", Tags: tags},
		func(ctx context.Context, in *struct {
			ID uint64 `path:"id"`
		}) (*struct{ Body TestPhoneRunView }, error) {
			p, err := require(ctx, auth.PermTestPhoneRead)
			if err != nil {
				return nil, err
			}
			d, err := svc().Run(ctx, in.ID)
			if err != nil {
				return nil, s.testPhoneErr(err)
			}
			if !p.Can(auth.PermSubscribersRead) {
				d.HideIdentities()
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

	s.registerTestPhoneCalls()
	s.registerTestPhoneServices()
}

// TestPhoneCallState is the call to a phone in progress, or the last one.
type TestPhoneCallState struct {
	Call *testphone.TestPhoneCall `json:"call,omitempty" required:"false" doc:"The call in progress, or the last one since easyims-api started; absent when there has been none"`
}

// registerTestPhoneCalls: a test line calls a phone (Test phone page, "Call
// a phone"). Placing and hanging up need testphone.manage and are audited;
// who was called, who answered and the call's SIP messages need
// subscribers.read as well.
func (s *Server) registerTestPhoneCalls() {
	svc := func() *testphone.Service { return s.d.TestPhone }
	tags := []string{"test phone"}
	view := func(p *auth.Principal, c *testphone.TestPhoneCall) TestPhoneCallState {
		if c != nil && !p.Can(auth.PermSubscribersRead) {
			c.HideIdentities()
		}
		return TestPhoneCallState{Call: c}
	}

	huma.Register(s.api, huma.Operation{OperationID: "placeTestPhoneCall", Method: http.MethodPost, Path: "/testphone/calls",
		Summary: "Call a phone from a test line: register the line, call the number or URI, play the test tone, measure the audio both ways, hang up after the time set, de-register; the result is kept in the run history",
		Tags:    tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *struct {
			Body testphone.TestPhoneCallRequest
		}) (*struct{ Body TestPhoneCallState }, error) {
			p, err := require(ctx, auth.PermTestPhoneManage)
			if err != nil {
				return nil, err
			}
			details := map[string]any{"line": in.Body.Line, "target": ims.MaskDigits(in.Body.Target), "duration_s": in.Body.DurationS, "ring_s": in.Body.RingS}
			c, err := svc().PlaceCall(ctx, p.Username, in.Body)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "testphone.call", TargetType: "testphone", Result: audit.ResultFailure, Error: ims.MaskDigits(err.Error()), Details: details})
				return nil, s.testPhoneErr(err)
			}
			details["duration_s"], details["ring_s"], details["request_uri"] = c.DurationS, c.RingS, ims.MaskDigits(c.RequestURI)
			s.auditWrite(ctx, audit.Entry{Action: "testphone.call", TargetType: "testphone", TargetID: c.ID, Result: audit.ResultSuccess, Details: details})
			return &struct{ Body TestPhoneCallState }{Body: view(p, c)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getTestPhoneCall", Method: http.MethodGet, Path: "/testphone/calls/current",
		Summary: "The call to a phone in progress (live: state, SIP progress, codec, audio counters both ways), or the last one", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body TestPhoneCallState }, error) {
			p, err := require(ctx, auth.PermTestPhoneRead)
			if err != nil {
				return nil, err
			}
			return &struct{ Body TestPhoneCallState }{Body: view(p, svc().CurrentCall())}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "hangUpTestPhoneCall", Method: http.MethodPost, Path: "/testphone/calls/{id}/hangup",
		Summary: "Hang up the call to a phone (or cancel it while it rings)", Tags: tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *struct {
			ID string `path:"id" maxLength:"64"`
		}) (*struct{ Body TestPhoneCallState }, error) {
			p, err := require(ctx, auth.PermTestPhoneManage)
			if err != nil {
				return nil, err
			}
			if err := svc().HangUp(in.ID, p.Username); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "testphone.call.hangup", TargetType: "testphone", TargetID: in.ID, Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.testPhoneErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "testphone.call.hangup", TargetType: "testphone", TargetID: in.ID, Result: audit.ResultSuccess})
			return &struct{ Body TestPhoneCallState }{Body: view(p, svc().CurrentCall())}, nil
		})
}

// testPhoneCallDetails is what the audit log keeps of a call: the number
// dialed is masked like every MSISDN (last four digits only).
func testPhoneCallDetails(b testphone.TestPhoneCallRequest) map[string]any {
	return map[string]any{"line": b.Line, "target": ims.MaskDigits(b.Target), "duration_s": b.DurationS, "ring_s": b.RingS}
}
