package relnode

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/release"
)

// SameVersion compares two version strings the way an operator would: a
// leading "v" does not matter.
func SameVersion(a, b string) bool {
	return strings.TrimPrefix(strings.TrimSpace(a), "v") == strings.TrimPrefix(strings.TrimSpace(b), "v") && a != "" && b != ""
}

// installerArgv is the one command an install runs, from a staged release.
func installerArgv(dir, jobID string) []string {
	return []string{filepath.Join(dir, "install.sh"), "--yes", "--upgrade", "--offline", "--job", jobID}
}

// runInstaller runs the staged release's installer, turning its progress lines
// into the job's step and progress and the rest into the log.
func (e Env) runInstaller(ctx context.Context, c *hostjob.Call, dir string) error {
	argv := installerArgv(dir, c.ID)
	env := append(os.Environ(), "EASY_OFFLINE=1", "DEBIAN_FRONTEND=noninteractive", "TERM=dumb")
	onLine := func(line string) {
		if step, pct, ok := ParseProgress(line); ok {
			c.Report(step, pct)
			return
		}
		c.Logf("%s", line)
	}
	run := e.Exec
	if run == nil {
		run = execInstaller
	}
	if err := run(ctx, dir, argv, env, onLine); err != nil {
		return coded(CodeInstall, err)
	}
	return nil
}

// ParseProgress reads "EASYJOB progress=40 step=Installing the core".
func ParseProgress(line string) (step string, pct int, ok bool) {
	rest, found := strings.CutPrefix(line, ProgressPrefix)
	if !found {
		return "", 0, false
	}
	p, s, found := strings.Cut(rest, " step=")
	if !found {
		return "", 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(p), "progress="))
	if err != nil || n < 0 || n > 100 {
		return "", 0, false
	}
	return strings.TrimSpace(s), n, true
}

func execInstaller(ctx context.Context, dir string, argv, env []string, onLine func(string)) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = nil // /dev/null: the installer never prompts
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			onLine(sc.Text())
		}
		_, _ = io.Copy(io.Discard, pr)
	}()
	err := cmd.Run()
	_ = pw.Close()
	<-done
	if err != nil {
		return fmt.Errorf("the installer failed: %w", err)
	}
	return nil
}

func (e Env) installed(ctx context.Context) string {
	if e.InstalledVersion == nil {
		return ""
	}
	v, _ := e.InstalledVersion(ctx)
	return v
}

// health is the gate after an install: nil when there is none or it passes.
func (e Env) health(ctx context.Context) error {
	if e.Health == nil {
		return nil
	}
	if err := e.Health(ctx); err != nil {
		return coded(CodeHealth, err)
	}
	return nil
}

// ---------------------------------------------------------------- release.install

func (e Env) runInstall(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[InstallArgs](c.Args)
	if err != nil {
		return nil, err
	}
	store := e.Store()
	st, err := store.State()
	if err != nil {
		return nil, err
	}
	dir, err := store.Dir(a.Version)
	if err != nil {
		return nil, coded(CodeNotFound, err)
	}
	m, err := release.ReadManifest(dir)
	if err != nil {
		return nil, coded(CodeNotFound, fmt.Errorf("release %s is not staged: %w", a.Version, err))
	}
	cur := e.installed(ctx)
	if a.ExpectCurrent != "" && !SameVersion(cur, a.ExpectCurrent) {
		return nil, coded(CodeNotInstall, fmt.Errorf("the installed version is %q, not the expected %q", cur, a.ExpectCurrent))
	}
	if err := m.CheckInstallable(e.Product, cur, a.AllowDowngrade); err != nil {
		return nil, coded(CodeNotInstall, err)
	}
	res := InstallResult{From: cur, To: a.Version}
	if a.SafetyBackup {
		if e.SafetyBackup == nil {
			return nil, coded(CodeBackup, errNoSafety)
		}
		c.Report("Safety backup", 3)
		name, err := e.SafetyBackup(ctx, c)
		if err != nil {
			return nil, coded(CodeBackup, err)
		}
		res.SafetyBackup = name
		c.Logf("safety backup %s", name)
	}
	c.Report("Installing "+a.Version, 10)
	err = e.runInstaller(ctx, c, dir)
	if err == nil {
		// What is installed must be what the manifest says: a bundle whose binaries
		// carry another version is refused rather than recorded.
		if now := e.installed(ctx); e.InstalledVersion != nil && !SameVersion(now, a.Version) {
			err = coded(CodeInstall, fmt.Errorf("the installer finished but the installed version is %q, not %s", now, a.Version))
		}
	}
	if err == nil {
		c.Report("Waiting for the new software", 96)
		err = e.health(ctx)
	}
	if err != nil {
		return nil, e.autoRollback(ctx, c, st.Installed, a.Version, err)
	}
	if err := store.MarkInstalled(a.Version); err != nil {
		return nil, err
	}
	c.Report("Done", 100)
	return json.Marshal(res)
}

