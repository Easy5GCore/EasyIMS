package logs

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/sftp"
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
		"The connection may be intercepted, or the server was reinstalled. Shipping to this destination is stopped "+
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

// hostKeyAlgorithms restricts negotiation to the pinned key's type, so
// that a server offering several host keys always presents the pinned one.
func hostKeyAlgorithms(k ssh.PublicKey) []string {
	if k.Type() == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	return []string{k.Type()}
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

// Target is where an SFTP session goes.
type Target struct {
	Addr    string
	User    string
	Signer  ssh.Signer
	HostKey ssh.PublicKey
}

// SFTPSession is an authenticated SFTP connection.
type SFTPSession struct {
	ssh  *ssh.Client
	sftp *sftp.Client
	stop func() bool
}

// DialSFTP connects, checks the pinned host key and opens SFTP.
func DialSFTP(ctx context.Context, t Target) (*SFTPSession, error) {
	if t.HostKey == nil {
		return nil, ErrNoHostKey
	}
	conn, stop, err := dialTCP(ctx, t.Addr)
	if err != nil {
		return nil, err
	}
	want := t.HostKey
	cfg := &ssh.ClientConfig{
		User:              t.User,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(t.Signer)},
		HostKeyAlgorithms: hostKeyAlgorithms(want),
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			if !bytes.Equal(k.Marshal(), want.Marshal()) {
				return &HostKeyMismatchError{Addr: t.Addr, Want: ssh.FingerprintSHA256(want), Got: ssh.FingerprintSHA256(k)}
			}
			return nil
		},
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, t.Addr, cfg)
	if err != nil {
		stop()
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	client := ssh.NewClient(c, chans, reqs)
	sc, err := sftp.NewClient(client)
	if err != nil {
		stop()
		client.Close()
		return nil, fmt.Errorf("start SFTP: %w", err)
	}
	return &SFTPSession{ssh: client, sftp: sc, stop: stop}, nil
}

// Close ends the session.
func (s *SFTPSession) Close() {
	_ = s.sftp.Close()
	_ = s.ssh.Close()
	s.stop()
}

// Put writes data to dir/name atomically: it's written to a hidden
// temporary name in the same directory and renamed over the final name.
func (s *SFTPSession) Put(dir, name string, data []byte) error {
	if err := s.sftp.MkdirAll(dir); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	final := path.Join(dir, name)
	tmp := path.Join(dir, "."+name+".part")
	f, err := s.sftp.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fmt.Errorf("create %s: %w", tmp, err)
	}
	if _, err := f.ReadFrom(bytes.NewReader(data)); err != nil {
		_ = f.Close()
		_ = s.sftp.Remove(tmp)
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		_ = s.sftp.Remove(tmp)
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := s.sftp.PosixRename(tmp, final); err != nil {
		// Without the posix-rename extension a rename can't replace an
		// existing file (a batch re-sent after a crash): remove it first.
		_ = s.sftp.Remove(final)
		if err2 := s.sftp.Rename(tmp, final); err2 != nil {
			_ = s.sftp.Remove(tmp)
			return fmt.Errorf("rename to %s: %w", final, err2)
		}
	}
	return nil
}

// Probe checks that dir exists (creating it) and is writable by writing
// and removing a small file.
func (s *SFTPSession) Probe(dir string) error {
	if err := s.sftp.MkdirAll(dir); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	name := path.Join(dir, ".easyims-test-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	f, err := s.sftp.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}
	_, werr := f.Write([]byte("easyims log shipping test\n"))
	cerr := f.Close()
	rerr := s.sftp.Remove(name)
	return errors.Join(werr, cerr, rerr)
}
