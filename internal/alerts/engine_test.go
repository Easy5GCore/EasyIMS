package alerts

import (
	"strings"
	"testing"
	"time"
)

func rule(id string, mod func(*Rule)) Rule {
	r := Rule{ID: id, Enabled: true, Severity: SevCritical, NotifyResolved: true}
	if mod != nil {
		mod(&r)
	}
	return r
}

func cond(rule, key string) Condition {
	return Condition{Rule: rule, Key: key, Title: key + " is down", Detail: "detail of " + key}
}

func states(ns []Notice) []string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Msg.State+":"+n.Msg.Key)
	}
	return out
}

func TestHoldDownRepeatAndResolve(t *testing.T) {
	rules := []Rule{rule("function_down", func(r *Rule) { r.HoldMinutes = 5; r.RepeatMinutes = 30 })}
	st := &State{}
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	obs := Observation{Conditions: []Condition{cond("function_down", "scscf")}, Known: map[string]bool{"function_down": true}}

	if got := Step(st, t0, obs, rules); len(got) != 0 {
		t.Fatalf("fired before the hold-down: %v", states(got))
	}
	if got := Step(st, t0.Add(4*time.Minute), obs, rules); len(got) != 0 {
		t.Fatalf("fired before the hold-down: %v", states(got))
	}
	got := Step(st, t0.Add(5*time.Minute), obs, rules)
	if len(got) != 1 || got[0].Msg.State != StateFiring || got[0].Msg.Severity != SevCritical {
		t.Fatalf("want one firing alert, got %v", states(got))
	}
	if got := Step(st, t0.Add(20*time.Minute), obs, rules); len(got) != 0 {
		t.Fatalf("repeated too early: %v", states(got))
	}
	got = Step(st, t0.Add(35*time.Minute), obs, rules)
	if len(got) != 1 || got[0].Msg.State != StateReminder {
		t.Fatalf("want a reminder, got %v", states(got))
	}
	got = Step(st, t0.Add(40*time.Minute), Observation{Known: map[string]bool{"function_down": true}}, rules)
	if len(got) != 1 || got[0].Msg.State != StateResolved || !strings.Contains(got[0].Msg.Detail, "Cleared after") {
		t.Fatalf("want a resolved message, got %v", states(got))
	}
	if len(st.Active) != 0 {
		t.Fatal("state not cleared")
	}
}

func TestFlapWithinHoldDownNeverAlerts(t *testing.T) {
	rules := []Rule{rule("function_down", func(r *Rule) { r.HoldMinutes = 5 })}
	st := &State{}
	t0 := time.Now().UTC()
	known := map[string]bool{"function_down": true}
	Step(st, t0, Observation{Conditions: []Condition{cond("function_down", "hss")}, Known: known}, rules)
	// It clears before the hold-down ends: nothing was sent, so no resolved message either.
	if got := Step(st, t0.Add(2*time.Minute), Observation{Known: known}, rules); len(got) != 0 {
		t.Fatalf("got %v", states(got))
	}
	// Coming back restarts the hold-down.
	Step(st, t0.Add(3*time.Minute), Observation{Conditions: []Condition{cond("function_down", "hss")}, Known: known}, rules)
	if got := Step(st, t0.Add(7*time.Minute), Observation{Conditions: []Condition{cond("function_down", "hss")}, Known: known}, rules); len(got) != 0 {
		t.Fatalf("hold-down did not restart: %v", states(got))
	}
}

func TestUnreadableSourceKeepsAlert(t *testing.T) {
	rules := []Rule{rule("backup_failed", nil)}
	st := &State{}
	t0 := time.Now().UTC()
	Step(st, t0, Observation{Conditions: []Condition{cond("backup_failed", "full.t1")}, Known: map[string]bool{"backup_failed": true}}, rules)
	// The source can't be read: not a recovery.
	if got := Step(st, t0.Add(time.Minute), Observation{}, rules); len(got) != 0 || len(st.Active) != 1 {
		t.Fatalf("an unreadable source resolved the alert: %v", states(got))
	}
}

