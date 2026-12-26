package agentapi

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/url"
	"time"

	"github.com/paulmataruso/easyims/internal/hajoin"
)

// High availability: the pairing wizard, the per-node settings and the
// operations of the High availability page. The agent runs the pairing
// commands (internal/hapair) as root; the API only relays.

// HAIdentity is one node's identity in a pair, as the web UI shows it.
type HAIdentity struct {
	ID           string `json:"id" doc:"a or b"`
	Hostname     string `json:"hostname"`
	Management   string `json:"management" doc:"The node's own management address (its web UI and API; heartbeats' second path)"`
	Transit      string `json:"transit" doc:"The node's address on the OSPF transit network; also its OSPF router ID"`
	Loopback     string `json:"loopback" doc:"The node's BGP loopback /32, announced into OSPF"`
	Link         string `json:"link" doc:"The node's address inside the encrypted pair link (WireGuard ha0); never announced"`
	WireGuardKey string `json:"wireguard_public_key,omitempty" doc:"The node's WireGuard public key (not a secret)"`
}

// HANode is GET /v1/ha/node: this host's identity file and what the
// pairing wizard suggests from the host.
type HANode struct {
	Paired           bool         `json:"paired"`
	Self             HAIdentity   `json:"self"`
	Peer             HAIdentity   `json:"peer"`
	UpstreamRID      string       `json:"upstream_rid"`
	TransitBFD       bool         `json:"transit_bfd"`
	TransitInterface string       `json:"transit_interface,omitempty"`
	Hostname         string       `json:"hostname"`
	Interfaces       []HAHostLink `json:"interfaces"`
	// WireGuardKey is this host's WireGuard public key ("" none yet).
	WireGuardKey string `json:"wireguard_public_key,omitempty"`
}

// HAHostLink is one interface of the host with its IPv4 addresses.
type HAHostLink struct {
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
}

// HAOfferRequest opens a join offer on the node that joins.
type HAOfferRequest struct {
	Fingerprint string `json:"fingerprint"`
	Management  string `json:"management"`
}

// HAOffer is the joining node's open join code (Code only in the answer
// that made it).
type HAOffer struct {
	ID           string           `json:"id"`
	State        string           `json:"state" doc:"waiting, contacted (node a proved the code), accepted (the bundle came; the join runs), expired or burnt"`
	Code         string           `json:"code,omitempty" doc:"The one-time join code: shown once, in the answer that made it"`
	Fingerprint  string           `json:"fingerprint" doc:"SHA-256 fingerprint of this node's HTTPS certificate: node a's operator confirms it"`
	WireGuardKey string           `json:"wireguard_public_key"`
	Hostname     string           `json:"hostname"`
	Management   string           `json:"management"`
	Created      time.Time        `json:"created"`
	Expires      time.Time        `json:"expires"`
	Failures     int              `json:"failures" doc:"Wrong proofs so far; the code burns at 5"`
	HelloFrom    *hajoin.NodeInfo `json:"hello_from,omitempty"`
	HelloAt      *time.Time       `json:"hello_at,omitempty"`
	Accepted     *time.Time       `json:"accepted,omitempty"`
}

// HAPairRequest starts a pairing session on node a (or on the active node
// that replaces its failed peer): the joining node's address, its
// confirmed fingerprint and its join code, and the pair's identities.
type HAPairRequest struct {
	Mode        string     `json:"mode"`         // pair | replace
	PeerAddress string     `json:"peer_address"` // an IP address: the port is the product's web UI port
	Fingerprint string     `json:"fingerprint"`
	Code        string     `json:"code"`
	UpstreamRID string     `json:"upstream_rid"`
	Own         HAIdentity `json:"own"`
	Peer        HAIdentity `json:"peer"`
	// Actor names who started it (the API's signed-in user), for the log.
	Actor string `json:"actor"`
}

