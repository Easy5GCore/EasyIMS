package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/mmtel/daemon"
	"github.com/paulmataruso/easyims/internal/mmtel/store"
	"github.com/paulmataruso/easyims/internal/mmtel/vm"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

// Voicemail (ADR-0033): a subscriber's mailbox settings, PIN, message-
// waiting state and messages. Mailboxes live in the mmtel database;
// messages are files in the voicemail instance's spool, read and deleted
// through the agent. Changes that move the counts are reported to
// easyims-mmtel, which sends the message-waiting indications.

// MailboxState is what the subscriber's Voicemail tab shows.
type MailboxState struct {
	Mailbox store.Mailbox `json:"mailbox"`
	// Exists says the mailbox has been set up (Mailbox otherwise holds the
	// defaults a new one gets).
	Exists bool `json:"exists"`
	// SiteEnabled says voicemail runs on this site (as deployed).
	SiteEnabled bool   `json:"site_enabled"`
	Pilot       string `json:"pilot" doc:"The voicemail number"`
	MWISIP      bool   `json:"mwi_sip" doc:"Message waiting by SIP is on"`
	MWISMS      bool   `json:"mwi_sms" doc:"Message waiting by SMS is on (and the built-in SMSC runs)"`
	PINMin      int    `json:"pin_min"`
	// Subscriptions are the phones subscribed to message waiting (SIP).
	Subscriptions []store.MWISub `json:"subscriptions"`
	Greetings     []string       `json:"greetings" doc:"Greetings the subscriber recorded: unavail, busy, greet (name), temp"`
}

// MailboxMessages are a mailbox's messages.
type MailboxMessages struct {
	Messages []agentapi.VoicemailMessage `json:"messages"`
	Counts   agentapi.VoicemailCounts    `json:"counts"`
	// ContentHidden says callers are hidden: seeing them, and playing or
	// deleting messages, needs voicemail.content.
	ContentHidden bool `json:"content_hidden"`
}

type mailboxInput struct {
	IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
	Body struct {
		Enabled       bool `json:"enabled" doc:"Calls the subscriber does not take may go to voicemail, and the subscriber can listen to messages"`
		OnBusy        bool `json:"on_busy" doc:"Busy (and declined) calls go to voicemail"`
		OnNoAnswer    bool `json:"on_no_answer" doc:"Calls not answered go to voicemail (off: the phone handles them, e.g. iPhone Live Voicemail)"`
		OnUnreachable bool `json:"on_unreachable" doc:"Calls while the phone is off or out of coverage go to voicemail"`
	}
}

type mailboxPINInput struct {
	IMSI string `path:"imsi" pattern:"^[0-9]{15}$"`
	Body struct {
		// Action: set (PIN given), generate (a random one, shown once) or
		// clear (the mailbox opens only from the subscriber's own phone).
		Action string `json:"action" enum:"set,generate,clear"`
		PIN    string `json:"pin,omitempty" required:"false" maxLength:"16" doc:"The new PIN (action set)"`
	}
}

type mailboxPINOutput struct {
	Body struct {
		PIN string `json:"pin,omitempty" doc:"The generated PIN (action generate); shown only now"`
	}
}

type vmMessagePath struct {
	IMSI     string `path:"imsi" pattern:"^[0-9]{15}$"`
	Folder   string `path:"folder" enum:"INBOX,Urgent,Old,Work,Family,Friends"`
	ID       string `path:"id" pattern:"^msg[0-9]{4}$"`
	Download bool   `query:"download" doc:"Send as an attachment (audited as a download)"`
}

type mwiOutput struct {
	Body daemon.HookResult
}

// voicemailSite is the deployed site's voicemail settings.
func (s *Server) voicemailSite(ctx context.Context) (ims.Site, bool, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return ims.Site{}, false, err
	}
	if !st.Deployed {
		return st.Site, false, nil
	}
	live := st.Live()
	live.Normalize()
	return live, ims.VoicemailOn(live), nil
}

