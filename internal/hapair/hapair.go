// Package hapair makes a pair out of two EasyIMS nodes: it writes a
// node's identity and the pair's keys, converts a live single node into the
// first node of a pair (adopt) and makes a freshly installed node its
// standby (join), with the pair bundle that carries the shared secrets from
// one node to the other. The commands of easyims-agent ha are thin
// wrappers; the web UI's pairing flow will call the same functions.
//
// Every command is a list of steps. Each step is idempotent: run again, it
// finds what is done and goes on. With DryRun nothing is changed and every
// step says what it would do. No secret is ever printed: files that hold
// one are named, never shown.
package hapair

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/vishvananda/netlink"
)

// Units the pairing starts and restarts.
const (
	ControllerUnit = "easyims-ha.service"
	APIUnit        = "easyims-api.service"
	RenderTimer    = "easyims-ha-render.timer"
)

// RenderUnit renders a standby node's files from the replicated data (a
// oneshot; RenderTimer runs it every few minutes on a standby).
var RenderUnit = hanode.RenderUnit

// DefaultWebPort is the web UI's port when the configuration names none:
// both nodes of a pair serve their web UI on the same port.
const DefaultWebPort = 8443

// Fixed paths besides those of the packages the pairing writes for.
const (
	// NetworkDir holds the persistent networkd files.
	NetworkDir = "/etc/systemd/network"
	// NetPending exists while a network change waits for confirmation.
	NetPending = "/var/lib/easyims/net/pending"
	// WireGuardGroup may read the WireGuard key (networkd).
	WireGuardGroup = "systemd-network"
)

// Runner runs host commands.
type Runner interface {
	// Run returns the command's combined output.
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// ExecRunner runs commands on the host.
type ExecRunner struct{}

// Run runs name with args.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// DataSetup is the database side of a node (*hadb.DB).
type DataSetup interface {
	EnsureSecrets(ctx context.Context) error
	Install(ctx context.Context) (bool, error)
	ProvisionUsers(ctx context.Context) error
	Promote(ctx context.Context, forced bool) error
	// Release gives the databases a single node's settings after the node
	// left its pair (dissolve, leave); the data stays.
	Release(ctx context.Context) error
}

// KEKStore reads and seals the key-encryption key (backup.SystemdCreds).
type KEKStore interface {
	Read(ctx context.Context) ([]byte, error)
	Write(ctx context.Context, kek []byte) error
}

// Env is the host the commands act on. NewEnv fills it for a real host;
// tests replace the parts and prefix every path with Root.
type Env struct {
	// Root prefixes every path ("" on a host).
	Root string
	// Out receives the step log.
	Out io.Writer
	// DryRun: change nothing, say what would be done.
	DryRun bool
	Run    Runner
	Now    func() time.Time
	Sleep  func(ctx context.Context, d time.Duration)
	// Data returns the database side of a node.
	Data func(node hanode.Node) DataSetup
	KEK  KEKStore
	// Model reads the confirmed network model (nil: none yet). Adopt
	// refuses a model a pair cannot serve (CheckModel).
	Model func(ctx context.Context) (*network.Model, error)
	// LocalAddrs lists this host's addresses; LinkAddrs one link's.
	LocalAddrs func() ([]netip.Addr, error)
	LinkAddrs  func(iface string) ([]netip.Addr, error)
	// LocalMACs lists this host's ethernet interfaces: name -> permanent
	// MAC address (node.yaml's macs).
	LocalMACs func() (map[string]string, error)
	// Status reads the controller's published status (fresh: recent).
	Status func() (st ha.Status, fresh bool, err error)
	// PeerRole asks a node's public role endpoint (ha leave asks the peer
	// on both paths).
	PeerRole func(ctx context.Context, a netip.Addr) (PeerAnswer, error)
	// GroupID resolves a group name; Chown changes a file's owner.
	GroupID func(name string) (int, error)
	Chown   func(path string, uid, gid int) error
	// Timeouts (0: the defaults).
	ControllerWait time.Duration // the controller publishes the expected role
	DeployWait     time.Duration // the API reports the redeployment done
	SeedWait       time.Duration // the active node seeds a joining node
	LinkWait       time.Duration // networkd puts the addresses up
	RekeyWait      time.Duration // the controller hears the peer on the new pair link
	// Peer carries the pair-link key rotation's messages to the other node.
	Peer RekeyPeer
}

// NewEnv is the environment of the real host.
func NewEnv(out io.Writer, dryRun bool, data func(hanode.Node) DataSetup, kek KEKStore) *Env {
	return &Env{
		Out: out, DryRun: dryRun, Run: ExecRunner{}, Now: time.Now, Sleep: sleepCtx, Data: data, KEK: kek,
		LocalAddrs: localAddrs, LinkAddrs: linkAddrs, LocalMACs: localMACs,
		Status:   func() (ha.Status, bool, error) { return hactl.Control{}.ReadStatus() },
		PeerRole: HTTPPeerRole(DefaultWebPort),
		Peer:     HTTPRekeyPeer(DefaultWebPort),
		GroupID: func(name string) (int, error) {
			g, err := user.LookupGroup(name)
			if err != nil {
				return -1, err
			}
			return strconv.Atoi(g.Gid)
		},
		Chown: os.Chown,
	}
}

func (e *Env) wait(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// localMACs lists the host's ethernet devices by name, with their permanent
// MAC address (the current one when the driver reports none).
func localMACs() (map[string]string, error) {
	ls, err := netlink.LinkList()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, l := range ls {
		a := l.Attrs()
		if l.Type() != "device" || a.Flags&net.FlagLoopback != 0 || len(a.HardwareAddr) != 6 {
			continue
		}
		mac := a.HardwareAddr
		if len(a.PermHWAddr) == 6 {
			mac = a.PermHWAddr
		}
		out[a.Name] = strings.ToLower(mac.String())
	}
	return out, nil
}

func localAddrs() ([]netip.Addr, error) {
	as, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, a := range as {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr())
		}
	}
	return out, nil
}

