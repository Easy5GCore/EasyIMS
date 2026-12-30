package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/Easy5GCore/EasyCore-HA/hostjob/hostjobtest"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/mmtelnode"
)

const (
	mmCommit0 = "d207618afb896541f46357e1c826bcde2ab3f9f0"
	mmCommit1 = "0123456789abcdef0123456789abcdef01234567"
	mmCommit2 = "89abcdef0123456789abcdef0123456789abcdef"
)

type mmtelRig struct {
	t      *testing.T
	env    mmtelnode.Env
	mgr    *mmtelnode.Manager
	args   [][]string
	exit   int
	lsFail bool
	lsOut  string
}

func writeBuild(t *testing.T, builds, link, dir, tag, commit string, schema int) {
	t.Helper()
	d := filepath.Join(builds, dir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	b := `{"tag": "` + tag + `", "commit": "` + commit + `", "schema": ` + string(rune('0'+schema)) + `, "built_at": "2026-12-30T10:00:00Z"}`
	if err := os.WriteFile(filepath.Join(d, "build.json"), []byte(b), 0o644); err != nil {
		t.Fatal(err)
	}
	if link != "" {
		_ = os.Remove(filepath.Join(builds, link))
		if err := os.Symlink(dir, filepath.Join(builds, link)); err != nil {
			t.Fatal(err)
		}
	}
}

func newMMTelRig(t *testing.T, withPrevious bool) *mmtelRig {
	t.Helper()
	root := t.TempDir()
	r := &mmtelRig{t: t, lsOut: strings.Join([]string{
		mmCommit1 + "\trefs/tags/v0.1.1",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\trefs/tags/v0.1.0",
		mmCommit0 + "\trefs/tags/v0.1.0^{}",
		mmCommit2 + "\trefs/tags/v0.2.0",
		mmCommit2 + "\trefs/tags/v0.2.0-rc1",
		mmCommit2 + "\trefs/tags/notes",
		mmCommit0 + "\trefs/tags/v0.1.10",
	}, "\n") + "\n"}
	state, inst, builds := filepath.Join(root, "state"), filepath.Join(root, "installer"), filepath.Join(root, "mmtel")
	for _, d := range []string{filepath.Join(state, "hostjobs"), inst, builds} {
		if err := os.MkdirAll(d, 0o770); err != nil {
			t.Fatal(err)
		}
	}
	src := "SOURCE_REPO=https://example.invalid/EasyCore-MMTel\nSOURCE_TAG=v0.1.0\nSOURCE_REF=" + mmCommit0 + "\nGO_VERSION=1.27.5\n"
	if err := os.WriteFile(filepath.Join(inst, "source.env"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	writeBuild(t, builds, "current", mmCommit0[:12], "v0.1.0", mmCommit0, 1)
	if withPrevious {
		writeBuild(t, builds, "previous", mmCommit1[:12], "v0.0.9", mmCommit1, 1)
	}
	bin := filepath.Join(root, "easyims-mmtel")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'easyims-mmtel v0.1.0 "+mmCommit0+" schema 1'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.env = mmtelnode.Env{StateDir: state, InstallerDir: inst, BuildsDir: builds, BinLink: bin, Product: "easytest", Ctl: "/usr/bin/easytestctl"}
	r.env.LsRemote = func(context.Context, string) ([]byte, error) {
		if r.lsFail {
			return nil, context.DeadlineExceeded
		}
		return []byte(r.lsOut), nil
	}
	r.env.Exec = func(_ context.Context, argv []string, on func(string)) error {
		r.args = append(r.args, argv[1:])
		on("mmtel: [50%] building")
		if r.exit != 0 {
			on("mmtel: the tag v0.1.1 is commit abc, not def: refusing it")
			return &mmtelnode.ExitError{Code: r.exit}
		}
		on("mmtel: installed v0.1.1")
		return nil
	}
	r.mgr = &mmtelnode.Manager{Env: r.env}
	r.mgr.Kick = func(_ context.Context, id string) error {
		ex := r.env.Executor(nil)
		ex.Systemd = hostjobtest.NewSystemd(hostjobtest.NewClock(time.Now()))
		go func() { _ = ex.Run(context.Background(), id) }()
		return nil
	}
	return r
}

func mmtelAPI(t *testing.T, s *Server, audits *[]audit.Entry, perms ...auth.Permission) humatest.TestAPI {
	t.Helper()
	_, api := humatest.New(t)
	p := &auth.Principal{UserID: 1, Username: "pat", Permissions: map[auth.Permission]bool{}}
	for _, x := range perms {
		p.Permissions[x] = true
	}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) { next(huma.WithValue(ctx, principalKey, p)) })
	s.api = api
	s.onAudit = func(e audit.Entry) { *audits = append(*audits, e) }
	s.registerMMTelComponent()
	s.registerJobs()
	return api
}

func mmtelJSON(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return m
}

func TestMMTelComponentReadsTheNode(t *testing.T) {
	r := newMMTelRig(t, true)
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), MMTelNode: r.mgr}}
	api := mmtelAPI(t, s, &au, auth.PermSystemRead)
	resp := api.Get("/system/mmtel")
	if resp.Code != http.StatusOK {
		t.Fatalf("%d %s", resp.Code, resp.Body)
	}
	m := mmtelJSON(t, resp.Body.Bytes())
	inst := m["installed"].(map[string]any)
	if inst["tag"] != "v0.1.0" || inst["commit"] != mmCommit0 || inst["schema"] != float64(1) || inst["built_at"] == "" {
		t.Errorf("installed: %v", inst)
	}
	if m["previous"].(map[string]any)["tag"] != "v0.0.9" {
		t.Errorf("previous: %v", m["previous"])
	}
	pin := m["pinned"].(map[string]any)
	if pin["repo"] != "https://example.invalid/EasyCore-MMTel" || pin["tag"] != "v0.1.0" || pin["commit"] != mmCommit0 || pin["schema"] != float64(1) {
		t.Errorf("pinned: %v", pin)
	}
	if m["service"] != "unknown" {
		t.Errorf("service without an agent: %v", m["service"])
	}
	if v, ok := m["running"]; !ok || v != nil {
		t.Errorf("running must be present and null while the service is not active: %v %v", v, ok)
	}
	if v, ok := m["job"]; !ok || v != nil {
		t.Errorf("job must be present and null: %v %v", v, ok)
	}
}

