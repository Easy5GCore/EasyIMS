package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/sms"
	"github.com/paulmataruso/easyims/internal/smssend"
)

// Sending SMS from EasyIMS (ADR-0039). Permission sms.send sends, cancels
// and manages the recipient lists and the limits; sms.read reads the
// history (without text) and the lists; sms.content (audited) reads the
// text of a send. The same operations work with an API token that holds
// the permission. The audit log records recipient counts, sender and
// outcome of a send, never its text or its recipients.

// sendBackend gives the sender the SMSC, its password and the subscribers.
type sendBackend struct{ s *Server }

func (b sendBackend) SMSC(ctx context.Context) (*sms.Client, string, string, error) {
	c, cfg, err := b.s.smsClient(ctx)
	if err != nil {
		return nil, "", "", err
	}
	return c, net.JoinHostPort(ims.SMSCAPIAddr, strconv.Itoa(cfg.SMPPPort)), cfg.SCAddress, nil
}

func (b sendBackend) Password(ctx context.Context) (string, error) { return b.s.smsPassword(ctx) }

func (b sendBackend) SubscriberNumbers(ctx context.Context) ([]string, error) {
	return b.s.d.Subscribers.Numbers(ctx)
}

// sendErr maps the sender's errors.
func (s *Server) sendErr(err error) error {
	var inv *smssend.Invalid
	var se huma.StatusError
	switch {
	case errors.As(err, &inv):
		return huma.Error422UnprocessableEntity(inv.Error())
	case errors.Is(err, smssend.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, smssend.ErrExists):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, smssend.ErrNothingToCancel):
		return huma.Error409Conflict(err.Error())
	case errors.As(err, &se):
		return err
	}
	return s.internal(err)
}

func actorFor(p *auth.Principal) smssend.Actor {
	return smssend.Actor{UserID: p.UserID, Name: p.Username, Via: p.Via}
}

// SMSSendSettings is the sending settings and the service centre address
// (always an allowed sender).
type SMSSendSettings struct {
	smssend.SendSettings
	SCAddress string `json:"sc_address" doc:"The service centre address: always an allowed sender, the default when none is set"`
}

type smsSendIDIn struct {
	ID uint64 `path:"id"`
}

// SMSRecipients is a page of a send's recipients.
type SMSRecipients struct {
	Items []smssend.SendRecipient `json:"items"`
	Total int                     `json:"total"`
}

// SMSListBody creates or replaces a recipient list.
type SMSListBody struct {
	Name        string   `json:"name" minLength:"1" maxLength:"80"`
	Description string   `json:"description,omitempty" required:"false" maxLength:"255"`
	Numbers     []string `json:"numbers" maxItems:"100000" doc:"One number each; \"+\" and digits is international. Repeats are dropped"`
}

