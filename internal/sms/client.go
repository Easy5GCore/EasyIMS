package sms

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Client talks to the built-in SMSC's REST API (VectorCore SMSC with
// EasyIMS's patches). The API has no authentication and listens on
// 127.0.0.1 only; EasyIMS is its only client.
type Client struct {
	Base string // such as http://127.0.0.1:8092
	HTTP *http.Client
}

// NewClient returns a client for the API on 127.0.0.1:port.
func NewClient(port int) *Client {
	return &Client{Base: fmt.Sprintf("http://127.0.0.1:%d", port), HTTP: &http.Client{Timeout: 5 * time.Second}}
}

// ErrNotFound is the SMSC's 404.
var ErrNotFound = errors.New("not found")

// ErrConflict is the SMSC's 409: the message is no longer in the queue.
var ErrConflict = errors.New("the message is no longer waiting")

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("the SMSC is not answering: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode == http.StatusConflict:
		return ErrConflict
	case resp.StatusCode >= 300:
		var e struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Detail == "" {
			e.Detail = strings.TrimSpace(string(b))
		}
		return fmt.Errorf("SMSC %s %s: %d %s", method, path, resp.StatusCode, e.Detail)
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// rawStatus is GET /api/v1/status.
type rawStatus struct {
	Version       string    `json:"version"`
	Uptime        string    `json:"uptime"`
	UptimeSec     float64   `json:"uptime_sec"`
	StartedAt     time.Time `json:"started_at"`
	MessageCounts struct {
		Queued     int `json:"queued"`
		Dispatched int `json:"dispatched"`
		Delivered  int `json:"delivered"`
		Failed     int `json:"failed"`
		Expired    int `json:"expired"`
	} `json:"message_counts"`
}

// Status is the SMSC's state for the SMS page and the health card.
type SMSCStatus struct {
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
	UptimeSec float64   `json:"uptime_sec"`
	Delivered int       `json:"delivered"`
	Failed    int       `json:"failed"`
	Expired   int       `json:"expired"`
	// Waiting counts the messages in the queue (queued, dispatched or
	// waiting for a retry or the recipient).
	Waiting int `json:"waiting"`
	// Registered counts subscribers whose SMS registration is current.
	Registered int `json:"registered"`
}

// Status reads the SMSC's status, queue size and registrations.
func (c *Client) Status(ctx context.Context) (*SMSCStatus, error) {
	var r rawStatus
	if err := c.do(ctx, http.MethodGet, "/api/v1/status", nil, &r); err != nil {
		return nil, err
	}
	st := &SMSCStatus{Version: r.Version, StartedAt: r.StartedAt, UptimeSec: r.UptimeSec,
		Delivered: r.MessageCounts.Delivered, Failed: r.MessageCounts.Failed, Expired: r.MessageCounts.Expired}
	if q, err := c.rawQueue(ctx, 1000); err == nil {
		st.Waiting = len(q)
	}
	if regs, err := c.Registrations(ctx); err == nil {
		for _, g := range regs {
			if g.Current {
				st.Registered++
			}
		}
	}
	return st, nil
}

// rawMessage is VectorCore's messages row.
type rawMessage struct {
	ID                     string     `json:"id"`
	TPMR                   *int       `json:"tp_mr"`
	SMPPMsgID              string     `json:"smpp_msg_id"`
	OriginIface            string     `json:"origin_iface"`
	OriginPeer             string     `json:"origin_peer"`
	EgressIface            string     `json:"egress_iface"`
	EgressPeer             string     `json:"egress_peer"`
	SrcMSISDN              string     `json:"src_msisdn"`
	DstMSISDN              string     `json:"dst_msisdn"`
	DeferredReason         string     `json:"deferred_reason"`
	DeferredInterface      string     `json:"deferred_interface"`
	Payload                []byte     `json:"payload"`
	UDH                    []byte     `json:"udh"`
	Encoding               int        `json:"encoding"`
	DCS                    int        `json:"dcs"`
	Status                 string     `json:"status"`
	RetryCount             int        `json:"retry_count"`
	NextRetryAt            *time.Time `json:"next_retry_at"`
	DRRequired             bool       `json:"dr_required"`
	SubmittedAt            time.Time  `json:"submitted_at"`
	ExpiryAt               *time.Time `json:"expiry_at"`
	DeliveredAt            *time.Time `json:"delivered_at"`
	Kind                   string     `json:"kind"`
	RefMessageID           string     `json:"ref_message_id"`
	SMPPRegisteredDelivery *int       `json:"smpp_registered_delivery"`
}

// Message is a message as the SMS page shows it. Text is only filled in
// for a reveal (permission sms.content, audited).
type SMSMessage struct {
	ID     string `json:"id"`
	Kind   string `json:"kind" enum:"sm,status_report" doc:"sm: a short message; status_report: a status report the SMSC generated"`
	Status string `json:"status" enum:"QUEUED,DISPATCHED,WAIT_TIMER,WAIT_EVENT,WAIT_TIMER_EVENT,DELIVERED,FAILED,EXPIRED"`
	From   string `json:"from" doc:"Sender's number (international digits)"`
	To     string `json:"to" doc:"Recipient's number (international digits)"`
	// Origin and Egress are the interfaces the message came in and left on.
	Origin   string `json:"origin" doc:"Interface the message came in on (sip3gpp, smpp, internal …) and the peer"`
	Egress   string `json:"egress" doc:"Interface it was delivered on, when it was"`
	Encoding string `json:"encoding" enum:"gsm7,ucs2,text,binary"`
	Length   int    `json:"length" doc:"Characters (bytes for binary data)"`
	Segment  string `json:"segment,omitempty" required:"false" doc:"Part n of m of a concatenated message"`
	// Port is the application port a binary message is addressed to
	// (TS 23.040 9.2.3.24.3/4); Label names what that port carries.
	Port       int    `json:"port,omitempty" required:"false" doc:"Destination application port of a binary message (2948: WAP Push)"`
	Label      string `json:"label,omitempty" required:"false" doc:"What a binary message is: MMS notification for WAP Push (port 2948)"`
	Retries    int    `json:"retries"`
	Reason     string `json:"reason,omitempty" required:"false" doc:"Why it waits, or why it failed"`
	ReportWant bool   `json:"report_wanted" doc:"The sender asked for a status report"`
	// RefMessageID is, for a status report, the message it reports on.
	RefMessageID string     `json:"ref_message_id,omitempty" required:"false"`
	SubmittedAt  time.Time  `json:"submitted_at"`
	NextRetryAt  *time.Time `json:"next_retry_at,omitempty" required:"false"`
	DeliveredAt  *time.Time `json:"delivered_at,omitempty" required:"false"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty" required:"false"`
	Text         string     `json:"text,omitempty" required:"false" doc:"Message text; only in a reveal"`
}

// Waiting says whether the message is still in the queue.
func (m SMSMessage) Waiting() bool {
	switch m.Status {
	case "QUEUED", "DISPATCHED", "WAIT_TIMER", "WAIT_EVENT", "WAIT_TIMER_EVENT":
		return true
	}
	return false
}

func (r rawMessage) message(withText bool) SMSMessage {
	m := SMSMessage{ID: r.ID, Kind: r.Kind, Status: r.Status, From: r.SrcMSISDN, To: r.DstMSISDN,
		Origin: join(r.OriginIface, r.OriginPeer), Egress: join(r.EgressIface, r.EgressPeer),
		Retries: r.RetryCount, Reason: reasonText(r.DeferredReason), ReportWant: r.DRRequired || (r.SMPPRegisteredDelivery != nil && *r.SMPPRegisteredDelivery&0x03 != 0),
		RefMessageID: r.RefMessageID, SubmittedAt: r.SubmittedAt, NextRetryAt: r.NextRetryAt, DeliveredAt: r.DeliveredAt, ExpiresAt: r.ExpiryAt}
	if m.Kind == "" {
		m.Kind = "sm"
	}
	if m.Waiting() {
		m.DeliveredAt = nil
	} else {
		m.NextRetryAt = nil
	}
	if m.Status == "DELIVERED" {
		// VectorCore keeps the reason of the last failed attempt.
		m.Reason = ""
	}
	// VectorCore stores decoded text as UTF-8 for every text encoding
	// (codec.Encoding: 0 GSM 7-bit, 1 UCS-2, 2 UTF-8, 3 binary).
	text := ""
	switch r.Encoding {
	case 0:
		m.Encoding = "gsm7"
	case 1:
		m.Encoding = "ucs2"
	case 3:
		m.Encoding = "binary"
	default:
		m.Encoding = "text"
	}
	if m.Encoding == "binary" || !utf8.Valid(r.Payload) {
		m.Encoding = "binary"
		m.Length = len(r.Payload)
		text = fmt.Sprintf("(%d bytes of binary data)", len(r.Payload))
	} else {
		text = string(r.Payload)
		m.Length = utf8.RuneCount(r.Payload)
	}
	if len(r.UDH) >= 5 {
		// The concatenation element (TS 23.040 9.2.3.24.1) in the stored UDH.
		h := r.UDH
		if int(h[0])+1 == len(h) {
			h = h[1:]
		}
		for i := 0; i+1 < len(h); i += 2 + int(h[i+1]) {
			if h[i] == 0x00 && h[i+1] == 3 && i+4 < len(h) {
				m.Segment = fmt.Sprintf("%d of %d", h[i+4], h[i+3])
			}
			if h[i] == 0x08 && h[i+1] == 4 && i+5 < len(h) {
				m.Segment = fmt.Sprintf("%d of %d", h[i+5], h[i+4])
			}
			// Application port addressing, 8-bit (0x04) and 16-bit (0x05).
			if h[i] == 0x04 && h[i+1] == 2 && i+3 < len(h) {
				m.Port = int(h[i+2])
			}
			if h[i] == 0x05 && h[i+1] == 4 && i+5 < len(h) {
				m.Port = int(h[i+2])<<8 | int(h[i+3])
			}
		}
	}
	if m.Port == 2948 {
		// WAP Push (WDP port 2948): the MMSC's m-notification-ind (ADR-0030).
		m.Label = "MMS notification"
	}
	if m.Kind == "status_report" && text == "" {
		text = "(status report)"
	}
	if withText {
		m.Text = text
	}
	return m
}

// reasonText explains VectorCore's deferred_reason values.
func reasonText(r string) string {
	switch r {
	case "":
		return ""
	case "sgd_lookup", "route_lookup":
		return "no route: the recipient has no SMS over IMS registration (not registered, or not a subscriber)"
	case "sgd_delivery":
		return "delivery over SGd failed"
	case "candidate unavailable":
		return "the route is unavailable"
	case "sgd_alert_retry":
		return "retrying after the recipient became reachable"
	case "sip_timeout":
		// EasyIMS's SMSC patch 0015: a SIP delivery was tried.
		return "delivery failed: no final SIP response to the MESSAGE (the transaction timed out, as SIP 408)"
	}
	if code, ok := strings.CutPrefix(r, "sip_response:"); ok {
		return "delivery failed: the network answered SIP " + code
	}
	if e, ok := strings.CutPrefix(r, "sip_error: "); ok {
		return "delivery failed: the MESSAGE could not be sent (" + e + ")"
	}
	return r
}

func join(a, b string) string {
	if b == "" {
		return a
	}
	if a == "" {
		return b
	}
	return a + " (" + b + ")"
}

// Messages lists the newest messages (at most limit), without their text.
func (c *Client) Messages(ctx context.Context, limit int) ([]SMSMessage, error) {
	var raw []rawMessage
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/v1/messages?limit=%d", limit), nil, &raw); err != nil {
		return nil, err
	}
	out := make([]SMSMessage, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.message(false))
	}
	return out, nil
}

