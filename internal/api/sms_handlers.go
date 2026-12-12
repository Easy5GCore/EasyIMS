package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/secretstore"
	"github.com/paulmataruso/easyims/internal/sms"
)

// SMS over IMS (ADR-0027): the built-in SMSC's settings, log, queue and
// test messages. The SMSC's own API has no authentication and listens on
// loopback only; these operations are the only way to it, with EasyIMS's
// permissions: sms.read for the log without text, sms.manage for the
// queue and test messages, sms.content (audited) for message text.

// smsSecret holds the password of EasyIMS's SMPP account on the SMSC.
const smsSecret = "sms.smpp.easyims"

// smsSystemID is EasyIMS's SMPP account on the SMSC.
const smsSystemID = "easyims"

// SMSState is the SMS settings with what the GUI needs to edit them.
type SMSState struct {
	SMSC ims.SMSC `json:"smsc"`
	// Deployed says whether the IMS has been deployed at least once.
	Deployed bool `json:"deployed"`
	// Applied says whether the settings in force match the saved ones.
	Applied bool `json:"applied" doc:"The deployed SMS settings are the saved ones"`
	// Problems are the SMS section's validation problems.
	Problems []string `json:"problems"`
	Domain   string   `json:"domain"`
	// CountryCode and NationalLength come from the PSTN numbering plan.
	CountryCode    string `json:"country_code"`
	NationalLength int    `json:"national_length"`
}

func (s *Server) smsState(ctx context.Context) (*SMSState, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return nil, err
	}
	eff := st.Site
	eff.Normalize()
	live := st.Live()
	live.Normalize()
	out := &SMSState{SMSC: eff.SMSC, Deployed: st.Deployed, Applied: st.Deployed && live.SMSC == eff.SMSC, Problems: []string{},
		Domain: eff.Domain, CountryCode: eff.PSTN.Numbering.CountryCode, NationalLength: eff.PSTN.Numbering.NationalLength}
	for _, p := range eff.Problems() {
		if strings.HasPrefix(p, "SMS: ") {
			out.Problems = append(out.Problems, strings.TrimPrefix(p, "SMS: "))
		}
	}
	return out, nil
}

// smsClient is a client for the deployed built-in SMSC, or a 409 when
// SMS doesn't run here.
func (s *Server) smsClient(ctx context.Context) (*sms.Client, ims.SMSC, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return nil, ims.SMSC{}, err
	}
	live := st.Live()
	live.Normalize()
	if !st.Deployed || !live.SMSC.Builtin() {
		return nil, live.SMSC, huma.Error409Conflict("the built-in SMSC is not deployed: turn SMS on with the built-in SMSC and deploy")
	}
	return sms.NewClient(live.SMSC.APIPort), live.SMSC, nil
}

// smsErr maps the SMSC's errors.
func smsErr(err error) error {
	switch {
	case errors.Is(err, sms.ErrNotFound):
		return huma.Error404NotFound("no such message")
	case errors.Is(err, sms.ErrConflict):
		return huma.Error409Conflict(err.Error())
	}
	var se *sms.SMPPError
	var ne net.Error
	if errors.As(err, &se) || errors.As(err, &ne) || strings.Contains(err.Error(), "not answering") {
		return huma.Error502BadGateway(err.Error())
	}
	return huma.Error502BadGateway("SMSC: " + err.Error())
}

// SMSStatus is the built-in SMSC's live state.
type SMSStatus struct {
	// Running is false when the SMSC's API does not answer.
	Running bool            `json:"running"`
	Error   string          `json:"error,omitempty" required:"false"`
	Status  *sms.SMSCStatus `json:"status,omitempty" required:"false"`
}

type smsListIn struct {
	Limit  int    `query:"limit" default:"200" minimum:"1" maximum:"1000"`
	Number string `query:"number" required:"false" maxLength:"32" doc:"Only messages from or to a number containing these digits"`
	Status string `query:"status" required:"false" enum:"waiting,delivered,failed," doc:"waiting: in the queue; failed: failed or expired"`
}

