package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"

	"github.com/paulmataruso/easyims/internal/haendpoint"
	"github.com/paulmataruso/easyims/internal/owner"
	"github.com/paulmataruso/easyims/internal/tlsutil"
)

// ownEndpoint is this node's signed API endpoint record (GET /api/v1/ha/
// endpoint, served by the active node and the standby alike): its letter,
// host name, API URL and the CA its HTTPS certificate chains to, MAC'd with
// the key both nodes derive from the pair key. The active node reads the
// peer's to pin the peer for EasyManager.
func (s *Server) ownEndpoint(ctx context.Context) (haendpoint.Record, error) {
	mode, err := s.d.HA.Mode()
	if err != nil || !mode.Paired {
		return haendpoint.Record{}, errCoreNotPaired
	}
	if s.d.TLS == nil {
		return haendpoint.Record{}, errNoTLS
	}
	_, port, err := net.SplitHostPort(s.d.Config.HTTP.Listen)
	if err != nil {
		return haendpoint.Record{}, err
	}
	ca, _, err := s.d.TLS.CA()
	if err != nil {
		return haendpoint.Record{}, err
	}
	rep := s.haCore
	if rep == nil {
		rep = newCoreReporter(s.d)
	}
	key, err := rep.pairKey(ctx)
	if err != nil {
		return haendpoint.Record{}, err
	}
	host, _ := os.Hostname()
	if mode.Node.Hostname != "" {
		host = mode.Node.Hostname
	}
	return haendpoint.Sign(key, haendpoint.Record{Node: string(mode.Node.ID), Hostname: host,
		URL: "https://" + net.JoinHostPort(mode.Node.Management.String(), port), CAPEM: string(ca)})
}

type constError string

func (e constError) Error() string { return string(e) }

const errNoTLS = constError("this node serves no TLS certificate")

func (s *Server) serveEndpoint(w http.ResponseWriter, req *http.Request) {
	rec, err := s.ownEndpoint(req.Context())
	if err != nil {
		code := http.StatusServiceUnavailable
		if err == errCoreNotPaired {
			code = http.StatusNotFound
		}
		writeProblem(w, problem(code, "ha.endpoint", err.Error()))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(rec)
}

// dialPeerChain returns the certificates a peer's API presents. Nothing is
// trusted here: PeerOwnerNode checks them against the CA the peer's signed
// record states.
func dialPeerChain(ctx context.Context, hostport string) ([]*x509.Certificate, error) {
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 3 * time.Second},
		Config: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}} //nolint:gosec // verified against the pair-vouched CA by the caller
	c, err := d.DialContext(ctx, "tcp", hostport)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.(*tls.Conn).ConnectionState().PeerCertificates, nil
}

// PeerOwnerNode is the peer's row for GET /owner/nodes, for the active node
// only (a standby's database is a read-only replica and cannot write its
// own row). The peer's record is read the way the pair already trusts it:
// signed with the pair-derived key and bound to the CA it states; then the
// leaf certificate the peer's API really presents must chain to that CA. A
// certificate the pair does not vouch for is never taken.
func (s *Server) PeerOwnerNode(ctx context.Context) (owner.PairNode, bool) {
	if s.d.HA.Role().Role != "active" {
		return owner.PairNode{}, false
	}
	rep := s.haCore
	if rep == nil {
		rep = newCoreReporter(s.d)
	}
	base, node, ok := rep.peerBase()
	if !ok {
		return owner.PairNode{}, false
	}
	key, err := rep.pairKey(ctx)
	if err != nil {
		return owner.PairNode{}, false
	}
	fetch, dial := s.ownerPeerFetch, s.ownerPeerDial
	if fetch == nil {
		fetch = haendpoint.Fetch
	}
	if dial == nil {
		dial = dialPeerChain
	}
	rec, err := fetch(ctx, base, node, key)
	if err != nil || rec.Node != node {
		return owner.PairNode{}, false
	}
	if err := haendpoint.Verify(key, rec); err != nil {
		return owner.PairNode{}, false
	}
	u, err := url.Parse(rec.URL)
	if err != nil || u.Host == "" || haendpoint.CheckURL(rec.URL) != nil {
		return owner.PairNode{}, false
	}
	certs, err := dial(ctx, u.Host)
	if err != nil || haendpoint.Chains(rec, certs) != nil {
		return owner.PairNode{}, false
	}
	sp := tlsutil.SPKI(certs[0])
	s.peerSPKI.Store(&sp)
	return owner.PairNode{Letter: rec.Node, Name: rec.Hostname, URL: rec.URL, Fingerprint: ownerclaim.Fingerprint(certs[0].Raw), SPKI: sp}, true
}

// overlayKeys adds the keys, read live: this node's own (and a staged next
// one), and the peer's as the last handshake showed it.
func (s *Server) overlayKeys(n *owner.PairNodes) {
	if s.d.TLS == nil {
		return
	}
	ci, err := s.d.TLS.Info()
	if err != nil {
		return
	}
	self := ""
	if mode, err := s.d.HA.Mode(); err == nil && mode.Paired {
		self = string(mode.Node.ID)
	} else {
		self = "a"
	}
	for i := range n.Nodes {
		if n.Nodes[i].Letter == self {
			n.Nodes[i].SPKI, n.Nodes[i].NextSPKI, n.Nodes[i].NextFingerprint = ci.SPKI, ci.NextSPKI, ci.NextFingerprint
		} else if p := s.peerSPKI.Load(); p != nil {
			n.Nodes[i].SPKI = *p
		}
	}
}
