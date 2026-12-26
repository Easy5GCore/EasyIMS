package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/osnode"
	"github.com/paulmataruso/easyims/internal/owner"
)

const accKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl ops@example"

// fakeHA is the pair's controller: the role it reports, the switchovers it was
// asked for, and the polls after which the switchover completes.
type fakeHA struct {
	mu       sync.Mutex
	role     hactl.Role
	switched int
	failSw   error
	flipAt   int // Role() calls (while waiting) before this node reads standby; 0: never
	calls    int
}

func (f *fakeHA) Role() hactl.Role {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.switched > 0 {
		f.calls++
		if f.flipAt > 0 && f.calls >= f.flipAt {
			r := f.role
			r.Role = "standby"
			return r
		}
	}
	return f.role
}

func (f *fakeHA) Switchover(context.Context) (hactl.SwitchoverResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failSw != nil {
		return hactl.SwitchoverResult{}, f.failSw
	}
	f.switched++
	return hactl.SwitchoverResult{Accepted: true}, nil
}

// fakeRebooter stands in for the root agent's reboot call.
type fakeRebooter struct{ reqs []int }

func (f *fakeRebooter) Reboot(context.Context) (*agentapi.RebootResponse, error) {
	f.reqs = append(f.reqs, 1)
	return &agentapi.RebootResponse{Scheduled: true, InSeconds: 5}, nil
}

type osRig struct {
	api    humatest.TestAPI
	s      *Server
	mgr    *osnode.Manager
	audits []audit.Entry
	ha     *fakeHA
	reboot *fakeRebooter
}

func newOSRig(t *testing.T, perms ...auth.Permission) *osRig {
	t.Helper()
	r := &osRig{ha: &fakeHA{}, reboot: &fakeRebooter{}}
	_, api := humatest.New(t)
	p := &auth.Principal{UserID: 1, Username: "pat", Permissions: map[auth.Permission]bool{}}
	for _, x := range perms {
		p.Permissions[x] = true
	}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) { next(huma.WithValue(ctx, principalKey, p)) })
	state := t.TempDir()
	r.mgr = &osnode.Manager{Env: osnode.Env{Product: "easytest", StateDir: state, SysctlFile: "/etc/sysctl.d/95-easytest-operator.conf"}}
	if err := os.MkdirAll(r.mgr.Env.JobsDir(), 0o770); err != nil {
		t.Fatal(err)
	}
	r.s = &Server{api: api, d: Deps{Log: slog.New(slog.DiscardHandler), OSNode: r.mgr}, power: r.ha,
		osWaitFor: 50 * time.Millisecond, switchWait: 300 * time.Millisecond, switchPoll: 10 * time.Millisecond}
	r.s.onAudit = func(e audit.Entry) { r.audits = append(r.audits, e) }
	r.s.registerOSNode()
	r.s.registerRebootWith(r.reboot)
	r.api = api
	return r
}

func (r *osRig) jobs(t *testing.T) []hostjob.Job {
	t.Helper()
	js, err := (&hostjob.Store{FS: hostjob.OSFS{}, Dir: r.mgr.Env.JobsDir()}).List()
	if err != nil {
		t.Fatal(err)
	}
	return js
}

func (r *osRig) lastAudit() audit.Entry {
	if len(r.audits) == 0 {
		return audit.Entry{}
	}
	return r.audits[len(r.audits)-1]
}

