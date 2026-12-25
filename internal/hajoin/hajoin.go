// Package hajoin is the pairing protocol of the web UI: the node that joins
// (node b, freshly installed) shows a one-time join code, its TLS
// certificate fingerprint and its WireGuard public key; the node the pair is
// made from (node a) is given the code and the fingerprint by the operator,
// and sends node b the pair bundle over HTTPS pinned to that fingerprint,
// sealed with a key derived from the code.
//
//   - The join code is 100 random bits, valid 15 minutes, used once, and
//     burnt after MaxFailures wrong proofs.
//   - Both keys (an HMAC key that proves knowledge of the code, an AES-GCM
//     key that seals the bundle) come from HKDF-SHA256 over the code, salted
//     with the product and node b's certificate fingerprint: a node a that
//     reached another server than the one whose fingerprint the operator
//     confirmed derives other keys, and node b refuses its proof.
//   - Every message carries a fresh nonce and its time; node b keeps the
//     nonces it saw (replay) and refuses times more than ClockSkew away.
//     The bundle message must carry the one-time server nonce of a hello
//     node b answered.
//   - The bundle is encrypted with the code-derived key, not only by TLS.
//
// Nothing here touches the host: the agent keeps the state (Offer, a file
// only root reads) and runs the pairing commands. The package is product
// neutral (the product name is part of every key and message), so a second
// appliance pairs with the same code.
package hajoin

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Version is the protocol version every message carries.
const Version = 1

// Limits of an offer.
const (
	// CodeTTL is how long a join code is valid.
	CodeTTL = 15 * time.Minute
	// RetryTTL is how long after the bundle was accepted the joining node
	// still takes a retry of its join from the same node a.
	RetryTTL = 24 * time.Hour
	// MaxFailures wrong proofs burn the code.
	MaxFailures = 5
	// ClockSkew is how far a message's time may be from the receiver's.
	ClockSkew = 2 * time.Minute
	// codeChars is the length of a code without separators (5 bits each).
	codeChars = 20
)

// The peer endpoints of the product API (under the API prefix).
const (
	PathHello    = "/api/v1/ha/pairing/peer/hello"
	PathBundle   = "/api/v1/ha/pairing/peer/bundle"
	PathRetry    = "/api/v1/ha/pairing/peer/retry"
	PathProgress = "/api/v1/ha/pairing/progress"
	// PathRekey takes the other node's pair link key rotation messages
	// (served by both roles).
	PathRekey = "/api/v1/ha/pairing/peer/rekey"
)

// Errors of the receiving side. Each maps to an HTTP status (Status).
var (
	ErrNoOffer   = errors.New("this node has no open join code: make one on its High availability page")
	ErrExpired   = errors.New("the join code has expired: make a new one on the joining node")
	ErrBurnt     = errors.New("the join code was cancelled or burnt after too many wrong attempts: make a new one on the joining node")
	ErrUsed      = errors.New("the join code was already used")
	ErrBadProof  = errors.New("wrong join code, or not the node whose fingerprint was confirmed")
	ErrReplay    = errors.New("this message was already received (replay)")
	ErrStale     = errors.New("the message's time is too far from this node's clock (check NTP on both nodes)")
	ErrVersion   = errors.New("another pairing protocol version or product")
	ErrMalformed = errors.New("malformed pairing message")
)

// Status is the HTTP status for a receiving-side error.
func Status(err error) int {
	switch {
	case errors.Is(err, ErrBadProof):
		return 403
	case errors.Is(err, ErrNoOffer):
		return 404
	case errors.Is(err, ErrReplay), errors.Is(err, ErrUsed):
		return 409
	case errors.Is(err, ErrExpired), errors.Is(err, ErrBurnt):
		return 410
	case errors.Is(err, ErrStale), errors.Is(err, ErrVersion), errors.Is(err, ErrMalformed):
		return 422
	}
	return 500
}

// ------------------------------------------------------------------ codes

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewCode makes a join code: 20 Crockford base32 characters (100 bits) in
// five groups of four.
func NewCode() string {
	b := make([]byte, codeChars)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on Linux
	}
	var sb strings.Builder
	for i, v := range b {
		if i > 0 && i%4 == 0 {
			sb.WriteByte('-')
		}
		sb.WriteByte(crockford[v&31])
	}
	return sb.String()
}