func TestMMTelTagsListCompatibility(t *testing.T) {
	r := newMMTelRig(t, false)
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), MMTelNode: r.mgr}}
	api := mmtelAPI(t, s, &au, auth.PermSystemRead)
	resp := api.Get("/system/mmtel/tags")
	if resp.Code != http.StatusOK {
		t.Fatalf("%d %s", resp.Code, resp.Body)
	}
	m := mmtelJSON(t, resp.Body.Bytes())
	if m["repo"] != "https://example.invalid/EasyCore-MMTel" || m["fetched_at"] == "" {
		t.Errorf("%v", m)
	}
	var got []string
	for _, x := range m["tags"].([]any) {
		tg := x.(map[string]any)
		got = append(got, tg["tag"].(string)+"/"+tg["commit"].(string)[:6]+"/"+string(rune('0'+int(tg["schema"].(float64))))+"/"+map[bool]string{true: "ok", false: "no"}[tg["compatible"].(bool)])
	}
	want := "v0.2.0/89abcd/2/no v0.1.10/d20761/1/ok v0.1.1/012345/1/ok v0.1.0/d20761/1/ok"
	if strings.Join(got, " ") != want {
		t.Errorf("tags %q, want %q (newest first, only vX.Y.Z, the annotated tag peeled)", strings.Join(got, " "), want)
	}
}

