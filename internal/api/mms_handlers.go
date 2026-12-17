package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/mm1"
	"github.com/paulmataruso/easyims/internal/mms"
	"github.com/paulmataruso/easyims/internal/mms/pdu"
	mmsstore "github.com/paulmataruso/easyims/internal/mms/store"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

// MMS (ADR-0030): the MMSC's settings, message log and queue, phones' MMS
// identities and test messages. The MMSC's own API has no authentication
// and listens on loopback only; these operations are the only way to it,
// with EasyIMS's permissions: mms.read for the log without content,
// mms.manage for the queue, phones' links and test messages, mms.content
// (audited) for subjects and content.

// mmsSMPPSecret holds the password of the MMSC's SMPP account on the SMSC.
const mmsSMPPSecret = "mms.smpp.mmsc"

var errMMSNotDeployed = errors.New("MMS is not deployed")

// mmsRuntime is the API's MMS state: the phones database and the
// reconciler's last run.
type mmsRuntime struct {
	mu   sync.Mutex
	st   *mmsstore.Store
	pw   string
	kick chan struct{}
	last MMSReconcile
}

// MMSReconcile is the last time EasyIMS checked the MMS links: the
// MMSC's SMPP connection to the SMSC and the subscriber list.
type MMSReconcile struct {
	At     *time.Time `json:"at,omitempty" required:"false"`
	Phones int        `json:"phones" doc:"Subscribers with an MSISDN known to the MMS phone gateway (MM1)"`
	Error  string     `json:"error,omitempty" required:"false"`
}

// MMSState is the MMS settings with what the GUI needs to edit them.
type MMSState struct {
	MMS      ims.MMS  `json:"mms"`
	Deployed bool     `json:"deployed"`
	Applied  bool     `json:"applied" doc:"The deployed MMS settings are the saved ones"`
	Live     bool     `json:"live" doc:"MMS is on in the deployed configuration"`
	Problems []string `json:"problems"`
	Domain   string   `json:"domain"`
	// URL is the MMSC URL phones get (token mode adds each phone's token).
	URL     string `json:"url" doc:"The MMSC URL phones get; in token mode each phone's own token follows it"`
	Address string `json:"address" doc:"The MM1 address in force (ip:port)"`
	// SMSBuiltin says whether the built-in SMSC is on (needed).
	SMSBuiltin bool     `json:"sms_builtin" doc:"SMS over IMS runs on the built-in SMSC, which carries MMS notifications"`
	UEPools    []string `json:"ue_pools" doc:"Declared UE pools (UE pool routes and the firewall's list): EasyIMS routes replies to the routed ones"`
	// FirewallMode and FirewallUEPools say who MM1's firewall rule admits:
	// the firewall's UE pools set, any address when that is empty.
	FirewallMode    string   `json:"firewall_mode" doc:"The firewall's mode (appliance, scoped or off)"`
	FirewallUEPools []string `json:"firewall_ue_pools" doc:"The firewall's UE pools, the only sources MM1's rule admits; empty means any address"`
}

func (s *Server) mmsState(ctx context.Context) (*MMSState, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return nil, err
	}
	eff := st.Site
	eff.Normalize()
	live := st.Live()
	live.Normalize()
	out := &MMSState{MMS: eff.MMS, Deployed: st.Deployed, Live: st.Deployed && live.MMS.Enabled, Problems: []string{}, Domain: eff.Domain,
		URL: ims.MMSBaseURL(eff), Address: joinHostPort(ims.MM1Address(eff), eff.MMS.Port), SMSBuiltin: eff.SMSC.Builtin(), UEPools: []string{}, FirewallUEPools: []string{}}
	out.Applied = st.Deployed && mmsEqual(live.MMS, eff.MMS) && live.SMSC.Builtin() == eff.SMSC.Builtin()
	for _, p := range eff.Problems() {
		if strings.HasPrefix(p, "MMS: ") {
			out.Problems = append(out.Problems, strings.TrimPrefix(p, "MMS: "))
		}
	}
	if s.d.Network != nil {
		if m, err := s.d.Network.Current(ctx); err == nil {
			out.UEPools = m.UEPools()
			if m.Firewall != nil {
				out.FirewallMode = m.Firewall.Mode
				out.FirewallUEPools = append(out.FirewallUEPools, m.Firewall.UEPools...)
			}
		}
	}
	return out, nil
}

