package api

import (
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/alerts"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/osupdate"
	"github.com/paulmataruso/easyims/internal/testphone"
)

func byRule(cs []alerts.Condition, rule string) []alerts.Condition {
	var out []alerts.Condition
	for _, c := range cs {
		if c.Rule == rule {
			out = append(out, c)
		}
	}
	return out
}

func TestHealthConditions(t *testing.T) {
	now := time.Now().UTC()
	h := &ims.Health{Deployed: true,
		Functions: []ims.NFHealth{
			{Key: "scscf", Name: "S-CSCF", Status: "down", Problems: []string{"kamailio-scscf.service is inactive"}},
			{Key: "hss", Name: "HSS", Status: "warn"},
			{Key: "pcscf", Name: "P-CSCF", Status: "ok"},
			{Key: "dns", Name: "DNS", Status: "off"},
			{Key: "backup", Name: "Scheduled backups", Status: "warn"},
			{Key: "media", Name: "Media", Status: "ok", Crashes: &ims.CrashState{Items: []ims.CrashItem{
				{Crash: agentapi.Crash{Unit: "rtpengine-daemon.service", At: now.Add(-5 * time.Minute)}},
				{Crash: agentapi.Crash{Unit: "rtpengine-daemon.service", At: now.Add(-10 * time.Minute)}},
				{Crash: agentapi.Crash{Unit: "rtpengine-daemon.service", At: now.Add(-20 * time.Minute)}},
				{Crash: agentapi.Crash{Unit: "rtpengine-daemon.service", At: now.Add(-3 * time.Hour)}},
			}}},
			{Key: "icscf", Name: "I-CSCF", Status: "ok", Crashes: &ims.CrashState{Items: []ims.CrashItem{
				{Crash: agentapi.Crash{Unit: "kamailio-icscf.service", At: now.Add(-5 * time.Minute)}, Acknowledged: true},
				{Crash: agentapi.Crash{Unit: "kamailio-icscf.service", At: now.Add(-6 * time.Minute)}, Acknowledged: true},
				{Crash: agentapi.Crash{Unit: "kamailio-icscf.service", At: now.Add(-7 * time.Minute)}, Acknowledged: true},
			}}},
		},
		Peers: []ims.DiameterPeer{
			{From: "scscf", Peer: "pcrf.example.test", State: "closed", Up: false, Apps: []string{"Rx"}},
			{From: "scscf", Peer: "hss.example.test", Up: true},
			{From: "scscf", Peer: "ocs.example.test", Up: false, Disabled: true},
		},
		WiFi: ims.WiFiHealth{EPDG: &ims.EPDGProbeResult{Status: "fail", Target: "epdg.example.test", Summary: "no IKE answer"}},
	}
	cs := healthConditions(h, now, alerts.Rule{Threshold: 3, WindowMinutes: 60})
	if d := byRule(cs, "function_down"); len(d) != 1 || d[0].Key != "scscf" || !strings.Contains(d[0].Detail, "inactive") {
		t.Errorf("function_down: %+v", d)
	}
	if w := byRule(cs, "function_warn"); len(w) != 1 || w[0].Key != "hss" {
		t.Errorf("function_warn (the backup function has its own rule): %+v", w)
	}
	if p := byRule(cs, "diameter_peer_down"); len(p) != 1 || !strings.Contains(p[0].Title, "pcrf.example.test") {
		t.Errorf("peers: %+v", p)
	}
	if e := byRule(cs, "epdg_check"); len(e) != 1 || e[0].Detail != "no IKE answer" {
		t.Errorf("epdg: %+v", e)
	}
	if c := byRule(cs, "crash_loop"); len(c) != 1 || c[0].Key != "media" {
		t.Errorf("crash loop (acknowledged and old crashes don't count): %+v", c)
	}
	if got := healthConditions(&ims.Health{Deployed: false, Functions: h.Functions}, now, alerts.Rule{}); got != nil {
		t.Errorf("not deployed: %+v", got)
	}
}