func (in smsListIn) keep(m sms.SMSMessage) bool {
	if n := strings.TrimPrefix(strings.TrimSpace(in.Number), "+"); n != "" && !strings.Contains(m.From, n) && !strings.Contains(m.To, n) {
		return false
	}
	switch in.Status {
	case "waiting":
		return m.Waiting()
	case "delivered":
		return m.Status == "DELIVERED"
	case "failed":
		return m.Status == "FAILED" || m.Status == "EXPIRED"
	}
	return true
}

type smsIDIn struct {
	ID string `path:"id" maxLength:"64" pattern:"^[A-Za-z0-9-]+$"`
}

// SMSTestRequest is a test message.
type SMSTestRequest struct {
	To   string `json:"to" minLength:"1" maxLength:"24" doc:"Recipient as a subscriber would dial it: an MSISDN, a national number, or + and the international number"`
	From string `json:"from,omitempty" required:"false" maxLength:"24" doc:"Sender number shown on the phone; blank uses the service centre address"`
	Text string `json:"text" minLength:"1" maxLength:"670" doc:"Up to 160 GSM 7-bit characters in one message; longer or other text goes as UCS-2 in parts of 67"`
}

// SMSTestResult is what the SMSC did with a test message.
type SMSTestResult struct {
	// Parts is how many messages the text took.
	Parts int `json:"parts"`
	// Message is the SMSC's record of the (first) message, when found.
	Message *sms.SMSMessage `json:"message,omitempty" required:"false"`
}

