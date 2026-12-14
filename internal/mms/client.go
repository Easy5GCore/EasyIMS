// Package mms talks to the MMSC (VectorCore MMSC) EasyIMS runs for MMS
// (ADR-0030): its API on loopback, which has no authentication and is
// reached only through EasyIMS's own API and permissions.
package mms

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

	"github.com/paulmataruso/easyims/internal/mms/pdu"
)

// ErrNotFound means the MMSC has no such message.
var ErrNotFound = errors.New("no such message")

// ErrConflict is the MMSC refusing an action in the message's state.
var ErrConflict = errors.New("the message is not in a state that allows this")

// Client is a client for the MMSC's API.
type Client struct {
	base string
	http *http.Client
}

// NewClient returns a client for the API on 127.0.0.1:port.
func NewClient(port int) *Client {
	return &Client{base: fmt.Sprintf("http://127.0.0.1:%d", port), http: &http.Client{Timeout: 8 * time.Second}}
}

// NewClientURL is NewClient for another base URL (tests).
func NewClientURL(base string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 8 * time.Second}}
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("the MMSC is not answering: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode == http.StatusConflict:
		return fmt.Errorf("%w: %s", ErrConflict, problem(b))
	case resp.StatusCode/100 != 2:
		return fmt.Errorf("MMSC: HTTP %d: %s", resp.StatusCode, problem(b))
	}
	if out == nil || len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	return json.Unmarshal(b, out)
}

// problem is the detail of a huma error body.
func problem(b []byte) string {
	var p struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(b, &p) == nil && (p.Detail != "" || p.Title != "") {
		return strings.TrimSpace(p.Title + ": " + p.Detail)
	}
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// Message states, as the MMSC numbers them.
var states = []string{"queued", "delivering", "delivered", "expired", "rejected", "forwarded", "unreachable"}

// StateName names a message state.
func StateName(n int) string {
	if n >= 0 && n < len(states) {
		return states[n]
	}
	return fmt.Sprintf("state %d", n)
}

// rawMessage is a message as the MMSC's API lists it.
type rawMessage struct {
	ID             string   `json:"ID"`
	TransactionID  string   `json:"TransactionID"`
	Status         int      `json:"Status"`
	Direction      int      `json:"Direction"`
	From           string   `json:"From"`
	To             []string `json:"To"`
	CC             []string `json:"CC"`
	BCC            []string `json:"BCC"`
	Subject        string   `json:"Subject"`
	ContentType    string   `json:"ContentType"`
	DeliveryReport bool     `json:"DeliveryReport"`
	ReadReport     bool     `json:"ReadReport"`
	MessageSize    int64    `json:"MessageSize"`
	ReceivedAt     string   `json:"ReceivedAt"`
	UpdatedAt      string   `json:"UpdatedAt"`
	Expiry         *string  `json:"Expiry"`
}

// MMSMessage is a message in EasyIMS's terms. Subject is part of the
// content: it is blank unless the caller may see content.
type MMSMessage struct {
	ID            string     `json:"id"`
	TransactionID string     `json:"transaction_id"`
	State         string     `json:"state" enum:"queued,delivering,delivered,expired,rejected,forwarded,unreachable"`
	Direction     string     `json:"direction" enum:"mo,mt"`
	From          string     `json:"from"`
	To            []string   `json:"to"`
	Cc            []string   `json:"cc"`
	Bcc           int        `json:"bcc" doc:"Number of hidden (Bcc) recipients"`
	Subject       string     `json:"subject,omitempty" required:"false"`
	SubjectHidden bool       `json:"subject_hidden" doc:"The subject is hidden: viewing it needs the mms.content permission"`
	Size          int64      `json:"size"`
	DeliveryRep   bool       `json:"delivery_report"`
	Received      *time.Time `json:"received,omitempty" required:"false"`
	Updated       *time.Time `json:"updated,omitempty" required:"false"`
	Expiry        *time.Time `json:"expiry,omitempty" required:"false"`
}

// Waiting says the message has not reached its recipients yet.
func (m MMSMessage) Waiting() bool { return m.State == "queued" || m.State == "delivering" }

func parseTime(s string) *time.Time {
	if s == "" {
		return nil
	}
	for _, f := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(f, s); err == nil {
			t = t.UTC()
			return &t
		}
	}
	return nil
}

func (r rawMessage) message(withContent bool) MMSMessage {
	m := MMSMessage{ID: r.ID, TransactionID: r.TransactionID, State: StateName(r.Status), Direction: "mo",
		From: pdu.Number(r.From), To: numbers(r.To), Cc: numbers(r.CC), Bcc: len(r.BCC), Size: r.MessageSize,
		DeliveryRep: r.DeliveryReport, Received: parseTime(r.ReceivedAt), Updated: parseTime(r.UpdatedAt)}
	if r.Direction == 1 {
		m.Direction = "mt"
	}
	if r.Expiry != nil {
		m.Expiry = parseTime(*r.Expiry)
	}
	if withContent {
		m.Subject = r.Subject
	} else {
		m.SubjectHidden = r.Subject != ""
	}
	return m
}