func TestBackupConditions(t *testing.T) {
	fin := time.Now().UTC()
	st := &BackupStatus{Kinds: []BackupKindStatus{
		{Kind: "full", Enabled: true, LastRun: &BackupRun{Finished: &fin, OK: false, Uploads: []UploadResult{
			{TargetID: "t1", TargetName: "offsite", OK: false, Error: "connection refused"},
			{TargetID: "t2", TargetName: "nas", OK: true},
		}}},
		{Kind: "subscribers", Enabled: true, Stale: true, LastRun: &BackupRun{Finished: &fin, OK: false, Error: "disk full"}},
	}}
	cs := backupConditions(st)
	keys := map[string]string{}
	for _, c := range cs {
		keys[c.Key] = c.Detail
	}
	if keys["full.t1"] != "connection refused" || len(keys) != 3 || keys["subscribers.run"] != "disk full" || keys["subscribers.stale"] == "" {
		t.Fatalf("%v", keys)
	}
	st.Kinds[0].Enabled = false
	st.Kinds[1].LastRun.OK = true
	st.Kinds[1].Stale = false
	if got := backupConditions(st); len(got) != 0 {
		t.Fatalf("disabled or good runs alert: %v", got)
	}
}

func TestTestphoneConditions(t *testing.T) {
	failing := &testphone.TestPhoneStatus{State: testphone.StateFailing, Message: "The last test call failed at: Call answered",
		Last: &testphone.TestPhoneRun{Error: "no 200 OK"}}
	if cs := testphoneConditions(failing); len(cs) != 1 || !strings.Contains(cs[0].Detail, "no 200 OK") {
		t.Fatalf("%+v", cs)
	}
	for _, s := range []string{testphone.StateOK, testphone.StateDisabled, testphone.StateNever} {
		if cs := testphoneConditions(&testphone.TestPhoneStatus{State: s}); len(cs) != 0 {
			t.Fatalf("%s alerts", s)
		}
	}
}

func TestFailedJobEvents(t *testing.T) {
	now := time.Now().UTC()
	at := func(d time.Duration) *time.Time { x := now.Add(d); return &x }
	list := []jobs.Job{
		{ID: 5, Kind: "config.apply", Title: "Deploy", Status: jobs.StatusFailed, FinishedAt: at(-10 * time.Second), Error: "validation failed"},
		{ID: 4, Kind: "backup.full", Title: "Full backup", Status: jobs.StatusFailed, FinishedAt: at(-20 * time.Second)},
		{ID: 3, Kind: "config.apply", Title: "Old deploy", Status: jobs.StatusFailed, FinishedAt: at(-2 * time.Hour)},
		{ID: 2, Kind: "config.apply", Title: "Fine", Status: jobs.StatusSucceeded, FinishedAt: at(-30 * time.Second)},
	}
	// First round: only sets the cursor, nothing from the past is reported.
	ev, cur, set := failedJobEvents(list, now, 0, false)
	if len(ev) != 0 || !set || cur == 0 {
		t.Fatalf("first round: %v %d %v", ev, cur, set)
	}
	ev, _, _ = failedJobEvents(list, now, uint64(now.Add(-time.Minute).UnixMilli()), true)
	if len(ev) != 1 || ev[0].Key != "job.5" || !strings.Contains(ev[0].Detail, "validation failed") {
		t.Fatalf("%+v", ev)
	}
	// The same jobs are not reported twice.
	if ev, _, _ = failedJobEvents(list, now.Add(time.Minute), cur, true); len(ev) != 0 {
		t.Fatalf("reported again: %+v", ev)
	}
}

func TestOSUpdateConditions(t *testing.T) {
	if got := osUpdateConditions(osupdate.Report{PolicyOK: true}); len(got) != 0 {
		t.Fatalf("clean host raised %v", got)
	}
	got := osUpdateConditions(osupdate.Report{Services: []string{"kamailio-pcscf.service"}, RebootRequired: true, PolicyOK: false,
		PolicyProblems: []string{"/etc/needrestart/conf.d/50-easyims.conf is missing"}})
	if len(got) != 2 || got[0].Rule != "os_restart_pending" || got[0].Key != "pending" || got[1].Key != "policy" {
		t.Fatalf("%+v", got)
	}
	if !strings.Contains(got[0].Detail, "kamailio-pcscf.service") || !strings.Contains(got[0].Detail, "reboot") {
		t.Fatalf("detail %q", got[0].Detail)
	}
}
