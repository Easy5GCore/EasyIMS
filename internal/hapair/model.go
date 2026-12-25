package hapair

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/network"
)

// A pair moves its floating service addresses between the nodes by moving
// their OSPF announcements. Two layouts of the IMS service addresses cannot
// be paired: a /32 that BGP announces (the standby's BGP sessions would keep
// announcing it), and an L2 plan (the services share an interface's own
// subnet: there is no announcement to move).

// CheckModel refuses a network model that a pair cannot serve: the reasons
// are plain language, one per problem. node is the node's identity (its own
// loopback and link address are not floating).
func CheckModel(m network.Model, node hanode.Node) error {
	h := &network.HA{Node: node}
	var floating []netip.Prefix
	for _, as := range h.FloatingFiles(m) {
		for _, a := range as {
			if p, err := netip.ParsePrefix(a); err == nil {
				floating = append(floating, p.Masked())
			}
		}
	}
	if len(floating) == 0 {
		return errors.New("the IMS service addresses are in L2 mode (they share an interface's subnet, with no /32 on a dummy interface), " +
			"so there is no routing announcement to move to the other node when the active node fails; " +
			"switch the addressing plan to L3 (one /32 per service on a dummy interface, announced over OSPF) first")
	}
	slices.SortFunc(floating, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	if bgp := FloatingOverBGP(m, floating); len(bgp) > 0 {
		var s []string
		for _, p := range bgp {
			s = append(s, p.String())
		}
		return fmt.Errorf("the floating service address(es) %s are announced over BGP: BGP would keep announcing them from the standby node's sessions; "+
			"announce them over OSPF only (Routing, Advertised prefixes), then pair the nodes", strings.Join(s, ", "))
	}
	return nil
}

// FloatingOverBGP lists the floating prefixes that the model announces over
// BGP.
func FloatingOverBGP(m network.Model, floating []netip.Prefix) []netip.Prefix {
	if m.Routing == nil {
		return nil
	}
	var out []netip.Prefix
	for _, a := range m.Routing.Advertise {
		if !slices.Contains(a.Via, network.ProtoBGP) {
			continue
		}
		p, err := netip.ParsePrefix(strings.TrimSpace(a.Prefix))
		if err != nil {
			continue
		}
		p = p.Masked()
		if slices.Contains(floating, p) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// CheckModel reads the confirmed network model through e.Model and refuses
// what a pair cannot serve (see the package function). A host that has no
// confirmed model yet (EasyIMS does not manage its network) has nothing to
// check; an Env without the reader skips the check.
func (e *Env) CheckModel(ctx context.Context, node hanode.Node) (checked bool, err error) {
	if e.Model == nil {
		return false, nil
	}
	m, err := e.Model(ctx)
	if err != nil {
		return false, fmt.Errorf("read the network model: %w", err)
	}
	if m == nil {
		return false, nil
	}
	return true, CheckModel(*m, node)
}