func (s *Server) registerSMS() {
	tags := []string{"sms"}
	huma.Register(s.api, huma.Operation{OperationID: "getSMS", Method: http.MethodGet, Path: "/sms",
		Summary: "SMS over IMS settings: the SMSC the S-CSCF relays SMS to, and the built-in SMSC's settings", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body SMSState }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			st, err := s.smsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body SMSState }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "saveSMS", Method: http.MethodPut, Path: "/sms",
		Summary: "Save the SMS settings without deploying", Tags: tags},
		func(ctx context.Context, in *struct{ Body ims.SMSC }) (*struct{ Body SMSState }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			site := st.Site
			site.SMSC = in.Body
			if err := s.d.IMS.SaveDraft(ctx, site); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "sms.save", TargetType: "sms", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "sms.save", TargetType: "sms", Result: audit.ResultSuccess,
				Details: map[string]any{"enabled": in.Body.Enabled, "mode": in.Body.Mode, "ip": in.Body.IP, "port": in.Body.Port,
					"retention_days": in.Body.RetentionDays, "queue_hours": in.Body.QueueHours}})
			out, err := s.smsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body SMSState }{Body: *out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deploySMS", Method: http.MethodPost, Path: "/sms/deploy",
		Summary: "Deploy the saved settings. A change to the built-in SMSC alone restarts it and leaves the IMS running", Tags: tags, DefaultStatus: http.StatusAccepted},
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
				Source: ims.VersionSMSDeploy, Trigger: "Deploy on the SMS page"})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "sms.deploy", TargetType: "sms", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			out := &pstnDeployOutput{}
			out.Body.JobID = id
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getSMSStatus", Method: http.MethodGet, Path: "/sms/status",
		Summary: "The built-in SMSC's live state: messages waiting, delivered and failed, and subscribers registered for SMS", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body SMSStatus }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			c, _, err := s.smsClient(ctx)
			if err != nil {
				return &struct{ Body SMSStatus }{Body: SMSStatus{Error: "the built-in SMSC is not deployed"}}, nil
			}
			st, err := c.Status(ctx)
			if err != nil {
				return &struct{ Body SMSStatus }{Body: SMSStatus{Error: err.Error()}}, nil
			}
			return &struct{ Body SMSStatus }{Body: SMSStatus{Running: true, Status: st}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listSMSMessages", Method: http.MethodGet, Path: "/sms/messages",
		Summary: "The newest messages, without their text", Tags: tags},
		func(ctx context.Context, in *smsListIn) (*struct{ Body []sms.SMSMessage }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			c, _, err := s.smsClient(ctx)
			if err != nil {
				return nil, err
			}
			fetch := in.Limit
			if in.Number != "" || in.Status != "" {
				fetch = 1000 // filter the newest 1000
			}
			ms, err := c.Messages(ctx, fetch)
			if err != nil {
				return nil, smsErr(err)
			}
			out := []sms.SMSMessage{}
			for _, m := range ms {
				if in.keep(m) && len(out) < in.Limit {
					out = append(out, m)
				}
			}
			return &struct{ Body []sms.SMSMessage }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getSMSMessage", Method: http.MethodGet, Path: "/sms/messages/{id}",
		Summary: "One message, without its text", Tags: tags},
		func(ctx context.Context, in *smsIDIn) (*struct{ Body sms.SMSMessage }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			c, _, err := s.smsClient(ctx)
			if err != nil {
				return nil, err
			}
			m, err := c.Message(ctx, in.ID, false)
			if err != nil {
				return nil, smsErr(err)
			}
			return &struct{ Body sms.SMSMessage }{Body: *m}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "revealSMSMessage", Method: http.MethodPost, Path: "/sms/messages/{id}/reveal",
		Summary: "One message with its text. Every reveal is written to the audit log (without the text)", Tags: tags},
		func(ctx context.Context, in *smsIDIn) (*struct{ Body sms.SMSMessage }, error) {
			if _, err := require(ctx, auth.PermSMSContent); err != nil {
				return nil, err
			}
			c, _, err := s.smsClient(ctx)
			if err != nil {
				return nil, err
			}
			m, err := c.Message(ctx, in.ID, true)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "sms.content.reveal", TargetType: "sms_message", TargetID: in.ID, Result: audit.ResultFailure, Error: err.Error()})
				return nil, smsErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "sms.content.reveal", TargetType: "sms_message", TargetID: in.ID, Result: audit.ResultSuccess,
				Details: map[string]any{"from": m.From, "to": m.To, "submitted_at": m.SubmittedAt}})
			return &struct{ Body sms.SMSMessage }{Body: *m}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listSMSQueue", Method: http.MethodGet, Path: "/sms/queue",
		Summary: "Messages waiting for delivery (next retry first), without their text", Tags: tags},
		func(ctx context.Context, in *struct {
			Limit int `query:"limit" default:"500" minimum:"1" maximum:"1000"`
		}) (*struct{ Body []sms.SMSMessage }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			c, _, err := s.smsClient(ctx)
			if err != nil {
				return nil, err
			}
			q, err := c.Queue(ctx, in.Limit)
			if err != nil {
				return nil, smsErr(err)
			}
			return &struct{ Body []sms.SMSMessage }{Body: q}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "retrySMSMessage", Method: http.MethodPost, Path: "/sms/queue/{id}/retry",
		Summary: "Try to deliver a waiting message now", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *smsIDIn) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSMSManage); err != nil {
				return nil, err
			}
			return nil, s.smsQueueAction(ctx, "sms.queue.retry", in.ID, (*sms.Client).Retry)
		})

	huma.Register(s.api, huma.Operation{OperationID: "cancelSMSMessage", Method: http.MethodDelete, Path: "/sms/queue/{id}",
		Summary: "Delete a waiting message; it is not delivered", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *smsIDIn) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSMSManage); err != nil {
				return nil, err
			}
			return nil, s.smsQueueAction(ctx, "sms.queue.cancel", in.ID, (*sms.Client).Cancel)
		})

	huma.Register(s.api, huma.Operation{OperationID: "listSMSDeliveryReports", Method: http.MethodGet, Path: "/sms/delivery-reports",
		Summary: "The newest delivery reports the SMSC recorded", Tags: tags},
		func(ctx context.Context, in *struct {
			Limit int `query:"limit" default:"200" minimum:"1" maximum:"1000"`
		}) (*struct{ Body []sms.SMSDeliveryReport }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			c, _, err := s.smsClient(ctx)
			if err != nil {
				return nil, err
			}
			r, err := c.DeliveryReports(ctx, in.Limit)
			if err != nil {
				return nil, smsErr(err)
			}
			return &struct{ Body []sms.SMSDeliveryReport }{Body: r}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listSMSRegistrations", Method: http.MethodGet, Path: "/sms/registrations",
		Summary: "Subscribers the SMSC can deliver to over IMS (from the S-CSCF's third-party REGISTER)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []sms.SMSRegistration }, error) {
			if _, err := require(ctx, auth.PermSMSRead); err != nil {
				return nil, err
			}
			c, _, err := s.smsClient(ctx)
			if err != nil {
				return nil, err
			}
			r, err := c.Registrations(ctx)
			if err != nil {
				return nil, smsErr(err)
			}
			return &struct{ Body []sms.SMSRegistration }{Body: r}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "sendSMSTest", Method: http.MethodPost, Path: "/sms/test",
		Summary: "Send a test message: EasyIMS hands it to the SMSC over SMPP, as an application would", Tags: tags},
		func(ctx context.Context, in *struct{ Body SMSTestRequest }) (*struct{ Body SMSTestResult }, error) {
			if _, err := require(ctx, auth.PermSMSManage); err != nil {
				return nil, err
			}
			c, cfg, err := s.smsClient(ctx)
			if err != nil {
				return nil, err
			}
			pw, err := s.smsPassword(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			from := strings.TrimSpace(in.Body.From)
			if from == "" {
				from = cfg.SCAddress
			}
			details := map[string]any{"to": in.Body.To, "from": from, "characters": len([]rune(in.Body.Text))}
			tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			parts, err := c.SendTest(tctx, net.JoinHostPort(ims.SMSCAPIAddr, strconv.Itoa(cfg.SMPPPort)), smsSystemID, pw,
				sms.Submission{From: from, To: in.Body.To, Text: in.Body.Text})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "sms.test.send", TargetType: "sms", Result: audit.ResultFailure, Error: err.Error(), Details: details})
				if strings.HasPrefix(err.Error(), "sender:") || strings.HasPrefix(err.Error(), "recipient:") {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
				return nil, smsErr(err)
			}
			out := SMSTestResult{Parts: len(parts)}
			for i := 0; i < 10 && len(parts) > 0; i++ {
				if m, err := c.BySMPPID(ctx, parts[0].MessageID); err == nil {
					out.Message = m
					if m.Status != "DISPATCHED" && m.Status != "QUEUED" {
						break
					}
				}
				time.Sleep(200 * time.Millisecond)
			}
			if out.Message != nil {
				details["message_id"] = out.Message.ID
			}
			details["parts"] = len(parts)
			s.auditWrite(ctx, audit.Entry{Action: "sms.test.send", TargetType: "sms", Result: audit.ResultSuccess, Details: details})
			return &struct{ Body SMSTestResult }{Body: out}, nil
		})
}

