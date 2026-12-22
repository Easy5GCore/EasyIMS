package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// The watchdog recovers the services EasyIMS runs (ADR-0043). systemd already
// restarts a service that exits (Restart=on-failure, see restartpolicy.go);
// the watchdog covers what systemd does not: a unit it gave up on (failed,
// start limit reached), a unit that stopped without anybody asking, and a
// service that is running but not answering (its own liveness check fails
// persistently). Every action is bounded (attempts per hour), spaced and
// logged, and only ever touches EasyIMS's own services: the units named in
// watchedUnits. It never acts on the packet core, which is not on this host's
// allow-list at all.

// agentStateDir holds the agent's own state (watchdog, host guard).
var agentStateDir = "/var/lib/easyims/agent"

// wdInterval is how often the watchdog samples every service.
const wdInterval = 15 * time.Second

// wdTouchGrace is how long after an operator action (or a deployment's
// unit action) a service is left alone.
const wdTouchGrace = 3 * time.Minute

// wdStartGrace is how long after the agent starts nothing is recovered:
// boot ordering, and units still starting.
const wdStartGrace = 90 * time.Second

// maxWatchdogEvents is how many log entries are kept.
const maxWatchdogEvents = 200

// wdPolicy is how patient the watchdog is with one service.
type wdPolicy struct {
	// Confirm is how many samples in a row must show the fault first.
	Confirm int
	// Settle is how long after a service became active its liveness check is not judged.
	Settle time.Duration
	// MaxPerHour is the attempts allowed per hour; the next fault after them raises a warning instead.
	MaxPerHour int
	// MinGap is the least time between two attempts.
	MinGap time.Duration
	// Stable is how long a service must be healthy for its attempts to be forgotten.
	Stable time.Duration
	// DiameterFor is how long a Diameter peer must be closed, with its network path fine, before restarting; 0 never restarts for it.
	DiameterFor time.Duration
}

var defaultPolicy = wdPolicy{Confirm: 3, Settle: 60 * time.Second, MaxPerHour: 3, MinGap: 60 * time.Second, Stable: 10 * time.Minute}

// policyFor returns a service's policy. The P-CSCF is restarted least: a
// restart drops every phone's registration and IPsec state, so a loop of
// them would be worse than the fault. It never restarts for Diameter.
func policyFor(unit string) wdPolicy {
	p := defaultPolicy
	switch unit {
	case "kamailio-pcscf.service":
		p.Confirm, p.Settle, p.MaxPerHour, p.MinGap, p.Stable = 8, 3*time.Minute, 2, 10*time.Minute, 30*time.Minute
	case "kamailio-scscf.service", "kamailio-icscf.service":
		p.MaxPerHour, p.MinGap, p.DiameterFor = 2, 5*time.Minute, 15*time.Minute
	}
	return p
}

// wdPersist is what the watchdog keeps across restarts.
type wdPersist struct {
	Config agentapi.WatchdogConfig   `json:"config"`
	Events []agentapi.WatchdogEvent  `json:"events"`
	Units  map[string]*wdUnitPersist `json:"units"`
}

type wdUnitPersist struct {
	Attempts   []time.Time `json:"attempts,omitempty"`
	GaveUp     bool        `json:"gave_up,omitempty"`
	Held       bool        `json:"held,omitempty"`
	SeenActive bool        `json:"seen_active,omitempty"`
	LastAt     time.Time   `json:"last_at,omitzero"`
	LastReason string      `json:"last_reason,omitempty"`
	LastOK     *bool       `json:"last_ok,omitempty"`
}

// wdRuntime is a service's in-memory state.
type wdRuntime struct {
	wdUnitPersist
	bad          int
	reason       string
	actionable   bool
	state        string
	checkName    string
	checkOK      *bool
	proven       bool
	healthySince time.Time
	touched      time.Time
	closedSince  map[string]time.Time
	nrestarts    []nrestartSample
}

type nrestartSample struct {
	at time.Time
	n  uint32
}

