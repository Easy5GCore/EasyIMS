package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/mmtel/admin"
	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
	"github.com/paulmataruso/easyims/internal/testphone"
)

// The test phone's supplementary-services checks: what a subscriber's
// forwarding is (read only) and a test that sets a forward, calls the
// subscriber and restores the settings. Both name a real subscriber, so they
// need subscribers.read (and the test subscribers.write, because it changes
// the subscriber's settings for a few seconds).

// testPhoneServices gives the test phone the MMTel admin service: the store
// the Ut server serves from. A phone's XCAP PUT writes the same documents.
type testPhoneServices struct{ s *Server }

func (a testPhoneServices) doc(x *admin.SubscriberServices) *testphone.ServicesDoc {
	return &testphone.ServicesDoc{IMSI: x.IMSI, MSISDN: x.MSISDN, Exists: x.Exists, XML: x.XML, Version: x.Version, Form: x.Form, DND: x.DND,
		UpdatedBy: x.UpdatedBy, UpdatedAt: x.UpdatedAt, LastUtAt: x.LastUtAt, LastUtIP: x.LastUtIP, LastUtAgent: x.LastUtAgent}
}

func (a testPhoneServices) Get(ctx context.Context, imsi string) (*testphone.ServicesDoc, error) {
	msisdn, set, err := a.s.mmtelTarget(ctx, imsi)
	if err != nil {
		return nil, err
	}
	x, err := a.s.d.MMTel.Get(ctx, imsi, msisdn, set)
	if err != nil {
		return nil, err
	}
	return a.doc(x), nil
}

func (a testPhoneServices) PutForm(ctx context.Context, imsi string, f simservs.Form, expect int, actor string) (*testphone.ServicesDoc, error) {
	msisdn, set, err := a.s.mmtelTarget(ctx, imsi)
	if err != nil {
		return nil, err
	}
	x, err := a.s.d.MMTel.PutForm(ctx, imsi, msisdn, f, expect, actor, set)
	if err != nil {
		return nil, err
	}
	return a.doc(x), nil
}

func (a testPhoneServices) PutXML(ctx context.Context, imsi, xml string, expect int, actor string) (*testphone.ServicesDoc, error) {
	msisdn, set, err := a.s.mmtelTarget(ctx, imsi)
	if err != nil {
		return nil, err
	}
	x, err := a.s.d.MMTel.PutXML(ctx, imsi, msisdn, xml, expect, actor, set)
	if err != nil {
		return nil, err
	}
	return a.doc(x), nil
}

func (a testPhoneServices) Delete(ctx context.Context, imsi string) error {
	return a.s.d.MMTel.Delete(ctx, imsi)
}

func (a testPhoneServices) History(ctx context.Context, imsi string, n int) ([]testphone.ServicesChange, error) {
	h, err := a.s.d.MMTel.History(ctx, imsi)
	if err != nil {
		return nil, err
	}
	if len(h) > n {
		h = h[:n]
	}
	out := make([]testphone.ServicesChange, 0, len(h))
	for _, v := range h {
		out = append(out, testphone.ServicesChange{Version: v.Version, Source: v.Source, Actor: v.Actor, Summary: v.Summary, At: v.CreatedAt})
	}
	return out, nil
}

func (a testPhoneServices) Env(ctx context.Context) (ims.MMTelEnv, error) {
	st, err := a.s.d.IMS.Load(ctx)
	if err != nil {
		return ims.MMTelEnv{}, err
	}
	return ims.MMTelEnvOf(st.Site), nil
}

