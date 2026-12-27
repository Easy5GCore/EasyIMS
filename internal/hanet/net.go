// Package hanet is the network and services part of an EasyIMS HA pair:
// it reads the node's routing view and makes its host match a role
// (EasyCore-HA's ha package decides which). The active node holds the floating service
// addresses and runs the core; the standby holds neither, and its egress
// guard drops anything sent from a floating source. Everything that makes a
// node active lives under /run, so a node that boots is never active. Every
// side effect passes the controller's gate (ha.Permit): an abandoned action
// changes nothing more.
package hanet

import (
	"context"
	"errors"
	"fmt"
	"github.com/Easy5GCore/EasyCore-HA/ospfview"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/network"
)

// Source renders what a role needs from the replicated network
// configuration (network.Service).
type Source interface {
	RoleFiles(ctx context.Context, h network.HA) (network.RoleFiles, error)
}

// FRR applies a complete frr.conf through the product's own FRR path
// (frr-reload.py's delta, never `systemctl reload frr`). daemons is the
// /etc/frr/daemons a deployment would write for it: it is written, and FRR
// restarted, only when a daemon the configuration needs is off (a freshly
// joined node b); it never turns a daemon off. changed is false when FRR
// already ran conf (nothing was written or reloaded).
type FRR interface {
	ApplyFRR(ctx context.Context, conf, daemons string) (changed bool, err error)
}

// Paths are the files the node's activation touches (tests change them).
type Paths struct {
	// Marker exists only while the node is active.
	Marker string
	// DropinDir holds <file>.network.d/ha.conf with the floating addresses.
	DropinDir string
	// Applied records the role the network matches.
	Applied string
	// TargetWants lists the HA-managed units.
	TargetWants string
	// GuardFile is the nftables script of the egress guard.
	GuardFile string
	// NetworkDir holds the persistent networkd files (the activation
	// creates a floating interface's files this node lacks); empty: none
	// are created.
	NetworkDir string
}

// DefaultPaths are the production paths.
func DefaultPaths() Paths {
	return Paths{Marker: hanode.ActiveMarker, DropinDir: hanode.NetworkDropinDir, Applied: hanode.AppliedFile,
		TargetWants: hanode.ActiveTargetWants, GuardFile: hanode.RunDir + "/guard.nft", NetworkDir: network.NetworkDir}
}

// Net implements ha.Network for one node.
type Net struct {
	node  hanode.Node
	src   Source
	frr   FRR
	run   Runner
	paths Paths
	log   *slog.Logger
	now   func() time.Time
	// addrs lists the addresses of a link (the verification of the
	// drop-ins).
	addrs func(iface string) ([]netip.Addr, error)
	// settle is how long a link may take to take or lose an address.
	settle time.Duration
	// allAddrs lists every interface's addresses (the floating ones found
	// on a node, the kill's deletions).
	allAddrs func() (map[string][]netip.Prefix, error)

	mu    sync.Mutex
	since map[string]time.Time // unit -> first seen not active
	float floatCache
}

// Option configures a Net.
type Option func(*Net)

// WithRunner runs host commands through r.
func WithRunner(r Runner) Option { return func(n *Net) { n.run = r } }

// WithPaths changes the activation paths.
func WithPaths(p Paths) Option { return func(n *Net) { n.paths = p } }

// WithLogger logs the steps to l.
func WithLogger(l *slog.Logger) Option { return func(n *Net) { n.log = l } }

// WithClock replaces the clock.
func WithClock(now func() time.Time) Option { return func(n *Net) { n.now = now } }

// WithAddrs replaces the reading of a link's addresses.
func WithAddrs(f func(iface string) ([]netip.Addr, error)) Option {
	return func(n *Net) { n.addrs = f }
}

// WithSettle sets how long a link may take to take or lose an address.
func WithSettle(d time.Duration) Option { return func(n *Net) { n.settle = d } }

// WithAllAddrs replaces the listing of every interface's addresses.
func WithAllAddrs(f func() (map[string][]netip.Prefix, error)) Option {
	return func(n *Net) { n.allAddrs = f }
}

// New returns the network part of the node.
func New(node hanode.Node, src Source, frr FRR, opts ...Option) *Net {
	n := &Net{node: node, src: src, frr: frr, run: execRunner{}, paths: DefaultPaths(), log: slog.Default(), now: time.Now,
		addrs: linkAddrs, allAddrs: hostAddrs, settle: 15 * time.Second, since: map[string]time.Time{}}
	for _, o := range opts {
		o(n)
	}
	return n
}

