package ims

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/observability"
)

// ServiceAction is what a deployment does to one service. Only the
// services whose files changed restart (or reload); the others keep
// running, so a change to one part of the core does not drop the calls and
// registrations the rest carries.
type ServiceAction struct {
	Unit string `json:"unit"`
	// Name is the service as the UI shows it.
	Name   string `json:"name"`
	Action string `json:"action" enum:"restart,reload,start,stop,none"`
	// Reason says why, in a few words.
	Reason string `json:"reason"`
	// Files are the changed files behind a restart or reload.
	Files []string `json:"files"`
}

// Service actions.
const (
	actRestart = "restart"
	actReload  = "reload"
	actStart   = "start"
	actStop    = "stop"
	actNone    = "none"
)

const resolvedUnit = "systemd-resolved.service"

// defaultIFCFile is the HSS's default iFC, every subscriber's profile.
const defaultIFCFile = "/opt/pyhss/default_ifc.xml"

var unitNames = map[string]string{
	"named.service":                      "DNS (BIND)",
	resolvedUnit:                         "systemd-resolved",
	"rtpengine-daemon.service":           "Media relay (rtpengine)",
	"pyhss-hss.service":                  "HSS (pyHSS)",
	"pyhss-diameter.service":             "HSS Diameter (pyHSS)",
	"pyhss-api.service":                  "HSS API (pyHSS)",
	"kamailio-scscf.service":             "S-CSCF",
	"kamailio-icscf.service":             "I-CSCF",
	"kamailio-pcscf.service":             "P-CSCF",
	AsteriskUnit:                         "PSTN gateway (Asterisk)",
	SMSCUnit:                             "SMSC (VectorCore SMSC)",
	TASUnit:                              "TAS (MMTel)",
	MMTelUnit:                            "MMTel services (easyims-mmtel)",
	ConferenceUnit:                       "Conference focus (Asterisk)",
	VoicemailUnit:                        "Voicemail (Asterisk)",
	CHFGWUnit:                            "Charging gateway (easyims-chfgw)",
	MMSCUnit:                             "MMSC (VectorCore MMSC)",
	MM1Unit:                              "MMS phone gateway (MM1, easyims-mm1)",
	"pyhss-metric.service":               "HSS metrics (pyHSS)",
	"prometheus-node-exporter.service":   "Node exporter",
	"prometheus-mysqld-exporter.service": "MariaDB exporter",
	"prometheus-redis-exporter.service":  "Redis exporter",
	"prometheus.service":                 "Prometheus",
	"grafana-server.service":             "Grafana",
}

// cscfUnits are the Kamailio CSCFs, in start order.
var cscfUnits = []string{"kamailio-scscf.service", "kamailio-icscf.service", "kamailio-pcscf.service"}

// monitoringFileUnits is the service each monitoring file belongs to, and
// whether a reload is enough.
var monitoringFileUnits = map[string]struct {
	unit   string
	reload bool
}{
	"/etc/prometheus/prometheus.yml":           {"prometheus.service", true},
	"/etc/default/prometheus":                  {"prometheus.service", false},
	"/etc/default/prometheus-node-exporter":    {"prometheus-node-exporter.service", false},
	"/etc/default/prometheus-mysqld-exporter":  {"prometheus-mysqld-exporter.service", false},
	"/etc/prometheus/mysqld-exporter.cnf":      {"prometheus-mysqld-exporter.service", false},
	"/etc/default/prometheus-redis-exporter":   {"prometheus-redis-exporter.service", false},
	"/etc/systemd/system/pyhss-metric.service": {"pyhss-metric.service", false},
}

// planFile is a file a deployment writes or removes.
type planFile struct {
	Path, Component string
	// Delete: the deployment removes the file.
	Delete bool
	// Content is what the deployment writes.
	Content string
}