// BySMPPID finds the newest message the SMSC accepted over SMPP with
// the given message id (what submit_sm_resp returned).
func (c *Client) BySMPPID(ctx context.Context, smppID string) (*SMSMessage, error) {
	var raw []rawMessage
	if err := c.do(ctx, http.MethodGet, "/api/v1/messages?limit=200", nil, &raw); err != nil {
		return nil, err
	}
	for _, r := range raw {
		if r.SMPPMsgID == smppID {
			m := r.message(false)
			return &m, nil
		}
	}
	return nil, ErrNotFound
}

// ByPartIDs maps the SMPP message ids of the newest messages (at most
// limit) to their records, for following the delivery of many messages.
func (c *Client) ByPartIDs(ctx context.Context, limit int) (map[string]SMSMessage, error) {
	var raw []rawMessage
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/v1/messages?limit=%d", limit), nil, &raw); err != nil {
		return nil, err
	}
	out := make(map[string]SMSMessage, len(raw))
	for _, r := range raw {
		// The SMSC's SMPP ids restart from 1 with it, so an id can repeat:
		// the list is newest first and the newest record wins.
		if _, dup := out[r.SMPPMsgID]; r.SMPPMsgID != "" && r.Kind != "status_report" && !dup {
			out[r.SMPPMsgID] = r.message(false)
		}
	}
	return out, nil
}