var _ ha.Network = (*Net)(nil)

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

// hostAddrs lists every interface's addresses.
func hostAddrs() (map[string][]netip.Prefix, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := map[string][]netip.Prefix{}
	for _, ifc := range ifs {
		as, err := ifc.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range as {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				out[ifc.Name] = append(out[ifc.Name], p)
			}
		}
	}
	return out, nil
}

const dropinName = "ha.conf"

// DropinPath is where the floating addresses of the persistent .network file
// named file live while the node is active (dir: Paths.DropinDir).
func DropinPath(dir, file string) string { return filepath.Join(dir, file+".d", dropinName) }

// DropinContent is the drop-in of a link's floating addresses, exactly as
// activation writes it (so a drop-in written by the pairing is not
// rewritten by the controller).
func DropinContent(addrs []string) string { return dropin(addrs) }

// step runs one side effect through the gate: refused (and nothing done)
// once the controller abandoned the action it belongs to.
func step(ctx context.Context, what string, f func() error) error {
	if err := ha.Permit(ctx); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return f()
}

// Activate makes the host active with the given floating cost (60000 -
// term): frr.conf with the cost, the floating addresses, the marker, the
// target. The controller turned the guard off just before. It can be
// called again and again (the active node's reconcile, which also restores
// a wrong cost).
func (n *Net) Activate(ctx context.Context, cost int) error {
	if cost < 1 || cost > ha.FloatingCost(0) {
		return fmt.Errorf("floating cost %d is not an active node's (1-%d)", cost, ha.FloatingCost(0))
	}
	h := network.HA{Node: n.node, Active: true, Cost: cost}
	rf, err := n.src.RoleFiles(ctx, h)
	if err != nil {
		return fmt.Errorf("render the active role: %w", err)
	}
	if rf.FRRConf != "" {
		if err := n.node.CheckFRR(rf.FRRConf); err != nil {
			return err
		}
	}
	// A promotion (the marker is not there yet): a standby rendering that
	// runs now would go on changing units, ogstun and the host network
	// under the activation. Stopped before anything changes, and again once
	// the marker exists (no new one starts after that).
	_, statErr := os.Stat(n.paths.Marker)
	promoting := statErr != nil
	if promoting {
		n.log.Info("ha network: activating", "cost", cost)
		if err := step(ctx, "stop the standby rendering", func() error { n.stopRender(ctx); return nil }); err != nil {
			return err
		}
	}
	n.setFloating(rf)
	if err := step(ctx, "record the role", func() error {
		return hanode.WriteApplied(n.paths.Applied, hanode.Applied{Active: true, Cost: cost})
	}); err != nil {
		return err
	}
	if err := n.applyFRR(ctx, rf, "active role, cost "+fmt.Sprint(cost)); err != nil {
		return err
	}
	if err := n.ensureLinks(ctx, rf.Links); err != nil {
		return err
	}
	if err := n.writeDropins(ctx, rf.Floating); err != nil {
		return err
	}
	if err := step(ctx, "create the active marker", func() error {
		if err := os.MkdirAll(filepath.Dir(n.paths.Marker), 0o755); err != nil {
			return err
		}
		return os.WriteFile(n.paths.Marker, []byte(n.now().UTC().Format(time.RFC3339)+"\n"), 0o644)
	}); err != nil {
		return err
	}
	if promoting {
		n.log.Info("ha network: created the active marker", "path", n.paths.Marker)
		n.stopRender(ctx)
	}
	if err := step(ctx, "start the active target", func() error {
		_, err := n.run.Run(ctx, "systemctl", "start", hanode.ActiveTarget)
		return err
	}); err != nil {
		return err
	}
	if promoting {
		n.log.Info("ha network: started the active target")
	}
	return nil
}

// stopRender stops a running standby rendering (systemctl stop waits until
// it is gone; the unit's stop timeout bounds the wait). A failure is logged,
// not fatal: the rendering itself also stops at its next role check.
func (n *Net) stopRender(ctx context.Context) {
	if out, err := n.run.Run(ctx, "systemctl", "stop", hanode.RenderUnit); err != nil {
		n.log.Warn("ha network: stopping the standby rendering", "err", err, "output", strings.TrimSpace(out))
	}
}