func TestMMTelTagsRepoUnreachable(t *testing.T) {
	r := newMMTelRig(t, false)
	r.lsFail = true
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), MMTelNode: r.mgr}}
	api := mmtelAPI(t, s, &au, auth.PermSystemRead)
	resp := api.Get("/system/mmtel/tags")
	if resp.Code != http.StatusBadGateway || !strings.Contains(resp.Body.String(), "mmtel.repo_unreachable") {
		t.Fatalf("%d %s", resp.Code, resp.Body)
	}
}

func TestMMTelUpgradeRunsTheInstallerAsAJob(t *testing.T) {
	r := newMMTelRig(t, false)
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), MMTelNode: r.mgr}}
	api := mmtelAPI(t, s, &au, auth.PermSystemRead, auth.PermSystemPower, auth.PermJobsRead)
	resp := api.Post("/system/mmtel/upgrade", map[string]any{"ref": "v0.1.1", "expected_commit": mmCommit1, "confirm": true})
	if resp.Code != http.StatusAccepted {
		t.Fatalf("%d %s", resp.Code, resp.Body)
	}
	id, _ := mmtelJSON(t, resp.Body.Bytes())["job_id"].(string)
	if len(id) != 26 {
		t.Fatalf("job_id %q", id)
	}
	var job map[string]any
	for i := 0; i < 400; i++ {
		job = mmtelJSON(t, api.Get("/jobs/"+id).Body.Bytes())
		if job["status"] == "succeeded" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if job["status"] != "succeeded" || job["kind"] != "mmtel.upgrade" || job["ref"] != id {
		t.Fatalf("job: %v", job)
	}
	if len(r.args) != 1 || strings.Join(r.args[0], " ") != "--tag v0.1.1 --commit "+mmCommit1 {
		t.Errorf("installer arguments: %v", r.args)
	}
	ev := mmtelJSON(t, api.Get("/jobs/"+id+"/events").Body.Bytes())
	if len(ev["events"].([]any)) == 0 {
		t.Errorf("no events: %v", ev)
	}
	comp := mmtelJSON(t, api.Get("/system/mmtel").Body.Bytes())
	j := comp["job"].(map[string]any)
	if j["id"] != id || j["kind"] != "mmtel.upgrade" || j["state"] != "succeeded" {
		t.Errorf("component job: %v", j)
	}
	if len(au) == 0 || au[len(au)-1].Action != "mmtel.upgrade" {
		t.Errorf("audit: %+v", au)
	}
	if resp := api.Get("/jobs/01ARZ3NDEKTSV4RRFFQ69G5FAV"); resp.Code != http.StatusNotFound {
		t.Errorf("an unknown job: %d", resp.Code)
	}
}

func TestMMTelUpgradeFailureCarriesTheCode(t *testing.T) {
	r := newMMTelRig(t, false)
	r.exit = 5
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), MMTelNode: r.mgr}}
	api := mmtelAPI(t, s, &au, auth.PermSystemRead, auth.PermSystemPower, auth.PermJobsRead)
	resp := api.Post("/system/mmtel/upgrade", map[string]any{"ref": "v0.1.1", "expected_commit": mmCommit1, "confirm": true})
	id, _ := mmtelJSON(t, resp.Body.Bytes())["job_id"].(string)
	var job map[string]any
	for i := 0; i < 400; i++ {
		job = mmtelJSON(t, api.Get("/jobs/"+id).Body.Bytes())
		if job["status"] == "failed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if job["status"] != "failed" || !strings.HasPrefix(job["error"].(string), "mmtel.commit_mismatch: ") {
		t.Fatalf("job: %v", job)
	}
}

