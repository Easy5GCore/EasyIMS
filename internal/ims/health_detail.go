package ims

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/version"
)

// The detail the Health page shows per function, beyond status, units and
// figures: groups, checks, listening sockets and the latest error log
// lines. All read-only, all from the same /ims/health request.

// Health groups of the function cards.
const (
	GroupSignalling = "signalling"
	GroupSubscriber = "subscriber"
	GroupMedia      = "media"
	GroupServices   = "services"
	GroupPlatform   = "platform"
)

// healthGroups maps a function key to its group.
var healthGroups = map[string]string{
	"pcscf": GroupSignalling, "icscf": GroupSignalling, "scscf": GroupSignalling,
	"hss":   GroupSubscriber,
	"media": GroupMedia,
	"mmtel": GroupServices, "pstn": GroupServices, "smsc": GroupServices, "mms": GroupServices, "charging": GroupServices,
	"dns": GroupPlatform, "monitoring": GroupPlatform, "backup": GroupPlatform,
	"chrony": GroupPlatform, "agent": GroupPlatform, "api": GroupPlatform, "mariadb": GroupPlatform, "redis": GroupPlatform,
}

// HealthGroup is the group a function belongs to.
func HealthGroup(key string) string {
	if g, ok := healthGroups[key]; ok {
		return g
	}
	return GroupPlatform
}

// HealthCheck is one check a function ran: what, the result and the detail.
type HealthCheck struct {
	Name   string    `json:"name"`
	Result string    `json:"result" enum:"ok,warn,err,off"`
	Detail string    `json:"detail"`
	At     time.Time `json:"at" doc:"When the check ran"`
}

// SocketBrief is a socket a function's processes listen on.
type SocketBrief struct {
	Unit  string `json:"unit"`
	Proto string `json:"proto" enum:"tcp,udp"`
	Addr  string `json:"addr"`
	Port  uint16 `json:"port"`
}

// HealthLogLine is an error-level journal line of one of the function's units.
type HealthLogLine struct {
	TS       time.Time `json:"ts"`
	Unit     string    `json:"unit"`
	Priority int       `json:"priority" doc:"Syslog severity: 0 emergency … 3 error"`
	Message  string    `json:"message" doc:"Secrets redacted by the agent; subscriber numbers masked"`
}

// HostDetail is the host card: the agent's host facts and chrony.
type HostDetail struct {
	Info *agentapi.HostInfo  `json:"info,omitempty" required:"false"`
	Time *agentapi.TimeState `json:"time,omitempty" required:"false"`
}

// ListenerAgent lists the sockets of units.
type ListenerAgent interface {
	Listeners(ctx context.Context, units []string) ([]agentapi.UnitListeners, error)
}

// LogAgent reads journal entries.
type LogAgent interface {
	Logs(ctx context.Context, q agentapi.LogQuery, fn func(agentapi.LogEntry) error) (*agentapi.LogEnd, error)
}

// HostAgent reads the host and its clock.
type HostAgent interface {
	Host(ctx context.Context) (*agentapi.HostInfo, error)
	TimeState(ctx context.Context) (*agentapi.TimeState, error)
}

// Platform units shown as functions of their own.
var platformUnits = []struct{ key, name, unit, component string }{
	{"api", "EasyIMS API", "easyims-api.service", ""},
	{"agent", "EasyIMS agent", "easyims-agent.service", ""},
	{"mariadb", "MariaDB", "mariadb.service", "mariadb"},
	{"redis", "Redis", "redis-server.service", "redis"},
	{"chrony", "Host time (chrony)", "chrony.service", "chrony"},
}

const (
	logLinesPerFunction = 12
	logLineMax          = 320
)

var longDigits = regexp.MustCompile(`\d{9,}`)

// MaskDigits hides every run of 9 or more digits (IMSI, MSISDN) in s, keeping
// the last four digits ("…1234"), the format the trace pages and logs use.
func MaskDigits(s string) string {
	return longDigits.ReplaceAllStringFunc(s, func(d string) string { return "…" + d[len(d)-4:] })
}