// Standby makes a node that holds nothing match its role (standby or
// fault): guard on first, then the target and the units stopped, no
// marker, no floating drop-ins or addresses, frr.conf for the standby (cost
// 65535). Every step runs; the error reports what failed, so a caller never
// takes a half release for a clean one. Idempotent.
func (n *Net) Standby(ctx context.Context, role ha.Role) error {
	if role != ha.RoleStandby && role != ha.RoleFault {
		return fmt.Errorf("role %q holds the service: not a standby role", role)
	}
	var errs []error
	if err := n.Guard(ctx, true); err != nil {
		if errors.Is(err, ha.ErrAbandoned) {
			return err
		}
		errs = append(errs, err)
	}
	units := n.units()
	if err := n.stopUnits(ctx, units); err != nil {
		if errors.Is(err, ha.ErrAbandoned) {
			return err
		}
		errs = append(errs, err)
	}
	return errors.Join(append(errs, n.giveBack(ctx, nil))...)
}

// Release gives the service up in release mode: the P-CSCF first (no new
// SIP transaction starts on this node), then the other services, then the
// guard on, the addresses off and frr.conf for the
// standby. The controller makes the databases read-only after it.
func (n *Net) Release(ctx context.Context) error { return n.ReleaseStaged(ctx, nil) }

// ReleaseStaged is Release that calls held(ctx) once (when it is not nil),
// after the services are stopped, the guard is on and the floating addresses
// are off, and before the slow rest, the standby frr.conf and its reload.
// The controller tells the peer at that point, so it can take the addresses
// at once. Everything after held only makes this node hold less. A held
// error aborts the release (frr.conf for the standby is then left to the
// reconcile that follows). When a step before it failed (the addresses may still be
// on), held is not called and the release fails: the peer must not be told
// too early.
func (n *Net) ReleaseStaged(ctx context.Context, held func(context.Context) error) error {
	n.log.Info("ha network: releasing")
	units := n.units()
	var first, last []string
	for _, u := range units {
		if isFirstUnit(u) {
			first = append(first, u)
		} else {
			last = append(last, u)
		}
	}
	var errs []error
	for _, group := range [][]string{first, last} {
		if len(group) == 0 {
			continue
		}
		if err := step(ctx, "stop "+strings.Join(group, " "), func() error {
			_, err := n.run.Run(ctx, "systemctl", append([]string{"stop"}, group...)...)
			return err
		}); err != nil {
			if errors.Is(err, ha.ErrAbandoned) {
				return err
			}
			errs = append(errs, err)
		}
	}
	if err := n.Guard(ctx, true); err != nil {
		if errors.Is(err, ha.ErrAbandoned) {
			return err
		}
		errs = append(errs, err)
	}
	if err := n.stopUnits(ctx, units); err != nil {
		if errors.Is(err, ha.ErrAbandoned) {
			return err
		}
		errs = append(errs, err)
	}
	return errors.Join(append(errs, n.giveBack(ctx, held))...)
}

// isFirstUnit: the P-CSCF, the phones' entry point, stops first in a
// release.
func isFirstUnit(u string) bool { return u == "kamailio-pcscf.service" }

