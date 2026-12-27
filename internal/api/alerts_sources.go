package api

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/alerts"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/osupdate"
	"github.com/paulmataruso/easyims/internal/testphone"
)

// The alert evaluator's inputs (ADR-0042): the Health page's checks, the
// Overview's registered count, the scheduled backups' last runs, the test
// phone's status and failed jobs. It only reads what those pages read.

type alertRuntime struct {
	svc *alerts.Service
	mu  sync.Mutex // guards reg
	reg alerts.RegTracker
	// since is when a standby first saw each condition (rule/key), kept in
	// memory only: a standby has no database to hold alert state in.
	since map[string]time.Time
}

func (s *Server) initAlerts() {
	if s.d.DB == nil {
		return
	}
	s.alerts.svc = &alerts.Service{Store: alerts.NewStore(s.d.DB), Log: s.d.Log, Gather: s.alertGather}
	if s.d.Live != nil {
		s.alerts.svc.Changed = func() { s.d.Live.Changed("status:alerts") }
	}
	if s.d.Secrets != nil {
		s.alerts.svc.Secrets = s.d.Secrets
	}
}

// RunAlerts evaluates the alert rules until ctx ends.
func (s *Server) RunAlerts(ctx context.Context) {
	if s.alerts.svc == nil || s.d.Log == nil {
		return
	}
	s.alerts.svc.Run(ctx)
}

func ruleByID(rules []alerts.Rule, id string) alerts.Rule {
	for _, r := range rules {
		if r.ID == id {
			return r
		}
	}
	return alerts.Rule{ID: id}
}

// alertGather reads every source. A source that can't be read leaves its
// rules out of Known, so what is firing for them stays as it is.
func (s *Server) alertGather(ctx context.Context, rules []alerts.Rule, jobCursor uint64, jobCursorSet bool) (alerts.Observation, error) {
	obs := alerts.Observation{Known: map[string]bool{}}
	now := time.Now().UTC()
	known := func(ids ...string) {
		for _, id := range ids {
			obs.Known[id] = true
		}
	}

	var h *ims.Health
	if s.d.IMS != nil && s.d.Agent != nil {
		hctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		var err error
		h, err = s.d.IMS.Health(hctx, s.d.Agent)
		cancel()
		if err != nil {
			s.d.Log.Debug("alerts: the health checks failed", "err", err)
			h = nil
		}
	}
	if h != nil {
		known("function_down", "function_warn", "diameter_peer_down", "epdg_check", "crash_loop")
		obs.Conditions = append(obs.Conditions, healthConditions(h, now, ruleByID(rules, "crash_loop"))...)
	}

	if s.d.IMS != nil && s.d.Agent != nil {
		if o, err := s.overviewCached(ctx); err == nil && o.Registered.Available {
			known("registered_drop")
			r := ruleByID(rules, "registered_drop")
			if r.Threshold > 0 && r.WindowMinutes > 0 {
				s.alerts.mu.Lock()
				drop, detail := s.alerts.reg.Observe(now, int(o.Registered.Value), r.Threshold, time.Duration(r.WindowMinutes)*time.Minute)
				s.alerts.mu.Unlock()
				if drop {
					obs.Conditions = append(obs.Conditions, alerts.Condition{Rule: "registered_drop", Key: "registered", Title: "Registered phones dropped", Detail: detail})
				}
			}
		}
	}

	if s.d.Agent != nil {
		octx, cancel := context.WithTimeout(ctx, 90*time.Second)
		rep, err := s.d.Agent.OSUpdates(octx)
		cancel()
		if err == nil && rep.Error == "" && !rep.NeedrestartMissing {
			known("os_restart_pending")
			obs.Conditions = append(obs.Conditions, osUpdateConditions(*rep)...)
		}
	}

	if s.d.DB != nil {
		if st, err := s.backupStatus(ctx, now); err == nil {
			known("backup_failed")
			obs.Conditions = append(obs.Conditions, backupConditions(st)...)
		}
	}

	if s.d.TestPhone != nil {
		if st, err := s.d.TestPhone.Status(ctx); err == nil {
			known("testphone_failing")
			obs.Conditions = append(obs.Conditions, testphoneConditions(st)...)
		}
	}

	if s.d.Jobs != nil {
		if list, err := s.d.Jobs.List(ctx, "", 200); err == nil {
			known("job_failed")
			obs.Events, obs.JobCursor, obs.JobCursorSet = failedJobEvents(list, now, jobCursor, jobCursorSet)
		}
	}
	return obs, nil
}