// vmHook asks easyims-mmtel to record counts or resend indications.
func vmHook(ctx context.Context, site ims.Site, secrets *secretstore.Store, req daemon.HookRequest) (daemon.HookResult, error) {
	var res daemon.HookResult
	token, err := secrets.Get(ctx, ims.MMTelHookSecret())
	if err != nil {
		return res, fmt.Errorf("the voicemail hook token: %w", err)
	}
	b, _ := json.Marshal(req)
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/v1/vm/hook", site.MMTel.ControlPort), bytes.NewReader(b))
	if err != nil {
		return res, err
	}
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set(daemon.TokenHeader, token)
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(hr)
	if err != nil {
		return res, fmt.Errorf("easyims-mmtel is not answering: %w", err)
	}
	defer resp.Body.Close()
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&res)
	if resp.StatusCode != http.StatusOK {
		if res.Error == "" {
			res.Error = resp.Status
		}
		return res, errors.New(res.Error)
	}
	return res, nil
}

// vmReport tells easyims-mmtel a mailbox's counts after a change made here.
func (s *Server) vmReport(ctx context.Context, site ims.Site, box string, c agentapi.VoicemailCounts) {
	if _, err := vmHook(ctx, site, s.d.Secrets, daemon.HookRequest{Op: "counts", Mailbox: box, New: c.New, Old: c.Old, Urgent: c.Urgent, Source: "easyims"}); err != nil {
		s.d.Log.Warn("voicemail: counts not reported to easyims-mmtel (the indication follows at the next change)", "mailbox", box, "err", err)
	}
}

func (s *Server) mailboxState(ctx context.Context, imsi string) (*MailboxState, error) {
	msisdn, _, err := s.mmtelTarget(ctx, imsi)
	if err != nil {
		return nil, mmtelErr(err)
	}
	site, on, err := s.voicemailSite(ctx)
	if err != nil {
		return nil, err
	}
	m, ok, err := s.d.MMTel.Mailbox(ctx, imsi, msisdn)
	if err != nil {
		return nil, mmtelErr(err)
	}
	v := site.MMTel.Voicemail
	out := &MailboxState{Mailbox: m, Exists: ok, SiteEnabled: on, Pilot: v.Pilot, MWISIP: v.MWISIP, MWISMS: v.MWISMS && site.SMSC.Builtin(),
		PINMin: v.PINMin, Subscriptions: []store.MWISub{}, Greetings: []string{}}
	if subs, err := s.d.MMTel.MWISubscriptions(ctx, imsi); err == nil && subs != nil {
		out.Subscriptions = subs
	}
	if ok && on && m.MSISDN != "" {
		if b, err := s.d.Agent.VoicemailMessages(ctx, m.MSISDN); err == nil {
			out.Greetings = b.Greeting
		}
	}
	return out, nil
}