// autoRollback puts the release that was installed before back when the new
// one did not install or did not come up. It returns the error to report.
func (e Env) autoRollback(ctx context.Context, c *hostjob.Call, was, tried string, cause error) error {
	if was == "" || was == tried {
		return cause
	}
	dir, err := e.Store().Dir(was)
	if err != nil {
		return cause
	}
	if _, err := release.ReadManifest(dir); err != nil {
		return cause
	}
	c.Report("Rolling back to "+was, 97)
	c.Logf("rolling back to %s: %v", was, cause)
	if rerr := e.runInstaller(ctx, c, dir); rerr != nil {
		return fmt.Errorf("%w; the rollback to %s failed too: %v", cause, was, rerr)
	}
	if rerr := e.health(ctx); rerr != nil {
		return fmt.Errorf("%w; after the rollback to %s: %v", cause, was, rerr)
	}
	return fmt.Errorf("%w; rolled back to %s", cause, was)
}

func (e Env) settleInstall(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[InstallArgs](c.Args)
	if err != nil {
		return nil, err
	}
	cur := e.installed(ctx)
	if !SameVersion(cur, a.Version) {
		return nil, fmt.Errorf("interrupted: the installed version is %q, not %s", cur, a.Version)
	}
	if err := e.Store().MarkInstalled(a.Version); err != nil {
		return nil, err
	}
	return json.Marshal(InstallResult{To: a.Version})
}

// ---------------------------------------------------------------- release.rollback

func (e Env) runRollback(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[RollbackArgs](c.Args)
	if err != nil {
		return nil, err
	}
	store := e.Store()
	target, err := store.RollbackTarget()
	if err != nil {
		return nil, coded(CodeNoPrevious, err)
	}
	if a.ToVersion != "" && !SameVersion(a.ToVersion, target) {
		return nil, coded(CodeNotInstall, fmt.Errorf("the previous release is %s, not %s", target, a.ToVersion))
	}
	dir, err := store.Dir(target)
	if err != nil {
		return nil, coded(CodeNotFound, err)
	}
	if _, err := release.ReadManifest(dir); err != nil {
		return nil, coded(CodeNotFound, fmt.Errorf("release %s is not staged: %w", target, err))
	}
	res := InstallResult{From: e.installed(ctx), To: target, RolledBack: true}
	c.Report("Reinstalling "+target, 10)
	if err := e.runInstaller(ctx, c, dir); err != nil {
		return nil, err
	}
	c.Report("Waiting for the software", 96)
	if err := e.health(ctx); err != nil {
		return nil, err
	}
	if err := store.MarkRolledBack(target); err != nil {
		return nil, err
	}
	c.Report("Done", 100)
	return json.Marshal(res)
}

func (e Env) settleRollback(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	target, err := e.Store().RollbackTarget()
	if err != nil {
		return nil, fmt.Errorf("interrupted: %w", err)
	}
	cur := e.installed(ctx)
	if !SameVersion(cur, target) {
		return nil, fmt.Errorf("interrupted: the installed version is %q, not %s", cur, target)
	}
	if err := e.Store().MarkRolledBack(target); err != nil {
		return nil, err
	}
	return json.Marshal(InstallResult{To: target, RolledBack: true})
}
