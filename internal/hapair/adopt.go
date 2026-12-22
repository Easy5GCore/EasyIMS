package hapair

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/hanet"
)

// AdoptInput converts a live single node into node a of a pair.
type AdoptInput struct {
	// Own is this node (id a), Peer the node that joins later (its
	// WireGuard public key from `ha keygen` on it).
	Own, Peer Identity
	// Upstream is the router ID of the pair's upstream router (the
	// router the walk must reach: node.yaml upstream_rid).
	Upstream netip.Addr
}

// AdoptSteps are the names of Adopt's steps, in order (the runbook and the
// step-order test read them).
var AdoptSteps = []string{
	"Check this host",
	"Identity, keys and host settings (softdog, no unattended upgrades of the pair's packages)",
	"Floating addresses to /run (before anything removes them)",
	"Databases for the pair (MariaDB binary log, GTID)",
	"Databases primary",
	"HA controller, resuming as active",
	"Redeploy the IMS for the pair",
	"Summary",
}

// Adopt converts this live single node into node a of a pair while it keeps
// serving. The floating addresses are written under /run (and the active
// marker created) before anything takes them out of the persistent files,
// so they never flap; the databases restart once; the controller then
// resumes as active (a node a with no peer stays active: every rule that
// demotes an active node needs a live, healthy peer); last, the product's
// normal deployment renders the HA files.
func (e *Env) Adopt(ctx context.Context, in AdoptInput) error {
	own, peer := in.Own, in.Peer
	node := Node(own, peer)
	node.UpstreamRID = in.Upstream
	var floating map[string][]string
	var pub string
	steps := []step{
		{name: AdoptSteps[0], do: func(ctx context.Context, r *run) error {
			if own.ID != hanode.A {
				return errors.New("a node is adopted as node a (the node the pair is made from): --node a")
			}
			if !in.Upstream.IsValid() {
				return errors.New("the pair's upstream router is required (--upstream-rid: the router ID of the router both nodes attach to)")
			}
			if err := checkPair(own, peer); err != nil {
				return err
			}
			if err := node.Validate(); err != nil {
				return err
			}
			for _, a := range []struct {
				what string
				addr netip.Addr
			}{{"management", own.Management}, {"transit", own.Transit}, {"loopback", own.Loopback}} {
				if err := r.mustBeLocal(a.what, a.addr); err != nil {
					return err
				}
			}
			if err := r.netPending(); err != nil {
				return err
			}
			if checked, err := e.CheckModel(ctx, node); err != nil {
				return err
			} else if checked {
				r.note("the network model has floating service addresses, all announced over OSPF only")
			}
			var err error
			if floating, err = r.floatingFiles(node); err != nil {
				return err
			}
			if r.exists(hanode.Path) {
				// A re-run finishes an interrupted conversion; it never
				// makes a node of a running pair active again.
				if st, fresh, err := r.env.Status(); err == nil && fresh && st.Role != ha.RoleActive {
					return fmt.Errorf("this node is %s in its pair: adopt only converts a single node that serves", st.Role)
				}
				if len(floating) == 0 {
					r.note("already converted: the persistent files carry no floating address")
				}
			}
			all, err := r.floatingSet(node)
			if err != nil {
				return err
			}
			attached, err := r.routingCheck(ctx, node, all)
			if err != nil {
				return err
			}
			if !attached {
				return fmt.Errorf("the walk from this node's router-LSA does not reach the upstream router %s: check --upstream-rid (the router ID of the router both nodes attach to) and the adjacency", in.Upstream)
			}
			r.note("attached to the upstream router %s; no router outside the pair announces a floating address", in.Upstream)
			n := 0
			for _, as := range floating {
				n += len(as)
			}
			r.note("node a %s; the peer %s joins later", own.Management, peer.Management)
			r.note("%d floating service addresses in %d persistent dummy files", n, len(floating))
			return nil
		}},
		{name: AdoptSteps[1], do: func(ctx context.Context, r *run) (err error) {
			if pub, err = r.wireGuardKey(); err != nil {
				return err
			}
			if err := r.hostSettings(ctx); err != nil {
				return err
			}
			if err := r.pairKey(""); err != nil {
				return err
			}
			_, err = r.nodeYAML(node, false)
			return err
		}},
		{name: AdoptSteps[2], disrupts: "nothing: the addresses stay on their links (the drop-ins carry exactly the addresses the files carry)", do: func(ctx context.Context, r *run) error {
			if _, err := r.dropins(floating); err != nil {
				return err
			}
			if err := r.markActive(); err != nil {
				return err
			}
			if _, err := r.write(file{path: hanet.TargetPath, data: []byte(hanet.TargetUnit()), mode: 0o644}); err != nil {
				return err
			}
			if _, err := r.linkFiles(node); err != nil {
				return err
			}
			if _, err := r.cmd(ctx, "systemctl", "daemon-reload"); err != nil {
				return err
			}
			if _, err := r.cmd(ctx, "networkctl", "reload"); err != nil {
				return err
			}
			if err := r.waitAddrs(ctx, hanode.LinkInterface, []netip.Addr{own.Link}); err != nil {
				return err
			}
			return r.checkFloatingPresent(ctx, floating)
		}},
		{name: AdoptSteps[3], disrupts: "MariaDB restarts once (a few seconds): the web UI and the IMS components' database reads retry", do: func(ctx context.Context, r *run) error {
			if r.dry {
				r.note("would create the MariaDB replication and admin passwords (%s, 0600)", hanode.ConfigDir)
				r.note("would write the MariaDB drop-in (binary log, GTID, server_id 1, read_only), restarting MariaDB if it changed")
				r.note("would create the MariaDB accounts ha_repl and ha_admin for the peer's link address %s", peer.Link)
				return nil
			}
			d := e.Data(node)
			if err := d.EnsureSecrets(ctx); err != nil {
				return err
			}
			changed, err := d.Install(ctx)
			if err != nil {
				return err
			}
			r.note("database configuration for the pair: changed %t", changed)
			if err := d.ProvisionUsers(ctx); err != nil {
				return err
			}
			r.note("replication accounts for the peer's link address %s", peer.Link)
			return nil
		}},
		{name: AdoptSteps[4], disrupts: "none beyond the previous step: MariaDB becomes writable", do: func(ctx context.Context, r *run) error {
			if r.dry {
				r.note("would make the databases primary (forced): MariaDB read_only OFF")
				return nil
			}
			if err := e.Data(node).Promote(ctx, true); err != nil {
				return err
			}
			r.note("MariaDB writable (this node alone)")
			return nil
		}},
		{name: AdoptSteps[5], disrupts: "nothing goes down: the controller finds the active marker and resumes as active; re-applying the active role gives FRR the HA rendering through frr-reload's delta (no FRR restart)", do: func(ctx context.Context, r *run) error {
			if r.dry {
				r.note("would write %s (term 1, last active)", ha.StateFile)
			} else if changed, err := ha.InitAdopted(r.path(ha.StateFile)); err != nil {
				return err
			} else if changed {
				r.note("wrote %s (term 1, last active)", ha.StateFile)
			} else {
				r.note("unchanged %s (it has a term)", ha.StateFile)
			}
			if err := r.startController(ctx); err != nil {
				return err
			}
			st, err := r.waitRole(ctx, ha.RoleActive)
			if err != nil {
				return err
			}
			if !r.dry {
				r.note("the controller publishes role %s, term %d", st.Role, st.Term)
			}
			return nil
		}},
		{name: AdoptSteps[6], disrupts: "the web UI restarts (about 5 s, now in paired mode); the deployment restarts the IMS components whose files change, as every deployment does, and FRR takes the HA rendering through its reload delta; no address and no other service goes down", do: func(ctx context.Context, r *run) error {
			return r.redeploy(ctx, node, "HA conversion: node a (easyims-agent ha adopt)")
		}},
		{name: AdoptSteps[7], do: func(ctx context.Context, r *run) error {
			if pub == "" && !r.dry {
				pub, _ = r.ownWireGuardPublic()
			}
			r.note("this node is node a of the pair, active (term 1); its peer %s is not paired yet", peer.Management)
			if pub != "" {
				r.note("this node's WireGuard public key: %s", pub)
			}
			r.note("next: `easyims-agent ha bundle --out FILE` here, copy FILE to node b (scp), then `easyims-agent ha join --bundle FILE` there")
			return nil
		}},
	}
	return e.runSteps(ctx, "EasyIMS HA: convert this node into node a", steps)
}

