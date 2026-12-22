// Package haendpoint tells a linked EasyIMS where each node of a
// high-availability pair answers and which certificate authority it uses.
//
// Each node has its own appliance CA, and only the active node serves the
// link API (the standby answers 503 ha.standby). EasyIMS pinned the CA of
// the node it paired with, so it can reach the other node only if the pair
// vouches for that node's CA: the active node polls its peer's
// GET /api/v1/ha/endpoint and puts both nodes' records in the link manifest
// (api_nodes), which EasyIMS reads over the connection it already trusts.
//
// A record is authenticated with a key both nodes derive from the pair key
// (the heartbeats' key, never on the wire): the peer's answer is taken only
// if its MAC checks and the certificate it presented chains to the CA it
// states. So a host on the management network cannot slip in its own CA.
package haendpoint

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Path is the endpoint each node serves without a sign-in, active or not.
const Path = "/api/v1/ha/endpoint"

// keyInfo separates this key from the pair key's other uses.
const keyInfo = "easyims-ha-api-endpoint-v1"

// Record is one node's API endpoint as the node states it.
type Record struct {
	Node     string `json:"node" enum:"a,b" doc:"The node: a or b"`
	Hostname string `json:"hostname,omitempty" required:"false"`
	URL      string `json:"url" doc:"https://host:port of the node's API"`
	CAPEM    string `json:"ca_pem" doc:"The node's appliance CA certificate (PEM): its HTTPS certificate chains to it"`
	MAC      string `json:"mac,omitempty" required:"false" doc:"HMAC-SHA256 over the record with a key derived from the pair key (hex)"`
}

// DeriveKey is the endpoint key: HMAC-SHA256 of keyInfo under the pair key.
func DeriveKey(pairKey []byte) []byte {
	m := hmac.New(sha256.New, pairKey)
	m.Write([]byte(keyInfo))
	return m.Sum(nil)
}

// caDER returns the DER of the record's CA certificate.
func caDER(pemText string) (*x509.Certificate, error) {
	b, _ := pem.Decode([]byte(pemText))
	if b == nil || b.Type != "CERTIFICATE" {
		return nil, errors.New("the CA is not a PEM certificate")
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return nil, fmt.Errorf("the CA: %w", err)
	}
	if !c.IsCA {
		return nil, errors.New("the CA certificate is not a CA")
	}
	return c, nil
}

func message(r Record) ([]byte, error) {
	ca, err := caDER(r.CAPEM)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(ca.Raw)
	return []byte(keyInfo + "\nnode " + r.Node + "\nhostname " + r.Hostname + "\nurl " + r.URL +
		"\nca " + hex.EncodeToString(sum[:]) + "\n"), nil
}

// CheckURL accepts an https URL with a host and port and nothing else.
func CheckURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Port() == "" || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("%q is not an https://host:port URL", s)
	}
	return nil
}

// Sign returns r with its MAC.
func Sign(key []byte, r Record) (Record, error) {
	if r.Node != "a" && r.Node != "b" {
		return r, fmt.Errorf("node %q: want a or b", r.Node)
	}
	if err := CheckURL(r.URL); err != nil {
		return r, err
	}
	msg, err := message(r)
	if err != nil {
		return r, err
	}
	m := hmac.New(sha256.New, key)
	m.Write(msg)
	r.MAC = hex.EncodeToString(m.Sum(nil))
	return r, nil
}

// ErrMAC means a record's MAC does not check: the pair keys differ, or the
// answer did not come from the peer.
var ErrMAC = errors.New("the record's MAC does not check")

// Verify checks r's MAC under key.
func Verify(key []byte, r Record) error {
	got, err := hex.DecodeString(r.MAC)
	if err != nil || len(got) != sha256.Size {
		return ErrMAC
	}
	want, err := Sign(key, r)
	if err != nil {
		return err
	}
	w, _ := hex.DecodeString(want.MAC)
	if !hmac.Equal(got, w) {
		return ErrMAC
	}
	return nil
}

