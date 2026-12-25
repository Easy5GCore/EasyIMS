package ims

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/jobs"
)

// planSite is a site with the PSTN gateway, MMTel and monitoring on.
func planSite() Site {
	s := testSite()
	s.PSTN.Enabled = true
	s.Metrics.Enabled = true
	s.MMTel.Enabled = true
	s.MMTel.Ut.Enabled = true
	s.MMTel.Conference.Enabled = true
	s.Normalize()
	return s
}

// planFor plans a deployment of s that changes the given paths, with every
// service of s running.
func planFor(t *testing.T, s Site, changed ...string) map[string]ServiceAction {
	t.Helper()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	in := planInput{Site: s, Changed: map[string]bool{}, Status: map[string]agentapi.UnitStatus{}}
	for _, f := range files {
		in.Files = append(in.Files, planFile{Path: f.Path, Component: f.Component})
	}
	in.Files = append(in.Files, planFile{Path: "/etc/hosts", Component: "hosts"})
	for _, p := range changed {
		in.Changed[p] = true
	}
	for _, u := range planUnits(s) {
		in.Status[u] = agentapi.UnitStatus{Name: u, ActiveState: "active", CanReload: u == AsteriskUnit || u == "named.service" || u == "prometheus.service"}
	}
	if !s.CHFGateway() {
		// Charging (CHF mode) is off: its gateway doesn't run.
		in.Status[CHFGWUnit] = agentapi.UnitStatus{Name: CHFGWUnit, ActiveState: "inactive"}
		mmsInactive(in.Status)
	}
	if !s.MMS.Enabled {
		mmsInactive(in.Status)
	}
	if !VoicemailOn(s) {
		// Voicemail is off: its instance doesn't run.
		in.Status[VoicemailUnit] = agentapi.UnitStatus{Name: VoicemailUnit, ActiveState: "inactive"}
	}
	out := map[string]ServiceAction{}
	for _, a := range planServices(in) {
		out[a.Unit] = a
	}
	return out
}

func actionsOf(plan map[string]ServiceAction, action string) []string {
	var out []string
	for u, a := range plan {
		if a.Action == action {
			out = append(out, u)
		}
	}
	slices.Sort(out)
	return out
}

func TestPlanNothingChanged(t *testing.T) {
	plan := planFor(t, planSite())
	for u, a := range plan {
		if a.Action != actNone {
			t.Errorf("%s: %s (%s), want none", u, a.Action, a.Reason)
		}
	}
	if len(plan) != len(startOrder(planSite())) {
		t.Errorf("plan has %d services, want %d", len(plan), len(startOrder(planSite())))
	}
	var list []ServiceAction
	for _, a := range plan {
		list = append(list, a)
	}
	if sum := PlanSummary(list); sum != "" {
		t.Errorf("summary %q, want empty", sum)
	}
}

// Removing the zone file of a zone BIND no longer serves restarts nothing.
func TestPlanRemovedZoneFile(t *testing.T) {
	s := planSite()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	old := zonePath("old.example.org")
	in := planInput{Site: s, Changed: map[string]bool{old: true}, Status: map[string]agentapi.UnitStatus{}}
	for _, f := range files {
		in.Files = append(in.Files, planFile{Path: f.Path, Component: f.Component})
	}
	in.Files = append(in.Files, planFile{Path: old, Component: dnsComponentName, Delete: true})
	for _, u := range planUnits(s) {
		in.Status[u] = agentapi.UnitStatus{Name: u, ActiveState: "active", CanReload: u == "named.service"}
	}
	if !s.CHFGateway() {
		// Charging (CHF mode) is off: its gateway doesn't run.
		in.Status[CHFGWUnit] = agentapi.UnitStatus{Name: CHFGWUnit, ActiveState: "inactive"}
		mmsInactive(in.Status)
		// Voicemail is off: its instance doesn't run.
		in.Status[VoicemailUnit] = agentapi.UnitStatus{Name: VoicemailUnit, ActiveState: "inactive"}
	}
	for _, a := range planServices(in) {
		if a.Action != actNone {
			t.Errorf("%s: %s (%s)", a.Unit, a.Action, a.Reason)
		}
	}
}