func numbers(in []string) []string {
	out := make([]string, 0, len(in))
	for _, a := range in {
		out = append(out, pdu.Number(a))
	}
	return out
}

// Messages lists the newest messages, optionally in one state.
func (c *Client) Messages(ctx context.Context, limit int, state string, withContent bool) ([]MMSMessage, error) {
	q := url.Values{"limit": {fmt.Sprint(limit)}}
	if state != "" {
		q.Set("status", state)
	}
	var out struct {
		Messages []rawMessage `json:"messages"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/messages?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	ms := make([]MMSMessage, 0, len(out.Messages))
	for _, r := range out.Messages {
		ms = append(ms, r.message(withContent))
	}
	return ms, nil
}

// Message reads one message.
func (c *Client) Message(ctx context.Context, id string, withContent bool) (*MMSMessage, error) {
	var r rawMessage
	if err := c.do(ctx, http.MethodGet, "/api/v1/messages/"+url.PathEscape(id), nil, &r); err != nil {
		return nil, err
	}
	m := r.message(withContent)
	return &m, nil
}

// MMSEvent is one step in a message's life.
type MMSEvent struct {
	Time    *time.Time `json:"time,omitempty" required:"false"`
	Source  string     `json:"source"`
	Type    string     `json:"type"`
	Summary string     `json:"summary"`
	Detail  string     `json:"detail,omitempty" required:"false"`
}

// Events lists a message's events, oldest first.
func (c *Client) Events(ctx context.Context, id string) ([]MMSEvent, error) {
	var out struct {
		Events []struct {
			Source, Type, Summary, Detail, CreatedAt string
		} `json:"events"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/messages/"+url.PathEscape(id)+"/events", nil, &out); err != nil {
		return nil, err
	}
	evs := make([]MMSEvent, 0, len(out.Events))
	for _, e := range out.Events {
		evs = append(evs, MMSEvent{Time: parseTime(e.CreatedAt), Source: e.Source, Type: e.Type, Summary: e.Summary, Detail: e.Detail})
	}
	return evs, nil
}

// MMSNotification is one WAP Push segment the MMSC handed the SMSC.
type MMSNotification struct {
	Recipient string     `json:"recipient"`
	Segment   int        `json:"segment"`
	Segments  int        `json:"segments"`
	State     string     `json:"state" enum:"pending,delivered,failed"`
	SMPPID    string     `json:"smpp_id,omitempty" required:"false" doc:"The SMSC's message id (find it on the SMS page)"`
	Error     string     `json:"error,omitempty" required:"false"`
	Submitted *time.Time `json:"submitted,omitempty" required:"false"`
	Completed *time.Time `json:"completed,omitempty" required:"false"`
}

