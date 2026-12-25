package hapair

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
)

// Rotating the pair link's WireGuard keys on a running pair.
//
// Both nodes can change one key each (or one node only). The new keys are
// made and staged first; nothing on the wire changes until both nodes have
// agreed (prepare). Then both switch within about a second of each other
// (commit): the key files and node.yaml's peer key change, ha0 is deleted
// and networkd makes it again, which is how a replacement's key is put on
// the link as well. Each node keeps its old keys in a root-only state file
// until the other has confirmed the new link, and puts them back when the
// confirmation does not come (this node's own watchdog does it too, for the
// node that cannot be reached). The management heartbeat carries the pair
// meanwhile: the controller counts the peer lost only when neither path
// heard it for the peer-lost time (3 s), and a heard path is enough.

// Fixed values of the rotation.
const (
	// RekeyDir keeps the rotation's state (root only); it exists only
	// between prepare and the end of the rotation.
	RekeyDir = "/var/lib/easyims/ha/rekey"
	// RekeyStateFile is the state's file.
	RekeyStateFile = RekeyDir + "/state.json"
	// rekeyApplyDelay: the commit tells the other node to switch this long
	// after it answers; this node waits the same, so the two switch together.
	rekeyApplyDelay = 1500 * time.Millisecond
	// rekeyRollbackAfter: a switched node that was not confirmed within this
	// time puts its old keys back by itself.
	rekeyRollbackAfter = 90 * time.Second
	// rekeyPrepareTTL: staged keys that were never switched are dropped
	// after this long.
	rekeyPrepareTTL = 10 * time.Minute
)

// Scopes of a rotation (RekeyInput.Scope).
const (
	RekeyBoth     = "both" // both nodes get a new key (the default)
	RekeyThis     = "this" // only the node the command runs on
	RekeyPeerOnly = "peer" // only the other node
)

// RekeySteps are the names of Rekey's steps, in order.
var RekeySteps = []string{
	"Check this node and the peer",
	"Make the new keys and stage them on both nodes",
	"Switch the pair link to the new keys",
	"Confirm the pair link on both nodes",
	"Summary",
}

// RekeyInput says whose key is replaced.
type RekeyInput struct {
	// Scope is both (default), this or peer.
	Scope string
}

func (in RekeyInput) rotation() (self, peer bool, err error) {
	switch strings.TrimSpace(in.Scope) {
	case "", RekeyBoth:
		return true, true, nil
	case RekeyThis:
		return true, false, nil
	case RekeyPeerOnly:
		return false, true, nil
	}
	return false, false, fmt.Errorf("scope %q: both, this or peer", in.Scope)
}

// rekeyState is what a node keeps between prepare and the end. It holds
// the old and the new private key: root only, shredded at the end.
type rekeyState struct {
	ID    string `json:"id"`
	Role  string `json:"role"`  // initiator or responder
	Phase string `json:"phase"` // prepared, committed
	// OldOwn and NewOwn are private keys; NewOwn is "" when this node's
	// key is not rotated.
	OldOwn      string    `json:"old_own"`
	NewOwn      string    `json:"new_own,omitempty"`
	OldPeerPub  string    `json:"old_peer_pub"`
	NewPeerPub  string    `json:"new_peer_pub"`
	AppliedAt   time.Time `json:"applied_at,omitempty"`
	ExpiresAt   time.Time `json:"expires_at"`
	Started     time.Time `json:"started"`
	PeerRotates bool      `json:"peer_rotates"`
}

// rekeyLocks keep a node's rotation state and the messages to it in order
// (the other node's messages, the switch they start, the watchdog; the
// rotation's own steps are serialised by the agent).
var rekeyLocks sync.Map

// lockRekey takes this host's lock (per Root: tests run two hosts in one process).
func (e *Env) lockRekey() func() {
	v, _ := rekeyLocks.LoadOrStore(e.Root, &sync.Mutex{})
	m := v.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}

func (r *run) loadRekey() (*rekeyState, error) {
	b, err := r.read(RekeyStateFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st rekeyState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", RekeyStateFile, err)
	}
	return &st, nil
}

func (r *run) saveRekey(st *rekeyState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = r.write(secretFile(RekeyStateFile, append(b, '\n')))
	return err
}

// shredRekey overwrites and removes the state: it holds the old private key,
// which must not stay on the host.
func (r *run) shredRekey() error {
	p := r.path(RekeyStateFile)
	fi, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !r.dry {
		_ = os.WriteFile(p, make([]byte, fi.Size()), 0o600)
	}
	_, err = r.remove(RekeyStateFile)
	if !r.dry {
		_ = os.Remove(r.path(RekeyDir)) // only when empty
	}
	return err
}