// A rebuild of EasyIMS's own Kamailio modules restarts the running CSCFs
// that loaded the replaced ones, and nothing else.
func TestPlanRebuiltModules(t *testing.T) {
	s := planSite()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	in := planInput{Site: s, Changed: map[string]bool{}, Status: map[string]agentapi.UnitStatus{}}
	for _, f := range files {
		in.Files = append(in.Files, planFile{Path: f.Path, Component: f.Component})
	}
	for _, u := range planUnits(s) {
		in.Status[u] = agentapi.UnitStatus{Name: u, ActiveState: "active"}
	}
	// Charging is off: its gateway doesn't run.
	in.Status[CHFGWUnit] = agentapi.UnitStatus{Name: CHFGWUnit, ActiveState: "inactive"}
	mmsInactive(in.Status)
	// Voicemail is off: its instance doesn't run.
	in.Status[VoicemailUnit] = agentapi.UnitStatus{Name: VoicemailUnit, ActiveState: "inactive"}
	in.Status["kamailio-scscf.service"] = agentapi.UnitStatus{Name: "kamailio-scscf.service", ActiveState: "active",
		ReplacedModules: []string{"ims_usrloc_scscf.so"}}
	in.Status["kamailio-pcscf.service"] = agentapi.UnitStatus{Name: "kamailio-pcscf.service", ActiveState: "active",
		ReplacedModules: []string{"cdp.so", "ims_ipsec_pcscf.so"}}
	// Not running: started anyway, not restarted.
	in.Status["kamailio-icscf.service"] = agentapi.UnitStatus{Name: "kamailio-icscf.service", ActiveState: "inactive",
		ReplacedModules: []string{"cdp.so"}}
	plan := map[string]ServiceAction{}
	for _, a := range planServices(in) {
		plan[a.Unit] = a
	}
	if got := actionsOf(plan, actRestart); !slices.Equal(got, []string{"kamailio-pcscf.service", "kamailio-scscf.service"}) {
		t.Fatalf("restarts %v", got)
	}
	if r := plan["kamailio-pcscf.service"].Reason; !strings.Contains(r, "cdp.so, ims_ipsec_pcscf.so") || !strings.Contains(r, "rebuilt") {
		t.Errorf("P-CSCF reason %q", r)
	}
	if a := plan["kamailio-icscf.service"]; a.Action != actStart {
		t.Errorf("I-CSCF: %s (%s)", a.Action, a.Reason)
	}
	if got := actionsOf(plan, actNone); len(got) != len(startOrder(s))-3 {
		t.Errorf("unchanged services %v", got)
	}
}

