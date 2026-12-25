package hapair

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/hanet"
)

// Leave takes a node that is not active out of its pair: the node whose
// peer dissolved the pair or replaced it, or (with force) the failed node
// of a pair before a Replace. Dissolve runs on the node that stays; leave
// on the node that goes. It never redeploys: afterwards the node serves
// nothing, starts no IMS at boot, and offers a join code again.

// LeftDir keeps what a leave took off the node (the identity, the pair's
// keys and passwords, the controller's state): one directory per leave,
// root only. Nothing deletes it; `easyims-agent ha archives` lists it.
const LeftDir = "/var/lib/easyims/ha/left"

// leavingMarker marks a leave directory whose leave has not finished: a
// re-run goes on from it.
const leavingMarker = "LEAVING"

// LeaveSteps are the names of Leave's steps, in order.
var LeaveSteps = []string{
	"Check this node and the peer",
	"Stop the HA controller and the IMS",
	"Move the identity, the pair's keys and the HA state aside",
	"Remove the HA units and the pair link",
	"Release the databases (single-node settings)",
	"Clear the runtime state",
	"Summary",
}

// ErrLeaveNeedsForce starts the error of a leave that only --force (the
// typed confirmation in the web UI) may run: the peer is silent, or it
// reports this node lost.
var ErrLeaveNeedsForce = errors.New("leaving needs --force")

// LeaveInput is what the operator asked.
type LeaveInput struct {
	// Force: leave although the peer is silent, or reports this node lost
	// (this node is the failed one). Never when the peer still hears it.
	Force bool
}

// PeerAnswer is the other node's public GET /api/v1/ha/role.
type PeerAnswer struct {
	Paired            bool   `json:"paired"`
	Node              string `json:"node"`
	Role              string `json:"role"`
	PeerWireGuardKey  string `json:"peer_wireguard_key"`
	PeerLost          bool   `json:"peer_lost"`
	PeerSilentSeconds *int64 `json:"peer_silent_seconds"`
}

// HTTPPeerRole asks a node's web UI (on port) for its role. The endpoint is
// public and holds no secret; the certificate is not checked (each node has
// its own, self-signed by default). A forged answer could at most let an
// operator, who signed in or is root, take this node out of its pair, which
// --force allows anyway; it can never take an active node out.
func HTTPPeerRole(port uint16) func(ctx context.Context, a netip.Addr) (PeerAnswer, error) {
	hc := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}, //nolint:gosec // a public, secret-free answer (see above)
			Proxy:           nil,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context, a netip.Addr) (PeerAnswer, error) {
		var out PeerAnswer
		url := "https://" + netip.AddrPortFrom(a, port).String() + "/api/v1/ha/role"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return out, err
		}
		resp, err := hc.Do(req)
		if err != nil {
			return out, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return out, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out)
		return out, err
	}
}

// peerVerdict is what the peer's answers allow.
type peerVerdict int

const (
	leaveOK         peerVerdict = iota // the peer dissolved or replaced this node
	leaveNeedsForce                    // the peer is silent, or reports this node lost
	leaveRefused                       // the peer still counts this node and hears it
)

// peerReply is one path's answer (err set: no answer).
type peerReply struct {
	via string
	ans PeerAnswer
	err error
}

