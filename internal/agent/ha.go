package agent

// High availability (EasyCore-HA, internal/hanet): what the agent does
// differently on a node of an HA pair. A host without node.yaml is a single
// node and none of this applies.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	sd "github.com/coreos/go-systemd/v22/dbus"

	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/hanet"
	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

// haNodePath is where the node identity is read from (tests change it).
var haNodePath = hanode.Path

// haNode is this host's node identity: nil on a single node.
func haNode() (*hanode.Node, error) { return hanode.LoadOrNil(haNodePath) }

// haCheckNet refuses network files and a routing configuration that would
// make an HA node something it is not: another node's router ID, transit or
// loopback address, or a floating address in a persistent file.
func haCheckNet(files []agentapi.NetFile, r *agentapi.NetRouting) error {
	n, err := haNode()
	if err != nil {
		return err
	}
	if n == nil {
		return nil
	}
	for _, f := range files {
		if err := n.CheckNetFile(f.Name, f.Content); err != nil {
			return err
		}
	}
	if r != nil && r.Enabled {
		return n.CheckFRR(r.FRRConf)
	}
	return nil
}

// haScrub is a restored network file as it may be written on this host:
// an HA node never gets a floating address back into a persistent file, even
// from a snapshot made before it joined the pair.
func haScrub(content []byte) []byte {
	n, err := haNode()
	if err != nil || n == nil {
		return content
	}
	return []byte(n.ScrubFloating(string(content)))
}

// FRRApplier applies a complete frr.conf for the HA controller through the
// product's own FRR path: the file is written and frr-reload.py applies the
// delta (FRR is neither restarted nor reloaded through systemd), and FRR
// must then run exactly the file. Unlike a network change it has no
// confirmation window: the controller's own rules decide, and it asks again
// until it succeeds.
type FRRApplier struct{}

var _ hanet.FRR = FRRApplier{}

// ApplyFRR writes conf (with its secrets) and reloads FRR to it. daemons is
// the /etc/frr/daemons a deployment renders for conf: when a daemon conf
// needs is off (a freshly joined node b, which no deployment ever ran on),
// the file is written and FRR restarted; otherwise the daemons file is left
// as it is, so applying a role never restarts FRR on a node that serves.
// changed is false when there was nothing to do: frr.conf already held
// conf and the running FRR matched it (the controller's reconcile applies
// the role every 5 s; it reloaded FRR each time).
func (FRRApplier) ApplyFRR(ctx context.Context, conf, daemons string) (changed bool, err error) {
	err = applyFRR(ctx, conf, daemons, &changed)
	return changed, err
}

// frrUpToDate: frr.conf (cur, as read) already holds conf, FRR runs and none
// of the daemons conf needs is off; only then can a reload be skipped (if
// the running configuration matches the file, too).
func frrUpToDate(cur []byte, readErr error, conf string, active, daemonsMissing bool) bool {
	return readErr == nil && string(cur) == conf && active && !daemonsMissing
}