func (s *Server) registerVoicemail() {
	tags := []string{"voicemail"}

	huma.Register(s.api, huma.Operation{OperationID: "getMailbox", Method: http.MethodGet, Path: "/subscribers/{imsi}/voicemail",
		Summary: "A subscriber's voicemail: the mailbox's settings and counts, its PIN state and the phones subscribed to message waiting", Tags: tags},
		func(ctx context.Context, in *imsiPath) (*struct{ Body MailboxState }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			st, err := s.mailboxState(ctx, in.IMSI)
			if err != nil {
				return nil, err
			}
			return &struct{ Body MailboxState }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "putMailbox", Method: http.MethodPut, Path: "/subscribers/{imsi}/voicemail",
		Summary: "Turn a subscriber's mailbox on or off and choose which unanswered calls go to it", Tags: tags},
		func(ctx context.Context, in *mailboxInput) (*struct{ Body MailboxState }, error) {
			p, err := require(ctx, auth.PermSubscribersWrite)
			if err != nil {
				return nil, err
			}
			msisdn, _, err := s.mmtelTarget(ctx, in.IMSI)
			if err != nil {
				return nil, mmtelErr(err)
			}
			b := in.Body
			_, err = s.d.MMTel.PutMailbox(ctx, store.MailboxSettings{IMSI: in.IMSI, MSISDN: msisdn, Enabled: b.Enabled, OnBusy: b.OnBusy,
				OnNoAnswer: b.OnNoAnswer, OnUnreachable: b.OnUnreachable, Actor: p.Username})
			details := map[string]any{"enabled": b.Enabled, "busy": b.OnBusy, "no_answer": b.OnNoAnswer, "unreachable": b.OnUnreachable}
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "voicemail.mailbox", TargetType: "subscriber", TargetID: in.IMSI, Result: audit.ResultFailure, Error: err.Error(), Details: details})
				return nil, mmtelErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "voicemail.mailbox", TargetType: "subscriber", TargetID: in.IMSI, Details: details})
			st, err := s.mailboxState(ctx, in.IMSI)
			if err != nil {
				return nil, err
			}
			return &struct{ Body MailboxState }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "setMailboxPIN", Method: http.MethodPost, Path: "/subscribers/{imsi}/voicemail/pin",
		Summary: "Set, generate or clear a mailbox's PIN (kept only as a hash; a generated one is shown once)", Tags: tags},
		func(ctx context.Context, in *mailboxPINInput) (*mailboxPINOutput, error) {
			p, err := require(ctx, auth.PermSubscribersWrite)
			if err != nil {
				return nil, err
			}
			site, _, err := s.voicemailSite(ctx)
			if err != nil {
				return nil, err
			}
			min := site.MMTel.Voicemail.PINMin
			if min < 4 {
				min = 4
			}
			out := &mailboxPINOutput{}
			pin := in.Body.PIN
			hash := ""
			switch in.Body.Action {
			case "generate":
				if pin, err = vm.RandomPIN(max(min, 6)); err != nil {
					return nil, s.internal(err)
				}
				out.Body.PIN = pin
				fallthrough
			case "set":
				if why := vm.CheckPIN(pin, min, 10); why != "" {
					return nil, huma.Error422UnprocessableEntity(why)
				}
				if hash, err = vm.HashPIN(pin); err != nil {
					return nil, s.internal(err)
				}
			}
			if err := s.d.MMTel.SetMailboxPIN(ctx, in.IMSI, hash, p.Username); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "voicemail.pin", TargetType: "subscriber", TargetID: in.IMSI, Result: audit.ResultFailure, Error: err.Error(),
					Details: map[string]any{"action": in.Body.Action}})
				return nil, mmtelErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "voicemail.pin", TargetType: "subscriber", TargetID: in.IMSI, Details: map[string]any{"action": in.Body.Action}})
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listMailboxMessages", Method: http.MethodGet, Path: "/subscribers/{imsi}/voicemail/messages",
		Summary: "A mailbox's messages (who left them only with voicemail.content)", Tags: tags},
		func(ctx context.Context, in *imsiPath) (*struct{ Body MailboxMessages }, error) {
			p, err := require(ctx, auth.PermSubscribersRead)
			if err != nil {
				return nil, err
			}
			m, err := s.mailboxOf(ctx, in.IMSI)
			if err != nil {
				return nil, err
			}
			b, err := s.d.Agent.VoicemailMessages(ctx, m.MSISDN)
			if err != nil {
				return nil, s.agentErr(err)
			}
			out := MailboxMessages{Messages: b.Messages, Counts: b.Counts}
			if !p.Can(auth.PermVoicemailContent) {
				out.ContentHidden = true
				for i := range out.Messages {
					out.Messages[i].CallerID = ""
				}
			}
			return &struct{ Body MailboxMessages }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getMailboxMessageAudio", Method: http.MethodGet, Path: "/subscribers/{imsi}/voicemail/messages/{folder}/{id}/audio",
		Summary: "Play or download a voicemail message (WAV; audited)", Tags: tags},
		func(ctx context.Context, in *vmMessagePath) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermVoicemailContent); err != nil {
				return nil, err
			}
			m, err := s.mailboxOf(ctx, in.IMSI)
			if err != nil {
				return nil, err
			}
			body, size, err := s.d.Agent.VoicemailAudio(ctx, m.MSISDN, in.Folder, in.ID)
			if err != nil {
				return nil, s.agentErr(err)
			}
			action := "voicemail.play"
			if in.Download {
				action = "voicemail.download"
			}
			s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "subscriber", TargetID: in.IMSI, Details: map[string]any{"folder": in.Folder, "message": in.ID}})
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				defer body.Close()
				hc.SetHeader("Content-Type", "audio/wav")
				hc.SetHeader("Cache-Control", "no-store")
				if in.Download {
					hc.SetHeader("Content-Disposition", fmt.Sprintf(`attachment; filename="voicemail-%s-%s-%s.wav"`, m.MSISDN, in.Folder, in.ID))
				}
				if size > 0 {
					hc.SetHeader("Content-Length", strconv.FormatInt(size, 10))
				}
				_, _ = io.Copy(hc.BodyWriter(), body)
			}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteMailboxMessage", Method: http.MethodDelete, Path: "/subscribers/{imsi}/voicemail/messages/{folder}/{id}",
		Summary: "Delete a voicemail message (audited); the phone's message-waiting indication follows", Tags: tags},
		func(ctx context.Context, in *vmMessagePath) (*struct{ Body agentapi.VoicemailCounts }, error) {
			if _, err := require(ctx, auth.PermVoicemailContent); err != nil {
				return nil, err
			}
			m, err := s.mailboxOf(ctx, in.IMSI)
			if err != nil {
				return nil, err
			}
			c, err := s.d.Agent.VoicemailDelete(ctx, m.MSISDN, in.Folder, in.ID)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "voicemail.delete", TargetType: "subscriber", TargetID: in.IMSI, Result: audit.ResultFailure, Error: err.Error(),
					Details: map[string]any{"folder": in.Folder, "message": in.ID}})
				return nil, s.agentErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "voicemail.delete", TargetType: "subscriber", TargetID: in.IMSI, Details: map[string]any{"folder": in.Folder, "message": in.ID}})
			if site, on, err := s.voicemailSite(ctx); err == nil && on {
				s.vmReport(ctx, site, m.MSISDN, *c)
			}
			return &struct{ Body agentapi.VoicemailCounts }{Body: *c}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "resendMailboxMWI", Method: http.MethodPost, Path: "/subscribers/{imsi}/voicemail/mwi",
		Summary: "Send the message-waiting indication again: a NOTIFY to every subscribed phone and an SMS indication", Tags: tags},
		func(ctx context.Context, in *imsiPath) (*mwiOutput, error) {
			if _, err := require(ctx, auth.PermSubscribersWrite); err != nil {
				return nil, err
			}
			m, err := s.mailboxOf(ctx, in.IMSI)
			if err != nil {
				return nil, err
			}
			site, on, err := s.voicemailSite(ctx)
			if err != nil {
				return nil, err
			}
			if !on {
				return nil, huma.Error409Conflict("voicemail is off")
			}
			// Recount first: the files are the truth.
			if b, err := s.d.Agent.VoicemailMessages(ctx, m.MSISDN); err == nil {
				s.vmReport(ctx, site, m.MSISDN, b.Counts)
			}
			res, err := vmHook(ctx, site, s.d.Secrets, daemon.HookRequest{Op: "indicate", Mailbox: m.MSISDN, Force: true})
			if err != nil {
				return nil, huma.Error503ServiceUnavailable(err.Error())
			}
			s.auditWrite(ctx, audit.Entry{Action: "voicemail.mwi", TargetType: "subscriber", TargetID: in.IMSI, Details: map[string]any{"notified": res.Notified, "sms": res.SMS}})
			return &mwiOutput{Body: res}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listMailboxes", Method: http.MethodGet, Path: "/voicemail/mailboxes",
		Summary: "Every mailbox with its counts (for the Subscribers list)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []store.Mailbox }, error) {
			if _, err := require(ctx, auth.PermSubscribersRead); err != nil {
				return nil, err
			}
			all, err := s.d.MMTel.Mailboxes(ctx)
			if err != nil {
				return nil, mmtelErr(err)
			}
			if all == nil {
				all = []store.Mailbox{}
			}
			return &struct{ Body []store.Mailbox }{Body: all}, nil
		})
}