// Chains checks that the certificate a node presented (leaf first) chains
// to the record's CA. The host name is not checked: the URL's address is
// what the MAC binds.
func Chains(r Record, presented []*x509.Certificate) error {
	if len(presented) == 0 {
		return errors.New("the node presented no certificate")
	}
	ca, err := caDER(r.CAPEM)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	inter := x509.NewCertPool()
	for _, c := range presented[1:] {
		inter.AddCert(c)
	}
	if _, err := presented[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		return fmt.Errorf("the node's certificate does not chain to its CA: %w", err)
	}
	return nil
}

// Fetch reads a node's record at base (https://host:port) and checks it:
// the node wanted, the MAC, and the certificate the connection presented.
func Fetch(ctx context.Context, base, wantNode string, key []byte) (Record, error) {
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		// The CA is not known yet: the record states it, and it is
		// checked against the MAC and the presented chain below.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}}} //nolint:gosec // checked below
	defer hc.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+Path, nil)
	if err != nil {
		return Record{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return Record{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return Record{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return Record{}, fmt.Errorf("%s: HTTP %d", Path, resp.StatusCode)
	}
	var r Record
	if err := json.Unmarshal(raw, &r); err != nil {
		return Record{}, err
	}
	if r.Node != wantNode {
		return Record{}, fmt.Errorf("the answer is node %q's, want node %q", r.Node, wantNode)
	}
	if err := Verify(key, r); err != nil {
		return Record{}, err
	}
	if resp.TLS == nil {
		return Record{}, errors.New("not a TLS connection")
	}
	if err := Chains(r, resp.TLS.PeerCertificates); err != nil {
		return Record{}, err
	}
	return r, nil
}

// Tracker keeps the peer's last verified record.
type Tracker struct {
	// Key returns the endpoint key (the agent derives it from the pair key).
	Key func(ctx context.Context) ([]byte, error)
	// Peer returns the peer's API base URL and node id; ok false: not paired.
	Peer func(ctx context.Context) (base, node string, ok bool)
	// Fetch reads a record (tests replace it); nil: Fetch.
	Fetch func(ctx context.Context, base, node string, key []byte) (Record, error)
	// Interval between polls; 0: one minute.
	Interval time.Duration

	mu   sync.Mutex
	key  []byte
	rec  *Record
	err  error
	seen time.Time
}

// Poll reads the peer's record once.
func (t *Tracker) Poll(ctx context.Context) error {
	base, node, ok := t.Peer(ctx)
	if !ok {
		t.mu.Lock()
		t.rec, t.err = nil, nil
		t.mu.Unlock()
		return nil
	}
	t.mu.Lock()
	key := t.key
	t.mu.Unlock()
	if key == nil {
		k, err := t.Key(ctx)
		if err != nil {
			t.record(nil, fmt.Errorf("the endpoint key: %w", err))
			return err
		}
		key = k
		t.mu.Lock()
		t.key = k
		t.mu.Unlock()
	}
	fetch := t.Fetch
	if fetch == nil {
		fetch = Fetch
	}
	r, err := fetch(ctx, base, node, key)
	if err != nil {
		// A key that no longer checks may be stale (the pair key changed):
		// read it again next time.
		if errors.Is(err, ErrMAC) {
			t.mu.Lock()
			t.key = nil
			t.mu.Unlock()
		}
		t.record(nil, err)
		return err
	}
	t.record(&r, nil)
	return nil
}

// record keeps a verified record; an error keeps the last good one (the
// peer may be down: its CA and address do not change with that).
func (t *Tracker) record(r *Record, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.err = err
	if r != nil {
		t.rec, t.seen = r, time.Now()
	}
}

// PeerRecord returns the peer's last verified record.
func (t *Tracker) PeerRecord() (Record, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rec == nil {
		return Record{}, false
	}
	return *t.rec, true
}

// Run polls until ctx ends.
func (t *Tracker) Run(ctx context.Context, logf func(msg string, args ...any)) {
	iv := t.Interval
	if iv <= 0 {
		iv = time.Minute
	}
	var last string
	for {
		err := t.Poll(ctx)
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		if msg != last && logf != nil {
			if err != nil {
				logf("ha endpoint: the peer's API endpoint could not be read", "err", err)
			} else {
				logf("ha endpoint: the peer's API endpoint is known")
			}
		}
		last = msg
		select {
		case <-ctx.Done():
			return
		case <-time.After(iv):
		}
	}
}
