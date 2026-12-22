package hapair

import (
	"context"
	"errors"
	"fmt"
	"github.com/Easy5GCore/EasyCore-HA/ospfview"
	"net/netip"
	"os"
	"slices"
	"strings"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/hanet"
	"github.com/paulmataruso/easyims/internal/network"
)

// Host settings every HA node carries (adopt and join write them).
const (
	// SoftdogLoadFile asks systemd-modules-load for the softdog at boot.
	// On Ubuntu it loads nothing: the kernel package blacklists softdog and
	// systemd-modules-load honours the blacklist ("deny-listed"). The
	// controller's unit loads it with an explicit modprobe on every start
	// (ExecStartPre), which is what works there; the file serves systems
	// without the blacklist.
	SoftdogLoadFile = "/etc/modules-load.d/easyims-ha-softdog.conf"
	// SoftdogOptionsFile sets its timeout: 45 s after the controller's
	// last feed the host reboots; nowayout=0 lets a clean stop disarm it.
	SoftdogOptionsFile = "/etc/modprobe.d/easyims-ha-softdog.conf"
	// NoAutoUpgradeFile keeps unattended-upgrades away from what the pair
	// upgrades itself, one node at a time in maintenance mode.
	NoAutoUpgradeFile = "/etc/apt/apt.conf.d/51easyims-ha-no-auto-upgrade"
)

const softdogLoad = "# EasyIMS HA: the controller's softdog (a hung node reboots 45 s after\n" +
	"# the controller's last feed). Where the kernel package blacklists softdog\n" +
	"# (Ubuntu) this file loads nothing: easyims-ha.service loads it.\n" +
	"softdog\n"

const softdogOptions = "# EasyIMS HA: reboot 45 s after the last feed; a clean controller stop\n" +
	"# disarms it (magic close, nowayout=0).\n" +
	"options softdog soft_margin=45 nowayout=0\n"

// noAutoUpgrade: unattended-upgrades matches these as regular expressions
// against package names.
const noAutoUpgrade = "// EasyIMS HA: never upgraded unattended. A pair upgrades these itself,\n" +
	"// one node at a time with the pair in maintenance mode.\n" +
	"Unattended-Upgrade::Package-Blacklist {\n" +
	"    \"^frr\";\n" +
	"    \"^redis\";\n" +
	"    \"^kamailio\";\n" +
	"    \"^asterisk\";\n" +
	"    \"^rtpengine\";\n" +
	"    \"^mariadb\";\n" +
	"    \"^galera\";\n" +
	"    \"^easyims\";\n" +
	"};\n"

// hostSettings writes the softdog and unattended-upgrades files and loads
// the softdog (it arms only once the controller opens it).
func (r *run) hostSettings(ctx context.Context) error {
	for _, f := range []file{
		{path: SoftdogLoadFile, data: []byte(softdogLoad), mode: 0o644},
		{path: SoftdogOptionsFile, data: []byte(softdogOptions), mode: 0o644},
		{path: NoAutoUpgradeFile, data: []byte(noAutoUpgrade), mode: 0o644},
	} {
		if _, err := r.write(f); err != nil {
			return err
		}
	}
	// The agent cannot load kernel modules (its unit has
	// ProtectKernelModules=yes: modprobe finds no modules): a pairing from
	// the web UI stopped here. The controller's unit loads the softdog with
	// full privileges at every start (ExecStartPre=-+modprobe), so a node
	// paired from the web UI is armed as soon as its controller runs; the
	// command line, as root, loads it now.
	if r.exists(SoftdogModuleDir) {
		r.note("the softdog is loaded")
		return nil
	}
	if _, err := r.cmd(ctx, "modprobe", "softdog"); err != nil {
		r.note("the softdog is not loaded yet (%v): the HA controller's unit loads it when it starts", err)
	}
	return nil
}

// SoftdogModuleDir exists while the softdog module is loaded.
const SoftdogModuleDir = "/sys/module/softdog"

