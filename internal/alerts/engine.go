package alerts

import (
	"fmt"
	"slices"
	"sort"
	"time"
)

// Condition is something that is wrong now.
type Condition struct {
	Rule   string
	Key    string // unique within the rule
	Title  string
	Detail string
}

// Observation is what the sources report in one round.
type Observation struct {
	// Conditions are the problems present now, for the state rules.
	Conditions []Condition
	// Known lists the state rules whose source could be read. A rule that
	// is not listed keeps its alerts as they are: an unreadable source is
	// not a recovery.
	Known map[string]bool
	// Events are one-off occurrences (a job failed), for the event rules.
	Events []Condition
	// JobCursor is how far failed jobs have been looked at (Unix
	// milliseconds); JobCursorSet says it was read.
	JobCursor    uint64
	JobCursorSet bool
}

// Tracked is a condition the evaluator has seen.
type Tracked struct {
	Rule     string    `json:"rule"`
	Key      string    `json:"key"`
	Title    string    `json:"title"`
	Detail   string    `json:"detail"`
	Severity string    `json:"severity"`
	Since    time.Time `json:"since" doc:"When the condition was first seen"`
	Firing   bool      `json:"firing" doc:"The hold-down has passed and an alert was sent"`
	LastSent time.Time `json:"last_sent"`
}

// State is the evaluator's memory; it survives restarts.
type State struct {
	Active       map[string]*Tracked `json:"active"`
	JobCursor    uint64              `json:"job_cursor"`
	JobCursorSet bool                `json:"job_cursor_set"`
}

// Notice is a message to send, with the rule that raised it.
type Notice struct {
	Msg  Message
	Rule Rule
}

func trackKey(c Condition) string { return c.Rule + "|" + c.Key }

// Step moves the state on by one observation and returns the messages to
// send: firing once the hold-down has passed, a reminder every repeat
// interval while it lasts, resolved when it clears.
func Step(st *State, now time.Time, obs Observation, rules []Rule) []Notice {
	byID := map[string]Rule{}
	for _, r := range rules {
		byID[r.ID] = r
	}
	if st.Active == nil {
		st.Active = map[string]*Tracked{}
	}
	var out []Notice
	notice := func(r Rule, t Tracked, state string) {
		out = append(out, Notice{Rule: r, Msg: Message{Title: t.Title, Detail: t.Detail, Severity: r.Severity, State: state, Rule: r.ID, Key: t.Key, At: now}})
	}
	present := map[string]bool{}
	conds := slices.Clone(obs.Conditions)
	sort.SliceStable(conds, func(i, j int) bool { return trackKey(conds[i]) < trackKey(conds[j]) })
	for _, c := range conds {
		r, ok := byID[c.Rule]
		if !ok || !r.Enabled {
			continue
		}
		k := trackKey(c)
		present[k] = true
		t := st.Active[k]
		if t == nil {
			t = &Tracked{Rule: c.Rule, Key: c.Key, Since: now}
			st.Active[k] = t
		}
		t.Title, t.Detail, t.Severity = c.Title, c.Detail, r.Severity
		switch {
		case !t.Firing && now.Sub(t.Since) >= time.Duration(r.HoldMinutes)*time.Minute:
			t.Firing, t.LastSent = true, now
			notice(r, *t, StateFiring)
		case t.Firing && r.RepeatMinutes > 0 && now.Sub(t.LastSent) >= time.Duration(r.RepeatMinutes)*time.Minute:
			t.LastSent = now
			notice(r, *t, StateReminder)
		}
	}
	keys := make([]string, 0, len(st.Active))
	for k := range st.Active {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t := st.Active[k]
		if present[k] {
			continue
		}
		r, ok := byID[t.Rule]
		if ok && r.Enabled && !obs.Known[t.Rule] {
			continue
		}
		if t.Firing && ok && r.Enabled && r.NotifyResolved {
			done := *t
			done.Detail = fmt.Sprintf("Cleared after %s. It was: %s", now.Sub(t.Since).Round(time.Minute), t.Detail)
			notice(r, done, StateResolved)
		}
		delete(st.Active, k)
	}
	for _, c := range obs.Events {
		if r, ok := byID[c.Rule]; ok && r.Enabled {
			notice(r, Tracked{Key: c.Key, Title: c.Title, Detail: c.Detail}, StateEvent)
		}
	}
	if obs.JobCursorSet && (obs.JobCursor > st.JobCursor || !st.JobCursorSet) {
		st.JobCursor, st.JobCursorSet = obs.JobCursor, true
	}
	return out
}

// RegTracker remembers how many phones were registered, to spot a sharp
// drop against the highest count of the recent past.
type RegTracker struct {
	samples []regSample
}

type regSample struct {
	at time.Time
	n  int
}

const regKeep = 24 * time.Hour

// Observe records the count and says whether it fell by at least
// percent against the highest count in the last window.
func (t *RegTracker) Observe(now time.Time, n, percent int, window time.Duration) (bool, string) {
	t.samples = append(t.samples, regSample{now, n})
	cut := 0
	for cut < len(t.samples) && now.Sub(t.samples[cut].at) > regKeep {
		cut++
	}
	t.samples = t.samples[cut:]
	peak := 0
	for _, s := range t.samples {
		if now.Sub(s.at) <= window && s.n > peak {
			peak = s.n
		}
	}
	if peak == 0 || n >= peak {
		return false, ""
	}
	if n == 0 {
		return true, fmt.Sprintf("No phone is registered; the highest count in the last %s was %d.", humanDur(window), peak)
	}
	drop := (peak - n) * 100 / peak
	if drop >= percent {
		return true, fmt.Sprintf("%d phones are registered, %d%% fewer than the highest count (%d) in the last %s.", n, drop, peak, humanDur(window))
	}
	return false, ""
}

func humanDur(d time.Duration) string {
	if d >= time.Hour && d%time.Hour == 0 {
		return fmt.Sprintf("%d h", int(d/time.Hour))
	}
	return fmt.Sprintf("%d min", int(d/time.Minute))
}