func TestPlanOnlyWhatChanged(t *testing.T) {
	s := planSite()
	cases := []struct {
		name            string
		changed         []string
		restart, reload []string
	}{
		{"PSTN dialplan", []string{asteriskDir + "extensions.conf"}, nil, []string{AsteriskUnit}},
		{"PSTN modules", []string{asteriskDir + "modules.conf", asteriskDir + "pjsip.conf"}, []string{AsteriskUnit}, nil},
		{"SMSC", []string{SMSCConfig}, []string{SMSCUnit}, nil},
		{"SMSC unit file", []string{smscUnitFile}, []string{SMSCUnit}, nil},
		{"P-CSCF", []string{"/etc/kamailio_pcscf/pcscf.cfg"}, []string{"kamailio-pcscf.service"}, nil},
		{"S-CSCF unit file", []string{"/etc/systemd/system/kamailio-scscf.service"}, []string{"kamailio-scscf.service"}, nil},
		{"pyHSS", []string{"/etc/pyhss/config.yaml"}, []string{"pyhss-api.service", "pyhss-diameter.service", "pyhss-hss.service", "pyhss-metric.service"}, nil},
		{"pyHSS unit", []string{"/etc/systemd/system/pyhss-api.service"}, []string{"pyhss-api.service"}, nil},
		// The S-CSCF deactivates the registrations as it stops and drops the
		// profiles it stored as it starts (scscf-profile-reset).
		{"default iFC", []string{defaultIFCFile}, []string{"kamailio-scscf.service", "pyhss-api.service", "pyhss-diameter.service", "pyhss-hss.service", "pyhss-metric.service"}, nil},
		{"rtpengine", []string{"/etc/rtpengine/rtpengine.conf"}, []string{"rtpengine-daemon.service"}, nil},
		{"MariaDB limit", []string{"/etc/mysql/mariadb.conf.d/90-easyims.cnf"}, nil, nil},
		{"Prometheus", []string{"/etc/prometheus/prometheus.yml"}, nil, []string{"prometheus.service"}},
		{"exporter", []string{"/etc/default/prometheus-node-exporter"}, []string{"prometheus-node-exporter.service"}, nil},
		{"dashboards", []string{"/etc/grafana/dashboards/easyims/ims-cscf.json"}, nil, nil},
		{"Grafana", []string{"/etc/grafana/grafana.ini"}, []string{"grafana-server.service"}, nil},
		{"BIND options", []string{BindOptionsPath}, nil, []string{"named.service"}},
		{"zone", []string{zonePath(s.Domain)}, append(cscfSorted(), TASUnit), []string{AsteriskUnit, "named.service"}},
		{"/etc/hosts", []string{"/etc/hosts"}, append(cscfSorted(), TASUnit), []string{AsteriskUnit}},
		{"TAS", []string{"/etc/kamailio_tas/tas.cfg"}, []string{TASUnit}, nil},
		{"easyims-mmtel", []string{mmtelConfig}, []string{MMTelUnit}, nil},
		{"conference focus", []string{conferenceDir + "pjsip.conf"}, []string{ConferenceUnit}, nil},
	}
	for _, c := range cases {
		plan := planFor(t, s, c.changed...)
		if got := actionsOf(plan, actRestart); !slices.Equal(got, sorted(c.restart)) {
			t.Errorf("%s: restarts %v, want %v", c.name, got, sorted(c.restart))
		}
		if got := actionsOf(plan, actReload); !slices.Equal(got, sorted(c.reload)) {
			t.Errorf("%s: reloads %v, want %v", c.name, got, sorted(c.reload))
		}
		for _, u := range c.restart {
			if len(plan[u].Files) == 0 || plan[u].Reason == "" {
				t.Errorf("%s: %s has no files or reason: %+v", c.name, u, plan[u])
			}
		}
	}
}

func cscfSorted() []string { return sorted(cscfUnits) }

func sorted(in []string) []string {
	out := append([]string(nil), in...)
	slices.Sort(out)
	if out == nil {
		return nil
	}
	return out
}

