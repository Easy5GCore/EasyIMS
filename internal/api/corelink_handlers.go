package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/coreimport"
	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/jobs"
	mmadmin "github.com/paulmataruso/easyims/internal/mmtel/admin"
)

// CoreLinkState is the link to an EasyOpen5GS core as the Packet core page
// shows it. It never carries the link token.
type CoreLinkState struct {
	Linked       bool       `json:"linked" doc:"EasyIMS is paired with an EasyOpen5GS core"`
	CoreURL      string     `json:"core_url,omitempty" required:"false" doc:"The core's API address"`
	CoreUI       string     `json:"core_ui_url,omitempty" required:"false" doc:"The core's web UI"`
	CoreVersion  string     `json:"core_version,omitempty" required:"false"`
	LinkID       string     `json:"link_id,omitempty" required:"false"`
	Scopes       []string   `json:"scopes" doc:"What the core granted this link"`
	CanReadSubs  bool       `json:"can_read_subscribers" doc:"The link may list the core's subscribers (subscribers.read)"`
	CanCopyKeys  bool       `json:"can_copy_keys" doc:"The link may copy SIM keys (subscribers.keys): needed to import. Fixed when the pairing link was made"`
	CanIMSAccess bool       `json:"can_give_ims_access" doc:"The link may give subscribers the ims session on the core (subscribers.ims_access)"`
	PairedAt     *time.Time `json:"paired_at,omitempty" required:"false"`
	PairedBy     string     `json:"paired_by,omitempty" required:"false"`
	LastContact  *time.Time `json:"last_contact,omitempty" required:"false" doc:"The last heartbeat the core accepted"`
	LastError    string     `json:"last_error,omitempty" required:"false" doc:"Why the last heartbeat failed, if it did"`
	ImportActive bool       `json:"import_running" doc:"A subscriber import is running"`
	// Nodes: a high-availability core's nodes, which the link follows.
	Nodes      []CoreLinkNode `json:"nodes" doc:"The core's nodes when it is a high-availability pair (from its manifest): EasyIMS reaches whichever is active, each with its own CA. Empty: a single core, reached at core_url"`
	ActiveNode string         `json:"active_node,omitempty" required:"false" doc:"The node that answered the link last"`
}

// CoreLinkNode is one node of a high-availability core.
type CoreLinkNode struct {
	Node     string `json:"node" doc:"a or b"`
	Hostname string `json:"hostname,omitempty" required:"false"`
	URL      string `json:"url" doc:"The node's API address"`
	Pin      string `json:"pin" doc:"The pin of the node's CA (sha256 of its certificate), learned from the core's manifest"`
	Role     string `json:"role,omitempty" required:"false" doc:"The node's role in the last manifest read"`
}

func (s *Server) coreLinkState(ctx context.Context) (*CoreLinkState, error) {
	out := &CoreLinkState{Scopes: []string{}, ImportActive: s.coreGate.Running(), Nodes: []CoreLinkNode{}}
	l, err := s.d.CoreLink.Link(ctx)
	if err != nil {
		return nil, err
	}
	if l == nil {
		return out, nil
	}
	paired := l.PairedAt
	out.Linked, out.CoreURL, out.CoreUI, out.CoreVersion, out.LinkID = true, l.Base, l.CoreUI, l.CoreVersion, l.LinkID
	out.Scopes, out.PairedAt, out.PairedBy, out.LastError = l.Scopes, &paired, l.PairedBy, l.LastError
	if out.Scopes == nil {
		out.Scopes = []string{}
	}
	if !l.LastContact.IsZero() {
		c := l.LastContact
		out.LastContact = &c
	}
	out.CanReadSubs, out.CanCopyKeys, out.CanIMSAccess = l.Has(corelink.ScopeRead), l.Has(corelink.ScopeKeys), l.Has(corelink.ScopeAccess)
	for _, n := range l.Nodes {
		out.Nodes = append(out.Nodes, CoreLinkNode{Node: n.Node, Hostname: n.Hostname, URL: n.Base, Pin: n.Pin, Role: n.Role})
	}
	out.ActiveNode = l.ActiveNode
	return out, nil
}