// Message returns one message; with withText, its text too.
func (c *Client) Message(ctx context.Context, id string, withText bool) (*SMSMessage, error) {
	var r rawMessage
	if err := c.do(ctx, http.MethodGet, "/api/v1/messages/"+url.PathEscape(id), nil, &r); err != nil {
		return nil, err
	}
	m := r.message(withText)
	return &m, nil
}

func (c *Client) rawQueue(ctx context.Context, limit int) ([]rawMessage, error) {
	var raw []rawMessage
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/v1/messages/queue?limit=%d", limit), nil, &raw)
	return raw, err
}

// Queue lists the waiting messages, next due first, without their text.
func (c *Client) Queue(ctx context.Context, limit int) ([]SMSMessage, error) {
	raw, err := c.rawQueue(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]SMSMessage, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.message(false))
	}
	return out, nil
}

// Retry makes a waiting message due now (EasyIMS's patch 0009).
func (c *Client) Retry(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/api/v1/messages/queue/"+url.PathEscape(id)+"/retry", nil, nil)
}

// Cancel deletes a waiting message.
func (c *Client) Cancel(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/messages/queue/"+url.PathEscape(id), nil, nil)
}

// DeliveryReport is a delivery report the SMSC recorded.
type SMSDeliveryReport struct {
	ID         string    `json:"id"`
	MessageID  string    `json:"message_id"`
	Status     string    `json:"status" enum:"DELIVRD,FAILED,EXPIRED,UNDELIV"`
	Interface  string    `json:"interface"`
	ReportedAt time.Time `json:"reported_at"`
}