func TestDisabledRuleAndNoResolvedMessage(t *testing.T) {
	st := &State{}
	t0 := time.Now().UTC()
	known := map[string]bool{"a": true, "b": true}
	rules := []Rule{rule("a", func(r *Rule) { r.Enabled = false }), rule("b", func(r *Rule) { r.NotifyResolved = false })}
	got := Step(st, t0, Observation{Conditions: []Condition{cond("a", "x"), cond("b", "y")}, Known: known}, rules)
	if len(got) != 1 || got[0].Msg.Key != "y" {
		t.Fatalf("got %v", states(got))
	}
	if got := Step(st, t0.Add(time.Minute), Observation{Known: known}, rules); len(got) != 0 {
		t.Fatalf("resolved message sent although it is off: %v", states(got))
	}
}

func TestEventsAndJobCursor(t *testing.T) {
	rules := []Rule{rule("job_failed", nil)}
	st := &State{}
	obs := Observation{Events: []Condition{cond("job_failed", "job.7")}, JobCursor: 7, JobCursorSet: true}
	got := Step(st, time.Now(), obs, rules)
	if len(got) != 1 || got[0].Msg.State != StateEvent {
		t.Fatalf("got %v", states(got))
	}
	if !st.JobCursorSet || st.JobCursor != 7 {
		t.Fatalf("cursor %+v", st)
	}
	rules[0].Enabled = false
	if got := Step(st, time.Now(), obs, rules); len(got) != 0 {
		t.Fatal("a disabled event rule sent")
	}
}

func TestRegisteredDrop(t *testing.T) {
	var tr RegTracker
	t0 := time.Now()
	w := time.Hour
	if f, _ := tr.Observe(t0, 0, 50, w); f {
		t.Fatal("zero with no history is not a drop")
	}
	tr.Observe(t0.Add(time.Minute), 10, 50, w)
	if f, _ := tr.Observe(t0.Add(2*time.Minute), 7, 50, w); f {
		t.Fatal("30% is below the threshold")
	}
	f, d := tr.Observe(t0.Add(3*time.Minute), 4, 50, w)
	if !f || !strings.Contains(d, "60% fewer") {
		t.Fatalf("got %v %q", f, d)
	}
	f, d = tr.Observe(t0.Add(4*time.Minute), 0, 50, w)
	if !f || !strings.Contains(d, "No phone is registered") {
		t.Fatalf("got %v %q", f, d)
	}
	// After the window the old peak no longer counts.
	if f, _ := tr.Observe(t0.Add(3*time.Hour), 0, 50, w); f {
		t.Fatal("an old peak still counts")
	}
}

func TestValidate(t *testing.T) {
	good := Channel{Name: "ops", Type: KindEmail, Host: "smtp.example.test", Security: SecSTARTTLS, From: "a@example.test", To: []string{"b@example.test"}, Username: "u"}
	if err := good.Validate("pw", false); err != nil {
		t.Fatal(err)
	}
	if err := good.Validate("", false); err == nil {
		t.Fatal("a username without a password passed")
	}
	if err := good.Validate("", true); err != nil {
		t.Fatal(err)
	}
	bad := good
	bad.To = []string{"nope"}
	if bad.Validate("pw", false) == nil {
		t.Fatal("bad recipient passed")
	}
	if (Channel{Name: "w", Type: KindWebhook}).Validate("", false) == nil {
		t.Fatal("webhook without URL passed")
	}
	if (Channel{Name: "w", Type: KindWebhook}).Validate("ftp://x", false) == nil {
		t.Fatal("ftp URL passed")
	}
	if (Channel{Name: "t", Type: KindTelegram, ChatID: "-100123"}).Validate("123456:"+strings.Repeat("a", 30), false) != nil {
		t.Fatal("good telegram rejected")
	}
	if (Channel{Name: "t", Type: KindTelegram, ChatID: "x"}).Validate("123456:"+strings.Repeat("a", 30), false) == nil {
		t.Fatal("bad chat id passed")
	}
	if (Channel{Name: "n", Type: KindNtfy, Topic: "bad topic"}).Validate("", false) == nil {
		t.Fatal("bad topic passed")
	}
}

func TestRuleValidation(t *testing.T) {
	for _, r := range DefaultRules() {
		if err := ValidateRule(r); err != nil {
			t.Errorf("default %s: %v", r.ID, err)
		}
	}
	if ValidateRule(Rule{ID: "nope", Severity: SevInfo}) == nil {
		t.Fatal("unknown rule passed")
	}
}
