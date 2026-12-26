package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/sys/unix"

	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/osnode"
)

// The OS settings of the node that have no page of their own elsewhere: swap,
// kernel parameters, SSH access, disk growth, the OS update run and policy,
// shutdown and the jobs behind them. Every change is a root job of the
// hostjob runner (package osnode); the answer is 202 with the job, whose state
// is read from the job files (so a standby serves it too). A change that can
// cut the way in (SSH access) is confirmable: it reverts by itself unless
// POST /system/os-jobs/{id}/confirm comes within the window.

// OSJob is a root job of the node, as the API shows it.
type OSJob struct {
	JobID           string         `json:"job_id"`
	Kind            string         `json:"kind" doc:"os.swap, os.sysctl, os.access, os.updates.apply, os.updates.policy, os.shutdown or storage.grow."`
	State           string         `json:"state" enum:"queued,running,awaiting_confirm,succeeded,failed,reverted,canceled"`
	Step            string         `json:"step,omitempty"`
	Progress        int            `json:"progress" doc:"0 to 100."`
	LogTail         []string       `json:"log_tail,omitempty"`
	Result          map[string]any `json:"result,omitempty"`
	Error           string         `json:"error,omitempty"`
	ConfirmDeadline *time.Time     `json:"confirm_deadline,omitempty" doc:"awaiting_confirm: confirm before this time or the change is reverted."`
	Started         *time.Time     `json:"started,omitempty"`
	Finished        *time.Time     `json:"finished,omitempty"`
	Actor           ReleaseActor   `json:"actor"`
}

func osJobOf(j *hostjob.Job) OSJob {
	o := OSJob{JobID: j.Request.ID, Kind: j.Request.Kind, State: string(j.State.Status), Step: j.State.Step, Progress: j.State.Progress,
		LogTail: j.State.LogTail, Error: j.State.Error, ConfirmDeadline: j.State.ConfirmDeadline, Started: j.State.Started, Finished: j.State.Finished,
		Actor: ReleaseActor{Type: j.Request.Actor.Type, ID: j.Request.Actor.ID, Via: j.Request.Actor.Via}}
	if len(j.State.Result) > 0 {
		_ = json.Unmarshal(j.State.Result, &o.Result)
	}
	return o
}

func (s *Server) osnode() (*osnode.Manager, error) {
	if s.d.OSNode == nil {
		return nil, problem(http.StatusServiceUnavailable, "os.unavailable", "the OS settings are not configured on this node")
	}
	return s.d.OSNode, nil
}

// osErr maps a hostjob error to a problem.
func (s *Server) osErr(err error) error {
	switch {
	case errors.Is(err, hostjob.ErrConflict), errors.Is(err, hostjob.ErrBusy):
		return problem(http.StatusConflict, "os.busy", "another root job is running on this node: wait for it (GET /system/os-jobs)")
	case errors.Is(err, hostjob.ErrInvalid), errors.Is(err, hostjob.ErrUnknownKind):
		return problem(http.StatusUnprocessableEntity, "os.invalid", err.Error())
	case errors.Is(err, hostjob.ErrNotFound):
		return problem(http.StatusNotFound, "os.no_job", "there is no such job")
	case errors.Is(err, hostjob.ErrState), errors.Is(err, hostjob.ErrNotCancelable), errors.Is(err, hostjob.ErrExpired):
		return problem(http.StatusConflict, "os.job_state", err.Error())
	}
	return s.internal(err)
}

// submitOS queues a job, waits a few seconds for it to get going (so a
// validation error or a quick change is in the answer) and audits it.
func (s *Server) submitOS(ctx context.Context, kind string, args any, idem, action, target string, details map[string]any) (*OSJob, error) {
	m, err := s.osnode()
	if err != nil {
		return nil, err
	}
	j, err := m.Submit(ctx, kind, args, releaseActor(ctx), idem)
	if err == nil {
		wctx, cancel := context.WithTimeout(ctx, s.osWait())
		defer cancel()
		if w, werr := m.Wait(wctx, j.Request.ID, 100*time.Millisecond); w != nil && (werr == nil || errors.Is(werr, context.DeadlineExceeded)) {
			j = w
		}
		if details == nil {
			details = map[string]any{}
		}
		details["job_id"] = j.Request.ID
	}
	s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "host", TargetID: target, Result: resultOf(err), Error: errText(err), Details: details})
	if err != nil {
		return nil, s.osErr(err)
	}
	o := osJobOf(j)
	return &o, nil
}