// osUpdateConditions raises one alert while updates wait for a restart or a
// reboot (and one while the update policy files are damaged).
func osUpdateConditions(rep osupdate.Report) []alerts.Condition {
	var out []alerts.Condition
	if rep.Pending() {
		var what []string
		if n := len(rep.Services); n > 0 {
			what = append(what, fmt.Sprintf("%d service(s) run on outdated libraries (%s)", n, strings.Join(rep.Services, ", ")))
		}
		if rep.RebootRequired || rep.KernelState == osupdate.KernelVersionPending || rep.KernelState == osupdate.KernelABIUpdate || rep.MicrocodePending {
			what = append(what, "a reboot is pending")
		}
		out = append(out, alerts.Condition{Rule: "os_restart_pending", Key: "pending", Title: "OS updates wait for a restart or reboot",
			Detail: strings.Join(what, "; ") + ". Restart them from System, Host, Operating system updates when calls may end."})
	}
	if !rep.PolicyOK {
		out = append(out, alerts.Condition{Rule: "os_restart_pending", Key: "policy", Title: "The OS update policy is not in place",
			Detail: strings.Join(rep.PolicyProblems, "; ") + ". Run install.sh again: until then Ubuntu may restart services by itself."})
	}
	return out
}

func healthConditions(h *ims.Health, now time.Time, crash alerts.Rule) []alerts.Condition {
	var out []alerts.Condition
	if !h.Deployed {
		return nil
	}
	for _, f := range h.Functions {
		switch f.Status {
		case "down", "warn":
		default:
			continue
		}
		detail := strings.Join(f.Problems, "; ")
		if detail == "" {
			detail = "Its status on the Health page is " + f.Status + "."
		}
		rule, word := "function_down", "down"
		if f.Status == "warn" {
			rule, word = "function_warn", "needs attention"
		}
		if f.Key == "backup" || f.Key == "testphone" {
			continue // their own rules
		}
		out = append(out, alerts.Condition{Rule: rule, Key: f.Key, Title: fmt.Sprintf("%s is %s", f.Name, word), Detail: detail})
	}
	for _, p := range h.Peers {
		if p.Up || p.Disabled {
			continue
		}
		detail := fmt.Sprintf("State: %s.", p.State)
		if len(p.Apps) > 0 {
			detail += " Applications: " + strings.Join(p.Apps, ", ") + "."
		}
		out = append(out, alerts.Condition{Rule: "diameter_peer_down", Key: p.From + ">" + p.Peer,
			Title: fmt.Sprintf("Diameter peer %s is down (seen from %s)", p.Peer, p.From), Detail: detail})
	}
	if e := h.WiFi.EPDG; e != nil && e.Status == "fail" {
		out = append(out, alerts.Condition{Rule: "epdg_check", Key: "epdg", Title: "The ePDG check is failing (" + e.Target + ")", Detail: e.Summary})
	}
	if crash.Threshold > 0 && crash.WindowMinutes > 0 {
		cut := now.Add(-time.Duration(crash.WindowMinutes) * time.Minute)
		for _, f := range h.Functions {
			if f.Crashes == nil {
				continue
			}
			n, units := 0, map[string]bool{}
			for _, c := range f.Crashes.Items {
				if !c.Acknowledged && c.At.After(cut) {
					n++
					units[c.Unit] = true
				}
			}
			if n < crash.Threshold {
				continue
			}
			names := []string{}
			for u := range units {
				names = append(names, u)
			}
			sort.Strings(names)
			out = append(out, alerts.Condition{Rule: "crash_loop", Key: f.Key,
				Title:  fmt.Sprintf("%s crashed %d times in %d minutes", f.Name, n, crash.WindowMinutes),
				Detail: "Services: " + strings.Join(names, ", ") + ". Look at the crash list on the Health page."})
		}
	}
	return out
}