// floatingDropins reads the floating addresses of the /run drop-ins (an
// active node's, as the controller or adopt wrote them).
func (r *run) floatingDropins() ([]string, error) {
	ents, err := os.ReadDir(r.path(hanode.NetworkDropinDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		name := strings.TrimSuffix(e.Name(), ".d")
		if !e.IsDir() || name == e.Name() || !strings.HasPrefix(name, network.FilePrefix) {
			continue
		}
		b, err := r.read(hanet.DropinPath(hanode.NetworkDropinDir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, m := range addressLine.FindAllStringSubmatch(string(b), -1) {
			if p, err := netip.ParsePrefix(m[1]); err == nil && p.Addr().Is4() && p.Bits() == 32 {
				out = append(out, p.String())
			}
		}
	}
	return out, nil
}

// floatingSet is every floating /32 this node knows: the persistent dummy
// files' (a single node before adopt) and the /run drop-ins' (after).
func (r *run) floatingSet(n hanode.Node) ([]netip.Addr, error) {
	files, err := r.floatingFiles(n)
	if err != nil {
		return nil, err
	}
	drop, err := r.floatingDropins()
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	add := func(p string) {
		if pp, err := netip.ParsePrefix(p); err == nil && !slices.Contains(out, pp.Addr()) {
			out = append(out, pp.Addr())
		}
	}
	for _, ps := range files {
		for _, p := range ps {
			add(p)
		}
	}
	for _, p := range drop {
		add(p)
	}
	slices.SortFunc(out, netip.Addr.Compare)
	return out, nil
}

// errNoLSDB: the OSPF database could not be read.
var errNoLSDB = errors.New("cannot read the OSPF database (the pair decides from it: FRR must run)")

// routingCheck reads this node's OSPF database and walks it from this node
// (the controller's reading, plan 3.2). It fails on a floating /32 that a
// router outside the pair announces: such a router would hold the pair's
// addresses whatever the pair does. attached reports whether the walk
// reaches n's upstream router.
func (r *run) routingCheck(ctx context.Context, n hanode.Node, floating []netip.Addr) (attached bool, err error) {
	rj, err := r.query(ctx, "vtysh", "-c", "show ip ospf database router json")
	if err != nil {
		return false, fmt.Errorf("%w: %v", errNoLSDB, err)
	}
	nj, err := r.query(ctx, "vtysh", "-c", "show ip ospf database network json")
	if err != nil {
		return false, fmt.Errorf("%w: %v", errNoLSDB, err)
	}
	db, err := ospfview.ParseLSDB(rj, nj)
	if err != nil {
		return false, fmt.Errorf("%w: %v", errNoLSDB, err)
	}
	set := make(map[netip.Addr]bool, len(floating))
	for _, a := range floating {
		set[a] = true
	}
	a := ha.Assess(db, n.Transit, n.Peer.Transit, n.UpstreamRID, set)
	if len(a.Foreign) > 0 {
		var b strings.Builder
		for i, h := range a.Foreign {
			if i > 0 {
				b.WriteString("; ")
			}
			fmt.Fprintf(&b, "router %s announces %s", h.Router, joinAddrs(h.Addrs))
		}
		return false, fmt.Errorf("a router outside the pair announces the pair's floating addresses (%s): remove them there first (the pair never takes over addresses another router holds)", b.String())
	}
	return a.Attached, nil
}

// SetUpstream changes the pair's upstream router (node.yaml upstream_rid)
// on this node and restarts its controller. Run it on both nodes: until
// both carry the same value their identities differ and neither takes
// over from the other. It refuses a router the walk from this node does
// not reach (an active node not attached to it would count as isolated).
func (e *Env) SetUpstream(ctx context.Context, upstream netip.Addr) error {
	return e.runSteps(ctx, "EasyIMS HA: the pair's upstream router", []step{
		{name: "Check the router", do: func(ctx context.Context, r *run) error {
			n, err := hanode.Load(r.path(hanode.Path))
			if err != nil {
				return fmt.Errorf("node identity: %w", err)
			}
			if n.UpstreamRID == upstream {
				r.note("unchanged: the upstream router is %s", upstream)
				if len(n.MACs) > 0 {
					return nil
				}
				// A node file from before MACs were recorded: record them.
				if err := r.recordMACs(&n); err != nil || len(n.MACs) == 0 {
					return err
				}
				b, err := marshalNode(n)
				if err != nil {
					return err
				}
				_, err = r.write(file{path: hanode.Path, data: b, mode: 0o644})
				return err
			}
			n.UpstreamRID = upstream
			if err := n.Validate(); err != nil {
				return err
			}
			if !upstream.IsValid() {
				return errors.New("an upstream router ID is required")
			}
			fl, err := r.floatingSet(n)
			if err != nil {
				return err
			}
			attached, err := r.routingCheck(ctx, n, fl)
			if err != nil {
				return err
			}
			if !attached {
				return fmt.Errorf("the walk from this node's router-LSA does not reach router %s: not this pair's upstream router (or its adjacency is down)", upstream)
			}
			if err := r.recordMACs(&n); err != nil {
				return err
			}
			b, err := marshalNode(n)
			if err != nil {
				return err
			}
			if _, err := r.write(file{path: hanode.Path, data: b, mode: 0o644}); err != nil {
				return err
			}
			_, err = r.cmd(ctx, "systemctl", "try-restart", ControllerUnit)
			if err == nil {
				r.note("set the upstream router %s; run the same command on the other node", upstream)
			}
			return err
		}},
	})
}
