package hajoin

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// ErrFingerprint means the server presented another certificate than the
// one whose fingerprint the operator confirmed.
var ErrFingerprint = errors.New("the joining node's certificate does not have the confirmed fingerprint: stop, and check that the address is the right node")

// CertSummary is what the certificate probe returns: the leaf
// certificate's fingerprint and subject, for the operator to compare with
// the joining node's page. Nothing else about the target is returned.
type CertSummary struct {
	Fingerprint string `json:"fingerprint"`
	Subject     string `json:"subject"`
}

// ProbeTimeout bounds a certificate probe: the TCP connect and the TLS
// handshake together.
const ProbeTimeout = 5 * time.Second

// ErrTarget is a pairing target this node refuses to connect to.
var ErrTarget = errors.New("refused pairing target")

// ParseTarget reads the joining node's management address as the operator
// typed it: an IP address only. No name (it could resolve anywhere), no
// port (the port is the product's web UI port), no URL.
func ParseTarget(address string) (netip.Addr, error) {
	a := strings.TrimSpace(address)
	a = strings.TrimSuffix(strings.TrimPrefix(a, "https://"), "/")
	ip, err := netip.ParseAddr(strings.Trim(a, "[]"))
	if err != nil {
		if _, _, perr := net.SplitHostPort(a); perr == nil {
			return netip.Addr{}, fmt.Errorf("%w: %q: give the address only; the port is the product's web UI port", ErrTarget, address)
		}
		return netip.Addr{}, fmt.Errorf("%w: %q: give the joining node's management IP address (not a name or a URL)", ErrTarget, address)
	}
	return ip.Unmap(), nil
}

// CheckTarget refuses an address a pairing probe or session must never
// reach: unspecified, loopback, link-local, multicast, broadcast (the
// limited broadcast and the directed broadcast of every local IPv4 network),
// this node's own addresses (local holds the host's interface prefixes) and
// the IMS service addresses (floating). The pair is IPv4.
func CheckTarget(a netip.Addr, local []netip.Prefix, floating []netip.Addr) error {
	a = a.Unmap()
	refuse := func(why string) error { return fmt.Errorf("%w: %s is %s", ErrTarget, a, why) }
	switch {
	case !a.IsValid():
		return fmt.Errorf("%w: no address", ErrTarget)
	case a.IsUnspecified():
		return refuse("the unspecified address")
	case a.IsLoopback():
		return refuse("a loopback address")
	case a.IsLinkLocalUnicast(), a.IsLinkLocalMulticast():
		return refuse("a link-local address")
	case a.IsMulticast(), a.IsInterfaceLocalMulticast():
		return refuse("a multicast address")
	case a == netip.AddrFrom4([4]byte{255, 255, 255, 255}):
		return refuse("the broadcast address")
	}
	for _, p := range local {
		if p.Addr().Unmap() == a {
			return refuse("one of this node's own addresses")
		}
		if p.Addr().Is4() && a.Is4() && p.Bits() < 31 && lastAddr(p.Masked()) == a {
			return refuse("the broadcast address of " + p.Masked().String())
		}
	}
	for _, f := range floating {
		if f.Unmap() == a {
			return refuse("a service address of the IMS")
		}
	}
	if !a.Is4() {
		return refuse("not an IPv4 address (the pair is IPv4)")
	}
	return nil
}

