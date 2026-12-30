package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/mmtel/admin"
	"github.com/paulmataruso/easyims/internal/mmtel/daemon"
	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
	"github.com/paulmataruso/easyims/internal/subscribers"
)

// MMTelState is the MMTel settings with what the GUI needs to edit them.
type MMTelState struct {
	MMTel ims.MMTel `json:"mmtel"`
	// Deployed says whether the IMS has been deployed at least once.
	Deployed bool `json:"deployed"`
	// Problems are the MMTel section's validation problems.
	Problems []string `json:"problems"`
	// Addresses are the host's addresses, for the Ut address.
	Addresses []AddressOption `json:"addresses"`
	Domain    string          `json:"domain"`
	// PCSCFIP is the address Ut uses when it has none of its own.
	PCSCFIP string `json:"pcscf_ip"`
	// XCAPNames are the names phones may use as the XCAP root.
	XCAPNames []string `json:"xcap_names"`
	// FactoryURIs are the conference factory URIs the TAS recognises.
	FactoryURIs []string `json:"factory_uris"`
	// EmergencyNumbers can never be forwarding targets.
	EmergencyNumbers []string `json:"emergency_numbers"`
	// ExternalAS is the application server address set in IMS setup; it
	// must be cleared before the built-in TAS is turned on.
	ExternalAS string `json:"external_as"`
}

func (s *Server) mmtelState(ctx context.Context) (*MMTelState, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return nil, err
	}
	eff := st.Site
	eff.Normalize()
	on := eff
	on.MMTel.Enabled = true
	out := &MMTelState{MMTel: eff.MMTel, Deployed: st.Deployed, Problems: []string{}, Addresses: []AddressOption{}, Domain: eff.Domain,
		PCSCFIP: eff.PCSCF.IP, XCAPNames: ims.XCAPNames(on), FactoryURIs: ims.FactoryURIs(eff),
		EmergencyNumbers: append([]string{}, eff.PSTN.Emergency.Numbers...), ExternalAS: eff.SCSCF.ASIP}
	if out.XCAPNames == nil {
		out.XCAPNames = []string{}
	}
	for _, p := range eff.Problems() {
		if strings.HasPrefix(p, "MMTel: ") {
			out.Problems = append(out.Problems, strings.TrimPrefix(p, "MMTel: "))
		}
	}
	if h, err := s.d.Agent.Host(ctx); err == nil {
		out.Addresses = hostAddresses(h)
	}
	return out, nil
}

// mmtelErr maps the service's errors to HTTP statuses.
func mmtelErr(err error) error {
	var ce *simservs.CheckError
	switch {
	case errors.Is(err, admin.ErrNotDeployed):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, admin.ErrConflict):
		return huma.Error412PreconditionFailed(err.Error())
	case errors.Is(err, admin.ErrInvalid), errors.As(err, &ce):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), admin.ErrInvalid.Error()+": "))
	case errors.Is(err, admin.ErrNotFound), errors.Is(err, subscribers.ErrNotFound):
		return huma.Error404NotFound(err.Error())
	}
	return huma.Error503ServiceUnavailable(err.Error())
}

// mmtelHook keeps the MMTel documents in step with the HSS after a
// subscriber change, when MMTel is on. It never fails the HSS change: a
// document missed here is created on the phone's first Ut request or by
// "Provision all".
func (s *Server) mmtelHook(ctx context.Context, what, imsi string, fn func(set admin.Settings) error) {
	if s.d.MMTel == nil {
		return
	}
	st, err := s.d.IMS.Load(ctx)
	if err != nil || !st.Deployed || !st.Site.MMTel.Enabled {
		return
	}
	if err := fn(ims.MMTelSettings(st.Site)); err != nil && !errors.Is(err, admin.ErrNotDeployed) {
		s.d.Log.Warn("mmtel: keeping services in step with the HSS", "change", what, "imsi", imsi, "err", err)
	}
}

