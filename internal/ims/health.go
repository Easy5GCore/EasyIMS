package ims

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/mmtel/daemon"
	"github.com/paulmataruso/easyims/internal/sms"
)

// HealthAgent is what health checks need from the agent.
type HealthAgent interface {
	Units(ctx context.Context, names []string) ([]agentapi.UnitStatus, error)
	KamailioRPC(ctx context.Context, role, method string, params ...any) (json.RawMessage, error)
	Rtpengine(ctx context.Context, command string) (json.RawMessage, error)
	Asterisk(ctx context.Context, command, arg string) (string, error)
}

// Health is the live state of every IMS function.
type Health struct {
	CheckedAt time.Time      `json:"checked_at"`
	Deployed  bool           `json:"deployed"`
	Functions []NFHealth     `json:"functions"`
	Peers     []DiameterPeer `json:"peers"`
	// HTTPPeers are the peers reached over HTTP (N5 to the SCP); empty
	// when N5 is off.
	HTTPPeers []HTTPPeer  `json:"http_peers"`
	DNS       []NameCheck `json:"dns"`
	// WiFi is Wi-Fi calling (ADR-0028): UEs by access, refused Wi-Fi
	// registrations and the optional ePDG check.
	WiFi WiFiHealth `json:"wifi"`
	// Host is the host card: load, memory, disks, kernel and chrony.
	Host HostDetail `json:"host"`
	// Watchdog is self-recovery (ADR-0043): the switches, each service's
	// state and the log of what it recovered. Absent when the agent can't say.
	Watchdog *agentapi.WatchdogState `json:"watchdog,omitempty" required:"false"`
	// HostGuard is what changed on the host underneath EasyIMS (ADR-0043).
	HostGuard *agentapi.HostGuardState `json:"host_guard,omitempty" required:"false"`
}

// SelfCareAgent is what the self-recovery and host-guard parts of Health
// need from the agent; the agent client has it.
type SelfCareAgent interface {
	Watchdog(ctx context.Context) (*agentapi.WatchdogState, error)
	HostGuard(ctx context.Context) (*agentapi.HostGuardState, error)
}

// WiFiHealth is the Wi-Fi calling part of Health.
type WiFiHealth struct {
	Access *AccessState `json:"access"`
	// EPDG is the ePDG check; absent when it is off (Wi-Fi Calling page → ePDG check).
	EPDG *EPDGProbeResult `json:"epdg,omitempty" required:"false"`
}

// NFHealth is one network function.
type NFHealth struct {
	Key       string      `json:"key"`
	Name      string      `json:"name"`
	Component string      `json:"component"`
	FQDN      string      `json:"fqdn,omitempty" required:"false"`
	Status    string      `json:"status" enum:"ok,warn,down,off"`
	Units     []UnitBrief `json:"units"`
	Version   string      `json:"version,omitempty" required:"false"`
	Uptime    int64       `json:"uptime,omitempty" required:"false" doc:"Seconds"`
	Metrics   []Metric    `json:"metrics"`
	Problems  []string    `json:"problems"`
	// Crashes is set when one of the function's services crashed in the
	// last crashDays.
	Crashes *CrashState `json:"crashes,omitempty" required:"false"`
	// Group is the card group: signalling, subscriber, media, services or platform.
	Group     string          `json:"group" enum:"signalling,subscriber,media,services,platform"`
	Checks    []HealthCheck   `json:"checks" doc:"The checks the function ran this time"`
	Listeners []SocketBrief   `json:"listeners" doc:"Sockets its processes listen on (TCP) or are bound to (UDP)"`
	Logs      []HealthLogLine `json:"logs" doc:"Its newest error-level journal lines, subscriber numbers masked"`
}

// CrashState is a function's crashes in the last crashDays, and what an
// acknowledgement of them covers.
type CrashState struct {
	Total        int `json:"total" doc:"Crashes in the last 7 days"`
	Acknowledged int `json:"acknowledged" doc:"Of those, the crashes an operator acknowledged"`
	// Units and Latest are what acknowledging covers now.
	Units  []string    `json:"units" doc:"Services with crashes nobody acknowledged yet"`
	Latest *time.Time  `json:"latest,omitempty" required:"false" doc:"The latest crash nobody acknowledged yet"`
	Items  []CrashItem `json:"items" doc:"The crashes, newest first (at most 20)"`
	Acks   []CrashAck  `json:"acks" doc:"The latest acknowledgement of each of the function's services"`
}

// CrashItem is one crash.
type CrashItem struct {
	agentapi.Crash
	Acknowledged bool `json:"acknowledged" doc:"An operator acknowledged it"`
}

// UnitBrief is a systemd unit's state.
type UnitBrief struct {
	Name     string    `json:"name"`
	Active   string    `json:"active"`
	Sub      string    `json:"sub"`
	Since    time.Time `json:"since,omitzero" required:"false"`
	Restarts uint32    `json:"restarts"`
	Memory   uint64    `json:"memory"`
	MainPID  uint32    `json:"main_pid" doc:"0 when the unit has no main process"`
	// Enabled is systemd's unit file state: enabled, disabled, static ...
	Enabled    string  `json:"enabled"`
	CPUSeconds float64 `json:"cpu_seconds,omitempty" required:"false" doc:"CPU time used since the unit started"`
}