func (s *Server) registerTestPhoneServices() {
	if s.d.TestPhone != nil && s.d.MMTel != nil {
		s.d.TestPhone.SetServices(testPhoneServices{s})
	}
	svc := func() *testphone.Service { return s.d.TestPhone }
	tags := []string{"test phone"}
	type out struct{ Body testphone.ServicesTestStatus }

	huma.Register(s.api, huma.Operation{OperationID: "getTestPhoneForwarding", Method: http.MethodGet, Path: "/testphone/forwarding/{imsi}",
		Summary: "Read-only: a subscriber's forwarding settings as the Ut (XCAP) server holds them, whether each rule is in force, who last changed them (a phone over XCAP, or EasyIMS), and an XCAP GET of the document. Changes nothing and calls nobody",
		Tags:    tags},
		func(ctx context.Context, in *imsiPath) (*struct{ Body testphone.ForwardingView }, error) {
			if _, err := require(ctx, auth.PermTestPhoneRead); err != nil {
				return nil, err
			}
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			v, err := svc().Forwarding(ctx, in.IMSI, nil)
			if err != nil {
				return nil, s.testPhoneErr(err)
			}
			return &struct{ Body testphone.ForwardingView }{Body: *v}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getTestPhoneServicesTest", Method: http.MethodGet, Path: "/testphone/services-test",
		Summary: "The supplementary-services test in progress (live: each step, the evidence), or the last one, and whether a restore of a subscriber's settings is outstanding",
		Tags:    tags},
		func(ctx context.Context, _ *struct{}) (*out, error) {
			if _, err := require(ctx, auth.PermTestPhoneRead); err != nil {
				return nil, err
			}
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			return &out{Body: svc().ServicesTestStatus(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "startTestPhoneServicesTest", Method: http.MethodPost, Path: "/testphone/services-test",
		Summary: "Start the supplementary-services test for a subscriber: save its settings, set forward-all to test line B, call the subscriber from test line A through the network, look for the diversion in the SIP messages, check line B got the call, and always restore the settings. The settings are set through EasyIMS's own store (the one the Ut server serves), not by an XCAP PUT, because a phone's XCAP PUT needs the subscriber's own registration or Ut password",
		Tags:    tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *struct {
			Body testphone.ServicesTestRequest
		}) (*out, error) {
			p, err := require(ctx, auth.PermTestPhoneManage)
			if err != nil {
				return nil, err
			}
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			details := map[string]any{"imsi": in.Body.IMSI, "ring_s": in.Body.RingS}
			st, err := svc().StartServicesTest(ctx, p.Username, in.Body)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "testphone.services", TargetType: "subscriber", TargetID: in.Body.IMSI, Result: audit.ResultFailure, Error: ims.MaskDigits(err.Error()), Details: details})
				return nil, s.testPhoneErr(err)
			}
			details["msisdn"] = ims.MaskDigits(st.MSISDN)
			s.auditWrite(ctx, audit.Entry{Action: "testphone.services", TargetType: "subscriber", TargetID: in.Body.IMSI, Result: audit.ResultSuccess, Details: details})
			return &out{Body: svc().ServicesTestStatus(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "cancelTestPhoneServicesTest", Method: http.MethodPost, Path: "/testphone/services-test/{id}/cancel",
		Summary: "Cancel the supplementary-services test in progress; it still restores the subscriber's settings", Tags: tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *struct {
			ID string `path:"id" maxLength:"64"`
		}) (*out, error) {
			p, err := require(ctx, auth.PermTestPhoneManage)
			if err != nil {
				return nil, err
			}
			if err := svc().CancelServicesTest(in.ID, p.Username); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "testphone.services.cancel", TargetType: "testphone", TargetID: in.ID, Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.testPhoneErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "testphone.services.cancel", TargetType: "testphone", TargetID: in.ID, Result: audit.ResultSuccess})
			return &out{Body: svc().ServicesTestStatus(ctx)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "restoreTestPhoneServices", Method: http.MethodPost, Path: "/testphone/services-test/restore",
		Summary: "Put back the settings of a subscriber that a supplementary-services test changed and did not finish restoring (easyims-api stopped in between). Does nothing when none is outstanding. It never overwrites a change made since by someone else", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*out, error) {
			if _, err := require(ctx, auth.PermTestPhoneManage); err != nil {
				return nil, err
			}
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			if err := svc().RecoverServices(ctx); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "testphone.services.restore", TargetType: "testphone", Result: audit.ResultFailure, Error: ims.MaskDigits(err.Error())})
				return nil, s.testPhoneErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "testphone.services.restore", TargetType: "testphone", Result: audit.ResultSuccess})
			return &out{Body: svc().ServicesTestStatus(ctx)}, nil
		})
}
