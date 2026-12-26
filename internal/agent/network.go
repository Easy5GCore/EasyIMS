package agent

// Network transaction engine (ADR-0010): write 05-easyims-* networkd files,
// arm a rollback timer, apply, and keep the change only when the browser
// confirms in time. A boot guard restores an unconfirmed change after a
// reboot or power loss inside the window.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

const (
	netDir        = "/etc/systemd/network"
	netConf       = "/etc/systemd/networkd.conf.d/50-easyims.conf"
	netStateDir   = "/var/lib/easyims/net"
	netplanDir    = "/etc/netplan"
	cloudNetCfg   = "/etc/cloud/cloud.cfg.d/99-easyims-disable-network.cfg"
	fwPath        = "/etc/easyims/firewall.nft"
	netConfWanted = "# Managed by EasyIMS. Edits here are overwritten: use the web UI.\n[Network]\nManageForeignRoutes=no\nManageForeignRoutingPolicyRules=no\nManageForeignNextHops=no\n"
	keepTx        = 30
)

var netFileRe = regexp.MustCompile(`^05-easyims-[A-Za-z0-9_.-]{1,15}\.(network|netdev|link)$`)
var linkNameRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,14}$`)
var txIDRe = regexp.MustCompile(`^[0-9]{8}t[0-9]{6}-[0-9a-f]{6}$`)

func pendingPath() string     { return filepath.Join(netStateDir, "pending") }
func ownedPath() string       { return filepath.Join(netStateDir, "owned") }
func txPath(id string) string { return filepath.Join(netStateDir, "tx", id) }
func timerUnit(id string) string {
	return "easyims-net-rollback-" + strings.ReplaceAll(id, "t", "-")
}

// netLock serializes transactions between the agent and the rollback timer process.
func netLock() (func(), error) {
	if err := os.MkdirAll(netStateDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(netStateDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); f.Close() }, nil
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// ----- state -----

type txSnapshot struct {
	Files       []string `json:"files"`        // 05-easyims-* that existed
	ConfExisted bool     `json:"conf_existed"` // networkd.conf.d drop-in existed
	ConfContent string   `json:"conf_content"`
	Virtual     []string `json:"virtual"` // virtual links present before
	Reconfigure []string `json:"reconfigure"`
	// Firewall: whether the ruleset file existed, its content, and whether this change touches it.
	FwExisted bool   `json:"fw_existed"`
	FwContent string `json:"fw_content"`
	FwTouched bool   `json:"fw_touched"`
	// FRR: whether this change touches it, and its state before.
	FRRTouched bool        `json:"frr_touched"`
	FRR        frrSnapshot `json:"frr"`
	// Listen: the API's listen address moved with this change; ListenConf is
	// the configuration file as it was.
	Listen     *agentapi.ListenFollow `json:"listen,omitempty"`
	ListenConf string                 `json:"listen_conf,omitempty"`
}

func readTx(id string) (*agentapi.NetTx, error) {
	b, err := os.ReadFile(filepath.Join(txPath(id), "tx.json"))
	if err != nil {
		return nil, err
	}
	var t agentapi.NetTx
	return &t, json.Unmarshal(b, &t)
}

func writeTx(t *agentapi.NetTx) error {
	b, _ := json.MarshalIndent(t, "", "  ")
	return atomicWrite(filepath.Join(txPath(t.ID), "tx.json"), b, 0o600)
}

func atomicWrite(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".easyims-tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	f.Close()
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func pendingID() string {
	b, err := os.ReadFile(pendingPath())
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(b))
	if !txIDRe.MatchString(id) {
		return ""
	}
	return id
}

func managedFiles() []string {
	ents, _ := os.ReadDir(netDir)
	var out []string
	for _, e := range ents {
		if netFileRe.MatchString(e.Name()) && e.Type().IsRegular() {
			out = append(out, e.Name())
		}
	}
	return out
}

func virtualKind(t string) bool {
	return slices.Contains([]string{"dummy", "vlan", "bridge", "bond"}, t)
}

func virtualLinks() []string {
	ls, _ := netlink.LinkList()
	var out []string
	for _, l := range ls {
		if virtualKind(l.Type()) {
			out = append(out, l.Attrs().Name)
		}
	}
	sort.Strings(out)
	return out
}

func scopeName(s int) string {
	switch netlink.Scope(s) {
	case netlink.SCOPE_UNIVERSE:
		return "global"
	case netlink.SCOPE_LINK:
		return "link"
	case netlink.SCOPE_HOST:
		return "host"
	case netlink.SCOPE_SITE:
		return "site"
	}
	return fmt.Sprint(s)
}

var protoNames = map[int]string{2: "kernel", 3: "boot", 4: "static", 16: "dhcp", 9: "ra", 186: "bgp", 188: "ospf", 196: "zstatic"}

func setupStates(ctx context.Context) map[string]string {
	out := map[string]string{}
	raw, err := run(ctx, "networkctl", "list", "--json=short", "--no-pager")
	if err != nil {
		return out
	}
	var v struct {
		Interfaces []struct {
			Name                string
			AdministrativeState string
		}
	}
	if json.Unmarshal([]byte(raw), &v) == nil {
		for _, i := range v.Interfaces {
			out[i.Name] = i.AdministrativeState
		}
	}
	return out
}

func liveLinks(ctx context.Context) []agentapi.NetLink {
	ls, _ := netlink.LinkList()
	setup := setupStates(ctx)
	byIndex := map[int]string{}
	for _, l := range ls {
		byIndex[l.Attrs().Index] = l.Attrs().Name
	}
	out := []agentapi.NetLink{}
	for _, l := range ls {
		a := l.Attrs()
		nl := agentapi.NetLink{
			Index: a.Index, Name: a.Name, Kind: l.Type(), MAC: a.HardwareAddr.String(), MTU: a.MTU,
			Up: a.Flags&net.FlagUp != 0, OperState: a.OperState.String(),
			Master: byIndex[a.MasterIndex], Parent: byIndex[a.ParentIndex], Setup: setup[a.Name],
			Addresses: []agentapi.NetAddr{},
		}
		if len(a.PermHWAddr) > 0 {
			nl.PermMAC = a.PermHWAddr.String()
		}
		if v, ok := l.(*netlink.Vlan); ok {
			nl.VLANID = v.VlanId
		}
		if s := a.Statistics; s != nil {
			nl.Stats = agentapi.NetStats{RxBytes: s.RxBytes, TxBytes: s.TxBytes, RxPackets: s.RxPackets, TxPackets: s.TxPackets,
				RxErrors: s.RxErrors, TxErrors: s.TxErrors, RxDropped: s.RxDropped, TxDropped: s.TxDropped}
		}
		if b, err := os.ReadFile(filepath.Join("/sys/class/net", a.Name, "speed")); err == nil {
			fmt.Sscan(strings.TrimSpace(string(b)), &nl.Speed)
			if nl.Speed < 0 {
				nl.Speed = 0
			}
		}
		addrs, _ := netlink.AddrList(l, netlink.FAMILY_ALL)
		for _, ad := range addrs {
			fam := 4
			if ad.IP.To4() == nil {
				fam = 6
			}
			nl.Addresses = append(nl.Addresses, agentapi.NetAddr{
				CIDR: ad.IPNet.String(), Family: fam, Scope: scopeName(ad.Scope),
				Dynamic: ad.Flags&unix.IFA_F_PERMANENT == 0,
			})
		}
		out = append(out, nl)
	}
	return out
}

func liveRoutes() []agentapi.NetRoute {
	out := []agentapi.NetRoute{}
	ls, _ := netlink.LinkList()
	names := map[int]string{}
	for _, l := range ls {
		names[l.Attrs().Index] = l.Attrs().Name
	}
	rs, err := netlink.RouteListFiltered(netlink.FAMILY_ALL, &netlink.Route{Table: unix.RT_TABLE_UNSPEC}, netlink.RT_FILTER_TABLE)
	if err != nil {
		return out
	}
	for _, r := range rs {
		if r.Table == unix.RT_TABLE_LOCAL || r.Type != unix.RTN_UNICAST {
			continue
		}
		fam := 4
		if r.Family == unix.AF_INET6 {
			fam = 6
		}
		dst := "0.0.0.0/0"
		if fam == 6 {
			dst = "::/0"
		}
		if r.Dst != nil {
			dst = r.Dst.String()
		}
		if fam == 6 && strings.HasPrefix(dst, "fe80::") {
			continue
		}
		nr := agentapi.NetRoute{Destination: dst, Interface: names[r.LinkIndex], Metric: r.Priority, Table: r.Table,
			Protocol: protoNames[int(r.Protocol)], Scope: scopeName(int(r.Scope)), Family: fam}
		if nr.Protocol == "" {
			nr.Protocol = fmt.Sprint(int(r.Protocol))
		}
		if r.Gw != nil {
			nr.Gateway = r.Gw.String()
		}
		if r.Src != nil {
			nr.Source = r.Src.String()
		}
		out = append(out, nr)
	}
	return out
}

func netplanFiles() []string {
	m, _ := filepath.Glob(filepath.Join(netplanDir, "*.yaml"))
	return m
}

func (s *Server) handleNetState(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st := agentapi.NetState{Links: liveLinks(ctx), Routes: liveRoutes(), ManagedFiles: []agentapi.NetFile{}, NetplanFiles: netplanFiles()}
	for _, f := range managedFiles() {
		if b, err := os.ReadFile(filepath.Join(netDir, f)); err == nil {
			st.ManagedFiles = append(st.ManagedFiles, agentapi.NetFile{Name: f, Content: string(b)})
		}
	}
	_, err := os.Stat(ownedPath())
	st.Owned = err == nil
	if !st.Owned && len(st.NetplanFiles) > 0 {
		if out, err := run(ctx, "netplan", "get", "all"); err == nil {
			st.Netplan = out
		}
	}
	if id := pendingID(); id != "" {
		if t, err := readTx(id); err == nil {
			st.Pending = t
		}
	}
	if b, err := os.ReadFile(fwPath); err == nil {
		st.Firewall = string(b)
	}
	_, err = run(ctx, "nft", "list", "table", "inet", "easyims")
	st.FirewallActive = err == nil
	st.OtherFirewalls = otherFirewalls(ctx)
	st.Listeners = listeners(ctx)
	st.Routing = frrState(ctx)
	writeJSON(w, st)
}

func (s *Server) handleNetTx(w http.ResponseWriter, _ *http.Request) {
	ents, _ := os.ReadDir(filepath.Join(netStateDir, "tx"))
	out := []agentapi.NetTx{}
	for i := len(ents) - 1; i >= 0; i-- {
		if t, err := readTx(ents[i].Name()); err == nil {
			t.Links = nil
			out = append(out, *t)
		}
	}
	writeJSON(w, out)
}

// ----- apply -----

func (s *Server) handleNetApply(w http.ResponseWriter, r *http.Request) {
	var req agentapi.NetApplyRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	t, err := s.netApply(r.Context(), req)
	if err != nil {
		code := http.StatusInternalServerError
		var be badReq
		if errors.As(err, &be) {
			code = http.StatusUnprocessableEntity
		}
		writeErr(w, code, "net_apply", err)
		return
	}
	writeJSON(w, t)
}

type badReq struct{ error }

func (s *Server) netApply(ctx context.Context, req agentapi.NetApplyRequest) (*agentapi.NetTx, error) {
	seen := map[string]bool{}
	for _, f := range req.Files {
		if !netFileRe.MatchString(f.Name) || seen[f.Name] {
			return nil, badReq{fmt.Errorf("file name %q is not allowed", f.Name)}
		}
		if len(f.Content) > 64<<10 || strings.ContainsRune(f.Content, 0) {
			return nil, badReq{fmt.Errorf("%s: content is not acceptable", f.Name)}
		}
		seen[f.Name] = true
	}
	if err := haCheckNet(req.Files, req.Routing); err != nil {
		return nil, badReq{err}
	}
	for _, n := range append(slices.Clone(req.Delete), req.Reconfigure...) {
		if !linkNameRe.MatchString(n) || n == "lo" {
			return nil, badReq{fmt.Errorf("link name %q is not allowed", n)}
		}
	}
	for _, n := range req.Delete {
		if l, err := netlink.LinkByName(n); err == nil && !virtualKind(l.Type()) {
			return nil, badReq{fmt.Errorf("%s is a %s link and can't be deleted", n, l.Type())}
		}
	}
	if req.TimeoutSec == 0 {
		req.TimeoutSec = 180
	}
	if req.TimeoutSec < 30 || req.TimeoutSec > 900 {
		return nil, badReq{errors.New("the confirmation window must be 30-900 seconds")}
	}
	if req.Firewall != nil && *req.Firewall != "" {
		if len(*req.Firewall) > 256<<10 || strings.ContainsRune(*req.Firewall, 0) {
			return nil, badReq{errors.New("the firewall ruleset is not acceptable")}
		}
		if err := checkRuleset(ctx, *req.Firewall); err != nil {
			return nil, badReq{err}
		}
	}
	if r := req.Routing; r != nil {
		if err := checkRouting(ctx, r); err != nil {
			return nil, err
		}
	}
	unlock, err := netLock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if id := pendingID(); id != "" {
		return nil, badReq{fmt.Errorf("network change %s is waiting for confirmation; keep or revert it first", id)}
	}

	rnd := make([]byte, 3)
	_, _ = rand.Read(rnd)
	now := time.Now()
	id := strings.ToLower(now.UTC().Format("20060102T150405")) + "-" + hex.EncodeToString(rnd)
	dir := txPath(id)
	if err := os.MkdirAll(filepath.Join(dir, "before"), 0o700); err != nil {
		return nil, err
	}
	// Snapshot.
	snap := txSnapshot{Files: managedFiles(), Virtual: virtualLinks(), Reconfigure: req.Reconfigure}
	for _, f := range snap.Files {
		b, err := os.ReadFile(filepath.Join(netDir, f))
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "before", f), b, 0o600); err != nil {
			return nil, err
		}
	}
	if b, err := os.ReadFile(netConf); err == nil {
		snap.ConfExisted, snap.ConfContent = true, string(b)
	}
	if b, err := os.ReadFile(fwPath); err == nil {
		snap.FwExisted, snap.FwContent = true, string(b)
	}
	snap.FwTouched = req.Firewall != nil
	if lf := req.ListenFollow; lf != nil {
		if err := checkListenFollow(lf); err != nil {
			_ = os.RemoveAll(dir)
			return nil, badReq{err}
		}
		b, err := os.ReadFile(listenConfPath)
		if err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
		snap.Listen, snap.ListenConf = lf, string(b)
	}
	if req.Routing != nil {
		snap.FRRTouched = true
		if snap.FRR, err = snapshotFRR(ctx, id); err != nil {
			return nil, err
		}
	}
	sb, _ := json.MarshalIndent(snap, "", "  ")
	if err := atomicWrite(filepath.Join(dir, "snapshot.json"), sb, 0o600); err != nil {
		return nil, err
	}
	t := &agentapi.NetTx{ID: id, Status: "pending", Summary: req.Summary, Takeover: req.Takeover, Created: now,
		Deadline: now.Add(time.Duration(req.TimeoutSec) * time.Second), Meta: req.Meta, ListenFollow: req.ListenFollow}
	if err := writeTx(t); err != nil {
		return nil, err
	}
	// Arm the rollback before touching anything.
	if err := atomicWrite(pendingPath(), []byte(id+"\n"), 0o600); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		exe = "/usr/bin/easyims-agent"
	}
	if _, err := run(ctx, "systemd-run", "--unit="+timerUnit(id), "--description=EasyIMS: revert unconfirmed network change "+id,
		fmt.Sprintf("--on-active=%ds", req.TimeoutSec), "--timer-property=AccuracySec=1s", "--collect",
		exe, "net-rollback", id); err != nil {
		_ = os.Remove(pendingPath())
		t.Status, t.Reason, t.Finished = "failed", "could not arm the rollback timer: "+err.Error(), time.Now()
		_ = writeTx(t)
		return nil, err
	}
	s.log.Info("network change applying", "tx", id, "files", len(req.Files), "delete", req.Delete, "deadline", t.Deadline)

	stale, err := applyFiles(ctx, req, snap)
	if len(stale) > 0 {
		s.log.Info("network change: removed routes networkd left behind", "tx", id, "routes", stale)
	}
	if err == nil && req.ListenFollow != nil {
		// The API listens on the old and the new address until the confirm.
		err = followListen(id, req.ListenFollow)
	}
	if err == nil && req.Routing != nil {
		t.Routing, t.RoutingResidual, err = applyRouting(ctx, req.Routing)
	}
	if err != nil {
		s.log.Error("network apply failed; reverting", "tx", id, "err", err)
		if rerr := rollbackLocked(ctx, id, "apply failed: "+err.Error()); rerr != nil {
			s.log.Error("network rollback failed", "tx", id, "err", rerr)
		}
		return nil, err
	}
	t.Links = liveLinks(ctx)
	t.Errors = networkdErrors(ctx, now)
	if req.Routing != nil {
		t.Errors = append(t.Errors, frrErrors(ctx, now)...)
		s.log.Info("routing applied", "tx", id, "frr", t.Routing, "advanced_residual", len(t.RoutingResidual))
	}
	_ = writeTx(t)
	return t, nil
}

// applyFiles writes the change and has networkd take it. stale lists the
// dropped routes it removed from the kernel itself (see removeStaleRoutes).
func applyFiles(ctx context.Context, req agentapi.NetApplyRequest, snap txSnapshot) (stale []string, err error) {
	// changed: whether networkd has anything new to load. A rewritten file
	// counts as changed for networkd even with the same content, and a
	// reload then reconfigures its link (dropping addresses EasyIMS doesn't
	// manage), so unchanged files are left alone: a firewall-only change
	// doesn't touch the interfaces.
	changed := len(req.Reconfigure) > 0
	for _, n := range req.Delete {
		if _, err := netlink.LinkByName(n); err == nil {
			if _, err := run(ctx, "networkctl", "delete", n); err != nil {
				return nil, err
			}
			changed = true
		}
	}
	before := readNetworkFiles(snap.Files, func(n string) ([]byte, error) { return os.ReadFile(filepath.Join(netDir, n)) })
	after := map[string]string{}
	keep := map[string]bool{}
	for _, f := range req.Files {
		after[f.Name] = f.Content
		keep[f.Name] = true
		path := filepath.Join(netDir, f.Name)
		if old, err := os.ReadFile(path); err == nil && string(old) == f.Content {
			continue
		}
		if err := atomicWrite(path, []byte(f.Content), 0o644); err != nil {
			return nil, err
		}
		changed = true
	}
	for _, f := range snap.Files {
		if !keep[f] {
			if err := os.Remove(filepath.Join(netDir, f)); err != nil && !os.IsNotExist(err) {
				return nil, err
			}
			changed = true
		}
	}
	restart := false
	if !snap.ConfExisted || snap.ConfContent != netConfWanted {
		if err := atomicWrite(netConf, []byte(netConfWanted), 0o644); err != nil {
			return nil, err
		}
		restart, changed = true, true
	}
	syscall.Sync()
	if changed {
		if err := reloadNetworkd(ctx, restart, req.Reconfigure); err != nil {
			return nil, err
		}
		removed, errs := removeStaleRoutes(droppedRoutes(before, after))
		stale = append(removed, errs...)
	}
	if req.Firewall != nil {
		return stale, loadFirewall(ctx, *req.Firewall)
	}
	return stale, nil
}

// checkRuleset validates a ruleset with nft -c.
func checkRuleset(ctx context.Context, rules string) error {
	f, err := os.CreateTemp(netStateDir, "check-*.nft")
	if err != nil {
		if err := os.MkdirAll(netStateDir, 0o700); err != nil {
			return err
		}
		if f, err = os.CreateTemp(netStateDir, "check-*.nft"); err != nil {
			return err
		}
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(rules); err != nil {
		f.Close()
		return err
	}
	f.Close()
	if out, err := run(ctx, "nft", "-c", "-f", f.Name()); err != nil {
		return fmt.Errorf("nftables rejected the ruleset: %s", strings.TrimSpace(out))
	}
	return nil
}

// loadFirewall writes and loads the ruleset; "" removes EasyIMS's table.
func loadFirewall(ctx context.Context, rules string) error {
	if rules == "" {
		_, _ = run(ctx, "nft", "delete", "table", "inet", "easyims")
		if err := os.Remove(fwPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := atomicWrite(fwPath, []byte(rules), 0o640); err != nil {
		return err
	}
	_, err := run(ctx, "nft", "-f", fwPath)
	return err
}

func otherFirewalls(ctx context.Context) []string {
	out := []string{}
	if o, err := run(ctx, "ufw", "status"); err == nil && strings.Contains(o, "Status: active") {
		out = append(out, "ufw")
	}
	if _, err := run(ctx, "systemctl", "is-active", "--quiet", "firewalld.service"); err == nil {
		out = append(out, "firewalld")
	}
	if _, err := run(ctx, "systemctl", "is-enabled", "--quiet", "nftables.service"); err == nil {
		out = append(out, "nftables.service (it flushes every table when it starts)")
	}
	return out
}

// listeners parses `ss -H -tulnp`.
func listeners(ctx context.Context) []agentapi.NetListener {
	out := []agentapi.NetListener{}
	raw, err := run(ctx, "ss", "-H", "-tulnp")
	if err != nil {
		return out
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		local := f[4]
		i := strings.LastIndex(local, ":")
		if i < 0 {
			continue
		}
		port := 0
		fmt.Sscan(local[i+1:], &port)
		addr := strings.Trim(local[:i], "[]")
		if addr == "*" {
			addr = "::"
		}
		proc := ""
		if len(f) >= 7 {
			if j := strings.Index(f[6], "((\""); j >= 0 {
				rest := f[6][j+3:]
				if k := strings.Index(rest, "\""); k >= 0 {
					proc = rest[:k]
				}
			}
		}
		key := f[0] + local
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, agentapi.NetListener{Proto: f[0], Address: addr, Port: port, Process: proc})
	}
	return out
}

func reloadNetworkd(ctx context.Context, restart bool, links []string) error {
	if restart {
		if _, err := run(ctx, "systemctl", "restart", "systemd-networkd.service"); err != nil {
			return err
		}
	} else if _, err := run(ctx, "networkctl", "reload"); err != nil {
		return err
	}
	// New netdevs appear shortly after a reload.
	deadline := time.Now().Add(5 * time.Second)
	var existing []string
	for {
		existing = existing[:0]
		missing := false
		for _, n := range links {
			if _, err := netlink.LinkByName(n); err == nil {
				existing = append(existing, n)
			} else {
				missing = true
			}
		}
		if !missing || time.Now().After(deadline) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if len(existing) > 0 {
		if _, err := run(ctx, "networkctl", append([]string{"reconfigure"}, existing...)...); err != nil {
			return err
		}
	}
	// Wait for the links to settle.
	end := time.Now().Add(20 * time.Second)
	for time.Now().Before(end) {
		st := setupStates(ctx)
		busy := false
		for _, n := range existing {
			if s := st[n]; s == "configuring" || s == "pending" || s == "initialized" {
				busy = true
			}
		}
		if !busy {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	return nil
}

func networkdErrors(ctx context.Context, since time.Time) []string {
	out, err := run(ctx, "journalctl", "-u", "systemd-networkd.service", "--since", "@"+fmt.Sprint(since.Unix()), "-p", "warning", "-o", "cat", "--no-pager", "-n", "50")
	if err != nil {
		return nil
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l = strings.TrimSpace(l); l != "" && l != "-- No entries --" {
			lines = append(lines, l)
		}
	}
	return lines
}

// ----- commit / rollback -----

func (s *Server) handleNetCommit(w http.ResponseWriter, r *http.Request) {
	var req struct{ ID string }
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	t, err := commit(r.Context(), req.ID)
	if err != nil {
		writeErr(w, http.StatusConflict, "net_commit", err)
		return
	}
	s.log.Info("network change kept", "tx", req.ID)
	writeJSON(w, t)
}

func (s *Server) handleNetRollback(w http.ResponseWriter, r *http.Request) {
	var req struct{ ID string }
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	unlock, err := netLock()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "net_rollback", err)
		return
	}
	err = rollbackLocked(r.Context(), req.ID, "reverted by an administrator")
	unlock()
	if err != nil {
		writeErr(w, http.StatusConflict, "net_rollback", err)
		return
	}
	s.log.Info("network change reverted", "tx", req.ID)
	t, _ := readTx(req.ID)
	writeJSON(w, t)
}

func commit(ctx context.Context, id string) (*agentapi.NetTx, error) {
	unlock, err := netLock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if !txIDRe.MatchString(id) || pendingID() != id {
		return nil, fmt.Errorf("network change %s is not waiting for confirmation (it may have been reverted)", id)
	}
	t, err := readTx(id)
	if err != nil {
		return nil, err
	}
	if time.Now().After(t.Deadline) {
		return nil, fmt.Errorf("network change %s missed its confirmation deadline", id)
	}
	_, _ = run(ctx, "systemctl", "stop", timerUnit(id)+".timer", timerUnit(id)+".service")
	if t.Takeover {
		if err := takeOver(ctx, id); err != nil {
			// The new files already shadow netplan; finishing the takeover can be retried.
			t.Reason = "kept, but netplan could not be moved aside: " + err.Error()
		}
	}
	_ = os.Remove(pendingPath())
	if t.ListenFollow != nil {
		// Kept: the API listens on the new address only.
		if err := commitListen(id, t.ListenFollow); err != nil {
			t.Reason = "kept, but the listener state could not be written: " + err.Error()
		}
	}
	// The snapshot's frr.conf carries secrets: gone once the change is kept.
	_ = os.RemoveAll(frrBeforeDir(id))
	t.Status, t.Finished = "committed", time.Now()
	t.Links = nil
	if err := writeTx(t); err != nil {
		return nil, err
	}
	pruneTx()
	return t, nil
}

// takeOver moves netplan's YAML aside (EasyIMS's files already shadow it),
// stops cloud-init from rewriting the network config, and clears netplan's
// generated runtime files.
func takeOver(ctx context.Context, id string) error {
	dst := filepath.Join(netStateDir, "imported", id)
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	for _, f := range netplanFiles() {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, filepath.Base(f)), b, 0o600); err != nil {
			return err
		}
		if err := os.Remove(f); err != nil {
			return err
		}
	}
	readme := "EasyIMS manages this host's network (systemd-networkd files in /etc/systemd/network/05-easyims-*).\n" +
		"Change it in the EasyIMS web UI. The netplan files that were here are kept in " + dst + ".\n"
	_ = os.WriteFile(filepath.Join(netplanDir, "README-easyims"), []byte(readme), 0o644)
	if _, err := os.Stat("/etc/cloud/cloud.cfg.d"); err == nil {
		_ = atomicWrite(cloudNetCfg, []byte("# Written by EasyIMS: the network is managed in the EasyIMS web UI.\nnetwork: {config: disabled}\n"), 0o644)
	}
	if _, err := run(ctx, "netplan", "generate"); err != nil {
		return err
	}
	_, _ = run(ctx, "networkctl", "reload")
	return atomicWrite(ownedPath(), []byte(id+"\n"), 0o600)
}

func rollback(ctx context.Context, id, reason string) error {
	unlock, err := netLock()
	if err != nil {
		return err
	}
	defer unlock()
	return rollbackLocked(ctx, id, reason)
}

func rollbackLocked(ctx context.Context, id, reason string) error {
	if !txIDRe.MatchString(id) || pendingID() != id {
		return fmt.Errorf("network change %s is not pending", id)
	}
	t, err := readTx(id)
	if err != nil {
		return err
	}
	// The change's routes networkd may not remove itself (see
	// removeStaleRoutes): what the files say now, before they are restored.
	changed := readNetworkFiles(managedFiles(), func(n string) ([]byte, error) { return os.ReadFile(filepath.Join(netDir, n)) })
	snap, err := restoreFiles(id)
	if err != nil {
		return err
	}
	// Remove virtual links the change created.
	for _, n := range virtualLinks() {
		if !slices.Contains(snap.Virtual, n) {
			_, _ = run(ctx, "networkctl", "delete", n)
		}
	}
	links := slices.Clone(snap.Reconfigure)
	for _, f := range snap.Files {
		n := strings.TrimSuffix(strings.TrimPrefix(f, "05-easyims-"), filepath.Ext(f))
		if !slices.Contains(links, n) {
			links = append(links, n)
		}
	}
	restart := !snap.ConfExisted || snap.ConfContent != netConfWanted
	rerr := reloadNetworkd(ctx, restart, links)
	if rerr == nil {
		restored := readNetworkFiles(snap.Files, func(n string) ([]byte, error) { return os.ReadFile(filepath.Join(netDir, n)) })
		_, _ = removeStaleRoutes(droppedRoutes(changed, restored))
	}
	if snap.FwTouched {
		fw := ""
		if snap.FwExisted {
			fw = snap.FwContent
		}
		if err := loadFirewall(ctx, fw); err != nil && rerr == nil {
			rerr = err
		}
	}
	if snap.FRRTouched {
		if err := rollbackFRR(ctx, id, snap.FRR); err != nil && rerr == nil {
			rerr = err
		}
		_ = os.RemoveAll(frrBeforeDir(id))
	}
	if snap.Listen != nil {
		if err := restoreListen(id, snap); err != nil && rerr == nil {
			rerr = err
		}
	}
	_, _ = run(ctx, "systemctl", "stop", timerUnit(id)+".timer")
	_ = os.Remove(pendingPath())
	t.Status, t.Reason, t.Finished, t.Links = "rolled_back", reason, time.Now(), nil
	if rerr != nil {
		t.Reason += "; reloading networkd failed: " + rerr.Error()
	}
	return writeTx(t)
}

// restoreFiles puts the snapshot's files back.
func restoreFiles(id string) (txSnapshot, error) {
	var snap txSnapshot
	b, err := os.ReadFile(filepath.Join(txPath(id), "snapshot.json"))
	if err != nil {
		return snap, err
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		return snap, err
	}
	for _, f := range managedFiles() {
		if !slices.Contains(snap.Files, f) {
			if err := os.Remove(filepath.Join(netDir, f)); err != nil && !os.IsNotExist(err) {
				return snap, err
			}
		}
	}
	for _, f := range snap.Files {
		if !netFileRe.MatchString(f) {
			continue
		}
		c, err := os.ReadFile(filepath.Join(txPath(id), "before", f))
		if err != nil {
			return snap, err
		}
		// An HA node never gets a floating address back into a persistent
		// file, not even from a snapshot made before it joined the pair.
		if err := atomicWrite(filepath.Join(netDir, f), haScrub(c), 0o644); err != nil {
			return snap, err
		}
	}
	if snap.ConfExisted {
		if err := atomicWrite(netConf, []byte(snap.ConfContent), 0o644); err != nil {
			return snap, err
		}
	} else if err := os.Remove(netConf); err != nil && !os.IsNotExist(err) {
		return snap, err
	}
	if snap.FwTouched {
		if snap.FwExisted {
			if err := atomicWrite(fwPath, []byte(snap.FwContent), 0o640); err != nil {
				return snap, err
			}
		} else if err := os.Remove(fwPath); err != nil && !os.IsNotExist(err) {
			return snap, err
		}
	}
	syscall.Sync()
	return snap, nil
}

func pruneTx() {
	ents, _ := os.ReadDir(filepath.Join(netStateDir, "tx"))
	for i := 0; i < len(ents)-keepTx; i++ {
		if txIDRe.MatchString(ents[i].Name()) && ents[i].Name() != pendingID() {
			_ = os.RemoveAll(txPath(ents[i].Name()))
		}
	}
}

// NetRollbackCommand is `easyims-agent net-rollback <id>`, run by the timer.
func NetRollbackCommand(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if pendingID() != id {
		return nil // already kept or reverted
	}
	return rollback(ctx, id, "not confirmed before the deadline")
}

// NetGuardCommand is `easyims-agent net-guard`, run at boot before networkd:
// a change still pending after a reboot is reverted (files only; networkd
// starts afterwards with the restored files).
func NetGuardCommand() error {
	unlock, err := netLock()
	if err != nil {
		return err
	}
	defer unlock()
	id := pendingID()
	if id == "" {
		return nil
	}
	snap, err := restoreFiles(id)
	if err != nil {
		return err
	}
	if snap.FRRTouched {
		// Files only: frr.service starts after this guard.
		if err := restoreFRRFiles(id, snap.FRR); err != nil {
			return err
		}
		// If FRR was off before the change, keep it off (its start job,
		// ordered after this guard, is replaced; --no-block so the guard
		// never waits on it).
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if !snap.FRR.Enabled {
			_, _ = run(ctx, "systemctl", "disable", "--no-block", "--now", frrUnit)
		}
		if !snap.FRR.ExporterEnabled {
			_, _ = run(ctx, "systemctl", "disable", "--no-block", "--now", frrExpUnit)
		}
		cancel()
		_ = os.RemoveAll(frrBeforeDir(id))
	}
	_ = os.Remove(pendingPath())
	if t, err := readTx(id); err == nil {
		t.Status, t.Reason, t.Finished, t.Links = "rolled_back", "the host restarted before the change was confirmed", time.Now(), nil
		_ = writeTx(t)
	}
	return nil
}
