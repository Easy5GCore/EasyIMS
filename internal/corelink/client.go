// Package corelink is EasyIMS's side of the link to an EasyOpen5GS core: the
// pairing link parser, a TLS client pinned to the core's appliance CA, and
// the calls the subscriber import needs (hello, pair, subscribers, SIM keys,
// IMS access, manifest, heartbeat, unpair). Everything goes over the core's
// /api/v1/link/* routes with the link token; the token is held by the
// service in the encrypted secret store and never leaves this package's
// callers in a log, an audit entry or an API answer.
package corelink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/cluster"
)

// PairingLink is a parsed eo5glink:// URL.
type PairingLink struct {
	Host string // host[:port]
	Code string
	Pin  string // sha256:<base64url of the CA's DER digest>
	Exp  time.Time
}

// ErrPairingLink means the pasted text is not a usable pairing link.
var ErrPairingLink = errors.New("not a pairing link")

// ParsePairingLink reads eo5glink://host:port?v=1&code=...&pin=sha256:...&exp=...
func ParsePairingLink(s string) (*PairingLink, error) {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "eo5glink" || u.Host == "" {
		return nil, fmt.Errorf("%w: it must start with eo5glink://", ErrPairingLink)
	}
	q := u.Query()
	if v := q.Get("v"); v != "" && v != "1" {
		return nil, fmt.Errorf("%w: link version %s is not supported (1)", ErrPairingLink, v)
	}
	p := &PairingLink{Host: u.Host, Code: q.Get("code"), Pin: q.Get("pin")}
	if p.Code == "" {
		return nil, fmt.Errorf("%w: the code is missing", ErrPairingLink)
	}
	if !strings.HasPrefix(p.Pin, "sha256:") || len(p.Pin) < 20 {
		return nil, fmt.Errorf("%w: the CA pin is missing", ErrPairingLink)
	}
	if e := q.Get("exp"); e != "" {
		t, err := time.Parse(time.RFC3339, e)
		if err != nil {
			return nil, fmt.Errorf("%w: the expiry is not a time", ErrPairingLink)
		}
		p.Exp = t
	}
	return p, nil
}

// Pin computes a CA's pin: sha256: + base64url of the SHA-256 of its DER.
func Pin(caPEM []byte) (string, error) {
	blk, _ := pem.Decode(caPEM)
	if blk == nil {
		return "", errors.New("no CA certificate")
	}
	if _, err := x509.ParseCertificate(blk.Bytes); err != nil {
		return "", err
	}
	h := sha256.Sum256(blk.Bytes)
	return "sha256:" + base64.RawURLEncoding.EncodeToString(h[:]), nil
}

// Error is a problem answer of the core.
type Error struct {
	Status     int
	Code       string // the core's stable code, e.g. link.scope_missing
	Detail     string
	RetryAfter time.Duration
	LinkState  string
}

func (e *Error) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("the core answered %d %s: %s", e.Status, e.Code, e.Detail)
	}
	return fmt.Sprintf("the core answered %d: %s", e.Status, e.Detail)
}

// Code returns the core's problem code in err, or "".
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// Client talks to one core. Token is empty for the public calls.
type Client struct {
	Base  string // https://host:port
	Token string
	HTTP  *http.Client
	// Sleep waits between retries (tests replace it).
	Sleep func(time.Duration)
	// Endpoints are the nodes of a core that is a high-availability pair,
	// in the order to try them (the node last seen active first); empty:
	// Base and HTTP only. Only the active node serves the link API: a
	// node that answers 503 ha.standby, or that can't be reached before
	// the request is sent, hands the call to the next one.
	Endpoints []Endpoint
	// Answered is the node of the endpoint that answered the last call
	// (set when Endpoints are used).
	Answered string
}

// Endpoint is one node of a core that is a high-availability pair.
type Endpoint struct {
	Node string
	Base string
	HTTP *http.Client
}

// IsStandby reports a node that is the standby of its pair.
func IsStandby(err error) bool { return Code(err) == "ha.standby" }

// notSent reports a transport error that happened before the request went
// out: the connection or the TLS handshake failed (also a certificate this
// node's pin does not accept), so no other node could have acted on it.
func notSent(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return true
	}
	var cv *tls.CertificateVerificationError
	var ua x509.UnknownAuthorityError
	var hn x509.HostnameError
	var ci x509.CertificateInvalidError
	return errors.As(err, &cv) || errors.As(err, &ua) || errors.As(err, &hn) || errors.As(err, &ci)
}

// maxRetries is how often a 503 with Retry-After is retried.
const maxRetries = 2

// maxWait caps a Retry-After wait.
const maxWait = 30 * time.Second

