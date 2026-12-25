package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	mmadmin "github.com/paulmataruso/easyims/internal/mmtel/admin"
	"github.com/paulmataruso/easyims/internal/subscribers"
)

func subErr(err error) error {
	var he *subscribers.HSSError
	switch {
	case errors.Is(err, subscribers.ErrNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, subscribers.ErrInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, subscribers.ErrExists):
		return huma.Error409Conflict(err.Error())
	case errors.As(err, &he):
		return huma.Error502BadGateway(he.Error())
	}
	return huma.Error503ServiceUnavailable(err.Error())
}

type imsiPath struct {
	IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
}

func (s *Server) registerSubscribers() {
	tags := []string{"subscribers"}
	svc := s.d.Subscribers

	type listInput struct {
		Q      string `query:"q" maxLength:"32" doc:"IMSI, MSISDN or ICCID (substring)"`
		Limit  int    `query:"limit" default:"50" minimum:"1" maximum:"500"`
		Offset int    `query:"offset" minimum:"0"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listSubscribers", Method: http.MethodGet, Path: "/subscribers", Summary: "IMS subscribers in the HSS", Tags: tags},
		func(ctx context.Context, in *listInput) (*struct{ Body subscribers.Page }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			p, err := svc.List(ctx, in.Q, in.Limit, in.Offset)
			if err != nil {
				return nil, subErr(err)
			}
			return &struct{ Body subscribers.Page }{Body: *p}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getSubscriberOptions", Method: http.MethodGet, Path: "/subscribers/options",
		Summary: "APNs, roaming rules and iFC/Sh templates a subscriber can use", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body subscribers.SubscriberOptions }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			o, err := svc.Options(ctx)
			if err != nil {
				return nil, subErr(err)
			}
			return &struct{ Body subscribers.SubscriberOptions }{Body: *o}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getSubscriber", Method: http.MethodGet, Path: "/subscribers/{imsi}",
		Summary: "Everything the HSS holds about a subscriber (never key material; secrets only as set/not set)", Tags: tags},
		func(ctx context.Context, in *imsiPath) (*struct{ Body subscribers.SubscriberDetail }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			x, err := svc.Detail(ctx, in.IMSI)
			if err != nil {
				return nil, subErr(err)
			}
			return &struct{ Body subscribers.SubscriberDetail }{Body: *x}, nil
		})

	type createInput struct {
		Body subscribers.Input
	}
	huma.Register(s.api, huma.Operation{OperationID: "createSubscriber", Method: http.MethodPost, Path: "/subscribers",
		Summary: "Add a subscriber to the HSS (keys are written to the HSS only)", Tags: tags, DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *createInput) (*struct{ Body subscribers.Subscriber }, error) {
			p, err := require(ctx, auth.PermSubscribersWrite)
			if err != nil {
				return nil, err
			}
			x, err := svc.Create(ctx, in.Body)
			details := map[string]any{"msisdn": in.Body.MSISDN, "iccid": in.Body.ICCID, "keys": "set"}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "subscriber.create", TargetType: "subscriber", TargetID: in.Body.IMSI, Result: audit.ResultFailure, Error: err.Error(), Details: details})
				return nil, subErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "subscriber.create", TargetType: "subscriber", TargetID: x.IMSI, Details: details})
			s.mmtelHook(ctx, "create", x.IMSI, func(set mmadmin.Settings) error {
				_, err := s.d.MMTel.Provision(ctx, map[string]string{x.IMSI: x.MSISDN}, p.Username, set)
				return err
			})
			return &struct{ Body subscribers.Subscriber }{Body: *x}, nil
		})

	type updateInput struct {
		IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
		Body subscribers.Update
	}
	huma.Register(s.api, huma.Operation{OperationID: "updateSubscriber", Method: http.MethodPatch, Path: "/subscribers/{imsi}",
		Summary: "Change subscriber fields; only fields that differ are written, and a partly failed change is undone", Tags: tags},
		func(ctx context.Context, in *updateInput) (*struct{ Body subscribers.SubscriberDetail }, error) {
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			x, fields, err := svc.Update(ctx, in.IMSI, in.Body)
			if err != nil {
				// Field names only: the request's values stay out of the audit trail.
				s.auditWrite(ctx, audit.Entry{Action: "subscriber.update", TargetType: "subscriber", TargetID: in.IMSI, Result: audit.ResultFailure,
					Error: err.Error(), Details: map[string]any{"requested": in.Body.Fields()}})
				return nil, subErr(err)
			}
			if len(fields) > 0 {
				s.auditWrite(ctx, audit.Entry{Action: "subscriber.update", TargetType: "subscriber", TargetID: in.IMSI, Details: map[string]any{"fields": fields}})
				s.mmtelHook(ctx, "update", in.IMSI, func(mmadmin.Settings) error {
					return s.voicemailRenumber(ctx, in.IMSI, x.MSISDN, func() error { return s.d.MMTel.SyncMSISDN(ctx, in.IMSI, x.MSISDN) })
				})
			}
			return &struct{ Body subscribers.SubscriberDetail }{Body: *x}, nil
		})

	type secretsInput struct {
		IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
		Body subscribers.SIMSecrets
	}
	huma.Register(s.api, huma.Operation{OperationID: "setSubscriberSIMSecrets", Method: http.MethodPut, Path: "/subscribers/{imsi}/sim-secrets",
		Summary: "Replace or clear the SIM's PINs, PUKs, ADM1 and OTA keys; the values are written to the HSS only", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *secretsInput) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			set, cleared, err := svc.SetSIMSecrets(ctx, in.IMSI, in.Body)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "subscriber.sim_secrets", TargetType: "subscriber", TargetID: in.IMSI, Result: audit.ResultFailure, Error: err.Error()})
				return nil, subErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "subscriber.sim_secrets", TargetType: "subscriber", TargetID: in.IMSI,
				Details: map[string]any{"replaced": set, "cleared": cleared}})
			return nil, nil
		})

	type keysInput struct {
		IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
		Body subscribers.Keys
	}
	huma.Register(s.api, huma.Operation{OperationID: "setSubscriberKeys", Method: http.MethodPut, Path: "/subscribers/{imsi}/keys",
		Summary: "Replace K/OPc (SIM swap); the values are written to the HSS only", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *keysInput) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			err := svc.SetKeys(ctx, in.IMSI, in.Body)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "subscriber.keys", TargetType: "subscriber", TargetID: in.IMSI, Result: audit.ResultFailure, Error: err.Error()})
				return nil, subErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "subscriber.keys", TargetType: "subscriber", TargetID: in.IMSI, Details: map[string]any{"keys": "replaced"}})
			return nil, nil
		})

	type deregisterInput struct {
		IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
		Body subscribers.DeregisterInput
	}
	huma.Register(s.api, huma.Operation{OperationID: "deregisterSubscriber", Method: http.MethodPost, Path: "/subscribers/{imsi}/deregister",
		Summary: "End the subscriber's IMS registration from the network: the HSS sends the S-CSCF a Registration-Termination-Request and the phone is told by a reg-event NOTIFY (re-register, or block: disabled and not expected back). Nothing is sent to the packet core.",
		Tags:    tags},
		func(ctx context.Context, in *deregisterInput) (*struct{ Body subscribers.DeregisterResult }, error) {
			if _, err := require(ctx, auth.PermSubscribersDeregister); err != nil {
				return nil, err
			}
			// Blocking disables the subscriber: a subscriber change.
			if in.Body.Mode == subscribers.DeregisterBlock {
				if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
					return nil, err
				}
			}
			x, err := svc.Get(ctx, in.IMSI)
			if err != nil {
				return nil, subErr(err)
			}
			var impus []string
			if st, err := s.d.IMS.Load(ctx); err == nil {
				site := st.Live()
				impus = subscribers.IMPUs(x.IMSI, site.HomeDomainOf(x.IMSI), append([]string{x.MSISDN}, x.ExtraMSISDNs...))
			}
			var sc subscribers.SCSCF
			if s.d.Agent != nil {
				sc = s.d.Agent
			}
			res, err := svc.Deregister(ctx, in.IMSI, in.Body, sc, impus)
			details := map[string]any{"mode": in.Body.Mode}
			if res != nil {
				details["reason"], details["was_registered"], details["sent_to"], details["disabled_now"] = res.Reason, res.WasRegistered, res.SentTo, res.DisabledNow
				details["scscf_registered"], details["scscf_ended"], details["scscf_contacts"] = res.SCSCFRegistered, res.SCSCFEnded, res.SCSCFContacts
			}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "subscriber.deregister", TargetType: "subscriber", TargetID: in.IMSI, Result: audit.ResultFailure, Error: err.Error(), Details: details})
				return nil, subErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "subscriber.deregister", TargetType: "subscriber", TargetID: in.IMSI, Details: details})
			return &struct{ Body subscribers.DeregisterResult }{Body: *res}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getSubscriberRegistration", Method: http.MethodGet, Path: "/subscribers/{imsi}/registration",
		Summary: "The S-CSCF's live view of the subscriber's IMS registration: its state and the phones bound to it", Tags: tags},
		func(ctx context.Context, in *imsiPath) (*struct{ Body subscribers.Registration }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			x, err := svc.Get(ctx, in.IMSI)
			if err != nil {
				return nil, subErr(err)
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, huma.Error503ServiceUnavailable(err.Error())
			}
			site := st.Live()
			impus := subscribers.IMPUs(x.IMSI, site.HomeDomainOf(x.IMSI), append([]string{x.MSISDN}, x.ExtraMSISDNs...))
			return &struct{ Body subscribers.Registration }{Body: *subscribers.ReadRegistration(ctx, s.d.Agent, impus, time.Now())}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteSubscriber", Method: http.MethodDelete, Path: "/subscribers/{imsi}", Summary: "Remove a subscriber from the HSS", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *imsiPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			if err := svc.Delete(ctx, in.IMSI); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "subscriber.delete", TargetType: "subscriber", TargetID: in.IMSI, Result: audit.ResultFailure, Error: err.Error()})
				return nil, subErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "subscriber.delete", TargetType: "subscriber", TargetID: in.IMSI})
			s.mmtelHook(ctx, "delete", in.IMSI, func(mmadmin.Settings) error {
				return s.voicemailDelete(ctx, in.IMSI, func() error { return s.d.MMTel.Delete(ctx, in.IMSI) })
			})
			return nil, nil
		})
}
