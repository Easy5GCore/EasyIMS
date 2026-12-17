package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/ims"
)

// The host guard watches for changes made to the host underneath EasyIMS
// (ADR-0040): a Proxmox VM rename makes cloud-init treat the VM as a new
// instance, which sets a new hostname, regenerates the SSH host keys, can
// dist-upgrade the packages and rewrites /etc/hosts, deleting EasyIMS's
// managed block. The guard
//   - switches cloud-init's package upgrade and /etc/hosts modules off
//     (cloudinit.go),
//   - puts the managed /etc/hosts block back whenever it is missing, at boot
//     after cloud-init finished (easyims-host-guard.service) and every
//     minute,
//   - records what changed, for the Health page, until an operator accepts it.

// ownedPackages are the packages EasyIMS installs and runs. EasyIMS
// builds and owns its components: a version change outside EasyIMS is a
// finding.
var ownedPackages = []string{
	"kamailio", "kamailio-ims-modules", "kamailio-mysql-modules", "kamailio-tls-modules",
	"kamailio-xml-modules", "kamailio-json-modules", "kamailio-presence-modules",
	"kamailio-utils-modules", "kamailio-extra-modules", "kamailio-sctp-modules",
	"rtpengine-daemon", "rtpengine-utils", "bind9", "bind9-utils",
	"asterisk", "asterisk-modules", "mariadb-server", "redis-server", "chrony", "nftables",
}

// guardFile is the guard's state on disk.
type guardFile struct {
	Baseline   time.Time                   `json:"baseline"`
	Hostname   string                      `json:"hostname"`
	InstanceID string                      `json:"instance_id,omitempty"`
	SSHKeys    string                      `json:"ssh_keys,omitempty"`
	Packages   map[string]string           `json:"packages"`
	HostsBlock string                      `json:"hosts_block,omitempty"`
	HostsKnown bool                        `json:"hosts_known"`
	Findings   []agentapi.HostGuardFinding `json:"findings"`
}

// guardEnv is what the guard reads from the host; tests replace it.
type guardEnv struct {
	now        func() time.Time
	hostname   func() string
	instanceID func() string
	sshKeys    func() string
	packages   func() map[string]string
	hostsPath  string
	cloudDir   string // /etc/cloud
}

func liveGuardEnv() guardEnv {
	return guardEnv{now: time.Now, hostname: func() string { h, _ := os.Hostname(); return h },
		instanceID: instanceID, sshKeys: sshKeyDigest, packages: installedVersions,
		hostsPath: "/etc/hosts", cloudDir: "/etc/cloud"}
}

