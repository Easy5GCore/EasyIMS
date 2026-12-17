// Package sshkeys holds the SSH key and host-key helpers shared by the SFTP
// backup targets: generating client keys, fetching and pinning host keys.
package sshkeys

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// sshTimeout bounds connecting and the SSH handshake.
const sshTimeout = 20 * time.Second

// KeyPair is a generated client key.
type KeyPair struct {
	// PrivatePEM is the OpenSSH private key. It goes to the secret store only.
	PrivatePEM string
	// Public is the public key in authorized_keys format, without comment.
	Public      string
	Fingerprint string
}

// GenerateKey creates an ed25519 key pair.
func GenerateKey(comment string) (*KeyPair, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return nil, err
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, err
	}
	return &KeyPair{
		PrivatePEM:  string(pem.EncodeToMemory(block)),
		Public:      strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))),
		Fingerprint: ssh.FingerprintSHA256(sp),
	}, nil
}

// AuthorizedKeysLine is the line to add to the remote account's
// ~/.ssh/authorized_keys: "restrict" turns off forwarding, PTYs and
// ~/.ssh/rc; SFTP keeps working.
func AuthorizedKeysLine(public, comment string) string {
	if public == "" {
		return ""
	}
	return "restrict " + public + " " + comment
}

// HostKeyMismatchError is returned when the server's host key isn't the
// pinned one.
type HostKeyMismatchError struct {
	Addr string
	Want string
	Got  string
}

func (e *HostKeyMismatchError) Error() string {
	return fmt.Sprintf("HOST KEY MISMATCH for %s: the pinned key is %s but the server presented %s. "+
		"The connection may be intercepted, or the server was reinstalled. The transfer is stopped "+
		"until an administrator fetches and accepts the new host key.", e.Addr, e.Want, e.Got)
}

// ErrNoHostKey is returned when no host key has been accepted yet.
var ErrNoHostKey = errors.New("no host key accepted yet: fetch the server's host key and accept it")

var errProbeDone = errors.New("host key captured")

// probeAlgorithms is the host key preference when fetching a key.
var probeAlgorithms = []string{
	ssh.KeyAlgoED25519,
	ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
	ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
}

// HostAddr joins a host and port.
func HostAddr(host string, port int) string {
	return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
}

func dialTCP(ctx context.Context, addr string) (net.Conn, func() bool, error) {
	d := net.Dialer{Timeout: sshTimeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	// Closing the connection when ctx ends unblocks the SSH/SFTP calls.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(sshTimeout))
	return conn, stop, nil
}

// FetchHostKey connects to addr and returns the host key the server
// presents, without authenticating.
func FetchHostKey(ctx context.Context, addr string) (ssh.PublicKey, error) {
	conn, stop, err := dialTCP(ctx, addr)
	if err != nil {
		return nil, err
	}
	defer stop()
	defer conn.Close()
	var got ssh.PublicKey
	cfg := &ssh.ClientConfig{
		User:              "easyims",
		HostKeyAlgorithms: probeAlgorithms,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			got = k
			return errProbeDone
		},
	}
	_, _, _, err = ssh.NewClientConn(conn, addr, cfg)
	if got != nil {
		return got, nil
	}
	if err == nil {
		err = errors.New("the server presented no host key")
	}
	return nil, err
}

// ParseHostKey parses a pinned key in authorized_keys format.
func ParseHostKey(s string) (ssh.PublicKey, error) {
	k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(s))
	return k, err
}

// MarshalHostKey formats a host key in authorized_keys format.
func MarshalHostKey(k ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
}

// HostKeyInfo is a host key presented by a server.
type HostKeyInfo struct {
	Key         string `json:"key" doc:"authorized_keys format"`
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	// Pinned is the currently accepted fingerprint, if any.
	Pinned string `json:"pinned,omitempty"`
	// Matches is true when the presented key is the pinned one.
	Matches bool `json:"matches"`
}

// ErrHostKeyChanged is returned when the key changed between fetch and accept.
var ErrHostKeyChanged = errors.New("the server now presents a different host key than the one shown; fetch it again")

// TestResult is the outcome of a connection test.
type TestResult struct {
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	DurationMS int64  `json:"duration_ms"`
}
