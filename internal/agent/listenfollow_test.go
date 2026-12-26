package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/listenfollow"
)

func listenRig(t *testing.T) (conf string) {
	t.Helper()
	dir := t.TempDir()
	conf = filepath.Join(dir, "easyims.yaml")
	if err := os.WriteFile(conf, []byte("http:\n  listen: 192.0.2.10:8443\n  tls_cert: /x\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	oldC, oldS := listenConfPath, listenStateDir
	listenConfPath, listenStateDir = conf, filepath.Join(dir, "state")
	t.Cleanup(func() { listenConfPath, listenStateDir = oldC, oldS })
	return conf
}

// The management address change moves http.listen and the listener state in
// one transaction; the confirm keeps the new address alone, a revert (the
// timer, an administrator or the boot guard) puts the old configuration and
// state back.
func TestListenFollowCommitAndRevert(t *testing.T) {
	conf := listenRig(t)
	lf := &agentapi.ListenFollow{From: "192.0.2.10:8443", To: "192.0.2.20:8443"}
	if err := checkListenFollow(lf); err != nil {
		t.Fatal(err)
	}
	snapConf, _ := os.ReadFile(conf)
	if err := followListen("tx1", lf); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(conf)
	if !strings.Contains(string(got), "listen: 192.0.2.20:8443") || !strings.Contains(string(got), "tls_cert: /x") {
		t.Fatalf("conf after apply:\n%s", got)
	}
	if fi, _ := os.Stat(conf); fi.Mode().Perm() != 0o640 {
		t.Errorf("the configuration's mode changed to %v", fi.Mode().Perm())
	}
	st, ok := listenfollow.Read(listenStateDir)
	if !ok || len(st.Addresses) != 2 || st.Addresses[0] != lf.From || st.Addresses[1] != lf.To {
		t.Fatalf("window state: %+v", st)
	}

	// Revert on timeout.
	snap := txSnapshot{Listen: lf, ListenConf: string(snapConf)}
	if err := restoreListen("tx1", snap); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(conf)
	if string(got) != string(snapConf) {
		t.Fatalf("revert left the conf as\n%s", got)
	}
	if st, _ := listenfollow.Read(listenStateDir); len(st.Addresses) != 1 || st.Addresses[0] != lf.From {
		t.Fatalf("revert state: %+v", st)
	}

	// The confirm instead.
	if err := followListen("tx2", lf); err != nil {
		t.Fatal(err)
	}
	if err := commitListen("tx2", lf); err != nil {
		t.Fatal(err)
	}
	if st, _ := listenfollow.Read(listenStateDir); len(st.Addresses) != 1 || st.Addresses[0] != lf.To {
		t.Fatalf("commit state: %+v", st)
	}
}

func TestListenFollowRefusals(t *testing.T) {
	listenRig(t)
	for _, lf := range []*agentapi.ListenFollow{
		{From: "192.0.2.10:8443", To: "0.0.0.0:8443"},
		{From: "192.0.2.10:8443", To: "example.com:8443"},
		{From: "192.0.2.99:8443", To: "192.0.2.20:8443"}, // not what the API is configured for
		{From: "192.0.2.10", To: "192.0.2.20:8443"},
	} {
		if err := checkListenFollow(lf); err == nil {
			t.Errorf("%+v was accepted", lf)
		}
	}
}
