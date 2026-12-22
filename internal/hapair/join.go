package hapair

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hadb"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/network"
)

// SetupTokenFile is the first-administrator token a node writes at install.
const SetupTokenFile = "/var/lib/easyims/setup-token"

// JoinInput makes this freshly installed node node b of a pair.
type JoinInput struct {
	Bundle Bundle
	// Replace an existing, different node.yaml.
	Replace bool
}

// JoinSteps are the names of Join's steps, in order.
var JoinSteps = []string{
	"Check the bundle and this host",
	"Identity, keys and host settings (softdog, no unattended upgrades of the pair's packages)",
	"Pair link (transit address, WireGuard ha0)",
	"Databases for the pair (MariaDB replica, binary log, GTID)",
	"HA controller as standby",
	"Data from the active node (first seed)",
	"Render this node's files from the replicated data",
	"Summary",
}

// Join makes this node node b. The pair link comes up before the databases
// restart (their units wait for the link address); the controller starts
// as standby, unseeded, and its heartbeats ask the active node for the
// first seed (MariaDB dump stream); once the data is here
// the node's files are rendered from it. Nothing in the active target
// starts: the node is standby and the target needs the active marker.
func (e *Env) Join(ctx context.Context, in JoinInput) error {
	b := in.Bundle
	own, peer := b.B, b.A
	node := Node(own, peer)
	node.UpstreamRID = b.UpstreamRID
	steps := []step{
		{name: JoinSteps[0], do: func(ctx context.Context, r *run) error {
			if err := b.Validate(); err != nil {
				return err
			}
			if err := r.mustBeLocal("management", own.Management); err != nil {
				return err
			}
			pub, err := r.ownWireGuardPublic()
			switch {
			case errors.Is(err, os.ErrNotExist):
				return errors.New("this node has no WireGuard key: run `easyims-agent ha keygen` here and give its public key to node a (ha adopt --peer-wireguard-key), then make the bundle again")
			case err != nil:
				return err
			case pub != own.WireGuardKey:
				return errors.New("this node's WireGuard key is not the one node a knows for node b: make the bundle again with this node's key (ha keygen)")
			}
			if _, err := r.env.LinkAddrs(b.TransitInterface); err != nil {
				return fmt.Errorf("the transit interface %s (node a's) is not on this host: %w", b.TransitInterface, err)
			}
			fl, err := r.floatingFiles(node)
			if err != nil {
				return err
			}
			if len(fl) > 0 && !r.exists(hanode.Path) {
				return errors.New("this node serves an IMS of its own: join a freshly installed node")
			}
			// A router outside the pair announcing a floating address is
			// refused now when this node's OSPF runs already, else after
			// the rendering (step 7).
			switch _, err := r.routingCheck(ctx, node, b.Floating); {
			case errors.Is(err, errNoLSDB):
				r.note("this node's OSPF database is not readable yet; checked after the rendering")
			case err != nil:
				return err
			}
			r.note("node b %s joins node a %s; bundle made %s", own.Management, peer.Management, b.Created.Format(time.RFC3339))
			return nil
		}},
		{name: JoinSteps[1], do: func(ctx context.Context, r *run) error {
			if _, err := r.nodeYAML(node, in.Replace); err != nil {
				return err
			}
			if err := r.hostSettings(ctx); err != nil {
				return err
			}
			if err := r.pairKey(b.PairKey); err != nil {
				return err
			}
			for name, v := range map[string]string{hadb.SecretRepl: b.ReplPassword, hadb.SecretAdmin: b.AdminPassword} {
				if _, err := r.write(secretFile(hadb.SecretPath(name), []byte(v+"\n"))); err != nil {
					return err
				}
			}
			if err := r.kek(ctx, b.KEK); err != nil {
				return err
			}
			return nil
		}},
		{name: JoinSteps[2], do: func(ctx context.Context, r *run) error {
			local, err := r.isLocal(own.Transit)
			if err != nil {
				return err
			}
			if !local {
				// Until the first rendering, node b's transit address
				// comes from this file (the rendering replaces it: same
				// name, the model's settings).
				if _, err := r.write(file{path: filepath.Join(NetworkDir, network.FilePrefix+b.TransitInterface+".network"),
					data: []byte(transitFile(b.TransitInterface, netip.PrefixFrom(own.Transit, b.TransitPrefixLen))), mode: 0o644}); err != nil {
					return err
				}
			} else {
				r.note("the transit address %s is up", own.Transit)
			}
			if _, err := r.linkFiles(node); err != nil {
				return err
			}
			if _, err := r.cmd(ctx, "networkctl", "reload"); err != nil {
				return err
			}
			if err := r.waitAddrs(ctx, b.TransitInterface, []netip.Addr{own.Transit}); err != nil {
				return err
			}
			return r.waitAddrs(ctx, hanode.LinkInterface, []netip.Addr{own.Link})
		}},
		{name: JoinSteps[3], disrupts: "MariaDB restarts on this node (it serves nothing yet)", do: func(ctx context.Context, r *run) error {
			if r.dry {
				r.note("would write the MariaDB drop-in (binary log, GTID, server_id 2, read_only) restarting it if it changed")
				r.note("would create the MariaDB accounts ha_repl and ha_admin for the peer's link address %s", peer.Link)
				return nil
			}
			d := e.Data(node)
			changed, err := d.Install(ctx)
			if err != nil {
				return err
			}
			r.note("database configuration for the pair: changed %t", changed)
			if err := d.ProvisionUsers(ctx); err != nil {
				return err
			}
			r.note("replication accounts for node a's link address %s", peer.Link)
			return nil
		}},
		{name: JoinSteps[4], do: func(ctx context.Context, r *run) error {
			if r.dry {
				r.note("would write %s (unseeded, with a seed request for node a)", ha.StateFile)
			} else if changed, err := ha.InitJoining(r.path(ha.StateFile)); err != nil {
				return err
			} else if changed {
				r.note("wrote %s (unseeded, seed requested)", ha.StateFile)
			} else {
				r.note("unchanged %s", ha.StateFile)
			}
			if err := r.startController(ctx); err != nil {
				return err
			}
			// The API restarts into the standby page (it started as a
			// single node and does not watch the role).
			if _, err := r.cmd(ctx, "systemctl", "restart", APIUnit); err != nil {
				return err
			}
			st, err := r.waitRole(ctx, ha.RoleStandby, ha.RoleFault)
			if err != nil {
				return err
			}
			if !r.dry {
				r.note("the controller publishes role %s (%s)", st.Role, st.Detail)
			}
			return nil
		}},
		{name: JoinSteps[5], do: func(ctx context.Context, r *run) error {
			if r.dry {
				r.note("would wait until node a seeded this node's databases (MariaDB dump stream and replication; the controller clears its seed request)")
				return nil
			}
			if err := r.until(ctx, r.env.wait(r.env.SeedWait, 30*time.Minute), func() (bool, string, error) {
				s, err := ha.ReadState(r.path(ha.StateFile))
				if err != nil {
					return false, "", err
				}
				if !s.Unseeded {
					return true, "", nil
				}
				why := "node a has not seeded this node yet"
				if st, fresh, err := r.env.Status(); err == nil && fresh {
					switch {
					case st.Peer.Lost || (st.Peer.SeenLink.IsZero() && st.Peer.SeenMgmt.IsZero()):
						why += ": node a is not heard (pair link, firewall, pair key?)"
					case st.Peer.BadMAC:
						why += ": node a's heartbeats fail authentication (pair keys differ)"
					default:
						why += fmt.Sprintf(": node a is %s", st.Peer.Role)
					}
				}
				return false, why, nil
			}); err != nil {
				return err
			}
			// The pair's users are here now: the first-administrator
			// token this node wrote at its own install is stale (the
			// standby's API never removes it).
			_, err := r.remove(SetupTokenFile)
			return err
		}},
		{name: JoinSteps[6], do: func(ctx context.Context, r *run) error {
			if err := r.render(ctx); err != nil {
				return err
			}
			if _, err := r.cmd(ctx, "systemctl", "enable", "--now", RenderTimer); err != nil {
				return err
			}
			if r.dry {
				r.note("would wait until this node's OSPF reaches the upstream router %s and check that no router outside the pair announces a floating address", b.UpstreamRID)
				return nil
			}
			attached := false
			err := r.until(ctx, r.env.wait(r.env.LinkWait, time.Minute), func() (bool, string, error) {
				a, err := r.routingCheck(ctx, node, b.Floating)
				switch {
				case errors.Is(err, errNoLSDB):
					return false, err.Error(), nil
				case err != nil:
					return false, "", err
				}
				attached = a
				return a, fmt.Sprintf("this node's OSPF does not reach the upstream router %s yet", b.UpstreamRID), nil
			})
			if err != nil && !attached && !strings.Contains(err.Error(), "outside the pair") {
				// Not attached yet: the controller keeps this node
				// ineligible and alerts until it is.
				r.note("warning: %v; this node cannot take over until its OSPF reaches the upstream router", err)
				return nil
			}
			return err
		}},
		{name: JoinSteps[7], do: func(ctx context.Context, r *run) error {
			r.note("this node is node b of the pair, standby; node a %s is active", peer.Management)
			r.note("delete every copy of the bundle now; check the pair with `easyims-agent ha status` on both nodes")
			return nil
		}},
	}
	return e.runSteps(ctx, "EasyIMS HA: join this node to the pair as node b", steps)
}