// rekeySwitch puts a pair of keys on the pair link: the key file (when
// ownPriv is given), node.yaml's peer key, the link's files, and ha0 made
// again. ha0 is down from the deletion until networkd has put it up.
func (r *run) rekeySwitch(ctx context.Context, ownPriv, peerPub string) error {
	node, err := hanode.Load(r.path(hanode.Path))
	if err != nil {
		return fmt.Errorf("node identity: %w", err)
	}
	if ownPriv != "" {
		if _, err := r.write(file{path: hanode.WireGuardKeyFile, data: []byte(ownPriv + "\n"), mode: 0o640, group: WireGuardGroup}); err != nil {
			return err
		}
	}
	node.Peer.WireGuardKey = peerPub
	if _, err := r.nodeYAML(node, true); err != nil {
		return err
	}
	if _, err := r.linkFiles(node); err != nil {
		return err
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
}

// rekeyLinkUp waits until the controller heard the peer on the pair link
// after since: the new keys agree on both ends.
func (r *run) rekeyLinkUp(ctx context.Context, since time.Time) error {
	if r.dry {
		r.note("would wait until the controller hears the peer on %s again", hanode.LinkInterface)
		return nil
	}
	return r.until(ctx, r.env.wait(r.env.RekeyWait, 40*time.Second), func() (bool, string, error) {
		st, ok, err := r.env.Status()
		switch {
		case err != nil:
			return false, "", fmt.Errorf("the controller's status: %w", err)
		case !ok:
			return false, "the controller's status is stale", nil
		case !st.Peer.SeenLink.After(since):
			return false, "no heartbeat from the peer on the pair link yet", nil
		}
		return true, "", nil
	})
}

// rekeyRestore puts the old keys back on this node and forgets the state.
func (r *run) rekeyRestore(ctx context.Context, st *rekeyState) error {
	if st.Phase == "committed" {
		own := ""
		if st.NewOwn != "" {
			own = st.OldOwn
		}
		if err := r.rekeySwitch(ctx, own, st.OldPeerPub); err != nil {
			return fmt.Errorf("putting the old keys back: %w", err)
		}
		r.note("the old keys are back on the pair link")
	} else {
		r.note("nothing was switched here: the staged keys are dropped")
	}
	return r.shredRekey()
}

// Rekey rotates the WireGuard keys of the pair link on a running pair, as
// the node it runs on: both nodes' keys (the default) or one. It refuses
// while the peer is not heard on the management path, because that path
// carries the pair while ha0 is down and the new public keys travel on it.
func (e *Env) Rekey(ctx context.Context, in RekeyInput) error {
	self, peer, err := in.rotation()
	if err != nil {
		return err
	}
	var node hanode.Node
	var st *rekeyState
	var switchedAt time.Time
	steps := []step{
		{name: RekeySteps[0], do: func(ctx context.Context, r *run) error {
			n, err := hanode.Load(r.path(hanode.Path))
			if err != nil {
				return fmt.Errorf("node identity: %w", err)
			}
			node = n
			if err := r.netPending(); err != nil {
				return err
			}
			cur, err := r.loadRekey()
			if err != nil {
				return err
			}
			if cur != nil {
				if cur.Role != "initiator" {
					return errors.New("the other node started a rotation that is not finished: wait for it, or abort it there")
				}
				st = cur
				r.note("an earlier rotation (%s) is %s: going on from there", st.ID, st.Phase)
				return nil
			}
			if r.dry {
				r.note("would check the controller, and that the other node (%s) answers on the management network", n.Peer.Management)
				return nil
			}
			cs, fresh, err := r.env.Status()
			switch {
			case err != nil:
				return fmt.Errorf("the controller's status: %w (is %s running?)", err, ControllerUnit)
			case !fresh:
				return fmt.Errorf("the controller's status is stale: start %s first", ControllerUnit)
			case cs.Action != nil:
				return fmt.Errorf("an action is in progress (%s): try again when it is done", cs.Action.Kind)
			case cs.Peer.Lost:
				return errors.New("the peer is lost: a rotation needs the other node (to replace a failed node, use Replace)")
			case cs.Peer.SeenMgmt.IsZero() || r.env.Now().Sub(cs.Peer.SeenMgmt) > 5*time.Second:
				return errors.New("the peer was not heard on the management path in the last 5 s: that path carries the pair while the pair link changes")
			}
			r.note("node %s (%s): the peer %s is heard on the management path; the pair link's keys change on %s",
				n.ID, cs.Role, n.Peer.Management, rekeyWho(self, peer, n))
			return nil
		}},
		{name: RekeySteps[1], do: func(ctx context.Context, r *run) error {
			if st != nil {
				r.note("the keys of rotation %s are already staged", st.ID)
				return nil
			}
			oldOwn, err := r.read(hanode.WireGuardKeyFile)
			if err != nil {
				return fmt.Errorf("this node's WireGuard key: %w", err)
			}
			ns := &rekeyState{ID: newRekeyID(), Role: "initiator", Phase: "prepared", OldOwn: strings.TrimSpace(string(oldOwn)),
				OldPeerPub: node.Peer.WireGuardKey, NewPeerPub: node.Peer.WireGuardKey, PeerRotates: peer,
				Started: r.env.Now().UTC(), ExpiresAt: r.env.Now().UTC().Add(rekeyPrepareTTL)}
			senderKey := ""
			if self {
				if ns.NewOwn, err = NewWireGuardKey(); err != nil {
					return err
				}
				if senderKey, err = WireGuardPublic(ns.NewOwn); err != nil {
					return err
				}
			}
			if r.dry {
				r.note("would make a new key for %s, ask the other node to make one for itself and tell its public key (the proof is the pair key)", rekeyWho(self, peer, node))
				return nil
			}
			if err := r.saveRekey(ns); err != nil {
				return err
			}
			rep, err := r.rekeyCall(ctx, node, RekeyMsg{Op: RekeyPrepare, ID: ns.ID, RotatePeer: peer, SenderKey: senderKey})
			if err != nil {
				_ = r.shredRekey()
				return fmt.Errorf("%w; nothing was changed", err)
			}
			if pub, perr := ParseWireGuardKey(rep.NewKey); perr != nil || len(pub) != 32 {
				_, _ = r.rekeyCall(ctx, node, RekeyMsg{Op: RekeyAbort, ID: ns.ID})
				_ = r.shredRekey()
				return errors.New("the other node sent no usable public key; nothing was changed")
			}
			if peer && rep.NewKey == node.Peer.WireGuardKey {
				_, _ = r.rekeyCall(ctx, node, RekeyMsg{Op: RekeyAbort, ID: ns.ID})
				_ = r.shredRekey()
				return errors.New("the other node did not make a new key; nothing was changed")
			}
			ns.NewPeerPub = rep.NewKey
			if err := r.saveRekey(ns); err != nil {
				return err
			}
			st = ns
			r.note("both nodes hold their staged keys; the pair link still runs on the old ones")
			return nil
		}},
		{name: RekeySteps[2], disrupts: "the pair link ha0 is down for about 2 to 5 s (both nodes switch within about a second of each other); the management heartbeat keeps the pair up and the network functions keep serving; database replication reconnects by itself", do: func(ctx context.Context, r *run) error {
			if r.dry {
				r.note("would tell the other node to switch in %s, switch this node at the same moment (new key files, node.yaml's peer key, ha0 made again)", rekeyApplyDelay)
				return nil
			}
			if st == nil {
				return errors.New("no staged keys")
			}
			if st.Phase == "prepared" {
				if _, err := r.rekeyCall(ctx, node, RekeyMsg{Op: RekeyCommit, ID: st.ID, ApplyInMS: int(rekeyApplyDelay / time.Millisecond)}); err != nil {
					_, _ = r.rekeyCall(ctx, node, RekeyMsg{Op: RekeyAbort, ID: st.ID})
					_ = r.shredRekey()
					return fmt.Errorf("%w; nothing was switched", err)
				}
				st.Phase = "committed"
				st.ExpiresAt = r.env.Now().UTC().Add(rekeyRollbackAfter)
				if err := r.saveRekey(st); err != nil {
					return err
				}
				// The other node switches in rekeyApplyDelay: so does this one.
				r.env.Sleep(ctx, rekeyApplyDelay)
			}
			if st.AppliedAt.IsZero() {
				if err := r.rekeySwitch(ctx, st.NewOwn, st.NewPeerPub); err != nil {
					return r.rekeyRollback(ctx, node, st, err)
				}
				st.AppliedAt = r.env.Now().UTC()
				if err := r.saveRekey(st); err != nil {
					return err
				}
			}
			switchedAt = st.AppliedAt
			return nil
		}},
		{name: RekeySteps[3], do: func(ctx context.Context, r *run) error {
			if r.dry {
				r.note("would wait for the controller to hear the peer on %s again, ask the other node to confirm its side, and keep the new keys (the old ones are shredded); if that fails both nodes put the old keys back", hanode.LinkInterface)
				return nil
			}
			if st == nil {
				return errors.New("no staged keys")
			}
			if switchedAt.IsZero() {
				switchedAt = st.AppliedAt
			}
			if err := r.rekeyLinkUp(ctx, switchedAt); err != nil {
				return r.rekeyRollback(ctx, node, st, fmt.Errorf("the pair link did not come up with the new keys: %w", err))
			}
			if _, err := r.rekeyCall(ctx, node, RekeyMsg{Op: RekeyConfirm, ID: st.ID}); err != nil {
				return r.rekeyRollback(ctx, node, st, err)
			}
			if err := r.shredRekey(); err != nil {
				return err
			}
			r.note("the pair link runs on the new keys; the old ones are gone from this node")
			return nil
		}},
		{name: RekeySteps[4], do: func(ctx context.Context, r *run) error {
			r.note("rotated: %s", rekeyWho(self, peer, node))
			r.note("an old key that was exposed no longer opens the pair link; the pair key (heartbeats) and the passwords are not changed by this")
			return nil
		}},
	}
	return e.runSteps(ctx, "EasyIMS HA: rotate the pair link keys", steps)
}

func rekeyWho(self, peer bool, n hanode.Node) string {
	switch {
	case self && peer:
		return fmt.Sprintf("both nodes (%s and %s)", n.ID, n.Peer.ID)
	case self:
		return "node " + string(n.ID)
	}
	return "node " + string(n.Peer.ID)
}

// rekeyRollback puts the old keys back here, asks the other node to do the
// same, and returns the reason as the step's failure.
func (r *run) rekeyRollback(ctx context.Context, node hanode.Node, st *rekeyState, why error) error {
	r.note("rolling back: %v", why)
	rerr := r.rekeyRestore(ctx, st)
	if _, err := r.rekeyCall(ctx, node, RekeyMsg{Op: RekeyAbort, ID: st.ID}); err != nil {
		r.note("the other node could not be told (%v): it puts its old keys back by itself within %s", err, rekeyRollbackAfter)
	} else {
		r.note("the other node put its old keys back")
	}
	if rerr != nil {
		return fmt.Errorf("%w; and %v", why, rerr)
	}
	return fmt.Errorf("rolled back to the old keys: %w", why)
}

// ------------------------------------------------------------ the other node

// RekeyRespond answers a rotation message from the other node. after, when
// not nil, runs once the answer is sent (the commit's switch).
func (e *Env) RekeyRespond(ctx context.Context, m RekeyMsg) (rep RekeyReply, after func()) {
	defer e.lockRekey()()
	r := &run{env: e}
	refuse := func(key []byte, format string, args ...any) (RekeyReply, func()) {
		if key == nil {
			return RekeyReply{ID: m.ID, Op: m.Op, Nonce: m.Nonce, Error: "refused"}, nil
		}
		return replyTo(m, key, false, fmt.Sprintf(format, args...), ""), nil
	}
	node, err := hanode.Load(r.path(hanode.Path))
	if err != nil {
		return refuse(nil, "")
	}
	pk, err := r.read(ha.PairKeyFile)
	if err != nil {
		return refuse(nil, "")
	}
	key, err := rekeyMACKey(string(pk))
	if err != nil || !validMsg(m, key) {
		// No proof, no answer that says anything.
		return refuse(nil, "")
	}
	now := e.Now()
	if d := now.Sub(m.At); d > rekeySkew || d < -rekeySkew {
		return refuse(key, "the message is %s from this node's clock (limit %s): check the clocks", d.Round(time.Second), rekeySkew)
	}
	if !fresh(m.Nonce, now) {
		return refuse(key, "a message with this nonce was seen already")
	}
	if m.From != string(node.Peer.ID) {
		return refuse(key, "the message is from node %q, this node's peer is %q", m.From, node.Peer.ID)
	}
	st, err := r.loadRekey()
	if err != nil {
		return refuse(key, "%v", err)
	}
	// A staged but never switched rotation that ran out is dropped.
	if st != nil && st.Phase == "prepared" && now.After(st.ExpiresAt) {
		_ = r.shredRekey()
		st = nil
	}
	switch m.Op {
	case RekeyPrepare:
		if st != nil && st.Phase == "committed" {
			return refuse(key, "a rotation (%s) is switched here and not finished", st.ID)
		}
		if m.SenderKey != "" {
			if _, err := ParseWireGuardKey(m.SenderKey); err != nil {
				return refuse(key, "sender_key: %v", err)
			}
		}
		oldOwn, err := r.read(hanode.WireGuardKeyFile)
		if err != nil {
			return refuse(key, "this node's WireGuard key: %v", err)
		}
		ns := &rekeyState{ID: m.ID, Role: "responder", Phase: "prepared", OldOwn: strings.TrimSpace(string(oldOwn)),
			OldPeerPub: node.Peer.WireGuardKey, NewPeerPub: node.Peer.WireGuardKey, Started: now.UTC(), ExpiresAt: now.UTC().Add(rekeyPrepareTTL)}
		if m.SenderKey != "" {
			ns.NewPeerPub = m.SenderKey
		}
		pub, err := WireGuardPublic(ns.OldOwn)
		if err != nil {
			return refuse(key, "this node's WireGuard key: %v", err)
		}
		if m.RotatePeer {
			if ns.NewOwn, err = NewWireGuardKey(); err != nil {
				return refuse(key, "%v", err)
			}
			if pub, err = WireGuardPublic(ns.NewOwn); err != nil {
				return refuse(key, "%v", err)
			}
		}
		if err := r.saveRekey(ns); err != nil {
			return refuse(key, "%v", err)
		}
		return replyTo(m, key, true, "", pub), nil
	case RekeyCommit:
		if st == nil || st.ID != m.ID || st.Phase != "prepared" {
			return refuse(key, "no prepared rotation %s here", m.ID)
		}
		st.Phase = "committed"
		st.ExpiresAt = now.UTC().Add(rekeyRollbackAfter)
		if err := r.saveRekey(st); err != nil {
			return refuse(key, "%v", err)
		}
		id := st.ID
		delay := time.Duration(m.ApplyInMS) * time.Millisecond
		return replyTo(m, key, true, "", ""), func() {
			e.Sleep(context.WithoutCancel(ctx), delay)
			defer e.lockRekey()()
			rr := &run{env: e}
			cur, err := rr.loadRekey()
			if err != nil || cur == nil || cur.ID != id || cur.Phase != "committed" || !cur.AppliedAt.IsZero() {
				return
			}
			if err := rr.rekeySwitch(context.WithoutCancel(ctx), cur.NewOwn, cur.NewPeerPub); err != nil {
				fmt.Fprintf(e.out(), "rekey %s: the switch failed: %v\n", id, err)
				return
			}
			cur.AppliedAt = e.Now().UTC()
			_ = rr.saveRekey(cur)
		}
	case RekeyConfirm:
		if st == nil || st.ID != m.ID || st.Phase != "committed" {
			return refuse(key, "no switched rotation %s here", m.ID)
		}
		if st.AppliedAt.IsZero() {
			return refuse(key, "the switch has not run here yet")
		}
		// This node's lock is held: the check only reads.
		if err := r.rekeyLinkUp(ctx, st.AppliedAt); err != nil {
			return refuse(key, "this node does not hear the peer on the pair link: %v", err)
		}
		if err := r.shredRekey(); err != nil {
			return refuse(key, "%v", err)
		}
		return replyTo(m, key, true, "", ""), nil
	case RekeyAbort:
		if st == nil || st.ID != m.ID {
			// Nothing of this rotation is here: that is what abort wants.
			return replyTo(m, key, true, "", ""), nil
		}
		if err := r.rekeyRestore(ctx, st); err != nil {
			return refuse(key, "%v", err)
		}
		return replyTo(m, key, true, "", ""), nil
	}
	return refuse(key, "unknown operation %q", m.Op)
}

// RekeyExpire is the watchdog: a switched rotation that was not confirmed in
// time puts its old keys back, a staged one that ran out is dropped. It
// reports what it did ("" nothing). The agent calls it every few seconds.
func (e *Env) RekeyExpire(ctx context.Context) (string, error) {
	defer e.lockRekey()()
	r := &run{env: e}
	st, err := r.loadRekey()
	if err != nil || st == nil || !e.Now().After(st.ExpiresAt) {
		return "", err
	}
	if st.Phase == "committed" {
		return "rotation " + st.ID + " was not confirmed in time: the old keys are put back", r.rekeyRestore(ctx, st)
	}
	return "rotation " + st.ID + " was never switched: the staged keys are dropped", r.shredRekey()
}