// HACheck is one pre-check of a pairing session. A failed check stops the
// pairing unless it is only a warning.
type HACheck struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Warning bool   `json:"warning,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// HAPairSession is a pairing session on node a. It never holds the code.
type HAPairSession struct {
	ID   string `json:"id"`
	Mode string `json:"mode" doc:"pair (make a pair from this single node) or replace (the active node pairs with the replacement of its failed peer)"`
	// Phase is checked (pre-checks and the dry run are shown, waiting for
	// the operator), running, failed, done or cancelled.
	Phase string `json:"phase"`
	// Stage is where a running or failed session is: adopt (or replace),
	// bundle, send, join.
	Stage       string           `json:"stage,omitempty"`
	PeerAddress string           `json:"peer_address"`
	Fingerprint string           `json:"fingerprint"`
	Peer        hajoin.NodeInfo  `json:"peer"`
	UpstreamRID string           `json:"upstream_rid"`
	Own         HAIdentity       `json:"own"`
	PeerID      HAIdentity       `json:"peer_identity"`
	Checks      []HACheck        `json:"checks"`
	Plan        hajoin.Progress  `json:"plan"`
	Local       *hajoin.Progress `json:"local,omitempty"`
	Remote      *hajoin.Progress `json:"remote,omitempty"`
	Error       string           `json:"error,omitempty"`
	Created     time.Time        `json:"created"`
	Updated     time.Time        `json:"updated"`
}

// HAPairing is GET /v1/ha/pair: the joining side's offer and the making
// side's session, whichever exist.
type HAPairing struct {
	Offer   *HAOffer         `json:"offer,omitempty"`
	Join    *hajoin.Progress `json:"join,omitempty"`
	Session *HAPairSession   `json:"session,omitempty"`
}

// HAUpstreamRequest sets this node's upstream router.
type HAUpstreamRequest struct {
	UpstreamRID string `json:"upstream_rid"`
	DryRun      bool   `json:"dry_run"`
}

// HATransitBFDRequest turns OSPF BFD on the transit interface on or off.
type HATransitBFDRequest struct {
	Enabled bool `json:"enabled"`
	DryRun  bool `json:"dry_run"`
}

// HARekeyRequest is POST /v1/ha/rekey: rotate the pair link's WireGuard keys.
type HARekeyRequest struct {
	Scope  string `json:"scope"`
	DryRun bool   `json:"dry_run"`
}

// HAForceRequest is a forced release, sent to the controller as root. The
// agent refuses a forced promotion: it stays with root on the node to
// promote (the API's user must not be able to make a node active).
type HAForceRequest struct {
	Kind            string `json:"kind"`
	OverrideRouting bool   `json:"override_routing"`
	Confirm         string `json:"confirm"`
}

// HAResult is the controller's answer to a request.
type HAResult struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason"`
}

// HADryRun asks for an operation's steps only.
type HADryRun struct {
	DryRun bool `json:"dry_run"`
}

// HANode reads this host's identity.
func (c *Client) HANode(ctx context.Context) (*HANode, error) {
	var out HANode
	return &out, c.do(ctx, http.MethodGet, "/v1/ha/node", nil, &out)
}

// HAPairing reads the offer and the session.
func (c *Client) HAPairing(ctx context.Context) (*HAPairing, error) {
	var out HAPairing
	return &out, c.do(ctx, http.MethodGet, "/v1/ha/pair", nil, &out)
}

// HAOfferCreate opens a join offer (the answer carries the code).
func (c *Client) HAOfferCreate(ctx context.Context, req HAOfferRequest) (*HAOffer, error) {
	var out HAOffer
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/pair/offer", req, &out)
}

// HAOfferCancel burns the open offer.
func (c *Client) HAOfferCancel(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "/v1/ha/pair/offer", nil, nil)
}

// HAMaintenanceMarker is the file the installer leaves while it holds the
// pair in maintenance mode for an upgrade (it lifts the mode at its end).
const HAMaintenanceMarker = "/var/lib/easyims/ha-maintenance-by-install"

// HAMaintenanceMarkerClear removes the installer's maintenance marker (a
// stuck upgrade left it); true when there was one.
func (c *Client) HAMaintenanceMarkerClear(ctx context.Context) (bool, error) {
	var out struct {
		Removed bool `json:"removed"`
	}
	err := c.do(ctx, http.MethodDelete, "/v1/ha/maintenance/marker", nil, &out)
	return out.Removed, err
}

// HAPeerHello relays node a's hello to the offer.
func (c *Client) HAPeerHello(ctx context.Context, h hajoin.Hello) (*hajoin.HelloReply, error) {
	var out hajoin.HelloReply
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/pair/peer/hello", h, &out)
}

// HAPeerBundle relays the sealed bundle; the join starts when it opens.
func (c *Client) HAPeerBundle(ctx context.Context, m hajoin.BundleMsg) (*hajoin.BundleReply, error) {
	var out hajoin.BundleReply
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/pair/peer/bundle", m, &out)
}

// HAPeerRetry relays a retry of the join.
func (c *Client) HAPeerRetry(ctx context.Context, r hajoin.Retry) error {
	return c.do(ctx, http.MethodPost, "/v1/ha/pair/peer/retry", r, nil)
}

// HAJoinProgress reads the join's progress on this node.
func (c *Client) HAJoinProgress(ctx context.Context) (*hajoin.Progress, error) {
	var out hajoin.Progress
	return &out, c.do(ctx, http.MethodGet, "/v1/ha/pair/progress", nil, &out)
}

// HACertProbe is the certificate probe's answer: the target the agent
// connected to (the address on the product's web UI port) and the leaf
// certificate's fingerprint and subject.
type HACertProbe struct {
	Target string `json:"target"`
	hajoin.CertSummary
}

// HAPeerCertificate reads the joining node's HTTPS certificate: the agent
// refuses targets that are not a plausible peer (hajoin.CheckTarget),
// connects only to the product's web UI port and runs the TLS handshake only.
// A refused target answers 400 with the code "refused"; Target is set on a
// failed probe too.
func (c *Client) HAPeerCertificate(ctx context.Context, address string) (*HACertProbe, error) {
	var out HACertProbe
	q := url.Values{"address": {address}}
	return &out, c.do(ctx, http.MethodGet, "/v1/ha/pair/peer-certificate?"+q.Encode(), nil, &out)
}