func mmsEqual(a, b ims.MMS) bool {
	return fmt.Sprintf("%+v", a) == fmt.Sprintf("%+v", b)
}

func joinHostPort(host string, port int) string {
	if strings.Contains(host, ":") {
		return fmt.Sprintf("[%s]:%d", host, port)
	}
	return fmt.Sprintf("%s:%d", host, port)
}

// mmsLive is the deployed site, or a 409 when MMS doesn't run here.
func (s *Server) mmsLive(ctx context.Context) (ims.Site, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return ims.Site{}, err
	}
	live := st.Live()
	live.Normalize()
	if !st.Deployed || !live.MMS.Enabled {
		return live, huma.Error409Conflict("MMS is not deployed: turn it on on the MMS page and deploy")
	}
	return live, nil
}

// mmscClient is a client for the deployed MMSC.
func (s *Server) mmscClient(ctx context.Context) (*mms.Client, ims.Site, error) {
	live, err := s.mmsLive(ctx)
	if err != nil {
		return nil, live, err
	}
	return mms.NewClient(live.MMS.APIPort), live, nil
}

// mmsStore opens the phones database (created by the deployment).
func (s *Server) mmsStore(ctx context.Context) (*mmsstore.Store, error) {
	pw, err := s.d.Secrets.Get(ctx, ims.MM1DBSecret())
	if errors.Is(err, secretstore.ErrNotFound) {
		return nil, errMMSNotDeployed
	}
	if err != nil {
		return nil, err
	}
	s.mms.mu.Lock()
	defer s.mms.mu.Unlock()
	if s.mms.st != nil && s.mms.pw == pw {
		return s.mms.st, nil
	}
	if s.mms.st != nil {
		_ = s.mms.st.Close()
		s.mms.st = nil
	}
	st, err := mmsstore.Open(ctx, "127.0.0.1:3306", pw)
	if err != nil {
		return nil, fmt.Errorf("%w (%v)", errMMSNotDeployed, err)
	}
	if err := st.Migrate(ctx); err != nil {
		_ = st.Close()
		return nil, err
	}
	s.mms.st, s.mms.pw = st, pw
	return st, nil
}

func (s *Server) phonesOrErr(ctx context.Context) (*mmsstore.Store, error) {
	st, err := s.mmsStore(ctx)
	if errors.Is(err, errMMSNotDeployed) {
		return nil, huma.Error409Conflict("MMS is not deployed: turn it on on the MMS page and deploy")
	}
	if err != nil {
		return nil, s.internal(err)
	}
	return st, nil
}

// mmsErr maps the MMSC's errors.
func mmsErr(err error) error {
	switch {
	case errors.Is(err, mms.ErrNotFound):
		return huma.Error404NotFound("no such message (it was fetched and deleted, or expired)")
	case errors.Is(err, mms.ErrConflict):
		return huma.Error409Conflict(err.Error())
	}
	return huma.Error502BadGateway("MMSC: " + err.Error())
}

// MMSStatus is the MMSC's and the MMS phone gateway's live state.
type MMSStatus struct {
	// Running is false when the MMSC's API does not answer.
	Running   bool            `json:"running"`
	Error     string          `json:"error,omitempty" required:"false"`
	MMSC      *mms.MMSCStatus `json:"mmsc,omitempty" required:"false"`
	Upstreams []mms.SMPPLink  `json:"upstreams" doc:"The MMSC's SMPP connection to the SMSC (notifications)"`
	// Front is easyims-mm1's status.
	Front      *mm1.FrontStatus `json:"front,omitempty" required:"false"`
	FrontError string           `json:"front_error,omitempty" required:"false"`
	Reconcile  MMSReconcile     `json:"reconcile"`
}

type mmsListIn struct {
	Limit  int    `query:"limit" default:"200" minimum:"1" maximum:"1000"`
	Number string `query:"number" required:"false" maxLength:"32" doc:"Only messages from or to a number containing these digits"`
	State  string `query:"state" required:"false" enum:"waiting,delivered,failed," doc:"waiting: not fetched yet; failed: expired, rejected or unreachable"`
}

func (in mmsListIn) keep(m mms.MMSMessage) bool {
	if n := pdu.Number(strings.TrimSpace(in.Number)); n != "" && n != "+" {
		n = strings.TrimPrefix(n, "+")
		hit := strings.Contains(m.From, n)
		for _, r := range append(append([]string{}, m.To...), m.Cc...) {
			hit = hit || strings.Contains(r, n)
		}
		if !hit {
			return false
		}
	}
	switch in.State {
	case "waiting":
		return m.Waiting()
	case "delivered":
		return m.State == "delivered" || m.State == "forwarded"
	case "failed":
		return m.State == "expired" || m.State == "rejected" || m.State == "unreachable"
	}
	return true
}