// DeliveryReports lists the newest delivery reports.
func (c *Client) DeliveryReports(ctx context.Context, limit int) ([]SMSDeliveryReport, error) {
	var raw []struct {
		ID          string    `json:"id"`
		MessageID   string    `json:"message_id"`
		Status      string    `json:"status"`
		EgressIface string    `json:"egress_iface"`
		ReportedAt  time.Time `json:"reported_at"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/v1/delivery-reports?limit=%d", limit), nil, &raw); err != nil {
		return nil, err
	}
	out := make([]SMSDeliveryReport, 0, len(raw))
	for _, r := range raw {
		out = append(out, SMSDeliveryReport{ID: r.ID, MessageID: r.MessageID, Status: r.Status, Interface: r.EgressIface, ReportedAt: r.ReportedAt})
	}
	return out, nil
}

// Registration is a subscriber the SMSC can deliver to over IMS: learned
// from the S-CSCF's third-party REGISTER.
type SMSRegistration struct {
	MSISDN  string    `json:"msisdn"`
	IMSI    string    `json:"imsi"`
	AOR     string    `json:"aor" doc:"The public identity MT messages are addressed to"`
	SCSCF   string    `json:"scscf" doc:"The S-CSCF that registered it (MT messages are routed through it)"`
	Expires time.Time `json:"expires"`
	// Current is false once the registration expired: the SMSC learns of
	// a de-registration only when the UE deregisters itself.
	Current bool `json:"current"`
}

// Registrations lists the SMSC's IMS registrations (EasyIMS's patch 0009).
func (c *Client) Registrations(ctx context.Context) ([]SMSRegistration, error) {
	var raw []struct {
		MSISDN     string    `json:"msisdn"`
		IMSI       string    `json:"imsi"`
		SIPAOR     string    `json:"sip_aor"`
		SCSCF      string    `json:"s_cscf"`
		Registered bool      `json:"registered"`
		Expiry     time.Time `json:"expiry"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/registrations", nil, &raw); err != nil {
		return nil, err
	}
	now := time.Now()
	out := make([]SMSRegistration, 0, len(raw))
	for _, r := range raw {
		out = append(out, SMSRegistration{MSISDN: r.MSISDN, IMSI: r.IMSI, AOR: r.SIPAOR, SCSCF: r.SCSCF, Expires: r.Expiry,
			Current: r.Registered && r.Expiry.After(now)})
	}
	return out, nil
}

// smppAccount is VectorCore's SMPP server account.
type smppAccount struct {
	ID              string `json:"id,omitempty"`
	Name            string `json:"name"`
	SystemID        string `json:"system_id"`
	Password        string `json:"password,omitempty"`
	AllowedIP       string `json:"allowed_ip"`
	BindType        string `json:"bind_type"`
	ThroughputLimit int    `json:"throughput_limit"`
	Enabled         bool   `json:"enabled"`
}