// osWait is how long a request waits for its job before it answers 202.
func (s *Server) osWait() time.Duration {
	if s.osWaitFor > 0 {
		return s.osWaitFor
	}
	return 8 * time.Second
}

// ---------------------------------------------------------------- the power gate

// powerHA is the part of the HA controller the power actions use.
type powerHA interface {
	Role() hactl.Role
	Switchover(ctx context.Context) (hactl.SwitchoverResult, error)
}

func (s *Server) powerCtl() powerHA {
	if s.power != nil {
		return s.power
	}
	return s.d.HA
}

// powerRole is this node's place in its pair, for oscfg.CheckPower.
func (s *Server) powerRole() oscfg.Role {
	if s.standby {
		return oscfg.RoleStandby
	}
	r := s.powerCtl().Role()
	switch {
	case !r.Paired:
		return oscfg.RoleSingle
	case r.Role == "standby":
		return oscfg.RoleStandby
	}
	return oscfg.RoleActive // active, or unknown (a stale status is not a reason to cut the service)
}

// PowerBody is what reboot and shutdown take beyond the acknowledgement.
type PowerBody struct {
	Acknowledge bool   `json:"acknowledge" doc:"Must be true: confirms you know every active call ends, every phone must register again, and the web UI is unavailable until the node is back."`
	Reason      string `json:"reason,omitempty" doc:"Recorded in the audit log." maxLength:"200"`
	SwitchFirst bool   `json:"switch_first,omitempty" doc:"On the ACTIVE node of a pair: switch over first, wait until the peer is active, then act. A single node has no peer to hand over to (422)."`
	Force       bool   `json:"force,omitempty" doc:"On the ACTIVE node of a pair, act without switching over first: the service is down until the standby takes over. Ignored with switch_first."`
}

// prepPower applies the power policy and, when asked, switches the pair over
// first. It returns what it did, for the answer and the audit.
func (s *Server) prepPower(ctx context.Context, action string, b PowerBody) (oscfg.PowerDecision, error) {
	dec, err := oscfg.CheckPower(s.powerRole(), oscfg.PowerRequest{Action: action, SwitchFirst: b.SwitchFirst, Force: b.Force})
	if err != nil {
		code := "power.active_node"
		if !errors.Is(err, oscfg.ErrActiveNeedsSwitch) {
			code = "power.no_peer"
		}
		return dec, problem(http.StatusConflict, code, err.Error())
	}
	if !dec.SwitchOverFirst {
		return dec, nil
	}
	ha := s.powerCtl()
	if r := ha.Role(); r.PeerLost {
		return dec, problem(http.StatusConflict, "power.peer_down", "the peer is not reachable: a switchover would leave no active node. Use force to act anyway")
	}
	if _, err := ha.Switchover(ctx); err != nil {
		return dec, problem(http.StatusConflict, "power.switchover_failed", "the switchover was refused, so nothing was done: "+err.Error())
	}
	wait, every := s.switchWait, s.switchPoll
	if wait <= 0 {
		wait = 3 * time.Minute
	}
	if every <= 0 {
		every = time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		if ha.Role().Role == "standby" {
			return dec, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return dec, problem(http.StatusConflict, "power.switchover_timeout", "the peer did not become active within "+wait.String()+": nothing was done")
		}
		select {
		case <-ctx.Done():
		case <-time.After(every):
		}
	}
}

// ---------------------------------------------------------------- state readers

// StorageFS is one file system the node's data lives on.
type StorageFS struct {
	Mount string `json:"mount"`
	Total uint64 `json:"total_bytes"`
	Free  uint64 `json:"free_bytes"`
}

// StorageInfo is GET /system/storage.
type StorageInfo struct {
	Filesystems []StorageFS    `json:"filesystems"`
	Disks       []osnode.Block `json:"disks" doc:"lsblk's tree: disks, partitions, LVM volumes."`
	GrowPlan    []string       `json:"grow_plan" doc:"The commands POST /system/storage/grow would run, in order; empty with grow_error when the layout is not supported."`
	GrowError   string         `json:"grow_error,omitempty"`
	LastGrow    *OSJob         `json:"last_grow,omitempty"`
	Note        string         `json:"note" doc:"Resize the virtual disk first (EasyManager does that through the hypervisor), then grow."`
}