func (s *Server) registerSMSSend() {
	tags := []string{"sms"}
	s.smsSend = smssend.New(s.d.DB, s.d.Jobs, sendBackend{s}, s.d.Log)
	s.smsSend.OnFinish = func(x smssend.SendRecord) {
		res := audit.ResultSuccess
		errText := ""
		if x.State == smssend.StateFailed || x.State == smssend.StateInterrupted {
			res, errText = audit.ResultFailure, x.Error
		}
		s.auditWrite(context.Background(), audit.Entry{Actor: audit.Actor{Type: "system", Name: "sms send"}, Action: "sms.send.finish", TargetType: "sms_send",
			TargetID: strconv.FormatUint(x.ID, 10), Result: res, Error: errText,
			Details: map[string]any{"state": x.State, "recipients": x.Recipients, "delivered": x.Counts.Delivered, "failed": x.Counts.Failed,
				"cancelled": x.Counts.Cancelled, "waiting": x.Counts.Submitted, "sender": x.Sender}})
	}
	if s.d.DB != nil { // not when only the OpenAPI document is built
		if err := s.smsSend.Recover(context.Background()); err != nil {
			s.d.Log.Warn("recover SMS sends", "err", err)
		}
	}

	huma.Register(s.api, huma.Operation{OperationID: "getSMSSendSettings", Method: http.MethodGet, Path: "/sms/send/settings",
		Summary: "Sending settings: allowed senders, rate limit and the other limits", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body SMSSendSettings }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			set, err := s.smsSend.Settings(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			out := SMSSendSettings{SendSettings: set}
			if st, err := s.d.IMS.Load(ctx); err == nil {
				live := st.Live()
				live.Normalize()
				out.SCAddress = live.SMSC.SCAddress
			}
			return &struct{ Body SMSSendSettings }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "saveSMSSendSettings", Method: http.MethodPut, Path: "/sms/send/settings",
		Summary: "Save the sending settings (they apply to the next send)", Tags: tags},
		func(ctx context.Context, in *struct{ Body smssend.SendSettings }) (*struct{ Body smssend.SendSettings }, error) {
			if _, err := require(ctx, auth.PermSMSSend); err != nil {
				return nil, err
			}
			set := in.Body
			if probs := set.Normalize(); len(probs) > 0 {
				return nil, huma.Error422UnprocessableEntity(strings.Join(probs, "; "))
			}
			if err := smssend.SaveSettings(ctx, s.d.DB, set); err != nil {
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "sms.send.settings", TargetType: "sms", Result: audit.ResultSuccess,
				Details: map[string]any{"allowed_senders": set.AllowedSenders, "default_sender": set.DefaultSender, "rate_per_minute": set.RatePerMinute,
					"max_recipients": set.MaxRecipients, "max_parts": set.MaxParts, "allow_flash": set.AllowFlash}})
			return &struct{ Body smssend.SendSettings }{Body: set}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "previewSMSSend", Method: http.MethodPost, Path: "/sms/send/preview",
		Summary: "What a send would do (part count, recipients, problems), without sending anything", Tags: tags},
		func(ctx context.Context, in *struct{ Body smssend.SendRequest }) (*struct{ Body smssend.SendPreview }, error) {
			if _, err := require(ctx, auth.PermSMSSend); err != nil {
				return nil, err
			}
			p, err := s.smsSend.Preview(ctx, in.Body)
			if err != nil {
				return nil, s.sendErr(err)
			}
			return &struct{ Body smssend.SendPreview }{Body: *p}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "sendSMS", Method: http.MethodPost, Path: "/sms/send",
		Summary: "Send an SMS to numbers, every subscriber or a saved list, as a job with per-recipient results", Tags: tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *struct{ Body smssend.SendRequest }) (*struct{ Body smssend.SendRecord }, error) {
			p, err := require(ctx, auth.PermSMSSend)
			if err != nil {
				return nil, err
			}
			x, err := s.smsSend.Start(ctx, in.Body, actorFor(p))
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "sms.send.start", TargetType: "sms_send", Result: audit.ResultFailure, Error: err.Error(),
					Details: map[string]any{"source": in.Body.Source, "sender": in.Body.Sender, "via": p.Via}})
				return nil, s.sendErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "sms.send.start", TargetType: "sms_send", TargetID: strconv.FormatUint(x.ID, 10), Result: audit.ResultSuccess,
				Details: map[string]any{"recipients": x.Recipients, "sender": x.Sender, "source": x.Source, "list": x.ListName, "parts": x.Parts,
					"flash": x.Flash, "characters": x.Chars, "via": p.Via}})
			return &struct{ Body smssend.SendRecord }{Body: *x}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listSMSSends", Method: http.MethodGet, Path: "/sms/sends",
		Summary: "The send history, newest first, without message text", Tags: tags},
		func(ctx context.Context, in *struct {
			Limit int `query:"limit" default:"100" minimum:"1" maximum:"1000"`
		}) (*struct{ Body []smssend.SendRecord }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			if set, err := s.smsSend.Settings(ctx); err == nil {
				_ = s.smsSend.Store().Sweep(ctx, set)
			}
			out, err := s.smsSend.Store().Sends(ctx, in.Limit)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []smssend.SendRecord }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getSMSSend", Method: http.MethodGet, Path: "/sms/sends/{id}",
		Summary: "One send with its counts; delivery is brought up to date from the SMSC's records first", Tags: tags},
		func(ctx context.Context, in *smsSendIDIn) (*struct{ Body smssend.SendRecord }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			x, err := s.smsSend.Store().GetSend(ctx, in.ID, false)
			if err != nil {
				return nil, s.sendErr(err)
			}
			if x.Counts.Submitted > 0 {
				if _, err := s.smsSend.Refresh(ctx, in.ID); err == nil {
					x, _ = s.smsSend.Store().GetSend(ctx, in.ID, false)
				}
			}
			return &struct{ Body smssend.SendRecord }{Body: *x}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listSMSSendRecipients", Method: http.MethodGet, Path: "/sms/sends/{id}/recipients",
		Summary: "A send's recipients and what became of each", Tags: tags},
		func(ctx context.Context, in *struct {
			ID     uint64 `path:"id"`
			State  string `query:"state" required:"false" enum:"pending,submitted,delivered,failed,cancelled,"`
			Limit  int    `query:"limit" default:"200" minimum:"1" maximum:"1000"`
			Offset int    `query:"offset" default:"0" minimum:"0"`
		}) (*struct{ Body SMSRecipients }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			if _, err := s.smsSend.Store().GetSend(ctx, in.ID, false); err != nil {
				return nil, s.sendErr(err)
			}
			items, total, err := s.smsSend.Store().Recipients(ctx, in.ID, in.State, in.Limit, in.Offset)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body SMSRecipients }{Body: SMSRecipients{Items: items, Total: total}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "revealSMSSend", Method: http.MethodPost, Path: "/sms/sends/{id}/reveal",
		Summary: "A send with its text. Every reveal is written to the audit log (without the text)", Tags: tags},
		func(ctx context.Context, in *smsSendIDIn) (*struct{ Body smssend.SendRecord }, error) {
			if _, err := require(ctx, auth.PermSMSContent); err != nil {
				return nil, err
			}
			x, err := s.smsSend.Store().GetSend(ctx, in.ID, true)
			if err != nil {
				return nil, s.sendErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "sms.content.reveal", TargetType: "sms_send", TargetID: strconv.FormatUint(in.ID, 10), Result: audit.ResultSuccess,
				Details: map[string]any{"recipients": x.Recipients, "sender": x.Sender}})
			return &struct{ Body smssend.SendRecord }{Body: *x}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "cancelSMSSend", Method: http.MethodPost, Path: "/sms/sends/{id}/cancel",
		Summary: "Stop a running send: nothing more is handed over and messages still waiting in the SMSC's queue are withdrawn", Tags: tags},
		func(ctx context.Context, in *smsSendIDIn) (*struct{ Body smssend.SendRecord }, error) {
			if _, err := require(ctx, auth.PermSMSSend); err != nil {
				return nil, err
			}
			n, err := s.smsSend.Cancel(ctx, in.ID)
			id := strconv.FormatUint(in.ID, 10)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "sms.send.cancel", TargetType: "sms_send", TargetID: id, Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.sendErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "sms.send.cancel", TargetType: "sms_send", TargetID: id, Result: audit.ResultSuccess, Details: map[string]any{"withdrawn": n}})
			x, err := s.smsSend.Store().GetSend(ctx, in.ID, false)
			if err != nil {
				return nil, s.sendErr(err)
			}
			return &struct{ Body smssend.SendRecord }{Body: *x}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listSMSLists", Method: http.MethodGet, Path: "/sms/lists",
		Summary: "Saved recipient lists", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []smssend.RecipientList }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			l, err := s.smsSend.Store().Lists(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body []smssend.RecipientList }{Body: l}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getSMSList", Method: http.MethodGet, Path: "/sms/lists/{id}",
		Summary: "A recipient list with its numbers", Tags: tags},
		func(ctx context.Context, in *smsSendIDIn) (*struct{ Body smssend.RecipientList }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			l, err := s.smsSend.Store().GetList(ctx, in.ID)
			if err != nil {
				return nil, s.sendErr(err)
			}
			return &struct{ Body smssend.RecipientList }{Body: *l}, nil
		})

	save := func(ctx context.Context, id uint64, b SMSListBody, action string) (*smssend.RecipientList, error) {
		p, err := require(ctx, auth.PermSMSSend)
		if err != nil {
			return nil, err
		}
		numbers, bad, dups := smssend.NormaliseList(b.Numbers)
		if len(bad) > 0 {
			shown := bad
			if len(shown) > 5 {
				shown = shown[:5]
			}
			return nil, huma.Error422UnprocessableEntity("not numbers: " + strings.Join(shown, ", "))
		}
		name := strings.TrimSpace(b.Name)
		if name == "" {
			return nil, huma.Error422UnprocessableEntity("the list needs a name")
		}
		nid, err := s.smsSend.Store().SaveList(ctx, id, name, strings.TrimSpace(b.Description), numbers, p.Username)
		if err != nil {
			s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "sms_list", TargetID: strconv.FormatUint(id, 10), Result: audit.ResultFailure, Error: err.Error()})
			return nil, s.sendErr(err)
		}
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "sms_list", TargetID: strconv.FormatUint(nid, 10), Result: audit.ResultSuccess,
			Details: map[string]any{"name": name, "recipients": len(numbers), "duplicates": dups}})
		return s.smsSend.Store().GetList(ctx, nid)
	}
	huma.Register(s.api, huma.Operation{OperationID: "createSMSList", Method: http.MethodPost, Path: "/sms/lists",
		Summary: "Save a recipient list", Tags: tags, DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *struct{ Body SMSListBody }) (*struct{ Body smssend.RecipientList }, error) {
			l, err := save(ctx, 0, in.Body, "sms.list.create")
			if err != nil {
				return nil, err
			}
			return &struct{ Body smssend.RecipientList }{Body: *l}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "updateSMSList", Method: http.MethodPut, Path: "/sms/lists/{id}",
		Summary: "Replace a recipient list", Tags: tags},
		func(ctx context.Context, in *struct {
			ID   uint64 `path:"id"`
			Body SMSListBody
		}) (*struct{ Body smssend.RecipientList }, error) {
			l, err := save(ctx, in.ID, in.Body, "sms.list.update")
			if err != nil {
				return nil, err
			}
			return &struct{ Body smssend.RecipientList }{Body: *l}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "deleteSMSList", Method: http.MethodDelete, Path: "/sms/lists/{id}",
		Summary: "Delete a recipient list", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *smsSendIDIn) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSMSSend); err != nil {
				return nil, err
			}
			err := s.smsSend.Store().DeleteList(ctx, in.ID)
			res, et := audit.ResultSuccess, ""
			if err != nil {
				res, et = audit.ResultFailure, err.Error()
			}
			s.auditWrite(ctx, audit.Entry{Action: "sms.list.delete", TargetType: "sms_list", TargetID: strconv.FormatUint(in.ID, 10), Result: res, Error: et})
			if err != nil {
				return nil, s.sendErr(err)
			}
			return nil, nil
		})
}
