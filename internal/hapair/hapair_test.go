package hapair

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hadb"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/hanet"
)

// Documentation addresses only (RFC 5737).
var (
	mgmtA, mgmtB         = netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11")
	transitA, transitB   = netip.MustParseAddr("198.51.100.10"), netip.MustParseAddr("198.51.100.11")
	loopA, loopB         = netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("203.0.113.65")
	linkA, linkB         = netip.MustParseAddr("203.0.113.2"), netip.MustParseAddr("203.0.113.66")
	floatN2, floatN3     = "203.0.113.20/32", "203.0.113.21/32"
	floatDNS             = "203.0.113.22/32"
	upstream, foreignRID = netip.MustParseAddr("198.51.100.1"), netip.MustParseAddr("198.51.100.99")
	n2File, dnsFile      = "05-easyims-dummy-n2.network", "05-easyims-dummy-dns.network"
	loopFile, transitNet = "05-easyims-dummy-bgp.network", "05-easyims-ens19.network"
)

// Test secrets: none of them may appear in any output.
const ()

var testKEK = bytes.Repeat([]byte{0x5a}, 32)

func dummy(name string, addrs ...string) string {
	var b strings.Builder
	b.WriteString("# Managed by EasyIMS. Edits here are overwritten: use the web UI.\n[Match]\nName=" + name + "\n\n[Network]\nConfigureWithoutCarrier=yes\n")
	for _, a := range addrs {
		b.WriteString("Address=" + a + "\n")
	}
	return b.String()
}

// host is a fake host under a temporary root.
type host struct {
	t    *testing.T
	root string
	mu   sync.Mutex
	now  time.Time
	// events is everything that happened, in order.
	events []string
	links  map[string][]netip.Addr
	local  []netip.Addr
	macs   map[string]string // this host's ethernet interfaces
	status ha.Status
	fresh  bool
	ctl    string // the controller's systemctl is-active answer
	target string // the active target's systemctl is-active answer ("" inactive)
	kek    []byte
	// dropinsAtRewrite are the floating drop-ins that existed when the
	// persistent files lost their floating addresses (the API's deploy).
	dropinsAtRewrite map[string]string
	seedAfter        int // sleeps until the active node "seeds" (join)
	sleeps           int
	// OSPF as vtysh shows it: the upstream router is the transit
	// network's DR; both nodes and foreign (when set) are attached to it.
	ospfDown  bool
	noModules bool           // modprobe finds no modules (the agent's sandbox)
	detached  bool           // this node's router-LSA has no transit link
	foreign   []string       // floating /32s a router outside the pair announces
	vtysh     map[string]int // reads per command
}

// lsdb is vtysh's router and network JSON of a transit network whose DR
// is the upstream router.
func (h *host) lsdb() (string, string) {
	dr := "198.51.100.1"
	transit := func(id string) map[string]any {
		return map[string]any{"linkType": "a Transit Network", "designatedRouterAddress": dr, "routerInterfaceAddress": id, "tos0Metric": 10}
	}
	type lsa = map[string]any
	routers := []lsa{}
	add := func(rid string, links ...map[string]any) {
		ls := map[string]any{}
		for i, l := range links {
			ls[fmt.Sprintf("link%d", i)] = l
		}
		routers = append(routers, lsa{"lsaAge": 10, "linkStateId": rid, "advertisingRouter": rid, "routerLinks": ls})
	}
	attached := map[string]any{}
	for _, rid := range []string{upstream.String(), transitA.String(), transitB.String()} {
		attached[rid] = map[string]any{"attachedRouterId": rid}
	}
	add(upstream.String(), transit(upstream.String()))
	if h.detached {
		add(transitA.String())
		add(transitB.String())
	} else {
		add(transitA.String(), transit(transitA.String()))
		add(transitB.String(), transit(transitB.String()))
	}
	if len(h.foreign) > 0 {
		links := []map[string]any{transit(foreignRID.String())}
		for _, f := range h.foreign {
			links = append(links, map[string]any{"linkType": "Stub Network", "networkAddress": strings.TrimSuffix(f, "/32"), "networkMask": "255.255.255.255", "tos0Metric": 10})
		}
		add(foreignRID.String(), links...)
		attached[foreignRID.String()] = map[string]any{"attachedRouterId": foreignRID.String()}
	}
	rj, _ := json.Marshal(map[string]any{"routerLinkStates": map[string]any{"areas": map[string]any{"0.0.0.0": routers}}})
	nj, _ := json.Marshal(map[string]any{"networkLinkStates": map[string]any{"areas": map[string]any{"0.0.0.0": []lsa{
		{"lsaAge": 10, "linkStateId": dr, "advertisingRouter": upstream.String(), "networkMask": 24, "attachedRouters": attached}}}}})
	return string(rj), string(nj)
}

func newHost(t *testing.T) *host {
	h := &host{t: t, root: t.TempDir(), now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), links: map[string][]netip.Addr{}, ctl: "inactive", kek: testKEK,
		macs: map[string]string{"eth0": "02:00:00:00:0b:01", "ens19": "02:00:00:00:0b:02"}}
	return h
}

func (h *host) path(p string) string { return filepath.Join(h.root, p) }

func (h *host) exists(p string) bool {
	_, err := os.Stat(h.path(p))
	return err == nil
}

func (h *host) put(p, content string, mode os.FileMode) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(h.path(p)), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.path(p), []byte(content), mode); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) get(p string) string {
	b, err := os.ReadFile(h.path(p))
	if err != nil {
		return ""
	}
	return string(b)
}

func (h *host) event(format string, args ...any) {
	h.mu.Lock()
	h.events = append(h.events, fmt.Sprintf(format, args...))
	h.mu.Unlock()
}