func instanceID() string {
	for _, p := range []string{"/var/lib/cloud/data/instance-id", "/var/lib/cloud/instance/instance-id"} {
		if b, err := os.ReadFile(p); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

// sshKeyDigest identifies the SSH host keys without keeping them: a hash of
// the public keys' files.
func sshKeyDigest() string {
	files, _ := filepath.Glob("/etc/ssh/ssh_host_*_key.pub")
	sort.Strings(files)
	h := sha256.New()
	n := 0
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil {
			h.Write(b)
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// installedVersions returns the installed version of each owned package.
func installedVersions() map[string]string {
	out := map[string]string{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// dpkg-query exits non-zero when one name is unknown but still prints the others.
	b, _ := run(ctx, "dpkg-query", append([]string{"-W", "-f", "${db:Status-Abbrev}\t${Package}\t${Version}\n"}, ownedPackages...)...)
	for _, l := range strings.Split(b, "\n") {
		f := strings.Split(l, "\t")
		if len(f) == 3 && strings.HasPrefix(f[0], "ii") {
			out[f[1]] = f[2]
		}
	}
	return out
}

type hostGuard struct {
	log  *slog.Logger
	env  guardEnv
	path string
	mu   sync.Mutex
	// ci is the cloud-init state found by the last check.
	ci agentapi.HostGuardCloudInit
	at time.Time
}

func newHostGuard(log *slog.Logger, env guardEnv, path string) *hostGuard {
	return &hostGuard{log: log, env: env, path: path}
}

// lock serialises the agent's loop and the boot-time command (a separate
// process) on the state file.
func (g *hostGuard) lock() (func(), error) {
	g.mu.Lock()
	if err := os.MkdirAll(filepath.Dir(g.path), 0o755); err != nil {
		g.mu.Unlock()
		return nil, err
	}
	f, err := os.OpenFile(g.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		g.mu.Unlock()
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		f.Close()
		g.mu.Unlock()
		return nil, err
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); f.Close(); g.mu.Unlock() }, nil
}

func (g *hostGuard) read() (guardFile, bool) {
	var f guardFile
	b, err := os.ReadFile(g.path)
	if err != nil || json.Unmarshal(b, &f) != nil {
		return guardFile{Packages: map[string]string{}}, false
	}
	if f.Packages == nil {
		f.Packages = map[string]string{}
	}
	return f, true
}

func (g *hostGuard) write(f guardFile) error {
	b, err := json.MarshalIndent(f, "", " ")
	if err != nil {
		return err
	}
	return atomicWrite(g.path, b, 0o600)
}

// hostsBlockOf returns the managed block of a hosts file's content ("" if none).
func hostsBlockOf(content string) string {
	start := strings.Index(content, ims.HostsBegin)
	end := strings.Index(content, ims.HostsEnd)
	if start < 0 || end <= start {
		return ""
	}
	end += len(ims.HostsEnd)
	block := content[start:end]
	return block + "\n"
}

// snapshot takes the reference state from the host as it is now.
func (g *hostGuard) snapshot(f *guardFile) {
	f.Baseline = g.env.now().UTC()
	f.Hostname = g.env.hostname()
	f.InstanceID = g.env.instanceID()
	f.SSHKeys = g.env.sshKeys()
	f.Packages = g.env.packages()
	f.Findings = []agentapi.HostGuardFinding{}
}

// recordHosts remembers the managed block now in /etc/hosts: the copy the
// guard restores. The agent calls it after every write of /etc/hosts it did
// for the API (a deployment, a rollback), so the copy is always the one
// last deployed. No block means none is wanted (an empty block removes it).
func (g *hostGuard) recordHosts() {
	unlock, err := g.lock()
	if err != nil {
		g.log.Warn("agent: host guard: cannot record the hosts block", "err", err)
		return
	}
	defer unlock()
	f, _ := g.read()
	b, err := os.ReadFile(g.env.hostsPath)
	if err != nil {
		return
	}
	f.HostsBlock, f.HostsKnown = hostsBlockOf(string(b)), true
	if f.Baseline.IsZero() {
		g.snapshot(&f)
	}
	if err := g.write(f); err != nil {
		g.log.Warn("agent: host guard: state not saved", "err", err)
	}
}

// check compares the host with the reference state, restores the hosts
// block if it is missing and returns what changed. The first call takes the
// reference state.
func (g *hostGuard) check(ctx context.Context) {
	unlock, err := g.lock()
	if err != nil {
		g.log.Warn("agent: host guard: no lock", "err", err)
		return
	}
	defer unlock()
	g.ci = neutralizeCloudInit(g.env.cloudDir, g.log)
	f, existed := g.read()
	now := g.env.now().UTC()
	if !existed || f.Baseline.IsZero() {
		g.snapshot(&f)
		if b, err := os.ReadFile(g.env.hostsPath); err == nil {
			f.HostsBlock, f.HostsKnown = hostsBlockOf(string(b)), true
		}
		g.at = now
		if err := g.write(f); err != nil {
			g.log.Warn("agent: host guard: state not saved", "err", err)
		}
		return
	}
	changed := false
	add := func(x agentapi.HostGuardFinding) {
		for _, old := range f.Findings {
			if old.Kind == x.Kind && old.Summary == x.Summary && !x.Restored {
				return
			}
		}
		f.Findings = append([]agentapi.HostGuardFinding{x}, f.Findings...)
		if len(f.Findings) > 50 {
			f.Findings = f.Findings[:50]
		}
		changed = true
		g.log.Warn("agent: host guard: "+x.Summary, "kind", x.Kind)
	}
	if h := g.env.hostname(); h != f.Hostname {
		add(agentapi.HostGuardFinding{Kind: agentapi.GuardHostname, At: now,
			Summary: fmt.Sprintf("The host name changed from %s to %s", f.Hostname, h),
			Detail:  "EasyIMS's configuration and certificates may still name the old host. A VM rename in the hypervisor does this when cloud-init treats the VM as a new instance."})
	}
	if id := g.env.instanceID(); f.InstanceID != "" && id != "" && id != f.InstanceID {
		add(agentapi.HostGuardFinding{Kind: agentapi.GuardNewInstance, At: now,
			Summary: "cloud-init ran again as a new instance",
			Detail:  "Its instance id changed from " + f.InstanceID + " to " + id + ". It can set a new host name, regenerate the SSH host keys and rewrite /etc/hosts."})
	}
	if k := g.env.sshKeys(); f.SSHKeys != "" && k != "" && k != f.SSHKeys {
		add(agentapi.HostGuardFinding{Kind: agentapi.GuardSSHKeys, At: now,
			Summary: "The SSH host keys changed",
			Detail:  "SSH clients will warn about a changed host key until they trust the new one."})
	}
	cur := g.env.packages()
	var diffs []string
	for _, n := range sortedKeys(f.Packages) {
		if v, ok := cur[n]; ok && v != f.Packages[n] {
			diffs = append(diffs, fmt.Sprintf("%s %s to %s", n, f.Packages[n], v))
		} else if !ok && len(cur) > 0 {
			diffs = append(diffs, n+" was removed")
		}
	}
	if len(diffs) > 0 {
		add(agentapi.HostGuardFinding{Kind: agentapi.GuardPackages, At: now,
			Summary: "Packages EasyIMS owns changed outside EasyIMS: " + strings.Join(diffs, ", "),
			Detail:  "A package upgrade (for example cloud-init's, or apt upgrade) replaced software EasyIMS builds, configures and tests as a set. Services keep running the old version until restarted."})
	}
	if f.HostsKnown && f.HostsBlock != "" {
		cur, err := os.ReadFile(g.env.hostsPath)
		if err == nil && hostsBlockOf(string(cur)) == "" {
			out := ims.SpliceHosts(string(cur), f.HostsBlock)
			if err := atomicWrite(g.env.hostsPath, []byte(out), 0o644); err != nil {
				g.log.Error("agent: host guard: restoring the hosts block failed", "err", err)
			} else {
				add(agentapi.HostGuardFinding{Kind: agentapi.GuardHostsBlock, At: now, Restored: true,
					Summary: "EasyIMS's block of /etc/hosts was missing and was restored",
					Detail:  "Something rewrote /etc/hosts (cloud-init's update_etc_hosts does at every boot when manage_etc_hosts is on). Without the block the IMS names do not resolve."})
			}
		}
	}
	g.at = now
	if changed {
		if err := g.write(f); err != nil {
			g.log.Warn("agent: host guard: state not saved", "err", err)
		}
	}
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// accept takes the host as it is now as the reference and clears the findings.
func (g *hostGuard) accept() error {
	unlock, err := g.lock()
	if err != nil {
		return err
	}
	defer unlock()
	f, _ := g.read()
	g.snapshot(&f)
	return g.write(f)
}

// state is what GET /v1/host/guard returns.
func (g *hostGuard) state() agentapi.HostGuardState {
	unlock, err := g.lock()
	if err != nil {
		return agentapi.HostGuardState{Findings: []agentapi.HostGuardFinding{}, Packages: []agentapi.HostGuardPackage{}}
	}
	defer unlock()
	f, _ := g.read()
	out := agentapi.HostGuardState{Hostname: g.env.hostname(), Baseline: f.Baseline, CloudInit: g.ci, CheckedAt: g.at,
		HostsBlockKnown: f.HostsKnown && f.HostsBlock != "", Findings: f.Findings, Packages: []agentapi.HostGuardPackage{}}
	if out.Findings == nil {
		out.Findings = []agentapi.HostGuardFinding{}
	}
	cur := g.env.packages()
	for _, n := range sortedKeys(cur) {
		out.Packages = append(out.Packages, agentapi.HostGuardPackage{Name: n, Version: cur[n]})
	}
	return out
}

// run checks the host now and every minute.
func (g *hostGuard) loop(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		g.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func guardPath() string { return filepath.Join(agentStateDir, "hostguard.json") }

// HostGuardCommand is `easyims-agent host-guard`, run at boot once cloud-init
// finished (easyims-host-guard.service): it puts the managed block back into
// /etc/hosts if cloud-init's update_etc_hosts removed it, and records what
// changed.
func HostGuardCommand() error {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	g := newHostGuard(log, liveGuardEnv(), guardPath())
	g.check(context.Background())
	return nil
}