func TestPlanStatesAndSwitches(t *testing.T) {
	s := planSite()
	files, _ := Render(s)
	in := planInput{Site: s, Changed: map[string]bool{}, Status: map[string]agentapi.UnitStatus{}}
	for _, f := range files {
		in.Files = append(in.Files, planFile{Path: f.Path, Component: f.Component})
	}
	for _, u := range planUnits(s) {
		in.Status[u] = agentapi.UnitStatus{Name: u, ActiveState: "active"}
	}
	// Charging is off: its gateway doesn't run.
	in.Status[CHFGWUnit] = agentapi.UnitStatus{Name: CHFGWUnit, ActiveState: "inactive"}
	mmsInactive(in.Status)
	// Voicemail is off: its instance doesn't run.
	in.Status[VoicemailUnit] = agentapi.UnitStatus{Name: VoicemailUnit, ActiveState: "inactive"}
	// Not running: started; a reload of a service that can't reload is a
	// restart; a database that got tables restarts its CSCF.
	in.Status["pyhss-api.service"] = agentapi.UnitStatus{Name: "pyhss-api.service", ActiveState: "failed"}
	in.Changed["/etc/prometheus/prometheus.yml"] = true
	in.DB = map[string]string{"icscf": "its database was filled in"}
	plan := map[string]ServiceAction{}
	for _, a := range planServices(in) {
		plan[a.Unit] = a
	}
	if a := plan["pyhss-api.service"]; a.Action != actStart {
		t.Errorf("failed unit: %+v", a)
	}
	if a := plan["prometheus.service"]; a.Action != actRestart || !strings.Contains(a.Reason, "cannot reload") {
		t.Errorf("prometheus without reload: %+v", a)
	}
	if a := plan["kamailio-icscf.service"]; a.Action != actRestart || a.Reason != "its database was filled in" {
		t.Errorf("I-CSCF after seeding: %+v", a)
	}

	// Monitoring and the gateway off: their running services stop, the
	// ones that don't run are left out.
	s.Metrics.Enabled, s.PSTN.Enabled = false, false
	in = planInput{Site: s, Changed: map[string]bool{}, Status: map[string]agentapi.UnitStatus{
		"prometheus.service": {Name: "prometheus.service", ActiveState: "active"},
		AsteriskUnit:         {Name: AsteriskUnit, ActiveState: "active"},
	}}
	var stops []string
	for _, a := range planServices(in) {
		if a.Action == actStop {
			stops = append(stops, a.Unit)
		}
	}
	if !slices.Equal(stops, []string{"prometheus.service", AsteriskUnit}) {
		t.Errorf("stops %v", stops)
	}

	// SMS to an external SMSC: the built-in one stops.
	s.SMSC.Mode = SMSCModeExternal
	in = planInput{Site: s, Changed: map[string]bool{}, Status: map[string]agentapi.UnitStatus{
		SMSCUnit: {Name: SMSCUnit, ActiveState: "active"},
	}}
	stops = nil
	for _, a := range planServices(in) {
		if a.Action == actStop {
			stops = append(stops, a.Unit+": "+a.Reason)
		}
	}
	if !slices.Equal(stops, []string{SMSCUnit + ": SMS goes to an external SMSC"}) {
		t.Errorf("SMSC external: stops %v", stops)
	}
	// MMTel off: the TAS and easyims-mmtel stop, nothing else restarts.
	s = planSite()
	s.MMTel.Enabled = false
	in = planInput{Site: s, Changed: map[string]bool{}, Status: map[string]agentapi.UnitStatus{}}
	for _, u := range planUnits(s) {
		in.Status[u] = agentapi.UnitStatus{Name: u, ActiveState: "active"}
	}
	// Charging is off: its gateway doesn't run.
	in.Status[CHFGWUnit] = agentapi.UnitStatus{Name: CHFGWUnit, ActiveState: "inactive"}
	mmsInactive(in.Status)
	// Voicemail is off: its instance doesn't run.
	in.Status[VoicemailUnit] = agentapi.UnitStatus{Name: VoicemailUnit, ActiveState: "inactive"}
	stops = nil
	for _, a := range planServices(in) {
		switch a.Action {
		case actStop:
			stops = append(stops, a.Unit)
			if a.Reason != "MMTel is off" {
				t.Errorf("stop reason %q", a.Reason)
			}
		case actNone:
		default:
			t.Errorf("MMTel off: %+v", a)
		}
	}
	if !slices.Equal(sorted(stops), sorted(append([]string{ConferenceUnit}, MMTelUnits...))) {
		t.Errorf("MMTel off stops %v", stops)
	}

	// Conferences off: only the focus stops.
	s = planSite()
	s.MMTel.Conference.Enabled = false
	in = planInput{Site: s, Changed: map[string]bool{}, Status: map[string]agentapi.UnitStatus{}}
	for _, u := range planUnits(s) {
		in.Status[u] = agentapi.UnitStatus{Name: u, ActiveState: "active"}
	}
	// Charging is off: its gateway doesn't run.
	in.Status[CHFGWUnit] = agentapi.UnitStatus{Name: CHFGWUnit, ActiveState: "inactive"}
	mmsInactive(in.Status)
	// Voicemail is off: its instance doesn't run.
	in.Status[VoicemailUnit] = agentapi.UnitStatus{Name: VoicemailUnit, ActiveState: "inactive"}
	stops = nil
	for _, a := range planServices(in) {
		switch a.Action {
		case actStop:
			stops = append(stops, a.Unit)
			if a.Reason != "conferences are off" {
				t.Errorf("stop reason %q", a.Reason)
			}
		case actNone:
		default:
			t.Errorf("conferences off: %+v", a)
		}
	}
	if !slices.Equal(stops, []string{ConferenceUnit}) {
		t.Errorf("conferences off stops %v", stops)
	}

	// Unknown states: start, which leaves a running service alone.
	in = planInput{Site: s, Changed: map[string]bool{}}
	for _, a := range planServices(in) {
		if a.Action != actStart && a.Action != actStop {
			t.Errorf("unknown state: %+v", a)
		}
	}
}