// liveNodeA is a single node that serves a core: floating addresses in
// persistent dummy files.
func (h *host) liveNodeA() {
	h.put(filepath.Join(NetworkDir, n2File), dummy("dummy-n2", floatN2, floatN3), 0o644)
	h.put(filepath.Join(NetworkDir, dnsFile), dummy("dummy-dns", floatDNS), 0o644)
	h.put(filepath.Join(NetworkDir, loopFile), dummy("dummy-bgp", loopA.String()+"/32"), 0o644)
	h.put(filepath.Join(NetworkDir, transitNet), "[Match]\nName=ens19\n\n[Network]\nAddress="+transitA.String()+"/24\n", 0o644)
	h.local = []netip.Addr{mgmtA, transitA, loopA, netip.MustParseAddr("203.0.113.20"), netip.MustParseAddr("203.0.113.21"), netip.MustParseAddr("203.0.113.22")}
	h.links["dummy-n2"] = []netip.Addr{netip.MustParseAddr("203.0.113.20"), netip.MustParseAddr("203.0.113.21")}
	h.links["dummy-dns"] = []netip.Addr{netip.MustParseAddr("203.0.113.22")}
	h.links["ens19"] = []netip.Addr{transitA}
}

// Run is the host's commands.
func (h *host) Run(ctx context.Context, name string, args ...string) (string, error) {
	line := strings.TrimSpace(name + " " + strings.Join(args, " "))
	switch line {
	case "systemctl is-active " + ControllerUnit:
		return h.ctl + "\n", nil
	case "systemctl is-active " + hanode.ActiveTarget:
		if h.target == "" {
			return "inactive\n", errors.New("exit status 3")
		}
		return h.target + "\n", nil
	case "vtysh -c show ip ospf database router json", "vtysh -c show ip ospf database network json":
		h.mu.Lock()
		if h.vtysh == nil {
			h.vtysh = map[string]int{}
		}
		h.vtysh[line]++
		h.mu.Unlock()
		if h.ospfDown {
			return "", errors.New("ospfd is not running")
		}
		rj, nj := h.lsdb()
		if strings.Contains(line, "router") {
			return rj, nil
		}
		return nj, nil
	}
	h.event("cmd %s", line)
	if line == "modprobe softdog" && h.noModules {
		return "", errors.New("exit status 1: modprobe: FATAL: Module softdog not found in directory /lib/modules/7.0.0-48-generic")
	}
	// systemd cannot stop a unit whose file is gone ("not loaded").
	if strings.HasPrefix(line, "systemctl stop ") && strings.Contains(line, " "+hanode.ActiveTarget) && !h.exists(hanet.TargetPath) {
		return "", errors.New("Failed to stop " + hanode.ActiveTarget + ": Unit " + hanode.ActiveTarget + " not loaded.")
	}
	switch line {
	case "networkctl reload":
		// networkd brings the pair link up with this node's address.
		if n, err := hanode.Load(h.path(hanode.Path)); err == nil {
			h.links[hanode.LinkInterface] = []netip.Addr{n.Link}
			if n.ID == hanode.B && strings.Contains(h.get(filepath.Join(NetworkDir, transitNet)), transitB.String()) {
				h.links["ens19"] = []netip.Addr{transitB}
			}
		}
	case "systemctl start " + ControllerUnit:
		h.ctl = "active"
		n, _ := hanode.Load(h.path(hanode.Path))
		role := ha.RoleStandby
		if h.get(hanode.ActiveMarker) != "" {
			role = ha.RoleActive
		}
		h.status, h.fresh = ha.Status{Node: string(n.ID), Role: role, Term: 1, Updated: h.now}, true
	case "systemctl restart " + APIUnit:
		h.api()
	}
	return "", nil
}

// api is the API's start on node a: it takes the redeploy request and
// deploys (the persistent dummies lose their floating addresses, the
// services move into the active target).
func (h *host) api() {
	req, ok, err := hactl.ReadRedeployRequest(h.path(hactl.RedeployRequestFile))
	if err != nil || !ok {
		return
	}
	h.dropinsAtRewrite = map[string]string{}
	for _, f := range []string{n2File, dnsFile} {
		h.dropinsAtRewrite[f] = h.get(hanet.DropinPath(hanode.NetworkDropinDir, f))
	}
	h.event("persistent files rewritten without floating addresses")
	h.put(filepath.Join(NetworkDir, n2File), dummy("dummy-n2"), 0o644)
	h.put(filepath.Join(NetworkDir, dnsFile), dummy("dummy-dns"), 0o644)
	h.put(hanet.TargetPath, hanet.TargetUnit(), 0o644)
	h.put(filepath.Join(hanode.ActiveTargetWants, "easyims-api.service"), "", 0o644)
	_ = hactl.WriteRedeployStatus(h.path(hactl.RedeployStatusFile), hactl.RedeployStatus{ID: req.ID, State: hactl.RedeployDone, JobID: 7, Detail: "deployed (job 7)"})
	_ = os.Remove(h.path(hactl.RedeployRequestFile))
}

func (h *host) Read(ctx context.Context) ([]byte, error) { return slices.Clone(h.kek), nil }
func (h *host) Write(ctx context.Context, k []byte) error {
	h.event("kek sealed")
	h.kek = slices.Clone(k)
	return nil
}

// data is the database side.
type data struct{ h *host }

func (d data) EnsureSecrets(ctx context.Context) error {
	d.h.event("data EnsureSecrets")
	for _, n := range []string{hadb.SecretRepl, hadb.SecretAdmin} {
		if d.h.get(hadb.SecretPath(n)) == "" {
			d.h.put(hadb.SecretPath(n), "pw-"+n+"-0123456789\n", 0o600)
		}
	}
	return nil
}
func (d data) Install(ctx context.Context) (bool, error) { d.h.event("data Install"); return true, nil }
func (d data) ProvisionUsers(ctx context.Context) error  { d.h.event("data ProvisionUsers"); return nil }
func (d data) Release(ctx context.Context) error         { d.h.event("data Release"); return nil }
func (d data) SetAsideReleased(ctx context.Context) (string, error) {
	d.h.event("data SetAsideReleased")
	return "", nil
}
func (d data) Promote(ctx context.Context, forced bool) error {
	d.h.event("data Promote forced=%t", forced)
	return nil
}

