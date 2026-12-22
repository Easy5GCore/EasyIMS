package haendpoint

import (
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

// ReportPath is the signed status report each node serves without a
// sign-in, active or not: what this node itself sees of EasyIMS's BGP
// sessions. The standby has no database and no sign-in, so the active node
// asks it here (the report holds no secret; the MAC says it is the peer's).
const ReportPath = "/api/v1/ha/ims-report"

const reportInfo = "easyims-ha-ims-report-v1"

// Signed is a report with its MAC. Report is the exact JSON the MAC covers.
type Signed struct {
	Report json.RawMessage `json:"report" doc:"The node's report (JSON)"`
	MAC    string          `json:"mac" doc:"HMAC-SHA256 over the report's bytes with a key derived from the pair key (hex)"`
}

func reportMAC(key, report []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(reportInfo + "\n"))
	m.Write(report)
	return hex.EncodeToString(m.Sum(nil))
}

// SignReport marshals v and signs it.
func SignReport(key []byte, v any) (Signed, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return Signed{}, err
	}
	return Signed{Report: b, MAC: reportMAC(key, b)}, nil
}

// VerifyReport checks the MAC.
func VerifyReport(key []byte, s Signed) error {
	got, err := hex.DecodeString(s.MAC)
	if err != nil || len(got) != sha256.Size {
		return ErrMAC
	}
	w, _ := hex.DecodeString(reportMAC(key, s.Report))
	if !hmac.Equal(got, w) {
		return ErrMAC
	}
	return nil
}

// FetchReport reads the peer's signed report at base (https://host:port),
// checks its MAC and decodes it into out. The peer's certificate is not
// checked: the MAC under the pair-derived key is what authenticates it, and
// the report is read-only information.
func FetchReport(ctx context.Context, base string, key []byte, out any) error {
	return FetchReportAt(ctx, base, ReportPath, key, out)
}

// FetchReportAt is FetchReport for another signed report path.
func FetchReportAt(ctx context.Context, base, path string, key []byte, out any) error {
	hc := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}}} //nolint:gosec // authenticated by the MAC
	defer hc.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
	}
	var s Signed
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	if err := VerifyReport(key, s); err != nil {
		return err
	}
	if len(s.Report) == 0 {
		return errors.New("empty report")
	}
	return json.Unmarshal(s.Report, out)
}