// NormCode canonicalises a typed code: case, spaces and dashes, and
// Crockford's aliases (I and L read 1, O reads 0).
func NormCode(s string) (string, error) {
	r := strings.NewReplacer("-", "", " ", "", "I", "1", "L", "1", "O", "0", "U", "V")
	c := r.Replace(strings.ToUpper(strings.TrimSpace(s)))
	if len(c) != codeChars {
		return "", fmt.Errorf("a join code has %d characters (groups of four), not %d", codeChars, len(c))
	}
	for _, ch := range c {
		if !strings.ContainsRune(crockford, ch) {
			return "", fmt.Errorf("a join code has no %q", ch)
		}
	}
	return c, nil
}

// NormFingerprint canonicalises a SHA-256 certificate fingerprint to
// upper-case hex pairs separated by colons (the System > Certificate form).
func NormFingerprint(s string) (string, error) {
	h := strings.NewReplacer(":", "", " ", "", "-", "").Replace(strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(strings.ToLower(s), "sha256:"))))
	if len(h) != 64 {
		return "", errors.New("a SHA-256 fingerprint has 64 hex digits")
	}
	var b strings.Builder
	for i := 0; i < 64; i += 2 {
		if !isHex(h[i]) || !isHex(h[i+1]) {
			return "", errors.New("a fingerprint is hex digits")
		}
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(h[i : i+2])
	}
	return b.String(), nil
}

func isHex(c byte) bool { return (c >= '0' && c <= '9') || (c >= 'A' && c <= 'F') }

// Fingerprint is the SHA-256 fingerprint of a DER certificate.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	f, _ := NormFingerprint(fmt.Sprintf("%x", sum[:]))
	return f
}

// ------------------------------------------------------------------ keys

// Keys are derived from a join code.
type Keys struct {
	auth, enc []byte
}

// DeriveKeys derives the proof and sealing keys from the code, bound to the
// product and to node b's certificate fingerprint.
func DeriveKeys(code, fingerprint, product string) (Keys, error) {
	c, err := NormCode(code)
	if err != nil {
		return Keys{}, err
	}
	fp, err := NormFingerprint(fingerprint)
	if err != nil {
		return Keys{}, err
	}
	salt := sha256.Sum256([]byte("easycore-ha-pair-v1|" + product + "|" + fp))
	auth, err := hkdf.Key(sha256.New, []byte(c), salt[:], "easycore-ha-pair auth", 32)
	if err != nil {
		return Keys{}, err
	}
	enc, err := hkdf.Key(sha256.New, []byte(c), salt[:], "easycore-ha-pair seal", 32)
	if err != nil {
		return Keys{}, err
	}
	return Keys{auth: auth, enc: enc}, nil
}

func (k Keys) mac(label string, v any) string {
	b, _ := json.Marshal(v)
	m := hmac.New(sha256.New, k.auth)
	m.Write([]byte(label + "\n"))
	m.Write(b)
	return base64.RawStdEncoding.EncodeToString(m.Sum(nil))
}

func (k Keys) check(label string, v any, mac string) bool {
	want := k.mac(label, v)
	return hmac.Equal([]byte(want), []byte(mac))
}

func aad(product, serverNonce, fingerprint string) []byte {
	return []byte("easycore-ha-pair-v1 bundle|" + product + "|" + serverNonce + "|" + fingerprint)
}

func (k Keys) seal(plain []byte, aadata []byte) (nonce, sealed string, err error) {
	blk, err := aes.NewCipher(k.enc)
	if err != nil {
		return "", "", err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return "", "", err
	}
	n := make([]byte, g.NonceSize())
	if _, err := rand.Read(n); err != nil {
		return "", "", err
	}
	return b64(n), b64(g.Seal(nil, n, plain, aadata)), nil
}

func (k Keys) open(nonce, sealed string, aadata []byte) ([]byte, error) {
	n, err1 := unb64(nonce)
	c, err2 := unb64(sealed)
	if err1 != nil || err2 != nil {
		return nil, ErrMalformed
	}
	blk, err := aes.NewCipher(k.enc)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	if len(n) != g.NonceSize() {
		return nil, ErrMalformed
	}
	p, err := g.Open(nil, n, c, aadata)
	if err != nil {
		return nil, ErrBadProof
	}
	return p, nil
}