func TestMMTelUpgradeRefusals(t *testing.T) {
	r := newMMTelRig(t, false)
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), MMTelNode: r.mgr}}
	api := mmtelAPI(t, s, &au, auth.PermSystemRead, auth.PermSystemPower)
	for _, tc := range []struct {
		name string
		body map[string]any
		code int
		text string
	}{
		{"no confirm", map[string]any{"ref": "v0.1.1", "expected_commit": mmCommit1, "confirm": false}, http.StatusUnprocessableEntity, "mmtel.confirm"},
		{"short commit", map[string]any{"ref": "v0.1.1", "expected_commit": "abc", "confirm": true}, http.StatusUnprocessableEntity, "expected_commit"},
		{"upper-case commit", map[string]any{"ref": "v0.1.1", "expected_commit": strings.ToUpper(mmCommit1), "confirm": true}, http.StatusUnprocessableEntity, "expected_commit"},
		{"not a tag", map[string]any{"ref": "main", "expected_commit": mmCommit1, "confirm": true}, http.StatusUnprocessableEntity, "tag"},
		{"another schema", map[string]any{"ref": "v0.2.0", "expected_commit": mmCommit2, "confirm": true}, http.StatusConflict, "mmtel.schema"},
	} {
		resp := api.Post("/system/mmtel/upgrade", tc.body)
		if resp.Code != tc.code || !strings.Contains(resp.Body.String(), tc.text) {
			t.Errorf("%s: %d %s", tc.name, resp.Code, resp.Body)
		}
	}
	if len(r.args) != 0 {
		t.Errorf("the installer ran for a refused call: %v", r.args)
	}
}

func TestMMTelBusyWhileAJobRuns(t *testing.T) {
	r := newMMTelRig(t, true)
	r.mgr.Kick = nil // the job stays queued
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), MMTelNode: r.mgr}}
	api := mmtelAPI(t, s, &au, auth.PermSystemRead, auth.PermSystemPower)
	if resp := api.Post("/system/mmtel/upgrade", map[string]any{"ref": "v0.1.1", "expected_commit": mmCommit1, "confirm": true}); resp.Code != http.StatusAccepted {
		t.Fatalf("first: %d %s", resp.Code, resp.Body)
	}
	for _, p := range []struct {
		path string
		body map[string]any
	}{
		{"/system/mmtel/upgrade", map[string]any{"ref": "v0.1.2", "expected_commit": mmCommit1, "confirm": true}},
		{"/system/mmtel/rollback", map[string]any{"confirm": true}},
	} {
		resp := api.Post(p.path, p.body)
		if resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), "mmtel.busy") {
			t.Errorf("%s: %d %s", p.path, resp.Code, resp.Body)
		}
	}
	comp := mmtelJSON(t, api.Get("/system/mmtel").Body.Bytes())
	if comp["job"].(map[string]any)["state"] != "pending" {
		t.Errorf("a queued job is pending: %v", comp["job"])
	}
}

func TestMMTelRollback(t *testing.T) {
	r := newMMTelRig(t, false)
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), MMTelNode: r.mgr}}
	api := mmtelAPI(t, s, &au, auth.PermSystemRead, auth.PermSystemPower, auth.PermJobsRead)
	if resp := api.Post("/system/mmtel/rollback", map[string]any{"confirm": true}); resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), "mmtel.no_previous") {
		t.Fatalf("no previous: %d %s", resp.Code, resp.Body)
	}
	writeBuild(t, r.env.BuildsDir, "previous", mmCommit1[:12], "v0.0.9", mmCommit1, 1)
	if resp := api.Post("/system/mmtel/rollback", map[string]any{"confirm": false}); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("no confirm: %d %s", resp.Code, resp.Body)
	}
	resp := api.Post("/system/mmtel/rollback", map[string]any{"confirm": true})
	if resp.Code != http.StatusAccepted {
		t.Fatalf("%d %s", resp.Code, resp.Body)
	}
	id, _ := mmtelJSON(t, resp.Body.Bytes())["job_id"].(string)
	for i := 0; i < 400; i++ {
		if mmtelJSON(t, api.Get("/jobs/"+id).Body.Bytes())["status"] == "succeeded" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(r.args) != 1 || strings.Join(r.args[0], " ") != "--rollback" {
		t.Errorf("installer arguments: %v", r.args)
	}
}