type mmsIDIn struct {
	ID string `path:"id" maxLength:"64" pattern:"^[A-Za-z0-9-]+$"`
}

type mmsPhoneIn struct {
	MSISDN string `path:"msisdn" pattern:"^[0-9]{1,15}$" doc:"The subscriber's MSISDN (international digits)"`
}

// MMSMessageDetail is a message with its history and notifications.
type MMSMessageDetail struct {
	Message       mms.MMSMessage        `json:"message"`
	Events        []mms.MMSEvent        `json:"events"`
	Notifications []mms.MMSNotification `json:"notifications" doc:"The WAP Push SMS the MMSC handed the SMSC, per recipient and segment"`
}

// MMSPart is one part of a message's content.
type MMSPart struct {
	ContentType string `json:"content_type"`
	Name        string `json:"name,omitempty" required:"false"`
	Size        int    `json:"size"`
	// Text is the part as text (text/* parts and SMIL).
	Text string `json:"text,omitempty" required:"false"`
	// Data is the part in base64 (images, up to 4 MB).
	Data string `json:"data,omitempty" required:"false" doc:"Base64 of an image part (up to 4 MB)"`
}

// MMSContent is a message's content, as the MMSC stored it.
type MMSContent struct {
	Subject string    `json:"subject"`
	Parts   []MMSPart `json:"parts"`
}

// MMSTestRequest is a test message.
type MMSTestRequest struct {
	From    string   `json:"from" minLength:"1" maxLength:"24" doc:"Sender number the recipients see (any number; a subscriber's to test replies)"`
	To      []string `json:"to" minItems:"1" maxItems:"10" doc:"Recipients: subscribers' numbers as a subscriber would dial them. Two or more make a group message"`
	Subject string   `json:"subject,omitempty" required:"false" maxLength:"80"`
	Text    string   `json:"text" maxLength:"1000"`
	Picture bool     `json:"picture,omitempty" required:"false" doc:"Attach a small test picture (PNG)"`
}

// MMSTestResult is what the MMSC did with a test message.
type MMSTestResult struct {
	Status     int      `json:"status" doc:"The MMSC's response status (128 = OK)"`
	StatusName string   `json:"status_name"`
	StatusText string   `json:"status_text,omitempty" required:"false"`
	MessageID  string   `json:"message_id,omitempty" required:"false"`
	Recipients []string `json:"recipients"`
}

// MMSStaticIPRequest sets a subscriber's fixed UE address.
type MMSStaticIPRequest struct {
	IP string `json:"ip" maxLength:"45" doc:"The phone's fixed address on the data DNN; blank clears it"`
}

