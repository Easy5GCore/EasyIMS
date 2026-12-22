package hafiles

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/filesync"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
)

func put(t *testing.T, root, p, body string) {
	t.Helper()
	full := filepath.Join(root, p)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
}

// pair is an active node a serving a standby node b.
func pair(t *testing.T) (a, b *Files, aRoot, bRoot string) {
	t.Helper()
	aRoot, bRoot = t.TempDir(), t.TempDir()
	key := []byte("pair key for the tests")
	a = New(hanode.Node{}, key, nil)
	a.Root, a.marker = aRoot, filepath.Join(aRoot, "active")
	put(t, aRoot, "/active", "")
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	b = New(hanode.Node{}, key, nil)
	b.Root, b.marker = bRoot, filepath.Join(bRoot, "active")
	b.Source = filesync.HTTPSource{Base: srv.URL, Token: filesync.Token(key), MaxSize: MaxSize}
	old := StatusFile
	StatusFile = filepath.Join(bRoot, "status.json")
	t.Cleanup(func() { StatusFile = old })
	return a, b, aRoot, bRoot
}

func TestStandbyGetsTheIMSState(t *testing.T) {
	_, b, aRoot, bRoot := pair(t)
	put(t, aRoot, "/var/lib/asterisk-voicemail/spool/voicemail/default/1000/INBOX/msg0000.txt", "callerid=test")
	put(t, aRoot, "/var/lib/easyims/scscf-default-ifc.sha256", "abc\n")
	put(t, aRoot, "/var/lib/private/easyims-mmtel/ut-cert.pem", "PEM")
	put(t, aRoot, "/etc/easyims/easyims.yaml", "per node") // not in the set
	res, err := b.Pass(context.Background())
	if err != nil || len(res.Changed) != 3 {
		t.Fatalf("%+v %v", res, err)
	}
	for _, p := range []string{"/var/lib/asterisk-voicemail/spool/voicemail/default/1000/INBOX/msg0000.txt", "/var/lib/easyims/scscf-default-ifc.sha256", "/var/lib/private/easyims-mmtel/ut-cert.pem"} {
		if _, err := os.Stat(filepath.Join(bRoot, p)); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(bRoot, "/etc/easyims/easyims.yaml")); err == nil {
		t.Error("a per-node file was copied")
	}
	if st, err := os.Stat(filepath.Join(bRoot, "/var/lib/private")); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("/var/lib/private: %v %v", st, err)
	}
	if s, ok := ReadStatus(); !ok || !s.OK || s.Written != 3 {
		t.Errorf("status %+v %v", s, ok)
	}
}

func TestNoPassWhileActiveOrPaused(t *testing.T) {
	_, b, aRoot, bRoot := pair(t)
	put(t, aRoot, "/var/lib/easyims/scscf-default-ifc.sha256", "abc\n")
	b.Pause()
	if res, err := b.Pass(context.Background()); err != nil || len(res.Changed) != 0 {
		t.Fatalf("paused: %+v %v", res, err)
	}
	b.Resume()
	put(t, bRoot, "/active", "")
	if res, err := b.Pass(context.Background()); err != nil || len(res.Changed) != 0 {
		t.Fatalf("active: %+v %v", res, err)
	}
}

func TestAStandbyNeverServes(t *testing.T) {
	a, b, aRoot, _ := pair(t)
	put(t, aRoot, "/var/lib/easyims/scscf-default-ifc.sha256", "abc\n")
	if err := os.Remove(a.marker); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Pass(context.Background()); err == nil {
		t.Fatal("a node that is not active served its files")
	}
}
