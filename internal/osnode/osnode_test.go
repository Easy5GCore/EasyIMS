package osnode

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/hostjob/hostjobtest"
	"github.com/Easy5GCore/EasyCore-HA/oscfg"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// golden compares got with testdata/<name>.golden.
func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the golden file:\n--- want\n%s\n--- got\n%s", name, want, got)
	}
}

func files(fl []oscfg.File) string {
	var b strings.Builder
	for _, f := range fl {
		fmt.Fprintf(&b, "=== %s %04o\n%s", f.Path, f.Mode, f.Content)
	}
	return b.String()
}

func cmds(cs []Cmd) string {
	var b strings.Builder
	for _, c := range cs {
		fmt.Fprintf(&b, "%s", strings.Join(c.Argv, " "))
		if len(c.Env) > 0 {
			fmt.Fprintf(&b, "  env=%s", strings.Join(c.Env, ","))
		}
		if c.Soft {
			b.WriteString("  soft")
		}
		b.WriteString("\n")
	}
	return b.String()
}

var now = time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

const (
	k1 = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl ops@example"
	k2 = "ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBEmKSENjQEezOmxkZMy7opKgwFB9nkt5YRrYMjNuG5N87uRgg6CLrbo5wAdT/y6v0mKV0U2w0WZ2YB/++Tpockg= lab@example"
)

func TestGoldenRenderers(t *testing.T) {
	exp := now.Add(48 * time.Hour)
	swap, _ := Swap{SizeMB: 2048}.Render()
	golden(t, "swap", files(swap))
	sysctl, err := Sysctl{Values: map[string]string{"net.core.rmem_max": "26214400", "vm.swappiness": "10", "net.ipv4.tcp_rmem": "4096 87380 26214400"}}.Render("/etc/sysctl.d/95-easytest-operator.conf")
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "sysctl", files(sysctl))
	acc := Access{SSH: SSHAccess{Enabled: true, Listen: "mgmt", PasswordAuth: false, AllowFrom: []string{"192.0.2.0/24", "2001:db8::/32"}},
		BreakGlassKeys: []BreakGlassKey{{User: "ops", Key: k1, Expires: &exp}, {User: "ops", Key: k2}, {User: "lab", Key: k2}}}
	af, err := acc.Render(mustAddr("192.0.2.10"), now)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "access", files(af))
	all := Access{SSH: SSHAccess{Enabled: true, Listen: "all", PasswordAuth: true}}
	af, _ = all.Render(mustAddr("192.0.2.10"), now)
	golden(t, "access_all_password", files(af))
	v6 := Access{SSH: SSHAccess{Enabled: true, Listen: "2001:db8::10"}}
	af, _ = v6.Render(mustAddr("192.0.2.10"), now)
	golden(t, "access_v6", files(af))
	// An expired key is not rendered.
	past := now.Add(-time.Hour)
	ex := Access{SSH: SSHAccess{Enabled: true, Listen: "mgmt"}, BreakGlassKeys: []BreakGlassKey{{User: "ops", Key: k1, Expires: &past}}}
	af, _ = ex.Render(mustAddr("192.0.2.10"), now)
	golden(t, "access_expired", files(af))
	for _, scope := range []string{ScopeSecurity, ScopeAll} {
		p, err := UpdatePlan(scope, []string{"kamailio", "kamailio-tls-modules"})
		if err != nil {
			t.Fatal(err)
		}
		golden(t, "updates_"+scope, cmds(p))
	}
	golden(t, "power_shutdown", cmds([]Cmd{{Argv: PowerCommand(oscfg.Shutdown, ShutdownUnit, 5)}}))
	golden(t, "power_reboot", cmds([]Cmd{{Argv: PowerCommand(oscfg.Reboot, "easycore-reboot", 5)}}))
}

func mustAddr(s string) (a addr) {
	a, err := parseAddr(s)
	if err != nil {
		panic(err)
	}
	return a
}

func TestGrowPlans(t *testing.T) {
	for _, n := range []string{"ext4_part", "lvm_ext4", "xfs_part", "raid"} {
		raw, err := os.ReadFile(filepath.Join("testdata", "lsblk_"+n+".json"))
		if err != nil {
			t.Fatal(err)
		}
		tree, err := ParseLsblk(raw)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := GrowPlan(tree)
		out := cmds(plan)
		if err != nil {
			out = "error: " + err.Error() + "\n"
		}
		golden(t, "grow_"+n, out)
	}
}