func (s *Server) registerMMS() {
	tags := []string{"mms"}
	huma.Register(s.api, huma.Operation{OperationID: "getMMS", Method: http.MethodGet, Path: "/mms",
		Summary: "MMS settings: the MMSC and its MMS phone gateway (MM1) for phones", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body MMSState }, error) {
			if _, err := require(ctx, auth.PermMMSRead); err != nil {
				return nil, err
			}
			st, err := s.mmsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body MMSState }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "saveMMS", Method: http.MethodPut, Path: "/mms",
		Summary: "Save the MMS settings without deploying. Once MMS is deployed, its MM1 address changes on Service addresses only", Tags: tags},
		func(ctx context.Context, in *struct{ Body ims.MMS }) (*struct{ Body MMSState }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, err
			}
			live := st.Live()
			if st.Deployed && live.MMS.Enabled && (strings.TrimSpace(in.Body.IP) != strings.TrimSpace(st.Site.MMS.IP) || in.Body.Port != st.Site.MMS.Port) {
				return nil, huma.Error422UnprocessableEntity("the MM1 address of a deployed MMS changes on Service addresses, where the change is confirmed or rolled back")
			}
			site := st.Site
			site.MMS = in.Body
			if err := s.d.IMS.SaveDraft(ctx, site); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "mms.save", TargetType: "mms", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "mms.save", TargetType: "mms", Result: audit.ResultSuccess,
				Details: map[string]any{"enabled": in.Body.Enabled, "identity": in.Body.Identity, "ip": in.Body.IP, "port": in.Body.Port,
					"max_message_kb": in.Body.MaxMessageKB, "messages_per_hour": in.Body.MessagesPerHour, "backup_content": in.Body.BackupContent}})
			out, err := s.mmsState(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body MMSState }{Body: *out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "deployMMS", Method: http.MethodPost, Path: "/mms/deploy",
		Summary: "Deploy the saved settings. A change to MMS alone restarts the MMSC and its front and leaves the IMS running", Tags: tags, DefaultStatus: http.StatusAccepted},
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
				Source: ims.VersionMMSDeploy, Trigger: "Deploy on the MMS page"})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "mms.deploy", TargetType: "mms", Result: audit.ResultFailure, Error: err.Error()})
				return nil, s.imsErr(err)
			}
			s.kickMMS()
			out := &pstnDeployOutput{}
			out.Body.JobID = id
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getMMSStatus", Method: http.MethodGet, Path: "/mms/status",
		Summary: "The MMSC's and the MMS phone gateway's live state: messages waiting, the SMPP link to the SMSC, messages phones sent and refused", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body MMSStatus }, error) {
			if _, err := require(ctx, auth.PermMMSRead); err != nil {
				return nil, err
			}
			out := MMSStatus{Upstreams: []mms.SMPPLink{}}
			s.mms.mu.Lock()
			out.Reconcile = s.mms.last
			s.mms.mu.Unlock()
			c, live, err := s.mmscClient(ctx)
			if err != nil {
				out.Error = "MMS is not deployed"
				return &struct{ Body MMSStatus }{Body: out}, nil
			}
			s.kickMMS()
			if st, err := c.Status(ctx); err != nil {
				out.Error = err.Error()
			} else {
				out.Running, out.MMSC = true, st
				if us, err := c.Upstreams(ctx); err == nil {
					out.Upstreams = us
				}
			}
			if f, err := ims.MM1Status(ctx, live.MMS); err != nil {
				out.FrontError = err.Error()
			} else {
				out.Front = &f
			}
			return &struct{ Body MMSStatus }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listMMSMessages", Method: http.MethodGet, Path: "/mms/messages",
		Summary: "The newest messages, without their subject or content", Tags: tags},
		func(ctx context.Context, in *mmsListIn) (*struct{ Body []mms.MMSMessage }, error) {
			if _, err := require(ctx, auth.PermMMSRead); err != nil {
				return nil, err
			}
			c, _, err := s.mmscClient(ctx)
			if err != nil {
				return nil, err
			}
			fetch := in.Limit
			if in.Number != "" || in.State != "" {
				fetch = 1000
			}
			ms, err := c.Messages(ctx, fetch, "", false)
			if err != nil {
				return nil, mmsErr(err)
			}
			out := []mms.MMSMessage{}
			for _, m := range ms {
				if in.keep(m) && len(out) < in.Limit {
					out = append(out, m)
				}
			}
			return &struct{ Body []mms.MMSMessage }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getMMSMessage", Method: http.MethodGet, Path: "/mms/messages/{id}",
		Summary: "One message with its history and notifications, without its subject or content", Tags: tags},
		func(ctx context.Context, in *mmsIDIn) (*struct{ Body MMSMessageDetail }, error) {
			if _, err := require(ctx, auth.PermMMSRead); err != nil {
				return nil, err
			}
			c, _, err := s.mmscClient(ctx)
			if err != nil {
				return nil, err
			}
			m, err := c.Message(ctx, in.ID, false)
			if err != nil {
				return nil, mmsErr(err)
			}
			out := MMSMessageDetail{Message: *m, Events: []mms.MMSEvent{}, Notifications: []mms.MMSNotification{}}
			if ev, err := c.Events(ctx, in.ID); err == nil {
				out.Events = ev
			}
			if ns, err := c.Notifications(ctx, in.ID); err == nil {
				out.Notifications = ns
			}
			return &struct{ Body MMSMessageDetail }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "revealMMSMessage", Method: http.MethodPost, Path: "/mms/messages/{id}/reveal",
		Summary: "One message's subject and content. Every reveal is written to the audit log (without the content)", Tags: tags},
		func(ctx context.Context, in *mmsIDIn) (*struct{ Body MMSContent }, error) {
			if _, err := require(ctx, auth.PermMMSContent); err != nil {
				return nil, err
			}
			c, _, err := s.mmscClient(ctx)
			if err != nil {
				return nil, err
			}
			fail := func(err error) error {
				s.auditWrite(ctx, audit.Entry{Action: "mms.content.reveal", TargetType: "mms_message", TargetID: in.ID, Result: audit.ResultFailure, Error: err.Error()})
				return mmsErr(err)
			}
			m, err := c.Message(ctx, in.ID, true)
			if err != nil {
				return nil, fail(err)
			}
			p, err := c.Content(ctx, in.ID)
			if err != nil {
				return nil, fail(err)
			}
			out := MMSContent{Subject: m.Subject, Parts: []MMSPart{}}
			if out.Subject == "" {
				out.Subject = p.Subject
			}
			for _, part := range p.Parts {
				out.Parts = append(out.Parts, contentPart(part))
			}
			s.auditWrite(ctx, audit.Entry{Action: "mms.content.reveal", TargetType: "mms_message", TargetID: in.ID, Result: audit.ResultSuccess,
				Details: map[string]any{"from": m.From, "to": m.To, "parts": len(out.Parts), "size": m.Size}})
			return &struct{ Body MMSContent }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "requeueMMSMessage", Method: http.MethodPost, Path: "/mms/messages/{id}/requeue",
		Summary: "Send a message's notification again (the MMSC resends it within a minute)", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *mmsIDIn) (*struct{}, error) {
			if _, err := require(ctx, auth.PermMMSManage); err != nil {
				return nil, err
			}
			return nil, s.mmsAction(ctx, "mms.queue.requeue", in.ID, (*mms.Client).Requeue)
		})

	huma.Register(s.api, huma.Operation{OperationID: "deleteMMSMessage", Method: http.MethodDelete, Path: "/mms/messages/{id}",
		Summary: "Delete a message that was not fetched yet, with its content", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *mmsIDIn) (*struct{}, error) {
			if _, err := require(ctx, auth.PermMMSManage); err != nil {
				return nil, err
			}
			return nil, s.mmsAction(ctx, "mms.queue.delete", in.ID, (*mms.Client).Delete)
		})

	huma.Register(s.api, huma.Operation{OperationID: "listMMSPhones", Method: http.MethodGet, Path: "/mms/phones",
		Summary: "Subscribers' MMS identities: whether a personal link was issued, a fixed address, what each sent", Tags: tags},
		func(ctx context.Context, in *struct {
			Query string `query:"query" required:"false" maxLength:"32" doc:"Only numbers or IMSIs containing these digits"`
		}) (*struct{ Body []mmsstore.MMSPhone }, error) {
			if _, err := require(ctx, auth.PermMMSRead); err != nil {
				return nil, err
			}
			st, err := s.phonesOrErr(ctx)
			if err != nil {
				return nil, err
			}
			ps, err := st.List(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			q := mmsstore.Digits(in.Query)
			out := []mmsstore.MMSPhone{}
			for _, p := range ps {
				if q == "" || strings.Contains(p.MSISDN, q) || strings.Contains(p.IMSI, q) {
					out = append(out, p)
				}
			}
			return &struct{ Body []mmsstore.MMSPhone }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getMMSPhoneSettings", Method: http.MethodGet, Path: "/mms/phones/{msisdn}/settings",
		Summary: "What a phone needs for MMS. In token mode the URL lacks the token, which is shown only when issued", Tags: tags},
		func(ctx context.Context, in *mmsPhoneIn) (*struct{ Body mms.PhoneSettings }, error) {
			if _, err := require(ctx, auth.PermMMSRead); err != nil {
				return nil, err
			}
			live, err := s.mmsLive(ctx)
			if err != nil {
				return nil, err
			}
			st, err := s.phonesOrErr(ctx)
			if err != nil {
				return nil, err
			}
			if _, err := st.Get(ctx, in.MSISDN); err != nil {
				return nil, phoneErr(err)
			}
			token := live.MMS.Identity == ims.MMSIdentityToken
			url := ims.MMSCURL(live, "")
			if token {
				url += "/<token>"
			}
			return &struct{ Body mms.PhoneSettings }{Body: phoneSettings(live, in.MSISDN, url, !token)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "issueMMSLink", Method: http.MethodPost, Path: "/mms/phones/{msisdn}/token",
		Summary: "Issue a phone's personal MMSC URL (token mode): a new token replaces the old one, which stops working. The URL is shown this once", Tags: tags},
		func(ctx context.Context, in *mmsPhoneIn) (*struct{ Body mms.PhoneSettings }, error) {
			p, err := require(ctx, auth.PermMMSManage)
			if err != nil {
				return nil, err
			}
			live, err := s.mmsLive(ctx)
			if err != nil {
				return nil, err
			}
			st, err := s.phonesOrErr(ctx)
			if err != nil {
				return nil, err
			}
			tok, err := st.SetToken(ctx, in.MSISDN, p.Username)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "mms.phone.token", TargetType: "mms_phone", TargetID: in.MSISDN, Result: audit.ResultFailure, Error: err.Error()})
				return nil, phoneErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "mms.phone.token", TargetType: "mms_phone", TargetID: in.MSISDN, Result: audit.ResultSuccess,
				Details: map[string]any{"token_hint": tok[:4]}})
			return &struct{ Body mms.PhoneSettings }{Body: phoneSettings(live, in.MSISDN, ims.MMSCURL(live, tok), true)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "revokeMMSLink", Method: http.MethodDelete, Path: "/mms/phones/{msisdn}/token",
		Summary: "Revoke a phone's personal MMSC URL: the phone can't send MMS until a new one is issued", Tags: tags, DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, in *mmsPhoneIn) (*struct{}, error) {
			if _, err := require(ctx, auth.PermMMSManage); err != nil {
				return nil, err
			}
			st, err := s.phonesOrErr(ctx)
			if err != nil {
				return nil, err
			}
			if err := st.ClearToken(ctx, in.MSISDN); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "mms.phone.revoke", TargetType: "mms_phone", TargetID: in.MSISDN, Result: audit.ResultFailure, Error: err.Error()})
				return nil, phoneErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "mms.phone.revoke", TargetType: "mms_phone", TargetID: in.MSISDN, Result: audit.ResultSuccess})
			return nil, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "setMMSStaticIP", Method: http.MethodPut, Path: "/mms/phones/{msisdn}/static-ip",
		Summary: "Set a subscriber's fixed UE address (static_ip mode); blank clears it", Tags: tags},
		func(ctx context.Context, in *struct {
			MSISDN string `path:"msisdn" pattern:"^[0-9]{1,15}$" doc:"The subscriber's MSISDN (international digits)"`
			Body   MMSStaticIPRequest
		}) (*struct{ Body mmsstore.MMSPhone }, error) {
			if _, err := require(ctx, auth.PermMMSManage); err != nil {
				return nil, err
			}
			ip := strings.TrimSpace(in.Body.IP)
			if ip != "" {
				a, err := netip.ParseAddr(ip)
				if err != nil || a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() {
					return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("%q is not a phone's address", ip))
				}
				ip = a.Unmap().String()
			}
			st, err := s.phonesOrErr(ctx)
			if err != nil {
				return nil, err
			}
			details := map[string]any{"ip": ip}
			if err := st.SetStaticIP(ctx, in.MSISDN, ip); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "mms.phone.static_ip", TargetType: "mms_phone", TargetID: in.MSISDN, Result: audit.ResultFailure, Error: err.Error(), Details: details})
				return nil, phoneErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "mms.phone.static_ip", TargetType: "mms_phone", TargetID: in.MSISDN, Result: audit.ResultSuccess, Details: details})
			ph, err := st.Get(ctx, in.MSISDN)
			if err != nil {
				return nil, phoneErr(err)
			}
			return &struct{ Body mmsstore.MMSPhone }{Body: ph}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "sendMMSTest", Method: http.MethodPost, Path: "/mms/test",
		Summary: "Send a test MMS: EasyIMS hands it to the MMSC as a phone would, and the MMSC notifies the recipients by SMS", Tags: tags},
		func(ctx context.Context, in *struct{ Body MMSTestRequest }) (*struct{ Body MMSTestResult }, error) {
			if _, err := require(ctx, auth.PermMMSManage); err != nil {
				return nil, err
			}
			live, err := s.mmsLive(ctx)
			if err != nil {
				return nil, err
			}
			st, err := s.phonesOrErr(ctx)
			if err != nil {
				return nil, err
			}
			from := pdu.Number(strings.TrimSpace(in.Body.From))
			if d := mmsstore.Digits(from); d == "" || len(d) > 15 {
				return nil, huma.Error422UnprocessableEntity("sender: give a number")
			}
			from = "+" + live.PSTN.Numbering.Normalise(from)
			var to []string
			for _, r := range in.Body.To {
				n := live.PSTN.Numbering.Normalise(strings.TrimSpace(r))
				if mmsstore.Digits(n) != n || n == "" {
					return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("recipient: %q is not a number", r))
				}
				if ok, err := st.IsLocal(ctx, n); err != nil {
					return nil, s.internal(err)
				} else if !ok {
					return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("recipient: %s is not a subscriber with an MSISDN", r))
				}
				to = append(to, "+"+n)
			}
			parts := []pdu.Part{}
			if t := strings.TrimSpace(in.Body.Text); t != "" {
				parts = append(parts, pdu.Part{ContentType: "text/plain; charset=utf-8", Location: "text.txt", Data: []byte(t)})
			}
			if in.Body.Picture {
				parts = append(parts, pdu.Part{ContentType: "image/png", Location: "easyims.png", Data: testPicture()})
			}
			if len(parts) == 0 {
				return nil, huma.Error422UnprocessableEntity("give a text or attach the picture")
			}
			details := map[string]any{"from": from, "to": to, "parts": len(parts)}
			tid := fmt.Sprintf("easyims-%d", time.Now().UnixNano())
			tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			conf, err := mms.Send(tctx, live.MMS.InternalPort, from, pdu.SendReq{TransactionID: tid, From: from, To: to, Subject: in.Body.Subject, Parts: parts})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "mms.test.send", TargetType: "mms", Result: audit.ResultFailure, Error: err.Error(), Details: details})
				return nil, mmsErr(err)
			}
			out := MMSTestResult{Status: int(conf.ResponseStatus), StatusName: pdu.StatusName(conf.ResponseStatus), StatusText: conf.ResponseText,
				MessageID: conf.MessageID, Recipients: to}
			details["status"] = out.StatusName
			details["message_id"] = out.MessageID
			result := audit.ResultSuccess
			if conf.ResponseStatus != pdu.StatusOK {
				result = audit.ResultFailure
			}
			s.auditWrite(ctx, audit.Entry{Action: "mms.test.send", TargetType: "mms", Result: result, Details: details})
			return &struct{ Body MMSTestResult }{Body: out}, nil
		})
}

