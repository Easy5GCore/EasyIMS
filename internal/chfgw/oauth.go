package chfgw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// tokenSource fetches and caches an OAuth 2.0 access token with the client
// credentials grant, as an NF does from the NRF (TS 29.510 §6.3.5.2.2
// AccessTokenReq; TS 33.501 §13.4.1.1).
type tokenSource struct {
	cfg    *Config
	client func(string) *http.Client
	m      *metrics
	log    *slog.Logger
	sem    chan struct{} // one fetch at a time; waiting respects the context

	mu         sync.Mutex
	token      string
	validUntil time.Time // refresh before this
	lastErr    string
	lastErrAt  time.Time
}

// tokenResponse is AccessTokenRsp (RFC 6749 §5.1).
type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
	Error       string `json:"error"`
}

// Token returns a valid token, fetching one when the cached one is missing
// or near its expiry.
func (t *tokenSource) Token(ctx context.Context) (string, error) {
	if tok := t.cached(); tok != "" {
		return tok, nil
	}
	select {
	case t.sem <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-t.sem }()
	if tok := t.cached(); tok != "" { // another request fetched it meanwhile
		return tok, nil
	}
	tok, ttl, err := t.fetch(ctx)
	t.mu.Lock()
	defer t.mu.Unlock()
	if err != nil {
		t.lastErr, t.lastErrAt = err.Error(), time.Now()
		t.m.inc("easyims_chfgw_oauth_token_fetches_total", "result", "error")
		return "", err
	}
	t.m.inc("easyims_chfgw_oauth_token_fetches_total", "result", "ok")
	// Refresh at 90% of the lifetime, and at least 5 s early.
	early := ttl / 10
	if early < 5*time.Second {
		early = 5 * time.Second
	}
	if early > ttl {
		early = ttl / 2
	}
	t.token, t.validUntil, t.lastErr = tok, time.Now().Add(ttl-early), ""
	return tok, nil
}

func (t *tokenSource) cached() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token != "" && time.Now().Before(t.validUntil) {
		return t.token
	}
	return ""
}

// Invalidate drops tok after the CHF refused it (401), so the next call
// fetches a new one.
func (t *tokenSource) Invalidate(tok string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token == tok {
		t.token = ""
	}
}

// status is what /v1/status shows (never the token).
func (t *tokenSource) status() (validUntil time.Time, lastErr string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token != "" {
		validUntil = t.validUntil
	}
	return validUntil, t.lastErr
}

func (t *tokenSource) fetch(ctx context.Context) (string, time.Duration, error) {
	o := t.cfg.CHF.OAuth2
	form := url.Values{
		"grant_type":   {"client_credentials"},
		"nfInstanceId": {t.cfg.NF.InstanceID},
		"nfType":       {t.cfg.CHF.NRF.RequesterNFType},
		"targetNfType": {"CHF"},
		"scope":        {o.Scope},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if o.ClientID != "" {
		req.SetBasicAuth(url.QueryEscape(o.ClientID), url.QueryEscape(o.ClientSecret))
	}
	resp, err := t.client(o.TokenURL).Do(req)
	if err != nil {
		return "", 0, describeTransportError(err, ctx)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return "", 0, err
	}
	var tr tokenResponse
	_ = json.Unmarshal(b, &tr)
	if resp.StatusCode != http.StatusOK {
		if tr.Error != "" {
			return "", 0, fmt.Errorf("token endpoint answered %d (%s)", resp.StatusCode, tr.Error)
		}
		return "", 0, fmt.Errorf("token endpoint answered %d", resp.StatusCode)
	}
	if tr.AccessToken == "" {
		return "", 0, errors.New("token endpoint gave no access_token")
	}
	if tr.TokenType != "" && !strings.EqualFold(tr.TokenType, "bearer") {
		return "", 0, fmt.Errorf("token endpoint gave token_type %q, not Bearer", tr.TokenType)
	}
	ttl := time.Duration(tr.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Minute // RFC 6749 leaves expires_in optional
	}
	return tr.AccessToken, ttl, nil
}