// smsQueueAction retries or cancels a waiting message, with an audit entry.
func (s *Server) smsQueueAction(ctx context.Context, action, id string, do func(*sms.Client, context.Context, string) error) error {
	c, _, err := s.smsClient(ctx)
	if err != nil {
		return err
	}
	if err := do(c, ctx, id); err != nil {
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "sms_message", TargetID: id, Result: audit.ResultFailure, Error: err.Error()})
		return smsErr(err)
	}
	s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "sms_message", TargetID: id, Result: audit.ResultSuccess})
	return nil
}

// smsPassword is EasyIMS's SMPP password on the SMSC, made on first use.
func (s *Server) smsPassword(ctx context.Context) (string, error) {
	pw, err := s.d.Secrets.Get(ctx, smsSecret)
	if err == nil && pw != "" {
		return pw, nil
	}
	if err != nil && !errors.Is(err, secretstore.ErrNotFound) {
		return "", err
	}
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	// SMPP 3.4 allows 8 characters; VectorCore takes any length, and the
	// account only works from 127.0.0.1.
	pw = strings.NewReplacer("+", "x", "/", "y", "=", "").Replace(base64.StdEncoding.EncodeToString(b))
	if _, err := s.d.Secrets.Put(ctx, smsSecret, pw, "EasyIMS's SMPP password on the built-in SMSC (test messages)"); err != nil {
		return "", fmt.Errorf("store the SMPP password: %w", err)
	}
	return pw, nil
}