func (h *host) env(out *bytes.Buffer, dry bool) *Env {
	gid := os.Getgid()
	return &Env{
		Root: h.root, Out: out, DryRun: dry, Run: h,
		Now: func() time.Time { h.mu.Lock(); defer h.mu.Unlock(); return h.now },
		Sleep: func(ctx context.Context, d time.Duration) {
			h.mu.Lock()
			h.now = h.now.Add(d)
			h.sleeps++
			seed := h.seedAfter > 0 && h.sleeps >= h.seedAfter
			h.mu.Unlock()
			if seed {
				// The active node seeded this node: the controller
				// clears the flag.
				h.put(ha.StateFile, `{"term":0,"last_active":false,"maintenance":false,"maintenance_version":0}`+"\n", 0o600)
			}
		},
		Data:       func(hanode.Node) DataSetup { return data{h} },
		KEK:        h,
		LocalAddrs: func() ([]netip.Addr, error) { return h.local, nil },
		LocalMACs:  func() (map[string]string, error) { return h.macs, nil },
		LinkAddrs: func(iface string) ([]netip.Addr, error) {
			if a, ok := h.links[iface]; ok {
				return a, nil
			}
			if iface == "ens19" {
				return nil, nil
			}
			return nil, fmt.Errorf("no link %s", iface)
		},
		Status:  func() (ha.Status, bool, error) { return h.status, h.fresh, nil },
		GroupID: func(string) (int, error) { return gid, nil },
		Chown:   func(string, int, int) error { return nil },
	}
}

func wgPair(t *testing.T) (priv, pub string) {
	t.Helper()
	priv, err := NewWireGuardKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, err = WireGuardPublic(priv)
	if err != nil {
		t.Fatal(err)
	}
	return priv, pub
}

func idA() Identity {
	return Identity{ID: hanode.A, Hostname: "core-a", Management: mgmtA, Transit: transitA, Loopback: loopA, Link: linkA}
}

func idB(key string) Identity {
	return Identity{ID: hanode.B, Hostname: "core-b", Management: mgmtB, Transit: transitB, Loopback: loopB, Link: linkB, WireGuardKey: key}
}

func adoptInput(bPub string) AdoptInput {
	return AdoptInput{Own: idA(), Peer: idB(bPub), Upstream: upstream}
}

// tree lists every file under root with its content and mode.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, _ := d.Info()
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			out[rel+"/"] = fi.Mode().String()
			return nil
		}
		b, _ := os.ReadFile(p)
		out[rel] = fi.Mode().String() + "\n" + string(b)
		return nil
	})
	return out
}

func indexOf(t *testing.T, events []string, prefix string) int {
	t.Helper()
	for i, e := range events {
		if strings.HasPrefix(e, prefix) {
			return i
		}
	}
	t.Fatalf("no event %q in %q", prefix, events)
	return -1
}

func noSecrets(t *testing.T, out string, extra ...string) {
	t.Helper()
	for _, s := range append([]string{"TESTCAKEYMATERIAL", "pw-ha_repl", "pw-ha_admin", fmt.Sprintf("%x", testKEK)}, extra...) {
		if s != "" && strings.Contains(out, s) {
			t.Errorf("the output shows a secret (%q):\n%s", s, out)
		}
	}
}

func TestAdoptStepOrder(t *testing.T) {
	h := newHost(t)
	h.liveNodeA()
	_, bPub := wgPair(t)
	var out bytes.Buffer
	if err := h.env(&out, false).Adopt(context.Background(), adoptInput(bPub)); err != nil {
		t.Fatalf("adopt: %v\n%s", err, out.String())
	}
	// The floating addresses were under /run, exactly as the persistent
	// files had them, when the deployment took them out of the files.
	want := map[string]string{n2File: hanet.DropinContent([]string{floatN2, floatN3}), dnsFile: hanet.DropinContent([]string{floatDNS})}
	for f, w := range want {
		if got := h.dropinsAtRewrite[f]; got != w {
			t.Errorf("drop-in of %s when the persistent file was rewritten:\n%q\nwant\n%q", f, got, w)
		}
	}
	if h.get(hanode.ActiveMarker) == "" {
		t.Error("no active marker")
	}
	ev := h.events
	order := []string{"data EnsureSecrets", "data Install", "data ProvisionUsers", "data Promote forced=true",
		"cmd systemctl start " + ControllerUnit, "cmd systemctl restart " + APIUnit, "persistent files rewritten"}
	last := -1
	for _, e := range order {
		i := indexOf(t, ev, e)
		if i < last {
			t.Errorf("%q happened before the step it follows: %q", e, ev)
		}
		last = i
	}
	// The pair link came up before the databases restarted.
	if indexOf(t, ev, "cmd networkctl reload") > indexOf(t, ev, "data Install") {
		t.Errorf("networkd reloaded after the databases: %q", ev)
	}
	st, err := ha.ReadState(h.path(ha.StateFile))
	if err != nil || st.Term != 1 || !st.LastActive {
		t.Errorf("state %+v %v: want term 1, last active", st, err)
	}
	for _, p := range []string{ha.PairKeyFile} {
		fi, err := os.Stat(h.path(p))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v, want 0600", p, fi, err)
		}
	}
	if fi, err := os.Stat(h.path(hanode.WireGuardKeyFile)); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("WireGuard key: %v %v, want 0640", fi, err)
	}
	n, err := hanode.Load(h.path(hanode.Path))
	if err != nil || n.ID != hanode.A || n.Peer.WireGuardKey != bPub {
		t.Errorf("node.yaml: %+v %v", n, err)
	}
	if h.exists(ha.LegacyFenceFile) {
		t.Error("adopt wrote fencing settings")
	}
	if n.UpstreamRID != upstream {
		t.Errorf("upstream_rid %s", n.UpstreamRID)
	}
	if !strings.Contains(h.get(SoftdogOptionsFile), "options softdog soft_margin=45 nowayout=0\n") || !strings.Contains(h.get(SoftdogLoadFile), "\nsoftdog\n") {
		t.Error("softdog files missing")
	}
	if c := h.get(NoAutoUpgradeFile); !strings.Contains(c, "Unattended-Upgrade::Package-Blacklist") || !strings.Contains(c, `"^frr";`) || !strings.Contains(c, `"^mariadb";`) {
		t.Errorf("unattended-upgrades blacklist:\n%s", c)
	}
	indexOf(t, ev, "cmd modprobe softdog")
	for i, name := range AdoptSteps {
		if !strings.Contains(out.String(), fmt.Sprintf("Step %d/%d: %s", i+1, len(AdoptSteps), name)) {
			t.Errorf("step %d (%s) not printed", i+1, name)
		}
	}
	noSecrets(t, out.String(), strings.TrimSpace(h.get(ha.PairKeyFile)), strings.TrimSpace(h.get(hanode.WireGuardKeyFile)))
}

