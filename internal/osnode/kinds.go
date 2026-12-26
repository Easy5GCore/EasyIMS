package osnode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

// The job kinds. The names are the contract with EasyManager.
const (
	KindUpdatesApply  = "os.updates.apply"
	KindUpdatesPolicy = "os.updates.policy"
	KindShutdown      = "os.shutdown"
	KindSwap          = "os.swap"
	KindSysctl        = "os.sysctl"
	KindAccess        = "os.access"
	KindStorageGrow   = "storage.grow"
)

// AccessConfirmWindow is how long a change of the SSH access waits for its
// confirm before it is reverted.
const AccessConfirmWindow = oscfg.DefaultConfirmWindow

// ShutdownUnit is the transient timer a shutdown job starts.
const ShutdownUnit = "easycore-shutdown"

// Env is one product's side: its names and the host it acts on.
type Env struct {
	// Product is the unit and file name prefix (easyopen5gs, easyims, easydns).
	Product string
	// StateDir is /var/lib/<product>.
	StateDir string
	// Held are the package globs the product pins (apt-mark hold).
	Held []string
	// SysctlFile is the operator's sysctl file.
	SysctlFile string
	// MgmtAddr returns the node's management address (the web UI's).
	MgmtAddr func() netip.Addr
	// Host is the machine; nil is the real one.
	Host Host
}

// Dir is where the settings and the revert snapshots are kept.
func (e Env) Dir() string { return filepath.Join(e.StateDir, "hostcfg") }

// JobsDir is the hostjob directory.
func (e Env) JobsDir() string { return filepath.Join(e.StateDir, "hostjobs") }

func (e Env) host() Host {
	if e.Host != nil {
		return e.Host
	}
	return OSHost{}
}

// The typed arguments of the kinds.
type (
	// SwapArgs is os.swap.
	SwapArgs struct {
		SizeMB int `json:"size_mb"`
	}
	// SysctlArgs is os.sysctl.
	SysctlArgs struct {
		Values map[string]string `json:"values"`
	}
	// AccessArgs is os.access.
	AccessArgs struct {
		Access Access `json:"access"`
	}
	// GrowArgs is storage.grow.
	GrowArgs struct{}
	// UpdatesArgs is os.updates.apply.
	UpdatesArgs struct {
		Scope string `json:"scope"`
	}
	// PolicyArgs is os.updates.policy.
	PolicyArgs struct {
		SecurityAuto bool `json:"security_auto"`
	}
	// ShutdownArgs is os.shutdown.
	ShutdownArgs struct {
		DelaySec int `json:"delay_sec,omitempty"`
	}
)

// Validate implements hostjob.Validator.
func (a *SwapArgs) Validate() error { return Swap{SizeMB: a.SizeMB}.Validate() }

// Validate implements hostjob.Validator.
func (a *SysctlArgs) Validate() error { return Sysctl{Values: a.Values}.Validate() }

// Validate implements hostjob.Validator.
func (a *AccessArgs) Validate() error { return a.Access.Validate() }

// Validate implements hostjob.Validator.
func (a *GrowArgs) Validate() error { return nil }

// Validate implements hostjob.Validator.
func (a *UpdatesArgs) Validate() error {
	_, err := UpdatePlan(a.Scope, nil)
	return err
}

// Validate implements hostjob.Validator.
func (a *PolicyArgs) Validate() error { return nil }

// Validate implements hostjob.Validator.
func (a *ShutdownArgs) Validate() error {
	if a.DelaySec < 0 || a.DelaySec > 600 {
		return errors.New("delay_sec is 0 to 600")
	}
	return nil
}

// Register adds the kinds to reg.
func (e Env) Register(reg *hostjob.Registry) error {
	for _, k := range []hostjob.Kind{
		{Name: KindUpdatesApply, Validate: hostjob.Typed[UpdatesArgs](), Run: e.runUpdates, Timeout: 2 * time.Hour, Detach: true,
			Settle: e.settleUpdates},
		{Name: KindUpdatesPolicy, Validate: hostjob.Typed[PolicyArgs](), Run: e.runPolicy, Timeout: time.Minute},
		{Name: KindShutdown, Validate: hostjob.Typed[ShutdownArgs](), Run: e.runShutdown, Timeout: time.Minute, Lock: hostjob.LockAll},
		{Name: KindSwap, Validate: hostjob.Typed[SwapArgs](), Run: e.runSwap, Timeout: 10 * time.Minute},
		{Name: KindSysctl, Validate: hostjob.Typed[SysctlArgs](), Run: e.runSysctl, Timeout: time.Minute, Detach: true},
		{Name: KindStorageGrow, Validate: hostjob.Typed[GrowArgs](), Run: e.runGrow, Timeout: 10 * time.Minute},
		{Name: KindAccess, Validate: hostjob.Typed[AccessArgs](), Run: e.runAccess, Timeout: 2 * time.Minute,
			Confirm: &hostjob.ConfirmSpec{Window: AccessConfirmWindow}, Revert: e.revertAccess, Commit: e.commitAccess},
	} {
		if err := reg.Register(k); err != nil {
			return err
		}
	}
	return nil
}