func b64(b []byte) string            { return base64.RawStdEncoding.EncodeToString(b) }
func unb64(s string) ([]byte, error) { return base64.RawStdEncoding.DecodeString(s) }

// newNonce is 16 random bytes, base64.
func newNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b64(b)
}

// ------------------------------------------------------------------ messages

// NodeInfo describes a node to the other one. Nothing in it is secret.
type NodeInfo struct {
	Product    string   `json:"product"`
	Version    string   `json:"version"`
	Hostname   string   `json:"hostname"`
	Management string   `json:"management"`
	Interfaces []string `json:"interfaces,omitempty"`
	// WireGuardKey is the node's WireGuard public key (node b's, for the
	// pair link).
	WireGuardKey string `json:"wireguard_public_key,omitempty"`
}

// Hello is node a's first message: it proves knowledge of the code.
type Hello struct {
	V       int       `json:"v"`
	Product string    `json:"product"`
	Nonce   string    `json:"nonce"`
	Time    time.Time `json:"time"`
	From    NodeInfo  `json:"from"`
	MAC     string    `json:"mac,omitempty"`
}

// HelloReply is node b's answer: its own description and a one-time server
// nonce for the bundle, authenticated with the same key.
type HelloReply struct {
	V           int       `json:"v"`
	Product     string    `json:"product"`
	Nonce       string    `json:"nonce"` // the hello's nonce, echoed
	ServerNonce string    `json:"server_nonce"`
	Time        time.Time `json:"time"`
	Node        NodeInfo  `json:"node"`
	MAC         string    `json:"mac,omitempty"`
}

// BundleMsg carries the sealed pair bundle.
type BundleMsg struct {
	V           int       `json:"v"`
	Product     string    `json:"product"`
	ServerNonce string    `json:"server_nonce"`
	Nonce       string    `json:"nonce"` // AES-GCM nonce
	Time        time.Time `json:"time"`
	Sealed      string    `json:"sealed"`
}

// BundleReply confirms the bundle was accepted and the join started.
type BundleReply struct {
	V        int    `json:"v"`
	Accepted bool   `json:"accepted"`
	Detail   string `json:"detail,omitempty"`
	Nonce    string `json:"nonce"` // the bundle's server nonce, echoed
	MAC      string `json:"mac,omitempty"`
}

// Retry asks the joining node to run its join again with the bundle it
// holds (after a failed join).
type Retry struct {
	V       int       `json:"v"`
	Product string    `json:"product"`
	Nonce   string    `json:"nonce"`
	Time    time.Time `json:"time"`
	MAC     string    `json:"mac,omitempty"`
}

// ------------------------------------------------------------------ node a

// Sender is node a's side of one pairing: the code and node b's confirmed
// fingerprint.
type Sender struct {
	Product     string
	Fingerprint string
	keys        Keys
}

// NewSender checks the code and fingerprint and derives the keys.
func NewSender(product, code, fingerprint string) (*Sender, error) {
	fp, err := NormFingerprint(fingerprint)
	if err != nil {
		return nil, err
	}
	k, err := DeriveKeys(code, fp, product)
	if err != nil {
		return nil, err
	}
	return &Sender{Product: product, Fingerprint: fp, keys: k}, nil
}

// Hello makes a hello.
func (s *Sender) Hello(from NodeInfo, now time.Time) Hello {
	h := Hello{V: Version, Product: s.Product, Nonce: newNonce(), Time: now.UTC(), From: from}
	h.MAC = s.keys.mac("hello", h)
	return h
}

// CheckReply verifies node b's answer to h.
func (s *Sender) CheckReply(h Hello, r HelloReply) error {
	if r.V != Version || r.Product != s.Product {
		return ErrVersion
	}
	if r.Nonce != h.Nonce || r.ServerNonce == "" {
		return ErrBadProof
	}
	mac := r.MAC
	r.MAC = ""
	if !s.keys.check("hello-reply", r, mac) {
		return ErrBadProof
	}
	return nil
}