func TestAdoptIsIdempotent(t *testing.T) {
	h := newHost(t)
	h.liveNodeA()
	_, bPub := wgPair(t)
	var out bytes.Buffer
	if err := h.env(&out, false).Adopt(context.Background(), adoptInput(bPub)); err != nil {
		t.Fatalf("adopt: %v\n%s", err, out.String())
	}
	before := tree(t, h.root)
	h.events = nil
	out.Reset()
	if err := h.env(&out, false).Adopt(context.Background(), adoptInput(bPub)); err != nil {
		t.Fatalf("second adopt: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "  - wrote ") {
		t.Errorf("the second run wrote files:\n%s", out.String())
	}
	for _, e := range h.events {
		if strings.Contains(e, "restart "+APIUnit) {
			t.Errorf("the second run redeployed: %q", h.events)
		}
	}
	after := tree(t, h.root)
	for p, c := range before {
		if after[p] != c && p != ha.StateFile[1:] {
			t.Errorf("%s changed on the second run", p)
		}
	}
	if !strings.Contains(out.String(), "already deployed for the pair") {
		t.Errorf("the second run does not say the node is converted:\n%s", out.String())
	}
}

func TestAdoptDryRunChangesNothing(t *testing.T) {
	h := newHost(t)
	h.liveNodeA()
	_, bPub := wgPair(t)
	before := tree(t, h.root)
	var out bytes.Buffer
	if err := h.env(&out, true).Adopt(context.Background(), adoptInput(bPub)); err != nil {
		t.Fatalf("dry run: %v\n%s", err, out.String())
	}
	if after := tree(t, h.root); !mapsEqual(before, after) {
		t.Errorf("the dry run changed files")
	}
	if len(h.events) != 0 {
		t.Errorf("the dry run ran commands: %q", h.events)
	}
	s := out.String()
	for _, want := range []string{
		"(dry run: nothing is changed)",
		"would write " + hanet.DropinPath(hanode.NetworkDropinDir, n2File) + " (0644 root)",
		"would write " + hanode.ActiveMarker,
		"would write " + hanode.Path + " (0644 root)",
		"would write " + ha.PairKeyFile + " (0600 root)",
		"would write " + hanode.WireGuardKeyFile + " (0640 root:" + WireGuardGroup + ")",
		"would run: networkctl reload",
		"would make the databases primary (forced)",
		"would run: systemctl enable " + ControllerUnit,
		"would write " + hactl.RedeployRequestFile + " and restart " + APIUnit,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("dry run output lacks %q:\n%s", want, s)
		}
	}
	for i, name := range AdoptSteps {
		if !strings.Contains(s, fmt.Sprintf("Step %d/%d: %s", i+1, len(AdoptSteps), name)) {
			t.Errorf("step %d (%s) not printed", i+1, name)
		}
	}
	// The drop-ins are written before anything that rewrites the
	// persistent files is asked for.
	if strings.Index(s, "would write "+hanet.DropinPath(hanode.NetworkDropinDir, n2File)) > strings.Index(s, "would write "+hactl.RedeployRequestFile) {
		t.Error("dry run: the redeploy comes before the drop-ins")
	}
	noSecrets(t, s)
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestAdoptRefusesTheWrongHost(t *testing.T) {
	h := newHost(t)
	h.liveNodeA()
	h.local = []netip.Addr{mgmtB}
	_, bPub := wgPair(t)
	var out bytes.Buffer
	err := h.env(&out, false).Adopt(context.Background(), adoptInput(bPub))
	if err == nil || !strings.Contains(err.Error(), "not on this host") {
		t.Fatalf("err %v, want a refusal", err)
	}
	if h.get(hanode.Path) != "" {
		t.Error("node.yaml written on the wrong host")
	}
}

func TestAdoptRefusesWhileANetworkChangeWaits(t *testing.T) {
	h := newHost(t)
	h.liveNodeA()
	h.put(NetPending, "tx-1\n", 0o644)
	_, bPub := wgPair(t)
	var out bytes.Buffer
	if err := h.env(&out, false).Adopt(context.Background(), adoptInput(bPub)); err == nil || !strings.Contains(err.Error(), "waits for confirmation") {
		t.Fatalf("err %v, want a refusal", err)
	}
}

func TestAdoptNeverReactivatesAStandby(t *testing.T) {
	h := newHost(t)
	h.liveNodeA()
	_, bPub := wgPair(t)
	var out bytes.Buffer
	if err := h.env(&out, false).Adopt(context.Background(), adoptInput(bPub)); err != nil {
		t.Fatal(err)
	}
	h.status.Role = ha.RoleStandby
	if err := h.env(&out, false).Adopt(context.Background(), adoptInput(bPub)); err == nil || !strings.Contains(err.Error(), "standby") {
		t.Fatalf("err %v, want a refusal on a standby", err)
	}
}

// adopted is node a after adopt, for the bundle.
func adopted(t *testing.T) (*host, string) {
	h := newHost(t)
	h.liveNodeA()
	_, bPub := wgPair(t)
	var out bytes.Buffer
	if err := h.env(&out, false).Adopt(context.Background(), adoptInput(bPub)); err != nil {
		t.Fatalf("adopt: %v\n%s", err, out.String())
	}
	return h, bPub
}

func TestBundleRoundTrip(t *testing.T) {
	h, bPub := adopted(t)
	path := filepath.Join(t.TempDir(), "bundle.yaml")
	var out bytes.Buffer
	if err := h.env(&out, false).MakeBundle(context.Background(), path); err != nil {
		t.Fatalf("bundle: %v\n%s", err, out.String())
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("bundle file %v %v: want 0600", fi, err)
	}
	b, err := LoadBundle(path)
	if err != nil {
		t.Fatal(err)
	}
	aPub, _ := WireGuardPublic(strings.TrimSpace(h.get(hanode.WireGuardKeyFile)))
	switch {
	case b.A.Management != mgmtA || b.B.Management != mgmtB:
		t.Errorf("identities %+v %+v", b.A, b.B)
	case b.A.WireGuardKey != aPub || b.B.WireGuardKey != bPub:
		t.Error("WireGuard keys not carried")
	case b.PairKey != strings.TrimSpace(h.get(ha.PairKeyFile)):
		t.Error("pair key not carried")
	case b.ReplPassword != "pw-ha_repl-0123456789" && b.ReplPassword != strings.TrimSpace(h.get(hadb.SecretPath(hadb.SecretRepl))):
		t.Error("replication password not carried")
	case b.KEK != fmt.Sprintf("%x", testKEK):
		t.Error("KEK not carried")
	case b.TransitInterface != "ens19" || b.TransitPrefixLen != 24:
		t.Errorf("transit %s/%d", b.TransitInterface, b.TransitPrefixLen)
	case b.UpstreamRID != upstream:
		t.Errorf("upstream_rid %s", b.UpstreamRID)
	case fmt.Sprint(b.Floating) != "[203.0.113.20 203.0.113.21 203.0.113.22]":
		t.Errorf("floating %v", b.Floating)
	}
	noSecrets(t, out.String(), b.PairKey, b.ReplPassword, b.AdminPassword)

	// A bundle others can read is refused.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBundle(path); err == nil {
		t.Error("a 0644 bundle was accepted")
	}
}