// mailboxOf is a subscriber's existing mailbox.
func (s *Server) mailboxOf(ctx context.Context, imsi string) (store.Mailbox, error) {
	msisdn, _, err := s.mmtelTarget(ctx, imsi)
	if err != nil {
		return store.Mailbox{}, mmtelErr(err)
	}
	m, ok, err := s.d.MMTel.Mailbox(ctx, imsi, msisdn)
	if err != nil {
		return m, mmtelErr(err)
	}
	if !ok || m.MSISDN == "" {
		return m, huma.Error404NotFound("the subscriber has no mailbox")
	}
	return m, nil
}

// voicemailRenumber follows a subscriber's new MSISDN: the mailbox row
// (store.SetMSISDN, through SyncMSISDN) and the spool directory.
func (s *Server) voicemailRenumber(ctx context.Context, imsi, msisdn string, sync func() error) error {
	old, ok, _ := s.d.MMTel.Mailbox(ctx, imsi, "")
	if err := sync(); err != nil {
		return err
	}
	if ok && old.MSISDN != "" && msisdn != "" && old.MSISDN != msisdn {
		if err := s.d.Agent.VoicemailRename(ctx, old.MSISDN, msisdn); err != nil {
			return fmt.Errorf("voicemail messages of %s not moved to %s: %w", old.MSISDN, msisdn, err)
		}
	}
	return nil
}

