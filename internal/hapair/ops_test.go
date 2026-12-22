package hapair

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hadb"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/hanet"
)

// singleAPI is the API's start on a node that left its pair: the plan in
// force deployed as a single node (the persistent files get the floating
// addresses back, the services leave the active target).
type singleAPI struct {
	*host
	fail bool
}

func (s *singleAPI) Run(ctx context.Context, name string, args ...string) (string, error) {
	line := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if line != "systemctl restart "+APIUnit || s.exists(hanode.Path) {
		return s.host.Run(ctx, name, args...)
	}
	s.event("cmd %s", line)
	req, ok, err := hactl.ReadRedeployRequest(s.path(hactl.RedeployRequestFile))
	if err != nil || !ok {
		return "", nil
	}
	if s.fail {
		_ = hactl.WriteRedeployStatus(s.path(hactl.RedeployStatusFile), hactl.RedeployStatus{ID: req.ID, State: hactl.RedeployFailed, Error: "boom"})
		return "", nil
	}
	s.event("persistent files rewritten with floating addresses")
	s.put(filepath.Join(NetworkDir, n2File), dummy("dummy-n2", floatN2, floatN3), 0o644)
	s.put(filepath.Join(NetworkDir, dnsFile), dummy("dummy-dns", floatDNS), 0o644)
	_ = os.RemoveAll(s.path(hanode.ActiveTargetWants))
	_ = hactl.WriteRedeployStatus(s.path(hactl.RedeployStatusFile), hactl.RedeployStatus{ID: req.ID, State: hactl.RedeployDone, JobID: 9})
	_ = os.Remove(s.path(hactl.RedeployRequestFile))
	return "", nil
}

// paired is node a of a pair whose peer has been silent for a minute.
func paired(t *testing.T) *host {
	t.Helper()
	h, _ := adopted(t)
	h.put("/etc/systemd/system/easyims-api.service.d/"+hanet.DropInName, "[Unit]\n", 0o644)
	h.status = ha.Status{Node: "a", Role: ha.RoleActive, Term: 3, Updated: h.now,
		Routing: ha.RoutingStatus{Known: true, Attached: true},
		Peer:    ha.PeerView{Node: "b", Lost: true, SeenLink: h.now.Add(-time.Minute), SeenMgmt: h.now.Add(-time.Minute)}}
	h.fresh = true
	return h
}

func (h *host) envWith(out *bytes.Buffer, dry bool, run Runner) *Env {
	e := h.env(out, dry)
	e.Run = run
	return e
}

func TestDissolve(t *testing.T) {
	h := paired(t)
	api := &singleAPI{host: h}
	var out bytes.Buffer
	if err := h.envWith(&out, false, api).Dissolve(context.Background()); err != nil {
		t.Fatalf("dissolve: %v\n%s", err, out.String())
	}
	for _, p := range []string{hanode.Path, hanode.ConfigDir, hanode.WireGuardKeyFile, SoftdogLoadFile, NoAutoUpgradeFile,
		hanet.TargetPath, hanode.ActiveTargetWants, hanode.ActiveMarker, "/etc/systemd/system/easyims-api.service.d/" + hanet.DropInName,
		hanet.DropinPath(hanode.NetworkDropinDir, n2File)} {
		if h.exists(p) {
			t.Errorf("%s is still there", p)
		}
	}
	if !strings.Contains(h.get(filepath.Join(NetworkDir, n2File)), floatN2) {
		t.Error("the persistent files did not get the floating addresses back")
	}
	dirs, _ := os.ReadDir(h.path(DissolvedDir))
	if len(dirs) != 1 {
		t.Fatalf("dissolved dirs %v", dirs)
	}
	kept := filepath.Join(DissolvedDir, dirs[0].Name())
	if !h.exists(filepath.Join(kept, "node.yaml")) || !h.exists(filepath.Join(kept, "ha", filepath.Base(ha.PairKeyFile))) || h.exists(filepath.Join(kept, dissolvingMarker)) {
		t.Errorf("kept: %v", tree(t, h.path(kept)))
	}
	stop := indexOf(t, h.events, "cmd systemctl disable --now "+ControllerUnit)
	release := indexOf(t, h.events, "data Release")
	deploy := indexOf(t, h.events, "persistent files rewritten with floating addresses")
	if stop > deploy {
		t.Error("the controller was stopped after the redeploy")
	}
	// The databases get a single node's settings before the redeploy (a
	// dissolved node came back read-only after a reboot, its databases
	// waiting for the pair link).
	if release > deploy {
		t.Error("the databases were released after the redeploy")
	}
	noSecrets(t, out.String())

	// Run again: nothing to do, and it says so.
	out.Reset()
	if err := h.envWith(&out, false, api).Dissolve(context.Background()); err == nil {
		t.Fatal("a second dissolve of a single node succeeded")
	}
}

func TestDissolveRefusesWhileThePeerCouldServe(t *testing.T) {
	for name, mod := range map[string]func(h *host){
		"peer heard":         func(h *host) { h.status.Peer.SeenMgmt = h.now.Add(-2 * time.Second) },
		"peer holds":         func(h *host) { h.status.Routing.PeerHolds = true },
		"routing unknown":    func(h *host) { h.status.Routing.Known = false },
		"standby":            func(h *host) { h.status.Role = ha.RoleStandby },
		"stale status":       func(h *host) { h.fresh = false },
		"isolated":           func(h *host) { h.status.Isolated = true },
		"action in progress": func(h *host) { h.status.Action = &ha.ActionStatus{Kind: "release"} },
	} {
		t.Run(name, func(t *testing.T) {
			h := paired(t)
			mod(h)
			before := tree(t, h.root)
			var out bytes.Buffer
			if err := h.envWith(&out, false, &singleAPI{host: h}).Dissolve(context.Background()); err == nil {
				t.Fatal("dissolved")
			}
			if after := tree(t, h.root); !mapsEqual(before, after) {
				t.Error("a refused dissolve changed the host")
			}
		})
	}
}