func phoneErr(err error) error {
	switch {
	case errors.Is(err, mmsstore.ErrNotFound):
		return huma.Error404NotFound("no subscriber with this MSISDN is known to MMS (subscribers are synchronised every minute)")
	case errors.Is(err, mmsstore.ErrInUse):
		return huma.Error409Conflict(err.Error())
	}
	return huma.Error500InternalServerError(err.Error())
}

func phoneSettings(live ims.Site, msisdn, url string, complete bool) mms.PhoneSettings {
	return mms.Settings(mms.PhoneInput{MSISDN: msisdn, URL: url, APN: live.MMS.DNN, MCC: live.MCC, MNC: live.MNC, Domain: live.Domain,
		Complete: complete, MaxBytes: live.MMS.MaxMessageKB * 1024})
}

// contentPart shows a part: text as text, images as base64.
func contentPart(p pdu.Part) MMSPart {
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(p.ContentType, ";", 2)[0]))
	out := MMSPart{ContentType: p.ContentType, Name: p.Location, Size: len(p.Data)}
	switch {
	case strings.HasPrefix(ct, "text/") || ct == "application/smil":
		out.Text = string(p.Data)
	case strings.HasPrefix(ct, "image/") && len(p.Data) <= 4<<20:
		out.Data = base64.StdEncoding.EncodeToString(p.Data)
	}
	return out
}

// mmsAction requeues or deletes a message, with an audit entry.
func (s *Server) mmsAction(ctx context.Context, action, id string, do func(*mms.Client, context.Context, string) error) error {
	c, _, err := s.mmscClient(ctx)
	if err != nil {
		return err
	}
	if err := do(c, ctx, id); err != nil {
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "mms_message", TargetID: id, Result: audit.ResultFailure, Error: err.Error()})
		return mmsErr(err)
	}
	s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "mms_message", TargetID: id, Result: audit.ResultSuccess})
	return nil
}

// testPicture is a small PNG: EasyIMS's accent colour in stripes.
func testPicture() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 160, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 160; x++ {
			c := color.RGBA{R: 0x1f, G: 0x6f, B: 0xeb, A: 0xff}
			if (x/20+y/20)%2 == 0 {
				c = color.RGBA{R: 0xf5, G: 0xf7, B: 0xfa, A: 0xff}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}
