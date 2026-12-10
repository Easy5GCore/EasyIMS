package logs

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/configengine"
)

// TestShipLiveSSH ships to a real OpenSSH server. It runs only when
// EASYIMS_SFTP_TEST_ADDR (host:port), EASYIMS_SFTP_TEST_USER,
// EASYIMS_SFTP_TEST_KEY (a private key file whose public key is in the
// account's authorized_keys, ideally with "restrict") and
// EASYIMS_SFTP_TEST_DIR (a scratch directory, removed afterwards) are set.
func TestShipLiveSSH(t *testing.T) {
	addr, user := os.Getenv("EASYIMS_SFTP_TEST_ADDR"), os.Getenv("EASYIMS_SFTP_TEST_USER")
	keyFile, dir := os.Getenv("EASYIMS_SFTP_TEST_KEY"), os.Getenv("EASYIMS_SFTP_TEST_DIR")
	if addr == "" || user == "" || keyFile == "" || dir == "" {
		t.Skip("set EASYIMS_SFTP_TEST_{ADDR,USER,KEY,DIR} to test against a real SSH server")
	}
	pemKey, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(pemKey)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	hostKey, err := FetchHostKey(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("host key %s %s", hostKey.Type(), ssh.FingerprintSHA256(hostKey))
	pinned, err := ParseHostKey(MarshalHostKey(hostKey))
	if err != nil {
		t.Fatal(err)
	}
	target := Target{Addr: addr, User: user, Signer: signer, HostKey: pinned}

	// A wrong pinned key must stop the connection.
	wrong := target
	wrong.HostKey = newSigner(t).PublicKey()
	var mm *HostKeyMismatchError
	if _, err := DialSFTP(ctx, wrong); !errors.As(err, &mm) {
		t.Fatalf("wrong host key: %v", err)
	}

	sess, err := DialSFTP(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = sess.sftp.RemoveAll(dir)
		sess.Close()
	}()
	if err := sess.Probe(dir); err != nil {
		t.Fatal(err)
	}

	src := &memJournal{hidden: map[string]bool{}}
	for _, m := range []string{"one", "two", "three"} {
		src.add("kamailio-scscf.service", 6, m)
	}
	var saved []Progress
	job := ShipJob{
		Dest: Destination{ID: 1, Name: "live", RemoteDir: dir, Format: FormatJSONL, Gzip: true,
			startAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		Query:   agentapi.LogQuery{Units: []string{"kamailio-scscf.service"}, MaxPriority: 7},
		Host:    "livetest",
		Connect: func(ctx context.Context) (*SFTPSession, error) { return DialSFTP(ctx, target) },
		Save:    func(_ context.Context, p Progress) error { saved = append(saved, p); return nil },
	}
	res, err := Ship(ctx, src, NewCatalog(configengine.DefaultComponents()), job)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 1 || res.Lines != 3 || len(saved) != 1 {
		t.Fatalf("result %+v saved %+v", res, saved)
	}
	ents, err := sess.sftp.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != res.LastFile {
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Fatalf("remote files %v, want only %s", names, res.LastFile)
	}
	f, err := sess.sftp.Open(path.Join(dir, res.LastFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	raw, _ := io.ReadAll(f)
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := io.ReadAll(zr)
	if strings.Count(string(plain), "\n") != 3 || !strings.Contains(string(plain), `"message":"three"`) {
		t.Errorf("remote content %s", plain)
	}
	t.Logf("shipped %s (%d bytes)", res.LastFile, len(raw))
}