func TestMMTelNeedsThePermission(t *testing.T) {
	r := newMMTelRig(t, true)
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), MMTelNode: r.mgr}}
	api := mmtelAPI(t, s, &au, auth.PermSystemRead, auth.PermSystemWrite)
	for _, p := range []string{"/system/mmtel", "/system/mmtel/tags"} {
		if resp := api.Get(p); resp.Code != http.StatusOK {
			t.Errorf("GET %s: %d", p, resp.Code)
		}
	}
	if resp := api.Post("/system/mmtel/upgrade", map[string]any{"ref": "v0.1.1", "expected_commit": mmCommit1, "confirm": true}); resp.Code != http.StatusForbidden {
		t.Errorf("upgrade without system.power: %d", resp.Code)
	}
	if resp := api.Post("/system/mmtel/rollback", map[string]any{"confirm": true}); resp.Code != http.StatusForbidden {
		t.Errorf("rollback without system.power: %d", resp.Code)
	}
	noRead := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), MMTelNode: r.mgr}}
	api2 := mmtelAPI(t, noRead, &au)
	if resp := api2.Get("/system/mmtel"); resp.Code != http.StatusForbidden {
		t.Errorf("GET without system.read: %d", resp.Code)
	}
}

func TestMMTelNotManagedAnswers503(t *testing.T) {
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler)}}
	api := mmtelAPI(t, s, &au, auth.PermSystemRead)
	if resp := api.Get("/system/mmtel"); resp.Code != http.StatusServiceUnavailable {
		t.Errorf("%d", resp.Code)
	}
}

// The four operations and the two job reads are in the standby's scope, and a
// standby follows an MMTel job to its end.
func TestStandbyScopeServesTheMMTelComponent(t *testing.T) {
	for _, op := range []string{"getMMTelComponent", "listMMTelTags", "upgradeMMTel", "rollbackMMTel", "getJob", "getJobEvents"} {
		if !standbyScopeOps[op] {
			t.Errorf("%s is not in standbyScopeOps", op)
		}
	}
	mr := newMMTelRig(t, false)
	r := newScopeRig(t, func(d *Deps) { d.MMTelNode = mr.mgr })
	if w := r.do("GET", "/api/v1/system/mmtel", "", "eims_owner"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"v0.1.0"`) {
		t.Fatalf("GET /system/mmtel: %d %s", w.Code, w.Body)
	}
	if w := r.do("GET", "/api/v1/system/mmtel/tags", "", "eims_owner"); w.Code != http.StatusOK {
		t.Fatalf("GET /system/mmtel/tags: %d %s", w.Code, w.Body)
	}
	w := r.do("POST", "/api/v1/system/mmtel/upgrade", `{"ref":"v0.1.1","expected_commit":"`+mmCommit1+`","confirm":true}`, "eims_owner")
	if w.Code != http.StatusAccepted {
		t.Fatalf("upgrade: %d %s", w.Code, w.Body)
	}
	id, _ := mmtelJSON(t, w.Body.Bytes())["job_id"].(string)
	var got map[string]any
	for i := 0; i < 400; i++ {
		jw := r.do("GET", "/api/v1/jobs/"+id, "", "eims_owner")
		if jw.Code != http.StatusOK {
			t.Fatalf("GET /jobs/%s on a standby: %d %s", id, jw.Code, jw.Body)
		}
		got = mmtelJSON(t, jw.Body.Bytes())
		if got["status"] == "succeeded" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got["status"] != "succeeded" {
		t.Fatalf("job: %v", got)
	}
	if w := r.do("GET", "/api/v1/jobs/"+id+"/events", "", "eims_owner"); w.Code != http.StatusOK {
		t.Errorf("events: %d %s", w.Code, w.Body)
	}
	// Nothing else of the job list opens: the list stays outside the scope.
	if w := r.do("GET", "/api/v1/jobs", "", "eims_owner"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("GET /jobs on a standby: %d", w.Code)
	}
	if len(r.audits) == 0 || r.audits[len(r.audits)-1].Action != "mmtel.upgrade" {
		t.Errorf("audits: %+v", r.audits)
	}
}
