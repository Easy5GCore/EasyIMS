package haendpoint

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// PeerAuditPath is where a standby sends the audit entries its owner-token
// scope wrote (it has no writable database) to the active node, over the
// pair link: a signed batch, written to the active node's audit log.
const PeerAuditPath = "/api/v1/ha/peer/audit"

const peerAuditInfo = "easyims-ha-peer-audit-v1"

// ErrStale means a signed message is older than PeerAuditMaxAge (or from the
// future): a replayed batch, or clocks that differ by more than that.
var ErrStale = errors.New("the signed message is not recent")

// PeerAuditMaxAge is how old a batch may be when it arrives. The entries in
// it may be older (they carry their own times); the batch is sent fresh on
// every attempt.
const PeerAuditMaxAge = 10 * time.Minute

func peerAuditMAC(key, body []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(peerAuditInfo + "\n"))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// SignPeer marshals v and signs it with the audit context's MAC.
func SignPeer(key []byte, v any) (Signed, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return Signed{}, err
	}
	return Signed{Report: b, MAC: peerAuditMAC(key, b)}, nil
}

// VerifyPeer checks a Signed made by SignPeer and decodes it into out.
func VerifyPeer(key []byte, s Signed, out any) error {
	got, err := hex.DecodeString(s.MAC)
	if err != nil || len(got) != sha256.Size {
		return ErrMAC
	}
	w, _ := hex.DecodeString(peerAuditMAC(key, s.Report))
	if !hmac.Equal(got, w) {
		return ErrMAC
	}
	return json.Unmarshal(s.Report, out)
}

// PostPeer posts v, signed with key, to the peer at base+path (https://host:port).
// The peer's certificate is not checked: the MAC under the pair-derived key
// authenticates the message. It returns the peer's answer body.
func PostPeer(ctx context.Context, base, path string, key []byte, v any) ([]byte, error) {
	sg, err := SignPeer(key, v)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(sg)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}}} //nolint:gosec // authenticated by the MAC
	defer hc.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(base, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return raw, fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
	}
	return raw, nil
}
