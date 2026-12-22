package hapair

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/Easy5GCore/EasyCore-HA/hanode"
)

// Identity is one node of the pair as the pairing knows it: what goes into
// its own node.yaml and into its peer's.
type Identity struct {
	ID         hanode.ID  `yaml:"id"`
	Hostname   string     `yaml:"hostname"`
	Management netip.Addr `yaml:"management"`
	Transit    netip.Addr `yaml:"transit"`
	Loopback   netip.Addr `yaml:"loopback"`
	Link       netip.Addr `yaml:"link"`
	// WireGuardKey is the node's WireGuard public key ("" when unknown).
	WireGuardKey string `yaml:"wireguard_public_key,omitempty"`
}

// Node is own's node identity with peer as its peer.
func Node(own, peer Identity) hanode.Node {
	return hanode.Node{
		ID: own.ID, Hostname: own.Hostname, Management: own.Management, Transit: own.Transit,
		Loopback: own.Loopback, Link: own.Link,
		Peer: hanode.Peer{ID: peer.ID, Hostname: peer.Hostname, Management: peer.Management, Transit: peer.Transit,
			Loopback: peer.Loopback, Link: peer.Link, WireGuardKey: peer.WireGuardKey},
	}
}

// Identities splits a node identity into the node's and its peer's (the
// node's own WireGuard key is not in node.yaml: ownKey).
func Identities(n hanode.Node, ownKey string) (own, peer Identity) {
	own = Identity{ID: n.ID, Hostname: n.Hostname, Management: n.Management, Transit: n.Transit, Loopback: n.Loopback,
		Link: n.Link, WireGuardKey: ownKey}
	peer = Identity{ID: n.Peer.ID, Hostname: n.Peer.Hostname, Management: n.Peer.Management, Transit: n.Peer.Transit,
		Loopback: n.Peer.Loopback, Link: n.Peer.Link, WireGuardKey: n.Peer.WireGuardKey}
	return own, peer
}

// checkPair checks a pair of identities: a valid node.yaml for own, the
// peer's WireGuard key.
func checkPair(own, peer Identity) error {
	if _, err := ParseWireGuardKey(peer.WireGuardKey); err != nil {
		return fmt.Errorf("the peer's WireGuard public key: %w", err)
	}
	return Node(own, peer).Validate()
}

// marshalNode is node.yaml's content.
func marshalNode(n hanode.Node) ([]byte, error) {
	if err := n.Validate(); err != nil {
		return nil, err
	}
	b, err := yaml.Marshal(n)
	if err != nil {
		return nil, err
	}
	return append([]byte("# EasyIMS high availability: this node's identity in its pair.\n"+
		"# Written by easyims-agent ha; the authority for this node's own addresses.\n"), b...), nil
}

// ------------------------------------------------------------------- keys

// NewWireGuardKey returns a new WireGuard private key (base64, clamped as
// `wg genkey` makes it).
func NewWireGuardKey() (string, error) {
	var k [32]byte
	if _, err := rand.Read(k[:]); err != nil {
		return "", err
	}
	k[0] &= 248
	k[31] = (k[31] & 127) | 64
	return base64.StdEncoding.EncodeToString(k[:]), nil
}

// ParseWireGuardKey decodes a WireGuard key (32 bytes, base64).
func ParseWireGuardKey(s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != 32 {
		return nil, errors.New("want 32 bytes in base64 (44 characters), as `wg pubkey` prints")
	}
	return b, nil
}

// WireGuardPublic is the public key of a private key (base64 both).
func WireGuardPublic(private string) (string, error) {
	b, err := ParseWireGuardKey(private)
	if err != nil {
		return "", err
	}
	k, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// NewPairKey returns a new heartbeat key: 32 random bytes as 64 hex
// characters.
func NewPairKey() (string, error) {
	var k [32]byte
	if _, err := rand.Read(k[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(k[:]), nil
}