// SwapInfo is GET /system/swap.
type SwapInfo struct {
	SizeMB  int  `json:"size_mb" doc:"The configured size; 0: no swap."`
	Active  bool `json:"active" doc:"The kernel is using the node's swap file."`
	UsedMB  int  `json:"used_mb"`
	TotalMB int  `json:"total_mb"`
}

// SysctlInfo is GET /system/sysctl.
type SysctlInfo struct {
	Values    map[string]string `json:"values" doc:"The operator's overrides."`
	Effective map[string]string `json:"effective" doc:"The kernel's value of each override right now."`
	Allowed   []string          `json:"allowed_prefixes" doc:"Keys an operator may set."`
	Denied    map[string]string `json:"denied" doc:"Keys the network plan owns, with the reason."`
}

// AccessInfo is GET /system/access.
type AccessInfo struct {
	SSH            osnode.SSHAccess       `json:"ssh"`
	BreakGlassKeys []osnode.BreakGlassKey `json:"break_glass_keys" doc:"Public keys of local users, for emergencies. Each may expire; an expired key is removed by the node itself."`
	MgmtAddress    string                 `json:"mgmt_address,omitempty" doc:"The address listen=mgmt resolves to."`
	NextExpiry     *time.Time             `json:"next_expiry,omitempty"`
	Pending        *OSJob                 `json:"pending,omitempty" doc:"A change waiting for its confirm."`
}

// UpdatePolicy is GET and PUT /system/os-updates/policy.
type UpdatePolicy struct {
	SecurityAuto bool `json:"security_auto" doc:"Install Ubuntu security updates by themselves (default on). A reboot is never automatic, and the product's own packages stay held."`
}

func statfs(mount string) (StorageFS, bool) {
	var st unix.Statfs_t
	if unix.Statfs(mount, &st) != nil {
		return StorageFS{}, false
	}
	bs := uint64(st.Bsize)
	return StorageFS{Mount: mount, Total: st.Blocks * bs, Free: st.Bavail * bs}, true
}

func swapStatus() (active bool, usedMB, totalMB int) {
	f, err := os.Open("/proc/swaps")
	if err != nil {
		return false, 0, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) >= 4 && fs[0] == osnode.SwapPath {
			var total, used int
			_, _ = fmt.Sscan(fs[2], &total)
			_, _ = fmt.Sscan(fs[3], &used)
			return true, used / 1024, total / 1024
		}
	}
	return false, 0, 0
}

func sysctlValue(key string) string {
	b, err := os.ReadFile(filepath.Join("/proc/sys", strings.ReplaceAll(key, ".", "/")))
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(string(b)), " ")
}

// lastOSJob is the newest job of a kind, nil when there is none.
func (s *Server) lastOSJob(m interface {
	Recent(int) ([]hostjob.Job, error)
}, kinds ...string) *OSJob {
	js, err := m.Recent(50)
	if err != nil {
		return nil
	}
	for _, j := range js {
		for _, k := range kinds {
			if j.Request.Kind == k {
				o := osJobOf(&j)
				return &o
			}
		}
	}
	return nil
}

type jobPath struct {
	ID string `path:"id" maxLength:"26" doc:"A job id from a 202 answer."`
}

// ---------------------------------------------------------------- registration

type osAccepted struct {
	Body OSJob
}