func TestBundleOnlyOnNodeA(t *testing.T) {
	h, _ := adopted(t)
	n, _ := hanode.Load(h.path(hanode.Path))
	n.ID, n.Peer.ID = hanode.B, hanode.A
	b, _ := marshalNode(n)
	h.put(hanode.Path, string(b), 0o644)
	var out bytes.Buffer
	h.status.Role = ha.RoleStandby
	if err := h.env(&out, false).MakeBundle(context.Background(), filepath.Join(t.TempDir(), "b.yaml")); err == nil {
		t.Fatal("a bundle was made on a node b that is not active")
	}
	// The active node b makes the bundle for the replacement of node a.
	h.status.Role = ha.RoleActive
	path := filepath.Join(t.TempDir(), "b.yaml")
	if err := h.env(&out, false).MakeBundle(context.Background(), path); err != nil {
		t.Fatalf("the active node b: %v\n%s", err, out.String())
	}
	bu, err := LoadBundle(path)
	if err != nil || bu.A.ID != hanode.B || bu.B.ID != hanode.A {
		t.Fatalf("replacement bundle %s/%s: %v", bu.A.ID, bu.B.ID, err)
	}
}

// nodeB is a freshly installed node b with its WireGuard key.
func nodeB(t *testing.T) (*host, Bundle) {
	t.Helper()
	a, _ := adopted(t)
	h := newHost(t)
	h.local = []netip.Addr{mgmtB}
	h.links["ens19"] = nil
	h.kek = bytes.Repeat([]byte{0x11}, 32) // its own installation's
	var out bytes.Buffer
	pub, err := h.env(&out, false).Keygen(context.Background())
	if err != nil || pub == "" {
		t.Fatalf("keygen: %q %v", pub, err)
	}
	// Node a knows node b's key (adopt --peer-wireguard-key).
	n, _ := hanode.Load(a.path(hanode.Path))
	n.Peer.WireGuardKey = pub
	nb, _ := marshalNode(n)
	a.put(hanode.Path, string(nb), 0o644)
	path := filepath.Join(t.TempDir(), "bundle.yaml")
	if err := a.env(&out, false).MakeBundle(context.Background(), path); err != nil {
		t.Fatalf("bundle: %v\n%s", err, out.String())
	}
	b, err := LoadBundle(path)
	if err != nil {
		t.Fatal(err)
	}
	return h, b
}