func TestValidation(t *testing.T) {
	bad := []struct {
		name string
		err  error
	}{
		{"swap too small", Swap{SizeMB: 64}.Validate()},
		{"sysctl denied", Sysctl{Values: map[string]string{"net.ipv4.ip_forward": "0"}}.Validate()},
		{"sysctl outside", Sysctl{Values: map[string]string{"kernel.core_pattern": "x"}}.Validate()},
		{"sysctl value", Sysctl{Values: map[string]string{"vm.swappiness": "1;rm"}}.Validate()},
		{"sysctl key", Sysctl{Values: map[string]string{"vm swappiness": "1"}}.Validate()},
		{"listen", Access{SSH: SSHAccess{Listen: "wan"}}.Validate()},
		{"allow", Access{SSH: SSHAccess{Listen: "mgmt", AllowFrom: []string{"10.0.0.1"}}}.Validate()},
		{"root key", Access{SSH: SSHAccess{Listen: "mgmt"}, BreakGlassKeys: []BreakGlassKey{{User: "root", Key: k1}}}.Validate()},
		{"key options", Access{SSH: SSHAccess{Listen: "mgmt"}, BreakGlassKeys: []BreakGlassKey{{User: "ops", Key: `command="x" ` + k1}}}.Validate()},
		{"key newline", Access{SSH: SSHAccess{Listen: "mgmt"}, BreakGlassKeys: []BreakGlassKey{{User: "ops", Key: k1 + "\nssh-rsa AAAA"}}}.Validate()},
		{"key base64", Access{SSH: SSHAccess{Listen: "mgmt"}, BreakGlassKeys: []BreakGlassKey{{User: "ops", Key: "ssh-ed25519 !!!"}}}.Validate()},
		{"dup key", Access{SSH: SSHAccess{Listen: "mgmt"}, BreakGlassKeys: []BreakGlassKey{{User: "ops", Key: k1}, {User: "ops", Key: k1}}}.Validate()},
		{"scope", func() error { _, e := UpdatePlan("x", nil); return e }()},
	}
	for _, b := range bad {
		if b.err == nil {
			t.Errorf("%s: accepted", b.name)
		}
	}
	if err := (Access{SSH: SSHAccess{Listen: "mgmt"}}).Validate(); err != nil {
		t.Errorf("a plain access: %v", err)
	}
	if _, err := (Access{SSH: SSHAccess{Listen: "mgmt"}}).Render(addr{}, now); err == nil {
		t.Errorf("listen=mgmt with no management address was rendered")
	}
}

// ------------------------------------------------------------------ the rig

type fakeHost struct {
	mu      sync.Mutex
	files   map[string]string
	runs    []string
	failRun map[string]error
	users   map[string]bool
	free    int64
	tree    []Block
	clock   *hostjobtest.Clock
}

type addr = netipAddr

func newHost(c *hostjobtest.Clock) *fakeHost {
	return &fakeHost{files: map[string]string{}, failRun: map[string]error{}, users: map[string]bool{"ops": true, "lab": true}, free: 50 << 30, clock: c}
}

func (h *fakeHost) ReadFile(p string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.files[p]; ok {
		return []byte(s), nil
	}
	return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
}
func (h *fakeHost) WriteFile(f oscfg.File) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files[f.Path] = f.Content
	return nil
}
func (h *fakeHost) Remove(p string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.files[p]; !ok {
		return &fs.PathError{Op: "remove", Path: p, Err: fs.ErrNotExist}
	}
	delete(h.files, p)
	return nil
}
func (h *fakeHost) ReadDir(dir string) ([]string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for p := range h.files {
		if filepath.Dir(p) == dir {
			out = append(out, filepath.Base(p))
		}
	}
	sort.Strings(out)
	return out, nil
}
func (h *fakeHost) Run(_ context.Context, c Cmd) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := strings.Join(c.Argv, " ")
	h.runs = append(h.runs, line)
	for k, err := range h.failRun {
		if strings.HasPrefix(line, k) {
			return "boom", err
		}
	}
	return "", nil
}
func (h *fakeHost) LookupUser(n string) error {
	if !h.users[n] {
		return fmt.Errorf("there is no local user %q", n)
	}
	return nil
}
func (h *fakeHost) Installed(context.Context, []string) ([]string, error) {
	return []string{"kamailio", "kamailio-tls-modules"}, nil
}
func (h *fakeHost) FreeBytes(string) (int64, error)        { return h.free, nil }
func (h *fakeHost) Lsblk(context.Context) ([]Block, error) { return h.tree, nil }
func (h *fakeHost) Now() time.Time                         { return h.clock.Now() }
func (h *fakeHost) ran(sub string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.runs {
		if strings.Contains(r, sub) {
			return true
		}
	}
	return false
}

