package hapair

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"

	"github.com/Easy5GCore/EasyCore-HA/hanode"
)

// Keygen makes sure this node has its WireGuard key and prints the public
// key, which the other node's pairing needs. It writes nothing else.
func (e *Env) Keygen(ctx context.Context) (string, error) {
	var pub string
	err := e.runSteps(ctx, "EasyIMS HA: this node's WireGuard key", []step{
		{name: "WireGuard key", do: func(ctx context.Context, r *run) (err error) {
			pub, err = r.wireGuardKey()
			return err
		}},
	})
	if err == nil {
		e.printPublic(pub)
	}
	return pub, err
}

func (e *Env) printPublic(pub string) {
	if pub != "" {
		fmt.Fprintf(e.out(), "This node's WireGuard public key: %s\n", pub)
	} else if e.DryRun {
		fmt.Fprintln(e.out(), "This node's WireGuard public key: (made by the real run)")
	}
}

// InitInput is a node identity given by flags.
type InitInput struct {
	Own, Peer Identity
	// Replace an existing, different node.yaml.
	Replace bool
}

// Init writes a node's identity (node.yaml) and its WireGuard key, and
// prints the public key. It refuses a single node that serves an IMS: that
// one is converted with Adopt, which moves its addresses without a flap.
func (e *Env) Init(ctx context.Context, in InitInput) (string, error) {
	var pub string
	err := e.runSteps(ctx, fmt.Sprintf("EasyIMS HA: node %s identity", in.Own.ID), []step{
		{name: "Check this host", do: func(ctx context.Context, r *run) error {
			if err := checkPair(in.Own, in.Peer); err != nil {
				return err
			}
			if err := r.mustBeLocal("management", in.Own.Management); err != nil {
				return err
			}
			if _, err := os.Stat(r.path(hanode.Path)); errors.Is(err, os.ErrNotExist) {
				fl, err := r.floatingFiles(Node(in.Own, in.Peer))
				if err != nil {
					return err
				}
				if len(fl) > 0 {
					return errors.New("this node serves an IMS (its service addresses are in persistent networkd files): convert it with `easyims-agent ha adopt`, which moves them without a flap")
				}
			}
			r.note("node %s: management %s, transit %s, loopback %s, link %s", in.Own.ID, in.Own.Management, in.Own.Transit, in.Own.Loopback, in.Own.Link)
			r.note("peer %s: management %s, transit %s, loopback %s, link %s", in.Peer.ID, in.Peer.Management, in.Peer.Transit, in.Peer.Loopback, in.Peer.Link)
			return nil
		}},
		{name: "WireGuard key", do: func(ctx context.Context, r *run) (err error) {
			pub, err = r.wireGuardKey()
			return err
		}},
		{name: "Node identity (" + hanode.Path + ")", do: func(ctx context.Context, r *run) error {
			_, err := r.nodeYAML(Node(in.Own, in.Peer), in.Replace)
			return err
		}},
	})
	if err == nil {
		e.printPublic(pub)
	}
	return pub, err
}

// mustBeLocal refuses an address this host does not carry (the wrong node).
func (r *run) mustBeLocal(what string, a netip.Addr) error {
	ok, err := r.isLocal(a)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("the %s address %s is not on this host: is this the right node?", what, a)
	}
	return nil
}