// stopUnits stops the active target and anything of it still running
// (started by hand while the target was down).
func (n *Net) stopUnits(ctx context.Context, units []string) error {
	var errs []error
	if err := step(ctx, "stop the active target", func() error {
		_, err := n.run.Run(ctx, "systemctl", "stop", hanode.ActiveTarget)
		return err
	}); err != nil {
		if errors.Is(err, ha.ErrAbandoned) {
			return err
		}
		errs = append(errs, err)
	}
	if len(units) > 0 {
		if err := step(ctx, "stop the HA-managed units", func() error {
			_, err := n.run.Run(ctx, "systemctl", append([]string{"stop"}, units...)...)
			return err
		}); err != nil {
			if errors.Is(err, ha.ErrAbandoned) {
				return err
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// giveBack is the end of every demotion: no marker, the standby role
// recorded, no floating drop-ins (networkd takes the addresses off),
// frr.conf for the standby.
func (n *Net) giveBack(ctx context.Context, held func(context.Context) error) error {
	var errs []error
	do := func(what string, f func() error) bool {
		err := step(ctx, what, f)
		switch {
		case errors.Is(err, ha.ErrAbandoned):
			errs = append(errs, err)
			return false
		case err != nil:
			n.log.Error("ha network: "+what+" failed", "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
		}
		return true
	}
	if !do("remove the active marker", func() error { return removeIfExists(n.paths.Marker) }) {
		return errors.Join(errs...)
	}
	rf, rerr := n.src.RoleFiles(ctx, network.HA{Node: n.node})
	if rerr == nil {
		n.setFloating(rf)
	}
	if !do("record the standby role", func() error {
		return hanode.WriteApplied(n.paths.Applied, hanode.Applied{Active: false, Cost: ha.CostStandby})
	}) {
		return errors.Join(errs...)
	}
	if !do("remove the floating addresses", func() error { return n.writeDropins(ctx, nil) }) {
		return errors.Join(errs...)
	}
	if held != nil && len(errs) == 0 {
		if herr := step(ctx, "tell the peer the service is released", func() error { return held(ctx) }); herr != nil {
			return errors.Join(append(errs, fmt.Errorf("released: %w", herr))...)
		}
	}
	if rerr != nil {
		errs = append(errs, fmt.Errorf("render the standby role: %w", rerr))
	} else {
		do("apply frr.conf for the standby role", func() error { return n.applyFRR(ctx, rf, "standby role") })
	}
	return errors.Join(errs...)
}

// Kill gives the service up in kill mode: guard on, marker removed, the
// target's processes killed (stop jobs queued so nothing restarts, then
// SIGKILL to the units' cgroups), the floating drop-ins removed and the
// addresses deleted by netlink. It returns once no unit of the target is
// left running and this node's own router-LSA carries no floating stub;
// the rest (networkd, frr.conf, the databases) is the next reconcile's.
func (n *Net) Kill(ctx context.Context) error {
	n.log.Warn("ha network: killing")
	var errs []error
	keep := func(err error) bool {
		if err == nil {
			return true
		}
		errs = append(errs, err)
		return !errors.Is(err, ha.ErrAbandoned)
	}
	if !keep(n.Guard(ctx, true)) {
		return errors.Join(errs...)
	}
	if !keep(step(ctx, "remove the active marker", func() error { return removeIfExists(n.paths.Marker) })) {
		return errors.Join(errs...)
	}
	units := n.units()
	if len(units) > 0 {
		if !keep(step(ctx, "queue the stop of the target", func() error {
			_, err := n.run.Run(ctx, "systemctl", append([]string{"stop", "--no-block", hanode.ActiveTarget}, units...)...)
			return err
		})) {
			return errors.Join(errs...)
		}
		if !keep(step(ctx, "kill the target's processes", func() error {
			_, err := n.run.Run(ctx, "systemctl", append([]string{"kill", "--signal=KILL"}, units...)...)
			return err
		})) {
			return errors.Join(errs...)
		}
	}
	if !keep(step(ctx, "remove the floating drop-ins", n.removeDropins)) {
		return errors.Join(errs...)
	}
	if !keep(n.deleteFloating(ctx)) {
		return errors.Join(errs...)
	}
	if !keep(step(ctx, "record the standby role", func() error {
		return hanode.WriteApplied(n.paths.Applied, hanode.Applied{Active: false, Cost: ha.CostStandby})
	})) {
		return errors.Join(errs...)
	}
	// Wait: no unit left running, no floating stub in the own LSA.
	for {
		left, stubs := n.running(ctx, units), n.ownStubs(ctx)
		if len(left) == 0 && !stubs {
			break
		}
		select {
		case <-ctx.Done():
			return errors.Join(append(errs, fmt.Errorf("kill not complete (still running: %v; own floating stubs: %t): %w", left, stubs, ctx.Err()))...)
		case <-time.After(200 * time.Millisecond):
		}
	}
	if !keep(step(ctx, "networkd reload", func() error { _, err := n.run.Run(ctx, "networkctl", "reload"); return err })) {
		return errors.Join(errs...)
	}
	return errors.Join(errs...)
}

// removeDropins deletes the floating-address drop-ins (files only: the
// addresses are deleted by netlink).
func (n *Net) removeDropins() error {
	paths, _ := filepath.Glob(filepath.Join(n.paths.DropinDir, network.FilePrefix+"*.network.d", dropinName))
	var errs []error
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		_ = os.Remove(filepath.Dir(p))
	}
	return errors.Join(errs...)
}

// deleteFloating deletes every floating address found on any interface.
func (n *Net) deleteFloating(ctx context.Context) error {
	all, err := n.allAddrs()
	if err != nil {
		return fmt.Errorf("list the addresses: %w", err)
	}
	var errs []error
	for _, iface := range sortedKeys(all) {
		for _, p := range all[iface] {
			if !n.isFloating(p.Addr()) {
				continue
			}
			err := step(ctx, "delete "+p.String()+" from "+iface, func() error {
				_, err := n.run.Run(ctx, "ip", "-4", "addr", "del", p.String(), "dev", iface)
				return err
			})
			if errors.Is(err, ha.ErrAbandoned) {
				return err
			}
			if err != nil {
				errs = append(errs, err)
			} else {
				n.log.Warn("ha network: deleted a floating address", "address", p.String(), "interface", iface)
			}
		}
	}
	return errors.Join(errs...)
}

// running lists the units still running (or stopping).
func (n *Net) running(ctx context.Context, units []string) []string {
	if len(units) == 0 {
		return nil
	}
	out, _ := n.run.Run(ctx, "systemctl", append([]string{"is-active"}, units...)...)
	states := strings.Fields(out)
	var left []string
	for i, u := range units {
		if i >= len(states) {
			left = append(left, u)
			continue
		}
		switch states[i] {
		case "inactive", "failed", "unknown":
		default:
			left = append(left, u)
		}
	}
	return left
}

// ownStubs: this node's own router-LSA still carries a floating stub. A
// failed reading (ospfd down: its adjacency drops, nothing it announced is
// routed) counts as no; the addresses are gone by then anyway.
func (n *Net) ownStubs(ctx context.Context) bool {
	rj, err := n.run.Run(ctx, vtysh, "-c", "show ip ospf database router self-originate json")
	if err != nil {
		n.log.Warn("ha network: reading the own router-LSA during a kill", "err", err)
		return false
	}
	rs, err := ospfview.ParseRouterLSAs(rj)
	if err != nil {
		n.log.Warn("ha network: reading the own router-LSA during a kill", "err", err)
		return false
	}
	for _, r := range rs {
		if r.Router != n.node.Transit {
			continue
		}
		for _, l := range r.Links {
			if l.Type == ha.LinkStub && l.Bits == 32 && n.isFloating(l.ID) {
				return true
			}
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (n *Net) applyFRR(ctx context.Context, rf network.RoleFiles, what string) error {
	if rf.FRRConf == "" {
		n.log.Info("ha network: no dynamic routing configured; frr.conf left alone")
		return nil
	}
	if err := n.node.CheckFRR(rf.FRRConf); err != nil {
		return err
	}
	var changed bool
	if err := step(ctx, "apply frr.conf", func() (err error) {
		changed, err = n.frr.ApplyFRR(ctx, rf.FRRConf, rf.Daemons)
		return err
	}); err != nil {
		return fmt.Errorf("apply frr.conf (%s): %w", what, err)
	}
	if changed {
		// Only a real change: the reconcile applies the role every 5 s.
		n.log.Info("ha network: applied frr.conf", "role", what)
	}
	return nil
}

// writeDropins makes the drop-ins under DropinDir exactly floating (file name
// -> addresses) and has networkd take the change: a reload, then a
// reconfigure of the links whose drop-in changed.
func (n *Net) writeDropins(ctx context.Context, floating map[string][]string) error {
	changed := map[string][]string{} // link -> addresses wanted (empty: none)
	// Stale first: a drop-in of ours for a file no longer floating.
	if err := ha.Permit(ctx); err != nil {
		return err
	}
	stale, _ := filepath.Glob(filepath.Join(n.paths.DropinDir, network.FilePrefix+"*.network.d", dropinName))
	for _, p := range stale {
		name := strings.TrimSuffix(filepath.Base(filepath.Dir(p)), ".d")
		if _, keep := floating[name]; keep {
			continue
		}
		if err := os.Remove(p); err != nil {
			return err
		}
		_ = os.Remove(filepath.Dir(p))
		changed[linkOf(name)] = nil
		n.log.Info("ha network: removed a floating-address drop-in", "file", name)
	}
	for name, addrs := range floating {
		dir := filepath.Join(n.paths.DropinDir, name+".d")
		want := dropin(addrs)
		p := filepath.Join(dir, dropinName)
		if old, err := os.ReadFile(p); err == nil && string(old) == want {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(want), 0o644); err != nil {
			return err
		}
		changed[linkOf(name)] = addrs
		n.log.Info("ha network: wrote a floating-address drop-in", "file", name, "addresses", addrs)
	}
	if len(changed) == 0 {
		return nil
	}
	links := make([]string, 0, len(changed))
	for l := range changed {
		links = append(links, l)
	}
	slices.Sort(links)
	if err := ha.Permit(ctx); err != nil {
		return err
	}
	if _, err := n.run.Run(ctx, "networkctl", "reload"); err != nil {
		return err
	}
	if _, err := n.run.Run(ctx, "networkctl", append([]string{"reconfigure"}, links...)...); err != nil {
		return err
	}
	// The addresses are really there (or gone) before anything goes on.
	deadline := n.now().Add(n.settle)
	for {
		bad := n.addrMismatch(links, changed)
		if bad == "" {
			return nil
		}
		if n.now().After(deadline) {
			return fmt.Errorf("networkd did not settle: %s", bad)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// ensureLinks creates the persistent networkd files of the floating
// addresses' interfaces that this node lacks (RoleFiles.Links), reloads
// networkd and waits until the interfaces exist: the drop-ins are written
// for them next. A file that exists is never touched (deployments and the
// standby rendering own them).
func (n *Net) ensureLinks(ctx context.Context, files map[string]string) error {
	if n.paths.NetworkDir == "" || len(files) == 0 {
		return nil
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	var created []string
	for _, name := range names {
		if strings.ContainsAny(name, "/\\") || !strings.HasPrefix(name, network.FilePrefix) {
			return fmt.Errorf("floating interface file %q: not a networkd file of EasyIMS", name)
		}
		p := filepath.Join(n.paths.NetworkDir, name)
		switch _, err := os.Stat(p); {
		case err == nil:
			continue
		case !errors.Is(err, os.ErrNotExist):
			return err
		}
		if err := step(ctx, "create "+name, func() error {
			if err := os.MkdirAll(n.paths.NetworkDir, 0o755); err != nil {
				return err
			}
			return os.WriteFile(p, []byte(files[name]), 0o644)
		}); err != nil {
			return err
		}
		created = append(created, name)
		n.log.Warn("ha network: created a floating interface this node lacked (the standby rendering had not run since it was added)", "file", name)
	}
	if len(created) == 0 {
		return nil
	}
	if err := ha.Permit(ctx); err != nil {
		return err
	}
	if _, err := n.run.Run(ctx, "networkctl", "reload"); err != nil {
		return err
	}
	var links []string
	for _, name := range created {
		if l, ok := strings.CutSuffix(name, ".netdev"); ok {
			links = append(links, strings.TrimPrefix(l, network.FilePrefix))
		}
	}
	deadline := n.now().Add(n.settle)
	for _, l := range links {
		for {
			if _, err := n.addrs(l); err == nil {
				break
			}
			if n.now().After(deadline) {
				return fmt.Errorf("networkd did not create %s", l)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	return nil
}

func (n *Net) addrMismatch(links []string, want map[string][]string) string {
	for _, l := range links {
		have, err := n.addrs(l)
		if err != nil {
			return fmt.Sprintf("%s: %v", l, err)
		}
		for _, a := range want[l] {
			p, _ := netip.ParsePrefix(a)
			if !slices.Contains(have, p.Addr()) {
				return fmt.Sprintf("%s lacks %s", l, a)
			}
		}
		if len(want[l]) == 0 {
			// Removed: no floating address may remain.
			for _, a := range have {
				if n.isFloating(a) {
					return fmt.Sprintf("%s still has %s", l, a)
				}
			}
		}
	}
	return ""
}

// dropin is the networkd drop-in of a link's floating addresses.
func dropin(addrs []string) string {
	var b strings.Builder
	b.WriteString("# Managed by EasyIMS HA: the floating addresses of the active node. Lives under /run: gone after a reboot.\n[Network]\n")
	sorted := slices.Clone(addrs)
	slices.Sort(sorted)
	for _, a := range sorted {
		b.WriteString("Address=" + a + "\n")
	}
	return b.String()
}

// linkOf is the interface of a persistent file name.
func linkOf(file string) string {
	return strings.TrimSuffix(strings.TrimPrefix(file, network.FilePrefix), ".network")
}

func removeIfExists(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// units are the HA-managed units: the ones linked into the target.
func (n *Net) units() []string {
	ents, err := os.ReadDir(n.paths.TargetWants)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	slices.Sort(out)
	return out
}