func TestOSSettingsQueueJobsAndAudit(t *testing.T) {
	r := newOSRig(t, auth.PermSystemRead, auth.PermSystemWrite)
	for _, tc := range []struct {
		method, path, body, kind, action string
	}{
		{"PUT", "/system/swap", `{"size_mb":2048}`, "os.swap", "os.swap"},
		{"PUT", "/system/sysctl", `{"values":{"vm.swappiness":"10"}}`, "os.sysctl", "os.sysctl"},
		{"PUT", "/system/access", `{"ssh":{"enabled":true,"listen":"mgmt","password_auth":false,"allow_from":["192.0.2.0/24"]},"break_glass_keys":[{"user":"ops","key":"` + accKey + `"}]}`, "os.access", "os.access"},
		{"PUT", "/system/os-updates/policy", `{"security_auto":false}`, "os.updates.policy", "os.updates.policy"},
		{"POST", "/system/os-updates/apply", `{"scope":"security","acknowledge":true}`, "os.updates.apply", "os.updates.apply"},
		{"POST", "/system/storage/grow", `{"acknowledge":true}`, "storage.grow", "os.storage.grow"},
	} {
		before := len(r.jobs(t))
		w := doJSON(r.api, tc.method, tc.path, tc.body)
		if w.Code != http.StatusAccepted {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
		var j OSJob
		if err := json.Unmarshal(w.Body.Bytes(), &j); err != nil || j.Kind != tc.kind || j.State != "queued" || j.JobID == "" {
			t.Fatalf("%s: job %+v (%v)", tc.path, j, err)
		}
		if len(r.jobs(t)) != before+1 {
			t.Fatalf("%s: jobs %d -> %d", tc.path, before, len(r.jobs(t)))
		}
		if a := r.lastAudit(); a.Action != tc.action || a.Result != audit.ResultSuccess || a.Details["job_id"] != j.JobID {
			t.Fatalf("%s: audit %+v", tc.path, a)
		}
	}
}

func doJSON(api humatest.TestAPI, method, path, body string) *httptest.ResponseRecorder {
	var r any
	if body != "" {
		_ = json.Unmarshal([]byte(body), &r)
	}
	if method == "PUT" {
		return api.Put(path, r)
	}
	return api.Post(path, r)
}

func TestOSSettingsRefuseBadInput(t *testing.T) {
	r := newOSRig(t, auth.PermSystemRead, auth.PermSystemWrite)
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/system/swap", `{"size_mb":64}`},
		{"PUT", "/system/sysctl", `{"values":{"net.ipv4.ip_forward":"0"}}`},
		{"PUT", "/system/sysctl", `{"values":{"kernel.core_pattern":"x"}}`},
		{"PUT", "/system/access", `{"ssh":{"enabled":true,"listen":"wan"},"break_glass_keys":[]}`},
		{"PUT", "/system/access", `{"ssh":{"enabled":true,"listen":"mgmt"},"break_glass_keys":[{"user":"root","key":"` + accKey + `"}]}`},
		{"POST", "/system/os-updates/apply", `{"scope":"security","acknowledge":false}`},
		{"POST", "/system/os-updates/apply", `{"scope":"everything","acknowledge":true}`},
		{"POST", "/system/storage/grow", `{"acknowledge":false}`},
	} {
		if w := doJSON(r.api, tc.method, tc.path, tc.body); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s %s %s: %d", tc.method, tc.path, tc.body, w.Code)
		}
	}
	if n := len(r.jobs(t)); n != 0 {
		t.Errorf("%d jobs queued for refused requests", n)
	}
	// Without the permission nothing is queued or audited.
	ro := newOSRig(t, auth.PermSystemRead)
	if w := doJSON(ro.api, "PUT", "/system/swap", `{"size_mb":1024}`); w.Code != http.StatusForbidden {
		t.Errorf("read-only PUT swap: %d", w.Code)
	}
	if len(ro.jobs(t)) != 0 || len(ro.audits) != 0 {
		t.Errorf("a forbidden request queued or audited something")
	}
	none := newOSRig(t)
	if w := none.api.Get("/system/swap"); w.Code != http.StatusForbidden {
		t.Errorf("GET swap with no permission: %d", w.Code)
	}
}