// coreErr maps an error of the link, the core or the import to HTTP.
func coreErr(err error) error {
	var ce *corelink.Error
	var he huma.StatusError
	switch {
	case errors.Is(err, corelink.ErrNotLinked):
		return huma.Error404NotFound("EasyIMS is not linked to a core: paste a pairing link from EasyOpen5GS on the Packet core page")
	case errors.Is(err, corelink.ErrPairingLink), errors.Is(err, corelink.ErrPin):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, coreimport.ErrKeysScope):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, coreimport.ErrRunning):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, coreimport.ErrNeedIMSIs):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.As(err, &he):
		return err
	case errors.As(err, &ce):
		if ce.Code == "link.scope_missing" {
			return huma.Error409Conflict("the link was not granted that scope: " + ce.Detail)
		}
		return huma.Error502BadGateway(ce.Error())
	}
	return huma.Error502BadGateway(err.Error())
}

// coreHooks keeps MMTel and voicemail in step with imported subscribers,
// as POST and PATCH /subscribers do.
type coreHooks struct {
	s    *Server
	user string
}

func (h coreHooks) Created(ctx context.Context, imsi, msisdn string) {
	h.s.mmtelHook(ctx, "create", imsi, func(set mmadmin.Settings) error {
		_, err := h.s.d.MMTel.Provision(ctx, map[string]string{imsi: msisdn}, h.user, set)
		return err
	})
}

func (h coreHooks) Overwritten(ctx context.Context, imsi, msisdn string) {
	h.s.mmtelHook(ctx, "update", imsi, func(set mmadmin.Settings) error {
		if _, err := h.s.d.MMTel.Provision(ctx, map[string]string{imsi: msisdn}, h.user, set); err != nil {
			return err
		}
		return h.s.voicemailRenumber(ctx, imsi, msisdn, func() error { return h.s.d.MMTel.SyncMSISDN(ctx, imsi, msisdn) })
	})
}

func (s *Server) coreRunner(c coreimport.Core, user string) *coreimport.Runner {
	return &coreimport.Runner{Core: c, HSS: s.d.Subscribers, Sync: coreimport.DBSync{DB: s.d.DB}, Hooks: coreHooks{s: s, user: user}}
}