// Bundle seals the bundle for the server nonce of a checked reply.
func (s *Sender) Bundle(serverNonce string, bundle []byte, now time.Time) (BundleMsg, error) {
	n, sealed, err := s.keys.seal(bundle, aad(s.Product, serverNonce, s.Fingerprint))
	if err != nil {
		return BundleMsg{}, err
	}
	return BundleMsg{V: Version, Product: s.Product, ServerNonce: serverNonce, Nonce: n, Time: now.UTC(), Sealed: sealed}, nil
}

// CheckBundleReply verifies node b's confirmation.
func (s *Sender) CheckBundleReply(m BundleMsg, r BundleReply) error {
	if r.V != Version || r.Nonce != m.ServerNonce {
		return ErrBadProof
	}
	mac := r.MAC
	r.MAC = ""
	if !s.keys.check("bundle-reply", r, mac) {
		return ErrBadProof
	}
	return nil
}

// Retry makes a retry request.
func (s *Sender) Retry(now time.Time) Retry {
	r := Retry{V: Version, Product: s.Product, Nonce: newNonce(), Time: now.UTC()}
	r.MAC = s.keys.mac("retry", r)
	return r
}

// ------------------------------------------------------------------ node b

// Offer is node b's open join code with what it has seen. It holds the code
// (a secret): the agent keeps it in a file only root reads, and deletes it
// once the join is done or the offer is cancelled.
type Offer struct {
	ID          string    `json:"id"`
	Product     string    `json:"product"`
	Code        string    `json:"code"`
	Fingerprint string    `json:"fingerprint"`
	Created     time.Time `json:"created"`
	Expires     time.Time `json:"expires"`
	Failures    int       `json:"failures"`
	Burnt       bool      `json:"burnt,omitempty"`
	// HelloFrom and HelloAt: the last node a that proved the code.
	HelloFrom NodeInfo  `json:"hello_from,omitzero"`
	HelloAt   time.Time `json:"hello_at,omitzero"`
	// Accepted is when the bundle was accepted (the code is used).
	Accepted time.Time `json:"accepted,omitzero"`
	// ServerNonces are the one-time nonces handed out in hello replies.
	ServerNonces map[string]time.Time `json:"server_nonces,omitempty"`
	// Seen are the message nonces received (replay), kept until they are
	// older than the clock skew allows.
	Seen map[string]time.Time `json:"seen,omitempty"`
}

// NewOffer opens an offer for a node whose certificate has fingerprint.
func NewOffer(product, fingerprint string, now time.Time) (*Offer, error) {
	fp, err := NormFingerprint(fingerprint)
	if err != nil {
		return nil, err
	}
	id := make([]byte, 6)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	return &Offer{ID: fmt.Sprintf("%x", id), Product: product, Code: NewCode(), Fingerprint: fp,
		Created: now.UTC(), Expires: now.UTC().Add(CodeTTL)}, nil
}

// Open reports whether the code still takes a hello or a bundle.
func (o *Offer) Open(now time.Time) error {
	switch {
	case o == nil:
		return ErrNoOffer
	case o.Burnt:
		return ErrBurnt
	case !o.Accepted.IsZero():
		return ErrUsed
	case now.After(o.Expires):
		return ErrExpired
	}
	return nil
}

// State words the offer for the UI.
func (o *Offer) State(now time.Time) string {
	switch {
	case o.Burnt:
		return "burnt"
	case !o.Accepted.IsZero():
		return "accepted"
	case now.After(o.Expires):
		return "expired"
	case !o.HelloAt.IsZero():
		return "contacted"
	}
	return "waiting"
}

func (o *Offer) keys() (Keys, error) { return DeriveKeys(o.Code, o.Fingerprint, o.Product) }

// fresh checks a message's time and nonce, and records the nonce.
func (o *Offer) fresh(nonce string, at, now time.Time) error {
	if nonce == "" {
		return ErrMalformed
	}
	if d := now.Sub(at); d > ClockSkew || d < -ClockSkew {
		return ErrStale
	}
	for n, t := range o.Seen {
		if now.Sub(t) > 2*ClockSkew {
			delete(o.Seen, n)
		}
	}
	if _, ok := o.Seen[nonce]; ok {
		return ErrReplay
	}
	if o.Seen == nil {
		o.Seen = map[string]time.Time{}
	}
	o.Seen[nonce] = now
	return nil
}