// markActive records the active role (term 1: cost 60000 - 1) and creates
// the marker, as the controller's activation does.
// A marker in place is left alone with the role file (the controller owns
// both once it runs).
func (r *run) markActive() error {
	if r.exists(hanode.ActiveMarker) {
		r.note("unchanged %s (the node is marked active)", hanode.ActiveMarker)
		return nil
	}
	b, _ := json.Marshal(hanode.Applied{Active: true, Cost: ha.FloatingCost(1)})
	if _, err := r.write(file{path: hanode.AppliedFile, data: append(b, '\n'), mode: 0o644}); err != nil {
		return err
	}
	_, err := r.write(file{path: hanode.ActiveMarker, data: []byte(r.env.Now().UTC().Format(time.RFC3339) + "\n"), mode: 0o644})
	return err
}

// converted reports whether the deployment rendered the HA files: no
// floating address left in a persistent file, the services in the active
// target.
func (r *run) converted(n hanode.Node) (bool, string, error) {
	fl, err := r.floatingFiles(n)
	if err != nil {
		return false, "", err
	}
	if len(fl) > 0 {
		return false, fmt.Sprintf("%d persistent files still carry floating addresses", len(fl)), nil
	}
	ents, err := os.ReadDir(r.path(hanode.ActiveTargetWants))
	if err != nil || len(ents) == 0 {
		return false, "no service is linked to " + hanode.ActiveTarget, nil
	}
	return true, fmt.Sprintf("%d services in %s", len(ents), hanode.ActiveTarget), nil
}

