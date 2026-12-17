package backuptarget

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"sort"
	"strconv"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/paulmataruso/easyims/internal/backupfmt"
	"github.com/paulmataruso/easyims/internal/sshkeys"
)

// sshTimeout bounds connecting and the SSH handshake.
const sshTimeout = 20 * time.Second

// SFTPConfig is an SFTP target. Exactly one of Password and PrivateKey is
// used (the key when both are set). HostKey is the pinned server key in
// authorized_keys format; without it nothing connects.
type SFTPConfig struct {
	Host       string
	Port       int
	User       string
	Dir        string
	Password   string
	PrivateKey string // OpenSSH private key (PEM)
	HostKey    string
}

// Addr is host:port.
func (c SFTPConfig) Addr() string { return sshkeys.HostAddr(c.Host, c.Port) }

type sftpTarget struct {
	cfg  SFTPConfig
	conn *ssh.Client
	cl   *sftp.Client
	stop func() bool
}

// DialSFTP connects, checks the pinned host key, authenticates and opens
// SFTP.
func DialSFTP(ctx context.Context, cfg SFTPConfig) (Target, error) {
	if cfg.HostKey == "" {
		return nil, sshkeys.ErrNoHostKey
	}
	want, err := sshkeys.ParseHostKey(cfg.HostKey)
	if err != nil {
		return nil, fmt.Errorf("the pinned host key is unreadable: %w", err)
	}
	var auth []ssh.AuthMethod
	switch {
	case cfg.PrivateKey != "":
		signer, err := ssh.ParsePrivateKey([]byte(cfg.PrivateKey))
		if err != nil {
			return nil, fmt.Errorf("the SSH key is unreadable: %w", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	case cfg.Password != "":
		auth = append(auth, ssh.Password(cfg.Password))
	default:
		return nil, errors.New("no password or SSH key is set for this target")
	}
	addr := cfg.Addr()
	d := net.Dialer{Timeout: sshTimeout}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	// Closing the connection when ctx ends unblocks SSH and SFTP calls.
	stop := context.AfterFunc(ctx, func() { _ = nc.Close() })
	_ = nc.SetDeadline(time.Now().Add(sshTimeout))
	sc := &ssh.ClientConfig{
		User:              cfg.User,
		Auth:              auth,
		HostKeyAlgorithms: hostKeyAlgorithms(want),
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			if !bytes.Equal(k.Marshal(), want.Marshal()) {
				return &sshkeys.HostKeyMismatchError{Addr: addr, Want: ssh.FingerprintSHA256(want), Got: ssh.FingerprintSHA256(k)}
			}
			return nil
		},
	}
	c, chans, reqs, err := ssh.NewClientConn(nc, addr, sc)
	if err != nil {
		stop()
		_ = nc.Close()
		return nil, err
	}
	_ = nc.SetDeadline(time.Time{})
	client := ssh.NewClient(c, chans, reqs)
	cl, err := sftp.NewClient(client, sftp.MaxPacket(1<<15))
	if err != nil {
		stop()
		_ = client.Close()
		return nil, fmt.Errorf("start SFTP (does this account allow the sftp subsystem?): %w", err)
	}
	return &sftpTarget{cfg: cfg, conn: client, cl: cl, stop: stop}, nil
}

func hostKeyAlgorithms(k ssh.PublicKey) []string {
	if k.Type() == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	return []string{k.Type()}
}

func (t *sftpTarget) Close() {
	_ = t.cl.Close()
	_ = t.conn.Close()
	t.stop()
}

func (t *sftpTarget) dir() string {
	if t.cfg.Dir == "" {
		return "."
	}
	return t.cfg.Dir
}

func (t *sftpTarget) Test(ctx context.Context) (string, error) {
	dir := t.dir()
	if err := t.cl.MkdirAll(dir); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	name := path.Join(dir, ".easyims-test-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	f, err := t.cl.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return "", fmt.Errorf("%s is not writable: %w", dir, err)
	}
	_, werr := f.Write([]byte("easyims backup target test\n"))
	cerr := f.Close()
	rerr := t.cl.Remove(name)
	if err := errors.Join(werr, cerr, rerr); err != nil {
		return "", fmt.Errorf("write and delete a test file in %s: %w", dir, err)
	}
	objs, err := t.List(ctx)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Connected to %s as %s; %s is writable (%d backup file(s) there)", t.cfg.Addr(), t.cfg.User, dir, len(objs)), nil
}

func (t *sftpTarget) Put(ctx context.Context, name string, r io.Reader, size int64, sum string) (Stored, error) {
	if !backupfmt.ValidName(name) {
		return Stored{}, fmt.Errorf("%q is not a backup file name", name)
	}
	dir := t.dir()
	if err := t.cl.MkdirAll(dir); err != nil {
		return Stored{}, fmt.Errorf("create %s: %w", dir, err)
	}
	final := path.Join(dir, name)
	part := path.Join(dir, "."+name+".part")
	f, err := t.cl.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return Stored{}, fmt.Errorf("create %s: %w", part, err)
	}
	h := sha256.New()
	n, err := io.Copy(f, io.TeeReader(r, h))
	cerr := f.Close()
	if err == nil {
		err = cerr
	}
	if err != nil {
		_ = t.cl.Remove(part)
		return Stored{}, fmt.Errorf("upload %s: %w", name, err)
	}
	sent := hex.EncodeToString(h.Sum(nil))
	if n != size || (sum != "" && sent != sum) {
		_ = t.cl.Remove(part)
		return Stored{}, fmt.Errorf("the backup read from this host changed while it was sent (%d bytes, expected %d)", n, size)
	}
	if err := t.cl.PosixRename(part, final); err != nil {
		// Servers without the posix-rename extension can't replace a file.
		_ = t.cl.Remove(final)
		if err2 := t.cl.Rename(part, final); err2 != nil {
			_ = t.cl.Remove(part)
			return Stored{}, fmt.Errorf("rename to %s: %w", final, err2)
		}
	}
	// Verify what is on the server: its size, then its content.
	fi, err := t.cl.Stat(final)
	if err != nil {
		return Stored{}, fmt.Errorf("stat %s: %w", final, err)
	}
	got := Stored{Size: fi.Size(), Method: "size, and SHA-256 of the file read back from the server"}
	if got.Size != size {
		_ = t.cl.Remove(final)
		return Stored{}, verifyStored(name, size, sum, got)
	}
	rf, err := t.cl.Open(final)
	if err != nil {
		return Stored{}, fmt.Errorf("read back %s: %w", final, err)
	}
	defer rf.Close()
	h2 := sha256.New()
	if _, err := io.Copy(h2, rf); err != nil {
		return Stored{}, fmt.Errorf("read back %s: %w", final, err)
	}
	got.SHA256 = hex.EncodeToString(h2.Sum(nil))
	if err := verifyStored(name, size, sent, got); err != nil {
		_ = t.cl.Remove(final)
		return Stored{}, err
	}
	return got, nil
}

func (t *sftpTarget) List(_ context.Context) ([]Object, error) {
	fis, err := t.cl.ReadDir(t.dir())
	if errors.Is(err, os.ErrNotExist) {
		return []Object{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", t.dir(), err)
	}
	out := []Object{}
	for _, fi := range fis {
		if fi.IsDir() || !backupfmt.ValidName(fi.Name()) {
			continue
		}
		out = append(out, Object{Name: fi.Name(), Size: fi.Size(), ModTime: fi.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

func (t *sftpTarget) Open(_ context.Context, name string) (io.ReadCloser, int64, error) {
	if !backupfmt.ValidName(name) {
		return nil, 0, fmt.Errorf("%q is not a backup file name", name)
	}
	f, err := t.cl.Open(path.Join(t.dir(), name))
	if err != nil {
		return nil, 0, fmt.Errorf("open %s: %w", name, err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, fi.Size(), nil
}

func (t *sftpTarget) Delete(_ context.Context, name string) error {
	if !backupfmt.ValidName(name) {
		return fmt.Errorf("%q is not a backup file name", name)
	}
	if err := t.cl.Remove(path.Join(t.dir(), name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
