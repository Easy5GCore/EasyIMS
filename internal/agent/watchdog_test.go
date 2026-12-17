package agent

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

type wdFake struct {
	now    time.Time
	st     agentapi.UnitStatus
	result string
	check  checkResult
	acts   []string
	// healAfterAct makes an action leave the unit active.
	healAfterAct bool
}

func (f *wdFake) env() wdEnv {
	return wdEnv{
		now:    func() time.Time { return f.now },
		status: func(context.Context, string) (agentapi.UnitStatus, string, error) { return f.st, f.result, nil },
		act: func(_ context.Context, u, a string) error {
			f.acts = append(f.acts, a)
			if f.healAfterAct {
				f.st.ActiveState, f.st.SubState = "active", "running"
				f.st.ActiveSince = f.now
			}
			return nil
		},
		check: func(context.Context, string) checkResult { return f.check },
	}
}

func newTestWD(t *testing.T, unit string, f *wdFake) *watchdog {
	t.Helper()
	f.now = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	f.st = agentapi.UnitStatus{Name: unit, LoadState: "loaded", ActiveState: "active", SubState: "running", UnitFileState: "enabled",
		ActiveSince: f.now.Add(-time.Hour)}
	w := newWatchdog(slog.New(slog.NewTextHandler(io.Discard, nil)), f.env(), []string{unit}, filepath.Join(t.TempDir(), "wd.json"))
	return w
}

// advance runs n samples, 15 seconds apart.
func advance(w *watchdog, f *wdFake, n int) {
	for i := 0; i < n; i++ {
		f.now = f.now.Add(wdInterval)
		w.tick(context.Background())
	}
}

const kam = "kamailio-scscf.service"

func TestFailedUnitIsRecoveredAfterConfirmation(t *testing.T) {
	f := &wdFake{healAfterAct: true}
	w := newTestWD(t, kam, f)
	advance(w, f, 8) // past the start grace, healthy
	if len(f.acts) != 0 {
		t.Fatalf("acted on a healthy service: %v", f.acts)
	}
	f.st.ActiveState, f.st.SubState = "failed", "failed"
	f.result = "start-limit-hit"
	advance(w, f, 2)
	if len(f.acts) != 0 {
		t.Fatalf("acted before the fault was confirmed: %v", f.acts)
	}
	advance(w, f, 1)
	if len(f.acts) != 1 || f.acts[0] != "reset-failed and start" {
		t.Fatalf("acts = %v", f.acts)
	}
	ev := w.state().Events
	if len(ev) != 1 || ev[0].Kind != "recovered" || ev[0].Attempt != 1 || ev[0].Unit != kam {
		t.Fatalf("events = %+v", ev)
	}
	if ev[0].Reason == "" {
		t.Fatal("no reason logged")
	}
}

func TestNothingBeforeStartGrace(t *testing.T) {
	f := &wdFake{healAfterAct: true}
	w := newTestWD(t, kam, f)
	f.st.ActiveState = "failed"
	advance(w, f, 5) // 75 s < 90 s
	if len(f.acts) != 0 {
		t.Fatalf("acted during the start grace: %v", f.acts)
	}
}

func TestGivesUpAfterBoundedAttempts(t *testing.T) {
	f := &wdFake{} // the action does not help
	w := newTestWD(t, "pyhss-hss.service", f)
	advance(w, f, 8)
	f.st.ActiveState = "failed"
	advance(w, f, 200) // 50 minutes
	// Three attempts per hour, at least a minute apart; then it stops.
	if len(f.acts) != 3 {
		t.Fatalf("attempts = %d, want 3", len(f.acts))
	}
	st := w.state()
	if st.Components[0].State != agentapi.WatchGaveUp {
		t.Fatalf("state = %s", st.Components[0].State)
	}
	gave := 0
	for _, e := range st.Events {
		if e.Kind == "gave_up" {
			gave++
		}
	}
	if gave != 1 {
		t.Fatalf("gave_up events = %d, want exactly one", gave)
	}
	// An operator starting it forgets the attempts: the watchdog watches again.
	w.touch("pyhss-hss.service", "start")
	f.st.ActiveState = "active"
	f.now = f.now.Add(10 * time.Minute)
	w.tick(context.Background())
	if c := w.state().Components[0]; c.State == agentapi.WatchGaveUp || c.Attempts != 0 {
		t.Fatalf("component after an operator start: %+v", c)
	}
}

