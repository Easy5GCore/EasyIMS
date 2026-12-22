package hanet

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
)

// Health reports the HA-managed units. The units restart forever
// (Restart=always), so they never reach "failed": a unit that has not been
// active for longer than failWindow, over any number of calls, is failing.
// On a node that is not active the units are stopped on purpose; they must
// only be ready to start.
//
// It also reports the HA invariants (no graceful-restart under router ospf;
// the egress guard matching the role) and the guard's state.
func (n *Net) Health(ctx context.Context, role ha.Role, failWindow time.Duration) (ha.Health, error) {
	h, err := n.unitHealth(ctx, role, failWindow)
	if err != nil {
		return h, err
	}
	h.Guard = n.guardState(ctx)
	h.Invariants = n.invariants(ctx, role, h.Guard)
	return h, nil
}

// invariants are the HA invariants that do not hold.
func (n *Net) invariants(ctx context.Context, role ha.Role, guard string) []string {
	var out []string
	if cfg, err := n.run.Run(ctx, vtysh, "-c", "show running-config"); err == nil && GracefulRestartOn(cfg) {
		out = append(out, "graceful-restart is configured under router ospf (grace-LSAs would keep a dead node routed)")
	}
	switch {
	case holds(role) && guard != "off" && guard != "unknown":
		out = append(out, "the egress guard is "+guard+" on a node that holds the service")
	case !holds(role) && guard != "on" && guard != "unknown":
		out = append(out, "the egress guard is "+guard+" on a node that does not hold the service")
	}
	return out
}

func holds(r ha.Role) bool {
	return r == ha.RoleActive || r == ha.RolePromoting || r == ha.RoleDemoting
}

// GracefulRestartOn reports whether a running configuration has
// graceful-restart under router ospf (or ospf6).
func GracefulRestartOn(cfg string) bool {
	in := false
	for _, l := range strings.Split(cfg, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "router ospf"):
			in = true
		case in && (t == "exit" || t == "!" || (l != "" && l[0] != ' ')):
			in = false
		case in && strings.HasPrefix(t, "graceful-restart"):
			return true
		}
	}
	return false
}

func (n *Net) unitHealth(ctx context.Context, role ha.Role, failWindow time.Duration) (ha.Health, error) {
	units := n.units()
	if len(units) == 0 {
		n.resetFailures()
		return ha.Health{OK: false, Detail: "no service is linked to the active target (the node is not converted to HA)"}, nil
	}
	if role != ha.RoleActive {
		n.resetFailures()
		return n.ready(ctx, units)
	}
	out, _ := n.run.Run(ctx, "systemctl", append([]string{"is-active"}, units...)...)
	states := strings.Fields(out)
	if len(states) != len(units) {
		return ha.Health{}, fmt.Errorf("systemctl is-active: %d answers for %d units", len(states), len(units))
	}
	now := n.now()
	var down, failing []string
	n.mu.Lock()
	for i, u := range units {
		if states[i] == "active" {
			delete(n.since, u)
			continue
		}
		down = append(down, u)
		first, ok := n.since[u]
		if !ok {
			first = now
			n.since[u] = first
		}
		if now.Sub(first) > failWindow {
			failing = append(failing, u)
		}
	}
	n.mu.Unlock()
	h := ha.Health{OK: len(down) == 0, Failing: failing}
	if len(down) > 0 {
		h.Detail = "not active: " + strings.Join(down, ", ")
	}
	return h, nil
}

func (n *Net) resetFailures() {
	n.mu.Lock()
	clear(n.since)
	n.mu.Unlock()
}

// ready is the standby's check: every unit is installed (loadable), so the
// promotion can start it.
func (n *Net) ready(ctx context.Context, units []string) (ha.Health, error) {
	out, err := n.run.Run(ctx, "systemctl", append([]string{"show", "-p", "Id,LoadState"}, units...)...)
	if err != nil {
		return ha.Health{}, err
	}
	var bad []string
	id := ""
	for _, l := range strings.Split(out, "\n") {
		switch k, v, _ := strings.Cut(strings.TrimSpace(l), "="); k {
		case "Id":
			id = v
		case "LoadState":
			if v != "loaded" {
				bad = append(bad, id)
			}
		}
	}
	if len(bad) > 0 {
		return ha.Health{OK: false, Detail: "not installed: " + strings.Join(bad, ", ")}, nil
	}
	return ha.Health{OK: true}, nil
}
