package hapair

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/hanet"
)

// joinedB is node b of a pair, the standby, hearing node a.
func joinedB(t *testing.T) *host {
	t.Helper()
	h, b := nodeB(t)
	h.seedAfter = 3
	var out bytes.Buffer
	if err := h.env(&out, false).Join(context.Background(), JoinInput{Bundle: b}); err != nil {
		t.Fatalf("join: %v\n%s", err, out.String())
	}
	h.put(ha.StateFile, `{"term":3,"last_active":false,"maintenance":false,"maintenance_version":0}`+"\n", 0o600)
	// The standby's rendering puts the active target and its links.
	h.put(hanet.TargetPath, hanet.TargetUnit(), 0o644)
	h.put(filepath.Join(hanode.ActiveTargetWants, "easyims-api.service"), "", 0o644)
	h.status = ha.Status{Node: "b", Role: ha.RoleStandby, Term: 3, Updated: h.now,
		Peer: ha.PeerView{Node: "a", Role: ha.RoleActive, SeenLink: h.now, SeenMgmt: h.now}}
	h.fresh = true
	h.events = nil
	return h
}

// ownKey is this node's WireGuard public key.
func ownKey(t *testing.T, h *host) string {
	t.Helper()
	k, err := WireGuardPublic(h.get(hanode.WireGuardKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func secs(n int64) *int64 { return &n }

// leaveEnv answers the peer's role on its management address and its pair
// link address with ans (nil: no answer on that path).
func (h *host) leaveEnv(out *bytes.Buffer, dry bool, mgmt, link *PeerAnswer) *Env {
	e := h.env(out, dry)
	e.PeerRole = func(_ context.Context, a netip.Addr) (PeerAnswer, error) {
		switch {
		case a == mgmtA && mgmt != nil:
			return *mgmt, nil
		case a == linkA && link != nil:
			return *link, nil
		}
		return PeerAnswer{}, errors.New("connect: no route to host")
	}
	return e
}

func TestLeaveAfterThePeerDissolved(t *testing.T) {
	h := joinedB(t)
	single := &PeerAnswer{Paired: false}
	var out bytes.Buffer
	if err := h.leaveEnv(&out, false, single, nil).Leave(context.Background(), LeaveInput{}); err != nil {
		t.Fatalf("leave: %v\n%s", err, out.String())
	}
	// No identity: the join-code offer works again.
	for _, p := range []string{hanode.Path, hanode.ConfigDir, hanode.WireGuardKeyFile, ha.StateFile, SoftdogLoadFile, NoAutoUpgradeFile,
		hanet.TargetPath, hanode.ActiveTargetWants, hanode.ActiveMarker, filepath.Join(NetworkDir, "05-easyims-ha0.netdev")} {
		if h.exists(p) {
			t.Errorf("%s is still there", p)
		}
	}
	dirs, _ := os.ReadDir(h.path(LeftDir))
	if len(dirs) != 1 {
		t.Fatalf("left dirs %v", dirs)
	}
	kept := filepath.Join(LeftDir, dirs[0].Name())
	for _, f := range []string{"node.yaml", filepath.Join("ha", filepath.Base(ha.PairKeyFile)), filepath.Base(hanode.WireGuardKeyFile), filepath.Base(ha.StateFile), "REASON"} {
		if !h.exists(filepath.Join(kept, f)) {
			t.Errorf("not kept: %s (%v)", f, tree(t, h.path(kept)))
		}
	}
	if h.exists(filepath.Join(kept, leavingMarker)) {
		t.Error("the marker of an unfinished leave stayed")
	}
	if !strings.Contains(h.get(filepath.Join(kept, "REASON")), "dissolved the pair") {
		t.Errorf("reason %q", h.get(filepath.Join(kept, "REASON")))
	}
	stop := indexOf(t, h.events, "cmd systemctl disable --now "+ControllerUnit+" "+RenderTimer)
	core := indexOf(t, h.events, "cmd systemctl stop "+hanode.ActiveTarget)
	release := indexOf(t, h.events, "data Release")
	if !(stop < core && core < release) {
		t.Errorf("order: controller %d, core %d, databases %d", stop, core, release)
	}
	// Never a redeploy: the node serves nothing afterwards.
	for _, e := range h.events {
		if strings.Contains(e, "restart "+APIUnit) || strings.Contains(e, "persistent files rewritten") {
			t.Errorf("redeployed: %s", e)
		}
	}
	if h.exists(hactl.RedeployRequestFile) {
		t.Error("a redeploy was requested")
	}
	for _, want := range []string{"re-seeds them", "join code"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the summary lacks %q:\n%s", want, out.String())
		}
	}
	noSecrets(t, out.String())
	as, err := ListArchives(h.root)
	if err != nil || len(as) != 1 || as[0].Kind != "leave" || !strings.Contains(as[0].Reason, "dissolved") || as[0].Unfinished {
		t.Errorf("archives %+v %v", as, err)
	}

	// Run again: nothing to leave.
	out.Reset()
	if err := h.leaveEnv(&out, false, single, nil).Leave(context.Background(), LeaveInput{}); err == nil || !strings.Contains(err.Error(), "not part of a pair") {
		t.Fatalf("second leave: %v", err)
	}
}

func TestLeaveAfterTheNodeWasReplaced(t *testing.T) {
	h := joinedB(t)
	other := &PeerAnswer{Paired: true, Node: "a", Role: "active", PeerWireGuardKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", PeerSilentSeconds: secs(1)}
	var out bytes.Buffer
	if err := h.leaveEnv(&out, false, other, other).Leave(context.Background(), LeaveInput{}); err != nil {
		t.Fatalf("leave: %v\n%s", err, out.String())
	}
	if h.exists(hanode.Path) || !strings.Contains(out.String(), "replaced this node") {
		t.Errorf("not left:\n%s", out.String())
	}
}

// Every refusal leaves the host as it was. Force does not get past the
// refusals that protect a serving pair.
func TestLeaveRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		mod    func(h *host)
		mgmt   func(own string) *PeerAnswer
		force  bool
		want   string
		forced bool // the refusal is ErrLeaveNeedsForce
	}{
		"active":                    {mod: func(h *host) { h.status.Role = ha.RoleActive }, force: true, want: "this node is active"},
		"promoting":                 {mod: func(h *host) { h.status.Role = ha.RolePromoting }, force: true, want: "this node is promoting"},
		"demoting":                  {mod: func(h *host) { h.status.Role = ha.RoleDemoting }, force: true, want: "demoting"},
		"core runs, controller off": {mod: func(h *host) { h.fresh, h.target = false, "active" }, force: true, want: "the IMS runs on this node"},
		"network change pending":    {mod: func(h *host) { h.put(NetPending, "tx1\n", 0o644) }, force: true, want: "waits for confirmation"},
		"peer hears this node": {mgmt: func(own string) *PeerAnswer {
			return &PeerAnswer{Paired: true, Node: "a", Role: "active", PeerWireGuardKey: own, PeerSilentSeconds: secs(1)}
		}, force: true, want: "still counts this node as its peer and hears it"},
		"peer lost this node just now": {mgmt: func(own string) *PeerAnswer {
			return &PeerAnswer{Paired: true, Node: "a", Role: "active", PeerWireGuardKey: own, PeerLost: true, PeerSilentSeconds: secs(4)}
		}, force: true, want: "only 4s ago"},
		"peer's status stale": {mgmt: func(own string) *PeerAnswer {
			return &PeerAnswer{Paired: true, Node: "a", Role: "unknown", PeerWireGuardKey: own}
		}, force: true, want: "publishes no status"},
		"peer silent": {want: "answers on neither path", forced: true},
		"peer reports this node lost": {mgmt: func(own string) *PeerAnswer {
			return &PeerAnswer{Paired: true, Node: "a", Role: "active", PeerWireGuardKey: own, PeerLost: true, PeerSilentSeconds: secs(40)}
		}, want: "this node is the failed one", forced: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := joinedB(t)
			if tc.mod != nil {
				tc.mod(h)
			}
			var mgmt *PeerAnswer
			if tc.mgmt != nil {
				mgmt = tc.mgmt(ownKey(t, h))
			}
			before := tree(t, h.root)
			var out bytes.Buffer
			err := h.leaveEnv(&out, false, mgmt, mgmt).Leave(context.Background(), LeaveInput{Force: tc.force})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v\n%s", tc.want, err, out.String())
			}
			if errors.Is(err, ErrLeaveNeedsForce) != tc.forced {
				t.Errorf("needs force: %t, want %t (%v)", errors.Is(err, ErrLeaveNeedsForce), tc.forced, err)
			}
			if after := tree(t, h.root); !mapsEqual(before, after) {
				t.Error("a refused leave changed the host")
			}
		})
	}
	t.Run("not paired", func(t *testing.T) {
		h := newHost(t)
		var out bytes.Buffer
		if err := h.leaveEnv(&out, false, nil, nil).Leave(context.Background(), LeaveInput{Force: true}); err == nil || !strings.Contains(err.Error(), "not part of a pair") {
			t.Fatalf("%v", err)
		}
	})
}