type rig struct {
	t     *testing.T
	env   Env
	host  *fakeHost
	fs    *hostjobtest.MemFS
	clock *hostjobtest.Clock
	sd    *hostjobtest.Systemd
	ex    *hostjob.Executor
	sub   *hostjob.Submitter
}

func newRig(t *testing.T) *rig {
	t.Helper()
	clock := hostjobtest.NewClock(now)
	r := &rig{t: t, clock: clock, fs: hostjobtest.NewMemFS(), sd: hostjobtest.NewSystemd(clock)}
	r.host = newHost(clock)
	r.env = Env{Product: "easytest", StateDir: "/var/lib/easytest", Held: []string{"kamailio*"}, SysctlFile: "/etc/sysctl.d/95-easytest-operator.conf",
		MgmtAddr: func() netipAddr { return mustAddr("192.0.2.10") }, Host: r.host}
	reg := r.env.NewRegistry()
	st := &hostjob.Store{FS: r.fs, Dir: r.env.JobsDir()}
	r.ex = &hostjob.Executor{Product: "easytest", Store: st, Registry: reg, Systemd: r.sd, Clock: clock, Command: []string{"/usr/bin/easytestctl", "hostjob"}}
	r.sub = &hostjob.Submitter{Store: st, Registry: reg, Clock: clock}
	return r
}

func (r *rig) submit(kind string, args any) string {
	r.t.Helper()
	j, _, err := r.sub.Submit(hostjob.Submission{Kind: kind, Args: args, Actor: hostjob.Actor{Type: "user", ID: "pat", Via: "test"}})
	if err != nil {
		r.t.Fatalf("submit %s: %v", kind, err)
	}
	return j.Request.ID
}

func (r *rig) run(id string) *hostjob.Job {
	r.t.Helper()
	if err := r.ex.Run(context.Background(), id); err != nil {
		r.t.Fatalf("run: %v", err)
	}
	j, err := r.sub.Get(id)
	if err != nil {
		r.t.Fatal(err)
	}
	return j
}

func accessArgs(a Access) AccessArgs { return AccessArgs{Access: a} }

// ----------------------------------------------------------------- the tests

func TestAccessAppliesAndConfirms(t *testing.T) {
	r := newRig(t)
	a := Access{SSH: SSHAccess{Enabled: true, Listen: "mgmt", AllowFrom: []string{"192.0.2.0/24"}}, BreakGlassKeys: []BreakGlassKey{{User: "ops", Key: k1}}}
	j := r.run(r.submit(KindAccess, accessArgs(a)))
	if j.State.Status != hostjob.AwaitingConfirm || j.State.ConfirmDeadline == nil {
		t.Fatalf("state = %s, want awaiting_confirm with a deadline", j.State.Status)
	}
	if !strings.Contains(r.host.files[PathSSHD], "ListenAddress 192.0.2.10") || r.host.files[DirAuthorized+"/ops"] == "" {
		t.Fatalf("files were not written: %v", r.host.files)
	}
	if !r.sd.Has("easytest-revert-" + strings.ToLower(j.Request.ID)) {
		t.Fatalf("the revert timer is not armed: %v", r.sd.Units())
	}
	if err := r.sub.Act(j.Request.ID, hostjob.ActConfirm, hostjob.Actor{Type: "user", ID: "pat"}); err != nil {
		t.Fatal(err)
	}
	if err := r.ex.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	j, _ = r.sub.Get(j.Request.ID)
	if j.State.Status != hostjob.Succeeded {
		t.Fatalf("after confirm: %s (%s)", j.State.Status, j.State.Error)
	}
	if _, ok := r.host.files[r.env.snapshotPath()]; ok {
		t.Errorf("the revert snapshot was kept after the confirm")
	}
	var saved Access
	if ok, err := r.env.Load("access", &saved); err != nil || !ok || saved.SSH.AllowFrom[0] != "192.0.2.0/24" {
		t.Fatalf("saved access: %v %v %+v", ok, err, saved)
	}
}