func backupConditions(st *BackupStatus) []alerts.Condition {
	var out []alerts.Condition
	for _, k := range st.Kinds {
		if !k.Enabled {
			continue
		}
		label := "Full backup"
		if k.Kind == "subscribers" {
			label = "Subscriber backup"
		}
		if k.Stale {
			detail := "No good backup was made for more than twice the interval."
			if k.LastGood != nil && k.LastGood.Finished != nil {
				detail = "The last good one is from " + k.LastGood.Finished.UTC().Format("2006-01-02 15:04 UTC") + ", more than twice the interval ago."
			}
			out = append(out, alerts.Condition{Rule: "backup_failed", Key: k.Kind + ".stale", Title: label + ": no recent good backup", Detail: detail})
		}
		lr := k.LastRun
		if lr == nil || lr.Finished == nil || lr.OK {
			continue
		}
		failedUpload := false
		for _, u := range lr.Uploads {
			if !u.OK {
				failedUpload = true
				out = append(out, alerts.Condition{Rule: "backup_failed", Key: k.Kind + "." + u.TargetID,
					Title:  fmt.Sprintf("%s: upload to %s failed", label, u.TargetName),
					Detail: u.Error})
			}
		}
		if !failedUpload {
			out = append(out, alerts.Condition{Rule: "backup_failed", Key: k.Kind + ".run", Title: label + " failed", Detail: lr.Error})
		}
	}
	return out
}

func testphoneConditions(st *testphone.TestPhoneStatus) []alerts.Condition {
	if st.State != testphone.StateFailing && st.State != testphone.StateStale {
		return nil
	}
	detail := st.Message
	if st.Last != nil && !st.Last.OK && st.Last.Error != "" {
		detail += ": " + st.Last.Error
	}
	title := "The scheduled test call is failing"
	if st.State == testphone.StateStale {
		title = "The scheduled test call has stopped running"
	}
	return []alerts.Condition{{Rule: "testphone_failing", Key: "testphone", Title: title, Detail: detail}}
}

// failedJobEvents reports the jobs that failed since the last round. The
// cursor is a time (Unix milliseconds): a job that finishes after a newer
// one is still seen. The first round only sets it.
func failedJobEvents(list []jobs.Job, now time.Time, cursor uint64, set bool) ([]alerts.Condition, uint64, bool) {
	next := uint64(now.UnixMilli())
	if !set {
		return nil, next, true
	}
	var out []alerts.Condition
	for i := len(list) - 1; i >= 0; i-- {
		j := list[i]
		if j.Status != jobs.StatusFailed || j.FinishedAt == nil || strings.HasPrefix(j.Kind, "backup.") {
			continue
		}
		at := uint64(j.FinishedAt.UnixMilli())
		if at <= cursor || at > next {
			continue
		}
		detail := j.Error
		if j.Summary != "" {
			detail = strings.TrimSpace(j.Summary + " " + detail)
		}
		out = append(out, alerts.Condition{Rule: "job_failed", Key: fmt.Sprintf("job.%d", j.ID), Title: "Job failed: " + j.Title, Detail: detail})
	}
	return out, next, true
}

// standbyActiveAlerts is GET /alerts/active on a standby. The replica is
// read only, so there is no evaluator, no hold-down and nothing sent: the
// node's own conditions are computed at each call and EasyManager's alert
// engine does the rest. Only what the node reports about itself counts: the
// OS update report. The IMS health checks, backups, test phone and jobs
// describe the active node's service, which a standby does not run.
func (s *Server) standbyActiveAlerts(ctx context.Context) []ActiveAlert {
	out := []ActiveAlert{}
	if s.d.Agent == nil {
		return out
	}
	octx, cancel := context.WithTimeout(ctx, 20*time.Second)
	rep, err := s.d.Agent.OSUpdates(octx)
	cancel()
	if err != nil || rep == nil || rep.Error != "" || rep.NeedrestartMissing {
		return out
	}
	now := time.Now().UTC()
	sev, title := alerts.SevInfo, "OS update waiting for a restart or reboot"
	for _, c := range alerts.Catalog {
		if c.Info.ID == "os_restart_pending" {
			sev, title = c.Default.Severity, c.Info.Title
		}
	}
	s.alerts.mu.Lock()
	defer s.alerts.mu.Unlock()
	seen := map[string]bool{}
	if s.alerts.since == nil {
		s.alerts.since = map[string]time.Time{}
	}
	for _, c := range osUpdateConditions(*rep) {
		k := c.Rule + "/" + c.Key
		seen[k] = true
		at, ok := s.alerts.since[k]
		if !ok {
			at = now
			s.alerts.since[k] = at
		}
		out = append(out, ActiveAlert{Tracked: alerts.Tracked{Rule: c.Rule, Key: c.Key, Title: c.Title, Detail: c.Detail,
			Severity: sev, Since: at, Firing: true}, RuleTitle: title})
	}
	for k := range s.alerts.since {
		if !seen[k] {
			delete(s.alerts.since, k)
		}
	}
	return out
}