// With force the failed node leaves: the peer is silent, or reports it
// lost. The summary says the peer needs a Replace or a dissolve.
func TestLeaveForced(t *testing.T) {
	for name, mgmt := range map[string]func(own string) *PeerAnswer{
		"peer silent": func(string) *PeerAnswer { return nil },
		"peer reports this node lost": func(own string) *PeerAnswer {
			return &PeerAnswer{Paired: true, Node: "a", Role: "active", PeerWireGuardKey: own, PeerLost: true, PeerSilentSeconds: secs(40)}
		},
		"peer never heard this node": func(own string) *PeerAnswer {
			return &PeerAnswer{Paired: true, Node: "a", Role: "active", PeerWireGuardKey: own, PeerLost: true}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := joinedB(t)
			// The failed node: its controller is stopped (stale status).
			h.fresh = false
			m := mgmt(ownKey(t, h))
			var out bytes.Buffer
			if err := h.leaveEnv(&out, false, m, nil).Leave(context.Background(), LeaveInput{Force: true}); err != nil {
				t.Fatalf("leave: %v\n%s", err, out.String())
			}
			if h.exists(hanode.Path) {
				t.Error("still paired")
			}
			if !strings.Contains(out.String(), "Replace this node from node a") {
				t.Errorf("summary:\n%s", out.String())
			}
			as, _ := ListArchives(h.root)
			if len(as) != 1 || !strings.Contains(as[0].Reason, "(forced)") {
				t.Errorf("archives %+v", as)
			}
		})
	}
}