// mmtelTarget finds a subscriber's MSISDN and the site's MMTel rules.
func (s *Server) mmtelTarget(ctx context.Context, imsi string) (string, admin.Settings, error) {
	sub, err := s.d.Subscribers.Get(ctx, imsi)
	if err != nil {
		return "", admin.Settings{}, err
	}
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return "", admin.Settings{}, err
	}
	return sub.MSISDN, ims.MMTelSettings(st.Site), nil
}

// UnsupportedRules is the list of subscribers with rules the TAS cannot
// evaluate.
type UnsupportedRules struct {
	Items []admin.UnsupportedSubscriber `json:"items"`
	Total int                           `json:"total"`
}

type servicesFormInput struct {
	IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
	Body struct {
		Form   simservs.Form `json:"form"`
		Expect int           `json:"expect" minimum:"0" doc:"The version the change is based on (0 when the services did not exist yet)"`
	}
}

type servicesXMLInput struct {
	IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
	Body struct {
		XML    string `json:"xml" maxLength:"65536" doc:"A whole simservs document"`
		Expect int    `json:"expect" minimum:"0"`
	}
}

type servicesDNDInput struct {
	IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
	Body struct {
		On     bool `json:"on"`
		Expect int  `json:"expect" minimum:"0"`
	}
}

type servicesRollbackInput struct {
	IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
	Body struct {
		Version int `json:"version" minimum:"1"`
		Expect  int `json:"expect" minimum:"0"`
	}
}

type utPasswordInput struct {
	IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
	Body struct {
		Password string `json:"password" maxLength:"128" doc:"New Ut password (8–128 characters); empty removes it"`
	}
}

type servicesHistory struct {
	Items []admin.ServicesVersion `json:"items"`
}

type provisionOutput struct {
	Body struct {
		Created int `json:"created" doc:"Subscribers that got the default services"`
		Total   int `json:"total" doc:"Subscribers in the HSS"`
	}
}