// HASessionStart greets the joining node, runs the pre-checks and the dry
// run.
func (c *Client) HASessionStart(ctx context.Context, req HAPairRequest) (*HAPairSession, error) {
	var out HAPairSession
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/pair/session", req, &out)
}

// HASessionConfirm runs the checked session.
func (c *Client) HASessionConfirm(ctx context.Context) (*HAPairSession, error) {
	var out HAPairSession
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/pair/session/confirm", struct{}{}, &out)
}

// HASessionRetry resumes a failed session from the stage that failed.
func (c *Client) HASessionRetry(ctx context.Context) (*HAPairSession, error) {
	var out HAPairSession
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/pair/session/retry", struct{}{}, &out)
}

// HASessionCancel ends a session that is not running.
func (c *Client) HASessionCancel(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "/v1/ha/pair/session", nil, nil)
}

// HASetUpstream sets this node's upstream router.
func (c *Client) HASetUpstream(ctx context.Context, req HAUpstreamRequest) (*hajoin.Progress, error) {
	var out hajoin.Progress
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/upstream", req, &out)
}

// HASetTransitBFD sets this node's transit BFD.
func (c *Client) HASetTransitBFD(ctx context.Context, req HATransitBFDRequest) (*hajoin.Progress, error) {
	var out hajoin.Progress
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/transit-bfd", req, &out)
}

// HAForce sends a forced release to the controller as root.
func (c *Client) HAForce(ctx context.Context, req HAForceRequest) (*HAResult, error) {
	var out HAResult
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/force", req, &out)
}

// HAArchives lists the re-seed archives.
func (c *Client) HAArchives(ctx context.Context) ([]HAArchive, error) {
	var out []HAArchive
	return out, c.do(ctx, http.MethodGet, "/v1/ha/archives", nil, &out)
}

// HAArchive is one re-seed archive.
type HAArchive struct {
	Name   string    `json:"name"`
	Kind   string    `json:"kind" doc:"data (a re-seed replaced the data; the newest three are kept), dissolve or leave (the identity and keys taken off the node; kept)"`
	Path   string    `json:"path"`
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
	Bytes  int64     `json:"bytes"`
	// Unfinished marks a dissolve or leave that stopped half-way.
	Unfinished bool `json:"unfinished,omitempty" required:"false" doc:"The dissolve or leave that made it stopped half-way: run it again to finish it"`
}

// HALeaveRequest is POST /v1/ha/leave.
type HALeaveRequest struct {
	DryRun bool `json:"dry_run"`
	// Force: leave although the peer is silent or reports this node lost.
	Force bool `json:"force"`
}

// HALeave runs (or, dry, checks and lists) this node's leave of its pair.
// It runs to the end before it answers (a few seconds: nothing redeploys).
func (c *Client) HALeave(ctx context.Context, req HALeaveRequest) (*hajoin.Progress, error) {
	var out hajoin.Progress
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/leave", req, &out)
}

// HADissolve runs (or, dry, lists) the dissolve of the pair.
func (c *Client) HADissolve(ctx context.Context, req HADryRun) (*hajoin.Progress, error) {
	var out hajoin.Progress
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/dissolve", req, &out)
}

// HARekey runs (or, dry, lists) the rotation of the pair link's keys.
func (c *Client) HARekey(ctx context.Context, req HARekeyRequest) (*hajoin.Progress, error) {
	var out hajoin.Progress
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/rekey", req, &out)
}

// HAPeerRekey relays the other node's rotation message (authenticated with
// the pair key).
func (c *Client) HAPeerRekey(ctx context.Context, m hajoin.RekeyMsg) (*hajoin.RekeyReply, error) {
	var out hajoin.RekeyReply
	return &out, c.do(ctx, http.MethodPost, "/v1/ha/pair/peer/rekey", m, &out)
}

// HAOperation is the last operation's progress (dissolve, upstream,
// transit-bfd).
func (c *Client) HAOperation(ctx context.Context) (*hajoin.Progress, error) {
	var out hajoin.Progress
	return &out, c.do(ctx, http.MethodGet, "/v1/ha/operation", nil, &out)
}

// HAEndpointKey is the key of the nodes' API endpoint records (hex),
// derived from the pair key.
type HAEndpointKey struct {
	Key string `json:"key"`
}

// HAEndpointKey reads the endpoint key; a node that is not paired answers
// an error with the code not_paired.
func (c *Client) HAEndpointKey(ctx context.Context) ([]byte, error) {
	var out HAEndpointKey
	if err := c.do(ctx, http.MethodGet, "/v1/ha/endpoint-key", nil, &out); err != nil {
		return nil, err
	}
	return hex.DecodeString(out.Key)
}