func TestLeaveDryRunChangesNothing(t *testing.T) {
	h := joinedB(t)
	before := tree(t, h.root)
	var out bytes.Buffer
	if err := h.leaveEnv(&out, true, &PeerAnswer{Paired: false}, nil).Leave(context.Background(), LeaveInput{}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if after := tree(t, h.root); !mapsEqual(before, after) {
		t.Error("the dry run changed the host")
	}
	for _, s := range LeaveSteps {
		if !strings.Contains(out.String(), s) {
			t.Errorf("dry run lacks step %q", s)
		}
	}
	// The dry run asks the peer too: it shows what the real run would need.
	out.Reset()
	if err := h.leaveEnv(&out, true, nil, nil).Leave(context.Background(), LeaveInput{}); !errors.Is(err, ErrLeaveNeedsForce) {
		t.Errorf("dry run, peer silent: %v", err)
	}
}

// A leave that stopped half-way goes on from its directory without asking
// the peer again.
func TestLeaveResumes(t *testing.T) {
	h := joinedB(t)
	var out bytes.Buffer
	if err := h.leaveEnv(&out, false, &PeerAnswer{Paired: false}, nil).Leave(context.Background(), LeaveInput{}); err != nil {
		t.Fatalf("leave: %v\n%s", err, out.String())
	}
	dirs, _ := os.ReadDir(h.path(LeftDir))
	kept := filepath.Join(LeftDir, dirs[0].Name())
	// As if the first run stopped after step 4 (seen live: the databases'
	// release failed): the target and the pair link are already gone.
	h.put(filepath.Join(kept, leavingMarker), time.Now().UTC().Format(time.RFC3339)+"\n", 0o600)
	if h.exists(hanet.TargetPath) {
		t.Fatal("the leave left the active target")
	}
	// The archives tell the page that the leave is unfinished.
	if as, _ := ListArchives(h.root); len(as) != 1 || !as[0].Unfinished {
		t.Errorf("an unfinished leave not reported: %+v", as)
	}
	out.Reset()
	if err := h.leaveEnv(&out, false, nil, nil).Leave(context.Background(), LeaveInput{}); err != nil {
		t.Fatalf("resume: %v\n%s", err, out.String())
	}
	if as, _ := ListArchives(h.root); len(as) != 1 || as[0].Unfinished {
		t.Errorf("a finished leave reported unfinished: %+v", as)
	}
	if !strings.Contains(out.String(), "finishing") || !strings.Contains(out.String(), "already removed") || h.exists(filepath.Join(kept, leavingMarker)) {
		t.Errorf("resume:\n%s", out.String())
	}
}