// PinnedHTTP returns an HTTP client that trusts only caPEM.
func PinnedHTTP(caPEM []byte) (*http.Client, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("the core's CA certificate is unreadable")
	}
	return &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}, nil
}

// do sends a request to the core, following a pair's active node.
func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	return c.doH(ctx, method, path, nil, in, out)
}

// doH is do with extra request headers.
func (c *Client) doH(ctx context.Context, method, path string, hdr http.Header, in, out any) error {
	if len(c.Endpoints) == 0 {
		return c.doAt(ctx, c.Base, c.HTTP, method, path, hdr, in, out)
	}
	var errs []error
	for i, ep := range c.Endpoints {
		err := c.doAt(ctx, ep.Base, ep.HTTP, method, path, hdr, in, out)
		var httpErr *Error
		transport := err != nil && !errors.As(err, &httpErr)
		// A GET that failed in transport is safe to repeat on another node.
		retry := IsStandby(err) || (err != nil && notSent(err)) ||
			(transport && method == http.MethodGet && ctx.Err() == nil)
		if err == nil || !retry || i == len(c.Endpoints)-1 {
			if err == nil || !retry {
				c.Answered = ep.Node
			}
			if err != nil && len(errs) > 0 {
				return errors.Join(append(errs, fmt.Errorf("node %s: %w", ep.Node, err))...)
			}
			if err != nil {
				return fmt.Errorf("node %s: %w", ep.Node, err)
			}
			return nil
		}
		errs = append(errs, fmt.Errorf("node %s: %w", ep.Node, err))
	}
	return errors.Join(errs...)
}

// doAt sends a request to one node and decodes the answer; 503 +
// Retry-After is retried.
func (c *Client) doAt(ctx context.Context, base string, hc *http.Client, method, path string, hdr http.Header, in, out any) error {
	var body []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = b
	}
	sleep := c.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(base, "/")+"/api/v1"+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		for k, vs := range hdr {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if c.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Token)
		}
		resp, err := hc.Do(req)
		if err != nil {
			return scrubErr(err, c.Token)
		}
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		_ = resp.Body.Close()
		if rerr != nil {
			return rerr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out == nil || len(raw) == 0 {
				return nil
			}
			return json.Unmarshal(raw, out)
		}
		e := &Error{Status: resp.StatusCode, Detail: http.StatusText(resp.StatusCode)}
		var p struct {
			Code      string `json:"code"`
			Detail    string `json:"detail"`
			LinkState string `json:"link_state"`
			Retry     int    `json:"retry_after"`
		}
		if json.Unmarshal(raw, &p) == nil {
			e.Code, e.LinkState = p.Code, p.LinkState
			if p.Detail != "" {
				e.Detail = p.Detail
			}
			if p.Retry > 0 {
				e.RetryAfter = time.Duration(p.Retry) * time.Second
			}
		}
		if h := resp.Header.Get("Retry-After"); h != "" {
			if n, err := strconv.Atoi(h); err == nil && n > 0 {
				e.RetryAfter = time.Duration(n) * time.Second
			}
		}
		if resp.StatusCode == http.StatusServiceUnavailable && e.RetryAfter > 0 && attempt < maxRetries {
			sleep(min(e.RetryAfter, maxWait))
			continue
		}
		return e
	}
}

// scrubErr keeps the token out of transport errors.
func scrubErr(err error, token string) error {
	if token != "" && strings.Contains(err.Error(), token) {
		return errors.New(strings.ReplaceAll(err.Error(), token, "***"))
	}
	return err
}

// Hello is GET /link/hello.
type Hello struct {
	Product     string   `json:"product"`
	InstanceID  string   `json:"instance_id"`
	LinkAPI     []int    `json:"link_api"`
	PairingOpen bool     `json:"pairing_open"`
	Linked      bool     `json:"linked"`
	TLS         HelloTLS `json:"tls"`
}

// HelloTLS is the pin material.
type HelloTLS struct {
	Mode  string `json:"mode"`
	CAPEM string `json:"ca_pem"`
	Pin   string `json:"pin"`
}

// HelloUnverified greets the core. It is the one call made without verifying the
// certificate: it only reads the public CA, whose digest the caller then
// compares with the pairing link's pin before anything is sent.
func HelloUnverified(ctx context.Context, host string) (*Hello, error) {
	hc := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}}} //nolint:gosec // the CA's pin is checked next
	c := &Client{Base: "https://" + host, HTTP: hc}
	var h Hello
	if err := c.do(ctx, http.MethodGet, "/link/hello", nil, &h); err != nil {
		return nil, err
	}
	return &h, nil
}