// maskIdentities hides subscriber numbers (IMSI, MSISDN, any run of 9 or
// more digits) in a log line, keeping the last four digits the way the
// trace pages do.
func maskIdentities(s string) string {
	s = MaskDigits(s)
	if r := []rune(s); len(r) > logLineMax {
		s = string(r[:logLineMax]) + "…"
	}
	return s
}

// errorLogs reads the newest error-level lines of all units in one query
// and returns them by unit, newest first.
func errorLogs(ctx context.Context, ag LogAgent, units []string) map[string][]HealthLogLine {
	out := map[string][]HealthLogLine{}
	if len(units) == 0 {
		return out
	}
	_, err := ag.Logs(ctx, agentapi.LogQuery{Units: units, MaxPriority: 3, Reverse: true, Limit: 400,
		ScanLimit: 20000, TimeLimit: 3 * time.Second}, func(e agentapi.LogEntry) error {
		if e.Unit == "" || len(out[e.Unit]) >= logLinesPerFunction {
			return nil
		}
		out[e.Unit] = append(out[e.Unit], HealthLogLine{TS: e.TS, Unit: e.Unit, Priority: e.Priority, Message: maskIdentities(strings.TrimSpace(e.Message))})
		return nil
	})
	if err != nil {
		return map[string][]HealthLogLine{}
	}
	return out
}

// buildChecks derives a function's check rows from what was read: one per
// unit, one per Diameter peer, and one per figure flagged warn or err.
func buildChecks(f *NFHealth, peers []DiameterPeer, now time.Time) []HealthCheck {
	cs := []HealthCheck{}
	for _, u := range f.Units {
		c := HealthCheck{Name: "Unit " + u.Name, At: now, Result: "ok", Detail: "active (" + u.Sub + ")"}
		switch u.Active {
		case "active":
		case "failed":
			c.Result, c.Detail = "err", "failed ("+u.Sub+")"
		case "activating", "reloading":
			c.Result, c.Detail = "warn", u.Active+" ("+u.Sub+")"
		default:
			c.Result, c.Detail = "off", u.Active+" ("+u.Sub+")"
		}
		cs = append(cs, c)
	}
	for _, p := range peers {
		if p.From != f.Name {
			continue
		}
		c := HealthCheck{Name: "Diameter peer " + p.Peer, At: now, Result: "ok", Detail: p.State}
		switch {
		case p.Disabled:
			c.Result, c.Detail = "off", "disabled"
		case !p.Up:
			c.Result = "err"
		}
		if len(p.Apps) > 0 {
			c.Detail += ", " + strings.Join(p.Apps, ", ")
		}
		cs = append(cs, c)
	}
	for _, m := range f.Metrics {
		if m.Tone == "warn" || m.Tone == "err" {
			cs = append(cs, HealthCheck{Name: m.Label, At: now, Result: m.Tone, Detail: m.Value})
		}
	}
	return cs
}

// addPlatformMetrics adds chrony's figures to its function.
func addPlatformMetrics(f *NFHealth, t *agentapi.TimeState) {
	if f.Key != "chrony" || t == nil {
		return
	}
	sync := Metric{Label: "Clock synchronised", Value: "yes"}
	if !t.Synchronized {
		sync.Value, sync.Tone = "no", "warn"
		f.Problems = append(f.Problems, "The host clock isn't synchronised")
	}
	f.Metrics = append(f.Metrics, sync)
	if tr := t.Tracking; tr != nil {
		f.Metrics = append(f.Metrics,
			Metric{Label: "Offset", Value: fmt.Sprintf("%+.1f ms", tr.Offset*1000)},
			Metric{Label: "Stratum", Value: fmt.Sprint(tr.Stratum)})
	}
	f.Metrics = append(f.Metrics, Metric{Label: "Time sources", Value: fmt.Sprint(len(t.Sources))})
}

// setPlatformVersions names the EasyIMS build on its own two services.
func setPlatformVersions(f *NFHealth) {
	if f.Key == "api" || f.Key == "agent" {
		f.Version = "EasyIMS " + version.Version
	}
}
