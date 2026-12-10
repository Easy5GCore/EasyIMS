// Package subscribers manages IMS subscribers in pyHSS: reads come from
// pyHSS's database (never the key columns), writes go through its REST
// API. Ki, OPc and OP are accepted only on create and key change, and the
// SIM's other secrets (PINs, PUKs, ADM1, OTA keys) only through
// SetSIMSecrets; they are sent to pyHSS and never logged, audited, stored
// by EasyIMS or returned. Reads report only whether each one is set.
package subscribers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// pyHSS's API listens on localhost only (rendered config.yaml).
const hssAPI = "http://127.0.0.1:8080"

// SecretProvisioningKey and SecretDBPassword are the secret-store names
// of pyHSS's API key and database password (see internal/ims).
const (
	SecretProvisioningKey = "pyhss.config.provisioning_key"
	SecretDBPassword      = "pyhss.config.password"
)

type hssClient struct {
	http *http.Client
	key  func(context.Context) (string, error)
	base string // hssAPI unless set (tests)
}

// HSSError is an error reported by pyHSS, with key material removed.
type HSSError struct {
	Status int
	Reason string
}

func (e *HSSError) Error() string { return fmt.Sprintf("HSS: %s", e.Reason) }

var (
	hex32Re  = regexp.MustCompile(`(?i)\b[0-9a-f]{32}\b`)
	sqlTail  = regexp.MustCompile(`(?s)\s*\[SQL:.*$`)
	paramsRe = regexp.MustCompile(`(?s)\[parameters:.*?\]`)
)

// scrub removes anything that could be key material from a pyHSS message.
func scrub(s string) string {
	s = sqlTail.ReplaceAllString(s, "")
	s = paramsRe.ReplaceAllString(s, "")
	s = hex32Re.ReplaceAllString(s, "<redacted>")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return strings.TrimSpace(s)
}

func (c *hssClient) do(ctx context.Context, method, path string, in any, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	base := c.base
	if base == "" {
		base = hssAPI
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if key, err := c.key(ctx); err == nil && key != "" {
		req.Header.Set("Provisioning-Key", key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("HSS API unreachable (is pyhss-api running?): %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var failed struct {
		Result string `json:"result"`
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(raw, &failed)
	if resp.StatusCode >= 300 || strings.EqualFold(failed.Result, "Failed") {
		reason := failed.Reason
		if reason == "" {
			reason = http.StatusText(resp.StatusCode)
		}
		return &HSSError{Status: resp.StatusCode, Reason: scrub(reason)}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("HSS API: unexpected response: %w", err)
		}
	}
	return nil
}

// ids picks the id fields out of a pyHSS create response; everything else
// (including returned keys) is discarded unread.
type createResp struct {
	AucID           int `json:"auc_id"`
	SubscriberID    int `json:"subscriber_id"`
	IMSSubscriberID int `json:"ims_subscriber_id"`
	APNID           int `json:"apn_id"`
}

func (c *hssClient) put(ctx context.Context, path string, in any) (createResp, error) {
	var out createResp
	err := c.do(ctx, http.MethodPut, path, in, &out)
	return out, err
}

func (c *hssClient) patch(ctx context.Context, path string, in any) error {
	return c.do(ctx, http.MethodPatch, path, in, nil)
}

// redact removes the given values (secrets the request carried) from an
// HSS error's text, on top of what scrub already removed.
func redact(err error, values ...string) error {
	var he *HSSError
	if errors.As(err, &he) {
		for _, v := range values {
			if v != "" {
				he.Reason = strings.ReplaceAll(he.Reason, v, "<redacted>")
			}
		}
	}
	return err
}

func (c *hssClient) del(ctx context.Context, path string) error {
	err := c.do(ctx, http.MethodDelete, path, nil, nil)
	var he *HSSError
	if errors.As(err, &he) && (he.Status == http.StatusNotFound || strings.Contains(strings.ToLower(he.Reason), "no ")) {
		return nil // already gone
	}
	return err
}