// planInput is what the plan is made from.
type planInput struct {
	Site Site
	// Files are every file of the deployment; Changed the paths whose
	// content changes (written or removed).
	Files   []planFile
	Changed map[string]bool
	// DB names the CSCF roles whose database got new tables or seed rows,
	// which a running Kamailio reads only at start.
	DB map[string]string
	// Status is the services' state now; nil when unknown, in which case a
	// service with nothing to do is started (a no-op when it runs).
	Status map[string]agentapi.UnitStatus
	// Old is the content of changed files before the deployment (masked),
	// where it is known; content is filled from Files.
	Old     map[string]string
	content map[string]string
	// OldSite is the site in force before this deployment; nil when not
	// known (a first deployment). With it, a change of who serves the
	// names (local zones, forwarding to EasyDNS) that leaves every name
	// answering the same address restarts no CSCF.
	OldSite *Site
}

// sameNameMap reports whether old and cur define the same names with the
// same addresses, whoever serves them. False when old isn't known.
func sameNameMap(old *Site, cur Site) bool {
	if old == nil {
		return false
	}
	m := func(s Site) map[string]string {
		out := map[string]string{}
		for _, n := range Names(s) {
			out[strings.ToLower(strings.TrimSuffix(n.Name, "."))] = n.Address
		}
		return out
	}
	a, b := m(*old), m(cur)
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

type unitNeed struct {
	restart, reload bool
	reasons         []string
	files           []string
}

func (n *unitNeed) add(restart bool, reason, file string) {
	if restart {
		n.restart = true
	} else {
		n.reload = true
	}
	if reason != "" && !slices.Contains(n.reasons, reason) {
		n.reasons = append(n.reasons, reason)
	}
	if file != "" && !slices.Contains(n.files, file) {
		n.files = append(n.files, file)
	}
}

// planServices decides what the deployment does to each service: restart
// or reload the ones whose files changed, start the ones that don't run,
// stop the ones the site turned off, and leave the rest running.
func planServices(in planInput) []ServiceAction {
	s := in.Site
	needs := map[string]*unitNeed{}
	need := func(unit string) *unitNeed {
		if needs[unit] == nil {
			needs[unit] = &unitNeed{}
		}
		return needs[unit]
	}
	comp := map[string]string{}
	removed := map[string]bool{}
	in.content = map[string]string{}
	for _, f := range in.Files {
		comp[f.Path] = f.Component
		removed[f.Path] = f.Delete
		in.content[f.Path] = f.Content
	}
	paths := make([]string, 0, len(in.Changed))
	for p, ok := range in.Changed {
		if ok {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	var namesChanged []string
	for _, path := range paths {
		switch c := comp[path]; c {
		case "pcscf", "icscf", "scscf":
			need("kamailio-"+c+".service").add(true, "its configuration changed", path)
		case "pyhss":
			if strings.HasPrefix(path, "/etc/systemd/system/pyhss-") {
				need(strings.TrimPrefix(path, "/etc/systemd/system/")).add(true, "its unit file changed", path)
				continue
			}
			for _, u := range []string{"pyhss-hss.service", "pyhss-diameter.service", "pyhss-api.service"} {
				need(u).add(true, "pyHSS's configuration changed", path)
			}
			if s.Metrics.Enabled {
				need("pyhss-metric.service").add(true, "pyHSS's configuration changed", path)
			}
			if path == defaultIFCFile {
				// The S-CSCF keeps the profile it stored with a registration.
				// When this file changed, its stop tells the registered UEs
				// their registration was deactivated and its start drops the
				// stored ones (scscf-profile-reset in its unit).
				need("kamailio-scscf.service").add(true, "the subscribers' default iFC changed: registered UEs are told to register again and load it", path)
			}
		case "rtpengine":
			need("rtpengine-daemon.service").add(true, "its configuration changed", path)
		case "mariadb":
			// The connection limit is raised live when the databases are
			// provisioned; the file makes it stick across restarts.
		case dnsComponentName:
			switch {
			case path == ResolvedDropIn:
				need(resolvedUnit).add(true, "its DNS settings changed", path)
			case IsZoneFile(path) && removed[path]:
				// A zone file named.conf.local no longer names (the
				// deployment removes only those): BIND doesn't read it.
			case IsZoneFile(path):
				need("named.service").add(false, "a zone changed", path)
				if !onlyChargingNames(in.Old[path], in.content[path]) {
					namesChanged = append(namesChanged, path)
				}
			default:
				need("named.service").add(false, "its configuration changed", path)
			}
		case "hosts":
			if !onlyChargingNames(in.Old[path], in.content[path]) {
				namesChanged = append(namesChanged, path)
			}
		case MonitoringComponent:
			if m, ok := monitoringFileUnits[path]; ok {
				need(m.unit).add(!m.reload, "its configuration changed", path)
			} else {
				need("prometheus.service").add(true, "the monitoring configuration changed", path)
			}
		case GrafanaComponent:
			if strings.HasPrefix(path, observability.DashboardsDir+"/") {
				continue // Grafana picks dashboards up by itself
			}
			need("grafana-server.service").add(true, "its configuration changed", path)
		case asteriskComponent:
			if path == asteriskDir+"pjsip.conf" && pjsipTransportsChanged(in.Old[path], in.content[path]) {
				// A reload adds new transports but never closes or rebinds
				// the old ones: a trunk moved to another address would keep
				// listening on the old one too.
				need(AsteriskUnit).add(true, "a SIP transport changed (Asterisk binds its transports only when it starts)", path)
				continue
			}
			need(AsteriskUnit).add(asteriskRestartFiles[path], "its configuration changed", path)
		case smscComponent:
			// The SMSC reads its configuration at start; its queue is on
			// disk, so a restart loses no message.
			need(SMSCUnit).add(true, "its configuration changed", path)
		case TASComponent:
			// The TAS and easyims-mmtel restart alone: registrations and
			// calls keep running (without supplementary services meanwhile).
			need(TASUnit).add(true, "its configuration changed", path)
		case MMTelComponent:
			need(MMTelUnit).add(true, "its configuration changed", path)
		case ConferenceComponent:
			// Conferences in progress end; calls and other services don't.
			need(ConferenceUnit).add(true, "its configuration changed", path)
		case VoicemailComponent:
			// Callers leaving or hearing messages are cut off; calls don't.
			need(VoicemailUnit).add(true, "its configuration changed", path)
		case chfgwComponent:
			// New calls and SMS meet the charging failure policy for the
			// few seconds it takes.
			need(CHFGWUnit).add(true, "its configuration changed", path)
		case MMSComponent:
			// The MMSC reads its configuration at start; messages and the
			// queue are on disk.
			need(MMSCUnit).add(true, "its configuration changed", path)
		case MM1Component:
			need(MM1Unit).add(true, "its configuration changed", path)
		default:
			// Not a file this planner knows: restart the IMS services.
			for _, u := range StartOrder {
				need(u).add(true, "a file it may read changed", path)
			}
		}
	}
	if len(namesChanged) > 0 && sameNameMap(in.OldSite, s) {
		// The files changed form (zones served here, forwarding to
		// EasyDNS) but every name answers the address it did: the
		// services' cached answers stay right.
		namesChanged = nil
	}
	if len(namesChanged) > 0 {
		// Kamailio resolves names at start and caches DNS answers; the
		// gateway resolves its peers when it loads.
		for _, u := range cscfUnits {
			for _, p := range namesChanged {
				need(u).add(true, "host names changed", p)
			}
		}
		if s.PSTN.Enabled {
			for _, p := range namesChanged {
				need(AsteriskUnit).add(false, "host names changed", p)
			}
		}
		if s.MMTel.Enabled {
			for _, p := range namesChanged {
				need(TASUnit).add(true, "host names changed", p)
			}
		}
	}
	roles := make([]string, 0, len(in.DB))
	for r := range in.DB {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	for _, r := range roles {
		need("kamailio-"+r+".service").add(true, in.DB[r], "")
	}
	// A rebuild of what EasyIMS builds on the host (its Kamailio modules)
	// reaches a running service only when it restarts: until then it runs
	// the copy it loaded, which the build replaced.
	units := make([]string, 0, len(in.Status))
	for u := range in.Status {
		units = append(units, u)
	}
	sort.Strings(units)
	for _, u := range units {
		st := in.Status[u]
		if len(st.ReplacedModules) == 0 || (st.ActiveState != "active" && st.ActiveState != "reloading") {
			continue
		}
		need(u).add(true, "EasyIMS rebuilt modules it loaded ("+strings.Join(st.ReplacedModules, ", ")+"): it still runs the previous build", "")
	}

	// known: the state is known (a unit missing from a known Status is not
	// installed, so not running).
	running := func(u string) (known, active bool) {
		if in.Status == nil {
			return false, false
		}
		st := in.Status[u]
		return true, st.ActiveState == "active" || st.ActiveState == "reloading"
	}
	var out []ServiceAction
	add := func(u, action, reason string, files []string) {
		name := unitNames[u]
		if name == "" {
			name = strings.TrimSuffix(u, ".service")
		}
		if files == nil {
			files = []string{}
		}
		out = append(out, ServiceAction{Unit: u, Name: name, Action: action, Reason: reason, Files: files})
	}
	if n := needs[resolvedUnit]; n != nil {
		add(resolvedUnit, actRestart, strings.Join(n.reasons, "; "), n.files)
	}
	var off []string
	if !s.Metrics.Enabled {
		off = append(off, MonitoringUnits...)
	}
	if !s.PSTN.Enabled {
		off = append(off, AsteriskUnit)
	}
	if !s.SMSC.Builtin() {
		off = append(off, SMSCUnit)
	}
	if !s.MMTel.Enabled {
		off = append(off, MMTelUnits...)
	}
	if !focusOn(s) {
		off = append(off, ConferenceUnit)
	}
	if !VoicemailOn(s) {
		off = append(off, VoicemailUnit)
	}
	if !s.CHFGateway() {
		off = append(off, CHFGWUnit)
	}
	if !s.MMS.Enabled {
		off = append(off, MMSUnits...)
	}
	for _, u := range off {
		known, active := running(u)
		if known && !active {
			continue
		}
		reason := "monitoring is off"
		switch {
		case u == AsteriskUnit:
			reason = "the PSTN gateway is off"
		case u == SMSCUnit && s.SMSC.Enabled:
			reason = "SMS goes to an external SMSC"
		case u == SMSCUnit:
			reason = "SMS over IMS is off"
		case slices.Contains(MMTelUnits, u):
			reason = "MMTel is off"
		case u == ConferenceUnit && s.MMTel.Enabled:
			reason = "conferences are off"
		case u == ConferenceUnit:
			reason = "MMTel is off"
		case u == VoicemailUnit && s.MMTel.Enabled:
			reason = "voicemail is off"
		case u == VoicemailUnit:
			reason = "MMTel is off"
		case u == CHFGWUnit && s.Charging.Enabled:
			reason = "charging uses a Diameter OCS, not a CHF"
		case u == CHFGWUnit:
			reason = "online charging is off"
		case slices.Contains(MMSUnits, u):
			reason = "MMS is off"
		}
		add(u, actStop, reason, nil)
	}
	for _, u := range startOrder(s) {
		n := needs[u]
		known, active := running(u)
		switch {
		case known && !active:
			reason := "not running"
			var files []string
			if n != nil {
				reason += "; " + strings.Join(n.reasons, "; ")
				files = n.files
			}
			add(u, actStart, reason, files)
		case n != nil && n.restart:
			add(u, actRestart, strings.Join(n.reasons, "; "), n.files)
		case n != nil && n.reload:
			if known && !in.Status[u].CanReload {
				add(u, actRestart, strings.Join(n.reasons, "; ")+" (it cannot reload)", n.files)
				continue
			}
			add(u, actReload, strings.Join(n.reasons, "; "), n.files)
		case known:
			add(u, actNone, "nothing it reads changed: keeps running", nil)
		default:
			add(u, actStart, "started if it isn't running", nil)
		}
	}
	return out
}

// PlanSummary says in one line what a plan restarts, reloads, starts and
// stops; empty when it touches nothing.
func PlanSummary(plan []ServiceAction) string {
	by := map[string][]string{}
	for _, a := range plan {
		by[a.Action] = append(by[a.Action], a.Name)
	}
	var parts []string
	for _, x := range []struct{ action, verb string }{{actRestart, "restarts"}, {actReload, "reloads"}, {actStart, "starts"}, {actStop, "stops"}} {
		if len(by[x.action]) > 0 {
			parts = append(parts, x.verb+" "+strings.Join(by[x.action], ", "))
		}
	}
	return strings.Join(parts, "; ")
}

// kamailioSettle is how long a Kamailio CSCF runs before a deployment
// stops or restarts it: stopped within about 1.5 s of its start, Kamailio
// can hang in its shutdown until systemd kills it.
const kamailioSettle = 10 * time.Second

// settleWait sleeps for d unless ctx ends first (a variable for tests).
var settleWait = func(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// settleKamailio waits, before a stop or restart, until a Kamailio CSCF
// that is starting or just started has run for kamailioSettle (at most
// about 40 s). Other units, and units it can't read, go ahead at once.
func (p *Provisioner) settleKamailio(ctx context.Context, unit string) {
	if !strings.HasPrefix(unit, "kamailio-") {
		return
	}
	deadline := time.Now().Add(kamailioSettle + 30*time.Second)
	logged := false
	for time.Now().Before(deadline) {
		st, err := p.agent.Units(ctx, []string{unit})
		if err != nil || len(st) == 0 {
			return
		}
		var wait time.Duration
		switch st[0].ActiveState {
		case "activating", "reloading":
			wait = time.Second
		case "active":
			if !st[0].ActiveSince.IsZero() {
				wait = min(kamailioSettle-time.Since(st[0].ActiveSince), kamailioSettle)
			}
		}
		if wait <= 0 {
			return
		}
		if !logged {
			jobs.From(ctx).Infof("%s started moments ago: waiting until it has run for %s before stopping it", unit, kamailioSettle)
			logged = true
		}
		if settleWait(ctx, min(wait, time.Second)) != nil {
			return
		}
	}
}

// runPlan carries out the plan's actions in order, enabling every service
// the site runs, and returns the actions it carried out (a failed one
// included: it may have half happened). Each restart and stop of a CSCF
// waits for it to settle first.
func (p *Provisioner) runPlan(sc *jobs.StepContext, plan []ServiceAction) ([]ServiceAction, error) {
	tc := jobs.Tolerant(sc)
	var done []ServiceAction
	var detail []string
	for _, a := range plan {
		switch a.Action {
		case actStop:
			// Units that aren't installed are fine.
			detail = append(detail, "stop "+a.Unit)
			sc.Detail(strings.Join(detail, "; "))
			p.settleKamailio(sc, a.Unit)
			_, _ = p.agent.UnitAction(tc, a.Unit, "disable")
			_, _ = p.agent.UnitAction(tc, a.Unit, "stop")
			done = append(done, a)
			continue
		case actNone:
			sc.Log.Debug(a.Unit + ": " + a.Reason)
		}
		if a.Unit != resolvedUnit {
			if _, err := p.agent.UnitAction(sc, a.Unit, "enable"); err != nil {
				return done, fmt.Errorf("enable %s: %w", a.Unit, err)
			}
		}
		if a.Action == actNone {
			continue
		}
		detail = append(detail, a.Action+" "+a.Unit+" ("+a.Reason+")")
		sc.Detail(strings.Join(detail, "; "))
		if a.Action == actRestart {
			p.settleKamailio(sc, a.Unit)
		}
		done = append(done, a)
		res, err := p.agent.UnitAction(sc, a.Unit, a.Action)
		if err != nil {
			return done, fmt.Errorf("%s %s: %w", a.Action, a.Unit, err)
		}
		if res.Result != "done" {
			return done, fmt.Errorf("%s %s: %s", a.Action, a.Unit, res.Result)
		}
	}
	return done, nil
}

// unitStates reads the state of the units; nil when the agent can't say.
func (p *Provisioner) unitStates(ctx context.Context, units []string) map[string]agentapi.UnitStatus {
	st, err := p.agent.Units(ctx, units)
	if err != nil {
		return nil
	}
	out := make(map[string]agentapi.UnitStatus, len(st))
	for _, u := range st {
		if u.LoadState == "not-found" {
			continue
		}
		out[u.Name] = u
	}
	return out
}

// planUnits are the units a plan for s may touch.
func planUnits(s Site) []string {
	us := append([]string{}, startOrder(s)...)
	if !s.Metrics.Enabled {
		us = append(us, MonitoringUnits...)
	}
	if !s.PSTN.Enabled {
		us = append(us, AsteriskUnit)
	}
	if !s.SMSC.Builtin() {
		us = append(us, SMSCUnit)
	}
	if !s.MMTel.Enabled {
		us = append(us, MMTelUnits...)
	}
	if !focusOn(s) {
		us = append(us, ConferenceUnit)
	}
	if !VoicemailOn(s) {
		us = append(us, VoicemailUnit)
	}
	if !s.CHFGateway() {
		us = append(us, CHFGWUnit)
	}
	if !s.MMS.Enabled {
		us = append(us, MMSUnits...)
	}
	return us
}

// onlyChargingNames reports whether a zone or hosts file changed only in
// the records of the charging peers (marked chargingMark), of MMS (marked
// mmsMark) and the zone's serial (and the markers of EasyIMS's block in
// /etc/hosts, which come and go with its lines). Only the S-CSCF's
// Diameter stack looks the charging names up, when it connects, and every
// charging change restarts it anyway; only phones look the MMS name up:
// the other services keep running.
// pjsipTransportsChanged reports whether the type=transport sections of two
// pjsip.conf versions differ (one added, removed or with other settings).
// Asterisk creates transports at start; a reload neither closes a removed
// transport's socket nor rebinds a changed one. An unknown old version
// counts as a change when the new one has transports.
func pjsipTransportsChanged(old, cur string) bool {
	a, b := pjsipTransports(old), pjsipTransports(cur)
	if len(a) != len(b) {
		return true
	}
	for name, settings := range b {
		if prev, ok := a[name]; !ok || !slices.Equal(prev, settings) {
			return true
		}
	}
	return false
}

// pjsipTransports returns each type=transport section of a pjsip.conf as
// its sorted "key=value" lines, comments and blank lines left out.
func pjsipTransports(conf string) map[string][]string {
	sections := map[string][]string{}
	var order []string
	name := ""
	for _, line := range strings.Split(conf, "\n") {
		if i := strings.IndexByte(line, ';'); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "["):
			end := strings.IndexByte(line, ']')
			if end < 0 {
				name = ""
				continue
			}
			name = strings.TrimSpace(line[1:end])
			if _, ok := sections[name]; !ok {
				order = append(order, name)
				sections[name] = []string{}
			}
		case name != "":
			k, v, _ := strings.Cut(line, "=")
			k = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(k), ">"))
			sections[name] = append(sections[name], k+"="+strings.TrimSpace(v))
		}
	}
	out := map[string][]string{}
	for _, n := range order {
		if slices.Contains(sections[n], "type=transport") {
			s := slices.Clone(sections[n])
			slices.Sort(s)
			out[n] = s
		}
	}
	return out
}

func onlyChargingNames(old, cur string) bool {
	if old == "" || cur == "" {
		return false
	}
	strip := func(c string) []string {
		var out []string
		for _, l := range strings.Split(c, "\n") {
			t := strings.TrimSpace(l)
			if strings.HasSuffix(t, serialMarker) || strings.HasSuffix(t, "; "+chargingMark) || strings.HasSuffix(t, "# "+chargingMark) ||
				strings.HasSuffix(t, "; "+mmsMark) || strings.HasSuffix(t, "# "+mmsMark) ||
				t == HostsBegin || t == HostsEnd || t == "" {
				continue
			}
			out = append(out, l)
		}
		return out
	}
	return slices.Equal(strip(old), strip(cur))
}
