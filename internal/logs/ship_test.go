package logs

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/configengine"
)

/* ---------- an in-process SSH server with the SFTP subsystem ---------- */

type sftpServer struct {
	addr    string
	hostKey ssh.PublicKey
	root    string
	mu      sync.Mutex
	authKey ssh.PublicKey
}

func newSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// startSFTPServer serves SFTP rooted at a temp directory to user "shipper"
// holding authKey.
func startSFTPServer(t *testing.T, authKey ssh.PublicKey) *sftpServer {
	t.Helper()
	host := newSigner(t)
	srv := &sftpServer{hostKey: host.PublicKey(), root: t.TempDir(), authKey: authKey}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			srv.mu.Lock()
			defer srv.mu.Unlock()
			if c.User() == "shipper" && bytes.Equal(k.Marshal(), srv.authKey.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("denied")
		},
	}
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
			go srv.handle(conn, cfg)
		}
	}()
	return srv
}

func (s *sftpServer) handle(conn net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		conn.Close()
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "no")
			continue
		}
		ch, creqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range creqs {
				ok := req.Type == "subsystem" && len(req.Payload) > 4 &&
					string(req.Payload[4:4+binary.BigEndian.Uint32(req.Payload)]) == "sftp"
				_ = req.Reply(ok, nil)
				if ok {
					fs, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(s.root))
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
}

func (s *sftpServer) files(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	ents, _ := os.ReadDir(filepath.Join(s.root, dir))
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(s.root, dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = b
	}
	return out
}

/* ---------- a journal for the tests ---------- */

// memJournal implements Source over a slice, with the agent's semantics
// for the parts shipping uses (After/Since, Limit, CountOnly, trailer).
type memJournal struct {
	mu      sync.Mutex
	entries []agentapi.LogEntry
	hidden  map[string]bool // examined but filtered out (foreign kernel messages)
	reads   int
}

func (j *memJournal) add(unit string, prio int, msg string) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := len(j.entries)
	c := fmt.Sprintf("s=1;i=%x", n+1)
	j.entries = append(j.entries, agentapi.LogEntry{
		TS: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Second), Cursor: c,
		Unit: unit, Priority: prio, Facility: 3, Ident: "test", Message: msg,
	})
	return c
}

func (j *memJournal) Logs(ctx context.Context, q agentapi.LogQuery, fn func(agentapi.LogEntry) error) (*agentapi.LogEnd, error) {
	j.mu.Lock()
	all := slices.Clone(j.entries)
	j.reads++
	j.mu.Unlock()
	start := 0
	if q.After != "" {
		start = slices.IndexFunc(all, func(e agentapi.LogEntry) bool { return e.Cursor == q.After }) + 1
	}
	end := &agentapi.LogEnd{Done: true}
	for _, e := range all[start:] {
		if q.After == "" && e.TS.Before(q.Since) {
			continue
		}
		if !slices.Contains(q.Units, e.Unit) || e.Priority > q.MaxPriority {
			continue
		}
		end.Scanned++
		end.Cursor = e.Cursor
		if j.hidden[e.Cursor] {
			continue
		}
		end.Matched++
		if !q.CountOnly {
			if err := fn(e); err != nil {
				return nil, err
			}
		}
		if end.Matched >= q.Limit {
			end.Done = false
			break
		}
	}
	return end, nil
}

/* ---------- tests ---------- */

type shipFixture struct {
	srv     *sftpServer
	src     *memJournal
	catalog *Catalog
	dest    Destination
	target  Target
	saved   []Progress
	failNth int // fail the n-th Save (1-based), 0 = never
	saves   int
}

func newShipFixture(t *testing.T) *shipFixture {
	t.Helper()
	client := newSigner(t)
	srv := startSFTPServer(t, client.PublicKey())
	f := &shipFixture{
		srv: srv, src: &memJournal{hidden: map[string]bool{}},
		catalog: NewCatalog(configengine.DefaultComponents()),
		dest: Destination{ID: 1, Name: "test", RemoteDir: "incoming/ims", Format: FormatJSONL, Gzip: true,
			startAt: time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC)},
		target: Target{Addr: srv.addr, User: "shipper", Signer: client, HostKey: srv.hostKey},
	}
	return f
}