func TestDissolveDryRunChangesNothing(t *testing.T) {
	h := paired(t)
	before := tree(t, h.root)
	var out bytes.Buffer
	if err := h.envWith(&out, true, &singleAPI{host: h}).Dissolve(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if after := tree(t, h.root); !mapsEqual(before, after) {
		t.Error("the dry run changed the host")
	}
	for _, s := range DissolveSteps {
		if !strings.Contains(out.String(), s) {
			t.Errorf("dry run lacks step %q", s)
		}
	}
}

func TestDissolveResumesAfterAFailedDeploy(t *testing.T) {
	h := paired(t)
	api := &singleAPI{host: h, fail: true}
	var out bytes.Buffer
	if err := h.envWith(&out, false, api).Dissolve(context.Background()); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("want the deployment's failure: %v", err)
	}
	// The controller is stopped now (stale status): the re-run goes on
	// from the kept directory without asking it.
	h.fresh = false
	api.fail = false
	out.Reset()
	if err := h.envWith(&out, false, api).Dissolve(context.Background()); err != nil {
		t.Fatalf("re-run: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "finishing") {
		t.Errorf("re-run did not say it finishes:\n%s", out.String())
	}
}

func TestReplacePeer(t *testing.T) {
	h := paired(t)
	_, newPub := wgPair(t)
	var out bytes.Buffer
	if err := h.env(&out, false).ReplacePeer(context.Background(), ReplaceInput{PeerWireGuardKey: newPub, PeerHostname: "core-b2"}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	n, err := hanode.Load(h.path(hanode.Path))
	if err != nil || n.Peer.WireGuardKey != newPub || n.Peer.Hostname != "core-b2" || n.Peer.Management != mgmtB {
		t.Fatalf("node.yaml %+v %v", n.Peer, err)
	}
	if !strings.Contains(h.get(filepath.Join(NetworkDir, "05-easyims-ha0.netdev")), newPub) {
		t.Errorf("the pair link does not carry the new key: %v", tree(t, h.path(NetworkDir)))
	}
	// Idempotent: the same key again is fine even with the peer heard.
	h.status.Peer.SeenLink = h.now
	out.Reset()
	if err := h.env(&out, false).ReplacePeer(context.Background(), ReplaceInput{PeerWireGuardKey: newPub}); err != nil {
		t.Fatalf("re-run: %v\n%s", err, out.String())
	}
	// Another key while the peer is heard: refused.
	_, other := wgPair(t)
	if err := h.env(&out, false).ReplacePeer(context.Background(), ReplaceInput{PeerWireGuardKey: other}); err == nil {
		t.Fatal("replaced a peer that is heard")
	}
	if err := h.env(&out, false).ReplacePeer(context.Background(), ReplaceInput{PeerWireGuardKey: "nope"}); err == nil {
		t.Fatal("accepted a bad key")
	}
}

func TestReplaceDryRunChangesNothing(t *testing.T) {
	h := paired(t)
	_, newPub := wgPair(t)
	before := tree(t, h.root)
	var out bytes.Buffer
	if err := h.env(&out, true).ReplacePeer(context.Background(), ReplaceInput{PeerWireGuardKey: newPub}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if after := tree(t, h.root); !mapsEqual(before, after) {
		t.Error("the dry run changed the host")
	}
}

func TestSetTransitBFD(t *testing.T) {
	h := paired(t)
	var out bytes.Buffer
	if err := h.env(&out, false).SetTransitBFD(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	n, _ := hanode.Load(h.path(hanode.Path))
	if !n.TransitBFD {
		t.Fatal("transit_bfd not set")
	}
	indexOf(t, h.events, "cmd systemctl try-restart "+ControllerUnit)
	n0 := len(h.events)
	if err := h.env(&out, false).SetTransitBFD(context.Background(), true); err != nil || len(h.events) != n0 {
		t.Fatalf("unchanged value restarted something: %v", err)
	}
	if !strings.Contains(out.String(), "unchanged") {
		t.Error("no unchanged note")
	}
}

func TestListArchives(t *testing.T) {
	h := newHost(t)
	h.put(filepath.Join(hadb.ArchiveDir, "20261220T101500Z", "REASON"), "errant transactions\n", 0o600)
	h.put(filepath.Join(hadb.ArchiveDir, "20261220T101500Z", "mariadb.sql"), "-- dump\n", 0o600)
	h.put(filepath.Join(hadb.ArchiveDir, "20261221T080000Z", "REASON"), "operator\n", 0o600)
	as, err := ListArchives(h.root)
	if err != nil || len(as) != 2 {
		t.Fatalf("%v %v", as, err)
	}
	if as[0].Name != "20261221T080000Z" || as[1].Reason != "errant transactions" || as[1].Bytes == 0 {
		t.Errorf("%+v", as)
	}
	empty, err := ListArchives(t.TempDir())
	if err != nil || len(empty) != 0 {
		t.Errorf("no archive dir: %v %v", empty, err)
	}
}