// checkResult is what a service's own liveness check found.
type checkResult struct {
	Name string // "" when the service has no check
	OK   bool
	// Detail says why it failed.
	Detail string
	// Stuck is a fault that only counts after the policy's DiameterFor: peers closed while the network path is fine.
	Stuck string
	// StuckKey and StuckSince let the watchdog time it: the same key keeps its clock.
	StuckKey string
}

// wdEnv is what the watchdog needs from the host; tests replace it.
type wdEnv struct {
	now    func() time.Time
	status func(ctx context.Context, unit string) (agentapi.UnitStatus, string, error)
	act    func(ctx context.Context, unit, action string) error
	check  func(ctx context.Context, unit string) checkResult
}

type watchdog struct {
	log     *slog.Logger
	env     wdEnv
	units   []string
	path    string
	started time.Time

	mu      sync.Mutex
	cfg     agentapi.WatchdogConfig
	events  []agentapi.WatchdogEvent
	rt      map[string]*wdRuntime
	running bool
	updated time.Time
}

func newWatchdog(log *slog.Logger, env wdEnv, units []string, path string) *watchdog {
	w := &watchdog{log: log, env: env, units: units, path: path, rt: map[string]*wdRuntime{},
		cfg: agentapi.WatchdogConfig{Enabled: true, Off: []string{}}}
	w.started = env.now()
	w.load()
	return w
}

func (w *watchdog) runtime(unit string) *wdRuntime {
	r := w.rt[unit]
	if r == nil {
		r = &wdRuntime{closedSince: map[string]time.Time{}}
		w.rt[unit] = r
	}
	return r
}

func (w *watchdog) load() {
	b, err := os.ReadFile(w.path)
	if err != nil {
		return
	}
	var p wdPersist
	if json.Unmarshal(b, &p) != nil {
		w.log.Warn("agent: watchdog state unreadable; starting empty", "path", w.path)
		return
	}
	w.cfg, w.events = p.Config, p.Events
	if w.cfg.Off == nil {
		w.cfg.Off = []string{}
	}
	for u, up := range p.Units {
		if up != nil {
			w.runtime(u).wdUnitPersist = *up
		}
	}
}

// saveLocked writes the state; the caller holds mu.
func (w *watchdog) saveLocked() {
	p := wdPersist{Config: w.cfg, Events: w.events, Units: map[string]*wdUnitPersist{}}
	for u, r := range w.rt {
		up := r.wdUnitPersist
		p.Units[u] = &up
	}
	b, err := json.MarshalIndent(p, "", " ")
	if err == nil {
		err = atomicWrite(w.path, b, 0o600)
	}
	if err != nil {
		w.log.Warn("agent: watchdog state not saved", "err", err)
	}
}

func (w *watchdog) addEventLocked(e agentapi.WatchdogEvent) {
	w.events = append([]agentapi.WatchdogEvent{e}, w.events...)
	if len(w.events) > maxWatchdogEvents {
		w.events = w.events[:maxWatchdogEvents]
	}
}

// recoveryOn reports whether recovery is on for a unit.
func (w *watchdog) recoveryOnLocked(unit string) bool {
	return w.cfg.Enabled && !slices.Contains(w.cfg.Off, unit)
}

// setConfig stores the switches; units must be watched ones.
func (w *watchdog) setConfig(cfg agentapi.WatchdogConfig) error {
	off := []string{}
	for _, u := range cfg.Off {
		if !slices.Contains(w.units, u) {
			return fmt.Errorf("%q is not a service the watchdog watches", u)
		}
		if !slices.Contains(off, u) {
			off = append(off, u)
		}
	}
	sort.Strings(off)
	w.mu.Lock()
	defer w.mu.Unlock()
	was := w.cfg
	w.cfg = agentapi.WatchdogConfig{Enabled: cfg.Enabled, Off: off}
	if was.Enabled != w.cfg.Enabled || !slices.Equal(was.Off, off) {
		msg := "automatic recovery turned on"
		if !cfg.Enabled {
			msg = "automatic recovery turned off"
		}
		if len(off) > 0 {
			msg += "; off for " + strings.Join(off, ", ")
		}
		w.addEventLocked(agentapi.WatchdogEvent{At: w.env.now().UTC(), Unit: "", Kind: "config", Reason: msg})
		w.log.Info("agent: watchdog configuration changed", "enabled", cfg.Enabled, "off", off)
	}
	w.saveLocked()
	return nil
}

