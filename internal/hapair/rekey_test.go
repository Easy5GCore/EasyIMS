package hapair

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
)

// rekeyPair is two paired hosts joined by a fake wire: the rotation's
// messages go from one node's Env to the other's RekeyRespond, and the pair
// link counts as up when both nodes carry the other's public key.
type rekeyPair struct {
	t    *testing.T
	a, b *host
	// log is every message that crossed, in order ("a>prepare").
	log []string
	// failOp: sends of this operation fail (the other node unreachable).
	failOp string
	// skipSwitch: the other node accepts the commit but never switches.
	skipSwitch bool
	// denyConfirm: the other node refuses the confirmation.
	denyConfirm bool
}

func newRekeyPair(t *testing.T) *rekeyPair {
	t.Helper()
	a, _ := adopted(t)
	b := newHost(t)
	b.local = []netip.Addr{mgmtB}
	var out bytes.Buffer
	bPub, err := b.env(&out, false).Keygen(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	aPub, err := WireGuardPublic(strings.TrimSpace(a.get(hanode.WireGuardKeyFile)))
	if err != nil {
		t.Fatal(err)
	}
	// Node a knows b's key; b's identity is the mirror image.
	an, _ := hanode.Load(a.path(hanode.Path))
	an.Peer.WireGuardKey = bPub
	ab, _ := marshalNode(an)
	a.put(hanode.Path, string(ab), 0o644)
	a.put(hanode.ConfigDir+"/pair.key", "", 0o600)
	pk, _ := NewPairKey()
	a.put(ha.PairKeyFile, pk+"\n", 0o600)
	b.put(ha.PairKeyFile, pk+"\n", 0o600)
	bn := Node(idB(bPub), idA())
	bn.Peer.WireGuardKey = aPub
	bb, err := marshalNode(bn)
	if err != nil {
		t.Fatal(err)
	}
	b.put(hanode.Path, string(bb), 0o644)
	p := &rekeyPair{t: t, a: a, b: b}
	for _, h := range []*host{a, b} {
		h.status = ha.Status{Node: "a", Role: ha.RoleActive, Term: 3, Updated: h.now, Routing: ha.RoutingStatus{Known: true, Attached: true}}
		h.fresh = true
	}
	b.status.Node, b.status.Role = "b", ha.RoleStandby
	return p
}

// healthy: both nodes' keys match the other's public key (what WireGuard
// needs to complete a handshake).
func (p *rekeyPair) healthy() bool {
	pubOf := func(h *host) string {
		pub, _ := WireGuardPublic(strings.TrimSpace(h.get(hanode.WireGuardKeyFile)))
		return pub
	}
	an, _ := hanode.Load(p.a.path(hanode.Path))
	bn, _ := hanode.Load(p.b.path(hanode.Path))
	return an.Peer.WireGuardKey == pubOf(p.b) && bn.Peer.WireGuardKey == pubOf(p.a)
}

type wire struct {
	p    *rekeyPair
	from *host
	to   *host
	name string
}

func (w wire) Send(ctx context.Context, _ netip.Addr, m RekeyMsg) (RekeyReply, error) {
	w.p.log = append(w.p.log, w.name+">"+m.Op)
	if m.Op == w.p.failOp {
		return RekeyReply{}, errors.New("connection refused")
	}
	var out bytes.Buffer
	e := w.p.env(w.to, &out, false)
	if w.p.denyConfirm && m.Op == RekeyConfirm {
		return RekeyReply{}, errors.New("HTTP 503")
	}
	rep, after := e.RekeyRespond(ctx, m)
	if after != nil && !w.p.skipSwitch {
		after()
	}
	return rep, nil
}

// env is the host's environment with the pair's status and wire.
func (p *rekeyPair) env(h *host, out *bytes.Buffer, dry bool) *Env {
	e := h.env(out, dry)
	other, name, back := p.b, "a", "b"
	if h == p.b {
		other, name, back = p.a, "b", "a"
	}
	_ = back
	e.Peer = wire{p: p, from: h, to: other, name: name}
	e.Status = func() (ha.Status, bool, error) {
		st := h.status
		now := e.Now()
		st.Updated = now
		st.Peer.SeenMgmt = now
		if p.healthy() {
			st.Peer.SeenLink = now
		} else {
			st.Peer.SeenLink = time.Time{}
		}
		return st, true, nil
	}
	return e
}

func (p *rekeyPair) keys() (aPriv, bPriv string) {
	return strings.TrimSpace(p.a.get(hanode.WireGuardKeyFile)), strings.TrimSpace(p.b.get(hanode.WireGuardKeyFile))
}

func TestRekeyBothNodes(t *testing.T) {
	p := newRekeyPair(t)
	oldA, oldB := p.keys()
	if !p.healthy() {
		t.Fatal("the test pair starts unhealthy")
	}
	var out bytes.Buffer
	if err := p.env(p.a, &out, false).Rekey(context.Background(), RekeyInput{}); err != nil {
		t.Fatalf("rekey: %v\n%s", err, out.String())
	}
	newA, newB := p.keys()
	if newA == oldA || newB == oldB {
		t.Fatal("a key was not rotated")
	}
	if !p.healthy() {
		t.Fatal("the pair link keys do not match after the rotation")
	}
	// The link's files carry the new public keys.
	an, _ := hanode.Load(p.a.path(hanode.Path))
	bPub, _ := WireGuardPublic(newB)
	if an.Peer.WireGuardKey != bPub || !strings.Contains(p.a.get(filepath.Join(NetworkDir, "05-easyims-ha0.netdev")), bPub) {
		t.Error("node a's pair link does not carry node b's new key")
	}
	aPub, _ := WireGuardPublic(newA)
	if !strings.Contains(p.b.get(filepath.Join(NetworkDir, "05-easyims-ha0.netdev")), aPub) {
		t.Error("node b's pair link does not carry node a's new key")
	}
	// Message order, and the state is gone on both nodes.
	if got := strings.Join(p.log, ","); got != "a>prepare,a>commit,a>confirm" {
		t.Errorf("messages %s", got)
	}
	for _, h := range []*host{p.a, p.b} {
		if h.exists(RekeyStateFile) {
			t.Error("the rotation's state (it holds the old private key) is still there")
		}
	}
	// No old private key stays anywhere on either host.
	for _, h := range []*host{p.a, p.b} {
		for path, content := range tree(t, h.root) {
			if strings.Contains(content, oldA) || strings.Contains(content, oldB) {
				t.Errorf("an old private key is still in %s", path)
			}
		}
	}
	// ha0 is made again exactly once per node, after the commit.
	for name, h := range map[string]*host{"a": p.a, "b": p.b} {
		n := 0
		for _, e := range h.events {
			if e == "cmd networkctl delete "+hanode.LinkInterface {
				n++
			}
		}
		_ = name
		if n != 1 {
			t.Errorf("node %s deleted ha0 %d times: %q", name, n, h.events)
		}
	}
	noSecrets(t, out.String(), oldA, oldB, newA, newB)
	for _, s := range RekeySteps {
		if !strings.Contains(out.String(), s) {
			t.Errorf("step %q not in the log", s)
		}
	}
}

func TestRekeyThisNodeOnly(t *testing.T) {
	p := newRekeyPair(t)
	oldA, oldB := p.keys()
	var out bytes.Buffer
	if err := p.env(p.a, &out, false).Rekey(context.Background(), RekeyInput{Scope: RekeyThis}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	newA, newB := p.keys()
	if newA == oldA || newB != oldB || !p.healthy() {
		t.Errorf("a rotated %v, b kept %v, healthy %v", newA != oldA, newB == oldB, p.healthy())
	}
}

func TestRekeyThePeerOnly(t *testing.T) {
	p := newRekeyPair(t)
	oldA, oldB := p.keys()
	var out bytes.Buffer
	if err := p.env(p.a, &out, false).Rekey(context.Background(), RekeyInput{Scope: RekeyPeerOnly}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	newA, newB := p.keys()
	if newA != oldA || newB == oldB || !p.healthy() {
		t.Errorf("a kept %v, b rotated %v, healthy %v", newA == oldA, newB != oldB, p.healthy())
	}
}

func TestRekeyCanRunFromTheStandby(t *testing.T) {
	p := newRekeyPair(t)
	oldA, oldB := p.keys()
	var out bytes.Buffer
	if err := p.env(p.b, &out, false).Rekey(context.Background(), RekeyInput{}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	newA, newB := p.keys()
	if newA == oldA || newB == oldB || !p.healthy() {
		t.Error("the standby's rotation did not rotate both")
	}
}

func TestRekeyRefusesBadScope(t *testing.T) {
	p := newRekeyPair(t)
	var out bytes.Buffer
	if err := p.env(p.a, &out, false).Rekey(context.Background(), RekeyInput{Scope: "all"}); err == nil {
		t.Fatal("accepted scope all")
	}
}

func TestRekeyKeepsOldKeysUntilConfirmed(t *testing.T) {
	// The other node never switches: the link cannot come up with the new
	// keys, so this node puts the old ones back and tells the peer to do
	// the same. Both end on the old keys and a healthy link.
	p := newRekeyPair(t)
	oldA, oldB := p.keys()
	p.skipSwitch = true
	var out bytes.Buffer
	err := p.env(p.a, &out, false).Rekey(context.Background(), RekeyInput{})
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	newA, newB := p.keys()
	if newA != oldA || newB != oldB || !p.healthy() {
		t.Errorf("not restored: a %v b %v healthy %v", newA == oldA, newB == oldB, p.healthy())
	}
	for _, h := range []*host{p.a, p.b} {
		if h.exists(RekeyStateFile) {
			t.Error("the state is still there after the rollback")
		}
	}
	if got := strings.Join(p.log, ","); got != "a>prepare,a>commit,a>abort" {
		t.Errorf("messages %s", got)
	}
	noSecrets(t, out.String(), oldA, oldB)
}

func TestRekeyRollsBackWhenThePeerDoesNotConfirm(t *testing.T) {
	p := newRekeyPair(t)
	oldA, oldB := p.keys()
	p.denyConfirm = true
	var out bytes.Buffer
	err := p.env(p.a, &out, false).Rekey(context.Background(), RekeyInput{})
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	newA, newB := p.keys()
	if newA != oldA || newB != oldB || !p.healthy() {
		t.Error("the old keys are not back on both nodes")
	}
}

func TestRekeyPeerUnreachableChangesNothing(t *testing.T) {
	p := newRekeyPair(t)
	p.failOp = RekeyPrepare
	before := tree(t, p.a.root)
	var out bytes.Buffer
	if err := p.env(p.a, &out, false).Rekey(context.Background(), RekeyInput{}); err == nil {
		t.Fatal("rotated without the peer")
	}
	if after := tree(t, p.a.root); !mapsEqual(before, after) {
		t.Errorf("a refused rotation changed the host: %v", diffTrees(before, after))
	}
	// The commit cannot be delivered: nothing was switched either.
	p = newRekeyPair(t)
	oldA, oldB := p.keys()
	p.failOp = RekeyCommit
	if err := p.env(p.a, &out, false).Rekey(context.Background(), RekeyInput{}); err == nil {
		t.Fatal("rotated without the commit")
	}
	newA, newB := p.keys()
	if newA != oldA || newB != oldB || p.a.exists(RekeyStateFile) || p.b.exists(RekeyStateFile) {
		t.Error("a failed commit left something behind")
	}
	for _, e := range p.a.events {
		if strings.HasPrefix(e, "cmd networkctl delete") {
			t.Error("the pair link was taken down although the commit was not delivered")
		}
	}
}

func TestRekeyRefusesWhenThePeerIsNotHeard(t *testing.T) {
	p := newRekeyPair(t)
	e := p.env(p.a, &bytes.Buffer{}, false)
	e.Status = func() (ha.Status, bool, error) {
		st := p.a.status
		st.Peer.SeenMgmt = e.Now().Add(-time.Minute)
		return st, true, nil
	}
	if err := e.Rekey(context.Background(), RekeyInput{}); err == nil || !strings.Contains(err.Error(), "management path") {
		t.Fatalf("err %v", err)
	}
	e.Status = func() (ha.Status, bool, error) {
		st := p.a.status
		st.Peer.Lost, st.Peer.SeenMgmt = true, e.Now()
		return st, true, nil
	}
	if err := e.Rekey(context.Background(), RekeyInput{}); err == nil {
		t.Fatal("rotated with a lost peer")
	}
	if len(p.log) != 0 {
		t.Errorf("messages sent: %v", p.log)
	}
}

func TestRekeyDryRunChangesNothing(t *testing.T) {
	p := newRekeyPair(t)
	before := map[*host]map[string]string{p.a: tree(t, p.a.root), p.b: tree(t, p.b.root)}
	var out bytes.Buffer
	if err := p.env(p.a, &out, true).Rekey(context.Background(), RekeyInput{}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for h, b := range before {
		if !mapsEqual(b, tree(t, h.root)) {
			t.Error("a dry run changed a host")
		}
	}
	if len(p.log) != 0 {
		t.Errorf("a dry run sent %v", p.log)
	}
	for _, s := range RekeySteps {
		if !strings.Contains(out.String(), s) {
			t.Errorf("step %q missing from the dry run", s)
		}
	}
}

func TestRekeyMessagesAreAuthenticated(t *testing.T) {
	p := newRekeyPair(t)
	e := p.env(p.b, &bytes.Buffer{}, false)
	pk := strings.TrimSpace(p.b.get(string(ha.PairKeyFile)))
	key, _ := rekeyMACKey(pk)
	msg := func(k []byte, mod func(*RekeyMsg)) RekeyMsg {
		m := RekeyMsg{Op: RekeyAbort, ID: "x", From: "a", Nonce: newRekeyID(), At: e.Now().UTC()}
		if mod != nil {
			mod(&m)
		}
		return signMsg(m, k)
	}
	ok := func(m RekeyMsg) bool { r, _ := e.RekeyRespond(context.Background(), m); return r.OK }
	if !ok(msg(key, nil)) {
		t.Fatal("a good message was refused")
	}
	other, _ := NewPairKey()
	wrong, _ := rekeyMACKey(other)
	if ok(msg(wrong, nil)) {
		t.Error("a message with another pair key's proof was accepted")
	}
	r, _ := e.RekeyRespond(context.Background(), msg(wrong, nil))
	if r.Error != "refused" || r.NewKey != "" {
		t.Errorf("an unproven message got more than a refusal: %+v", r)
	}
	m := msg(key, nil)
	if !ok(m) || ok(m) {
		t.Error("a replay was accepted (or the first message refused)")
	}
	if ok(msg(key, func(m *RekeyMsg) { m.At = e.Now().Add(-time.Hour).UTC() })) {
		t.Error("a message an hour old was accepted")
	}
	if ok(msg(key, func(m *RekeyMsg) { m.From = "b" })) {
		t.Error("a message that claims to be this node's own was accepted")
	}
	tampered := msg(key, nil)
	tampered.SenderKey = "AAAA"
	if ok(tampered) {
		t.Error("a changed message kept its proof")
	}
}

func TestRekeyRepliesAreAuthenticated(t *testing.T) {
	// A peer that answers prepare with a key of its own making but a wrong
	// proof is refused: nothing is staged for it on this node past the check.
	p := newRekeyPair(t)
	p.failOp = ""
	e := p.env(p.a, &bytes.Buffer{}, false)
	e.Peer = forged{}
	oldA, _ := p.keys()
	if err := e.Rekey(context.Background(), RekeyInput{}); err == nil || !strings.Contains(err.Error(), "proof") {
		t.Fatalf("err %v", err)
	}
	if a, _ := p.keys(); a != oldA || p.a.exists(RekeyStateFile) {
		t.Error("a forged reply changed node a")
	}
}

type forged struct{}

func (forged) Send(_ context.Context, _ netip.Addr, m RekeyMsg) (RekeyReply, error) {
	_, pub := wgKey()
	return RekeyReply{ID: m.ID, Op: m.Op, Nonce: m.Nonce, OK: true, NewKey: pub, MAC: "bm90IGEgcHJvb2Y"}, nil
}

func wgKey() (string, string) {
	k, _ := NewWireGuardKey()
	pub, _ := WireGuardPublic(k)
	return k, pub
}

func TestRekeyWatchdogPutsTheOldKeysBack(t *testing.T) {
	// The initiator switched and went away: this node (the responder) was
	// switched by the commit and nobody confirms. After the rollback time it
	// puts its old key back by itself.
	p := newRekeyPair(t)
	oldA, oldB := p.keys()
	pk := strings.TrimSpace(p.b.get(string(ha.PairKeyFile)))
	key, _ := rekeyMACKey(pk)
	eb := p.env(p.b, &bytes.Buffer{}, false)
	aNew, aNewPub := wgKey()
	_ = aNew
	send := func(op string, mod func(*RekeyMsg)) (RekeyReply, func()) {
		m := RekeyMsg{Op: op, ID: "r1", From: "a", Nonce: newRekeyID(), At: eb.Now().UTC()}
		if mod != nil {
			mod(&m)
		}
		return eb.RekeyRespond(context.Background(), signMsg(m, key))
	}
	rep, _ := send(RekeyPrepare, func(m *RekeyMsg) { m.RotatePeer, m.SenderKey = true, aNewPub })
	if !rep.OK || rep.NewKey == "" {
		t.Fatalf("prepare: %+v", rep)
	}
	rep, after := send(RekeyCommit, func(m *RekeyMsg) { m.ApplyInMS = 10 })
	if !rep.OK || after == nil {
		t.Fatalf("commit: %+v", rep)
	}
	after()
	if _, newB := p.keys(); newB == oldB {
		t.Fatal("the commit did not switch node b")
	}
	// Not yet: nothing happens before the deadline.
	if msg, err := eb.RekeyExpire(context.Background()); msg != "" || err != nil {
		t.Fatalf("early expire: %q %v", msg, err)
	}
	p.b.mu.Lock()
	p.b.now = p.b.now.Add(rekeyRollbackAfter + time.Second)
	p.b.mu.Unlock()
	msg, err := eb.RekeyExpire(context.Background())
	if err != nil || !strings.Contains(msg, "put back") {
		t.Fatalf("expire: %q %v", msg, err)
	}
	if _, newB := p.keys(); newB != oldB || p.b.exists(RekeyStateFile) {
		t.Error("node b did not get its old key back")
	}
	_ = oldA
}

func TestRekeyStagedKeysExpire(t *testing.T) {
	p := newRekeyPair(t)
	pk := strings.TrimSpace(p.b.get(string(ha.PairKeyFile)))
	key, _ := rekeyMACKey(pk)
	eb := p.env(p.b, &bytes.Buffer{}, false)
	m := RekeyMsg{Op: RekeyPrepare, ID: "r2", From: "a", Nonce: newRekeyID(), At: eb.Now().UTC(), RotatePeer: true}
	if rep, _ := eb.RekeyRespond(context.Background(), signMsg(m, key)); !rep.OK {
		t.Fatalf("prepare: %+v", rep)
	}
	p.b.mu.Lock()
	p.b.now = p.b.now.Add(rekeyPrepareTTL + time.Second)
	p.b.mu.Unlock()
	if msg, err := eb.RekeyExpire(context.Background()); err != nil || msg == "" {
		t.Fatalf("expire: %q %v", msg, err)
	}
	if p.b.exists(RekeyStateFile) {
		t.Error("staged keys outlived their time")
	}
}

func diffTrees(a, b map[string]string) []string {
	var d []string
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			d = append(d, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			d = append(d, k)
		}
	}
	return d
}
