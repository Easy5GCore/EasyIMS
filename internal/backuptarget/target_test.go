package backuptarget

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/paulmataruso/easyims/internal/backupfmt"
	"github.com/paulmataruso/easyims/internal/sshkeys"
)

func name(host, kind string, t time.Time) string { return backupfmt.FileName(kind, host, t) }

func TestPlanPrune(t *testing.T) {
	base := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	var objs []Object
	for i := 0; i < 6; i++ {
		objs = append(objs, Object{Name: name("ims1", backupfmt.KindFull, base.AddDate(0, 0, i))})
	}
	objs = append(objs,
		Object{Name: name("ims1", backupfmt.KindSubscribers, base)},                                                                                  // other kind
		Object{Name: name("ims2", backupfmt.KindFull, base.AddDate(0, 0, -30))},                                                                      // other host
		Object{Name: name("ims1.example.com", backupfmt.KindFull, base.AddDate(0, 0, -9))},                                                           // other host sharing a prefix
		Object{Name: strings.Replace(name("ims1", backupfmt.KindFull, base.AddDate(0, 0, -5)), ".easyims-backup", "-pre-restore.easyims-backup", 1)}, // safety copy
		Object{Name: "notes.txt"},
	)
	got := PlanPrune(objs, "ims1", backupfmt.KindFull, 4)
	want := []string{name("ims1", backupfmt.KindFull, base.AddDate(0, 0, 1)), name("ims1", backupfmt.KindFull, base)}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	if PlanPrune(objs, "ims1", backupfmt.KindFull, 0) != nil || len(PlanPrune(objs, "ims1", backupfmt.KindFull, 6)) != 0 {
		t.Fatal("keep 0 or enough must delete nothing")
	}
	if got := PlanPrune(objs, "ims1.example.com", backupfmt.KindFull, 1); len(got) != 0 {
		t.Fatalf("one file per host: %v", got)
	}
}

func TestParseEndpoint(t *testing.T) {
	for in, want := range map[string]struct {
		host   string
		secure bool
	}{
		"s3.example.com":         {"s3.example.com", true},
		"https://s3.example.com": {"s3.example.com", true},
		"http://minio.lan:9000/": {"minio.lan:9000", false},
		"minio.lan:9000":         {"minio.lan:9000", true},
	} {
		h, s, err := ParseEndpoint(in)
		if err != nil || h != want.host || s != want.secure {
			t.Errorf("%q: %q %v %v", in, h, s, err)
		}
	}
	for _, bad := range []string{"", "ftp://x", "https://x/bucket", "http://"} {
		if _, _, err := ParseEndpoint(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if NormalizePrefix(" /a/b// ") != "a/b/" || NormalizePrefix("/") != "" {
		t.Fatal("prefix")
	}
	if _, err := DialS3(S3Config{Endpoint: "x.example.com", Bucket: "b"}); err == nil {
		t.Fatal("missing keys accepted")
	}
}

type sftpServer struct {
	addr    string
	hostKey ssh.PublicKey
	root    string
}

// startSFTP serves SFTP rooted at a temp directory to user "backup" with
// the password given.
func startSFTP(t *testing.T, password string) *sftpServer {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	host, _ := ssh.NewSignerFromKey(priv)
	srv := &sftpServer{hostKey: host.PublicKey(), root: t.TempDir()}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if c.User() == "backup" && string(p) == password {
			return &ssh.Permissions{}, nil
		}
		return nil, errors.New("denied")
	}}
	cfg.AddHostKey(host)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	srv.addr = ln.Addr().String()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sc, chans, reqs, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					conn.Close()
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, creqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						for req := range creqs {
							ok := req.Type == "subsystem" && len(req.Payload) > 4 && string(req.Payload[4:4+binary.BigEndian.Uint32(req.Payload)]) == "sftp"
							_ = req.Reply(ok, nil)
							if ok {
								fs, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(srv.root))
								if err == nil {
									_ = fs.Serve()
									fs.Close()
								}
								ch.Close()
								return
							}
						}
					}()
				}
			}()
		}
	}()
	return srv
}