// touch records an action an operator (or a deployment) took on a unit:
// the unit is left alone for a while; a stop holds it down until it is
// started again; a start or restart forgets earlier attempts.
func (w *watchdog) touch(unit, action string) {
	if w == nil || !slices.Contains(w.units, unit) {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.runtime(unit)
	r.touched = w.env.now()
	switch action {
	case "stop", "disable":
		r.Held = true
	case "start", "restart", "reload", "enable":
		r.Held, r.GaveUp, r.Attempts, r.bad = false, false, nil, 0
	}
	w.saveLocked()
}

// run samples every service until ctx is done.
func (w *watchdog) run(ctx context.Context) {
	t := time.NewTicker(wdInterval)
	defer t.Stop()
	for {
		w.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// tick samples every service once and recovers those that need it.
func (w *watchdog) tick(ctx context.Context) {
	for _, u := range w.units {
		if ctx.Err() != nil {
			return
		}
		w.sample(ctx, u)
	}
	w.mu.Lock()
	w.running = true
	w.updated = w.env.now().UTC()
	w.mu.Unlock()
}

// judgement is what one sample of a service showed.
type judgement struct {
	state      string // an agentapi.Watch* state
	bad        bool   // a fault that counts toward recovery
	actionable bool   // recovery may act on it
	reason     string
	check      checkResult
}

func (w *watchdog) sample(ctx context.Context, unit string) {
	now := w.env.now()
	st, result, err := w.env.status(ctx, unit)
	if err != nil {
		return
	}
	w.mu.Lock()
	r := w.runtime(unit)
	touched := r.touched
	held := r.Held
	seen := r.SeenActive
	proven := r.proven
	w.mu.Unlock()

	pol := policyFor(unit)
	j := judgement{state: agentapi.WatchOK}
	// On a node of a pair the IMS services run on the active node only,
	// enabled through the HA target (never "enabled" in multi-user).
	haUnit := haManagedUnit(unit)
	haActive := haUnit && haActiveNow()
	switch {
	case haUnit && !haActive:
		j.state = agentapi.WatchNotInUse
		j.reason = "this node of the high-availability pair is not active: the service runs on the active node"
	case st.LoadState == "not-found" || (!haActive && st.UnitFileState != "enabled" && st.UnitFileState != "enabled-runtime" && st.ActiveState != "failed"):
		j.state = agentapi.WatchNotInUse
	case held:
		j.state = agentapi.WatchHeld
		j.reason = "stopped on purpose; start it to watch it again"
	case !touched.IsZero() && now.Sub(touched) < wdTouchGrace:
		j.state = agentapi.WatchSettling
	case st.ActiveState == "failed":
		j.state, j.bad, j.actionable = agentapi.WatchProblem, true, true
		j.reason = "service failed"
		if result != "" && result != "success" {
			j.reason += " (" + strings.ReplaceAll(result, "-", " ") + ")"
		}
	case st.ActiveState == "inactive":
		if seen {
			j.state, j.bad, j.actionable = agentapi.WatchProblem, true, true
			j.reason = "service stopped, and nobody asked it to"
		} else {
			j.state = agentapi.WatchSettling
		}
	case st.ActiveState == "activating" || st.ActiveState == "deactivating" || st.ActiveState == "reloading":
		j.state = agentapi.WatchSettling
		if st.SubState == "auto-restart" {
			j.state = agentapi.WatchProblem
			j.reason = "service keeps exiting; systemd is restarting it"
		}
	case st.ActiveState == "active":
		if loop := w.crashLoop(unit, st.NRestarts, now); loop != "" {
			j.state, j.reason = agentapi.WatchProblem, loop
			break
		}
		if !st.ActiveSince.IsZero() && now.Sub(st.ActiveSince) < pol.Settle {
			j.state = agentapi.WatchSettling
			break
		}
		j.check = w.env.check(ctx, unit)
		switch {
		case j.check.Name == "" || j.check.OK && j.check.Stuck == "":
		case !j.check.OK && !proven:
			// A check that never passed since the agent started may not suit
			// this configuration: it is shown, not acted on.
			j.state = agentapi.WatchProblem
			j.reason = j.check.Name + " fails (it has not passed yet, so nothing is restarted for it): " + j.check.Detail
		case !j.check.OK:
			j.state, j.bad, j.actionable = agentapi.WatchProblem, true, true
			j.reason = j.check.Name + " fails: " + j.check.Detail
		case j.check.Stuck != "":
			j.state, j.reason = agentapi.WatchProblem, j.check.Stuck
			if pol.DiameterFor > 0 {
				w.mu.Lock()
				since, ok := w.runtime(unit).closedSince[j.check.StuckKey]
				w.mu.Unlock()
				if ok && now.Sub(since) >= pol.DiameterFor {
					j.bad, j.actionable = true, true
				}
			}
		}
	}
	w.apply(ctx, unit, st, j, pol, now)
}

// crashLoop notes systemd's restarts of a running service: more than 3 in 5
// minutes is a loop to show (systemd's start limit puts it in failed, which
// the watchdog then handles).
func (w *watchdog) crashLoop(unit string, n uint32, now time.Time) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.runtime(unit)
	r.nrestarts = append(r.nrestarts, nrestartSample{now, n})
	cut := now.Add(-5 * time.Minute)
	for len(r.nrestarts) > 1 && r.nrestarts[1].at.Before(cut) {
		r.nrestarts = r.nrestarts[1:]
	}
	first := r.nrestarts[0].n
	if n > first && n-first > 3 {
		return fmt.Sprintf("service restarted %d times in 5 minutes", n-first)
	}
	return ""
}

// apply folds a judgement into the service's state and acts when due.
func (w *watchdog) apply(ctx context.Context, unit string, st agentapi.UnitStatus, j judgement, pol wdPolicy, now time.Time) {
	w.mu.Lock()
	r := w.runtime(unit)
	r.state, r.reason, r.actionable = j.state, j.reason, j.actionable
	r.checkName = j.check.Name
	if j.check.Name != "" {
		ok := j.check.OK
		r.checkOK = &ok
		if ok {
			r.proven = true
		}
	}
	if st.ActiveState == "active" {
		r.SeenActive = true
	}
	if j.check.Stuck != "" {
		if _, ok := r.closedSince[j.check.StuckKey]; !ok {
			r.closedSince[j.check.StuckKey] = now
		}
	}
	// Peers that are open again, or the service restarted, restart the clock.
	for k, since := range r.closedSince {
		if j.check.StuckKey != k || (!st.ActiveSince.IsZero() && since.Before(st.ActiveSince)) {
			delete(r.closedSince, k)
		}
	}
	healthy := j.state == agentapi.WatchOK
	if healthy {
		r.bad = 0
		if r.healthySince.IsZero() {
			r.healthySince = now
		}
		if now.Sub(r.healthySince) >= pol.Stable && (len(r.Attempts) > 0 || r.GaveUp) {
			r.Attempts, r.GaveUp = nil, false
			w.saveLocked()
		}
		w.mu.Unlock()
		return
	}
	r.healthySince = time.Time{}
	if !j.bad {
		r.bad = 0
		w.mu.Unlock()
		return
	}
	r.bad++
	on := w.recoveryOnLocked(unit)
	// Samples count even while recovery is off, so turning it on acts on a standing fault at once.
	due := r.bad >= pol.Confirm && on && now.Sub(w.started) >= wdStartGrace
	if !due {
		w.mu.Unlock()
		return
	}
	// Forget attempts older than an hour.
	keep := r.Attempts[:0]
	for _, a := range r.Attempts {
		if now.Sub(a) < time.Hour {
			keep = append(keep, a)
		}
	}
	r.Attempts = keep
	if r.GaveUp {
		w.mu.Unlock()
		return
	}
	if len(r.Attempts) >= pol.MaxPerHour {
		r.GaveUp = true
		w.addEventLocked(agentapi.WatchdogEvent{At: now.UTC(), Unit: unit, Kind: "gave_up", Reason: fmt.Sprintf("%s; %d recovery attempts in the last hour did not hold", j.reason, len(r.Attempts))})
		w.log.Warn("agent: watchdog gave up", "unit", unit, "reason", j.reason, "attempts", len(r.Attempts))
		w.saveLocked()
		w.mu.Unlock()
		return
	}
	if !r.LastAt.IsZero() && now.Sub(r.LastAt) < pol.MinGap {
		w.mu.Unlock()
		return
	}
	attempt := len(r.Attempts) + 1
	r.Attempts = append(r.Attempts, now)
	r.state = agentapi.WatchRecovering
	action := "restart"
	if st.ActiveState == "failed" {
		action = "reset-failed and start"
	}
	w.mu.Unlock()

	err := w.env.act(ctx, unit, action)
	after, _, serr := w.env.status(ctx, unit)
	ok := err == nil && serr == nil && (after.ActiveState == "active" || after.ActiveState == "activating")
	w.mu.Lock()
	defer w.mu.Unlock()
	r.LastAt, r.LastReason, r.LastOK, r.bad = now, j.reason, &ok, 0
	r.touched = w.env.now()
	ev := agentapi.WatchdogEvent{At: now.UTC(), Unit: unit, Action: action, Reason: j.reason, Attempt: attempt, Kind: "recovered"}
	if !ok {
		ev.Kind = "failed"
		if err != nil {
			ev.Reason += "; the action failed: " + err.Error()
		}
	}
	w.addEventLocked(ev)
	w.log.Warn("agent: watchdog recovered a service", "unit", unit, "action", action, "reason", j.reason, "attempt", attempt, "ok", ok)
	w.saveLocked()
}

// state is what GET /v1/watchdog returns.
func (w *watchdog) state() agentapi.WatchdogState {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.env.now()
	out := agentapi.WatchdogState{Config: w.cfg, Events: append([]agentapi.WatchdogEvent{}, w.events...),
		Components: []agentapi.WatchdogComponent{}, Running: w.running, UpdatedAt: w.updated}
	out.Config.Off = append([]string{}, w.cfg.Off...)
	for _, u := range w.units {
		r := w.rt[u]
		if r == nil {
			continue
		}
		st := r.state
		if st == "" {
			continue
		}
		on := w.recoveryOnLocked(u)
		switch {
		case r.GaveUp && st != agentapi.WatchNotInUse && st != agentapi.WatchHeld:
			st = agentapi.WatchGaveUp
		case !on && st != agentapi.WatchNotInUse && st != agentapi.WatchHeld:
			if st == agentapi.WatchOK || st == agentapi.WatchSettling {
				st = agentapi.WatchOff
			}
		}
		n := 0
		for _, a := range r.Attempts {
			if now.Sub(a) < time.Hour {
				n++
			}
		}
		c := agentapi.WatchdogComponent{Unit: u, State: st, Recovery: on, Reason: r.reason, Check: r.checkName,
			CheckOK: r.checkOK, Attempts: n, MaxAttempts: policyFor(u).MaxPerHour, LastReason: r.LastReason, LastOK: r.LastOK}
		if !r.LastAt.IsZero() {
			t := r.LastAt.UTC()
			c.LastAt = &t
		}
		if st == agentapi.WatchGaveUp && c.Reason == "" {
			c.Reason = r.LastReason
		}
		out.Components = append(out.Components, c)
	}
	return out
}

// watchdogPath is the watchdog's state file.
func watchdogPath() string { return filepath.Join(agentStateDir, "watchdog.json") }