func linkAddrs(iface string) ([]netip.Addr, error) {
	ifc, err := net.InterfaceByName(iface)
	if err != nil {
		return nil, err
	}
	as, err := ifc.Addrs()
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, a := range as {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr())
		}
	}
	return out, nil
}

// ------------------------------------------------------------------ steps

// step is one idempotent step of a command.
type step struct {
	name string
	// disrupts says what the step interrupts on a live node, and for how
	// long ("" nothing).
	disrupts string
	do       func(ctx context.Context, r *run) error
}

// run is one execution of a command: the host operations every step goes
// through, so a dry run changes nothing and logs what it would do.
type run struct {
	env *Env
	dry bool
}

func (e *Env) out() io.Writer {
	if e.Out == nil {
		return io.Discard
	}
	return e.Out
}

// runSteps runs the steps in order and stops at the first failure.
func (e *Env) runSteps(ctx context.Context, title string, steps []step) error {
	r := &run{env: e, dry: e.DryRun}
	if e.DryRun {
		fmt.Fprintf(e.out(), "%s (dry run: nothing is changed)\n", title)
	} else {
		fmt.Fprintf(e.out(), "%s\n", title)
	}
	for i, s := range steps {
		fmt.Fprintf(e.out(), "Step %d/%d: %s\n", i+1, len(steps), s.name)
		if s.disrupts != "" {
			fmt.Fprintf(e.out(), "  disrupts: %s\n", s.disrupts)
		}
		if err := s.do(ctx, r); err != nil {
			fmt.Fprintf(e.out(), "  FAILED: %v\n", err)
			return fmt.Errorf("step %d (%s): %w", i+1, s.name, err)
		}
	}
	return nil
}

func (r *run) note(format string, args ...any) {
	fmt.Fprintf(r.env.out(), "  - "+format+"\n", args...)
}

// path is p on the host (under Root in tests).
func (r *run) path(p string) string {
	if r.env.Root == "" {
		return p
	}
	return filepath.Join(r.env.Root, p)
}

func (r *run) read(p string) ([]byte, error) { return os.ReadFile(r.path(p)) }