// Notifications lists the WAP Push submissions of a message.
func (c *Client) Notifications(ctx context.Context, id string) ([]MMSNotification, error) {
	var out struct {
		Submissions []struct {
			SMPPMessageID, Recipient, ErrorText, SubmittedAt, CompletedAt string
			SegmentIndex, SegmentCount, State                             int
		} `json:"submissions"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/messages/"+url.PathEscape(id)+"/smpp-submissions", nil, &out); err != nil {
		return nil, err
	}
	ns := make([]MMSNotification, 0, len(out.Submissions))
	for _, s := range out.Submissions {
		st := "pending"
		switch s.State {
		case 1:
			st = "delivered"
		case 2:
			st = "failed"
		}
		ns = append(ns, MMSNotification{Recipient: pdu.Number(s.Recipient), Segment: s.SegmentIndex, Segments: s.SegmentCount, State: st,
			SMPPID: s.SMPPMessageID, Error: s.ErrorText, Submitted: parseTime(s.SubmittedAt), Completed: parseTime(s.CompletedAt)})
	}
	return ns, nil
}

// Delete removes a queued or delivering message with its content.
func (c *Client) Delete(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/messages/"+url.PathEscape(id), nil, nil)
}

// Requeue puts a message back in the queue, so its notification is sent
// again.
func (c *Client) Requeue(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/api/v1/messages/"+url.PathEscape(id)+"/actions", map[string]string{"action": "requeue"}, nil)
}

// Content reads a message as it was sent (the m-send-req), without
// changing its state (EasyIMS's MMSC build).
func (c *Client) Content(ctx context.Context, id string) (*pdu.PDU, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/v1/messages/"+url.PathEscape(id)+"/content", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the MMSC is not answering: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("MMSC: HTTP %d: %s", resp.StatusCode, problem(b))
	}
	return pdu.Decode(b)
}

// MMSCStatus is the MMSC's own state.
type MMSCStatus struct {
	Version   string         `json:"version"`
	Uptime    string         `json:"uptime"`
	StartedAt string         `json:"started_at"`
	Counts    map[string]int `json:"message_counts"`
}

// Status reads the MMSC's status.
func (c *Client) Status(ctx context.Context) (*MMSCStatus, error) {
	var st MMSCStatus
	if err := c.do(ctx, http.MethodGet, "/api/v1/system/status", nil, &st); err != nil {
		return nil, err
	}
	if st.Counts == nil {
		st.Counts = map[string]int{}
	}
	return &st, nil
}

// SMPPLink is an SMPP connection of the MMSC, as its API shows it.
type SMPPLink struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	SystemID string `json:"system_id"`
	// State is disconnected, connecting or bound.
	State string `json:"state" enum:"disconnected,connecting,bound"`
}

// Upstreams reads the state of the MMSC's SMPP connections.
func (c *Client) Upstreams(ctx context.Context) ([]SMPPLink, error) {
	var out struct {
		Upstreams []struct {
			Name     string `json:"name"`
			Host     string `json:"host"`
			Port     int    `json:"port"`
			State    int    `json:"state"`
			SystemID string `json:"system_id"`
		} `json:"upstreams"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/smpp/status", nil, &out); err != nil {
		return nil, err
	}
	us := make([]SMPPLink, 0, len(out.Upstreams))
	for _, u := range out.Upstreams {
		st := "disconnected"
		switch u.State {
		case 1:
			st = "connecting"
		case 2:
			st = "bound"
		}
		us = append(us, SMPPLink{Name: u.Name, Host: u.Host, Port: u.Port, SystemID: u.SystemID, State: st})
	}
	return us, nil
}

// SMPPUpstream is the MMSC's SMPP upstream record (PUT body).
type SMPPUpstream struct {
	Name               string
	Host               string
	Port               int
	SystemID           string
	Password           string
	SystemType         string
	BindMode           string
	EnquireLink        int
	ReconnectWait      int
	RegisteredDelivery int
	SourceAddrTON      *int
	SourceAddrNPI      *int
	DestAddrTON        *int
	DestAddrNPI        *int
	Active             bool
}

// EnsureUpstream makes the MMSC's SMPP upstream to the SMSC the one
// given: it adds or corrects it, and removes any other upstream (the
// SMSC is the only way notifications go).
func (c *Client) EnsureUpstream(ctx context.Context, want SMPPUpstream) (changed bool, err error) {
	var out struct {
		Upstreams []SMPPUpstream `json:"upstreams"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/smpp/upstreams", nil, &out); err != nil {
		return false, err
	}
	found := false
	for _, u := range out.Upstreams {
		if u.Name != want.Name {
			if err := c.do(ctx, http.MethodDelete, "/api/v1/smpp/upstreams/"+url.PathEscape(u.Name), nil, nil); err != nil {
				return changed, err
			}
			changed = true
			continue
		}
		found = sameUpstream(u, want)
	}
	if found {
		return changed, nil
	}
	if err := c.do(ctx, http.MethodPut, "/api/v1/smpp/upstreams/"+url.PathEscape(want.Name), want, nil); err != nil {
		return changed, err
	}
	return true, nil
}

func sameUpstream(a, b SMPPUpstream) bool {
	eq := func(x, y *int) bool { return x == nil && y == nil || x != nil && y != nil && *x == *y }
	return a.Host == b.Host && a.Port == b.Port && a.SystemID == b.SystemID && a.Password == b.Password && a.BindMode == b.BindMode &&
		a.EnquireLink == b.EnquireLink && a.RegisteredDelivery == b.RegisteredDelivery && a.Active == b.Active &&
		eq(a.SourceAddrTON, b.SourceAddrTON) && eq(a.SourceAddrNPI, b.SourceAddrNPI) && eq(a.DestAddrTON, b.DestAddrTON) && eq(a.DestAddrNPI, b.DestAddrNPI)
}

// Send hands the MMSC a message from an EasyIMS identity on its internal
// MM1 listener (the test tool): it returns the MMSC's m-send-conf.
func Send(ctx context.Context, mm1Port int, from string, req pdu.SendReq) (*pdu.PDU, error) {
	body := pdu.EncodeSendReq(req)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/mms", mm1Port), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/vnd.wap.mms-message")
	r.Header.Set("X-MSISDN", from)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(r)
	if err != nil {
		return nil, fmt.Errorf("the MMSC is not answering: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("MMSC: HTTP %d: %s", resp.StatusCode, problem(b))
	}
	return pdu.Decode(b)
}