// Peer describes EasyIMS to the core.
type Peer struct {
	Kind       string `json:"kind"`
	InstanceID string `json:"instance_id"`
	Name       string `json:"name"`
	UIURL      string `json:"ui_url"`
	Version    string `json:"version"`
	LinkAPI    []int  `json:"link_api"`
}

// PairResult is the part of POST /link/pair's answer EasyIMS keeps.
type PairResult struct {
	LinkID       string   `json:"link_id"`
	Token        string   `json:"token"`
	Scopes       []string `json:"scopes"`
	CoreManifest struct {
		InstanceID string `json:"instance_id"`
		UIURL      string `json:"ui_url"`
		Product    struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"product"`
	} `json:"core_manifest"`
}

// Pair exchanges the code for the link token; no IMS manifest is sent
// (a subscribers-only link).
func (c *Client) Pair(ctx context.Context, code string, peer Peer) (*PairResult, error) {
	var r PairResult
	if err := c.do(ctx, http.MethodPost, "/link/pair", map[string]any{"code": code, "peer": peer}, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Heartbeat is POST /link/heartbeat.
func (c *Client) Heartbeat(ctx context.Context, status map[string]any) error {
	return c.do(ctx, http.MethodPost, "/link/heartbeat",
		map[string]any{"ims_revision": 0, "sent_at": time.Now().UTC(), "status": status}, nil)
}

// Unpair detaches from the core and revokes the token.
func (c *Client) Unpair(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/link/unpair", map[string]any{"mode": "detach"}, nil)
}

// SubscriberItem is one entry of the core's subscriber list (no keys).
type SubscriberItem struct {
	IMSI    string   `json:"imsi"`
	MSISDN  []string `json:"msisdn"`
	DNNs    []string `json:"dnns"`
	KeyType string   `json:"key_type"`
	Digest  string   `json:"digest"`
}

// SubscriberPage is a page of GET /link/subscribers.
type SubscriberPage struct {
	Items      []SubscriberItem `json:"items"`
	NextCursor string           `json:"next_cursor"`
	Total      int              `json:"total"`
}

// ListPageSize is the page size of the subscriber list (the core's maximum).
const ListPageSize = 500

// Subscribers reads one page of the list.
func (c *Client) Subscribers(ctx context.Context, cursor string) (*SubscriberPage, error) {
	q := url.Values{"limit": {strconv.Itoa(ListPageSize)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	var p SubscriberPage
	if err := c.do(ctx, http.MethodGet, "/link/subscribers?"+q.Encode(), nil, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// AllSubscribers pages through the whole list.
func (c *Client) AllSubscribers(ctx context.Context) ([]SubscriberItem, error) {
	var out []SubscriberItem
	cursor := ""
	for range 10000 {
		p, err := c.Subscribers(ctx, cursor)
		if err != nil {
			return nil, err
		}
		out = append(out, p.Items...)
		if p.NextCursor == "" || p.NextCursor == cursor {
			return out, nil
		}
		cursor = p.NextCursor
	}
	return nil, errors.New("the core's subscriber list does not end")
}

// KeyItem is one subscriber's SIM keys. Treat it as a secret: call Wipe
// when it has been handed on.
type KeyItem struct {
	IMSI string `json:"imsi"`
	K    string `json:"k"`
	OPc  string `json:"opc"`
	OP   string `json:"op"`
	AMF  string `json:"amf"`
}

// Wipe blanks the key values.
func (k *KeyItem) Wipe() { k.K, k.OPc, k.OP = "", "", "" }

// KeysBatch is the most IMSIs one keys call takes.
const KeysBatch = 100

// KeysResult answers POST /link/subscribers/keys.
type KeysResult struct {
	Items   []KeyItem `json:"items"`
	Missing []string  `json:"missing"`
}

// Wipe blanks every key in the result.
func (r *KeysResult) Wipe() {
	for i := range r.Items {
		r.Items[i].Wipe()
	}
}

// Keys fetches the SIM keys of up to KeysBatch subscribers.
func (c *Client) Keys(ctx context.Context, imsis []string) (*KeysResult, error) {
	if len(imsis) == 0 || len(imsis) > KeysBatch {
		return nil, fmt.Errorf("ask for 1 to %d subscribers' keys at a time", KeysBatch)
	}
	var r KeysResult
	if err := c.do(ctx, http.MethodPost, "/link/subscribers/keys", map[string]any{"imsis": imsis}, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// IMSAccessBatch is the most IMSIs one ims-access call takes.
const IMSAccessBatch = 500

// IMSAccessResult answers POST /link/subscribers/ims-access.
type IMSAccessResult struct {
	Items []struct {
		IMSI   string `json:"imsi"`
		Result string `json:"result"`
		Detail string `json:"detail"`
	} `json:"items"`
	Added           int  `json:"added"`
	Already         int  `json:"already"`
	Failed          int  `json:"failed"`
	RestartRequired bool `json:"restart_required"`
}

// IMSAccess gives up to IMSAccessBatch subscribers the ims (and xcap) sessions on the core.
func (c *Client) IMSAccess(ctx context.Context, imsis []string) (*IMSAccessResult, error) {
	if len(imsis) == 0 || len(imsis) > IMSAccessBatch {
		return nil, fmt.Errorf("give 1 to %d subscribers IMS access at a time", IMSAccessBatch)
	}
	var r IMSAccessResult
	if err := c.do(ctx, http.MethodPost, "/link/subscribers/ims-access", map[string]any{"imsis": imsis}, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// CoreInfo is what EasyIMS needs of GET /link/manifest.
type CoreInfo struct {
	InstanceID string `json:"instance_id"`
	// NTP is the core's NTP service (absent from older cores).
	NTP struct {
		Servers []string `json:"servers"`
	} `json:"ntp"`
	UIURL    string `json:"ui_url"`
	Revision int64  `json:"revision"`
	// Mode is the core's networking mode: l2 or l3.
	Mode      string `json:"mode"`
	UERouting struct {
		AnnouncesBGP bool     `json:"announces_bgp"`
		NextHop      string   `json:"next_hop"`
		Pools        []string `json:"pools"`
		// NextHopFloating: the core is an HA pair and next_hop floats to
		// its active node (newer cores; false from older ones).
		NextHopFloating bool `json:"next_hop_floating"`
	} `json:"ue_routing"`
	BGP CoreBGP `json:"bgp"`
	// APINodes are a high-availability pair's nodes: each node's API URL
	// and CA (newer cores; empty on a single node).
	APINodes []CoreAPINode `json:"api_nodes"`
	// Pair is the core's own pair report (newer cores; nil from older
	// ones). Use SanitisePair before showing it.
	Pair *Pair `json:"pair,omitempty"`
	// Cluster is the core's EasyCore cluster model (easycore.cluster/v1;
	// newer cores, nil from older ones).
	Cluster *cluster.Model `json:"cluster,omitempty"`
	// DNS is the core's DNS state (newer cores).
	DNS     *CoreDNS `json:"dns,omitempty"`
	Product struct {
		Version string `json:"version"`
	} `json:"product"`
	DNNs []struct {
		Name    string `json:"name"`
		Purpose string `json:"purpose"`
	} `json:"dnns"`
}

// CoreBGP is what EasyIMS reads of the manifest's bgp object.
type CoreBGP struct {
	LocalASN         uint32   `json:"local_asn"`
	PeeringAddresses []string `json:"peering_addresses"`
	// Nodes are the core's BGP speakers, one per node of an HA pair (newer
	// cores; absent from older ones).
	Nodes []CoreBGPNode `json:"nodes"`
}

// CoreBGPNode is one of the core's BGP speakers.
type CoreBGPNode struct {
	Node     string `json:"node"`
	Hostname string `json:"hostname"`
	Address  string `json:"address"`
	ASN      uint32 `json:"asn"`
	Role     string `json:"role"`
}

// Speakers are the core's BGP speakers: bgp.nodes, or from an older core
// one per bgp.peering_addresses entry (no node, no role).
func (b CoreBGP) Speakers() []CoreBGPNode {
	if len(b.Nodes) > 0 {
		return b.Nodes
	}
	out := []CoreBGPNode{}
	for _, a := range b.PeeringAddresses {
		out = append(out, CoreBGPNode{Address: a, ASN: b.LocalASN})
	}
	return out
}

// DefaultIMSDNN is the IMS data network's name when the manifest names none.
const DefaultIMSDNN = "ims"

// IMSDNN is the core's IMS data network name.
func (m *CoreInfo) IMSDNN() string {
	for _, d := range m.DNNs {
		if d.Purpose == "ims" && d.Name != "" {
			return d.Name
		}
	}
	return DefaultIMSDNN
}

// Manifest reads the core manifest.
func (c *Client) Manifest(ctx context.Context) (*CoreInfo, error) {
	var m CoreInfo
	if err := c.do(ctx, http.MethodGet, "/link/manifest", nil, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// CoreAPINode is one node of a high-availability core as its manifest
// states it.
type CoreAPINode struct {
	Node     string `json:"node"`
	Hostname string `json:"hostname"`
	URL      string `json:"url"`
	CAPEM    string `json:"ca_pem"`
	Role     string `json:"role"`
}

// CheckAPINode accepts a node a or b with an https://host:port URL and a
// CA certificate.
func CheckAPINode(n CoreAPINode) error {
	if n.Node != "a" && n.Node != "b" {
		return fmt.Errorf("node %q: want a or b", n.Node)
	}
	u, err := url.Parse(n.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Port() == "" || (u.Path != "" && u.Path != "/") || u.User != nil || u.RawQuery != "" {
		return fmt.Errorf("node %s: %q is not an https://host:port URL", n.Node, n.URL)
	}
	b, _ := pem.Decode([]byte(n.CAPEM))
	if b == nil || b.Type != "CERTIFICATE" {
		return fmt.Errorf("node %s: the CA is not a PEM certificate", n.Node)
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil || !c.IsCA {
		return fmt.Errorf("node %s: the CA certificate is not readable as a CA", n.Node)
	}
	return nil
}

// HADiagram reads what the core's HA page draws its diagram from
// (GET /link/ha): kept as decoded JSON, unchanged, so EasyIMS draws the
// very same diagram.
func (c *Client) HADiagram(ctx context.Context) (map[string]any, error) {
	var m map[string]any
	if err := c.do(ctx, http.MethodGet, "/link/ha", nil, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// FeatureSwitchover is the link feature this EasyIMS sends with its pair
// state (X-EasyCore-Features): it takes the core's switchover of its pair
// from the answer.
const FeatureSwitchover = "switchover"

// SwitchCommand is a switchover of this EasyIMS pair the core hands over in
// its answer to POST /link/pair-state: someone asked for it on a product's
// HA diagram (the core checked their ha.write, or the product it came
// through did).
type SwitchCommand struct {
	ID        string `json:"id"`
	Pair      string `json:"pair"`
	Node      string `json:"node"`
	User      string `json:"user"`
	Origin    string `json:"origin"`
	ExpiresIn int    `json:"expires_in_s"`
}

// SwitchOutcome is how a switchover went, as the core's POST
// /link/switchover-result takes it: code started, already_active,
// not_active, refused or error.
type SwitchOutcome struct {
	ID       string `json:"id"`
	Accepted bool   `json:"accepted"`
	Code     string `json:"code"`
	Reason   string `json:"reason"`
}

// pairStateAnswer is a newer core's answer to POST /link/pair-state (an
// older one answers 204 with no body).
type pairStateAnswer struct {
	Switchover *SwitchCommand `json:"switchover"`
}

// PostPair sends this EasyIMS pair's state to the core (POST /link/pair-state),
// in the heartbeat's status.pair shape, between heartbeats. With switchover
// it names the switchover feature, and the answer's switchover command
// (nil: none, or an older core) is returned.
func (c *Client) PostPair(ctx context.Context, p *Pair, switchover bool) (*SwitchCommand, error) {
	var ans pairStateAnswer
	var hdr http.Header
	if switchover {
		hdr = http.Header{"X-EasyCore-Features": []string{FeatureSwitchover}}
	}
	if err := c.doH(ctx, http.MethodPost, "/link/pair-state", hdr, map[string]any{"pair": p}, &ans); err != nil {
		return nil, err
	}
	return ans.Switchover, nil
}

// PostSwitchResult tells the core how a switchover it handed over went
// (POST /link/switchover-result).
func (c *Client) PostSwitchResult(ctx context.Context, r SwitchOutcome) error {
	if len(r.Reason) > 512 {
		r.Reason = r.Reason[:512]
	}
	return c.do(ctx, http.MethodPost, "/link/switchover-result", r, nil)
}

// ClusterSwitchRequest is POST /link/cluster-switchover: a switchover this
// EasyIMS's user asked for, of a pair the core reaches.
type ClusterSwitchRequest struct {
	Pair     string    `json:"pair"`
	Node     string    `json:"node"`
	User     string    `json:"user"`
	Host     string    `json:"host"`
	Nonce    string    `json:"nonce"`
	IssuedAt time.Time `json:"issued_at"`
}

// ClusterSwitchResult is the core's answer.
type ClusterSwitchResult struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason"`
}

// ClusterSwitchover hands a switchover to the core (POST
// /link/cluster-switchover, following its active node). A refusal is an
// *Error with the core's code (ha.cluster_switchover) and reason.
func (c *Client) ClusterSwitchover(ctx context.Context, in ClusterSwitchRequest) (*ClusterSwitchResult, error) {
	var out ClusterSwitchResult
	if err := c.do(ctx, http.MethodPost, "/link/cluster-switchover", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