// Metric is one figure shown for a function.
type Metric struct {
	Label string `json:"label"`
	Value string `json:"value"`
	// Tone flags values that need attention: warn or err.
	Tone string `json:"tone,omitempty" required:"false"`
}

// DiameterPeer is a Diameter connection as one side sees it.
type DiameterPeer struct {
	From     string   `json:"from"`
	Peer     string   `json:"peer"`
	State    string   `json:"state"`
	Up       bool     `json:"up"`
	Disabled bool     `json:"disabled"`
	Apps     []string `json:"apps"`
	// Diagnosis is why a peer that is down is down: its name, the route
	// to it and a connection test (set only while it is down).
	Diagnosis *agentapi.DiagResult `json:"diagnosis,omitempty" required:"false"`
}

// NameCheck is a DNS name and what it resolves to.
type NameCheck struct {
	Name   string   `json:"name"`
	Expect string   `json:"expect"`
	Got    []string `json:"got"`
	OK     bool     `json:"ok"`
	Error  string   `json:"error,omitempty" required:"false"`
}

const pyhssAPI = "http://127.0.0.1:8080"

// Health checks every function: unit states, the daemons' own status over
// their control interfaces, Diameter peers and DNS names. It only reads.
func (p *Provisioner) Health(ctx context.Context, ag HealthAgent) (*Health, error) {
	st, err := p.Load(ctx)
	if err != nil {
		return nil, err
	}
	s := st.Site
	s.Normalize()
	h := &Health{CheckedAt: time.Now().UTC(), Deployed: st.Deployed, Peers: []DiameterPeer{}, HTTPPeers: []HTTPPeer{}, DNS: []NameCheck{}}

	units := append([]string{}, StartOrder...)
	if s.DNS.Mode == "bind" || s.DNS.Mode == "easydns" {
		units = append(units, "named.service")
	}
	if s.Metrics.Enabled {
		units = append(units, MonitoringUnits...)
	}
	if s.PSTN.Enabled {
		units = append(units, AsteriskUnit)
	}
	if s.SMSC.Builtin() {
		units = append(units, SMSCUnit)
	}
	if s.MMTel.Enabled {
		units = append(units, MMTelUnits...)
	}
	if focusOn(s) {
		units = append(units, ConferenceUnit)
	}
	for _, pu := range platformUnits {
		units = append(units, pu.unit)
	}
	if s.MMS.Enabled {
		units = append(units, MMSUnits...)
	}
	if VoicemailOn(s) {
		units = append(units, VoicemailUnit)
	}
	// Charging is read as deployed: its card follows the live site.
	live := st.Live()
	live.Normalize()
	charging := st.Deployed && live.Charging.Enabled
	if charging && live.CHFGateway() {
		units = append(units, CHFGWUnit)
	}
	us, err := ag.Units(ctx, units)
	if err != nil {
		return nil, err
	}
	byUnit := map[string]agentapi.UnitStatus{}
	for _, u := range us {
		byUnit[u.Name] = u
	}

	fns := []*NFHealth{
		{Key: "pcscf", Name: "P-CSCF", Component: "pcscf", FQDN: "pcscf." + s.Domain},
		{Key: "icscf", Name: "I-CSCF", Component: "icscf", FQDN: "icscf." + s.Domain},
		{Key: "scscf", Name: "S-CSCF", Component: "scscf", FQDN: "scscf." + s.Domain},
		{Key: "hss", Name: "HSS", Component: "pyhss", FQDN: "hss." + s.Domain},
		{Key: "media", Name: "Media (rtpengine)", Component: "rtpengine", FQDN: "ims-agw." + s.Domain},
		{Key: "dns", Name: "DNS (BIND)", Component: "dns"},
	}
	if s.Metrics.Enabled {
		fns = append(fns, &NFHealth{Key: "monitoring", Name: "Monitoring (Prometheus, Grafana)", Component: MonitoringComponent})
	}
	var pstnFn *NFHealth
	if s.PSTN.Enabled {
		pstnFn = &NFHealth{Key: "pstn", Name: "PSTN gateway (Asterisk)", Component: asteriskComponent, FQDN: "ibcf." + s.Domain}
		fns = append(fns, pstnFn)
	}
	var smscFn *NFHealth
	if s.SMSC.Builtin() {
		smscFn = &NFHealth{Key: "smsc", Name: "SMSC (VectorCore SMSC)", Component: smscComponent, FQDN: "smsc." + s.Domain}
		fns = append(fns, smscFn)
	}
	var mmtelFn *NFHealth
	if s.MMTel.Enabled {
		mmtelFn = &NFHealth{Key: "mmtel", Name: "MMTel services (TAS, Ut)", Component: TASComponent, FQDN: "tas." + s.Domain}
		fns = append(fns, mmtelFn)
	}
	var mmsFn *NFHealth
	if s.MMS.Enabled {
		mmsFn = &NFHealth{Key: "mms", Name: "MMS (VectorCore MMSC, easyims-mm1)", Component: MMSComponent, FQDN: "mms." + s.Domain}
		fns = append(fns, mmsFn)
	}
	var chargingFn *NFHealth
	chargingUnits := []string{"kamailio-scscf.service"}
	if charging {
		chargingFn = &NFHealth{Key: "charging", Name: "Online charging (Ro to the OCS)", Component: "scscf"}
		if live.CHFGateway() {
			chargingFn.Name, chargingFn.Component, chargingFn.FQDN = "Online charging (Ro to the CHF, easyims-chfgw)", chfgwComponent, live.ChargingGatewayHost()
			chargingUnits = append(chargingUnits, CHFGWUnit)
		}
		fns = append(fns, chargingFn)
	}
	platformKeys := map[string]bool{}
	for _, pu := range platformUnits {
		if u, ok := byUnit[pu.unit]; !ok || u.LoadState == "not-found" {
			continue
		}
		platformKeys[pu.key] = true
		fns = append(fns, &NFHealth{Key: pu.key, Name: pu.name, Component: pu.component})
	}
	mmtelUnits := append([]string{}, MMTelUnits...)
	if focusOn(s) {
		mmtelUnits = append(mmtelUnits, ConferenceUnit)
	}
	if VoicemailOn(s) {
		mmtelUnits = append(mmtelUnits, VoicemailUnit)
	}
	unitsOf := map[string][]string{
		"mmtel": mmtelUnits,
		"pcscf": {"kamailio-pcscf.service"}, "icscf": {"kamailio-icscf.service"}, "scscf": {"kamailio-scscf.service"},
		"hss":   {"pyhss-hss.service", "pyhss-diameter.service", "pyhss-api.service"},
		"media": {"rtpengine-daemon.service"}, "dns": {"named.service"},
		"monitoring": MonitoringUnits,
		"pstn":       {AsteriskUnit},
		"smsc":       {SMSCUnit},
		"mms":        MMSUnits,
		"charging":   chargingUnits,
	}
	for _, pu := range platformUnits {
		unitsOf[pu.key] = []string{pu.unit}
	}
	for _, f := range fns {
		f.Metrics, f.Problems, f.Units = []Metric{}, []string{}, []UnitBrief{}
		for _, n := range unitsOf[f.Key] {
			u, ok := byUnit[n]
			if !ok {
				continue
			}
			f.Units = append(f.Units, UnitBrief{Name: n, Active: u.ActiveState, Sub: u.SubState, Since: u.ActiveSince, Restarts: u.NRestarts, Memory: u.MemoryCurrent,
				MainPID: u.MainPID, Enabled: u.UnitFileState, CPUSeconds: float64(u.CPUUsageNSec) / 1e9})
		}
		if platformKeys[f.Key] {
			_ = running(f)
		}
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	run := func(fn func()) {
		wg.Add(1)
		go func() { defer wg.Done(); fn() }()
	}
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	for _, f := range fns[:3] {
		if !running(f) {
			continue
		}
		run(func() {
			peers := p.kamailioHealth(cctx, ag, f)
			mu.Lock()
			h.Peers = append(h.Peers, peers...)
			mu.Unlock()
		})
	}
	if running(fns[3]) {
		run(func() { hssHealth(cctx, fns[3]) })
	}
	if running(fns[4]) {
		run(func() { mediaHealth(cctx, ag, fns[4]) })
	}
	if (s.DNS.Mode == "bind" || s.DNS.Mode == "easydns") && running(fns[5]) || s.DNS.Mode == "hosts" {
		run(func() { h.DNS = dnsHealth(cctx, s, fns[5]) })
	}
	if s.Metrics.Enabled {
		_ = running(fns[6])
		run(func() { monitoringHealth(cctx, s, fns[6]) })
	}
	if smscFn != nil && running(smscFn) {
		run(func() { smscHealth(cctx, s.SMSC, smscFn) })
	}
	if pstnFn != nil && running(pstnFn) {
		run(func() { pstnHealth(cctx, ag, s.PSTN, pstnFn) })
	}
	if mmtelFn != nil && running(mmtelFn) {
		run(func() { mmtelHealth(cctx, s.MMTel, mmtelFn) })
	}
	if mmsFn != nil && running(mmsFn) {
		run(func() { mmsHealth(cctx, s.MMS, mmsFn) })
	}
	if chargingFn != nil && running(chargingFn) {
		run(func() { chargingHealth(cctx, ag, live, chargingFn) })
	}
	// Wi-Fi calling: the P-CSCF's access records, and the ePDG check of
	// the deployed site when it is on.
	var pools []string
	if p.uePools != nil {
		if pl, err := p.uePools(cctx); err == nil {
			pools = pl
		}
	}
	h.WiFi.Access = &AccessState{Reason: "the P-CSCF isn't running", UEs: []UEAccess{}, WrongAPN: []WrongAPN{}, WiFiQoS: live.WiFi.QoS,
		UEPools: append([]string{}, pools...), WrongAPNHelp: WrongAPNHelp}
	if st.Deployed && running(fns[0]) {
		run(func() { h.WiFi.Access = ReadAccess(cctx, ag, live, pools, time.Now()) })
	}
	if st.Deployed && live.WiFi.Probe.Enabled {
		run(func() { h.WiFi.EPDG = diagnoseEPDG(ctx, ag, p.EPDGCheck(ctx, live)) })
	}
	var crashes []agentapi.Crash
	if ca, ok := ag.(CrashAgent); ok {
		run(func() {
			if c, err := ca.Crashes(cctx, crashDays); err == nil {
				crashes = c
			}
		})
	}
	// Detail: sockets, error log lines and the host, each in one request
	// for all functions.
	var allUnits []string
	for _, f := range fns {
		for _, u := range f.Units {
			if !slices.Contains(allUnits, u.Name) {
				allUnits = append(allUnits, u.Name)
			}
		}
	}
	var listeners []agentapi.UnitListeners
	if la, ok := ag.(ListenerAgent); ok {
		run(func() {
			if l, err := la.Listeners(cctx, allUnits); err == nil {
				listeners = l
			}
		})
	}
	if sa, ok := ag.(SelfCareAgent); ok {
		run(func() {
			if v, err := sa.Watchdog(cctx); err == nil {
				h.Watchdog = v
			}
		})
		run(func() {
			if v, err := sa.HostGuard(cctx); err == nil {
				h.HostGuard = v
			}
		})
	}
	var errLogs map[string][]HealthLogLine
	if lg, ok := ag.(LogAgent); ok {
		run(func() { errLogs = errorLogs(cctx, lg, allUnits) })
	}
	var timeSt *agentapi.TimeState
	if ha, ok := ag.(HostAgent); ok {
		run(func() {
			if v, err := ha.Host(cctx); err == nil {
				h.Host.Info = v
			}
			if v, err := ha.TimeState(cctx); err == nil {
				timeSt = v
				h.Host.Time = v
			}
		})
	}
	wg.Wait()
	// The cause next to the symptom: why peers are down (resolver, route,
	// connection test), after the peers are known.
	diagnosePeers(ctx, ag, live, h, fns)
	acks, err := p.CrashAcks(ctx)
	if err != nil {
		p.log.Warn("reading the crash acknowledgements", "err", err)
	}
	addCrashes(fns, unitsOf, crashes, acks, time.Now())
	addWatchdogProblems(fns, unitsOf, h.Watchdog)

	for _, f := range fns {
		if f.Key == "dns" && s.DNS.Mode == "easydns" {
			f.Name = "Names (EasyDNS)"
		} else if f.Key == "dns" && s.DNS.Mode != "bind" {
			f.Name = "Names (/etc/hosts)"
		}
		addPlatformMetrics(f, timeSt)
		setPlatformVersions(f)
		f.Group = HealthGroup(f.Key)
		f.Listeners, f.Logs = []SocketBrief{}, []HealthLogLine{}
		for _, u := range f.Units {
			for _, ul := range listeners {
				if ul.Unit != u.Name {
					continue
				}
				for _, l := range ul.Listeners {
					f.Listeners = append(f.Listeners, SocketBrief{Unit: u.Name, Proto: l.Proto, Addr: l.Addr, Port: l.Port})
				}
			}
			f.Logs = append(f.Logs, errLogs[u.Name]...)
		}
		sort.SliceStable(f.Logs, func(i, j int) bool { return f.Logs[i].TS.After(f.Logs[j].TS) })
		if len(f.Logs) > logLinesPerFunction {
			f.Logs = f.Logs[:logLinesPerFunction]
		}
		f.Checks = buildChecks(f, h.Peers, h.CheckedAt)
		if f.Key == "dns" {
			for _, c := range h.DNS {
				ck := HealthCheck{Name: "Name " + c.Name, At: h.CheckedAt, Result: "ok", Detail: strings.Join(c.Got, ", ")}
				if !c.OK {
					ck.Result, ck.Detail = "err", "expected "+c.Expect+", got "+strings.Join(c.Got, ", ")+c.Error
				}
				f.Checks = append(f.Checks, ck)
			}
		}
		f.Status = statusOf(f)
		h.Functions = append(h.Functions, *f)
	}
	sort.SliceStable(h.Peers, func(i, j int) bool { return h.Peers[i].From < h.Peers[j].From })
	return h, nil
}

// CrashAgent lists crashes (systemd-coredump's journal entries); the
// agent client has it.
type CrashAgent interface {
	Crashes(ctx context.Context, days int) ([]agentapi.Crash, error)
}

// crashDays is the window of the "Crashes" figure; a crash in the last
// crashRecent also makes the function's status a warning.
const (
	crashDays   = 7
	crashRecent = 24 * time.Hour
)

// addCrashes shows each function's crashes: a count over crashDays, and a
// problem (status warn) for a crash in the last crashRecent that nobody
// acknowledged (acks: by unit).
func addCrashes(fns []*NFHealth, unitsOf map[string][]string, crashes []agentapi.Crash, acks map[string]CrashAck, now time.Time) {
	for _, f := range fns {
		st := &CrashState{Units: []string{}, Items: []CrashItem{}, Acks: []CrashAck{}}
		var recent int
		var last agentapi.Crash
		for _, c := range crashes {
			if !slices.Contains(unitsOf[f.Key], c.Unit) {
				continue
			}
			st.Total++
			a, ok := acks[c.Unit]
			acked := ok && !c.At.After(a.Through)
			st.Items = append(st.Items, CrashItem{Crash: c, Acknowledged: acked})
			if acked {
				st.Acknowledged++
				continue
			}
			if !slices.Contains(st.Units, c.Unit) {
				st.Units = append(st.Units, c.Unit)
			}
			if now.Sub(c.At) < crashRecent {
				recent++
			}
			if c.At.After(last.At) {
				last = c
			}
		}
		if st.Total == 0 {
			continue
		}
		for _, u := range unitsOf[f.Key] {
			if a, ok := acks[u]; ok {
				st.Acks = append(st.Acks, a)
			}
		}
		slices.SortStableFunc(st.Items, func(a, b CrashItem) int { return b.At.Compare(a.At) })
		if len(st.Items) > 20 {
			st.Items = st.Items[:20]
		}
		value, tone := strconv.Itoa(st.Total), "warn"
		switch {
		case st.Acknowledged == st.Total:
			value, tone = value+", acknowledged", ""
		case st.Acknowledged > 0:
			value = fmt.Sprintf("%d (%d acknowledged)", st.Total, st.Acknowledged)
		}
		if !last.At.IsZero() {
			t := last.At
			st.Latest = &t
		}
		f.Crashes = st
		f.Metrics = append(f.Metrics, Metric{Label: fmt.Sprintf("Crashes (%d days)", crashDays), Value: value, Tone: tone})
		if recent > 0 {
			times := "once"
			if recent > 1 {
				times = strconv.Itoa(recent) + " times"
			}
			f.Problems = append(f.Problems, fmt.Sprintf("%s crashed %s in the last 24 hours (latest %s UTC%s); systemd restarted it. coredumpctl list on the host lists the core files; Acknowledge clears this warning",
				last.Unit, times, last.At.UTC().Format("2006-01-02 15:04"), crashWhy(last)))
		}
	}
}

// crashWhy is a crash's signal and cause, for the problem text.
func crashWhy(c agentapi.Crash) string {
	s := ""
	if c.Signal != "" {
		s = ", " + c.Signal
	}
	switch c.Cause {
	case agentapi.CrashFault:
		s += ", a fault in the process"
	case agentapi.CrashSelf:
		s += ", raised by the process itself (abort or an assertion)"
	case agentapi.CrashSignal:
		s += fmt.Sprintf(", sent by another process: PID %d", c.SenderPID)
		if c.SenderUser != "" {
			s += ", user " + c.SenderUser
		}
	}
	return s
}

// chargingHealth reports the charging peers, the uncharged calls and the
// gateway (ADR-0031: Health shows the peers, CCR timeouts and uncharged
// calls).
func chargingHealth(ctx context.Context, ag HealthAgent, s Site, f *NFHealth) {
	st := ReadChargingStatus(ctx, ag, s)
	f.Problems = append(f.Problems, st.Problems...)
	peers := func(label string, c ChargingClientState) {
		if !c.Available {
			return
		}
		up := 0
		for _, p := range c.Peers {
			if p.Up {
				up++
			}
		}
		tone := ""
		if up < len(c.Peers) {
			tone = "warn"
		}
		if up == 0 {
			tone = "err"
		}
		f.Metrics = append(f.Metrics, Metric{Label: label, Value: fmt.Sprintf("%d of %d", up, len(c.Peers)), Tone: tone})
	}
	peers("S-CSCF charging peers up", st.Calls)
	for _, c := range st.Calls.Counters {
		switch c.Key {
		case "ims_charging.active_ro_sessions", "script.charging_uncharged", "ims_charging.ccr_timeouts", "ims_charging.ccr_avg_response_time":
			f.Metrics = append(f.Metrics, Metric{Label: c.Label, Value: strconv.FormatInt(c.Value, 10), Tone: c.Tone})
		}
	}
	if st.SMS != nil {
		peers("SMSC charging peers up", *st.SMS)
	}
	if g := st.Gateway; g != nil && g.Available {
		f.Version = "easyims-chfgw " + g.Version
		up := 0
		for _, r := range g.CHFs {
			if r.Up {
				up++
			}
		}
		tone := ""
		if up == 0 {
			tone = "err"
		}
		f.Metrics = append(f.Metrics, Metric{Label: "CHFs answering", Value: fmt.Sprintf("%d of %d", up, len(g.CHFs)), Tone: tone},
			Metric{Label: "Gateway sessions", Value: strconv.Itoa(g.Sessions)})
	}
}

func running(f *NFHealth) bool {
	if len(f.Units) == 0 {
		return false
	}
	for _, u := range f.Units {
		if u.Active != "active" {
			f.Problems = append(f.Problems, fmt.Sprintf("%s is %s (%s)", u.Name, u.Active, u.Sub))
		}
	}
	return len(f.Problems) == 0
}

func statusOf(f *NFHealth) string {
	if len(f.Units) == 0 {
		return "off"
	}
	all := true
	for _, u := range f.Units {
		if u.Active != "active" {
			all = false
		}
	}
	switch {
	case !all:
		inactive := true
		for _, u := range f.Units {
			if u.Active == "active" || u.Active == "failed" || u.Active == "activating" {
				inactive = false
			}
		}
		if inactive {
			return "off"
		}
		return "down"
	case len(f.Problems) > 0:
		return "warn"
	}
	return "ok"
}

// kamailioHealth asks a CSCF for its status over its JSON-RPC socket.
func (p *Provisioner) kamailioHealth(ctx context.Context, ag HealthAgent, f *NFHealth) []DiameterPeer {
	var up struct {
		Uptime int64 `json:"uptime"`
	}
	raw, err := ag.KamailioRPC(ctx, f.Key, "core.uptime")
	if err != nil {
		f.Problems = append(f.Problems, "control socket: "+agentMessage(err))
		return nil
	}
	_ = json.Unmarshal(raw, &up)
	f.Uptime = up.Uptime
	if raw, err := ag.KamailioRPC(ctx, f.Key, "core.version"); err == nil {
		var v string
		if json.Unmarshal(raw, &v) == nil {
			f.Version = strings.TrimSpace(strings.SplitN(v, " (", 2)[0])
		}
	}
	stats := map[string]string{}
	if raw, err := ag.KamailioRPC(ctx, f.Key, "stats.fetch", "all"); err == nil {
		_ = json.Unmarshal(raw, &stats)
	}
	num := func(k string) int64 { n, _ := strconv.ParseInt(stats[k], 10, 64); return n }
	add := func(label string, v int64, tone string) {
		f.Metrics = append(f.Metrics, Metric{Label: label, Value: strconv.FormatInt(v, 10), Tone: tone})
	}
	warnIf := func(v int64) string {
		if v > 0 {
			return "warn"
		}
		return ""
	}
	switch f.Key {
	case "pcscf":
		// Registered state only (patch 0034); the other records are UEs
		// waiting for their first registration or de-registered and kept
		// until they expire (failed keepalives, a lost signalling path).
		add("Registered contacts", num("ims_usrloc_pcscf.registered_contacts"), "")
		add("Registered IMPUs", num("ims_usrloc_pcscf.registered_impus"), "")
		if _, ok := stats["ims_usrloc_pcscf.unregistered_contacts"]; ok {
			add("Contacts not registered", num("ims_usrloc_pcscf.unregistered_contacts"), "")
		}
		add("Active calls", num("dialog_ng.active"), "")
		add("Rx sessions", num("ims_qos.active_registration_rx_sessions")+num("ims_qos.active_media_rx_sessions"), "")
		add("Rx AAR failures", num("ims_qos.failed_registration_aars")+num("ims_qos.failed_media_aars"), warnIf(num("ims_qos.failed_registration_aars")+num("ims_qos.failed_media_aars")))
		// The P-CSCF script's N5 statistics exist while N5 is on.
		if _, ok := stats["script.n5_auth_failed"]; ok {
			add("N5 authorization failures", num("script.n5_auth_failed"), warnIf(num("script.n5_auth_failed")))
		}
		// Events since the P-CSCF started, not a standing problem: the
		// Overview counts the recent ones as errors.
		if _, ok := stats["script.n5_signalling_lost"]; ok {
			lost := num("script.n5_signalling_lost")
			add("N5 signalling lost", lost, warnIf(lost))
		}
		// Rx's equivalent: registration sessions the PCRF reported lost
		// (RAR loss or release of the signalling bearer, or ASR). The
		// statistic exists with EasyIMS's ims_qos (patch 0020) while Rx
		// is on.
		if _, ok := stats["ims_qos.signalling_lost"]; ok {
			lost := num("ims_qos.signalling_lost")
			add("Rx signalling lost", lost, warnIf(lost))
		}
		if raw, err := ag.KamailioRPC(ctx, f.Key, "rtpengine.show", "all"); err == nil {
			var rs []struct {
				URL      string `json:"url"`
				Disabled int    `json:"disabled"`
			}
			if json.Unmarshal(raw, &rs) != nil {
				var one struct {
					URL      string `json:"url"`
					Disabled int    `json:"disabled"`
				}
				if json.Unmarshal(raw, &one) == nil && one.URL != "" {
					rs = append(rs, one)
				}
			}
			for _, r := range rs {
				if r.Disabled != 0 {
					f.Problems = append(f.Problems, "rtpengine "+r.URL+" is marked unreachable")
				}
			}
		}
	case "icscf":
		add("UAR timeouts", num("ims_icscf.uar_timeouts"), warnIf(num("ims_icscf.uar_timeouts")))
		add("LIR timeouts", num("ims_icscf.lir_timeouts"), warnIf(num("ims_icscf.lir_timeouts")))
	case "scscf":
		// Registered state only (patch 0035). active_impus counts every
		// IMPU record, the ones the S-CSCF keeps unregistered too (it
		// downloads the profile of an unregistered identity for a call or
		// an SMS to it and keeps it). Without the patch's statistics only
		// the record count can be shown, under its real name.
		if _, ok := stats["ims_usrloc_scscf.registered_impus"]; ok {
			add("Registered IMPUs", num("ims_usrloc_scscf.registered_impus"), "")
			add("IMPUs kept unregistered", num("ims_usrloc_scscf.unregistered_impus"), "")
		} else {
			add("IMPU records", num("ims_usrloc_scscf.active_impus"), "")
		}
		add("Contacts", num("ims_usrloc_scscf.active_contacts"), "")
		add("Active calls", num("dialog_ng.active"), "")
		add("Registrations accepted", num("ims_registrar_scscf.accepted_regs"), "")
		add("Registrations rejected", num("ims_registrar_scscf.rejected_regs"), warnIf(num("ims_registrar_scscf.rejected_regs")))
		add("MAR/SAR timeouts", num("ims_auth.mar_timeouts")+num("ims_registrar_scscf.sar_timeouts"), warnIf(num("ims_auth.mar_timeouts")+num("ims_registrar_scscf.sar_timeouts")))
	}
	add("Active transactions", num("tmx.active_transactions"), "")
	if raw, err := ag.KamailioRPC(ctx, f.Key, "core.shmmem"); err == nil {
		var m struct {
			Total    int64 `json:"total"`
			RealUsed int64 `json:"real_used"`
		}
		if json.Unmarshal(raw, &m) == nil && m.Total > 0 {
			pct := m.RealUsed * 100 / m.Total
			tone := ""
			if pct >= 85 {
				tone = "err"
				f.Problems = append(f.Problems, fmt.Sprintf("shared memory %d%% used", pct))
			}
			f.Metrics = append(f.Metrics, Metric{Label: "Shared memory", Value: fmt.Sprintf("%d%% of %d MB", pct, m.Total>>20), Tone: tone})
		}
	}
	var peers []DiameterPeer
	if raw, err := ag.KamailioRPC(ctx, f.Key, "cdp.list_peers"); err == nil {
		peers = ParseCDPPeers(raw, f.Name)
		for _, pr := range peers {
			if !pr.Up && !pr.Disabled {
				f.Problems = append(f.Problems, fmt.Sprintf("Diameter peer %s is %s", pr.Peer, pr.State))
			}
		}
	}
	return peers
}

// ParseCDPPeers reads cdp.list_peers. Kamailio repeats keys ("Peers" for
// each peer, "appid:vendorid" for each application), so the reply is walked
// token by token instead of decoded into maps.
func ParseCDPPeers(raw json.RawMessage, from string) []DiameterPeer {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var out []DiameterPeer
	var cur *DiameterPeer
	var key string
	expectKey := false
	depth := 0
	isKey := []bool{}
	for {
		t, err := dec.Token()
		if err != nil {
			break
		}
		switch v := t.(type) {
		case json.Delim:
			switch v {
			case '{':
				depth++
				isKey = append(isKey, true)
				expectKey = true
			case '}', ']':
				depth--
				isKey = isKey[:len(isKey)-1]
				if len(isKey) > 0 {
					expectKey = isKey[len(isKey)-1]
				}
			case '[':
				isKey = append(isKey, false)
				expectKey = false
			}
			continue
		case string:
			if expectKey {
				key = v
				expectKey = false
				continue
			}
			switch key {
			case "FQDN":
				out = append(out, DiameterPeer{From: from, Peer: v, Apps: []string{}})
				cur = &out[len(out)-1]
			case "State":
				if cur != nil {
					cur.State = v
					cur.Up = v == "I_Open" || v == "R_Open"
				}
			case "Disabled":
				if cur != nil {
					cur.Disabled = v == "True"
				}
			case "appid:vendorid":
				if cur != nil {
					if name := diameterApp(v); !slices.Contains(cur.Apps, name) {
						cur.Apps = append(cur.Apps, name)
					}
				}
			}
		}
		if len(isKey) > 0 && isKey[len(isKey)-1] {
			expectKey = true
		}
	}
	return out
}

func diameterApp(appVendor string) string {
	id := strings.SplitN(appVendor, ":", 2)[0]
	switch id {
	case "0":
		return "Base"
	case "3":
		return "Accounting"
	case "4":
		return "Ro/Gy"
	case "16777216":
		return "Cx"
	case "16777217":
		return "Sh"
	case "16777236":
		return "Rx"
	case "16777238":
		return "Gx"
	case "16777251":
		return "S6a"
	case "16777252":
		return "S13"
	case "16777255":
		return "SLg"
	case "16777291":
		return "SLh"
	case "16777312":
		return "S6c"
	}
	return "app " + id
}

func hssHealth(ctx context.Context, f *NFHealth) {
	get := func(path string, out any) error {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, pyhssAPI+path, nil)
		resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return json.Unmarshal(b, out)
	}
	var ping struct {
		Result string `json:"result"`
	}
	if err := get("/oam/ping", &ping); err != nil || ping.Result != "OK" {
		f.Problems = append(f.Problems, "pyHSS API is not answering")
		return
	}
	var subs map[string]any
	if err := get("/oam/serving_subs_ims", &subs); err == nil {
		f.Metrics = append(f.Metrics, Metric{Label: "IMS-registered subscribers", Value: strconv.Itoa(len(subs))})
	}
}