// A job's file is the state: the confirm window and its controls.
func TestOSJobConfirmRevertCancel(t *testing.T) {
	r := newOSRig(t, auth.PermSystemRead, auth.PermSystemWrite)
	w := doJSON(r.api, "PUT", "/system/access", `{"ssh":{"enabled":true,"listen":"mgmt"},"break_glass_keys":[]}`)
	var j OSJob
	_ = json.Unmarshal(w.Body.Bytes(), &j)
	if w := r.api.Get("/system/os-jobs/" + j.JobID); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"queued"`) {
		t.Fatalf("get job: %d %s", w.Code, w.Body)
	}
	if w := r.api.Get("/system/os-jobs"); w.Code != 200 || !strings.Contains(w.Body.String(), j.JobID) {
		t.Fatalf("list jobs: %d %s", w.Code, w.Body)
	}
	if w := r.api.Get("/system/os-jobs/01ARZ3NDEKTSV4RRFFQ69G5FAV"); w.Code != http.StatusNotFound {
		t.Errorf("unknown job: %d", w.Code)
	}
	if w := r.api.Get("/system/os-jobs/not-an-id"); w.Code != http.StatusNotFound {
		t.Errorf("bad id: %d", w.Code)
	}
	// A confirm of a queued job is an action file for root: the API writes it and answers with the state it sees.
	if w := r.api.Post("/system/os-jobs/" + j.JobID + "/confirm"); w.Code != http.StatusConflict {
		t.Errorf("confirm of a job that is not waiting: %d %s", w.Code, w.Body)
	}
	if w := r.api.Post("/system/os-jobs/" + j.JobID + "/cancel"); w.Code != 200 {
		t.Errorf("cancel: %d %s", w.Code, w.Body)
	}
	if a := r.lastAudit(); a.Action != "os.job.cancel" || a.TargetID != j.JobID {
		t.Errorf("audit: %+v", a)
	}
}

func TestShutdownPolicyByRole(t *testing.T) {
	adm := []auth.Permission{auth.PermSystemPower, auth.PermSystemRead}
	shutdown := func(r *osRig, body string) (int, string) {
		w := doJSON(r.api, "POST", "/system/shutdown", body)
		return w.Code, w.Body.String()
	}
	count := func(r *osRig) int {
		n := 0
		for _, j := range r.jobs(t) {
			if j.Request.Kind == osnode.KindShutdown {
				n++
			}
		}
		return n
	}

	// Permission and acknowledgement.
	r := newOSRig(t, auth.PermSystemWrite)
	if c, _ := shutdown(r, `{"acknowledge":true}`); c != http.StatusForbidden {
		t.Errorf("without system.power: %d", c)
	}
	r = newOSRig(t, adm...)
	if c, _ := shutdown(r, `{"acknowledge":false}`); c != http.StatusUnprocessableEntity {
		t.Errorf("without acknowledge: %d", c)
	}

	// A single node shuts down at once; switch_first has no peer to hand over to.
	if c, body := shutdown(r, `{"acknowledge":true,"reason":"decommission"}`); c != http.StatusAccepted || !strings.Contains(body, `"power_on_with":"hypervisor"`) || count(r) != 1 {
		t.Fatalf("single: %d %s", c, body)
	}
	r = newOSRig(t, adm...)
	if c, body := shutdown(r, `{"acknowledge":true,"switch_first":true}`); c != http.StatusConflict || !strings.Contains(body, "power.no_peer") || count(r) != 0 || r.ha.switched != 0 {
		t.Fatalf("switch_first on a single node: %d %s", c, body)
	}

	// The active node of a pair is refused unless switch_first or force.
	r = newOSRig(t, adm...)
	r.ha.role = hactl.Role{Paired: true, Role: "active", Node: "a"}
	if c, body := shutdown(r, `{"acknowledge":true}`); c != http.StatusConflict || !strings.Contains(body, "power.active_node") || count(r) != 0 {
		t.Fatalf("active, no flag: %d %s", c, body)
	}
	if a := r.lastAudit(); a.Action != "os.shutdown" || a.Result != audit.ResultDenied {
		t.Errorf("a refused shutdown is audited as denied: %+v", a)
	}
	if c, _ := shutdown(r, `{"acknowledge":true,"force":true}`); c != http.StatusAccepted || count(r) != 1 || r.ha.switched != 0 {
		t.Fatalf("force: %d jobs=%d switched=%d", c, count(r), r.ha.switched)
	}

	// switch_first: switch over, wait for the peer, only then queue the shutdown.
	r = newOSRig(t, adm...)
	r.ha.role = hactl.Role{Paired: true, Role: "active", Node: "a"}
	r.ha.flipAt = 3
	c, body := shutdown(r, `{"acknowledge":true,"switch_first":true}`)
	if c != http.StatusAccepted || !strings.Contains(body, `"switched_first":true`) || r.ha.switched != 1 || count(r) != 1 {
		t.Fatalf("switch_first: %d %s switched=%d jobs=%d", c, body, r.ha.switched, count(r))
	}
	if r.ha.calls < 3 {
		t.Errorf("the shutdown did not wait for the peer: %d polls", r.ha.calls)
	}

	// The peer never becomes active: nothing is shut down.
	r = newOSRig(t, adm...)
	r.ha.role = hactl.Role{Paired: true, Role: "active", Node: "a"}
	if c, body := shutdown(r, `{"acknowledge":true,"switch_first":true}`); c != http.StatusConflict || !strings.Contains(body, "power.switchover_timeout") || count(r) != 0 {
		t.Fatalf("no peer: %d %s", c, body)
	}
	// The switchover is refused: nothing is shut down.
	r = newOSRig(t, adm...)
	r.ha.role = hactl.Role{Paired: true, Role: "active", Node: "a"}
	r.ha.failSw = errors.New("peer not eligible")
	if c, body := shutdown(r, `{"acknowledge":true,"switch_first":true}`); c != http.StatusConflict || !strings.Contains(body, "power.switchover_failed") || count(r) != 0 {
		t.Fatalf("refused switchover: %d %s", c, body)
	}
	// The peer is gone: switch_first would leave nobody active.
	r = newOSRig(t, adm...)
	r.ha.role = hactl.Role{Paired: true, Role: "active", Node: "a", PeerLost: true}
	if c, body := shutdown(r, `{"acknowledge":true,"switch_first":true}`); c != http.StatusConflict || !strings.Contains(body, "power.peer_down") || r.ha.switched != 0 {
		t.Fatalf("peer lost: %d %s", c, body)
	}
	// A standby acts at once.
	r = newOSRig(t, adm...)
	r.ha.role = hactl.Role{Paired: true, Role: "standby", Node: "b"}
	if c, _ := shutdown(r, `{"acknowledge":true}`); c != http.StatusAccepted || count(r) != 1 {
		t.Fatalf("standby: %d", c)
	}
}

func TestRebootSwitchFirst(t *testing.T) {
	adm := []auth.Permission{auth.PermSystemPower}
	r := newOSRig(t, adm...)
	r.ha.role = hactl.Role{Paired: true, Role: "active", Node: "a"}
	if w := doJSON(r.api, "POST", "/system/reboot", `{"acknowledge":true}`); w.Code != http.StatusConflict || len(r.reboot.reqs) != 0 {
		t.Fatalf("active reboot without a flag: %d %s", w.Code, w.Body)
	}
	r.ha.flipAt = 2
	w := doJSON(r.api, "POST", "/system/reboot", `{"acknowledge":true,"switch_first":true,"reason":"kernel"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"switched_first":true`) || r.ha.switched != 1 || len(r.reboot.reqs) != 1 {
		t.Fatalf("switch_first reboot: %d %s", w.Code, w.Body)
	}
	if a := r.lastAudit(); a.Action != "os.reboot" || a.Details["switch_first"] != true {
		t.Errorf("audit: %+v", a)
	}
	// force reboots without a switchover.
	r = newOSRig(t, adm...)
	r.ha.role = hactl.Role{Paired: true, Role: "active", Node: "a"}
	if w := doJSON(r.api, "POST", "/system/reboot", `{"acknowledge":true,"force":true}`); w.Code != 200 || r.ha.switched != 0 || len(r.reboot.reqs) != 1 {
		t.Fatalf("force reboot: %d %s", w.Code, w.Body)
	}
	// The switchover never completes: the node is not rebooted.
	r = newOSRig(t, adm...)
	r.ha.role = hactl.Role{Paired: true, Role: "active", Node: "a"}
	if w := doJSON(r.api, "POST", "/system/reboot", `{"acknowledge":true,"switch_first":true}`); w.Code != http.StatusConflict || len(r.reboot.reqs) != 0 {
		t.Fatalf("no peer: %d %s", w.Code, w.Body)
	}
}

// ------------------------------------------------------- the standby node scope

// The OS operations are in the standby scope: the owner token reaches them on
// a standby, they write no database and audit to the queue, and a request
// without the owner token is refused.
func TestStandbyScopeServesOSSettings(t *testing.T) {
	var calls []string
	state := t.TempDir()
	v := &scopeVerifier{rec: &owner.Record{Name: "core", AccountID: 7}}
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), HA: haFixture(t, ha.RoleStandby, &calls), StandbyAuth: v,
		Agent: scopeAgent(t, &[]string{}), Config: appconfig.Config{StateDir: state},
		OSNode: &osnode.Manager{Env: osnode.Env{Product: "easytest", StateDir: state}}}}
	if err := os.MkdirAll(s.d.OSNode.Env.JobsDir(), 0o770); err != nil {
		t.Fatal(err)
	}
	s.osWaitFor = 50 * time.Millisecond
	h := s.StandbyHandler()
	do := func(method, path, body, tok string) (int, string) {
		r := &scopeRig{s: s, h: h}
		w := r.do(method, path, body, tok)
		return w.Code, w.Body.String()
	}
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/v1/system/swap", ""}, {"GET", "/api/v1/system/sysctl", ""}, {"GET", "/api/v1/system/access", ""},
		{"GET", "/api/v1/system/storage", ""}, {"GET", "/api/v1/system/os-updates/policy", ""}, {"GET", "/api/v1/system/os-jobs", ""},
	} {
		if c, b := do(tc.method, tc.path, tc.body, "eims_owner"); c != 200 {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, c, b)
		}
		if c, b := do(tc.method, tc.path, tc.body, "eims_other"); c == 200 {
			t.Errorf("%s %s with another token: %d %s", tc.method, tc.path, c, b)
		}
		if c, _ := do(tc.method, tc.path, tc.body, ""); c == 200 {
			t.Errorf("%s %s without a token: %d", tc.method, tc.path, c)
		}
	}
	c, b := do("PUT", "/api/v1/system/swap", `{"size_mb":1024}`, "eims_owner")
	if c != http.StatusAccepted || !strings.Contains(b, "os.swap") {
		t.Fatalf("PUT swap on a standby: %d %s", c, b)
	}
	if c, b := do("PUT", "/api/v1/system/swap", `{"size_mb":1024}`, "eims_other"); c == http.StatusAccepted {
		t.Fatalf("a token that is not the owner's queued a job: %d %s", c, b)
	}
	// A shutdown excludes every other job (lock class *): it waits for the swap job.
	if c, b := do("POST", "/api/v1/system/shutdown", `{"acknowledge":true}`, "eims_owner"); c != http.StatusConflict || !strings.Contains(b, "os.busy") {
		t.Fatalf("shutdown while a job is queued: %d %s", c, b)
	}
	other := t.TempDir()
	s.d.OSNode = &osnode.Manager{Env: osnode.Env{Product: "easytest", StateDir: other}}
	_ = os.MkdirAll(s.d.OSNode.Env.JobsDir(), 0o770)
	h = s.StandbyHandler()
	if c, b := do("POST", "/api/v1/system/shutdown", `{"acknowledge":true}`, "eims_owner"); c != http.StatusAccepted {
		t.Fatalf("shutdown on a standby: %d %s", c, b)
	}
	q, err := auditQueue(state)
	if err != nil || len(q) < 2 || q[0] != "os.swap" || q[len(q)-1] != "os.shutdown" {
		t.Fatalf("standby audit queue: %v %v", q, err)
	}
	// What is not in the scope is still refused.
	if c, b := do("PUT", "/api/v1/system/firewall", `{}`, "eims_owner"); c != http.StatusServiceUnavailable {
		t.Errorf("outside the scope: %d %s", c, b)
	}
}

func auditQueue(state string) ([]string, error) {
	q, err := audit.PeekQueue(audit.QueuePath(state), 20)
	var out []string
	for _, e := range q {
		if e.Entry.Action != "standby.auth_denied" {
			out = append(out, e.Entry.Action)
		}
	}
	return out, err
}