func (s *Server) registerMMTel() {
	tags := []string{"mmtel"}

	huma.Register(s.api, huma.Operation{OperationID: "getMMTel", Method: http.MethodGet, Path: "/mmtel",
		Summary: "MMTel settings: the TAS, the services it offers, subscribers' defaults and Ut", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body MMTelState }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := s.mmtelState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body MMTelState }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "saveMMTel", Method: http.MethodPut, Path: "/mmtel",
		Summary: "Save the MMTel settings without deploying", Tags: tags},
		func(ctx context.Context, in *struct{ Body ims.MMTel }) (*struct{ Body MMTelState }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			site := st.Site
			site.MMTel = in.Body
			if err := s.d.IMS.SaveDraft(ctx, site); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "mmtel.save", TargetType: "mmtel", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "mmtel.save", TargetType: "mmtel", Result: audit.ResultSuccess,
				Details: map[string]any{"enabled": in.Body.Enabled, "ut": in.Body.Ut.Enabled, "ut_auth": in.Body.Ut.Auth, "conference": in.Body.Conference.Enabled}})
			out, err := s.mmtelState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body MMTelState }{Body: *out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deployMMTel", Method: http.MethodPost, Path: "/mmtel/deploy",
		Summary: "Deploy the saved settings. A change to MMTel alone restarts only the TAS and easyims-mmtel; turning it on or off also changes the HSS's iFCs and DNS",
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
				Source: ims.VersionMMTelDeploy, Trigger: "Deploy on the MMTel page"})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "mmtel.deploy", TargetType: "mmtel", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			out := &pstnDeployOutput{}
			out.Body.JobID = id
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getMMTelStatus", Method: http.MethodGet, Path: "/mmtel/status",
		Summary: "Live state of easyims-mmtel: documents, phones registered for Ut, decisions and errors", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body daemon.MMTelStatus }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			eff := st.Site
			eff.Normalize()
			if !eff.MMTel.Enabled {
				return nil, huma.Error409Conflict("MMTel services are off")
			}
			out, err := ims.MMTelStatus(ctx, eff.MMTel)
			if err != nil {
				return nil, huma.Error503ServiceUnavailable("easyims-mmtel is not answering: " + err.Error())
			}
			if out.Active == nil {
				out.Active = map[string]int{}
			}
			return &struct{ Body daemon.MMTelStatus }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "provisionMMTel", Method: http.MethodPost, Path: "/mmtel/provision",
		Summary: "Give every HSS subscriber without supplementary services the default ones (phones may then change them over Ut)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*provisionOutput, error) {
			p, err := require(ctx, auth.PermSubscribersWrite)
			if err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			subs := map[string]string{}
			for off := 0; ; off += 500 {
				page, err := s.d.Subscribers.List(ctx, "", 500, off)
				if err != nil {
					return nil, subErr(err)
				}
				for _, x := range page.Items {
					subs[x.IMSI] = x.MSISDN
				}
				if len(page.Items) < 500 {
					break
				}
			}
			n, err := s.d.MMTel.Provision(ctx, subs, p.Username, ims.MMTelSettings(st.Site))
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "mmtel.provision", TargetType: "mmtel", Result: audit.ResultFailure, Error: err.Error()})
				return nil, mmtelErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "mmtel.provision", TargetType: "mmtel", Details: map[string]any{"created": n, "total": len(subs)}})
			out := &provisionOutput{}
			out.Body.Created, out.Body.Total = n, len(subs)
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listUnsupportedServiceRules", Method: http.MethodGet, Path: "/mmtel/services/unsupported",
		Summary: "Subscribers whose stored services hold a rule with a condition the TAS cannot evaluate (sphere, presence status, external list): a forwarding rule never forwards, a barring rule bars only while \"treat unknown barring conditions as a match\" is on", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body UnsupportedRules }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			list, err := s.d.MMTel.Unsupported(ctx)
			if err != nil {
				return nil, mmtelErr(err)
			}
			return &struct{ Body UnsupportedRules }{Body: UnsupportedRules{Items: list, Total: len(list)}}, nil
		})

	stags := []string{"subscribers"}
	huma.Register(s.api, huma.Operation{OperationID: "getSubscriberServices", Method: http.MethodGet, Path: "/subscribers/{imsi}/services",
		Summary: "A subscriber's supplementary services (forwarding, barring, caller ID) as phones see them over Ut", Tags: stags},
		func(ctx context.Context, in *imsiPath) (*struct{ Body admin.SubscriberServices }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			msisdn, set, err := s.mmtelTarget(ctx, in.IMSI)
			if err != nil {
				return nil, mmtelErr(err)
			}
			x, err := s.d.MMTel.Get(ctx, in.IMSI, msisdn, set)
			if err != nil {
				return nil, mmtelErr(err)
			}
			return &struct{ Body admin.SubscriberServices }{Body: *x}, nil
		})

	// change runs one write and audits it.
	change := func(ctx context.Context, imsi, action string, details map[string]any,
		fn func(msisdn, actor string, set admin.Settings) (*admin.SubscriberServices, error)) (*struct{ Body admin.SubscriberServices }, error) {
		p, err := require(ctx, auth.PermSubscribersWrite)
		if err != nil {
			return nil, err
		}
		msisdn, set, err := s.mmtelTarget(ctx, imsi)
		if err != nil {
			return nil, mmtelErr(err)
		}
		x, err := fn(msisdn, p.Username, set)
		if err != nil {
			s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "subscriber", TargetID: imsi, Result: audit.ResultFailure, Error: err.Error(), Details: details})
			return nil, mmtelErr(err)
		}
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "subscriber", TargetID: imsi, Details: details})
		return &struct{ Body admin.SubscriberServices }{Body: *x}, nil
	}

	huma.Register(s.api, huma.Operation{OperationID: "setSubscriberServices", Method: http.MethodPut, Path: "/subscribers/{imsi}/services",
		Summary: "Save a subscriber's supplementary services from the form; services may be added or removed (phones cannot)", Tags: stags},
		func(ctx context.Context, in *servicesFormInput) (*struct{ Body admin.SubscriberServices }, error) {
			return change(ctx, in.IMSI, "subscriber.services", map[string]any{"via": "form"}, func(msisdn, actor string, set admin.Settings) (*admin.SubscriberServices, error) {
				return s.d.MMTel.PutForm(ctx, in.IMSI, msisdn, in.Body.Form, in.Body.Expect, actor, set)
			})
		})

	huma.Register(s.api, huma.Operation{OperationID: "setSubscriberServicesXML", Method: http.MethodPut, Path: "/subscribers/{imsi}/services/xml",
		Summary: "Replace a subscriber's simservs document (checked against the same rules as Ut)", Tags: stags},
		func(ctx context.Context, in *servicesXMLInput) (*struct{ Body admin.SubscriberServices }, error) {
			return change(ctx, in.IMSI, "subscriber.services", map[string]any{"via": "xml"}, func(msisdn, actor string, set admin.Settings) (*admin.SubscriberServices, error) {
				return s.d.MMTel.PutXML(ctx, in.IMSI, msisdn, in.Body.XML, in.Body.Expect, actor, set)
			})
		})

	huma.Register(s.api, huma.Operation{OperationID: "setSubscriberDND", Method: http.MethodPut, Path: "/subscribers/{imsi}/services/dnd",
		Summary: "Switch Do Not Disturb: calls to the subscriber are refused with the configured response", Tags: stags},
		func(ctx context.Context, in *servicesDNDInput) (*struct{ Body admin.SubscriberServices }, error) {
			return change(ctx, in.IMSI, "subscriber.dnd", map[string]any{"on": in.Body.On}, func(msisdn, actor string, set admin.Settings) (*admin.SubscriberServices, error) {
				return s.d.MMTel.SetDND(ctx, in.IMSI, msisdn, in.Body.On, in.Body.Expect, actor, set)
			})
		})

	huma.Register(s.api, huma.Operation{OperationID: "rollbackSubscriberServices", Method: http.MethodPost, Path: "/subscribers/{imsi}/services/rollback",
		Summary: "Restore an earlier version of a subscriber's services (as a new version)", Tags: stags},
		func(ctx context.Context, in *servicesRollbackInput) (*struct{ Body admin.SubscriberServices }, error) {
			return change(ctx, in.IMSI, "subscriber.services_rollback", map[string]any{"version": in.Body.Version}, func(msisdn, actor string, set admin.Settings) (*admin.SubscriberServices, error) {
				return s.d.MMTel.Rollback(ctx, in.IMSI, msisdn, in.Body.Version, in.Body.Expect, actor, set)
			})
		})

	huma.Register(s.api, huma.Operation{OperationID: "getSubscriberServicesHistory", Method: http.MethodGet, Path: "/subscribers/{imsi}/services/history",
		Summary: "The last 50 changes to a subscriber's services, from phones (Ut) and from EasyIMS", Tags: stags},
		func(ctx context.Context, in *imsiPath) (*struct{ Body servicesHistory }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			h, err := s.d.MMTel.History(ctx, in.IMSI)
			if err != nil {
				return nil, mmtelErr(err)
			}
			return &struct{ Body servicesHistory }{Body: servicesHistory{Items: h}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "setSubscriberUtPassword", Method: http.MethodPut, Path: "/subscribers/{imsi}/services/ut-password",
		Summary: "Set or remove the subscriber's Ut password (HTTP Digest, for phones that use Ut from an address they did not register from); only a hash is stored",
		Tags:    stags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *utPasswordInput) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			msisdn, set, err := s.mmtelTarget(ctx, in.IMSI)
			if err != nil {
				return nil, mmtelErr(err)
			}
			what := map[bool]string{true: "cleared", false: "set"}[in.Body.Password == ""]
			if err := s.d.MMTel.SetUtPassword(ctx, in.IMSI, msisdn, in.Body.Password, set); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "subscriber.ut_password", TargetType: "subscriber", TargetID: in.IMSI, Result: audit.ResultFailure, Error: err.Error()})
				return nil, mmtelErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "subscriber.ut_password", TargetType: "subscriber", TargetID: in.IMSI, Details: map[string]any{"password": what}})
			return nil, nil
		})
}
