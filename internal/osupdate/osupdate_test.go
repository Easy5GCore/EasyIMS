package osupdate

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const batchSample = `NEEDRESTART-VER: 3.11
NEEDRESTART-KCUR: 7.0.0-44-generic
NEEDRESTART-KEXP: 7.0.0-48-generic
NEEDRESTART-KSTA: 3
NEEDRESTART-UCSTA: 2
NEEDRESTART-SVC: kamailio-pcscf.service
NEEDRESTART-SVC: mariadb.service
NEEDRESTART-SVC: dbus.service
NEEDRESTART-SESS: paul @ session #4
NEEDRESTART-CONT: lxc web1
some noise line
`

func TestParseBatch(t *testing.T) {
	r := ParseBatch(batchSample)
	if want := []string{"dbus.service", "kamailio-pcscf.service", "mariadb.service"}; !reflect.DeepEqual(r.Services, want) {
		t.Fatalf("services %v, want %v", r.Services, want)
	}
	if r.KernelState != KernelVersionPending || r.KernelRunning != "7.0.0-44-generic" || r.KernelExpected != "7.0.0-48-generic" {
		t.Fatalf("kernel %+v", r)
	}
	if !r.MicrocodePending || len(r.Sessions) != 1 || len(r.Containers) != 1 || !r.Pending() {
		t.Fatalf("report %+v", r)
	}
}

func TestParseBatchClean(t *testing.T) {
	r := ParseBatch("NEEDRESTART-VER: 3.11\nNEEDRESTART-KCUR: 7.0.0-48-generic\nNEEDRESTART-KEXP: 7.0.0-48-generic\nNEEDRESTART-KSTA: 1\nNEEDRESTART-UCSTA: 1\n")
	if r.Pending() || r.KernelState != KernelCurrent || len(r.Services) != 0 {
		t.Fatalf("clean host reported pending: %+v", r)
	}
	if r := ParseBatch(""); r.KernelState != KernelUnknown || r.Pending() {
		t.Fatalf("empty output: %+v", r)
	}
}

func TestRebootRequired(t *testing.T) {
	var r Report
	r.ApplyRebootRequired(true, "dbus\ndbus\nlibc6\n\nlinux-image-7.0.0-48-generic\n")
	if !r.RebootRequired || !r.Pending() || !reflect.DeepEqual(r.RebootPackages, []string{"dbus", "libc6", "linux-image-7.0.0-48-generic"}) {
		t.Fatalf("%+v", r)
	}
	r.ApplyRebootRequired(false, "stale")
	if r.RebootRequired || len(r.RebootPackages) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestPolicyRendering(t *testing.T) {
	n := RenderNeedrestartConf(ManagedUnitPatterns)
	if !strings.Contains(n, "$nrconf{restart} = 'l';") {
		t.Fatal("not list-only")
	}
	for _, u := range []string{"kamailio", "rtpengine", "asterisk", "pyhss", "mariadb", "easyims", "named"} {
		if !strings.Contains(n, "qr(^"+u+") => 0,") {
			t.Errorf("override for %s missing", u)
		}
	}
	if !strings.Contains(RenderUnattendedConf(), `Unattended-Upgrade::Automatic-Reboot "false";`) {
		t.Fatal("reboot not disabled")
	}
	var r Report
	r.CheckPolicy(n, RenderUnattendedConf())
	if !r.PolicyOK {
		t.Fatalf("%v", r.PolicyProblems)
	}
	r.CheckPolicy("", "changed")
	if r.PolicyOK || len(r.PolicyProblems) != 2 || !strings.Contains(r.PolicyProblems[0], "missing") || !strings.Contains(r.PolicyProblems[1], "changed") {
		t.Fatalf("%v", r.PolicyProblems)
	}
}

var update = flag.Bool("update", false, "rewrite the packaging policy files")

// The installer ships static copies of the rendered files; they must not drift.
func TestPackagingFilesMatch(t *testing.T) {
	files := map[string]string{
		filepath.Join("..", "..", "packaging", "etc", "needrestart-easyims.conf"): RenderNeedrestartConf(ManagedUnitPatterns),
		filepath.Join("..", "..", "packaging", "etc", "apt-easyims-os-updates"):   RenderUnattendedConf(),
	}
	for p, want := range files {
		if *update {
			if err := os.WriteFile(p, []byte(want), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(p)
		if err != nil || string(got) != want {
			t.Errorf("%s differs from the rendered policy (run: go test ./internal/osupdate -update)", p)
		}
	}
}

func TestOrderRestart(t *testing.T) {
	in := []string{"asterisk.service", "kamailio-pcscf.service", "rtpengine-daemon.service", "kamailio-scscf.service", "mariadb.service",
		"pyhss-hss.service", "named.service", "zzz.service", "kamailio-icscf.service", "redis-server.service", "mariadb.service", "vectorcore-smsc.service"}
	want := []string{"mariadb.service", "redis-server.service", "named.service", "pyhss-hss.service", "kamailio-icscf.service", "kamailio-scscf.service",
		"kamailio-pcscf.service", "rtpengine-daemon.service", "asterisk.service", "vectorcore-smsc.service", "zzz.service"}
	got := OrderRestart(in)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	if len(in) != 12 || in[0] != "asterisk.service" {
		t.Fatal("input was changed")
	}
}

func TestNeverBatch(t *testing.T) {
	for _, u := range []string{"easyims-api.service", "frr.service", "systemd-networkd.service", "nftables.service"} {
		if NeverBatch(u) == "" {
			t.Errorf("%s may be batch-restarted", u)
		}
	}
	if NeverBatch("mariadb.service") != "" {
		t.Error("mariadb is excluded")
	}
}