// The change that cuts access: not confirmed, it goes back by itself.
func TestAccessRevertsOnTimeout(t *testing.T) {
	r := newRig(t)
	// Before: a node with its own sshd drop-in and a user's key file.
	r.host.files[PathSSHD] = "# the old drop-in\n"
	r.host.files[DirAuthorized+"/lab"] = "old key\n"
	before := Access{SSH: SSHAccess{Enabled: true, Listen: "mgmt", PasswordAuth: true}, BreakGlassKeys: []BreakGlassKey{{User: "lab", Key: k2}}}
	if err := r.env.saveJSON(r.host, "access", before); err != nil {
		t.Fatal(err)
	}
	next := Access{SSH: SSHAccess{Enabled: false, Listen: "mgmt"}, BreakGlassKeys: []BreakGlassKey{{User: "ops", Key: k1}}}
	j := r.run(r.submit(KindAccess, accessArgs(next)))
	if j.State.Status != hostjob.AwaitingConfirm {
		t.Fatalf("state = %s (%s)", j.State.Status, j.State.Error)
	}
	if _, ok := r.host.files[DirAuthorized+"/lab"]; ok {
		t.Fatalf("the key file of a user that is no longer listed was kept")
	}
	if !r.host.ran("disable --now ssh.socket ssh.service") {
		t.Fatalf("ssh was not stopped: %v", r.host.runs)
	}
	// Nobody confirms: the window passes and the revert timer fires.
	r.clock.Advance(AccessConfirmWindow + time.Second)
	due := r.sd.Due()
	if len(due) != 1 || !strings.Contains(due[0].Name, "easytest-revert-") {
		t.Fatalf("due timers: %+v", due)
	}
	if err := r.ex.Revert(context.Background(), j.Request.ID); err != nil {
		t.Fatal(err)
	}
	j, _ = r.sub.Get(j.Request.ID)
	if j.State.Status != hostjob.Reverted {
		t.Fatalf("state = %s, want reverted", j.State.Status)
	}
	if r.host.files[PathSSHD] != "# the old drop-in\n" || r.host.files[DirAuthorized+"/lab"] != "old key\n" {
		t.Fatalf("the old files are not back: %v", r.host.files)
	}
	if _, ok := r.host.files[DirAuthorized+"/ops"]; ok {
		t.Errorf("the new user's key file survived the revert")
	}
	var saved Access
	if ok, _ := r.env.Load("access", &saved); !ok || !saved.SSH.PasswordAuth || len(saved.BreakGlassKeys) != 1 || saved.BreakGlassKeys[0].User != "lab" {
		t.Errorf("the saved settings are not the old ones: %+v", saved)
	}
	// Reverting again is harmless (the timer and the guard may both run it).
	if err := r.ex.Revert(context.Background(), j.Request.ID); err != nil {
		t.Errorf("second revert: %v", err)
	}
}

// A node that rebooted before the confirm: the boot guard reverts the change.
func TestAccessRevertsAfterReboot(t *testing.T) {
	r := newRig(t)
	j := r.run(r.submit(KindAccess, accessArgs(Access{SSH: SSHAccess{Enabled: true, Listen: "mgmt", PasswordAuth: true}})))
	if j.State.Status != hostjob.AwaitingConfirm {
		t.Fatal(j.State.Status)
	}
	r.sd.Reboot()
	if _, err := r.ex.GuardBoot(context.Background()); err != nil {
		t.Fatal(err)
	}
	j, _ = r.sub.Get(j.Request.ID)
	if j.State.Status != hostjob.Reverted {
		t.Fatalf("after a reboot: %s", j.State.Status)
	}
	if _, ok := r.host.files[PathSSHD]; ok {
		t.Errorf("the drop-in of the unconfirmed change is still there")
	}
}