// judgePeer decides from the peer's answers on both paths. The strictest
// answer wins; no answer at all needs force.
func judgePeer(own string, peerID hanode.ID, replies []peerReply) (peerVerdict, string) {
	verdict, why, answered := leaveOK, "", false
	var silent []string
	worse := func(v peerVerdict, w string) {
		if !answered || v > verdict {
			verdict, why = v, w
		}
		answered = true
	}
	for _, r := range replies {
		if r.err != nil {
			silent = append(silent, r.via)
			continue
		}
		a := r.ans
		switch {
		case !a.Paired:
			worse(leaveOK, fmt.Sprintf("node %s answers on the %s path as a single node: it dissolved the pair", peerID, r.via))
		case a.PeerWireGuardKey != "" && a.PeerWireGuardKey != own:
			worse(leaveOK, fmt.Sprintf("node %s answers on the %s path paired with another node (another WireGuard key): it replaced this node", peerID, r.via))
		case a.Role == "unknown" || a.Role == "":
			worse(leaveRefused, fmt.Sprintf("node %s still counts this node as its peer, but its controller publishes no status, so it cannot say whether it hears this node: start its controller (easyims-ha.service), or power it off", peerID))
		case a.PeerLost && (a.PeerSilentSeconds == nil || *a.PeerSilentSeconds >= int64(peerGoneAfter/time.Second)):
			lost := "since its controller started"
			if a.PeerSilentSeconds != nil {
				lost = fmt.Sprintf("for %ds", *a.PeerSilentSeconds)
			}
			worse(leaveNeedsForce, fmt.Sprintf("node %s (%s) still counts this node as its peer and has not heard it %s: this node is the failed one. "+
				"Leave only with force; then Replace this node from node %s (or dissolve the pair there)", peerID, a.Role, lost, peerID))
		case a.PeerLost:
			worse(leaveRefused, fmt.Sprintf("node %s lost this node only %ds ago: try again once it has not heard this node for %s", peerID, *a.PeerSilentSeconds, peerGoneAfter))
		default:
			heard := "just now"
			if a.PeerSilentSeconds != nil {
				heard = fmt.Sprintf("%ds ago", *a.PeerSilentSeconds)
			}
			worse(leaveRefused, fmt.Sprintf("node %s (%s) still counts this node as its peer and hears it (last heard %s): leaving would take its standby away behind its back. "+
				"To take this node out, stop its controller (systemctl stop easyims-ha) and dissolve the pair on node %s, "+
				"or wait until node %s reports this node lost, leave with force and Replace it from node %s", peerID, a.Role, heard, peerID, peerID, peerID))
		}
	}
	if !answered {
		return leaveNeedsForce, fmt.Sprintf("node %s answers on neither path (%s): leaving now leaves the pair with no standby, and node %s, when it returns, runs alone (dissolve the pair on it, or Replace this node from it)",
			peerID, strings.Join(silent, ", "), peerID)
	}
	return verdict, why
}

// lastLeft is the newest leave directory ("" none).
func (r *run) lastLeft() string {
	ents, err := os.ReadDir(r.path(LeftDir))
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
	return filepath.Join(LeftDir, names[len(names)-1])
}

// notServing refuses a node that serves, or may be about to.
func (r *run) notServing(ctx context.Context) error {
	st, fresh, err := r.env.Status()
	if err == nil && fresh {
		switch st.Role {
		case ha.RoleActive, ha.RolePromoting:
			return fmt.Errorf("this node is %s: it serves the IMS. Switch over first (or dissolve the pair here to keep it as a single node)", st.Role)
		case ha.RoleDemoting:
			return errors.New("this node is demoting: wait until it is the standby")
		}
		if st.Action != nil {
			return fmt.Errorf("an action is in progress (%s): try again when it is done", st.Action.Kind)
		}
	}
	// The controller may be stopped: the IMS must not run here either.
	if out, err := r.query(ctx, "systemctl", "is-active", hanode.ActiveTarget); err == nil && strings.TrimSpace(out) == "active" {
		return fmt.Errorf("%s is active: the IMS runs on this node. Switch over first", hanode.ActiveTarget)
	}
	return nil
}

