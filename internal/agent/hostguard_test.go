package agent

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/ims"
)

type guardFake struct {
	host, inst, keys string
	pkgs             map[string]string
	dir              string
}

func (g *guardFake) guard(t *testing.T) *hostGuard {
	t.Helper()
	g.dir = t.TempDir()
	env := guardEnv{now: time.Now, hostname: func() string { return g.host }, instanceID: func() string { return g.inst },
		sshKeys: func() string { return g.keys }, packages: func() map[string]string { return g.pkgs },
		hostsPath: filepath.Join(g.dir, "hosts"), cloudDir: filepath.Join(g.dir, "cloud")}
	return newHostGuard(slog.New(slog.NewTextHandler(io.Discard, nil)), env, filepath.Join(g.dir, "state", "hostguard.json"))
}

const hostsWithBlock = "127.0.0.1 localhost\n\n" + ims.HostsBegin + "\n10.0.0.5 pcscf.ims.example\n" + ims.HostsEnd + "\n"

func TestHostGuardRestoresTheHostsBlockAndReports(t *testing.T) {
	f := &guardFake{host: "ims1", inst: "i-1", keys: "k1", pkgs: map[string]string{"kamailio": "6.0.5-1"}}
	g := f.guard(t)
	hosts := filepath.Join(f.dir, "hosts")
	if err := os.WriteFile(hosts, []byte(hostsWithBlock), 0o644); err != nil {
		t.Fatal(err)
	}
	g.check(context.Background()) // takes the reference state, including the block
	if s := g.state(); len(s.Findings) != 0 || !s.HostsBlockKnown {
		t.Fatalf("after the first check: %+v", s)
	}
	// cloud-init rewrites /etc/hosts, the VM was renamed and packages were upgraded.
	if err := os.WriteFile(hosts, []byte("127.0.1.1 ims2\n127.0.0.1 localhost\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.host, f.inst, f.keys = "ims2", "i-2", "k2"
	f.pkgs = map[string]string{"kamailio": "6.0.6-1"}
	g.check(context.Background())
	b, _ := os.ReadFile(hosts)
	if !strings.Contains(string(b), "10.0.0.5 pcscf.ims.example") || !strings.Contains(string(b), "127.0.1.1 ims2") {
		t.Fatalf("hosts after the restore:\n%s", b)
	}
	kinds := map[string]agentapi.HostGuardFinding{}
	for _, x := range g.state().Findings {
		kinds[x.Kind] = x
	}
	for _, k := range []string{agentapi.GuardHostname, agentapi.GuardNewInstance, agentapi.GuardSSHKeys, agentapi.GuardPackages, agentapi.GuardHostsBlock} {
		if _, ok := kinds[k]; !ok {
			t.Errorf("no %s finding: %+v", k, kinds)
		}
	}
	if !kinds[agentapi.GuardHostsBlock].Restored || !strings.Contains(kinds[agentapi.GuardPackages].Summary, "kamailio 6.0.5-1 to 6.0.6-1") {
		t.Errorf("findings: %+v", kinds)
	}
	// Checking again changes nothing and repeats nothing.
	n := len(g.state().Findings)
	g.check(context.Background())
	if len(g.state().Findings) != n {
		t.Fatalf("a finding repeated: %d then %d", n, len(g.state().Findings))
	}
	// Accepting makes the host the new reference.
	if err := g.accept(); err != nil {
		t.Fatal(err)
	}
	if s := g.state(); len(s.Findings) != 0 {
		t.Fatalf("after accept: %+v", s.Findings)
	}
	g.check(context.Background())
	if s := g.state(); len(s.Findings) != 0 {
		t.Fatalf("findings after accept and check: %+v", s.Findings)
	}
}

func TestHostGuardFollowsDeployments(t *testing.T) {
	f := &guardFake{host: "ims1", pkgs: map[string]string{}}
	g := f.guard(t)
	hosts := filepath.Join(f.dir, "hosts")
	_ = os.WriteFile(hosts, []byte("127.0.0.1 localhost\n"), 0o644)
	g.check(context.Background())
	// A deployment writes a block through the agent.
	_ = os.WriteFile(hosts, []byte(hostsWithBlock), 0o644)
	g.recordHosts()
	_ = os.WriteFile(hosts, []byte("127.0.0.1 localhost\n"), 0o644)
	g.check(context.Background())
	if b, _ := os.ReadFile(hosts); !strings.Contains(string(b), ims.HostsBegin) {
		t.Fatalf("block not restored:\n%s", b)
	}
	// A deployment that removes the block (no names to list) is not undone.
	_ = os.WriteFile(hosts, []byte("127.0.0.1 localhost\n"), 0o644)
	g.recordHosts()
	g.check(context.Background())
	if b, _ := os.ReadFile(hosts); strings.Contains(string(b), ims.HostsBegin) {
		t.Fatalf("a removed block was put back:\n%s", b)
	}
}

func TestCloudInitModulesAreLeftOut(t *testing.T) {
	dir := t.TempDir()
	cfg := `preserve_hostname: false
cloud_init_modules:
  - seed_random
  - update_etc_hosts
  - ssh
cloud_config_modules:
  - ntp
  - [package-update-upgrade-install, once]
  - runcmd
cloud_final_modules:
  - final-message
`
	if err := os.MkdirAll(filepath.Join(dir, "cloud.cfg.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "cloud.cfg"), []byte(cfg), 0o644)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r := neutralizeCloudInit(dir, log)
	if !r.Present || !r.Neutralized {
		t.Fatalf("result = %+v", r)
	}
	b, err := os.ReadFile(filepath.Join(dir, "cloud.cfg.d", cloudCfgName))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, bad := range []string{"update_etc_hosts", "package-update-upgrade-install"} {
		if strings.Contains(strings.ReplaceAll(got, "# ", ""), "- "+bad) || strings.Contains(got, "["+bad) {
			t.Errorf("%s is still in the module lists:\n%s", bad, got)
		}
	}
	for _, want := range []string{"seed_random", "- ssh", "ntp", "runcmd", "final-message", "manage_etc_hosts: false", "package_upgrade: false"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	// Idempotent: the file is not rewritten.
	st1, _ := os.Stat(filepath.Join(dir, "cloud.cfg.d", cloudCfgName))
	time.Sleep(10 * time.Millisecond)
	neutralizeCloudInit(dir, log)
	st2, _ := os.Stat(filepath.Join(dir, "cloud.cfg.d", cloudCfgName))
	if !st1.ModTime().Equal(st2.ModTime()) {
		t.Error("the file was rewritten although nothing changed")
	}
	// A changed cloud.cfg is followed.
	_ = os.WriteFile(filepath.Join(dir, "cloud.cfg"), []byte(cfg+"  - extra-module\n"), 0o644)
	neutralizeCloudInit(dir, log)
	if b, _ := os.ReadFile(filepath.Join(dir, "cloud.cfg.d", cloudCfgName)); !strings.Contains(string(b), "extra-module") {
		t.Errorf("a change of cloud.cfg was not followed:\n%s", b)
	}
	if r := neutralizeCloudInit(t.TempDir(), log); r.Present {
		t.Errorf("cloud-init found where there is none: %+v", r)
	}
}

func TestRestartPolicyDropIns(t *testing.T) {
	etc, lib := t.TempDir(), t.TempDir()
	_ = os.WriteFile(filepath.Join(lib, "mariadb.service"), []byte("[Service]\n"), 0o644)
	_ = os.WriteFile(filepath.Join(lib, "kamailio-pcscf.service"), []byte("[Service]\n"), 0o644)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	units := []string{"mariadb.service", "kamailio-pcscf.service", "asterisk.service"}
	got := ensureRestartPolicy(log, units, []string{lib}, etc)
	if len(got) != 2 {
		t.Fatalf("changed = %v (a unit that is not installed must be skipped)", got)
	}
	p, _ := os.ReadFile(filepath.Join(etc, "kamailio-pcscf.service.d", restartDropIn))
	for _, want := range []string{"Restart=on-failure", "RestartSec=10", "StartLimitBurst=3", "StartLimitIntervalSec=600"} {
		if !strings.Contains(string(p), want) {
			t.Errorf("P-CSCF drop-in lacks %q:\n%s", want, p)
		}
	}
	m, _ := os.ReadFile(filepath.Join(etc, "mariadb.service.d", restartDropIn))
	if !strings.Contains(string(m), "RestartSec=5") || !strings.Contains(string(m), "StartLimitBurst=5") {
		t.Errorf("drop-in:\n%s", m)
	}
	if again := ensureRestartPolicy(log, units, []string{lib}, etc); len(again) != 0 {
		t.Errorf("second run changed %v", again)
	}
}

func TestEveryWatchedUnitIsOnTheAllowList(t *testing.T) {
	for _, u := range watchedUnits() {
		if !unitAllowed(u) {
			t.Errorf("%s is watched but not on the agent's allow-list: the watchdog must only touch what EasyIMS runs", u)
		}
		if strings.HasPrefix(u, "frr") || u == "easyims-api.service" || u == "easyims-agent.service" {
			t.Errorf("%s must not be watched", u)
		}
	}
}

func TestSIPProbeAnswersAndTimesOut(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no UDP on loopback")
	}
	defer pc.Close()
	reply := true
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			req := string(buf[:n])
			if !strings.HasPrefix(req, "OPTIONS sip:127.0.0.1:") || !strings.Contains(req, "CSeq: 1 OPTIONS") {
				continue
			}
			if reply {
				_, _ = pc.WriteTo([]byte("SIP/2.0 200 OK\r\nContent-Length: 0\r\n\r\n"), from)
			}
		}
	}()
	port := uint16(pc.LocalAddr().(*net.UDPAddr).Port)
	if err := sipProbe(context.Background(), "127.0.0.1", port, time.Second); err != nil {
		t.Fatalf("probe of an answering listener: %v", err)
	}
	reply = false
	if err := sipProbe(context.Background(), "127.0.0.1", port, 200*time.Millisecond); err == nil {
		t.Fatal("a silent listener passed the probe")
	}
	if !sipAnswered([]byte("SIP/2.0 404 Not Found\r\n")) || sipAnswered([]byte("HTTP/1.1 200 OK")) {
		t.Error("sipAnswered")
	}
}

func TestPeerPorts(t *testing.T) {
	x := `<DiameterPeer><Peer FQDN="hss.ims.example" port="3868"/>
<Peer FQDN="ocs.example" port="3869" ip_proto="sctp"/><Peer FQDN="nop.example"/></DiameterPeer>`
	p := peerPorts(x)
	if p["hss.ims.example"].Port != "3868" || p["hss.ims.example"].SCTP || !p["ocs.example"].SCTP || p["nop.example"].Port != "3868" {
		t.Fatalf("peers = %+v", p)
	}
}
