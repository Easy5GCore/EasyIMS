package hapair

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
)

// PrintStatus pretty-prints a controller status. stale: it came from an
// old status file (the controller does not answer).
func PrintStatus(w io.Writer, st ha.Status, stale bool, now time.Time) {
	p := func(format string, args ...any) { fmt.Fprintf(w, format+"\n", args...) }
	ago := func(t time.Time) string {
		if t.IsZero() {
			return "never"
		}
		return now.Sub(t).Round(100*time.Millisecond).String() + " ago"
	}
	yes := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	if stale {
		p("WARNING: the controller does not answer; this is its last published status (%s)", ago(st.Updated))
	}
	role := strings.ToUpper(string(st.Role))
	if st.Maintenance {
		role += " (maintenance mode: roles frozen)"
	}
	if st.Isolated {
		role += " (ISOLATED: not attached; API writes refused)"
	}
	p("Node %s: %s, term %d (floating cost %d), data term %d, newest served term %d", st.Node, role, st.Term, st.Cost, st.DataTerm, st.ServedTerm)
	if st.Unseeded {
		p("  databases:   not seeded by the active node yet (this node cannot take over)")
	}
	if st.Detail != "" {
		p("  doing:       %s", st.Detail)
	}
	h := "OK"
	if !st.Health.OK {
		h = "NOT OK: " + st.Health.Detail
	}
	p("  health:      %s", h)
	if len(st.Health.Failing) > 0 {
		p("  failing:     %s", strings.Join(st.Health.Failing, ", "))
	}
	rt := st.Routing
	if !rt.Known {
		p("  routing:     UNKNOWN (no fresh OSPF reading)")
	} else {
		p("  routing:     attached to %s %s (DR %s); exclusive %s; own cost %d", rt.Upstream, yes(rt.Attached), orNone(rt.DR), yes(rt.Exclusive), rt.OwnCost)
		p("  peer routed: %s; holds the floating /32s %s (cost %d)", yes(rt.PeerRouted), yes(rt.PeerHolds), rt.PeerCost)
		if len(rt.Foreign) > 0 {
			p("  FOREIGN:     %s announce a floating /32 (blocks every promotion)", strings.Join(rt.Foreign, ", "))
		}
	}
	if st.Role != ha.RoleActive {
		e := "yes"
		if !st.Eligible {
			e = "no: " + st.NotEligible
		}
		p("  eligible:    %s", e)
	}
	if st.Trigger != "" {
		p("  trigger:     %s (confirmed %.1f s)", st.Trigger, st.Confirmed)
	}
	if a := st.Action; a != nil {
		p("  action:      %s since %s, deadline %s: %s", a.Kind, ago(a.Started), a.Deadline.UTC().Format(time.RFC3339), a.Reason)
	}
	wd := "fed"
	if !st.Watchdog.Feeding {
		wd = "NOT FED: " + st.Watchdog.Starved
	}
	p("  watchdog:    %s; softdog %s; longest loop stall %.2f s", wd, orNone(st.Watchdog.Softdog), st.MaxStall)
	for _, a := range st.Alerts {
		p("  ALERT (%s): %s", a.Level, a.Text)
	}
	p("  data:        MariaDB %s", orNone(st.Position.MariaDB))
	t := st.LastTransition
	if !t.At.IsZero() {
		from := string(t.From)
		if from == "" {
			from = "-"
		}
		p("  last change: %s -> %s %s: %s", from, t.To, ago(t.At), t.Reason)
	}
	pv := st.Peer
	p("Peer %s (%s): %s, term %d", pv.Node, pv.Management, strings.ToUpper(orNone(string(pv.Role))), pv.Term)
	p("  heard:       pair link %s; management %s", ago(pv.SeenLink), ago(pv.SeenMgmt))
	switch {
	case pv.BadMAC:
		p("  heartbeats:  FAIL AUTHENTICATION (the pair keys differ)")
	case pv.Lost:
		p("  heartbeats:  LOST on both paths")
	}
	if pv.Unseeded {
		p("  databases:   not seeded yet (this node seeds them)")
	}
	ph := "OK"
	if !pv.Health.OK {
		ph = "NOT OK: " + pv.Health.Detail
	}
	p("  health:      %s; attached %s; eligible %s; caught up %s; same identity %s", ph, yes(pv.Attached), yes(pv.Eligible), yes(pv.CaughtUp), yes(pv.IdentityOK))
	p("  data:        MariaDB %s", orNone(pv.Position.MariaDB))
	p("Updated %s", ago(st.Updated))
}

func orNone(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