// transitFile is node b's transit address until its first rendering.
func transitFile(iface string, addr netip.Prefix) string {
	return "# Managed by EasyIMS. Edits here are overwritten: use the web UI.\n" +
		"# EasyIMS HA: node b's transit address until its files are rendered from the pair's data.\n" +
		"[Match]\nName=" + iface + "\n\n[Link]\nRequiredForOnline=no\n\n[Network]\n" +
		"Description=EasyIMS HA transit (until the first rendering)\nLinkLocalAddressing=no\nIPv6AcceptRA=no\n" +
		"Address=" + addr.String() + "\n"
}

// kek seals the pair's key-encryption key for this host (the replicated
// secret store is encrypted with it), unless it is the one in place.
func (r *run) kek(ctx context.Context, want string) error {
	if cur, err := r.env.KEK.Read(ctx); err == nil && normalizeKEK(cur) == want {
		clear(cur)
		r.note("the key-encryption key is already the pair's")
		return nil
	}
	if r.dry {
		r.note("would seal the pair's key-encryption key for this host (systemd-creds)")
		return nil
	}
	k := []byte(want)
	if _, err := hex.DecodeString(want); err != nil {
		return errors.New("the bundle's key-encryption key is not hex")
	}
	if err := r.env.KEK.Write(ctx, k); err != nil {
		return fmt.Errorf("seal the key-encryption key: %w", err)
	}
	r.note("sealed the pair's key-encryption key for this host")
	return nil
}

// render renders the standby's files once (the oneshot unit) and shows its
// log.
func (r *run) render(ctx context.Context) error {
	start := r.env.Now().Add(-time.Second).Format("2006-01-02 15:04:05")
	_, err := r.cmd(ctx, "systemctl", "start", RenderUnit)
	if !r.dry {
		if out, _ := r.query(ctx, "journalctl", "-u", RenderUnit, "--since", start, "--no-pager", "-o", "cat", "-n", "60"); strings.TrimSpace(out) != "" {
			for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
				r.note("render: %s", l)
			}
		}
	}
	if err != nil {
		return fmt.Errorf("rendering failed (journalctl -u %s): %w", RenderUnit, err)
	}
	return nil
}

// Render renders this standby node's files from the replicated data now.
func (e *Env) Render(ctx context.Context) error {
	return e.runSteps(ctx, "EasyIMS HA: render this standby node's files", []step{
		{name: "Render", do: func(ctx context.Context, r *run) error {
			if !r.exists(hanode.Path) {
				return errors.New("not a node of a pair (no " + hanode.Path + ")")
			}
			if r.exists(hanode.ActiveMarker) {
				return errors.New("this node is active: its files come from deployments")
			}
			return r.render(ctx)
		}},
	})
}