func (s *sftpServer) cfg(password string) SFTPConfig {
	host, port, _ := net.SplitHostPort(s.addr)
	p, _ := strconv.Atoi(port)
	return SFTPConfig{Host: host, Port: p, User: "backup", Dir: "backups", Password: password, HostKey: sshkeys.MarshalHostKey(s.hostKey)}
}

func TestSFTPTarget(t *testing.T) {
	srv := startSFTP(t, "s3cret-pass")
	ctx := context.Background()
	data := bytes.Repeat([]byte("easyims backup "), 40000)
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	host := "ims1"
	base := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)

	// Wrong password, no pinned key, wrong pinned key.
	if _, err := DialSFTP(ctx, srv.cfg("nope")); err == nil {
		t.Fatal("wrong password accepted")
	}
	c := srv.cfg("s3cret-pass")
	c.HostKey = ""
	if _, err := DialSFTP(ctx, c); !errors.Is(err, sshkeys.ErrNoHostKey) {
		t.Fatalf("no host key: %v", err)
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	op, _ := ssh.NewPublicKey(other)
	c.HostKey = sshkeys.MarshalHostKey(op)
	var mm *sshkeys.HostKeyMismatchError
	if _, err := DialSFTP(ctx, c); !errors.As(err, &mm) {
		t.Fatalf("pinned key mismatch: %v", err)
	}

	tg, err := DialSFTP(ctx, srv.cfg("s3cret-pass"))
	if err != nil {
		t.Fatal(err)
	}
	defer tg.Close()
	if msg, err := tg.Test(ctx); err != nil || !strings.Contains(msg, "writable") {
		t.Fatalf("test: %q %v", msg, err)
	}
	var names []string
	for i := 0; i < 5; i++ {
		n := name(host, backupfmt.KindFull, base.AddDate(0, 0, i))
		names = append(names, n)
		st, err := tg.Put(ctx, n, bytes.NewReader(data), int64(len(data)), hexSum)
		if err != nil || st.SHA256 != hexSum || st.Size != int64(len(data)) {
			t.Fatalf("put: %+v %v", st, err)
		}
	}
	got, _ := os.ReadFile(filepath.Join(srv.root, "backups", names[0]))
	if !bytes.Equal(got, data) {
		t.Fatal("stored content differs")
	}
	// A stored file reads back byte for byte, streamed.
	rc, rsize, err := tg.Open(ctx, names[0])
	if err != nil || rsize != int64(len(data)) {
		t.Fatalf("open: %d %v", rsize, err)
	}
	back, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(back, data) {
		t.Fatal("open returned different content")
	}
	if _, _, err := tg.Open(ctx, "passwd"); err == nil {
		t.Fatal("opened a non-backup name")
	}
	// A source that doesn't match the announced size or SHA-256 is refused, leaving nothing.
	bad := name(host, backupfmt.KindFull, base.AddDate(0, 0, 9))
	if _, err := tg.Put(ctx, bad, bytes.NewReader(data[:100]), int64(len(data)), hexSum); err == nil {
		t.Fatal("truncated source accepted")
	}
	ents, _ := os.ReadDir(filepath.Join(srv.root, "backups"))
	if len(ents) != 5 {
		t.Fatalf("leftovers: %v", ents)
	}
	// Retention keeps the newest 3 of this host.
	removed, err := Prune(ctx, tg, host, backupfmt.KindFull, 3)
	if err != nil || !slices.Equal(removed, []string{names[1], names[0]}) {
		t.Fatalf("prune: %v %v", removed, err)
	}
	list, _ := tg.List(ctx)
	if len(list) != 3 || list[0].Name != names[4] {
		t.Fatalf("list: %v", list)
	}
}