// fakeUnitAgent answers unit queries and records unit actions.
type fakeUnitAgent struct {
	Agent
	states  map[string]agentapi.UnitStatus
	actions []string
}

func (f *fakeUnitAgent) Units(_ context.Context, names []string) ([]agentapi.UnitStatus, error) {
	var out []agentapi.UnitStatus
	for _, n := range names {
		st, ok := f.states[n]
		if !ok {
			st = agentapi.UnitStatus{Name: n, ActiveState: "active", UnitFileState: "enabled", CanReload: true}
		}
		out = append(out, st)
	}
	return out, nil
}

func (f *fakeUnitAgent) UnitAction(_ context.Context, unit, action string) (*agentapi.UnitActionResponse, error) {
	f.actions = append(f.actions, action+" "+unit)
	return &agentapi.UnitActionResponse{Result: "done"}, nil
}

func stepCtx() *jobs.StepContext {
	return &jobs.StepContext{Context: context.Background(), Detail: func(string) {}, Values: map[string]any{}}
}

func TestSettleKamailio(t *testing.T) {
	var waited time.Duration
	old := settleWait
	settleWait = func(_ context.Context, d time.Duration) error { waited += d; return nil }
	defer func() { settleWait = old }()

	f := &fakeUnitAgent{states: map[string]agentapi.UnitStatus{
		"kamailio-pcscf.service":   {Name: "kamailio-pcscf.service", ActiveState: "active", ActiveSince: time.Now().Add(-2 * time.Second)},
		"kamailio-icscf.service":   {Name: "kamailio-icscf.service", ActiveState: "active", ActiveSince: time.Now().Add(-time.Minute)},
		"rtpengine-daemon.service": {Name: "rtpengine-daemon.service", ActiveState: "active", ActiveSince: time.Now()},
	}}
	p := &Provisioner{agent: f}
	p.settleKamailio(context.Background(), "kamailio-icscf.service")
	p.settleKamailio(context.Background(), "rtpengine-daemon.service")
	if waited != 0 {
		t.Fatalf("waited %s for settled or non-Kamailio units", waited)
	}
	// The fake clock doesn't move, so the wait is bounded by the deadline
	// check; time it from the waits asked for instead: the first is under
	// a second, each the rest of the settle time capped at a second.
	settleWait = func(_ context.Context, d time.Duration) error {
		waited += d
		if waited >= 8*time.Second {
			st := f.states["kamailio-pcscf.service"]
			st.ActiveSince = time.Now().Add(-kamailioSettle)
			f.states["kamailio-pcscf.service"] = st
		}
		return nil
	}
	p.settleKamailio(context.Background(), "kamailio-pcscf.service")
	if waited < 7*time.Second || waited > 9*time.Second {
		t.Errorf("waited %s for a P-CSCF started 2 s ago, want about 8 s", waited)
	}
}

func TestRunPlanAndRestoreUnits(t *testing.T) {
	old := settleWait
	settleWait = func(context.Context, time.Duration) error { return nil }
	defer func() { settleWait = old }()

	s := planSite()
	f := &fakeUnitAgent{states: map[string]agentapi.UnitStatus{}}
	p := &Provisioner{agent: f}
	plan := planFor(t, s, asteriskDir+"extensions.conf")
	var list []ServiceAction
	for _, u := range startOrder(s) {
		list = append(list, plan[u])
	}
	done, err := p.runPlan(stepCtx(), list)
	if err != nil {
		t.Fatal(err)
	}
	var acted []string
	for _, a := range f.actions {
		if !strings.HasPrefix(a, "enable ") {
			acted = append(acted, a)
		}
	}
	if !slices.Equal(acted, []string{"reload " + AsteriskUnit}) || len(done) != 1 {
		t.Errorf("a PSTN-only change did %v (done %+v)", acted, done)
	}

	// A rollback that restores only the P-CSCF's files restarts only the
	// P-CSCF; the other services that ran are started (no-ops).
	v := &SiteVersion{Site: s}
	files, _ := Render(s)
	for _, fl := range files {
		v.Files = append(v.Files, VersionFile{Path: fl.Path, Component: fl.Component, Exists: true})
	}
	for _, u := range startOrder(s) {
		v.Units = append(v.Units, VersionUnit{Name: u, Active: true, FileState: "enabled"})
	}
	f.actions = nil
	if err := p.restoreUnits(stepCtx(), v, map[string]bool{"/etc/kamailio_pcscf/kamailio_pcscf.cfg": true}); err != nil {
		t.Fatal(err)
	}
	var restarts, starts []string
	for _, a := range f.actions {
		switch {
		case strings.HasPrefix(a, "restart "):
			restarts = append(restarts, strings.TrimPrefix(a, "restart "))
		case strings.HasPrefix(a, "start "):
			starts = append(starts, strings.TrimPrefix(a, "start "))
		}
	}
	if !slices.Equal(restarts, []string{"kamailio-pcscf.service"}) {
		t.Errorf("restore restarted %v", restarts)
	}
	if len(starts) != len(startOrder(s))-1 {
		t.Errorf("restore started %v", starts)
	}
}

