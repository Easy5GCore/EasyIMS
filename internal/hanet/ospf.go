package hanet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Easy5GCore/EasyCore-HA/ospfview"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/paulmataruso/easyims/internal/network"
)

const vtysh = "vtysh"

// floatTTL is how long the floating addresses read from the replicated
// configuration are reused.
const floatTTL = time.Minute

// floatCache is the set of the floating /32s.
type floatCache struct {
	at   time.Time
	addr map[netip.Addr]bool
}

func (n *Net) setFloating(rf network.RoleFiles) {
	set := map[netip.Addr]bool{}
	for _, as := range rf.Floating {
		for _, a := range as {
			if p, err := netip.ParsePrefix(a); err == nil {
				set[p.Addr()] = true
			}
		}
	}
	n.mu.Lock()
	n.float = floatCache{at: n.now(), addr: set}
	n.mu.Unlock()
}

func (n *Net) isFloating(a netip.Addr) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.float.addr[a]
}

// floatingSet is the floating addresses, read again from the replicated
// configuration when the cached ones are old. An unreadable configuration
// keeps the last set.
func (n *Net) floatingSet(ctx context.Context) (map[netip.Addr]bool, error) {
	n.mu.Lock()
	c := n.float
	n.mu.Unlock()
	if c.addr != nil && n.now().Sub(c.at) < floatTTL {
		return c.addr, nil
	}
	rf, err := n.src.RoleFiles(ctx, network.HA{Node: n.node})
	if err != nil {
		if c.addr != nil {
			return c.addr, nil
		}
		return nil, fmt.Errorf("the floating addresses: %w", err)
	}
	n.setFloating(rf)
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.float.addr, nil
}

func sortedAddrs(set map[netip.Addr]bool) []netip.Addr {
	out := make([]netip.Addr, 0, len(set))
	for a := range set {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b netip.Addr) int { return a.Compare(b) })
	return out
}

// Routing reads this node's view of the area from vtysh (the router- and
// network-LSAs, the transit interface's DR), the floating set, and the
// floating addresses present on this node's interfaces. Any failure is an
// "unknown" reading.
func (n *Net) Routing(ctx context.Context) (ha.Routing, error) {
	rj, err := n.run.Run(ctx, vtysh, "-c", "show ip ospf database router json")
	if err != nil {
		return ha.Routing{}, err
	}
	nj, err := n.run.Run(ctx, vtysh, "-c", "show ip ospf database network json")
	if err != nil {
		return ha.Routing{}, err
	}
	db, err := ospfview.ParseLSDB(rj, nj)
	if err != nil {
		return ha.Routing{}, err
	}
	fl, err := n.floatingSet(ctx)
	if err != nil {
		return ha.Routing{}, err
	}
	out := ha.Routing{LSDB: db, Floating: sortedAddrs(fl)}
	// The DR is informational (an alert when it is not the upstream
	// router): a failed reading leaves it unknown.
	if ij, err := n.run.Run(ctx, vtysh, "-c", "show ip ospf interface json"); err == nil {
		out.DR, _ = ospfview.ParseTransitDR(ij, n.node.Transit)
	}
	all, err := n.allAddrs()
	if err != nil {
		return ha.Routing{}, fmt.Errorf("list the addresses: %w", err)
	}
	for _, iface := range sortedKeys(all) {
		for _, p := range all[iface] {
			if fl[p.Addr()] && !slices.Contains(out.Local, p.Addr()) {
				out.Local = append(out.Local, p.Addr())
			}
		}
	}
	return out, nil
}

// decodeVtysh decodes vtysh's JSON; an empty answer (ospfd without any
// neighbor or LSA prints "{}" or nothing) is an empty document.
func decodeVtysh(s string, v any) error {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(s), v); err != nil {
		return errors.New("vtysh: unreadable JSON: " + err.Error())
	}
	return nil
}
