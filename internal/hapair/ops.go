package hapair

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hadb"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/hanet"
	"github.com/paulmataruso/easyims/internal/network"
)

// The operations on a pair after it was made: dissolve it, replace a failed
// node, the per-node transit BFD switch, and the re-seed archives. Each is
// a list of idempotent steps like adopt and join (run again after a
// failure, it goes on), takes a dry run, and is fail-closed: it refuses
// whenever the other node could still serve.

// Fixed paths of the operations.
const (
	// DissolvedDir keeps what a dissolve took off the node (the identity,
	// the pair's keys and passwords): one directory per dissolve, root
	// only. Nothing reads it again; it is there to look at.
	DissolvedDir = "/var/lib/easyims/ha/dissolved"
	// GuardTable is the controller's egress guard (nftables).
	GuardTable = "easyims-ha-guard"
	// peerGoneAfter: the peer counts as gone once neither heartbeat path
	// heard it for this long (three times the peer-lost time).
	peerGoneAfter = 10 * time.Second
	// dissolvingMarker marks a dissolve directory whose dissolve has not
	// finished: a re-run goes on from it.
	dissolvingMarker = "DISSOLVING"
)

// DissolveSteps are the names of Dissolve's steps, in order.
var DissolveSteps = []string{
	"Check this node and the peer",
	"Stop the HA controller (the node keeps serving)",
	"Move the identity and the pair's keys aside",
	"Remove the HA units and the pair link",
	"Release the databases (single-node settings)",
	"Redeploy the IMS as a single node",
	"Clear the runtime state",
	"Summary",
}

// ReplaceSteps are the names of ReplacePeer's steps, in order.
var ReplaceSteps = []string{
	"Check this node and the failed peer",
	"Record the replacement's WireGuard key",
	"Pair link for the replacement",
	"Summary",
}

// peerGone checks, from this node's status, that the peer cannot serve:
// this node is the active one, healthy in its role, and the peer has been
// silent on both paths and announces no floating address. Every operation
// that changes the pair without the peer's agreement needs it.
func (r *run) peerGone(what string) (ha.Status, error) {
	st, fresh, err := r.env.Status()
	switch {
	case err != nil:
		return st, fmt.Errorf("the controller's status: %w (is %s running?)", err, ControllerUnit)
	case !fresh:
		return st, fmt.Errorf("the controller's status is stale: start %s first; %s needs a live controller to prove the peer is gone", ControllerUnit, what)
	case st.Role != ha.RoleActive:
		return st, fmt.Errorf("this node is %s: %s runs on the active node (the one that keeps serving)", st.Role, what)
	case st.Isolated:
		return st, errors.New("this node is isolated from its upstream router: attach it first")
	case st.Action != nil:
		return st, fmt.Errorf("an action is in progress (%s): try again when it is done", st.Action.Kind)
	case !st.Routing.Known:
		return st, errors.New("this node has no fresh OSPF reading: it cannot prove the peer announces nothing")
	case st.Routing.PeerHolds:
		return st, errors.New("the peer still announces the service addresses: it is not gone")
	}
	now := r.env.Now()
	for _, seen := range []time.Time{st.Peer.SeenLink, st.Peer.SeenMgmt} {
		if !seen.IsZero() && now.Sub(seen) < peerGoneAfter {
			return st, fmt.Errorf("the peer's controller was heard %s ago: power it off, or dissolve it first (it must be silent for %s)", now.Sub(seen).Round(time.Second), peerGoneAfter)
		}
	}
	return st, nil
}

// move renames src to dst (a dry run says it would).
func (r *run) move(src, dst string) (bool, error) {
	if !r.exists(src) {
		return false, nil
	}
	if r.dry {
		r.note("would move %s to %s", src, dst)
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(r.path(dst)), 0o700); err != nil {
		return false, err
	}
	if err := os.Rename(r.path(src), r.path(dst)); err != nil {
		return false, err
	}
	r.note("moved %s to %s", src, dst)
	return true, nil
}