func TestPJSIPTransportsChanged(t *testing.T) {
	base := "[global]\ntype=global\n\n; Trunk transport 192.0.2.1:5080 (udp).\n[trunk-udp]\ntype=transport\nprotocol=udp\nbind=192.0.2.1:5080\n\n[carrier]\ntype=endpoint\ncontext=from-carrier\n"
	cases := []struct {
		name     string
		old, cur string
		want     bool
	}{
		{"same", base, base, false},
		{"endpoint only", base, strings.Replace(base, "context=from-carrier", "context=other", 1), false},
		{"comments and spacing", base, strings.Replace(base, "bind=192.0.2.1:5080", "bind = 192.0.2.1:5080 ; moved later", 1), false},
		{"bind moved", base, strings.Replace(base, "192.0.2.1:5080", "198.51.100.7:5080", 2), true},
		{"transport added", base, base + "\n[trunk-tcp]\ntype=transport\nprotocol=tcp\nbind=192.0.2.1:5080\n", true},
		{"transport removed", base, "[global]\ntype=global\n", true},
		{"old unknown", "", base, true},
		{"no transports either side", "[global]\ntype=global\n", "[global]\ntype=global\nuser_agent=x\n", false},
	}
	for _, c := range cases {
		if got := pjsipTransportsChanged(c.old, c.cur); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// A trunk moved to another address changes a pjsip.conf transport: the
// gateway restarts (a reload would keep the old socket open), while other
// pjsip.conf edits still reload it.
func TestPlanAsteriskTransportRestart(t *testing.T) {
	s := planSite()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	pj := asteriskDir + "pjsip.conf"
	cur := ""
	in := planInput{Site: s, Changed: map[string]bool{pj: true}, Status: map[string]agentapi.UnitStatus{}, Old: map[string]string{}}
	for _, f := range files {
		in.Files = append(in.Files, planFile{Path: f.Path, Component: f.Component, Content: f.Content})
		if f.Path == pj {
			cur = f.Content
		}
	}
	if !strings.Contains(cur, "type=transport") {
		t.Fatal("the test site renders no pjsip.conf transport")
	}
	for _, u := range planUnits(s) {
		in.Status[u] = agentapi.UnitStatus{Name: u, ActiveState: "active", CanReload: u == AsteriskUnit || u == "named.service" || u == "prometheus.service"}
	}
	plan := func(old string) ServiceAction {
		in.Old[pj] = old
		for _, a := range planServices(in) {
			if a.Unit == AsteriskUnit {
				return a
			}
		}
		t.Fatal("no action for the gateway")
		return ServiceAction{}
	}
	// Same transports, other settings: reload.
	if a := plan(cur + "\n; an edit outside the transports\n"); a.Action != actReload {
		t.Errorf("unchanged transports: %s, want reload", a.Action)
	}
	// A transport's bind address changed: restart, with the reason.
	if !strings.Contains(cur, "\nbind=") {
		t.Fatal("the test site's transports have no bind line")
	}
	moved := strings.Replace(cur, "\nbind=", "\nbind=203.0.113.9:5999\n;bind=", 1)
	if a := plan(moved); a.Action != actRestart || !strings.Contains(a.Reason, "SIP transport changed") {
		t.Errorf("moved transport: %s (%q), want restart for the transport", a.Action, a.Reason)
	}
}

// mmsInactive marks MMS's units stopped (MMS is off in these sites).
func mmsInactive(st map[string]agentapi.UnitStatus) {
	for _, u := range MMSUnits {
		st[u] = agentapi.UnitStatus{Name: u, ActiveState: "inactive"}
	}
}

// planHandover plans a deployment of cur that changes the hosts file and
// the zone file, as a DNS handover does, with old the site in force.
func planHandover(t *testing.T, old *Site, cur Site) map[string]ServiceAction {
	t.Helper()
	files, err := Render(cur)
	if err != nil {
		t.Fatal(err)
	}
	in := planInput{Site: cur, OldSite: old, Changed: map[string]bool{}, Status: map[string]agentapi.UnitStatus{}, Old: map[string]string{}}
	for _, f := range files {
		in.Files = append(in.Files, planFile{Path: f.Path, Component: f.Component, Content: f.Content})
	}
	in.Files = append(in.Files, planFile{Path: "/etc/hosts", Component: "hosts", Content: "198.51.100.1 changed.example\n"})
	in.Old["/etc/hosts"] = "198.51.100.1 before.example\n"
	in.Changed["/etc/hosts"] = true
	for _, u := range planUnits(cur) {
		in.Status[u] = agentapi.UnitStatus{Name: u, ActiveState: "active", CanReload: u == AsteriskUnit || u == "named.service"}
	}
	out := map[string]ServiceAction{}
	for _, a := range planServices(in) {
		out[a.Unit] = a
	}
	return out
}

func TestPlanNamesUnchangedBySwitchOfServer(t *testing.T) {
	old := planSite()
	cur := old
	cur.DNS.Mode = "easydns"
	cur.DNS.Servers = []string{"192.0.2.53", "192.0.2.54"}
	cur.Normalize()
	for _, a := range planHandover(t, &old, cur) {
		if a.Action == actNone {
			continue
		}
		if strings.HasPrefix(a.Unit, "kamailio-") || a.Unit == TASUnit || a.Unit == AsteriskUnit {
			t.Errorf("%s: %s (%s) although every name answers the same address", a.Unit, a.Action, a.Reason)
		}
	}
	// And back.
	for _, a := range planHandover(t, &cur, old) {
		if a.Action != actNone && (strings.HasPrefix(a.Unit, "kamailio-") || a.Unit == TASUnit || a.Unit == AsteriskUnit) {
			t.Errorf("revert: %s: %s", a.Unit, a.Action)
		}
	}
}

func TestPlanNamesChangedRestartsCSCFs(t *testing.T) {
	old := planSite()
	cur := old
	cur.PCSCF.IP = "192.0.2.77"
	cur.Normalize()
	plan := planHandover(t, &old, cur)
	for _, u := range cscfUnits {
		if plan[u].Action != actRestart {
			t.Errorf("%s: %q after an address change, want restart", u, plan[u].Action)
		}
	}
	// Unknown previous site: the safe restart.
	if planHandover(t, nil, old)["kamailio-icscf.service"].Action != actRestart {
		t.Error("no previous site known: want restart")
	}
}

func TestRunPlanDetailNamesEveryUnit(t *testing.T) {
	old := settleWait
	settleWait = func(context.Context, time.Duration) error { return nil }
	defer func() { settleWait = old }()
	f := &fakeUnitAgent{states: map[string]agentapi.UnitStatus{}}
	p := &Provisioner{agent: f}
	var last string
	sc := stepCtx()
	sc.Detail = func(s string) { last = s }
	list := []ServiceAction{
		{Unit: "kamailio-pcscf.service", Action: actRestart, Reason: "host names changed"},
		{Unit: "kamailio-icscf.service", Action: actRestart, Reason: "host names changed"},
		{Unit: AsteriskUnit, Action: actReload, Reason: "host names changed"},
	}
	if _, err := p.runPlan(sc, list); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"kamailio-pcscf.service", "kamailio-icscf.service", AsteriskUnit} {
		if !strings.Contains(last, u) {
			t.Errorf("step detail %q lacks %s", last, u)
		}
	}
}
