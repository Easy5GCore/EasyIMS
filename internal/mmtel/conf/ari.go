// Package conf is the ad-hoc conference focus of TS 24.147 and TS 24.605
// (ADR-0029): easyims-mmtel drives a second Asterisk instance over ARI,
// one mixing bridge per conference, dials the people a phone REFERs to the
// conference (taking their call with the phone over with Replaces), and
// answers the conference event package (RFC 4575) itself, since Asterisk
// has none.
package conf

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

	"github.com/coder/websocket"
)

// ARI is a minimal client of Asterisk's REST interface and its event
// websocket, for one Stasis application.
type ARI struct {
	Base     string // http://127.0.0.1:8089
	User     string
	Password string
	App      string
	HTTP     *http.Client
}

// ARIError is a non-2xx answer.
type ARIError struct {
	Op     string
	Status int
	Body   string
}

func (e *ARIError) Error() string {
	return fmt.Sprintf("ARI %s: HTTP %d %s", e.Op, e.Status, e.Body)
}

// IsNotFound says whether err is an ARI 404 (the channel or bridge is gone).
func IsNotFound(err error) bool {
	var ae *ARIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

func (a *ARI) client() *http.Client {
	if a.HTTP != nil {
		return a.HTTP
	}
	return &http.Client{Timeout: 5 * time.Second}
}

func (a *ARI) do(ctx context.Context, method, path string, q url.Values, body, out any) error {
	u := strings.TrimRight(a.Base, "/") + "/ari" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.SetBasicAuth(a.User, a.Password)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.client().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return &ARIError{Op: method + " " + path, Status: res.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	if out != nil {
		return json.NewDecoder(res.Body).Decode(out)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	return nil
}

// CallerID is a channel's caller or connected party.
type CallerID struct {
	Name   string `json:"name"`
	Number string `json:"number"`
}

// Channel is an ARI channel (the fields the focus uses).
type Channel struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	State    string   `json:"state"`
	Caller   CallerID `json:"caller"`
	Dialplan struct {
		Context string `json:"context"`
		Exten   string `json:"exten"`
	} `json:"dialplan"`
}

// Bridge is an ARI bridge.
type Bridge struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Channels []string `json:"channels"`
}

// ProtocolParam is one additional_protocol_params entry of a transfer.
type ProtocolParam struct {
	Name  string `json:"parameter_name"`
	Value string `json:"parameter_value"`
}

// Event is an ARI event (the types and fields the focus uses).
type Event struct {
	Type     string   `json:"type"`
	Channel  *Channel `json:"channel"`
	Args     []string `json:"args"`
	Cause    int      `json:"cause"`
	CauseTxt string   `json:"cause_txt"`
	// ChannelTransfer (Asterisk 22.3+, PJSIP_TRANSFER_HANDLING ari-only):
	// a REFER received on a channel.
	State   string `json:"state"`
	ReferTo *struct {
		RequestedDestination struct {
			// ProtocolID is the Call-ID of the dialog in Replaces.
			ProtocolID string `json:"protocol_id"`
			// Destination is the Refer-To user part.
			Destination string          `json:"destination"`
			Params      []ProtocolParam `json:"additional_protocol_params"`
		} `json:"requested_destination"`
	} `json:"refer_to"`
	ReferredBy *struct {
		SourceChannel *Channel `json:"source_channel"`
	} `json:"referred_by"`
}

// Answer answers a channel.
func (a *ARI) Answer(ctx context.Context, ch string) error {
	return a.do(ctx, http.MethodPost, "/channels/"+url.PathEscape(ch)+"/answer", nil, nil, nil)
}

// Hangup hangs a channel up with an ARI reason (normal, busy, unallocated,
// congestion, …).
func (a *ARI) Hangup(ctx context.Context, ch, reason string) error {
	q := url.Values{}
	if reason != "" {
		q.Set("reason", reason)
	}
	err := a.do(ctx, http.MethodDelete, "/channels/"+url.PathEscape(ch), q, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// CreateBridge makes a mixing bridge with a given id.
func (a *ARI) CreateBridge(ctx context.Context, id string) error {
	q := url.Values{"type": {"mixing"}, "name": {id}}
	return a.do(ctx, http.MethodPost, "/bridges/"+url.PathEscape(id), q, nil, nil)
}

// AddChannel puts a channel into a bridge.
func (a *ARI) AddChannel(ctx context.Context, bridge, ch string) error {
	q := url.Values{"channel": {ch}}
	return a.do(ctx, http.MethodPost, "/bridges/"+url.PathEscape(bridge)+"/addChannel", q, nil, nil)
}

// DestroyBridge removes a bridge (its channels stay up).
func (a *ARI) DestroyBridge(ctx context.Context, id string) error {
	err := a.do(ctx, http.MethodDelete, "/bridges/"+url.PathEscape(id), nil, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// Bridges lists the bridges.
func (a *ARI) Bridges(ctx context.Context) ([]Bridge, error) {
	var out []Bridge
	return out, a.do(ctx, http.MethodGet, "/bridges", nil, nil, &out)
}

// Channel reads one channel.
func (a *ARI) Channel(ctx context.Context, id string) (Channel, error) {
	var out Channel
	return out, a.do(ctx, http.MethodGet, "/channels/"+url.PathEscape(id), nil, nil, &out)
}

// Play plays a sound to everyone in a bridge.
func (a *ARI) Play(ctx context.Context, bridge, media string) error {
	q := url.Values{"media": {media}}
	return a.do(ctx, http.MethodPost, "/bridges/"+url.PathEscape(bridge)+"/play", q, nil, nil)
}

// TransferProgress reports a REFER's progress to the phone that sent it
// (a NOTIFY with a sipfrag): channel_progress, channel_answered,
// channel_unavailable or channel_declined.
func (a *ARI) TransferProgress(ctx context.Context, ch, state string) error {
	q := url.Values{"states": {state}}
	return a.do(ctx, http.MethodPost, "/channels/"+url.PathEscape(ch)+"/transfer_progress", q, nil, nil)
}

// Originate is a call the focus places.
type Originate struct {
	ID       string
	Endpoint string // PJSIP/<endpoint>/<uri>
	CallerID string
	Timeout  int // seconds
	AppArgs  string
	// Variables are set before the call goes out: SIP headers
	// (PJSIP_HEADER(add,…)) and the transfer handling.
	Variables map[string]string
}

// Originate places a call into the application.
func (a *ARI) Originate(ctx context.Context, o Originate) error {
	q := url.Values{"endpoint": {o.Endpoint}, "app": {a.App}, "appArgs": {o.AppArgs}}
	if o.CallerID != "" {
		q.Set("callerId", o.CallerID)
	}
	if o.Timeout > 0 {
		q.Set("timeout", fmt.Sprint(o.Timeout))
	}
	body := map[string]any{"variables": o.Variables}
	return a.do(ctx, http.MethodPost, "/channels/"+url.PathEscape(o.ID), q, body, nil)
}

// Events connects the application's event websocket, calls open once it
// is connected (Asterisk sends no event for that) and fn for every event
// until the connection or ctx ends.
func (a *ARI) Events(ctx context.Context, open func(), fn func(Event)) error {
	base, err := url.Parse(strings.TrimRight(a.Base, "/") + "/ari/events")
	if err != nil {
		return err
	}
	base.Scheme = strings.Replace(base.Scheme, "http", "ws", 1)
	base.RawQuery = url.Values{"app": {a.App}, "subscribeAll": {"false"}}.Encode()
	h := http.Header{}
	req, _ := http.NewRequest(http.MethodGet, "http://x/", nil)
	req.SetBasicAuth(a.User, a.Password)
	h.Set("Authorization", req.Header.Get("Authorization"))
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	c, _, err := websocket.Dial(dctx, base.String(), &websocket.DialOptions{HTTPHeader: h})
	cancel()
	if err != nil {
		return err
	}
	defer c.CloseNow()
	c.SetReadLimit(4 << 20)
	// On shutdown, a close handshake (a cancelled Read would drop the
	// connection, which Asterisk logs as a warning).
	stop := context.AfterFunc(ctx, func() { _ = c.Close(websocket.StatusNormalClosure, "shutting down") })
	defer stop()
	if open != nil {
		open()
	}
	for {
		_, data, err := c.Read(context.WithoutCancel(ctx))
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		var ev Event
		if err := json.Unmarshal(data, &ev); err != nil {
			continue
		}
		fn(ev)
	}
}