// redeploy asks the API for the product's normal deployment of the plan in
// force (a request file it takes at start) and waits for its report.
func (r *run) redeploy(ctx context.Context, n hanode.Node, reason string) error {
	if ok, why, err := r.converted(n); err != nil {
		return err
	} else if ok {
		r.note("already deployed for the pair: %s", why)
		return nil
	}
	if r.dry {
		r.note("would write %s and restart %s: it deploys the IMS configuration in force (the normal deployment) and reports in %s", hactl.RedeployRequestFile, APIUnit, hactl.RedeployStatusFile)
		r.note("would wait until the deployment is done; a network change with risks waits for Keep on the Network page")
		return nil
	}
	var id [6]byte
	_, _ = rand.Read(id[:])
	req := hactl.RedeployRequest{ID: hex.EncodeToString(id[:]), Reason: reason, Requested: r.env.Now().UTC()}
	if _, err := r.remove(hactl.RedeployStatusFile); err != nil {
		return err
	}
	if err := hactl.WriteJSON(r.path(hactl.RedeployRequestFile), req, 0o644); err != nil {
		return err
	}
	r.note("wrote %s (request %s)", hactl.RedeployRequestFile, req.ID)
	if _, err := r.cmd(ctx, "systemctl", "restart", APIUnit); err != nil {
		return err
	}
	var last hactl.RedeployStatus
	err := r.until(ctx, r.env.wait(r.env.DeployWait, 20*time.Minute), func() (bool, string, error) {
		st, ok, err := hactl.ReadRedeployStatus(r.path(hactl.RedeployStatusFile))
		if err != nil || !ok || st.ID != req.ID {
			return false, "the API has not taken the request yet", nil
		}
		last = st
		switch st.State {
		case hactl.RedeployDone:
			return true, "", nil
		case hactl.RedeployFailed:
			return false, "", fmt.Errorf("the deployment failed: %s", strings.TrimSpace(st.Error+" "+st.Detail))
		}
		return false, redeployWaiting(st), nil
	})
	if err != nil {
		return err
	}
	r.note("deployed: %s", last.Detail)
	ok, why, err := r.converted(n)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("the deployment finished, but the node is not converted: %s", why)
	}
	r.note("converted: %s", why)
	return nil
}