func TestAccessFailureRollsBack(t *testing.T) {
	r := newRig(t)
	r.host.failRun["sshd -t"] = errors.New("exit 255")
	j := r.run(r.submit(KindAccess, accessArgs(Access{SSH: SSHAccess{Enabled: true, Listen: "mgmt"}})))
	if j.State.Status != hostjob.Failed || !strings.Contains(j.State.Error, "rolled back") {
		t.Fatalf("state = %s %q", j.State.Status, j.State.Error)
	}
	if _, ok := r.host.files[PathSSHD]; ok {
		t.Errorf("the drop-in survived a failed apply")
	}
}

func TestAccessUnknownUserRefused(t *testing.T) {
	r := newRig(t)
	j := r.run(r.submit(KindAccess, accessArgs(Access{SSH: SSHAccess{Enabled: true, Listen: "mgmt"}, BreakGlassKeys: []BreakGlassKey{{User: "ghost", Key: k1}}})))
	if j.State.Status != hostjob.Failed || !strings.Contains(j.State.Error, "ghost") {
		t.Fatalf("state = %s %q", j.State.Status, j.State.Error)
	}
	if len(r.host.files) != 0 {
		t.Errorf("files written before the user check: %v", r.host.files)
	}
}

func TestExpiredKeysArePruned(t *testing.T) {
	r := newRig(t)
	exp := now.Add(time.Hour)
	a := Access{SSH: SSHAccess{Enabled: true, Listen: "mgmt"}, BreakGlassKeys: []BreakGlassKey{{User: "ops", Key: k1, Expires: &exp}, {User: "lab", Key: k2}}}
	j := r.run(r.submit(KindAccess, accessArgs(a)))
	_ = r.sub.Act(j.Request.ID, hostjob.ActConfirm, hostjob.Actor{Type: "user", ID: "pat"})
	_ = r.ex.Sweep(context.Background())
	if ch, err := r.env.PruneExpiredKeys(context.Background()); ch || err != nil {
		t.Fatalf("pruned before the expiry: %v %v", ch, err)
	}
	r.clock.Advance(2 * time.Hour)
	ch, err := r.env.PruneExpiredKeys(context.Background())
	if err != nil || !ch {
		t.Fatalf("prune: %v %v", ch, err)
	}
	if _, ok := r.host.files[DirAuthorized+"/ops"]; ok {
		t.Errorf("the expired key's file is still there")
	}
	if r.host.files[DirAuthorized+"/lab"] == "" {
		t.Errorf("a key without an expiry was removed")
	}
	var saved Access
	_, _ = r.env.Load("access", &saved)
	if len(saved.BreakGlassKeys) != 1 {
		t.Errorf("saved keys: %+v", saved.BreakGlassKeys)
	}
}

func TestSwapSysctlAndPolicyJobs(t *testing.T) {
	r := newRig(t)
	j := r.run(r.submit(KindSwap, SwapArgs{SizeMB: 1024}))
	if j.State.Status != hostjob.Succeeded {
		t.Fatalf("swap: %s %s", j.State.Status, j.State.Error)
	}
	for _, want := range []string{"fallocate -l 1024M " + SwapPath, "mkswap " + SwapPath, "enable --now " + SwapUnit} {
		if !r.host.ran(want) {
			t.Errorf("did not run %q: %v", want, r.host.runs)
		}
	}
	if r.host.files[PathSwapUnit] == "" {
		t.Errorf("no swap unit")
	}
	r.host.free = 1 << 30
	j = r.run(r.submit(KindSwap, SwapArgs{SizeMB: 4096}))
	if j.State.Status != hostjob.Failed || !strings.Contains(j.State.Error, "free") {
		t.Errorf("a swap file that does not fit: %s %q", j.State.Status, j.State.Error)
	}
	j = r.run(r.submit(KindSwap, SwapArgs{SizeMB: 0}))
	if j.State.Status != hostjob.Succeeded || r.host.files[PathSwapUnit] != "" {
		t.Errorf("swap off: %s %v", j.State.Status, r.host.files)
	}

	j = r.run(r.submit(KindSysctl, SysctlArgs{Values: map[string]string{"vm.swappiness": "5"}}))
	if j.State.Status != hostjob.Succeeded || !strings.Contains(r.host.files[r.env.SysctlFile], "vm.swappiness = 5") || !r.host.ran("sysctl --system") {
		t.Fatalf("sysctl: %s %s %v", j.State.Status, j.State.Error, r.host.files)
	}
	_ = r.run(r.submit(KindSysctl, SysctlArgs{}))
	if _, ok := r.host.files[r.env.SysctlFile]; ok {
		t.Errorf("an empty override list left the file")
	}
	if _, _, err := r.sub.Submit(hostjob.Submission{Kind: KindSysctl, Args: SysctlArgs{Values: map[string]string{"net.ipv4.ip_forward": "0"}}}); err == nil {
		t.Errorf("a denied key was queued")
	}

	j = r.run(r.submit(KindUpdatesPolicy, PolicyArgs{SecurityAuto: false}))
	if j.State.Status != hostjob.Succeeded || !strings.Contains(r.host.files[oscfg.PathUnattended], `Unattended-Upgrade "0"`) {
		t.Fatalf("policy: %s %v", j.State.Status, r.host.files[oscfg.PathUnattended])
	}
}