// lastDissolved is the newest dissolve directory ("" none).
func (r *run) lastDissolved() string {
	ents, err := os.ReadDir(r.path(DissolvedDir))
	if err != nil {
		return ""
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	return filepath.Join(DissolvedDir, names[len(names)-1])
}

// haDropins lists the HA unit drop-ins under /etc/systemd/system.
func (r *run) haDropins() ([]string, error) {
	ents, err := os.ReadDir(r.path("/etc/systemd/system"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() || !strings.HasSuffix(e.Name(), ".d") {
			continue
		}
		p := filepath.Join("/etc/systemd/system", e.Name(), hanet.DropInName)
		if r.exists(p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// Dissolve turns the active node of a pair back into a single node that
// keeps serving. It runs only while the peer is gone (powered off, or
// dissolved first): the controller stops, the identity and the pair's keys
// move to DissolvedDir, the HA units and the pair link go, and the API
// redeploys the plan in force as a single node, so the persistent files get
// the service addresses back (the same addresses: nothing flaps). A
// re-run after a failure goes on from the step that failed.
func (e *Env) Dissolve(ctx context.Context) error {
	var node hanode.Node
	var dir string
	steps := []step{
		{name: DissolveSteps[0], do: func(ctx context.Context, r *run) error {
			// A dissolve that stopped half-way left its directory with
			// the marker: it goes on without asking the (stopped)
			// controller again.
			if last := r.lastDissolved(); last != "" && r.exists(filepath.Join(last, dissolvingMarker)) {
				dir = last
			}
			if !r.exists(hanode.Path) {
				if dir == "" {
					return errors.New("this node is not part of a pair (no " + hanode.Path + ")")
				}
				n, err := hanode.Load(r.path(filepath.Join(dir, "node.yaml")))
				if err != nil {
					return fmt.Errorf("the identity kept in %s: %w", dir, err)
				}
				node = n
				r.note("already taken out of the pair (identity in %s): finishing", dir)
				return nil
			}
			n, err := hanode.Load(r.path(hanode.Path))
			if err != nil {
				return fmt.Errorf("node identity: %w", err)
			}
			node = n
			if dir != "" {
				r.note("continuing the dissolve started in %s", dir)
				return nil
			}
			if err := r.netPending(); err != nil {
				return err
			}
			st, err := r.peerGone("dissolving the pair")
			if err != nil {
				return err
			}
			r.note("node %s is active (term %d); the peer %s is silent and announces nothing", n.ID, st.Term, n.Peer.Management)
			dir = filepath.Join(DissolvedDir, r.env.Now().UTC().Format("20060102T150405Z"))
			if r.dry {
				r.note("would keep the identity and the pair's keys and passwords in %s (root only)", dir)
				return nil
			}
			if err := os.MkdirAll(r.path(dir), 0o700); err != nil {
				return err
			}
			_, err = r.write(file{path: filepath.Join(dir, dissolvingMarker), data: []byte(r.env.Now().UTC().Format(time.RFC3339) + "\n"), mode: 0o600, dirMode: 0o700})
			return err
		}},
		{name: DissolveSteps[1], disrupts: "nothing: a stopped controller changes nothing on the host (a clean stop disarms the softdog)", do: func(ctx context.Context, r *run) error {
			return r.stopController(ctx)
		}},
		{name: DissolveSteps[2], do: func(ctx context.Context, r *run) error {
			return r.moveIdentity(dir, false)
		}},
		{name: DissolveSteps[3], disrupts: "the pair link ha0 goes down (the peer is gone); the network functions keep running", do: func(ctx context.Context, r *run) error {
			return r.removeHAUnits(ctx, node)
		}},
		{name: DissolveSteps[4], disrupts: "nothing restarts: the files take effect at the next start", do: func(ctx context.Context, r *run) error {
			return r.releaseData(ctx, node)
		}},
		{name: DissolveSteps[5], disrupts: "the web UI restarts (about 5 s, as a single node); the deployment puts the service addresses back into the persistent files (the same addresses: nothing goes down) and enables the services at boot again", do: func(ctx context.Context, r *run) error {
			return r.redeploySingle(ctx, node)
		}},
		{name: DissolveSteps[6], do: func(ctx context.Context, r *run) error {
			return r.clearRuntime()
		}},
		{name: DissolveSteps[7], do: func(ctx context.Context, r *run) error {
			r.note("this node is a single node again and keeps serving")
			r.note("the old identity, keys and passwords are in %s (root only)", orNone(dir))
			r.note("reboot at a quiet moment so nothing of the pair remains under /run; the databases keep their data and binary log")
			r.note("take the other node out before you use it again (easyims-agent ha leave on it, or Leave the pair on its standby page): it still holds a copy of this IMS; a new pairing re-seeds it")
			if dir != "" {
				if _, err := r.remove(filepath.Join(dir, dissolvingMarker)); err != nil {
					return err
				}
			}
			return nil
		}},
	}
	return e.runSteps(ctx, "EasyIMS HA: dissolve the pair (this node stays, as a single node)", steps)
}

// stopController stops and disables the HA controller and the standby's
// render timer, removes the controller's egress guard and the softdog and
// no-upgrade files (dissolve, leave).
func (r *run) stopController(ctx context.Context) error {
	if _, err := r.cmd(ctx, "systemctl", "disable", "--now", ControllerUnit, RenderTimer); err != nil {
		return err
	}
	if _, err := r.query(ctx, "nft", "list", "table", "inet", GuardTable); err == nil {
		if _, err := r.cmd(ctx, "nft", "delete", "table", "inet", GuardTable); err != nil {
			return err
		}
	}
	for _, p := range []string{SoftdogLoadFile, SoftdogOptionsFile, NoAutoUpgradeFile} {
		if _, err := r.remove(p); err != nil {
			return err
		}
	}
	return nil
}

// moveIdentity moves the node identity, the pair's keys and passwords and
// the WireGuard key into dir; with state also the controller's state (term,
// maintenance, re-seed flags).
func (r *run) moveIdentity(dir string, state bool) error {
	moves := [][2]string{
		{hanode.Path, filepath.Join(dir, "node.yaml")},
		{hanode.ConfigDir, filepath.Join(dir, "ha")},
		{hanode.WireGuardKeyFile, filepath.Join(dir, filepath.Base(hanode.WireGuardKeyFile))},
	}
	if state {
		moves = append(moves, [2]string{ha.StateFile, filepath.Join(dir, filepath.Base(ha.StateFile))})
	}
	for _, m := range moves {
		if _, err := r.move(m[0], m[1]); err != nil {
			return err
		}
	}
	return nil
}

// removeHAUnits removes the HA unit drop-ins, the active target and its
// links, and the pair link's network files, and takes ha0 down.
func (r *run) removeHAUnits(ctx context.Context, node hanode.Node) error {
	drops, err := r.haDropins()
	if err != nil {
		return err
	}
	for _, p := range drops {
		if _, err := r.remove(p); err != nil {
			return err
		}
	}
	if ents, err := os.ReadDir(r.path(hanode.ActiveTargetWants)); err == nil {
		for _, e := range ents {
			if _, err := r.remove(filepath.Join(hanode.ActiveTargetWants, e.Name())); err != nil {
				return err
			}
		}
		if _, err := r.remove(hanode.ActiveTargetWants); err != nil {
			return err
		}
	}
	if _, err := r.remove(hanet.TargetPath); err != nil {
		return err
	}
	h := network.HA{Node: node}
	for _, f := range h.LinkFiles() {
		if _, err := r.remove(filepath.Join(NetworkDir, f.Name)); err != nil {
			return err
		}
	}
	if _, err := r.cmd(ctx, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	if _, err := r.cmd(ctx, "networkctl", "reload"); err != nil {
		return err
	}
	if _, err := r.query(ctx, "ip", "link", "show", hanode.LinkInterface); err == nil {
		if _, err := r.cmd(ctx, "networkctl", "delete", hanode.LinkInterface); err != nil {
			return err
		}
	}
	return nil
}

// releaseData gives the databases a single node's settings (hadb.Release):
// MariaDB writable and no longer a replica, nothing bound to or waiting for
// the pair link. The data stays.
func (r *run) releaseData(ctx context.Context, node hanode.Node) error {
	if r.dry {
		r.note("would stop MariaDB's replication and make it writable, and drop the pair link from the databases' settings (the data stays)")
		return nil
	}
	if r.env.Data == nil {
		return errors.New("no database access in this environment")
	}
	if err := r.env.Data(node).Release(ctx); err != nil {
		return fmt.Errorf("databases: %w", err)
	}
	r.note("MariaDB no longer replicates and is writable; the databases no longer bind to or wait for the pair link (the data stays)")
	return nil
}

// clearRuntime removes the controller's runtime files and the floating
// addresses' network drop-ins under /run.
func (r *run) clearRuntime() error {
	for _, p := range []string{hanode.ActiveMarker, hanode.AppliedFile} {
		if _, err := r.remove(p); err != nil {
			return err
		}
	}
	ents, err := os.ReadDir(r.path(hanode.NetworkDropinDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range ents {
		name := strings.TrimSuffix(e.Name(), ".d")
		if !e.IsDir() || name == e.Name() || !strings.HasPrefix(name, network.FilePrefix) {
			continue
		}
		if _, err := r.remove(hanet.DropinPath(hanode.NetworkDropinDir, name)); err != nil {
			return err
		}
	}
	return nil
}

// redeploySingle asks the API to deploy the plan in force (as adopt does)
// and waits until the persistent files carry the floating addresses again.
func (r *run) redeploySingle(ctx context.Context, n hanode.Node) error {
	done := func() (bool, string, error) {
		fl, err := r.floatingFiles(n)
		if err != nil {
			return false, "", err
		}
		if len(fl) == 0 {
			return false, "the persistent files carry no service address yet", nil
		}
		if ents, err := os.ReadDir(r.path(hanode.ActiveTargetWants)); err == nil && len(ents) > 0 {
			return false, "services are still linked to " + hanode.ActiveTarget, nil
		}
		return true, fmt.Sprintf("%d persistent files carry the service addresses", len(fl)), nil
	}
	if ok, why, err := done(); err != nil {
		return err
	} else if ok {
		r.note("already deployed as a single node: %s", why)
		return nil
	}
	if r.dry {
		r.note("would write %s and restart %s: it deploys the IMS configuration in force as a single node and reports in %s", hactl.RedeployRequestFile, APIUnit, hactl.RedeployStatusFile)
		return nil
	}
	var id [6]byte
	_, _ = rand.Read(id[:])
	req := hactl.RedeployRequest{ID: hex.EncodeToString(id[:]), Reason: "HA: the pair was dissolved (this node stays as a single node)", Requested: r.env.Now().UTC()}
	if _, err := r.remove(hactl.RedeployStatusFile); err != nil {
		return err
	}
	if err := hactl.WriteJSON(r.path(hactl.RedeployRequestFile), req, 0o644); err != nil {
		return err
	}
	r.note("wrote %s (request %s)", hactl.RedeployRequestFile, req.ID)
	if _, err := r.cmd(ctx, "systemctl", "restart", APIUnit); err != nil {
		return err
	}
	err := r.until(ctx, r.env.wait(r.env.DeployWait, 20*time.Minute), func() (bool, string, error) {
		st, ok, err := hactl.ReadRedeployStatus(r.path(hactl.RedeployStatusFile))
		if err != nil || !ok || st.ID != req.ID {
			return false, "the API has not taken the request yet", nil
		}
		switch st.State {
		case hactl.RedeployDone:
			return true, "", nil
		case hactl.RedeployFailed:
			return false, "", fmt.Errorf("the deployment failed: %s", strings.TrimSpace(st.Error+" "+st.Detail))
		}
		return false, redeployWaiting(st), nil
	})
	if err != nil {
		return err
	}
	ok, why, err := done()
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("the deployment finished, but the node is not a single node yet: %s", why)
	}
	r.note("deployed: %s", why)
	return nil
}

// ReplaceInput replaces a failed peer with a freshly installed node that
// takes its identity (id, addresses); only its WireGuard key is new.
type ReplaceInput struct {
	// PeerWireGuardKey is the replacement's public key (ha keygen there).
	PeerWireGuardKey string
	// PeerHostname is the replacement's host name ("" keeps the old one).
	PeerHostname string
}

// ReplacePeer prepares the active node for a replacement of its failed
// peer: it records the new node's WireGuard key and brings the pair link
// up for it. The bundle (MakeBundle) and the replacement's join follow, as
// at the first pairing. It refuses while the peer could still serve.
func (e *Env) ReplacePeer(ctx context.Context, in ReplaceInput) error {
	var node hanode.Node
	steps := []step{
		{name: ReplaceSteps[0], do: func(ctx context.Context, r *run) error {
			n, err := hanode.Load(r.path(hanode.Path))
			if err != nil {
				return fmt.Errorf("node identity: %w", err)
			}
			if _, err := ParseWireGuardKey(in.PeerWireGuardKey); err != nil {
				return fmt.Errorf("the replacement's WireGuard public key: %w", err)
			}
			own, _ := r.ownWireGuardPublic()
			if in.PeerWireGuardKey == own {
				return errors.New("that is this node's own WireGuard key: give the replacement's (ha keygen on it)")
			}
			if err := r.netPending(); err != nil {
				return err
			}
			if n.Peer.WireGuardKey != in.PeerWireGuardKey {
				if _, err := r.peerGone("replacing the peer"); err != nil {
					return err
				}
			} else {
				r.note("the replacement's key is already recorded")
			}
			node = n
			r.note("node %s replaces its failed peer node %s: the replacement takes the management address %s, transit %s, loopback %s and link %s",
				n.ID, n.Peer.ID, n.Peer.Management, n.Peer.Transit, n.Peer.Loopback, n.Peer.Link)
			return nil
		}},
		{name: ReplaceSteps[1], do: func(ctx context.Context, r *run) error {
			node.Peer.WireGuardKey = in.PeerWireGuardKey
			if h := strings.TrimSpace(in.PeerHostname); h != "" {
				node.Peer.Hostname = h
			}
			_, err := r.nodeYAML(node, true)
			return err
		}},
		{name: ReplaceSteps[2], disrupts: "the pair link ha0 is recreated for the new key (the failed peer is not on it)", do: func(ctx context.Context, r *run) error {
			changed, err := r.linkFiles(node)
			if err != nil {
				return err
			}
			if !changed && !r.dry {
				r.note("the pair link already carries the replacement's key")
				return nil
			}
			if _, err := r.query(ctx, "ip", "link", "show", hanode.LinkInterface); err == nil {
				if _, err := r.cmd(ctx, "networkctl", "delete", hanode.LinkInterface); err != nil {
					return err
				}
			}
			if _, err := r.cmd(ctx, "networkctl", "reload"); err != nil {
				return err
			}
			return r.waitAddrs(ctx, hanode.LinkInterface, []netip.Addr{node.Link})
		}},
		{name: ReplaceSteps[3], do: func(ctx context.Context, r *run) error {
			r.note("next: send the bundle to the replacement (the web UI's pairing does), or `easyims-agent ha bundle --out FILE` here and `easyims-agent ha join --bundle FILE` on it")
			return nil
		}},
	}
	return e.runSteps(ctx, "EasyIMS HA: replace the failed peer", steps)
}

// SetTransitBFD turns OSPF BFD on the transit interface on or off for this
// node (node.yaml transit_bfd) and restarts its controller, which renders
// frr.conf again. The routing settings' BFD must be on as well; run it on
// both nodes.
func (e *Env) SetTransitBFD(ctx context.Context, on bool) error {
	return e.runSteps(ctx, "EasyIMS HA: transit BFD on this node", []step{
		{name: "Set transit_bfd", disrupts: "the HA controller restarts (about 2 s; it resumes its role) and FRR takes the new rendering through its reload delta", do: func(ctx context.Context, r *run) error {
			n, err := hanode.Load(r.path(hanode.Path))
			if err != nil {
				return fmt.Errorf("node identity: %w", err)
			}
			if n.TransitBFD == on {
				r.note("unchanged: transit_bfd is %t", on)
				return nil
			}
			n.TransitBFD = on
			b, err := marshalNode(n)
			if err != nil {
				return err
			}
			if _, err := r.write(file{path: hanode.Path, data: b, mode: 0o644}); err != nil {
				return err
			}
			if _, err := r.cmd(ctx, "systemctl", "try-restart", ControllerUnit); err != nil {
				return err
			}
			r.note("transit_bfd %t on this node; set the same on the other node", on)
			return nil
		}},
	})
}

// Archive is one thing a node set aside: the data a re-seed replaced
// (hadb.ArchiveDir, kind data, the oldest are pruned), or the identity and
// keys a dissolve or a leave took off the node (DissolvedDir, LeftDir;
// kinds dissolve and leave, never deleted).
type Archive struct {
	Name   string    `json:"name"`
	Kind   string    `json:"kind"`
	Path   string    `json:"path"`
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
	Bytes  int64     `json:"bytes"`
	// Unfinished: the dissolve or leave that made it stopped half-way (its
	// marker is still there); running it again finishes it.
	Unfinished bool `json:"unfinished,omitempty"`
}

// ListArchives lists the archives under root, newest first.
func ListArchives(root string) ([]Archive, error) {
	out := []Archive{}
	for _, k := range []struct{ dir, kind, reason string }{
		{hadb.ArchiveDir, "data", ""},
		{DissolvedDir, "dissolve", "the pair was dissolved on this node: its identity, keys and passwords"},
		{LeftDir, "leave", "this node left the pair: its identity, keys, passwords and HA state"},
	} {
		as, err := listArchiveDir(root, k.dir, k.kind, k.reason)
		if err != nil {
			return nil, err
		}
		out = append(out, as...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out, nil
}

func listArchiveDir(root, base, kind, reason string) ([]Archive, error) {
	dir := filepath.Join(root, base)
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Archive
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		a := Archive{Name: e.Name(), Kind: kind, Path: filepath.Join(base, e.Name()), Reason: reason}
		if t, err := time.Parse("20060102T150405Z", e.Name()); err == nil {
			a.At = t
		} else if fi, err := e.Info(); err == nil {
			a.At = fi.ModTime().UTC()
		}
		if b, err := os.ReadFile(filepath.Join(dir, e.Name(), "REASON")); err == nil {
			a.Reason = strings.TrimSpace(string(b))
		}
		for _, m := range []string{dissolvingMarker, leavingMarker} {
			if _, err := os.Stat(filepath.Join(dir, e.Name(), m)); err == nil && kind != "data" {
				a.Unfinished = true
			}
		}
		_ = filepath.WalkDir(filepath.Join(dir, e.Name()), func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if fi, err := d.Info(); err == nil {
					a.Bytes += fi.Size()
				}
			}
			return nil
		})
		out = append(out, a)
	}
	return out, nil
}

// redeployWaiting is a running redeploy's waiting note: the job, and what
// the API reports of it. A network change that waits for Keep on the
// Network page shows here, so the operator following the steps knows to
// keep it before it is rolled back.
func redeployWaiting(st hactl.RedeployStatus) string {
	why := fmt.Sprintf("deployment job %d running", st.JobID)
	if d := strings.TrimSpace(st.Detail); d != "" && d != fmt.Sprintf("job %d", st.JobID) {
		why += ": " + d
	}
	return why
}