func (s *Server) registerCoreLink() {
	tags := []string{"packet-core"}
	svc := s.d.CoreLink

	huma.Register(s.api, huma.Operation{OperationID: "getCoreLink", Method: http.MethodGet, Path: "/packet-core/link",
		Summary: "The link to an EasyOpen5GS core: whether EasyIMS is paired, what the core granted (scopes), the last heartbeat. Never the link token", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body CoreLinkState }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := s.coreLinkState(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body CoreLinkState }{Body: *st}, nil
		})

	type pairIn struct {
		Body struct {
			PairingLink string `json:"pairing_link" minLength:"12" maxLength:"2048" doc:"The eo5glink:// text made on EasyOpen5GS (IMS, Pair with EasyIMS). One use; it holds the core's address, a one-time code and the CA pin"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "pairCoreLink", Method: http.MethodPost, Path: "/packet-core/link/pair",
		Summary: "Pair EasyIMS with an EasyOpen5GS core (subscribers only): checks the core's CA against the link's pin, exchanges the code for the link token and stores it encrypted. No IMS settings are sent, so the core's IMS section stays editable", Tags: tags},
		func(ctx context.Context, in *pairIn) (*struct{ Body CoreLinkState }, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			l, err := svc.Pair(ctx, in.Body.PairingLink, p.Username)
			if err != nil {
				if errors.Is(err, corelink.ErrPairingLink) || errors.Is(err, corelink.ErrPin) || corelink.Code(err) != "" {
					// the error text never holds the code, the pin or a token
					s.auditWrite(ctx, audit.Entry{Action: "corelink.pair", TargetType: "easyopen5gs", Result: audit.ResultFailure, Error: err.Error()})
				} else {
					s.auditWrite(ctx, audit.Entry{Action: "corelink.pair", TargetType: "easyopen5gs", Result: audit.ResultFailure, Error: "could not pair"})
				}
				return nil, coreErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "corelink.pair", TargetType: "easyopen5gs", TargetID: l.LinkID,
				Details: map[string]any{"core": l.Base, "scopes": l.Scopes, "copies_keys": l.Has(corelink.ScopeKeys)}})
			st, err := s.coreLinkState(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body CoreLinkState }{Body: *st}, nil
		})

	type unlinkOut struct {
		Body struct {
			Note string `json:"note,omitempty" required:"false" doc:"Set when the core could not be told: remove the link on EasyOpen5GS too"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "unlinkCoreLink", Method: http.MethodDelete, Path: "/packet-core/link",
		Summary: "Unlink from the core: tells the core (detach), then forgets the link token and the import history. Subscribers already imported stay", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*unlinkOut, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			if s.coreGate.Running() {
				return nil, huma.Error409Conflict("a subscriber import is running: wait for it to finish")
			}
			cur, _ := svc.Link(ctx)
			note, err := svc.Unlink(ctx)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "corelink.unpair", TargetType: "easyopen5gs", Result: audit.ResultFailure, Error: err.Error()})
				return nil, coreErr(err)
			}
			id := ""
			if cur != nil {
				id = cur.LinkID
			}
			s.auditWrite(ctx, audit.Entry{Action: "corelink.unpair", TargetType: "easyopen5gs", TargetID: id, Details: map[string]any{"core_told": note == ""}})
			out := &unlinkOut{}
			out.Body.Note = note
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "previewCoreImport", Method: http.MethodGet, Path: "/packet-core/link/subscribers/preview",
		Summary: "What importing the core's subscribers would do: which are new, already in EasyIMS (skipped, or overwritten by a force overwrite), not IMS subscribers (no MSISDN, no keys) or in conflict over a phone number. Reads the core's list only; no SIM keys are fetched", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body coreimport.CorePreview }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			c, l, err := svc.Client(ctx)
			if err != nil {
				return nil, coreErr(err)
			}
			defer svc.Done(c)
			if !l.Has(corelink.ScopeRead) {
				return nil, huma.Error409Conflict("the link was not granted subscribers.read: make a new pairing link on EasyOpen5GS")
			}
			pv, err := coreimport.Build(ctx, c, s.d.Subscribers, coreimport.DBSync{DB: s.d.DB}, l.LinkID, l.Has(corelink.ScopeKeys))
			if err != nil {
				return nil, coreErr(err)
			}
			return &struct{ Body coreimport.CorePreview }{Body: *pv}, nil
		})

	type importIn struct {
		Body struct {
			IMSIs     []string `json:"imsis,omitempty" required:"false" maxItems:"100000" doc:"Import only these subscribers. Empty: every new subscriber. Required with overwrite"`
			Overwrite bool     `json:"overwrite,omitempty" required:"false" doc:"Force overwrite: replace the SIM keys, AMF and phone numbers of the listed subscribers that already exist with the core's. Everything else (enabled, ICCID, SIM secrets, iFC/Sh/XCAP data, call settings, voicemail, SQN) is kept. Needs imsis"`
			IMSAccess bool     `json:"ims_access,omitempty" required:"false" doc:"Also give the subscribers the ims (and xcap) sessions on the core; phones re-attach to get them"`
		}
	}
	type importOut struct {
		Body struct {
			JobID uint64 `json:"job_id" doc:"The import's job: progress and the summary (created, overwritten, skipped, failed) are on it"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "startCoreImport", Method: http.MethodPost, Path: "/packet-core/link/subscribers/import",
		Summary: "Import the core's subscribers into the HSS as a job. New subscribers are created with the IMS profile (ims APN, IMS subscription, default iFC and Sh, MMTel); existing ones are skipped unless overwrite is set. SIM keys go from the core to the HSS, 100 at a time, and are never logged or shown",
		Tags:    tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *importIn) (*importOut, error) {
			p, err := require(ctx, auth.PermSubscribersWrite)
			if err != nil {
				return nil, err
			}
			if in.Body.Overwrite && len(in.Body.IMSIs) == 0 {
				return nil, huma.Error422UnprocessableEntity(coreimport.ErrNeedIMSIs.Error())
			}
			c, l, err := svc.Client(ctx)
			if err != nil {
				return nil, coreErr(err)
			}
			defer svc.Done(c)
			if !l.Has(corelink.ScopeKeys) {
				return nil, coreErr(coreimport.ErrKeysScope)
			}
			if in.Body.IMSAccess && !l.Has(corelink.ScopeAccess) {
				return nil, huma.Error409Conflict("the link was not granted subscribers.ims_access: untick \"Also give them IMS access on the core\" or make a new pairing link")
			}
			release, err := s.coreGate.Acquire()
			if err != nil {
				return nil, coreErr(err)
			}
			req := coreimport.Request{LinkID: l.LinkID, IMSIs: in.Body.IMSIs, Overwrite: in.Body.Overwrite, IMSAccess: in.Body.IMSAccess, KeysScope: true}
			runner := s.coreRunner(c, p.Username)
			actor, target := actorOf(ctx), l.Base
			var plan *coreimport.Plan
			var writeErr error
			id, err := s.d.Jobs.Start(ctx, jobs.Spec{Kind: "subscribers.import_core", Title: "Import subscribers from EasyOpen5GS", CreatedBy: p.UserID,
				Trigger: "Subscribers, Import from core",
				Input:   map[string]any{"chosen": len(req.IMSIs), "overwrite": req.Overwrite, "ims_access": req.IMSAccess, "core": target},
				Steps: []jobs.Step{
					{Name: "Read the core's subscribers and decide what to write", Do: func(sc *jobs.StepContext) error {
						defer func() {
							if plan == nil {
								release()
							}
						}()
						pl, err := runner.Prepare(sc, req)
						if err != nil {
							return err
						}
						plan = pl
						c := pl.Result
						sc.Detail(fmt.Sprintf("%d new, %d to overwrite, %d skipped, %d failed already", len(pl.Create), len(pl.Over), c.Skipped, c.Failed))
						return nil
					}},
					{Name: "Give the subscribers IMS access on the core", Do: func(sc *jobs.StepContext) error {
						if !req.IMSAccess {
							sc.Detail("not asked for")
							return nil
						}
						runner.GrantAccess(sc, plan, sc.Detail)
						sc.Detail(fmt.Sprintf("%d given the ims session, %d failed", plan.Result.IMSAccessAdded, plan.Result.IMSAccessFail))
						return nil
					}},
					{Name: "Fetch the SIM keys (100 at a time) and write the subscribers", Do: func(sc *jobs.StepContext) error {
						defer release()
						writeErr = runner.Write(sc, plan, func(done, total int) { sc.Detail(fmt.Sprintf("%d of %d written", done, total)) })
						s.auditCoreImport(context.WithoutCancel(ctx), actor, target, req, plan, writeErr)
						res := plan.Result
						sc.Detail(fmt.Sprintf("%d created, %d overwritten, %d skipped, %d failed", res.Created, res.Overwritten, res.Skipped, res.Failed))
						return writeErr
					}},
				},
				Result: func(*jobs.StepContext) any {
					if plan == nil {
						return nil
					}
					return plan.Result
				},
			})
			if err != nil {
				release()
				return nil, s.internal(err)
			}
			out := &importOut{}
			out.Body.JobID = id
			return out, nil
		})
}

// auditCoreImport records an import: counts and the IMSIs created or
// overwritten, never keys.
func (s *Server) auditCoreImport(ctx context.Context, actor audit.Actor, target string, req coreimport.Request, pl *coreimport.Plan, err error) {
	res := pl.Result
	var created, over []string
	for _, r := range res.Rows {
		switch r.Action {
		case coreimport.ActionCreated:
			created = append(created, r.IMSI)
		case coreimport.ActionOverwritten:
			over = append(over, r.IMSI)
		}
	}
	e := audit.Entry{Actor: actor, Action: "subscriber.import", TargetType: "easyopen5gs", TargetID: target,
		Details: map[string]any{"created": res.Created, "overwritten": res.Overwritten, "skipped": res.Skipped, "failed": res.Failed,
			"ims_access_added": res.IMSAccessAdded, "imsis": created}}
	if err != nil {
		e.Result, e.Error = audit.ResultFailure, err.Error()
	}
	s.auditWrite(ctx, e)
	if req.Overwrite {
		s.auditWrite(ctx, audit.Entry{Actor: actor, Action: "subscriber.import.overwrite", TargetType: "easyopen5gs", TargetID: target,
			Details: map[string]any{"overwritten": res.Overwritten, "imsis": over}})
	}
	s.auditWrite(ctx, audit.Entry{Actor: actor, Action: "corelink.keys_read", TargetType: "easyopen5gs", TargetID: target,
		Details: map[string]any{"subscribers": len(pl.Create) + len(pl.Over)}})
}