func (r *run) exists(p string) bool {
	_, err := os.Lstat(r.path(p))
	return err == nil
}

// file is a file a step writes. Secret files are named, never shown.
type file struct {
	path  string
	data  []byte
	mode  os.FileMode
	group string // "" root
	// dirMode is the mode of a directory the write creates (0755 when 0).
	dirMode os.FileMode
	// dirGroup owns a directory the write creates ("" root).
	dirGroup string
}

// write makes the file exactly f (content, mode, group). It reports whether
// it changed anything (in a dry run: whether it would).
func (r *run) write(f file) (bool, error) {
	p := r.path(f.path)
	group := f.group
	if group == "" {
		group = "root"
	}
	gid, err := r.env.GroupID(group)
	if err != nil {
		return false, fmt.Errorf("group %s: %w", group, err)
	}
	if cur, err := os.ReadFile(p); err == nil && bytes.Equal(cur, f.data) {
		if fi, err := os.Stat(p); err == nil && fi.Mode().Perm() == f.mode && fileGID(fi) == gid {
			r.note("unchanged %s", f.path)
			return false, nil
		}
	}
	owner := "root"
	if f.group != "" {
		owner = "root:" + f.group
	}
	if r.dry {
		r.note("would write %s (%04o %s)", f.path, f.mode, owner)
		return true, nil
	}
	dir := filepath.Dir(p)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		dm := f.dirMode
		if dm == 0 {
			dm = 0o755
		}
		if err := os.MkdirAll(dir, dm); err != nil {
			return false, err
		}
		if err := os.Chmod(dir, dm); err != nil {
			return false, err
		}
		if f.dirGroup != "" {
			g, err := r.env.GroupID(f.dirGroup)
			if err != nil {
				return false, fmt.Errorf("group %s: %w", f.dirGroup, err)
			}
			if err := r.env.Chown(dir, 0, g); err != nil {
				return false, err
			}
		}
	}
	tmp := p + ".easyims-new"
	if err := os.WriteFile(tmp, f.data, f.mode); err != nil {
		return false, err
	}
	if err := os.Chmod(tmp, f.mode); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	if err := r.env.Chown(tmp, 0, gid); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	r.note("wrote %s (%04o %s)", f.path, f.mode, owner)
	return true, nil
}

// remove deletes a file when it exists.
func (r *run) remove(p string) (bool, error) {
	if !r.exists(p) {
		return false, nil
	}
	if r.dry {
		r.note("would remove %s", p)
		return true, nil
	}
	if err := os.Remove(r.path(p)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	r.note("removed %s", p)
	return true, nil
}

// cmd runs a host command (in a dry run: says it would).
func (r *run) cmd(ctx context.Context, name string, args ...string) (string, error) {
	line := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if r.dry {
		r.note("would run: %s", line)
		return "", nil
	}
	out, err := r.env.Run.Run(ctx, name, args...)
	if err != nil {
		return out, err
	}
	r.note("ran: %s", line)
	return out, nil
}

// query runs a command that only reads, also in a dry run.
func (r *run) query(ctx context.Context, name string, args ...string) (string, error) {
	return r.env.Run.Run(ctx, name, args...)
}

// until polls cond every second until it reports done, for at most d.
func (r *run) until(ctx context.Context, d time.Duration, cond func() (bool, string, error)) error {
	deadline := r.env.Now().Add(d)
	last := ""
	for {
		done, why, err := cond()
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if why != last && why != "" {
			r.note("waiting: %s", why)
			last = why
		}
		if r.env.Now().After(deadline) {
			return fmt.Errorf("gave up after %s: %s", d, why)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.env.Sleep(ctx, time.Second)
	}
}

// isLocal reports whether a is configured on this host.
func (r *run) isLocal(a netip.Addr) (bool, error) {
	as, err := r.env.LocalAddrs()
	if err != nil {
		return false, err
	}
	for _, x := range as {
		if x == a {
			return true, nil
		}
	}
	return false, nil
}

func fileGID(fi os.FileInfo) int {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Gid)
	}
	return -1
}