// voicemailDelete removes a deleted subscriber's messages after its rows.
func (s *Server) voicemailDelete(ctx context.Context, imsi string, del func() error) error {
	old, ok, _ := s.d.MMTel.Mailbox(ctx, imsi, "")
	if err := del(); err != nil {
		return err
	}
	if ok && old.MSISDN != "" {
		return s.d.Agent.VoicemailPurge(ctx, old.MSISDN)
	}
	return nil
}

// VoicemailRetention deletes heard messages past the site's retention
// once an hour, and reports the new counts to easyims-mmtel.
func VoicemailRetention(ctx context.Context, d Deps) {
	run := func() {
		st, err := d.IMS.Load(ctx)
		if err != nil || !st.Deployed {
			return
		}
		site := st.Live()
		site.Normalize()
		days := site.MMTel.Voicemail.RetentionDays
		if !ims.VoicemailOn(site) || days <= 0 {
			return
		}
		sw, err := d.Agent.VoicemailSweep(ctx, days)
		if err != nil {
			d.Log.Warn("voicemail retention", "err", err)
			return
		}
		for box, c := range sw.Changed {
			if _, err := vmHook(ctx, site, d.Secrets, daemon.HookRequest{Op: "counts", Mailbox: box, New: c.New, Old: c.Old, Urgent: c.Urgent, Source: "retention"}); err != nil {
				d.Log.Warn("voicemail retention: counts not reported", "mailbox", box, "err", err)
			}
		}
		if sw.Deleted > 0 {
			_ = d.Audit.Write(ctx, audit.Entry{Actor: audit.SystemActor, Action: "voicemail.retention", Details: map[string]any{"deleted": sw.Deleted, "days": days}})
		}
	}
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}