func (s *Server) registerOSNode() {
	tags := []string{"system"}
	type idemIn struct {
		IdempotencyKey string `header:"Idempotency-Key" required:"false" maxLength:"128" doc:"A retried call with the same key returns the first job."`
	}

	// ------------------------------------------------------------- storage
	huma.Register(s.api, huma.Operation{OperationID: "getOSStorage", Method: http.MethodGet, Path: "/system/storage", Tags: tags,
		Summary: "Disks, file systems and what growing the root file system would do",
		Description: "The file systems that hold the node's data (/, /var/lib, /var/log), lsblk's tree, and the commands POST /system/storage/grow would run " +
			"(growpart, then pvresize and lvextend on LVM, then the file system's own resize). Works on a standby with the owner token. Needs system.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body StorageInfo }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			out := StorageInfo{Filesystems: []StorageFS{}, Disks: []osnode.Block{}, GrowPlan: []string{},
				Note: "Resize the virtual disk first (EasyManager does that through the hypervisor), then grow."}
			seen := map[uint64]bool{}
			for _, m := range []string{"/", "/var/lib", "/var/log"} {
				if f, ok := statfs(m); ok && !seen[f.Total<<20^f.Free] {
					seen[f.Total<<20^f.Free] = true
					out.Filesystems = append(out.Filesystems, f)
				}
			}
			var host osnode.Host = osnode.OSHost{}
			if s.d.OSNode != nil && s.d.OSNode.Env.Host != nil {
				host = s.d.OSNode.Env.Host
			}
			if tree, err := host.Lsblk(ctx); err != nil {
				out.GrowError = err.Error()
			} else {
				out.Disks = tree
				if plan, err := osnode.GrowPlan(tree); err != nil {
					out.GrowError = err.Error()
				} else {
					for _, c := range plan {
						out.GrowPlan = append(out.GrowPlan, strings.Join(c.Argv, " "))
					}
				}
			}
			if s.d.OSNode != nil {
				out.LastGrow = s.lastOSJob(s.d.OSNode, osnode.KindStorageGrow)
			}
			return &struct{ Body StorageInfo }{Body: out}, nil
		})

	type growIn struct {
		idemIn
		Body struct {
			Acknowledge bool `json:"acknowledge" doc:"Must be true: the partition table of the root disk is changed."`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "growStorage", Method: http.MethodPost, Path: "/system/storage/grow", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Grow the root file system into the disk's free space (a job)",
		Description: "Runs the root job storage.grow: growpart on the partition that holds /, then pvresize and lvextend on LVM, then resize2fs, xfs_growfs or btrfs resize. " +
			"Resize the virtual disk first. Nothing happens when the partition already fills the disk. A layout that is not plain partition, LVM, ext4/xfs/btrfs (RAID, encryption) is refused. " +
			"Audited as os.storage.grow. Needs system.write; works on a standby with the owner token."},
		func(ctx context.Context, in *growIn) (*osAccepted, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if !in.Body.Acknowledge {
				return nil, huma.Error422UnprocessableEntity("acknowledge must be true: the partition table of the root disk is changed")
			}
			j, err := s.submitOS(ctx, osnode.KindStorageGrow, osnode.GrowArgs{}, in.IdempotencyKey, "os.storage.grow", "storage", nil)
			if err != nil {
				return nil, err
			}
			return &osAccepted{Body: *j}, nil
		})

	// ---------------------------------------------------------------- swap
	huma.Register(s.api, huma.Operation{OperationID: "getSwap", Method: http.MethodGet, Path: "/system/swap", Tags: tags,
		Summary: "The swap file",
		Description: "The configured size and whether the kernel uses the node's swap file (/easycore.swapfile, a systemd swap unit). Off by default. " +
			"Works on a standby with the owner token. Needs system.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body SwapInfo }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			var a osnode.SwapArgs
			if s.d.OSNode != nil {
				_, _ = s.d.OSNode.Env.Load("swap", &a)
			}
			act, used, total := swapStatus()
			return &struct{ Body SwapInfo }{Body: SwapInfo{SizeMB: a.SizeMB, Active: act, UsedMB: used, TotalMB: total}}, nil
		})
	type swapIn struct {
		idemIn
		Body osnode.Swap
	}
	huma.Register(s.api, huma.Operation{OperationID: "putSwap", Method: http.MethodPut, Path: "/system/swap", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Set the swap file size (a job)",
		Description: "size_mb 0 removes the swap; otherwise 128 to 131072 MiB. The root job os.swap switches the old file off, makes the new one (fallocate, mkswap) and starts a swap unit; " +
			"it refuses a size that would leave less than 1 GiB free. Audited as os.swap. Needs system.write; works on a standby with the owner token."},
		func(ctx context.Context, in *swapIn) (*osAccepted, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if err := in.Body.Validate(); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			j, err := s.submitOS(ctx, osnode.KindSwap, osnode.SwapArgs{SizeMB: in.Body.SizeMB}, in.IdempotencyKey, "os.swap", "swap", map[string]any{"size_mb": in.Body.SizeMB})
			if err != nil {
				return nil, err
			}
			return &osAccepted{Body: *j}, nil
		})

	// -------------------------------------------------------------- sysctl
	huma.Register(s.api, huma.Operation{OperationID: "getSysctl", Method: http.MethodGet, Path: "/system/sysctl", Tags: tags,
		Summary: "The operator's kernel parameter overrides",
		Description: "The overrides in the operator's sysctl file (it loads after the plan's own), the kernel's value of each now, the key prefixes that may be set and the keys the network plan owns. " +
			"The kernel command line and isolcpus are not settable here. Works on a standby with the owner token. Needs system.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body SysctlInfo }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			var a osnode.SysctlArgs
			if s.d.OSNode != nil {
				_, _ = s.d.OSNode.Env.Load("sysctl", &a)
			}
			out := SysctlInfo{Values: map[string]string{}, Effective: map[string]string{}, Allowed: osnode.SysctlAllowed, Denied: osnode.SysctlDenied}
			for k, v := range a.Values {
				out.Values[k] = v
				out.Effective[k] = sysctlValue(k)
			}
			return &struct{ Body SysctlInfo }{Body: out}, nil
		})
	type sysctlIn struct {
		idemIn
		Body osnode.Sysctl
	}
	huma.Register(s.api, huma.Operation{OperationID: "putSysctl", Method: http.MethodPut, Path: "/system/sysctl", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Replace the kernel parameter overrides (a job)",
		Description: "The whole list of overrides: what is not in it is no longer overridden (the kernel keeps the value it has until the next boot). Keys are checked against an allow-list (net.*, vm.*, fs.file-max, fs.nr_open, fs.inotify.*, kernel.pid_max, kernel.threads-max) " +
			"and the keys the network plan owns (forwarding, rp_filter) are refused. The root job os.sysctl writes the operator's file and runs `sysctl --system`. Audited as os.sysctl. Needs system.write; works on a standby with the owner token."},
		func(ctx context.Context, in *sysctlIn) (*osAccepted, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if err := in.Body.Validate(); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			keys := make([]string, 0, len(in.Body.Values))
			for k := range in.Body.Values {
				keys = append(keys, k)
			}
			j, err := s.submitOS(ctx, osnode.KindSysctl, osnode.SysctlArgs{Values: in.Body.Values}, in.IdempotencyKey, "os.sysctl", "sysctl", map[string]any{"keys": keys})
			if err != nil {
				return nil, err
			}
			return &osAccepted{Body: *j}, nil
		})

	// -------------------------------------------------------------- access
	huma.Register(s.api, huma.Operation{OperationID: "getAccess", Method: http.MethodGet, Path: "/system/access", Tags: tags,
		Summary: "SSH access: whether it is on, where it listens, who may log in",
		Description: "The SSH daemon's settings (enabled, listen mgmt/all/address, password login, allowed source networks) and the break-glass keys of local users. " +
			"A node nobody has set reports the defaults (on, management address, keys only); a change is made by PUT. pending is a change waiting for its confirm. " +
			"Works on a standby with the owner token. Needs system.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body AccessInfo }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			a := osnode.DefaultAccess()
			out := AccessInfo{}
			if s.d.OSNode != nil {
				_, _ = s.d.OSNode.Env.Load("access", &a)
				if s.d.OSNode.Env.MgmtAddr != nil {
					if m := s.d.OSNode.Env.MgmtAddr(); m.IsValid() {
						out.MgmtAddress = m.String()
					}
				}
				if p := s.lastOSJob(s.d.OSNode, osnode.KindAccess); p != nil && p.State == string(hostjob.AwaitingConfirm) {
					out.Pending = p
				}
			}
			if a.SSH.AllowFrom == nil {
				a.SSH.AllowFrom = []string{}
			}
			if a.BreakGlassKeys == nil {
				a.BreakGlassKeys = []osnode.BreakGlassKey{}
			}
			out.SSH, out.BreakGlassKeys = a.SSH, a.BreakGlassKeys
			if t := a.NextExpiry(); !t.IsZero() {
				out.NextExpiry = &t
			}
			return &struct{ Body AccessInfo }{Body: out}, nil
		})
	type accessIn struct {
		idemIn
		Body osnode.Access
	}
	huma.Register(s.api, huma.Operation{OperationID: "putAccess", Method: http.MethodPut, Path: "/system/access", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Set the SSH access (a job with a confirm window)",
		Description: "The root job os.access writes the sshd drop-in (root never logs in; password login off unless allowed; listen address; allowed sources), the ssh.socket drop-in and the break-glass key files, " +
			"then restarts or stops the daemon. A change can cut the way into the shell, so it waits for POST /system/os-jobs/{id}/confirm for " + oscfg.DefaultConfirmWindow.String() +
			" (the state is awaiting_confirm, with confirm_deadline) and reverts by itself if the confirm does not come, or if the node reboots first. " +
			"Keys of a user the node does not have are refused; a key with `expires` is removed by the node when its time passes. Audited as os.access. Needs system.write; works on a standby with the owner token."},
		func(ctx context.Context, in *accessIn) (*osAccepted, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if err := in.Body.Validate(); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			d := map[string]any{"enabled": in.Body.SSH.Enabled, "listen": in.Body.SSH.Listen, "password_auth": in.Body.SSH.PasswordAuth,
				"allow_from": in.Body.SSH.AllowFrom, "break_glass_keys": len(in.Body.BreakGlassKeys)}
			j, err := s.submitOS(ctx, osnode.KindAccess, osnode.AccessArgs{Access: in.Body}, in.IdempotencyKey, "os.access", "ssh", d)
			if err != nil {
				return nil, err
			}
			return &osAccepted{Body: *j}, nil
		})

	// ---------------------------------------------------------- OS updates
	huma.Register(s.api, huma.Operation{OperationID: "getOSUpdatePolicy", Method: http.MethodGet, Path: "/system/os-updates/policy", Tags: tags,
		Summary: "The automatic update policy",
		Description: "Whether Ubuntu security updates install by themselves. A reboot is never automatic and needrestart only lists the services on old libraries. " +
			"Works on a standby with the owner token. Needs system.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body UpdatePolicy }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			p := osnode.PolicyArgs{SecurityAuto: true}
			if s.d.OSNode != nil {
				_, _ = s.d.OSNode.Env.Load("updates", &p)
			}
			return &struct{ Body UpdatePolicy }{Body: UpdatePolicy{SecurityAuto: p.SecurityAuto}}, nil
		})
	type policyIn struct {
		idemIn
		Body UpdatePolicy
	}
	huma.Register(s.api, huma.Operation{OperationID: "putOSUpdatePolicy", Method: http.MethodPut, Path: "/system/os-updates/policy", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary:     "Set the automatic update policy (a job)",
		Description: "Writes the unattended-upgrades and needrestart files (root job os.updates.policy). Audited as os.updates.policy. Needs system.write; works on a standby with the owner token."},
		func(ctx context.Context, in *policyIn) (*osAccepted, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			j, err := s.submitOS(ctx, osnode.KindUpdatesPolicy, osnode.PolicyArgs{SecurityAuto: in.Body.SecurityAuto}, in.IdempotencyKey, "os.updates.policy", "updates",
				map[string]any{"security_auto": in.Body.SecurityAuto})
			if err != nil {
				return nil, err
			}
			return &osAccepted{Body: *j}, nil
		})
	type applyIn struct {
		idemIn
		Body struct {
			Scope       string `json:"scope" enum:"security,all" doc:"security: the Ubuntu security pocket only (unattended-upgrade); all: every package update (dist-upgrade)."`
			Acknowledge bool   `json:"acknowledge" doc:"Must be true: updated libraries need the services restarted, and a new kernel needs a reboot, both of which drop the phones."`
			Reason      string `json:"reason,omitempty" maxLength:"200" doc:"Recorded in the audit log."`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "applyOSUpdates", Method: http.MethodPost, Path: "/system/os-updates/apply", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Install OS updates now (a detached job)",
		Description: "Runs the root job os.updates.apply in its own unit: `apt-get update`, then unattended-upgrade (scope security) or `apt-get dist-upgrade` (scope all), non-interactively and keeping the node's own config files (--force-confold). " +
			"The packages the product pins (the database, FRR, Kamailio, BIND, depending on the node) are held first, so an update cannot break them. Nothing is restarted and the node is never rebooted: GET /system/os-updates lists the services on old libraries and whether a reboot is due, " +
			"and EasyManager reboots the pair one node after the other. Audited as os.updates.apply. Needs system.write; works on a standby with the owner token."},
		func(ctx context.Context, in *applyIn) (*osAccepted, error) {
			if _, err := require(ctx, auth.PermSystemWrite); err != nil {
				return nil, err
			}
			if !in.Body.Acknowledge {
				return nil, huma.Error422UnprocessableEntity("acknowledge must be true")
			}
			if _, err := osnode.UpdatePlan(in.Body.Scope, nil); err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			j, err := s.submitOS(ctx, osnode.KindUpdatesApply, osnode.UpdatesArgs{Scope: in.Body.Scope}, in.IdempotencyKey, "os.updates.apply", "updates",
				map[string]any{"scope": in.Body.Scope, "reason": in.Body.Reason})
			if err != nil {
				return nil, err
			}
			return &osAccepted{Body: *j}, nil
		})

	// ------------------------------------------------------------ shutdown
	type shutdownIn struct {
		idemIn
		Body PowerBody
	}
	type shutdownOut struct {
		Body struct {
			Job            OSJob  `json:"job"`
			SwitchedFirst  bool   `json:"switched_first" doc:"The pair was switched over before the shutdown."`
			ShutdownInSecs int    `json:"shutdown_in_seconds"`
			PowerOnWith    string `json:"power_on_with" doc:"Only the hypervisor can start the node again."`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "shutdownHost", Method: http.MethodPost, Path: "/system/shutdown", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Power the host off (scheduled five seconds out)",
		Description: "Like reboot, but the node stays off: only the hypervisor (EasyManager's provider) can start it again. On the ACTIVE node of a pair the call is refused (409 power.active_node) unless switch_first (switch over, wait until the peer is active, then shut down) or force is set; " +
			"switch_first on a single node is refused (422-style 409 power.no_peer). acknowledge must be true. Audited as os.shutdown. Needs system.power (admin role only); works on a standby with the owner token."},
		func(ctx context.Context, in *shutdownIn) (*shutdownOut, error) {
			if _, err := require(ctx, auth.PermSystemPower); err != nil {
				return nil, err
			}
			if !in.Body.Acknowledge {
				return nil, huma.Error422UnprocessableEntity("acknowledge must be true: the node stays off until the hypervisor starts it")
			}
			d := map[string]any{"reason": in.Body.Reason, "switch_first": in.Body.SwitchFirst, "force": in.Body.Force}
			dec, err := s.prepPower(ctx, oscfg.Shutdown, in.Body)
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "os.shutdown", TargetType: "host", Result: audit.ResultDenied, Error: errText(err), Details: d})
				return nil, err
			}
			j, err := s.submitOS(ctx, osnode.KindShutdown, osnode.ShutdownArgs{}, in.IdempotencyKey, "os.shutdown", "host", d)
			if err != nil {
				return nil, err
			}
			o := &shutdownOut{}
			o.Body.Job, o.Body.SwitchedFirst, o.Body.ShutdownInSecs, o.Body.PowerOnWith = *j, dec.SwitchOverFirst, 5, "hypervisor"
			return o, nil
		})

	// ---------------------------------------------------------------- jobs
	huma.Register(s.api, huma.Operation{OperationID: "listOSJobs", Method: http.MethodGet, Path: "/system/os-jobs", Tags: tags,
		Summary:     "Recent OS jobs, newest first",
		Description: "The root jobs of this node's OS settings (swap, sysctl, access, updates, storage, shutdown), read from the job files: it works on a standby and across a restart. Needs system.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []OSJob }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			m, err := s.osnode()
			if err != nil {
				return nil, err
			}
			js, err := m.Recent(30)
			if err != nil {
				return nil, s.internal(err)
			}
			out := make([]OSJob, 0, len(js))
			for i := range js {
				out = append(out, osJobOf(&js[i]))
			}
			return &struct{ Body []OSJob }{Body: out}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "getOSJob", Method: http.MethodGet, Path: "/system/os-jobs/{id}", Tags: tags,
		Summary:     "One OS job: state, step, log tail, result",
		Description: "state is queued, running, awaiting_confirm (confirm_deadline says until when), succeeded, failed, reverted or canceled. Needs system.read."},
		func(ctx context.Context, in *jobPath) (*struct{ Body OSJob }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			m, err := s.osnode()
			if err != nil {
				return nil, err
			}
			if !hostjob.ValidID(in.ID) {
				return nil, s.osErr(hostjob.ErrNotFound)
			}
			j, err := m.Job(in.ID)
			if err != nil || !osnode.IsOSKind(j.Request.Kind) {
				return nil, s.osErr(hostjob.ErrNotFound)
			}
			return &struct{ Body OSJob }{Body: osJobOf(j)}, nil
		})
	const after = " The root agent applies it on its next sweep (within seconds); this call waits a few seconds for the outcome."
	huma.Register(s.api, huma.Operation{OperationID: "confirmOSJob", Method: http.MethodPost, Path: "/system/os-jobs/{id}/confirm", Tags: tags,
		Summary: "Keep a change that is waiting for its confirm",
		Description: "Keeps the change of a job in the awaiting_confirm state (the SSH access): the revert timer is stopped and the job succeeds." + after +
			" Audited as os.job.confirm. Needs system.write; works on a standby with the owner token."},
		func(ctx context.Context, in *jobPath) (*struct{ Body OSJob }, error) {
			return s.osJobAct(ctx, in.ID, hostjob.ActConfirm, "os.job.confirm")
		})
	huma.Register(s.api, huma.Operation{OperationID: "revertOSJob", Method: http.MethodPost, Path: "/system/os-jobs/{id}/revert", Tags: tags,
		Summary: "Revert a change that is waiting for its confirm now",
		Description: "Puts the old settings back at once instead of waiting for the window to end." + after +
			" Audited as os.job.revert. Needs system.write; works on a standby with the owner token."},
		func(ctx context.Context, in *jobPath) (*struct{ Body OSJob }, error) {
			return s.osJobAct(ctx, in.ID, hostjob.ActRevert, "os.job.revert")
		})
	huma.Register(s.api, huma.Operation{OperationID: "cancelOSJob", Method: http.MethodPost, Path: "/system/os-jobs/{id}/cancel", Tags: tags,
		Summary: "Cancel a queued job",
		Description: "Cancels a job that has not started; one that is waiting for its confirm is reverted instead." + after +
			" Audited as os.job.cancel. Needs system.write; works on a standby with the owner token."},
		func(ctx context.Context, in *jobPath) (*struct{ Body OSJob }, error) {
			return s.osJobAct(ctx, in.ID, hostjob.ActCancel, "os.job.cancel")
		})
}