// lastAddr is the last address of an IPv4 prefix.
func lastAddr(p netip.Prefix) netip.Addr {
	b := p.Addr().As4()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v |= (1 << (32 - p.Bits())) - 1
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// TargetBase is the joining node's base URL: its address on the product's
// web UI port.
func TargetBase(a netip.Addr, port uint16) string {
	if port == 443 {
		return "https://" + a.String()
	}
	return "https://" + netip.AddrPortFrom(a, port).String()
}

// ProbeCertificate connects to target, runs the TLS handshake only and
// returns the leaf certificate's fingerprint and subject, without trusting
// it (the operator compares the fingerprint). Nothing is sent after the
// handshake, not even a close_notify: the TCP connection is closed as soon
// as the certificate is read. Connect and handshake share timeout.
func ProbeCertificate(ctx context.Context, target netip.AddrPort, timeout time.Duration) (CertSummary, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", target.String())
	if err != nil {
		return CertSummary{}, err
	}
	defer raw.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(dl)
	}
	tc := tls.Client(raw, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}) //nolint:gosec // only to read the fingerprint, which the operator confirms
	if err := tc.HandshakeContext(ctx); err != nil {
		return CertSummary{}, err
	}
	st := tc.ConnectionState()
	if len(st.PeerCertificates) == 0 {
		return CertSummary{}, errors.New("no certificate")
	}
	leaf := st.PeerCertificates[0]
	return CertSummary{Fingerprint: Fingerprint(leaf.Raw), Subject: leaf.Subject.String()}, nil
}

// PinnedClient is an HTTPS client that accepts exactly one certificate:
// the leaf with fingerprint (any CA, any name).
func PinnedClient(fingerprint string, timeout time.Duration) (*http.Client, error) {
	fp, err := NormFingerprint(fingerprint)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, //nolint:gosec // replaced by the pin below
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 || Fingerprint(raw[0]) != fp {
				return ErrFingerprint
			}
			return nil
		},
	}
	return &http.Client{Timeout: timeout, Transport: &http.Transport{TLSClientConfig: cfg, Proxy: nil, ForceAttemptHTTP2: false}}, nil
}

// Client talks to the joining node.
type Client struct {
	Base   string
	HTTP   *http.Client
	Sender *Sender
	Now    func() time.Time
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// PeerError is an error answer of the joining node.
type PeerError struct {
	Status int
	Detail string
}

func (e *PeerError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("the joining node answered %d: %s", e.Status, e.Detail)
	}
	return fmt.Sprintf("the joining node answered %d", e.Status)
}

func (c *Client) post(ctx context.Context, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	method := http.MethodPost
	if in == nil {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if errors.Is(err, ErrFingerprint) || strings.Contains(err.Error(), ErrFingerprint.Error()) {
			return ErrFingerprint
		}
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var p struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(b, &p)
		return &PeerError{Status: resp.StatusCode, Detail: p.Detail}
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil // 204: nothing to read
	}
	return json.Unmarshal(b, out)
}

// Hello greets the joining node and checks its answer.
func (c *Client) Hello(ctx context.Context, from NodeInfo) (HelloReply, error) {
	h := c.Sender.Hello(from, c.now())
	var r HelloReply
	if err := c.post(ctx, PathHello, h, &r); err != nil {
		return HelloReply{}, err
	}
	if err := c.Sender.CheckReply(h, r); err != nil {
		return HelloReply{}, fmt.Errorf("the joining node's answer: %w", err)
	}
	return r, nil
}

// SendBundle seals and sends the bundle for the server nonce of a fresh
// hello reply.
func (c *Client) SendBundle(ctx context.Context, serverNonce string, bundle []byte) (BundleReply, error) {
	m, err := c.Sender.Bundle(serverNonce, bundle, c.now())
	if err != nil {
		return BundleReply{}, err
	}
	var r BundleReply
	if err := c.post(ctx, PathBundle, m, &r); err != nil {
		return BundleReply{}, err
	}
	if err := c.Sender.CheckBundleReply(m, r); err != nil {
		return BundleReply{}, fmt.Errorf("the joining node's confirmation: %w", err)
	}
	return r, nil
}

// Retry asks the joining node to run its join again.
func (c *Client) Retry(ctx context.Context) error {
	var out struct{}
	return c.post(ctx, PathRetry, c.Sender.Retry(c.now()), &out)
}

// Progress reads the joining node's join progress (public, no secret).
func (c *Client) Progress(ctx context.Context) (Progress, error) {
	var p Progress
	err := c.post(ctx, PathProgress, nil, &p)
	return p, err
}