// fail counts a wrong proof and burns the code at MaxFailures.
func (o *Offer) fail() error {
	o.Failures++
	if o.Failures >= MaxFailures {
		o.Burnt = true
	}
	return ErrBadProof
}

// AcceptHello checks a hello and answers it with self (this node). The
// caller saves the offer whatever the result (failures and nonces count).
func (o *Offer) AcceptHello(h Hello, self NodeInfo, now time.Time) (HelloReply, error) {
	if err := o.Open(now); err != nil {
		return HelloReply{}, err
	}
	if h.V != Version || h.Product != o.Product {
		return HelloReply{}, ErrVersion
	}
	k, err := o.keys()
	if err != nil {
		return HelloReply{}, err
	}
	mac := h.MAC
	h.MAC = ""
	if !k.check("hello", h, mac) {
		return HelloReply{}, o.fail()
	}
	if err := o.fresh(h.Nonce, h.Time, now); err != nil {
		return HelloReply{}, err
	}
	o.HelloFrom, o.HelloAt = h.From, now.UTC()
	sn := newNonce()
	if o.ServerNonces == nil {
		o.ServerNonces = map[string]time.Time{}
	}
	o.ServerNonces[sn] = now.UTC()
	r := HelloReply{V: Version, Product: o.Product, Nonce: h.Nonce, ServerNonce: sn, Time: now.UTC(), Node: self}
	r.MAC = k.mac("hello-reply", r)
	return r, nil
}

// AcceptBundle opens a sealed bundle. On success the code is used: it takes
// no other hello or bundle, only retries (AcceptRetry).
func (o *Offer) AcceptBundle(m BundleMsg, now time.Time) ([]byte, BundleReply, error) {
	if err := o.Open(now); err != nil {
		return nil, BundleReply{}, err
	}
	if m.V != Version || m.Product != o.Product {
		return nil, BundleReply{}, ErrVersion
	}
	if _, ok := o.ServerNonces[m.ServerNonce]; !ok || m.ServerNonce == "" {
		// Not a nonce this node handed out, or one already used.
		return nil, BundleReply{}, o.fail()
	}
	k, err := o.keys()
	if err != nil {
		return nil, BundleReply{}, err
	}
	plain, err := k.open(m.Nonce, m.Sealed, aad(o.Product, m.ServerNonce, o.Fingerprint))
	if err != nil {
		if errors.Is(err, ErrBadProof) {
			return nil, BundleReply{}, o.fail()
		}
		return nil, BundleReply{}, err
	}
	if err := o.fresh(m.Nonce, m.Time, now); err != nil {
		return nil, BundleReply{}, err
	}
	delete(o.ServerNonces, m.ServerNonce)
	o.Accepted = now.UTC()
	r := BundleReply{V: Version, Accepted: true, Nonce: m.ServerNonce}
	r.MAC = k.mac("bundle-reply", r)
	return plain, r, nil
}

// AcceptRetry checks a retry request: only after the bundle was accepted,
// within RetryTTL.
func (o *Offer) AcceptRetry(r Retry, now time.Time) error {
	switch {
	case o == nil:
		return ErrNoOffer
	case o.Burnt:
		return ErrBurnt
	case o.Accepted.IsZero():
		return fmt.Errorf("%w: no bundle was accepted yet", ErrMalformed)
	case now.Sub(o.Accepted) > RetryTTL:
		return ErrExpired
	}
	if r.V != Version || r.Product != o.Product {
		return ErrVersion
	}
	k, err := o.keys()
	if err != nil {
		return err
	}
	mac := r.MAC
	r.MAC = ""
	if !k.check("retry", r, mac) {
		return o.fail()
	}
	return o.fresh(r.Nonce, r.Time, now)
}

// ExpiresIn is the time left on the code (0 when it no longer takes a
// hello).
func (o *Offer) ExpiresIn(now time.Time) time.Duration {
	if o.Open(now) != nil {
		return 0
	}
	return o.Expires.Sub(now)
}