func applyFRR(ctx context.Context, conf, daemons string, changed *bool) error {
	if !frrInstalled() {
		return errors.New("FRR is not installed")
	}
	if n, err := haNode(); err != nil {
		return err
	} else if n != nil {
		if err := n.CheckFRR(conf); err != nil {
			return err
		}
	}
	if strings.Contains(conf, "«secret:") {
		return errors.New("the FRR configuration still holds a secret placeholder")
	}
	unlock, err := netLock()
	if err != nil {
		return err
	}
	defer unlock()
	if id := pendingID(); id != "" {
		return fmt.Errorf("network change %s is waiting for confirmation; the role is applied once it is kept or reverted", id)
	}
	curDaemons, derr := os.ReadFile(frrDaemons)
	daemonsMissing := daemons != "" && (derr != nil || len(missingDaemons(string(curDaemons), daemons)) > 0)
	_, active := unitState(ctx, frrUnit)
	if cur, err := os.ReadFile(frrConf); frrUpToDate(cur, err, conf, active, daemonsMissing) {
		if own, _, err := residual(ctx, advancedLines(conf)); err == nil && len(own) == 0 {
			return nil
		}
	}
	*changed = true
	chk, err := frrCheck(ctx, conf)
	if err != nil {
		return err
	}
	if !chk.SyntaxOK {
		return fmt.Errorf("FRR rejected the configuration: %s", strings.TrimSpace(chk.Output))
	}
	if err := saveOriginals(); err != nil {
		return err
	}
	if _, err := writeFRRFile(frrConf, conf); err != nil {
		return err
	}
	if err := atomicWrite(frrManagedPath(), []byte(confHash(conf)+"\n"), 0o600); err != nil {
		return err
	}
	restart := false
	if daemonsMissing {
		if _, err := writeFRRFile(frrDaemons, daemons); err != nil {
			return err
		}
		restart = true
	}
	switch {
	case !active:
		_, _ = run(ctx, "systemctl", "reset-failed", frrUnit)
		if _, err := run(ctx, "systemctl", "enable", "--now", frrUnit); err != nil {
			return err
		}
	case restart:
		// A protocol daemon was off: FRR restarts with it (never reload).
		if _, err := run(ctx, "systemctl", "restart", frrUnit); err != nil {
			return err
		}
	default:
		if err := frrReload(ctx); err != nil {
			return err
		}
	}
	advanced := advancedLines(conf)
	deadline := time.Now().Add(20 * time.Second)
	for {
		own, _, err := residual(ctx, advanced)
		if err == nil && len(own) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("FRR did not take the configuration: %w", err)
			}
			return fmt.Errorf("FRR still differs from the rendered configuration after the reload: %s", strings.Join(own, "; "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// advancedLines are the operator's own lines at the end of frr.conf.
func advancedLines(conf string) []string {
	const marker = "! Advanced (entered in EasyIMS)"
	_, after, ok := strings.Cut(conf, marker)
	if !ok {
		return nil
	}
	var out []string
	for _, l := range strings.Split(after, "\n") {
		if l = strings.TrimSpace(l); l != "" && l != "!" {
			out = append(out, l)
		}
	}
	return out
}

// haManagedUnit reports whether a unit runs only on the active node of this
// HA host: it carries the HA drop-in.
func haManagedUnit(unit string) bool {
	n, err := haNode()
	return err == nil && n != nil && hanet.IsManaged("", unit)
}

// haActiveMarker is the controller's active marker (tests change it).
var haActiveMarker = hanode.ActiveMarker

// haActiveNow reports whether this node is the active node of its pair
// right now (the controller's marker exists).
func haActiveNow() bool {
	_, err := os.Stat(haActiveMarker)
	return err == nil
}

// enableHA is "enable" for an HA-managed unit: it is wanted by the active
// target and by nothing else (not multi-user.target), so a booted node starts
// none of it. It reports whether anything changed.
func enableHA(ctx context.Context, c *sd.Conn, unit, fragment string) (bool, error) {
	changed := false
	// Out of multi-user.target (and any other target it was enabled into).
	if _, err := os.Lstat(filepath.Join("/etc/systemd/system/multi-user.target.wants", unit)); err == nil {
		dis, err := c.DisableUnitFilesContext(ctx, []string{unit}, false)
		if err != nil {
			return false, err
		}
		changed = len(dis) > 0
	}
	if fragment == "" {
		return changed, fmt.Errorf("%s has no unit file", unit)
	}
	link := filepath.Join(hanode.ActiveTargetWants, unit)
	if cur, err := os.Readlink(link); err == nil && cur == fragment {
		return changed, nil
	}
	if err := os.MkdirAll(hanode.ActiveTargetWants, 0o755); err != nil {
		return changed, err
	}
	_ = os.Remove(link)
	if err := os.Symlink(fragment, link); err != nil {
		return changed, err
	}
	return true, nil
}

// disableHA is "disable" for an HA-managed unit: the link to the target goes
// as well.
func disableHA(ctx context.Context, c *sd.Conn, unit string) (bool, error) {
	changes, err := c.DisableUnitFilesContext(ctx, []string{unit}, false)
	if err != nil {
		return false, err
	}
	changed := len(changes) > 0
	link := filepath.Join(hanode.ActiveTargetWants, unit)
	if err := os.Remove(link); err == nil {
		changed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return changed, err
	}
	return changed, nil
}

// missingDaemons are the daemons want turns on ("name=yes") that have is
// missing or has off.
func missingDaemons(have, want string) []string {
	on := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, l := range strings.Split(s, "\n") {
			if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && strings.TrimSpace(v) == "yes" {
				m[strings.TrimSpace(k)] = true
			}
		}
		return m
	}
	h := on(have)
	var out []string
	for k := range on(want) {
		if !h[k] {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}