func (f *shipFixture) ship(t *testing.T) (RunResult, error) {
	t.Helper()
	job := ShipJob{
		Dest:  f.dest,
		Query: agentapi.LogQuery{Units: []string{"kamailio-pcscf.service", "pyhss-hss.service"}, MaxPriority: 6},
		Host:  "ims01",
		Connect: func(ctx context.Context) (*SFTPSession, error) {
			return DialSFTP(ctx, f.target)
		},
		Save: func(_ context.Context, p Progress) error {
			f.saves++
			if f.saves == f.failNth {
				return errors.New("database went away")
			}
			f.saved = append(f.saved, p)
			f.dest.cursor = p.Cursor
			return nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return Ship(ctx, f.src, f.catalog, job)
}

// shippedMessages returns every message in the remote directory, in file order.
func (f *shipFixture) shippedMessages(t *testing.T) []string {
	t.Helper()
	files := f.srv.files(t, f.dest.RemoteDir)
	names := make([]string, 0, len(files))
	for n := range files {
		if strings.HasPrefix(n, ".") {
			t.Errorf("temporary file left behind: %s", n)
		}
		names = append(names, n)
	}
	slices.Sort(names)
	var out []string
	for _, n := range names {
		zr, err := gzip.NewReader(bytes.NewReader(files[n]))
		if err != nil {
			t.Fatal(err)
		}
		plain, _ := io.ReadAll(zr)
		for _, row := range strings.Split(strings.TrimSpace(string(plain)), "\n") {
			var rec jsonLine
			if err := json.Unmarshal([]byte(row), &rec); err != nil {
				t.Fatal(err)
			}
			out = append(out, rec.Message)
		}
	}
	return out
}

func TestShipBatchesAndCursor(t *testing.T) {
	f := newShipFixture(t)
	for i := range 5 {
		f.src.add("kamailio-pcscf.service", 6, fmt.Sprintf("line %d", i))
	}
	f.src.add("kamailio-pcscf.service", 7, "debug, below the destination's priority")
	f.src.add("sshd.service", 6, "not an EasyIMS unit")

	res, err := f.ship(t)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 1 || res.Lines != 5 || res.Backlog != 0 {
		t.Fatalf("result %+v", res)
	}
	if got := f.shippedMessages(t); !slices.Equal(got, []string{"line 0", "line 1", "line 2", "line 3", "line 4"}) {
		t.Fatalf("shipped %v", got)
	}
	if len(f.saved) != 1 || f.saved[0].Cursor != "s=1;i=5" || f.saved[0].Lines != 5 || f.saved[0].File != res.LastFile {
		t.Errorf("progress %+v", f.saved)
	}

	// Nothing new: no connection, no file.
	res, err = f.ship(t)
	if err != nil || res.Files != 0 {
		t.Fatalf("idle run: %+v %v", res, err)
	}

	// New entries go into a new file; a filtered-out entry only moves the cursor.
	f.src.add("pyhss-hss.service", 3, "line 5")
	hidden := f.src.add("pyhss-hss.service", 3, "examined but filtered")
	f.src.hidden[hidden] = true
	res, err = f.ship(t)
	if err != nil || res.Files != 1 || res.Lines != 1 {
		t.Fatalf("second run: %+v %v", res, err)
	}
	if f.dest.cursor != hidden {
		t.Errorf("cursor %q, want %q (past the filtered entry)", f.dest.cursor, hidden)
	}
	if got := f.shippedMessages(t); len(got) != 6 || got[5] != "line 5" {
		t.Errorf("shipped %v", got)
	}
}

func TestShipSplitsBatches(t *testing.T) {
	f := newShipFixture(t)
	for i := range batchMaxLines + 10 {
		f.src.add("kamailio-pcscf.service", 6, fmt.Sprintf("line %d", i))
	}
	res, err := f.ship(t)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 2 || res.Lines != batchMaxLines+10 || len(f.saved) != 2 {
		t.Fatalf("result %+v, %d saves", res, len(f.saved))
	}
	if got := f.shippedMessages(t); len(got) != batchMaxLines+10 || got[0] != "line 0" || got[len(got)-1] != fmt.Sprintf("line %d", batchMaxLines+9) {
		t.Errorf("shipped %d lines", len(got))
	}
}

// A crash between the rename and the cursor update must not lose or
// duplicate anything: the batch is re-read from the same first entry and
// replaces the file of the same name.
func TestShipCrashBeforeCursorSaveNoDuplicates(t *testing.T) {
	f := newShipFixture(t)
	for i := range 3 {
		f.src.add("kamailio-pcscf.service", 6, fmt.Sprintf("line %d", i))
	}
	f.failNth = 1
	if _, err := f.ship(t); err == nil || !strings.Contains(err.Error(), "database went away") {
		t.Fatalf("expected the save to fail, got %v", err)
	}
	if f.dest.cursor != "" {
		t.Fatalf("cursor moved despite the failure: %q", f.dest.cursor)
	}
	firstFiles := f.srv.files(t, f.dest.RemoteDir)
	if len(firstFiles) != 1 {
		t.Fatalf("files after the crash: %d", len(firstFiles))
	}
	// More entries arrive before the restart.
	f.src.add("kamailio-pcscf.service", 6, "line 3")
	res, err := f.ship(t)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 1 || res.Lines != 4 {
		t.Fatalf("retry %+v", res)
	}
	files := f.srv.files(t, f.dest.RemoteDir)
	if len(files) != 1 {
		t.Fatalf("%d files after the retry, want the first one replaced", len(files))
	}
	for name := range firstFiles {
		if _, ok := files[name]; !ok {
			t.Errorf("retry used a different file name than %s", name)
		}
	}
	if got := f.shippedMessages(t); !slices.Equal(got, []string{"line 0", "line 1", "line 2", "line 3"}) {
		t.Errorf("shipped %v", got)
	}
}

func TestShipUploadFailureKeepsCursor(t *testing.T) {
	f := newShipFixture(t)
	f.src.add("kamailio-pcscf.service", 6, "line 0")
	// A file where the directory should be: the upload fails.
	if err := os.MkdirAll(filepath.Join(f.srv.root, "incoming"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.srv.root, "incoming", "ims"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.src.add("kamailio-pcscf.service", 6, "line 1")
	res, err := f.ship(t)
	if err == nil {
		t.Fatal("upload into a file succeeded")
	}
	if f.dest.cursor != "" || len(f.saved) != 0 {
		t.Errorf("cursor moved after a failed upload: %+v", f.saved)
	}
	// The backlog is still counted: during an outage it's what matters.
	if !res.BacklogKnown || res.Backlog != 2 {
		t.Errorf("backlog after a failed run: %+v", res)
	}
}

func TestShipHostKeyMismatch(t *testing.T) {
	f := newShipFixture(t)
	f.src.add("kamailio-pcscf.service", 6, "line 0")
	f.target.HostKey = newSigner(t).PublicKey() // not the server's key
	_, err := f.ship(t)
	var mm *HostKeyMismatchError
	if !errors.As(err, &mm) {
		t.Fatalf("got %v, want a host key mismatch", err)
	}
	if mm.Got != ssh.FingerprintSHA256(f.srv.hostKey) || !strings.Contains(err.Error(), "HOST KEY MISMATCH") {
		t.Errorf("mismatch error %v", err)
	}
	if len(f.srv.files(t, f.dest.RemoteDir)) != 0 || len(f.saved) != 0 {
		t.Error("data was sent to a server with the wrong host key")
	}
}

func TestShipNoHostKey(t *testing.T) {
	f := newShipFixture(t)
	f.src.add("kamailio-pcscf.service", 6, "line 0")
	f.target.HostKey = nil
	if _, err := f.ship(t); !errors.Is(err, ErrNoHostKey) {
		t.Fatalf("got %v", err)
	}
}

func TestFetchHostKeyAndProbe(t *testing.T) {
	f := newShipFixture(t)
	ctx := context.Background()
	k, err := FetchHostKey(ctx, f.srv.addr)
	if err != nil {
		t.Fatal(err)
	}
	if ssh.FingerprintSHA256(k) != ssh.FingerprintSHA256(f.srv.hostKey) {
		t.Fatalf("fetched %s", ssh.FingerprintSHA256(k))
	}
	parsed, err := ParseHostKey(MarshalHostKey(k))
	if err != nil || !bytes.Equal(parsed.Marshal(), k.Marshal()) {
		t.Fatalf("host key round trip: %v", err)
	}
	sess, err := DialSFTP(ctx, f.target)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.Probe("probe/dir"); err != nil {
		t.Fatal(err)
	}
	if left := f.srv.files(t, "probe/dir"); len(left) != 0 {
		t.Errorf("probe left files: %v", left)
	}
}

func TestShipRejectedKey(t *testing.T) {
	f := newShipFixture(t)
	f.target.Signer = newSigner(t) // not in "authorized_keys"
	_, err := DialSFTP(context.Background(), f.target)
	if err == nil || !strings.Contains(explain(err).Error(), "authorized_keys") {
		t.Fatalf("got %v", err)
	}
}

func TestGenerateKey(t *testing.T) {
	kp, err := GenerateKey("easyims-logship-test@ims01")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey([]byte(kp.PrivatePEM))
	if err != nil {
		t.Fatal(err)
	}
	if MarshalHostKey(signer.PublicKey()) != kp.Public || !strings.HasPrefix(kp.Public, "ssh-ed25519 ") {
		t.Errorf("public key %q", kp.Public)
	}
	if kp.Fingerprint != ssh.FingerprintSHA256(signer.PublicKey()) {
		t.Errorf("fingerprint %q", kp.Fingerprint)
	}
	line := AuthorizedKeysLine(kp.Public, "c")
	if !strings.HasPrefix(line, "restrict ssh-ed25519 ") || strings.Contains(line, "PRIVATE") {
		t.Errorf("authorized_keys line %q", line)
	}
	if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line)); err != nil {
		t.Errorf("authorized_keys line doesn't parse: %v", err)
	}
}

func TestDestinationInputValidate(t *testing.T) {
	c := NewCatalog(configengine.DefaultComponents())
	ok := DestinationInput{Name: "Central syslog", Host: "logs.example.net", Port: 22, User: "easyims", RemoteDir: "/srv/logs/ims01/",
		Functions: []string{"pcscf", "hss", "pcscf"}, MaxPriority: 6, IntervalSeconds: 60, Format: FormatJSONL}
	if err := ok.Validate(c); err != nil {
		t.Fatal(err)
	}
	if ok.RemoteDir != "/srv/logs/ims01" || !slices.Equal(ok.Functions, []string{"pcscf", "hss"}) {
		t.Errorf("normalized %+v", ok)
	}
	for _, mut := range []func(*DestinationInput){
		func(d *DestinationInput) { d.Host = "bad host" },
		func(d *DestinationInput) { d.Host = "-oProxyCommand=x" },
		func(d *DestinationInput) { d.User = "-oFoo" },
		func(d *DestinationInput) { d.RemoteDir = "/srv/../etc" },
		func(d *DestinationInput) { d.IntervalSeconds = 59 },
		func(d *DestinationInput) { d.Functions = []string{"nope"} },
		func(d *DestinationInput) { d.Format = "xml" },
		func(d *DestinationInput) { d.Port = 0 },
	} {
		in := ok
		mut(&in)
		if err := in.Validate(c); err == nil {
			t.Errorf("accepted %+v", in)
		}
	}
	v6 := ok
	v6.Host = "2001:db8::1"
	if err := v6.Validate(c); err != nil || HostAddr(v6.Host, 22) != "[2001:db8::1]:22" {
		t.Errorf("ipv6 host: %v %s", err, HostAddr(v6.Host, 22))
	}
}