func mediaHealth(ctx context.Context, ag HealthAgent, f *NFHealth) {
	raw, err := ag.Rtpengine(ctx, "statistics")
	if err != nil {
		f.Problems = append(f.Problems, "control port: "+agentMessage(err))
		return
	}
	var r struct {
		Statistics struct {
			Current map[string]any `json:"currentstatistics"`
			Total   map[string]any `json:"totalstatistics"`
		} `json:"statistics"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		f.Problems = append(f.Problems, "unreadable statistics")
		return
	}
	n := func(m map[string]any, k string) int64 {
		switch v := m[k].(type) {
		case float64:
			return int64(v)
		case string:
			x, _ := strconv.ParseFloat(v, 64)
			return int64(x)
		}
		return 0
	}
	c, t := r.Statistics.Current, r.Statistics.Total
	f.Uptime = n(t, "uptime")
	add := func(label string, v int64, tone string) {
		f.Metrics = append(f.Metrics, Metric{Label: label, Value: strconv.FormatInt(v, 10), Tone: tone})
	}
	add("Active sessions", n(c, "sessionstotal"), "")
	add("Packets/s", n(c, "packetrate"), "")
	errTone := ""
	if n(c, "errorrate") > 0 {
		errTone = "warn"
	}
	add("Errors/s", n(c, "errorrate"), errTone)
	add("Sessions handled", n(t, "managedsessions"), "")
	timeouts := n(t, "timeoutsessions")
	tTone := ""
	if timeouts > 0 {
		tTone = "warn"
	}
	add("Media timeouts", timeouts, tTone)
}

// dnsHealth resolves every IMS name the way the IMS functions do.
func dnsHealth(ctx context.Context, s Site, f *NFHealth) []NameCheck {
	res := net.DefaultResolver
	if s.DNS.Mode == "bind" {
		res = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, "127.0.0.1:53")
		}}
	}
	names := Names(s)
	out := make([]NameCheck, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := NameCheck{Name: n.Name, Expect: n.Address, Got: []string{}}
			addrs, err := res.LookupHost(ctx, n.Name)
			if err != nil {
				var de *net.DNSError
				if errors.As(err, &de) && de.IsNotFound {
					c.Error = "not found"
				} else {
					c.Error = err.Error()
				}
			}
			c.Got = append(c.Got, addrs...)
			c.OK = err == nil && slices.Contains(addrs, n.Address)
			out[i] = c
		}()
	}
	wg.Wait()
	bad := 0
	for _, c := range out {
		if !c.OK {
			bad++
		}
	}
	tone := ""
	if bad > 0 {
		tone = "err"
		f.Problems = append(f.Problems, fmt.Sprintf("%d of %d names don't resolve as expected", bad, len(out)))
	}
	f.Metrics = append(f.Metrics, Metric{Label: "Names resolving", Value: fmt.Sprintf("%d / %d", len(out)-bad, len(out)), Tone: tone})
	return out
}

func agentMessage(err error) string {
	var re *agentapi.RemoteError
	if errors.As(err, &re) {
		return re.Msg
	}
	return err.Error()
}

// pstnHealth summarises the PSTN gateway: calls and the carriers' state.
// smscHealth reads the built-in SMSC's API: messages waiting, delivered
// and failed, and subscribers it can deliver to.
func smscHealth(ctx context.Context, c SMSC, f *NFHealth) {
	st, err := sms.NewClient(c.APIPort).Status(ctx)
	if err != nil {
		f.Problems = append(f.Problems, "SMSC API: "+err.Error())
		return
	}
	tone := ""
	if st.Waiting > 0 {
		tone = "warn"
	}
	f.Metrics = append(f.Metrics,
		Metric{Label: "Waiting", Value: strconv.Itoa(st.Waiting), Tone: tone},
		Metric{Label: "Delivered", Value: strconv.Itoa(st.Delivered)},
		Metric{Label: "Failed or expired", Value: strconv.Itoa(st.Failed + st.Expired)},
		Metric{Label: "Registered for SMS", Value: strconv.Itoa(st.Registered)},
	)
}

func pstnHealth(ctx context.Context, ag HealthAgent, p PSTN, f *NFHealth) {
	st := PSTNState(ctx, ag, p)
	if st.Error != "" {
		f.Problems = append(f.Problems, "gateway: "+st.Error)
		return
	}
	up, total := 0, 0
	for _, c := range st.Carriers {
		if !c.Enabled {
			continue
		}
		total++
		if c.State == "ok" {
			up++
		} else {
			f.Problems = append(f.Problems, "carrier "+c.ID+": "+c.Detail)
		}
	}
	tone := ""
	if up < total {
		tone = "warn"
	}
	f.Metrics = append(f.Metrics,
		Metric{Label: "Calls", Value: strconv.Itoa(st.Calls)},
		Metric{Label: "Channels", Value: strconv.Itoa(st.Channels)},
		Metric{Label: "Carriers up", Value: fmt.Sprintf("%d of %d", up, total), Tone: tone},
	)
}

// MMTelStatus asks easyims-mmtel for its summary (loopback control API).
func MMTelStatus(ctx context.Context, m MMTel) (daemon.MMTelStatus, error) {
	var st daemon.MMTelStatus
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/v1/status", m.ControlPort), nil)
	if err != nil {
		return st, err
	}
	resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		return st, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return st, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&st)
	return st, err
}

func mmtelHealth(ctx context.Context, m MMTel, f *NFHealth) {
	st, err := MMTelStatus(ctx, m)
	if err != nil {
		f.Problems = append(f.Problems, "easyims-mmtel is not answering: "+err.Error())
		return
	}
	if st.Database != "ok" {
		f.Problems = append(f.Problems, "easyims-mmtel database: "+st.Database)
	}
	tone := ""
	if st.Errors > 0 {
		tone = "warn"
	}
	f.Metrics = append(f.Metrics,
		Metric{Label: "Subscribers with services", Value: strconv.Itoa(st.Documents)},
		Metric{Label: "Phones registered for Ut", Value: strconv.Itoa(st.Bindings)},
		Metric{Label: "Call decisions", Value: strconv.FormatFloat(st.Decisions, 'f', 0, 64)},
		Metric{Label: "Decision errors", Value: strconv.FormatFloat(st.Errors, 'f', 0, 64), Tone: tone},
	)
}

// addWatchdogProblems makes a function a warning when the watchdog gave up
// on one of its services: the service needs an operator.
func addWatchdogProblems(fns []*NFHealth, unitsOf map[string][]string, w *agentapi.WatchdogState) {
	if w == nil {
		return
	}
	for _, f := range fns {
		for _, c := range w.Components {
			if c.State != agentapi.WatchGaveUp || !slices.Contains(unitsOf[f.Key], c.Unit) {
				continue
			}
			f.Problems = append(f.Problems, fmt.Sprintf("self-recovery gave up on %s after %d attempts in the last hour: %s", c.Unit, c.Attempts, c.Reason))
		}
	}
}