// SendTest hands the SMSC a test message over SMPP as systemID. When the
// SMSC doesn't know the account or its password (a new SMSC database, a
// new secret), the account is set first; the SMSC reloads accounts every
// few seconds, so the bind is retried for a while.
func (c *Client) SendTest(ctx context.Context, smppAddr, systemID, password string, s Submission) ([]Part, error) {
	parts, err := SendSMPP(ctx, smppAddr, systemID, password, s)
	if !bindRefused(err) {
		return parts, err
	}
	if err := c.EnsureAccount(ctx, systemID, password); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		parts, err = SendSMPP(ctx, smppAddr, systemID, password, s)
		if !bindRefused(err) || time.Now().After(deadline) {
			return parts, err
		}
	}
}

// OpenSession binds as systemID like SendTest does, making the account
// first when the SMSC refuses the bind.
func (c *Client) OpenSession(ctx context.Context, smppAddr, systemID, password string) (*Session, error) {
	ss, err := OpenSession(ctx, smppAddr, systemID, password)
	if !bindRefused(err) {
		return ss, err
	}
	if err := c.EnsureAccount(ctx, systemID, password); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		ss, err = OpenSession(ctx, smppAddr, systemID, password)
		if !bindRefused(err) || time.Now().After(deadline) {
			return ss, err
		}
	}
}

func bindRefused(err error) bool {
	var se *SMPPError
	if !errors.As(err, &se) || se.Command != "bind_transmitter" {
		return false
	}
	return se.Status == 0x0D || se.Status == 0x0E || se.Status == 0x0F
}

// EnsureAccount creates or updates the SMPP server account EasyIMS sends
// its test messages with, so that password is the one EasyIMS holds.
func (c *Client) EnsureAccount(ctx context.Context, systemID, password string) error {
	return c.EnsureSMPPAccount(ctx, Account{Name: "EasyIMS test messages", SystemID: systemID, Password: password, BindType: "transmitter", Throughput: 10})
}

// Account is an SMPP server account on the SMSC, for a client on this
// host (127.0.0.1).
type Account struct {
	Name, SystemID, Password string
	// BindType is transmitter, receiver or transceiver.
	BindType   string
	Throughput int
}

// EnsureSMPPAccount creates or updates an SMPP server account, so its
// password is the one EasyIMS holds.
func (c *Client) EnsureSMPPAccount(ctx context.Context, acc Account) error {
	var accs []smppAccount
	if err := c.do(ctx, http.MethodGet, "/api/v1/smpp/server/accounts", nil, &accs); err != nil {
		return err
	}
	systemID := acc.SystemID
	want := smppAccount{Name: acc.Name, SystemID: systemID, Password: acc.Password, AllowedIP: "127.0.0.1",
		BindType: acc.BindType, ThroughputLimit: acc.Throughput, Enabled: true}
	for _, a := range accs {
		if a.SystemID == systemID {
			return c.do(ctx, http.MethodPut, "/api/v1/smpp/server/accounts/"+url.PathEscape(a.ID), want, nil)
		}
	}
	return c.do(ctx, http.MethodPost, "/api/v1/smpp/server/accounts", want, nil)
}

// RoPeer is one charging peer of the SMSC's Ro client.
type RoPeer struct {
	Host    string `json:"host"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	// State is open, connecting or closed.
	State          string     `json:"state"`
	ConnectedSince *time.Time `json:"connected_since"`
	LastError      string     `json:"last_error"`
	LastErrorAt    *time.Time `json:"last_error_at"`
	RemoteHost     string     `json:"remote_host,omitempty"`
	RemoteRealm    string     `json:"remote_realm,omitempty"`
}

// RoStatus is the SMSC's Ro (IEC) client: GET /api/v1/ro/status of
// EasyIMS's VectorCore SMSC build (patch 0016).
type RoStatus struct {
	Enabled  bool     `json:"enabled"`
	Peers    []RoPeer `json:"peers"`
	Counters struct {
		Success   uint64 `json:"success"`
		Refused   uint64 `json:"refused"`
		Failed    uint64 `json:"failed"`
		Uncharged uint64 `json:"uncharged"`
	} `json:"counters"`
}

// RoStatus reads the SMSC's Ro client state.
func (c *Client) RoStatus(ctx context.Context) (*RoStatus, error) {
	var st RoStatus
	if err := c.do(ctx, http.MethodGet, "/api/v1/ro/status", nil, &st); err != nil {
		return nil, err
	}
	return &st, nil
}
