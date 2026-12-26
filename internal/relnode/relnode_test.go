package relnode

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/hostjob/hostjobtest"
	"github.com/Easy5GCore/EasyCore-HA/release"

	"github.com/paulmataruso/easyims/internal/relnode/reltest"
)

type rel = reltest.Release

type relOpts struct {
	version  string
	sign     ed25519.PrivateKey
	tamper   bool
	noSigInB bool
}

func makeRelease(t *testing.T, o relOpts) rel {
	t.Helper()
	return reltest.Make(t, reltest.Opts{Product: "easytest", Version: o.version, Sign: o.sign, Tamper: o.tamper, OmitSigFile: o.noSigInB})
}

type bed struct {
	t    *testing.T
	env  Env
	mgr  *Manager
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
	// what the fake installer does
	installed string
	execs     []string
	execErr   map[string]error // by release dir base name
	healthErr error
	healthN   int
}

func newBed(t *testing.T) *bed {
	t.Helper()
	root := relTempDir(t)
	b := &bed{t: t, installed: "v1.0.0", execErr: map[string]error{}}
	b.pub, b.priv, _ = ed25519.GenerateKey(rand.Reader)
	b.env = Env{Product: "easytest", Ctl: "/usr/bin/easytestctl", StateDir: filepath.Join(root, "state"), KeysDir: filepath.Join(root, "keys")}
	if err := os.MkdirAll(b.env.KeysDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(b.env.JobsDir(), 0o770); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.env.KeysDir, "org.pub"), []byte(base64.StdEncoding.EncodeToString(b.pub)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.env.InstalledVersion = func(context.Context) (string, error) { return b.installed, nil }
	b.env.SafetyBackup = func(context.Context, *hostjob.Call) (string, error) { return "safety-1.backup", nil }
	b.env.Health = func(context.Context) error { b.healthN++; return b.healthErr }
	b.env.Exec = func(_ context.Context, dir string, argv, env []string, on func(string)) error {
		b.execs = append(b.execs, filepath.Base(dir))
		if !contains(argv, "--upgrade") || !contains(argv, "--offline") || !contains(argv, "--yes") || !contains(argv, "--job") {
			t.Errorf("installer argv = %v", argv)
		}
		on("EASYJOB progress=40 step=Installing")
		on("a log line")
		if err := b.execErr[filepath.Base(dir)]; err != nil {
			return err
		}
		v, _ := os.ReadFile(filepath.Join(dir, "VERSION"))
		b.installed = strings.TrimSpace(string(v))
		return nil
	}
	b.mgr = &Manager{Env: b.env, Poll: 5 * time.Millisecond}
	// The agent: starts every queued job as soon as it is kicked.
	b.mgr.Kick = func(ctx context.Context, id string) error {
		ex := b.mgr.Env.Executor(b.mgr.Env.NewRegistry(), nil)
		ex.Systemd = hostjobtest.NewSystemd(hostjobtest.NewClock(time.Now()))
		go func() { _ = ex.Run(context.Background(), id) }()
		return nil
	}
	return b
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

var actor = hostjob.Actor{Type: "user", ID: "t", Via: "test"}

func (b *bed) upload(r rel, pin, sig string, pinned bool) (*StageResult, error) {
	return b.mgr.Upload(context.Background(), bytes.NewReader(r.Tgz), int64(len(r.Tgz)), pin, sig, pinned, actor)
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var ce *CodedError
	if !errors.As(err, &ce) || ce.Code != code {
		t.Fatalf("err = %v, want code %s", err, code)
	}
}

func TestStageSigned(t *testing.T) {
	b := newBed(t)
	r := makeRelease(t, relOpts{version: "v1.1.0", sign: b.priv})
	res, err := b.upload(r, r.SHA256, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Version != "v1.1.0" || res.SignedBy != "org" || res.Pinned {
		t.Fatalf("res = %+v", res)
	}
	es, _ := b.mgr.List()
	if len(es) != 1 || es[0].Status != release.StatusStaged {
		t.Fatalf("list = %+v", es)
	}
	// the incoming file and root's copy are gone
	for _, d := range []string{b.env.IncomingDir(), b.env.RcvDir()} {
		if left, _ := os.ReadDir(d); len(left) != 0 {
			t.Errorf("%s still holds %d files", d, len(left))
		}
	}
	// the same version again is refused
	_, err = b.upload(r, "", "", false)
	wantCode(t, err, CodeExists)
}

func TestStageSignatureHeaderOverrides(t *testing.T) {
	b := newBed(t)
	r := makeRelease(t, relOpts{version: "v1.1.0", sign: b.priv, noSigInB: true})
	// no signature anywhere: refused
	_, err := b.upload(r, "", "", false)
	wantCode(t, err, CodeUnsigned)
	if _, err := b.upload(r, "", r.SigB64(), false); err != nil {
		t.Fatal(err)
	}
}

func TestStageRefusals(t *testing.T) {
	b := newBed(t)
	other, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	_ = other

	// signed by a key that is not in the ring
	r := makeRelease(t, relOpts{version: "v1.1.0", sign: otherPriv})
	_, err := b.upload(r, "", "", false)
	wantCode(t, err, CodeBadSignature)

	// a wrong pinned sha256
	good := makeRelease(t, relOpts{version: "v1.2.0", sign: b.priv})
	_, err = b.upload(good, strings.Repeat("ab", 32), "", false)
	wantCode(t, err, CodeSHAMismatch)

	// unsigned, pinned, but the caller is not the owner
	uns := makeRelease(t, relOpts{version: "v1.3.0"})
	_, err = b.upload(uns, uns.SHA256, "", false)
	wantCode(t, err, CodeUnsigned)
	// the owner may
	res, err := b.upload(uns, uns.SHA256, "", true)
	if err != nil || !res.Pinned || res.SignedBy != "" {
		t.Fatalf("pinned upload: %+v %v", res, err)
	}
	// unsigned and not pinned: refused even for the owner
	uns2 := makeRelease(t, relOpts{version: "v1.4.0"})
	_, err = b.upload(uns2, "", "", true)
	if err == nil {
		t.Fatal("an unsigned, unpinned release was accepted")
	}

	// a tampered tarball: signed manifest, changed file
	bad := makeRelease(t, relOpts{version: "v1.5.0", sign: b.priv, tamper: true})
	_, err = b.upload(bad, "", "", false)
	wantCode(t, err, CodeBadArchive)
	es, _ := b.mgr.List()
	for _, e := range es {
		if e.Version == "v1.5.0" {
			t.Fatal("the tampered release is staged")
		}
	}

	// not a tarball at all
	_, err = b.mgr.Upload(context.Background(), strings.NewReader("hello"), 5, "", "", true, actor)
	if err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestStageSizeCap(t *testing.T) {
	b := newBed(t)
	r := makeRelease(t, relOpts{version: "v1.1.0", sign: b.priv})
	b.mgr.Env.MaxUpload = int64(len(r.Tgz) - 1)
	b.env.MaxUpload = b.mgr.Env.MaxUpload
	// declared too large
	_, err := b.mgr.Upload(context.Background(), bytes.NewReader(r.Tgz), int64(len(r.Tgz)), "", "", false, actor)
	wantCode(t, err, CodeTooLarge)
	// declared unknown, body too large
	_, err = b.mgr.Upload(context.Background(), bytes.NewReader(r.Tgz), -1, "", "", false, actor)
	wantCode(t, err, CodeTooLarge)
	if left, _ := os.ReadDir(b.env.IncomingDir()); len(left) != 0 {
		t.Errorf("incoming holds %d files after a refusal", len(left))
	}
}

func (b *bed) stage(version string) {
	b.t.Helper()
	r := makeRelease(b.t, relOpts{version: version, sign: b.priv})
	if _, err := b.upload(r, r.SHA256, "", false); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bed) install(a InstallArgs) (*hostjob.Job, error) {
	j, err := b.mgr.StartInstall(context.Background(), a, actor, "")
	if err != nil {
		return nil, err
	}
	j, err = b.mgr.Wait(context.Background(), j.Request.ID)
	time.Sleep(50 * time.Millisecond) // the job's lock is released just after its state turns terminal
	return j, err
}

func TestInstallAndRollback(t *testing.T) {
	b := newBed(t)
	b.stage("v1.1.0")
	b.stage("v1.2.0")

	// not staged
	_, err := b.mgr.StartInstall(context.Background(), InstallArgs{Version: "v9.9.9"}, actor, "")
	wantCode(t, err, CodeNotFound)

	j, err := b.install(InstallArgs{Version: "v1.1.0", SafetyBackup: true, ExpectCurrent: "v1.0.0"})
	if err != nil || j.State.Status != hostjob.Succeeded {
		t.Fatalf("install: %v %+v", err, j)
	}
	var res InstallResult
	_ = json.Unmarshal(j.State.Result, &res)
	if res.From != "v1.0.0" || res.To != "v1.1.0" || res.SafetyBackup != "safety-1.backup" {
		t.Fatalf("result = %+v", res)
	}
	if b.installed != "v1.1.0" || b.healthN != 1 {
		t.Fatalf("installed %s, health %d", b.installed, b.healthN)
	}
	up, _ := b.mgr.Last()
	if up == nil || up.State != "succeeded" || up.Progress != 100 {
		t.Fatalf("last = %+v", up)
	}

	// second install: the first becomes the previous one
	if j, err = b.install(InstallArgs{Version: "v1.2.0"}); err != nil || j.State.Status != hostjob.Succeeded {
		t.Fatalf("second install: %v %s", err, j.State.Error)
	}
	es, _ := b.mgr.List()
	status := map[string]string{}
	for _, e := range es {
		status[e.Version] = e.Status
	}
	if status["v1.2.0"] != release.StatusInstalled || status["v1.1.0"] != release.StatusPrevious {
		t.Fatalf("status = %v", status)
	}
	// the installed and the previous release cannot be deleted
	err = b.mgr.Delete(context.Background(), "v1.1.0", actor)
	wantCode(t, err, CodeInUse)

	// rollback to a version that is not the previous one is refused
	rj, err := b.mgr.StartRollback(context.Background(), RollbackArgs{ToVersion: "v1.2.0"}, actor, "")
	if err != nil {
		t.Fatal(err)
	}
	rj, _ = b.mgr.Wait(context.Background(), rj.Request.ID)
	time.Sleep(50 * time.Millisecond)
	if rj.State.Status != hostjob.Failed {
		t.Fatalf("rollback to the wrong version: %s", rj.State.Status)
	}
	// rollback to the previous one
	rj, err = b.mgr.StartRollback(context.Background(), RollbackArgs{}, actor, "")
	if err != nil {
		t.Fatal(err)
	}
	rj, _ = b.mgr.Wait(context.Background(), rj.Request.ID)
	time.Sleep(50 * time.Millisecond)
	if rj.State.Status != hostjob.Succeeded {
		t.Fatalf("rollback: %s", rj.State.Error)
	}
	if b.installed != "v1.1.0" {
		t.Fatalf("installed after rollback = %s", b.installed)
	}
	// a second rollback goes forward again
	if st, _ := b.env.Store().State(); st.Installed != "v1.1.0" || st.Previous != "v1.2.0" {
		t.Fatalf("state = %+v", st)
	}
}

func TestNoPreviousToRollBackTo(t *testing.T) {
	b := newBed(t)
	_, err := b.mgr.StartRollback(context.Background(), RollbackArgs{}, actor, "")
	wantCode(t, err, CodeNoPrevious)
}

func TestInstallRefusals(t *testing.T) {
	b := newBed(t)
	b.stage("v1.1.0")
	cases := []struct {
		name string
		a    InstallArgs
		code string
	}{
		{"expect_current differs", InstallArgs{Version: "v1.1.0", ExpectCurrent: "v0.9.0"}, CodeNotInstall},
		{"same version", InstallArgs{Version: "v1.1.0"}, ""},
	}
	b.installed = "v1.1.0"
	for _, c := range cases {
		j, err := b.install(c.a)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if j.State.Status != hostjob.Failed {
			t.Errorf("%s: state %s", c.name, j.State.Status)
		}
		if c.code != "" && CodeOf(j.State.Error) != c.code {
			t.Errorf("%s: error %q", c.name, j.State.Error)
		}
	}
	if len(b.execs) != 0 {
		t.Fatalf("the installer ran for a refused install: %v", b.execs)
	}
	// a safety backup that fails stops before anything is installed
	b.installed = "v1.0.0"
	b.env.SafetyBackup = func(context.Context, *hostjob.Call) (string, error) { return "", errors.New("disk full") }
	b.mgr.Env = b.env
	j, _ := b.install(InstallArgs{Version: "v1.1.0", SafetyBackup: true})
	if j.State.Status != hostjob.Failed || CodeOf(j.State.Error) != CodeBackup || len(b.execs) != 0 {
		t.Fatalf("backup failure: %s %q execs=%v", j.State.Status, j.State.Error, b.execs)
	}
}

func TestInstallFailureRollsBackByItself(t *testing.T) {
	b := newBed(t)
	b.stage("v1.1.0")
	b.stage("v1.2.0")
	if j, err := b.install(InstallArgs{Version: "v1.1.0"}); err != nil || j.State.Status != hostjob.Succeeded {
		t.Fatalf("first install: %v", err)
	}
	// v1.2.0 installs but does not come up
	b.execs = nil
	calls := 0
	b.env.Health = func(context.Context) error {
		calls++
		if calls == 1 {
			return errors.New("healthz: connection refused")
		}
		return nil
	}
	b.mgr.Env = b.env
	j, err := b.install(InstallArgs{Version: "v1.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	if j.State.Status != hostjob.Failed || !strings.Contains(j.State.Error, "rolled back to v1.1.0") || CodeOf(j.State.Error) != CodeHealth {
		t.Fatalf("job: %s %q", j.State.Status, j.State.Error)
	}
	if b.installed != "v1.1.0" || len(b.execs) != 2 {
		t.Fatalf("installed %s, installer runs %v", b.installed, b.execs)
	}
	if st, _ := b.env.Store().State(); st.Installed != "v1.1.0" {
		t.Fatalf("store says %s is installed", st.Installed)
	}

	// the installer itself fails
	b.execs = nil
	b.execErr["easytest-v1.2.0"] = errors.New("exit status 1")
	b.execErr["v1.2.0"] = errors.New("exit status 1")
	j, _ = b.install(InstallArgs{Version: "v1.2.0"})
	if j.State.Status != hostjob.Failed || CodeOf(j.State.Error) != CodeInstall {
		t.Fatalf("job: %s %q", j.State.Status, j.State.Error)
	}
	if b.installed != "v1.1.0" {
		t.Fatalf("installed = %s", b.installed)
	}
}

// The API restarts during the install: the detached job is gone with its unit
// (here: the process that ran it stops after the installer replaced the
// software). Reconcile settles it from the installed version.
func TestReconcileAfterTheRestart(t *testing.T) {
	b := newBed(t)
	b.stage("v1.1.0")
	reg := b.env.NewRegistry()
	sd := hostjobtest.NewSystemd(hostjobtest.NewClock(time.Now()))
	ex := b.env.Executor(reg, nil)
	ex.Systemd = sd
	j, created, err := b.mgr.submitter().Submit(hostjob.Submission{Kind: KindInstall, Args: InstallArgs{Version: "v1.1.0"}, Actor: actor})
	if err != nil || !created {
		t.Fatal(err)
	}
	if err := ex.Dispatch(context.Background(), j.Request.ID); err != nil {
		t.Fatal(err)
	}
	if !sd.Has("-job-") {
		t.Fatalf("the install was not started as a detached unit: %v", sd.Units())
	}
	// The unit starts running: mark it so, as the unit's own process would, then it dies
	// (the host rebooted) after the installer had replaced the software.
	st := &hostjob.State{ID: j.Request.ID, Kind: KindInstall, Status: hostjob.Running, Unit: "easytest-job-" + j.Request.ID, Updated: time.Now()}
	if err := ex.Store.PutState(st); err != nil {
		t.Fatal(err)
	}
	sd.Reboot()
	b.installed = "v1.1.0"
	oc, err := ex.Reconcile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(oc) != 1 || oc[0].To != hostjob.Succeeded {
		t.Fatalf("outcomes = %+v", oc)
	}
	if st, _ := b.env.Store().State(); st.Installed != "v1.1.0" {
		t.Fatalf("store: %+v", st)
	}
	up, _ := b.mgr.Last()
	if up.State != "succeeded" {
		t.Fatalf("status after the restart: %+v", up)
	}

	// Same again, but the install had not got as far: failed as interrupted.
	b.stage("v1.2.0")
	j2, _, _ := b.mgr.submitter().Submit(hostjob.Submission{Kind: KindInstall, Args: InstallArgs{Version: "v1.2.0"}, Actor: actor})
	_ = ex.Dispatch(context.Background(), j2.Request.ID)
	_ = ex.Store.PutState(&hostjob.State{ID: j2.Request.ID, Kind: KindInstall, Status: hostjob.Running, Unit: "easytest-job-" + j2.Request.ID, Updated: time.Now()})
	sd.Reboot()
	if _, err := ex.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := b.mgr.Job(j2.Request.ID)
	if got.State.Status != hostjob.Failed || !strings.Contains(got.State.Error, "interrupted") {
		t.Fatalf("job: %s %q", got.State.Status, got.State.Error)
	}
}

func TestInstallIsDetachedAndExclusive(t *testing.T) {
	b := newBed(t)
	reg := b.env.NewRegistry()
	for _, n := range []string{KindStage, KindInstall, KindRollback, KindDelete} {
		if _, err := reg.Get(n); err != nil {
			t.Errorf("kind %s: %v", n, err)
		}
	}
	// an unknown kind is refused
	_, _, err := b.mgr.submitter().Submit(hostjob.Submission{Kind: "release.exec", Args: map[string]string{}, Actor: actor})
	if !errors.Is(err, hostjob.ErrUnknownKind) {
		t.Fatalf("err = %v", err)
	}
	// bad arguments are refused when submitted
	for _, a := range []any{StageArgs{Incoming: "../etc/passwd", SHA256: strings.Repeat("a", 64)}, StageArgs{Incoming: "x", SHA256: "zz"}, InstallArgs{Version: "../../x"}} {
		kind := KindStage
		if _, ok := a.(InstallArgs); ok {
			kind = KindInstall
		}
		if _, _, err := b.mgr.submitter().Submit(hostjob.Submission{Kind: kind, Args: a, Actor: actor}); err == nil {
			t.Errorf("%+v accepted", a)
		}
	}
	// while an install is unfinished nothing else is queued
	b.stage("v1.1.0")
	if _, _, err := b.mgr.submitter().Submit(hostjob.Submission{Kind: KindInstall, Args: InstallArgs{Version: "v1.1.0"}, Actor: actor}); err != nil {
		t.Fatal(err)
	}
	_, _, err = b.mgr.submitter().Submit(hostjob.Submission{Kind: KindDelete, Args: DeleteArgs{Version: "v1.1.0"}, Actor: actor})
	if !errors.Is(err, hostjob.ErrConflict) {
		t.Fatalf("a job next to an unfinished install: %v", err)
	}
}

func TestParseProgress(t *testing.T) {
	step, pct, ok := ParseProgress("EASYJOB progress=40 step=Installing the core")
	if !ok || pct != 40 || step != "Installing the core" {
		t.Fatalf("%q %d %v", step, pct, ok)
	}
	for _, l := range []string{"progress=40", "EASYJOB progress=x step=a", "EASYJOB progress=101 step=a", "EASYJOB step=a", "==> hello"} {
		if _, _, ok := ParseProgress(l); ok {
			t.Errorf("%q parsed", l)
		}
	}
}

// The real exec path: a script is run in its directory with a closed stdin,
// its output lines reach the callback, and a failing exit is an error.
func TestExecInstaller(t *testing.T) {
	dir := relTempDir(t)
	script := "#!/bin/sh\necho \"EASYJOB progress=33 step=Working\"\necho \"stdin: $(cat | wc -c)\"\necho \"offline=$EASY_OFFLINE\"\necho oops >&2\nexit ${EXIT:-0}\n"
	if err := os.WriteFile(filepath.Join(dir, "install.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var lines []string
	err := execInstaller(context.Background(), dir, []string{filepath.Join(dir, "install.sh")}, append(os.Environ(), "EASY_OFFLINE=1"), func(l string) { lines = append(lines, l) })
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(lines, "|")
	if got != "EASYJOB progress=33 step=Working|stdin: 0|offline=1|oops" {
		t.Fatalf("lines = %q", got)
	}
	err = execInstaller(context.Background(), dir, []string{filepath.Join(dir, "install.sh")}, append(os.Environ(), "EXIT=7"), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "exit status 7") {
		t.Fatalf("err = %v", err)
	}
}