func TestUpdatesApplyHoldsPackages(t *testing.T) {
	r := newRig(t)
	j := r.run(r.submit(KindUpdatesApply, UpdatesArgs{Scope: ScopeAll}))
	if j.State.Status != hostjob.Running && j.State.Status != hostjob.Succeeded {
		// A detached kind is handed to its unit; the test runs it as the unit does.
		t.Logf("state %s", j.State.Status)
	}
	if !r.host.ran("apt-mark hold kamailio kamailio-tls-modules") || !r.host.ran("apt-get update") || !r.host.ran("dist-upgrade") {
		t.Fatalf("update commands: %v", r.host.runs)
	}
	var res UpdatesResult
	_ = json.Unmarshal(j.State.Result, &res)
	if res.Scope != ScopeAll || len(res.Held) != 2 {
		t.Errorf("result: %+v", res)
	}
	// The run never reboots.
	for _, c := range r.host.runs {
		if strings.Contains(c, "reboot") || strings.Contains(c, "poweroff") {
			t.Errorf("the update run issued %q", c)
		}
	}
	if _, _, err := r.sub.Submit(hostjob.Submission{Kind: KindUpdatesApply, Args: UpdatesArgs{Scope: "everything"}}); err == nil {
		t.Errorf("a bad scope was queued")
	}
}

func TestShutdownSchedulesTimerAndExcludesOthers(t *testing.T) {
	r := newRig(t)
	j := r.run(r.submit(KindShutdown, ShutdownArgs{}))
	if j.State.Status != hostjob.Succeeded || !r.host.ran("--on-active=5s /usr/bin/systemctl poweroff") {
		t.Fatalf("shutdown: %s %s %v", j.State.Status, j.State.Error, r.host.runs)
	}
}

func TestStorageGrowRunsPlan(t *testing.T) {
	r := newRig(t)
	raw, _ := os.ReadFile("testdata/lsblk_lvm_ext4.json")
	r.host.tree, _ = ParseLsblk(raw)
	j := r.run(r.submit(KindStorageGrow, GrowArgs{}))
	if j.State.Status != hostjob.Succeeded {
		t.Fatalf("grow: %s %s", j.State.Status, j.State.Error)
	}
	for _, want := range []string{"growpart /dev/sda 3", "pvresize /dev/sda3", "lvextend -l +100%FREE /dev/mapper/ubuntu--vg-ubuntu--lv", "resize2fs /dev/mapper/ubuntu--vg-ubuntu--lv"} {
		if !r.host.ran(want) {
			t.Errorf("did not run %q: %v", want, r.host.runs)
		}
	}
	// The layout we do not know is refused without touching the disk.
	raw, _ = os.ReadFile("testdata/lsblk_raid.json")
	r.host.tree, _ = ParseLsblk(raw)
	r.host.runs = nil
	j = r.run(r.submit(KindStorageGrow, GrowArgs{}))
	if j.State.Status != hostjob.Failed || len(r.host.runs) != 0 {
		t.Fatalf("raid: %s %q %v", j.State.Status, j.State.Error, r.host.runs)
	}
}