// osJobAct asks root to confirm, revert or cancel a job and waits a few
// seconds for the outcome.
func (s *Server) osJobAct(ctx context.Context, id, action, audited string) (*struct{ Body OSJob }, error) {
	if _, err := require(ctx, auth.PermSystemWrite); err != nil {
		return nil, err
	}
	m, err := s.osnode()
	if err != nil {
		return nil, err
	}
	var j *hostjob.Job
	if hostjob.ValidID(id) {
		j, err = m.Job(id)
	} else {
		err = hostjob.ErrNotFound
	}
	if err == nil && !osnode.IsOSKind(j.Request.Kind) {
		err = hostjob.ErrNotFound
	}
	if err == nil {
		st := j.State.Status
		switch {
		case action == hostjob.ActCancel && st != hostjob.Queued && st != hostjob.AwaitingConfirm,
			action != hostjob.ActCancel && st != hostjob.AwaitingConfirm:
			err = fmt.Errorf("%w: the job is %s, and %s applies to a job that is %s", hostjob.ErrState, st, action,
				map[bool]string{true: "queued or waiting for its confirm", false: "waiting for its confirm"}[action == hostjob.ActCancel])
		}
	}
	if err == nil {
		err = m.Act(id, action, releaseActor(ctx))
	}
	if err == nil {
		wctx, cancel := context.WithTimeout(ctx, s.osWait())
		defer cancel()
		for {
			j, _ = m.Job(id)
			if j != nil && j.State.Status.Terminal() {
				break
			}
			select {
			case <-wctx.Done():
			case <-time.After(100 * time.Millisecond):
				continue
			}
			break
		}
	}
	s.auditWrite(ctx, audit.Entry{Action: audited, TargetType: "host", TargetID: id, Result: resultOf(err), Error: errText(err)})
	if err != nil {
		return nil, s.osErr(err)
	}
	return &struct{ Body OSJob }{Body: osJobOf(j)}, nil
}