func TestJoin(t *testing.T) {
	h, b := nodeB(t)
	h.seedAfter = 3
	h.put(SetupTokenFile, "stale-token-from-install\n", 0o600)
	var out bytes.Buffer
	if err := h.env(&out, false).Join(context.Background(), JoinInput{Bundle: b}); err != nil {
		t.Fatalf("join: %v\n%s", err, out.String())
	}
	n, err := hanode.Load(h.path(hanode.Path))
	if err != nil || n.ID != hanode.B || n.Peer.Management != mgmtA {
		t.Fatalf("node.yaml %+v %v", n, err)
	}
	if !strings.Contains(h.get(filepath.Join(NetworkDir, transitNet)), "Address="+transitB.String()+"/24") {
		t.Errorf("transit file:\n%s", h.get(filepath.Join(NetworkDir, transitNet)))
	}
	if h.get(filepath.Join(NetworkDir, "05-easyims-ha0.netdev")) == "" {
		t.Error("no pair link")
	}
	if normalizeKEK(h.kek) != fmt.Sprintf("%x", testKEK) {
		t.Error("the pair's KEK was not sealed")
	}
	if h.exists(ha.LegacyFenceFile) {
		t.Error("join wrote fencing settings")
	}
	if n.UpstreamRID != upstream || h.get(SoftdogOptionsFile) == "" || h.get(NoAutoUpgradeFile) == "" {
		t.Errorf("node b: upstream %s, host settings missing", n.UpstreamRID)
	}
	ev := h.events
	order := []string{"cmd networkctl reload", "data Install", "data ProvisionUsers", "cmd systemctl start " + ControllerUnit,
		"cmd systemctl restart " + APIUnit, "cmd systemctl start " + RenderUnit, "cmd systemctl enable --now " + RenderTimer}
	last := -1
	for _, e := range order {
		i := indexOf(t, ev, e)
		if i < last {
			t.Errorf("%q out of order: %q", e, ev)
		}
		last = i
	}
	for _, e := range ev {
		if strings.Contains(e, "Promote") || strings.Contains(e, "EnsureSecrets") {
			t.Errorf("join made node b primary or new secrets: %q", ev)
		}
	}
	if h.get(hanode.ActiveMarker) != "" {
		t.Error("join marked node b active")
	}
	if h.exists(SetupTokenFile) {
		t.Error("join left the stale first-administrator token")
	}
	if strings.Contains(out.String(), "stale-token-from-install") {
		t.Error("the token value was printed")
	}
	noSecrets(t, out.String(), b.PairKey, b.ReplPassword, b.AdminPassword, b.KEK)

	// Again: nothing written, the seed is not asked for again.
	out.Reset()
	h.events = nil
	if err := h.env(&out, false).Join(context.Background(), JoinInput{Bundle: b}); err != nil {
		t.Fatalf("second join: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "  - wrote ") {
		t.Errorf("the second join wrote files:\n%s", out.String())
	}
}

func TestJoinDryRun(t *testing.T) {
	h, b := nodeB(t)
	before := tree(t, h.root)
	h.events = nil
	var out bytes.Buffer
	if err := h.env(&out, true).Join(context.Background(), JoinInput{Bundle: b}); err != nil {
		t.Fatalf("dry run: %v\n%s", err, out.String())
	}
	if !mapsEqual(before, tree(t, h.root)) {
		t.Error("the dry run changed files")
	}
	if len(h.events) != 0 {
		t.Errorf("the dry run ran commands: %q", h.events)
	}
	s := out.String()
	for i, name := range JoinSteps {
		if !strings.Contains(s, fmt.Sprintf("Step %d/%d: %s", i+1, len(JoinSteps), name)) {
			t.Errorf("step %d (%s) not printed", i+1, name)
		}
	}
	for _, want := range []string{"would write " + hanode.Path, "would seal the pair's key-encryption key", "would run: systemctl start " + RenderUnit} {
		if !strings.Contains(s, want) {
			t.Errorf("dry run output lacks %q:\n%s", want, s)
		}
	}
	noSecrets(t, s, b.PairKey, b.ReplPassword, b.AdminPassword, b.KEK)
}

func TestJoinRefusesAnotherKey(t *testing.T) {
	h, b := nodeB(t)
	_, other := wgPair(t)
	b.B.WireGuardKey = other
	var out bytes.Buffer
	if err := h.env(&out, false).Join(context.Background(), JoinInput{Bundle: b}); err == nil || !strings.Contains(err.Error(), "WireGuard key") {
		t.Fatalf("err %v, want a key mismatch", err)
	}
	if h.get(hanode.Path) != "" {
		t.Error("node.yaml written with a foreign bundle")
	}
}

func TestInit(t *testing.T) {
	h := newHost(t)
	h.local = []netip.Addr{mgmtB}
	_, aPub := wgPair(t)
	a := idA()
	a.WireGuardKey = aPub
	in := InitInput{Own: idB(""), Peer: a}
	var out bytes.Buffer
	pub, err := h.env(&out, false).Init(context.Background(), in)
	if err != nil || pub == "" {
		t.Fatalf("init: %q %v\n%s", pub, err, out.String())
	}
	if !strings.Contains(out.String(), "This node's WireGuard public key: "+pub) {
		t.Error("public key not printed")
	}
	before := tree(t, h.root)
	out.Reset()
	pub2, err := h.env(&out, false).Init(context.Background(), in)
	if err != nil || pub2 != pub {
		t.Fatalf("second init: %q %v", pub2, err)
	}
	if !mapsEqual(before, tree(t, h.root)) {
		t.Error("the second init changed files")
	}
	// Another identity is refused without --replace.
	other := in
	other.Own.Link = netip.MustParseAddr("203.0.113.67")
	if _, err := h.env(&out, false).Init(context.Background(), other); err == nil {
		t.Error("init replaced another identity")
	}
	other.Replace = true
	if _, err := h.env(&out, false).Init(context.Background(), other); err != nil {
		t.Errorf("init --replace: %v", err)
	}
	noSecrets(t, out.String(), strings.TrimSpace(h.get(hanode.WireGuardKeyFile)))
}

func TestInitRefusesALiveCore(t *testing.T) {
	h := newHost(t)
	h.liveNodeA()
	_, bPub := wgPair(t)
	var out bytes.Buffer
	_, err := h.env(&out, false).Init(context.Background(), InitInput{Own: idA(), Peer: idB(bPub)})
	if err == nil || !strings.Contains(err.Error(), "ha adopt") {
		t.Fatalf("err %v, want a pointer to adopt", err)
	}
	if h.get(hanode.Path) != "" {
		t.Error("node.yaml written on a live core")
	}
}

func TestKeygenKeepsTheKey(t *testing.T) {
	h := newHost(t)
	var out bytes.Buffer
	p1, err := h.env(&out, false).Keygen(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p2, err := h.env(&out, false).Keygen(context.Background())
	if err != nil || p1 != p2 {
		t.Fatalf("second keygen %q %v, want %q", p2, err, p1)
	}
	priv := strings.TrimSpace(h.get(hanode.WireGuardKeyFile))
	if strings.Contains(out.String(), priv) {
		t.Error("the private key was printed")
	}
	// Dry run on a host without a key writes nothing.
	h2 := newHost(t)
	out.Reset()
	if _, err := h2.env(&out, true).Keygen(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h2.get(hanode.WireGuardKeyFile) != "" || !strings.Contains(out.String(), "would write "+hanode.WireGuardKeyFile) {
		t.Errorf("dry keygen:\n%s", out.String())
	}
}

func TestWireGuardPublicMatchesWg(t *testing.T) {
	// RFC 7748 6.1 test vector (Alice), as `wg pubkey` computes it.
	priv := "dwdtCnMYpX08FsFyUbJmRd9ML4frwJkqsXf7pR25LCo="
	want := "hSDwCYkwp1R0i33ctD73Wg2/Og0mOBr066SpjqqbTmo="
	if got, err := WireGuardPublic(priv); err != nil || got != want {
		t.Fatalf("WireGuardPublic = %q, %v; want %q", got, err, want)
	}
}

func TestPrintStatus(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 10, 0, time.UTC)
	st := ha.Status{Node: "a", Role: ha.RoleActive, Term: 3, Updated: now.Add(-time.Second), Health: ha.Health{OK: true}}
	st.Peer.Node, st.Peer.Role, st.Peer.Unseeded = "b", ha.RoleFault, true
	var out bytes.Buffer
	PrintStatus(&out, st, false, now)
	for _, want := range []string{"Node a: ACTIVE, term 3", "Peer b", "not seeded yet", "health:      OK"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
}

// Adopt refuses a node whose walk does not reach the upstream router, a
// router outside the pair announcing a floating address, and a node whose
// OSPF database cannot be read; nothing is written.
func TestAdoptChecksRouting(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(h *host)
		in   func(in *AdoptInput)
		want string
	}{
		{name: "no upstream", in: func(in *AdoptInput) { in.Upstream = netip.Addr{} }, want: "upstream router is required"},
		{name: "upstream is the peer", in: func(in *AdoptInput) { in.Upstream = transitB }, want: "upstream_rid"},
		{name: "wrong upstream", in: func(in *AdoptInput) { in.Upstream = netip.MustParseAddr("198.51.100.77") }, want: "does not reach the upstream router"},
		{name: "detached", set: func(h *host) { h.detached = true }, want: "does not reach the upstream router"},
		{name: "foreign holder", set: func(h *host) { h.foreign = []string{floatDNS} }, want: "router 198.51.100.99 announces 203.0.113.22"},
		{name: "ospf down", set: func(h *host) { h.ospfDown = true }, want: "cannot read the OSPF database"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHost(t)
			h.liveNodeA()
			if c.set != nil {
				c.set(h)
			}
			_, bPub := wgPair(t)
			in := adoptInput(bPub)
			if c.in != nil {
				c.in(&in)
			}
			before := tree(t, h.root)
			var out bytes.Buffer
			err := h.env(&out, false).Adopt(context.Background(), in)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
			if !mapsEqual(before, tree(t, h.root)) {
				t.Error("a refused adopt changed files")
			}
		})
	}
}

// Join refuses a foreign holder of a floating address before it writes
// anything; with this node's OSPF not running yet it checks after the
// rendering, and a foreign holder seen then fails the join.
func TestJoinChecksRouting(t *testing.T) {
	h, b := nodeB(t)
	h.foreign = []string{floatN2}
	var out bytes.Buffer
	if err := h.env(&out, false).Join(context.Background(), JoinInput{Bundle: b}); err == nil || !strings.Contains(err.Error(), "outside the pair") {
		t.Fatalf("err %v", err)
	}
	if h.get(hanode.Path) != "" {
		t.Error("node.yaml written with a foreign holder")
	}

	h, b = nodeB(t)
	h.seedAfter = 3
	h.ospfDown = true
	env := h.env(&out, false)
	env.LinkWait = 3 * time.Second
	err := env.Join(context.Background(), JoinInput{Bundle: b})
	if err != nil || !strings.Contains(out.String(), "checked after the rendering") || !strings.Contains(out.String(), "warning: gave up") {
		t.Fatalf("join with OSPF down: %v\n%s", err, out.String())
	}

	h, b = nodeB(t)
	h.seedAfter = 3
	h.ospfDown = true
	out.Reset()
	env = h.env(&out, false)
	env.Run = &foreignAfterRender{h}
	if err := env.Join(context.Background(), JoinInput{Bundle: b}); err == nil || !strings.Contains(err.Error(), "outside the pair") {
		t.Fatalf("a foreign holder after the rendering: %v\n%s", err, out.String())
	}
}

// foreignAfterRender brings OSPF up with a foreign holder once the render
// unit ran.
type foreignAfterRender struct{ h *host }

func (f *foreignAfterRender) Run(ctx context.Context, name string, args ...string) (string, error) {
	line := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if line == "systemctl start "+RenderUnit {
		f.h.ospfDown, f.h.foreign = false, []string{floatN2}
	}
	return f.h.Run(ctx, name, args...)
}

func TestBundleNeedsUpstream(t *testing.T) {
	h, _ := adopted(t)
	n, _ := hanode.Load(h.path(hanode.Path))
	n.UpstreamRID = netip.Addr{}
	b, _ := marshalNode(n)
	h.put(hanode.Path, string(b), 0o644)
	var out bytes.Buffer
	if err := h.env(&out, false).MakeBundle(context.Background(), filepath.Join(t.TempDir(), "b.yaml")); err == nil || !strings.Contains(err.Error(), "set-upstream") {
		t.Fatalf("err %v", err)
	}
}

func TestSetUpstream(t *testing.T) {
	h, _ := adopted(t)
	h.events = nil
	var out bytes.Buffer
	// Unchanged: nothing restarts.
	if err := h.env(&out, false).SetUpstream(context.Background(), upstream); err != nil || len(h.events) != 0 {
		t.Fatalf("unchanged: %v %q", err, h.events)
	}
	// A router the walk does not reach is refused.
	other := netip.MustParseAddr("198.51.100.77")
	if err := h.env(&out, false).SetUpstream(context.Background(), other); err == nil || !strings.Contains(err.Error(), "does not reach") {
		t.Fatalf("unreached router: %v", err)
	}
	// The walk reaches the peer, but the peer is never the upstream.
	if err := h.env(&out, false).SetUpstream(context.Background(), transitB); err == nil {
		t.Fatal("the peer accepted as the upstream router")
	}
	// A reached router: written, the controller restarted.
	h.foreign = nil
	n, _ := hanode.Load(h.path(hanode.Path))
	n.UpstreamRID = netip.MustParseAddr("198.51.100.5")
	b, _ := marshalNode(n)
	h.put(hanode.Path, string(b), 0o644)
	if err := h.env(&out, false).SetUpstream(context.Background(), upstream); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if n, _ := hanode.Load(h.path(hanode.Path)); n.UpstreamRID != upstream {
		t.Errorf("upstream_rid %s", n.UpstreamRID)
	}
	indexOf(t, h.events, "cmd systemctl try-restart "+ControllerUnit)
}

// Node b's network files pinned node a's NIC MACs (the model is the pair's):
// at its first reboot node b's management NIC kept the kernel's name and
// lost its address. node.yaml records this host's own interfaces at join;
// a node file from before that gets them from set-upstream.
func TestNodeRecordsItsOwnMACs(t *testing.T) {
	h, b := nodeB(t)
	h.seedAfter = 3
	h.macs = map[string]string{"eth0": "02:00:00:00:0b:01", "ens19": "02:00:00:00:0b:02"}
	var out bytes.Buffer
	if err := h.env(&out, false).Join(context.Background(), JoinInput{Bundle: b}); err != nil {
		t.Fatalf("join: %v\n%s", err, out.String())
	}
	n, err := hanode.Load(h.path(hanode.Path))
	if err != nil || !maps.Equal(n.MACs, h.macs) {
		t.Fatalf("node.yaml macs %v (%v), want %v", n.MACs, err, h.macs)
	}
	// A node file without macs (written by an older build).
	n.MACs = nil
	nb, _ := marshalNode(n)
	h.put(hanode.Path, string(nb), 0o644)
	h.events = nil
	if err := h.env(&out, false).SetUpstream(context.Background(), n.UpstreamRID); err != nil {
		t.Fatalf("set-upstream: %v\n%s", err, out.String())
	}
	if n, _ := hanode.Load(h.path(hanode.Path)); !maps.Equal(n.MACs, h.macs) {
		t.Fatalf("set-upstream did not record the macs: %v", n.MACs)
	}
	for _, e := range h.events {
		if strings.Contains(e, "restart") {
			t.Errorf("recording the macs restarted something: %q", h.events)
		}
	}
}

// A redeploy whose network change waits for Keep says so in the waiting
// note: the operator following the steps must keep it in time.
func TestRedeployWaitingNote(t *testing.T) {
	cases := []struct {
		st   hactl.RedeployStatus
		want string
	}{
		{hactl.RedeployStatus{JobID: 6, Detail: "job 6"}, "deployment job 6 running"},
		{hactl.RedeployStatus{JobID: 6}, "deployment job 6 running"},
		{hactl.RedeployStatus{JobID: 6, Detail: "job 6: network change x waits for Keep. Sign in and keep it on the Network page"},
			"deployment job 6 running: job 6: network change x waits for Keep. Sign in and keep it on the Network page"},
	}
	for _, c := range cases {
		if got := redeployWaiting(c.st); got != c.want {
			t.Errorf("redeployWaiting(%+v) = %q, want %q", c.st, got, c.want)
		}
	}
}

// The agent's unit cannot load modules (ProtectKernelModules=yes): adopt
// goes on, and the controller's unit loads the softdog when it starts. A
// loaded softdog is not loaded again. Seen live: a pairing from the web UI
// stopped at "modprobe: FATAL: Module softdog not found".
func TestAdoptWithoutModuleLoading(t *testing.T) {
	h := newHost(t)
	h.liveNodeA()
	h.noModules = true
	_, bPub := wgPair(t)
	var out bytes.Buffer
	if err := h.env(&out, false).Adopt(context.Background(), adoptInput(bPub)); err != nil {
		t.Fatalf("adopt in the agent's sandbox: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "the HA controller's unit loads it when it starts") {
		t.Errorf("no note about the softdog:\n%s", out.String())
	}

	h2 := newHost(t)
	h2.liveNodeA()
	h2.put(SoftdogModuleDir+"/parameters/soft_margin", "45\n", 0o644)
	out.Reset()
	if err := h2.env(&out, false).Adopt(context.Background(), adoptInput(bPub)); err != nil {
		t.Fatalf("adopt: %v\n%s", err, out.String())
	}
	for _, e := range h2.events {
		if e == "cmd modprobe softdog" {
			t.Error("a loaded softdog was loaded again")
		}
	}
}