// NewRegistry returns a registry holding only these kinds.
func (e Env) NewRegistry() *hostjob.Registry {
	reg := hostjob.NewRegistry()
	if err := e.Register(reg); err != nil {
		panic(err) // a programming error: the kinds are static
	}
	return reg
}

// ------------------------------------------------------------- saved settings

func (e Env) saveJSON(h Host, name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return h.WriteFile(oscfg.File{Path: filepath.Join(e.Dir(), name+".json"), Mode: 0o644, Content: string(b) + "\n"})
}

// Load reads saved settings into v; it reports false when there are none.
func (e Env) Load(name string, v any) (bool, error) {
	b, err := e.host().ReadFile(filepath.Join(e.Dir(), name+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

func writeAll(h Host, files []oscfg.File) error {
	for _, f := range files {
		if err := h.WriteFile(f); err != nil {
			return err
		}
	}
	return nil
}

// ------------------------------------------------------------------- updates

// UpdatesResult is the result of os.updates.apply.
type UpdatesResult struct {
	Scope          string   `json:"scope"`
	Held           []string `json:"held,omitempty"`
	RebootRequired bool     `json:"reboot_required"`
}

func (e Env) runUpdates(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[UpdatesArgs](c.Args)
	if err != nil {
		return nil, err
	}
	h := e.host()
	held, err := h.Installed(ctx, e.Held)
	if err != nil {
		return nil, err
	}
	plan, err := UpdatePlan(a.Scope, held)
	if err != nil {
		return nil, err
	}
	for i, cmd := range plan {
		c.Report(strings.Join(cmd.Argv[:min(len(cmd.Argv), 2)], " "), 100*i/len(plan))
		out, err := h.Run(ctx, cmd)
		for _, l := range tail(out, 5) {
			c.Logf("%s", l)
		}
		if err != nil && !cmd.Soft {
			return nil, fmt.Errorf("%s: %w", cmd.Argv[0], err)
		}
	}
	_, statErr := h.ReadFile("/var/run/reboot-required")
	return json.Marshal(UpdatesResult{Scope: a.Scope, Held: held, RebootRequired: statErr == nil})
}

// settleUpdates: the unit ended without a state (the node rebooted under it).
func (e Env) settleUpdates(context.Context, *hostjob.Call) (json.RawMessage, error) {
	return nil, errors.New("the update run was interrupted; run it again (apt finishes a half-done run by itself)")
}

func tail(s string, n int) []string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return l
}

func (e Env) runPolicy(_ context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[PolicyArgs](c.Args)
	if err != nil {
		return nil, err
	}
	h := e.host()
	if err := writeAll(h, oscfg.Updates{SecurityAuto: a.SecurityAuto}.Render()); err != nil {
		return nil, err
	}
	return nil, e.saveJSON(h, "updates", a)
}

// ------------------------------------------------------------------ shutdown

func (e Env) runShutdown(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[ShutdownArgs](c.Args)
	if err != nil {
		return nil, err
	}
	delay := a.DelaySec
	if delay == 0 {
		delay = 5
	}
	_, err = e.host().Run(ctx, Cmd{Argv: PowerCommand(oscfg.Shutdown, ShutdownUnit, delay)})
	return nil, err
}

// ---------------------------------------------------------------------- swap

func (e Env) runSwap(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[SwapArgs](c.Args)
	if err != nil {
		return nil, err
	}
	h := e.host()
	files, err := Swap(a).Render()
	if err != nil {
		return nil, err
	}
	// Off first, whatever the new size is: a swap file cannot be resized in use.
	_, _ = h.Run(ctx, Cmd{Argv: []string{"systemctl", "disable", "--now", SwapUnit}})
	if a.SizeMB > 0 {
		free, err := h.FreeBytes(filepath.Dir(SwapPath))
		if err != nil {
			return nil, err
		}
		if need := int64(a.SizeMB) << 20; free < need+(1<<30) {
			return nil, fmt.Errorf("the swap file needs %d MiB and the disk keeps 1 GiB free: only %d MiB is free", a.SizeMB, free>>20)
		}
		_ = h.Remove(SwapPath)
		for _, cmd := range []Cmd{
			{Argv: []string{"fallocate", "-l", fmt.Sprintf("%dM", a.SizeMB), SwapPath}},
			{Argv: []string{"chmod", "600", SwapPath}},
			{Argv: []string{"mkswap", SwapPath}},
		} {
			if out, err := h.Run(ctx, cmd); err != nil {
				_ = h.Remove(SwapPath)
				return nil, fmt.Errorf("%s: %w (%s)", cmd.Argv[0], err, strings.TrimSpace(out))
			}
		}
		if err := writeAll(h, files); err != nil {
			return nil, err
		}
		_, _ = h.Run(ctx, Cmd{Argv: []string{"systemctl", "daemon-reload"}})
		if out, err := h.Run(ctx, Cmd{Argv: []string{"systemctl", "enable", "--now", SwapUnit}}); err != nil {
			return nil, fmt.Errorf("starting the swap: %w (%s)", err, strings.TrimSpace(out))
		}
	} else {
		_ = h.Remove(PathSwapUnit)
		_ = h.Remove(SwapPath)
		_, _ = h.Run(ctx, Cmd{Argv: []string{"systemctl", "daemon-reload"}})
	}
	return nil, e.saveJSON(h, "swap", a)
}

// -------------------------------------------------------------------- sysctl

func (e Env) runSysctl(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[SysctlArgs](c.Args)
	if err != nil {
		return nil, err
	}
	h := e.host()
	files, err := Sysctl(a).Render(e.SysctlFile)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		if err := h.Remove(e.SysctlFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	} else if err := writeAll(h, files); err != nil {
		return nil, err
	}
	// --system reads every sysctl.d file in order, so the operator's file (95) wins over the plan's (90).
	if out, err := h.Run(ctx, Cmd{Argv: []string{"sysctl", "--system"}}); err != nil {
		return nil, fmt.Errorf("sysctl --system: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil, e.saveJSON(h, "sysctl", a)
}

// ------------------------------------------------------------------- storage

func (e Env) runGrow(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	h := e.host()
	tree, err := h.Lsblk(ctx)
	if err != nil {
		return nil, err
	}
	plan, err := GrowPlan(tree)
	if err != nil {
		return nil, err
	}
	for i, cmd := range plan {
		c.Report(cmd.Argv[0], 100*i/len(plan))
		out, err := h.Run(ctx, cmd)
		// growpart exits 1 with NOCHANGE when the partition already fills the disk: not a failure.
		if err != nil && cmd.Argv[0] == "growpart" && strings.Contains(out, "NOCHANGE") {
			c.Logf("growpart: nothing to grow")
			continue
		}
		if err != nil && !cmd.Soft {
			return nil, fmt.Errorf("%s: %w (%s)", cmd.Argv[0], err, strings.TrimSpace(out))
		}
	}
	return nil, nil
}

// -------------------------------------------------------------------- access

// accessSnapshot is what os.access saves before it changes anything.
type accessSnapshot struct {
	Files   map[string]*string `json:"files"` // path -> previous content; nil: did not exist
	Enabled bool               `json:"enabled"`
	Saved   bool               `json:"saved"` // the saved settings existed
	Access  Access             `json:"access"`
}

func (e Env) snapshotPath() string { return filepath.Join(e.Dir(), "access.before.json") }

// DefaultAccess is what a node reports before anyone sets it.
func DefaultAccess() Access {
	return Access{SSH: SSHAccess{Enabled: true, Listen: "mgmt", PasswordAuth: false, AllowFrom: []string{}}, BreakGlassKeys: []BreakGlassKey{}}
}

func (e Env) accessFiles(a Access, now time.Time) ([]oscfg.File, error) {
	var mgmt netip.Addr
	if e.MgmtAddr != nil {
		mgmt = e.MgmtAddr()
	}
	return a.Render(mgmt, now)
}

func (e Env) runAccess(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[AccessArgs](c.Args)
	if err != nil {
		return nil, err
	}
	h := e.host()
	for _, k := range a.Access.BreakGlassKeys {
		if err := h.LookupUser(k.User); err != nil {
			return nil, fmt.Errorf("break-glass key for %s: %w", k.User, err)
		}
	}
	files, err := e.accessFiles(a.Access, h.Now())
	if err != nil {
		return nil, err
	}
	prev := DefaultAccess()
	had, err := e.Load("access", &prev)
	if err != nil {
		return nil, err
	}
	snap := accessSnapshot{Files: map[string]*string{}, Enabled: prev.SSH.Enabled, Saved: had, Access: prev}
	paths := []string{PathSSHD, PathSSHSocket}
	for _, k := range prev.BreakGlassKeys {
		paths = append(paths, DirAuthorized+"/"+k.User)
	}
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	for _, p := range paths {
		if _, done := snap.Files[p]; done {
			continue
		}
		b, err := h.ReadFile(p)
		switch {
		case err == nil:
			s := string(b)
			snap.Files[p] = &s
		case errors.Is(err, os.ErrNotExist):
			snap.Files[p] = nil
		default:
			return nil, err
		}
	}
	if !had {
		// Never set before: the daemon's own state is the starting point.
		out, _ := h.Run(ctx, Cmd{Argv: []string{"systemctl", "is-enabled", "ssh.service"}, Soft: true})
		snap.Enabled = strings.TrimSpace(out) != "disabled"
	}
	sb, _ := json.Marshal(snap)
	if err := h.WriteFile(oscfg.File{Path: e.snapshotPath(), Mode: 0o600, Content: string(sb)}); err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, f := range files {
		want[f.Path] = true
	}
	for p := range snap.Files {
		if strings.HasPrefix(p, DirAuthorized+"/") && !want[p] {
			_ = h.Remove(p) // a user's key file that is no longer wanted
		}
	}
	if err := writeAll(h, files); err != nil {
		return nil, err
	}
	if err := e.applySSH(ctx, h, a.Access.SSH.Enabled, true); err != nil {
		return nil, err
	}
	return nil, e.saveJSON(h, "access", a.Access)
}

// applySSH makes the daemon pick up the files, or stops it.
func (e Env) applySSH(ctx context.Context, h Host, enabled, validate bool) error {
	steps := []Cmd{{Argv: []string{"systemctl", "daemon-reload"}}}
	if enabled {
		steps = append(steps,
			Cmd{Argv: []string{"sshd", "-t"}, Soft: !validate},
			Cmd{Argv: []string{"systemctl", "enable", "ssh.service"}, Soft: true},
			Cmd{Argv: []string{"systemctl", "restart", "ssh.socket"}, Soft: true}, // no socket on a host that starts sshd directly
			Cmd{Argv: []string{"systemctl", "restart", "ssh.service"}})
	} else {
		steps = append(steps, Cmd{Argv: []string{"systemctl", "disable", "--now", "ssh.socket", "ssh.service"}})
	}
	for _, cmd := range steps {
		if out, err := h.Run(ctx, cmd); err != nil && !cmd.Soft {
			return fmt.Errorf("%s: %w (%s)", strings.Join(cmd.Argv, " "), err, strings.TrimSpace(out))
		}
	}
	return nil
}

// revertAccess puts the files, and the daemon's state, back. It works after a
// crash in the middle of runAccess (the snapshot is written first) and when
// run twice.
func (e Env) revertAccess(ctx context.Context, c *hostjob.Call) error {
	h := e.host()
	b, err := h.ReadFile(e.snapshotPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil // nothing was changed
	}
	if err != nil {
		return err
	}
	var snap accessSnapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		return err
	}
	for p, old := range snap.Files {
		if old == nil {
			if err := h.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if err := h.WriteFile(oscfg.File{Path: p, Mode: 0o644, Content: *old}); err != nil {
			return err
		}
	}
	if snap.Saved {
		if err := e.saveJSON(h, "access", snap.Access); err != nil {
			return err
		}
	} else {
		_ = h.Remove(filepath.Join(e.Dir(), "access.json"))
	}
	if err := e.applySSH(ctx, h, snap.Enabled, false); err != nil {
		return err
	}
	_ = h.Remove(e.snapshotPath())
	c.Logf("the SSH access was put back as it was")
	return nil
}

func (e Env) commitAccess(_ context.Context, _ *hostjob.Call) error {
	if err := e.host().Remove(e.snapshotPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// PruneExpiredKeys removes the break-glass keys whose time has passed: the
// agent calls it about once a minute. It reports whether it changed anything.
func (e Env) PruneExpiredKeys(_ context.Context) (bool, error) {
	h := e.host()
	var a Access
	ok, err := e.Load("access", &a)
	if err != nil || !ok {
		return false, err
	}
	now := h.Now()
	exp := a.NextExpiry()
	if exp.IsZero() || exp.After(now) {
		return false, nil
	}
	a.BreakGlassKeys = a.Live(now)
	files, err := e.accessFiles(a, now)
	if err != nil {
		return false, err
	}
	want := map[string]bool{}
	for _, f := range files {
		want[f.Path] = true
	}
	old, _ := h.ReadDir(DirAuthorized)
	for _, n := range old {
		if p := DirAuthorized + "/" + n; !want[p] {
			_ = h.Remove(p)
		}
	}
	if err := writeAll(h, files); err != nil {
		return false, err
	}
	// The daemon reads the key files at each login: no restart needed.
	return true, e.saveJSON(h, "access", a)
}