// Leave takes this node, which is not active, out of its pair (see above).
func (e *Env) Leave(ctx context.Context, in LeaveInput) error {
	var node hanode.Node
	var dir, verdictNote string
	forced := false
	steps := []step{
		{name: LeaveSteps[0], do: func(ctx context.Context, r *run) error {
			// A leave that stopped half-way goes on from its directory.
			if last := r.lastLeft(); last != "" && r.exists(filepath.Join(last, leavingMarker)) {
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
				r.note("continuing the leave started in %s", dir)
				return nil
			}
			if err := r.netPending(); err != nil {
				return err
			}
			if err := r.notServing(ctx); err != nil {
				return err
			}
			own, err := r.ownWireGuardPublic()
			if err != nil {
				return fmt.Errorf("this node's WireGuard key: %w", err)
			}
			if r.env.PeerRole == nil {
				return errors.New("no way to ask the peer in this environment")
			}
			var replies []peerReply
			for _, p := range []struct {
				via string
				a   netip.Addr
			}{{"management", n.Peer.Management}, {"pair link", n.Peer.Link}} {
				if !p.a.IsValid() {
					continue
				}
				ans, err := r.env.PeerRole(ctx, p.a)
				replies = append(replies, peerReply{via: fmt.Sprintf("%s (%s)", p.via, p.a), ans: ans, err: err})
				if err != nil {
					r.note("node %s on the %s path (%s): no answer", n.Peer.ID, p.via, p.a)
				}
			}
			v, why := judgePeer(own, n.Peer.ID, replies)
			switch {
			case v == leaveRefused:
				return errors.New(why)
			case v == leaveNeedsForce && !in.Force:
				return fmt.Errorf("%w: %s", ErrLeaveNeedsForce, why)
			case v == leaveNeedsForce:
				forced = true
				r.note("forced: %s", why)
			default:
				r.note("%s", why)
			}
			verdictNote = why
			dir = filepath.Join(LeftDir, r.env.Now().UTC().Format("20060102T150405Z"))
			if r.dry {
				r.note("would keep the identity, the pair's keys and passwords and the HA state in %s (root only)", dir)
				return nil
			}
			if err := os.MkdirAll(r.path(dir), 0o700); err != nil {
				return err
			}
			reason := "left the pair: " + why
			if forced {
				reason = "left the pair (forced): " + why
			}
			if _, err := r.write(file{path: filepath.Join(dir, "REASON"), data: []byte(reason + "\n"), mode: 0o600, dirMode: 0o700}); err != nil {
				return err
			}
			_, err = r.write(file{path: filepath.Join(dir, leavingMarker), data: []byte(r.env.Now().UTC().Format(time.RFC3339) + "\n"), mode: 0o600, dirMode: 0o700})
			return err
		}},
		{name: LeaveSteps[1], disrupts: "nothing: this node serves nothing (a clean stop disarms the softdog)", do: func(ctx context.Context, r *run) error {
			if err := r.stopController(ctx); err != nil {
				return err
			}
			// The IMS units the active target owns: stopped, and with the
			// target's links gone (step 4) nothing starts them at boot. A
			// leave that goes on after step 4 finds the target removed
			// (systemctl refuses to stop a unit it cannot load): the first
			// run stopped the IMS already.
			if !r.exists(hanet.TargetPath) {
				r.note("%s is already removed: an earlier run stopped the IMS", hanode.ActiveTarget)
				return nil
			}
			units := []string{hanode.ActiveTarget}
			if ents, err := os.ReadDir(r.path(hanode.ActiveTargetWants)); err == nil {
				for _, e := range ents {
					units = append(units, e.Name())
				}
			}
			_, err := r.cmd(ctx, "systemctl", append([]string{"stop"}, units...)...)
			return err
		}},
		{name: LeaveSteps[2], do: func(ctx context.Context, r *run) error {
			return r.moveIdentity(dir, true)
		}},
		{name: LeaveSteps[3], disrupts: "the pair link ha0 goes down", do: func(ctx context.Context, r *run) error {
			return r.removeHAUnits(ctx, node)
		}},
		{name: LeaveSteps[4], disrupts: "nothing restarts: the files take effect at the next start", do: func(ctx context.Context, r *run) error {
			return r.releaseData(ctx, node)
		}},
		{name: LeaveSteps[5], do: func(ctx context.Context, r *run) error {
			return r.clearRuntime()
		}},
		{name: LeaveSteps[6], do: func(ctx context.Context, r *run) error {
			r.note("this node left the pair: it serves nothing and starts no IMS at boot (nothing was redeployed)")
			r.note("the old identity, keys, passwords and HA state are in %s (root only; easyims-agent ha archives lists it)", orNone(dir))
			r.note("the databases keep their contents; a new pairing or a Replace re-seeds them from the active node")
			r.note("to pair again: create a join code on this node's High availability page and enter it on the active node (Make a pair, or Replace)")
			if forced {
				r.note("node %s still counts this node as its peer: Replace this node from node %s, or dissolve the pair there", node.Peer.ID, node.Peer.ID)
			}
			if verdictNote == "" && dir != "" {
				if b, err := r.read(filepath.Join(dir, "REASON")); err == nil {
					r.note("%s", strings.TrimSpace(string(b)))
				}
			}
			if dir != "" {
				if _, err := r.remove(filepath.Join(dir, leavingMarker)); err != nil {
					return err
				}
			}
			return nil
		}},
	}
	title := "EasyIMS HA: leave the pair (this node stops being part of it)"
	if in.Force {
		title += ", forced"
	}
	return e.runSteps(ctx, title, steps)
}