func TestSwitchesStopRecovery(t *testing.T) {
	f := &wdFake{healAfterAct: true}
	w := newTestWD(t, kam, f)
	advance(w, f, 8)
	f.st.ActiveState = "failed"
	if err := w.setConfig(agentapi.WatchdogConfig{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	advance(w, f, 10)
	if len(f.acts) != 0 {
		t.Fatalf("acted with recovery off: %v", f.acts)
	}
	// Back on: the standing fault is handled at once.
	_ = w.setConfig(agentapi.WatchdogConfig{Enabled: true, Off: []string{kam}})
	advance(w, f, 5)
	if len(f.acts) != 0 {
		t.Fatalf("acted with recovery off for this service: %v", f.acts)
	}
	_ = w.setConfig(agentapi.WatchdogConfig{Enabled: true})
	advance(w, f, 1)
	if len(f.acts) != 1 {
		t.Fatalf("acts = %v", f.acts)
	}
	if err := w.setConfig(agentapi.WatchdogConfig{Enabled: true, Off: []string{"mystery.service"}}); err == nil {
		t.Fatal("accepted a unit that is not watched")
	}
}

func TestOperatorStopHoldsTheUnit(t *testing.T) {
	f := &wdFake{healAfterAct: true}
	w := newTestWD(t, kam, f)
	advance(w, f, 8)
	w.touch(kam, "stop")
	f.st.ActiveState, f.st.SubState = "inactive", "dead"
	advance(w, f, 40)
	if len(f.acts) != 0 {
		t.Fatalf("restarted a unit an operator stopped: %v", f.acts)
	}
	if got := w.state().Components[0].State; got != agentapi.WatchHeld {
		t.Fatalf("state = %s", got)
	}
}

func TestUnexpectedStopIsRecovered(t *testing.T) {
	f := &wdFake{healAfterAct: true}
	w := newTestWD(t, kam, f)
	advance(w, f, 8)
	f.st.ActiveState, f.st.SubState = "inactive", "dead"
	advance(w, f, 3)
	if len(f.acts) != 1 || f.acts[0] != "restart" {
		t.Fatalf("acts = %v", f.acts)
	}
}

func TestUnitsNotEnabledAreNotWatched(t *testing.T) {
	f := &wdFake{}
	w := newTestWD(t, "asterisk.service", f)
	f.st.UnitFileState, f.st.ActiveState = "disabled", "inactive"
	advance(w, f, 20)
	if len(f.acts) != 0 {
		t.Fatalf("acted on a disabled unit: %v", f.acts)
	}
	if got := w.state().Components[0].State; got != agentapi.WatchNotInUse {
		t.Fatalf("state = %s", got)
	}
}

func TestLivenessCheckMustHavePassedOnce(t *testing.T) {
	f := &wdFake{healAfterAct: true}
	w := newTestWD(t, kam, f)
	f.check = checkResult{Name: "SIP OPTIONS on its own listener", OK: false, Detail: "no answer"}
	advance(w, f, 30)
	if len(f.acts) != 0 {
		t.Fatalf("restarted for a check that never passed: %v", f.acts)
	}
	c := w.state().Components[0]
	if c.State != agentapi.WatchProblem || c.CheckOK == nil || *c.CheckOK {
		t.Fatalf("component = %+v", c)
	}
	// Once it has passed, a persistent failure restarts the service.
	f.check.OK = true
	advance(w, f, 2)
	f.check.OK = false
	advance(w, f, 2)
	if len(f.acts) != 0 {
		t.Fatalf("acted before the failure persisted: %v", f.acts)
	}
	advance(w, f, 1)
	if len(f.acts) != 1 || f.acts[0] != "restart" {
		t.Fatalf("acts = %v", f.acts)
	}
}

func TestPCSCFIsRestartedLeast(t *testing.T) {
	const pcscf = "kamailio-pcscf.service"
	f := &wdFake{} // restarts do not help
	w := newTestWD(t, pcscf, f)
	f.check = checkResult{Name: "SIP OPTIONS on its own listener", OK: true}
	advance(w, f, 8)
	f.check.OK = false
	advance(w, f, 7) // 7 failed samples: below its confirmation
	if len(f.acts) != 0 {
		t.Fatalf("P-CSCF restarted too early: %v", f.acts)
	}
	advance(w, f, 1)
	if len(f.acts) != 1 {
		t.Fatalf("acts = %v", f.acts)
	}
	// The next attempt is at least 10 minutes later, and at most two per hour.
	advance(w, f, 30) // 7.5 minutes
	if len(f.acts) != 1 {
		t.Fatalf("second P-CSCF restart within its gap: %v", f.acts)
	}
	advance(w, f, 200)
	if len(f.acts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(f.acts))
	}
	if w.state().Components[0].State != agentapi.WatchGaveUp {
		t.Fatalf("state = %s", w.state().Components[0].State)
	}
}

func TestDiameterPeerStuckClosedRestartsOnlyLate(t *testing.T) {
	f := &wdFake{healAfterAct: true}
	w := newTestWD(t, kam, f)
	f.check = checkResult{Name: "SIP OPTIONS on its own listener", OK: true}
	advance(w, f, 8)
	f.check.Stuck, f.check.StuckKey = "Diameter peer hss is closed although its port answers", "hss"
	advance(w, f, 40) // 10 minutes
	if len(f.acts) != 0 {
		t.Fatalf("restarted for a Diameter peer after 10 minutes: %v", f.acts)
	}
	if c := w.state().Components[0]; c.State != agentapi.WatchProblem {
		t.Fatalf("a stuck peer is not shown: %+v", c)
	}
	advance(w, f, 30) // past 15 minutes
	if len(f.acts) < 1 {
		t.Fatal("never restarted a CSCF whose Diameter peer stayed closed")
	}
	// The P-CSCF never restarts for Diameter.
	g := &wdFake{}
	pw := newTestWD(t, "kamailio-pcscf.service", g)
	g.check = checkResult{Name: "SIP OPTIONS on its own listener", OK: true, Stuck: "peer closed", StuckKey: "pcrf"}
	advance(pw, g, 400)
	if len(g.acts) != 0 {
		t.Fatalf("P-CSCF restarted for Diameter: %v", g.acts)
	}
}

func TestCrashLoopIsShownNotActedOn(t *testing.T) {
	f := &wdFake{}
	w := newTestWD(t, kam, f)
	advance(w, f, 8)
	for i := 0; i < 6; i++ {
		f.st.NRestarts++
		advance(w, f, 1)
	}
	if len(f.acts) != 0 {
		t.Fatalf("acted on a crash loop that systemd still handles: %v", f.acts)
	}
	c := w.state().Components[0]
	if c.State != agentapi.WatchProblem || c.Reason == "" {
		t.Fatalf("component = %+v", c)
	}
}

func TestStatePersistsAcrossRestart(t *testing.T) {
	f := &wdFake{healAfterAct: true}
	w := newTestWD(t, kam, f)
	advance(w, f, 8)
	f.st.ActiveState = "failed"
	advance(w, f, 3)
	_ = w.setConfig(agentapi.WatchdogConfig{Enabled: true, Off: []string{kam}})
	w2 := newWatchdog(slog.New(slog.NewTextHandler(io.Discard, nil)), f.env(), []string{kam}, w.path)
	st := w2.state()
	if len(st.Events) < 2 || st.Config.Enabled != true || len(st.Config.Off) != 1 {
		t.Fatalf("reloaded state = %+v", st)
	}
	if got := w2.runtime(kam).Attempts; len(got) != 1 {
		t.Fatalf("attempts after reload = %d", len(got))
	}
}
