package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/hostjob/hostjobtest"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/relnode"
	"github.com/paulmataruso/easyims/internal/relnode/reltest"
)

type relRig struct {
	t          *testing.T
	env        relnode.Env
	mgr        *relnode.Manager
	pub        ed25519.PublicKey
	priv       ed25519.PrivateKey
	mu         sync.Mutex
	installedV string
	execsN     int
}

func (r *relRig) installed() string { r.mu.Lock(); defer r.mu.Unlock(); return r.installedV }
func (r *relRig) execs() int        { r.mu.Lock(); defer r.mu.Unlock(); return r.execsN }

func newRelRig(t *testing.T) *relRig {
	t.Helper()
	root := relTempDir(t)
	r := &relRig{t: t, installedV: "v1.0.0"}
	r.pub, r.priv, _ = ed25519.GenerateKey(rand.Reader)
	r.env = relnode.Env{Product: "easytest", Ctl: "/usr/bin/easytestctl", StateDir: filepath.Join(root, "state"), KeysDir: filepath.Join(root, "keys")}
	for _, d := range []string{r.env.KeysDir, r.env.JobsDir()} {
		if err := os.MkdirAll(d, 0o770); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(r.env.KeysDir, "org.pub"), []byte(base64.StdEncoding.EncodeToString(r.pub)), 0o644); err != nil {
		t.Fatal(err)
	}
	r.env.InstalledVersion = func(context.Context) (string, error) { return r.installed(), nil }
	r.env.SafetyBackup = func(context.Context, *hostjob.Call) (string, error) { return "safety.backup", nil }
	r.env.Exec = func(_ context.Context, dir string, _, _ []string, on func(string)) error {
		r.mu.Lock()
		r.execsN++
		r.mu.Unlock()
		on("EASYJOB progress=50 step=Installing")
		v, _ := os.ReadFile(filepath.Join(dir, "VERSION"))
		r.mu.Lock()
		r.installedV = strings.TrimSpace(string(v))
		r.mu.Unlock()
		return nil
	}
	r.mgr = &relnode.Manager{Env: r.env, Poll: 5 * time.Millisecond}
	r.mgr.Kick = func(_ context.Context, id string) error {
		ex := r.env.Executor(r.env.NewRegistry(), nil)
		ex.Systemd = hostjobtest.NewSystemd(hostjobtest.NewClock(time.Now()))
		go func() { _ = ex.Run(context.Background(), id) }()
		return nil
	}
	return r
}

func (r *relRig) release(version string, sign bool) reltest.Release {
	o := reltest.Opts{Product: "easytest", Version: version}
	if sign {
		o.Sign = r.priv
	}
	return reltest.Make(r.t, o)
}

func relAPI(t *testing.T, s *Server, audits *[]audit.Entry, perms ...auth.Permission) humatest.TestAPI {
	t.Helper()
	_, api := humatest.New(t)
	p := &auth.Principal{UserID: 1, Username: "pat", Permissions: map[auth.Permission]bool{}}
	for _, x := range perms {
		p.Permissions[x] = true
	}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) { next(huma.WithValue(ctx, principalKey, p)) })
	s.api = api
	s.onAudit = func(e audit.Entry) { *audits = append(*audits, e) }
	s.registerReleases()
	return api
}

func waitUpgrade(t *testing.T, api humatest.TestAPI, want string) map[string]any {
	t.Helper()
	for i := 0; i < 400; i++ {
		resp := api.Get("/system/upgrade")
		var b struct {
			Last map[string]any `json:"last"`
		}
		_ = json.Unmarshal(resp.Body.Bytes(), &b)
		if b.Last != nil && b.Last["state"] == want {
			time.Sleep(50 * time.Millisecond) // the job's lock is released just after its state turns terminal
			return b.Last
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the upgrade never reached %s", want)
	return nil
}

func TestReleaseEndpointsNeedThePermission(t *testing.T) {
	r := newRelRig(t)
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), Releases: r.mgr}}
	api := relAPI(t, s, &au, auth.PermSystemRead, auth.PermSystemWrite)
	if resp := api.Get("/system/releases"); resp.Code != http.StatusOK {
		t.Fatalf("list: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Post("/system/upgrade", map[string]any{"version": "v1.1.0"}); resp.Code != http.StatusForbidden {
		t.Fatalf("upgrade without system.power: %d", resp.Code)
	}
	if resp := api.Post("/system/upgrade/rollback", map[string]any{}); resp.Code != http.StatusForbidden {
		t.Fatalf("rollback without system.power: %d", resp.Code)
	}
	if resp := api.Delete("/system/releases/v1.1.0"); resp.Code != http.StatusForbidden {
		t.Fatalf("delete without system.power: %d", resp.Code)
	}
	if len(au) != 0 || r.execs() != 0 {
		t.Fatalf("a refused call was audited or ran: %v %d", au, r.execs())
	}
	// not configured at all
	s2 := &Server{d: Deps{Log: slog.New(slog.DiscardHandler)}}
	api2 := relAPI(t, s2, &au, auth.PermSystemRead)
	if resp := api2.Get("/system/releases"); resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("no manager: %d", resp.Code)
	}
}

func TestActiveNodeOfAPairRefusesTheUpgradeWithoutForce(t *testing.T) {
	r := newRelRig(t)
	var au []audit.Entry
	var calls []string
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), Releases: r.mgr, HA: haFixture(t, ha.RoleActive, &calls)}}
	api := relAPI(t, s, &au, auth.PermSystemRead, auth.PermSystemPower)
	rel := r.release("v1.1.0", true)
	if _, err := r.mgr.Upload(context.Background(), bytes.NewReader(rel.Tgz), int64(len(rel.Tgz)), "", "", false, hostjob.Actor{Type: "user", ID: "t"}); err != nil {
		t.Fatal(err)
	}
	resp := api.Post("/system/upgrade", map[string]any{"version": "v1.1.0"})
	if resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), "upgrade.active_node") {
		t.Fatalf("active node without force: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Post("/system/upgrade/rollback", map[string]any{}); resp.Code != http.StatusConflict {
		t.Fatalf("rollback on the active node: %d %s", resp.Code, resp.Body)
	}
	if r.execs() != 0 || r.installed() != "v1.0.0" {
		t.Fatal("the installer ran")
	}
	if len(au) == 0 || au[len(au)-1].Action != "upgrade.start" || au[len(au)-1].Result != audit.ResultDenied {
		t.Fatalf("the refusal was not audited: %+v", au)
	}
	// with force it goes
	resp = api.Post("/system/upgrade", map[string]any{"version": "v1.1.0", "force": true})
	if resp.Code != http.StatusAccepted {
		t.Fatalf("force: %d %s", resp.Code, resp.Body)
	}
	last := waitUpgrade(t, api, "succeeded")
	if last["kind"] != "release.install" || r.installed() != "v1.1.0" {
		t.Fatalf("last = %v installed %s", last, r.installed())
	}
}

func TestSingleNodeUpgradeAndRollbackOverTheAPI(t *testing.T) {
	r := newRelRig(t)
	var au []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), Releases: r.mgr}} // no HA: a single node
	api := relAPI(t, s, &au, auth.PermSystemRead, auth.PermSystemPower)
	for _, v := range []string{"v1.1.0", "v1.2.0"} {
		rel := r.release(v, true)
		resp := api.Post("/system/releases", bytes.NewReader(rel.Tgz), "Content-Type: application/gzip", "X-Release-SHA256: "+rel.SHA256)
		if resp.Code != http.StatusCreated || !strings.Contains(resp.Body.String(), `"signed_by":"org"`) {
			t.Fatalf("upload %s: %d %s", v, resp.Code, resp.Body)
		}
	}
	// a wrong sha256 header
	rel := r.release("v1.3.0", true)
	resp := api.Post("/system/releases", bytes.NewReader(rel.Tgz), "Content-Type: application/gzip", "X-Release-SHA256: "+strings.Repeat("0", 64))
	if resp.Code != http.StatusUnprocessableEntity || !strings.Contains(resp.Body.String(), "release.sha256_mismatch") {
		t.Fatalf("wrong sha256: %d %s", resp.Code, resp.Body)
	}
	// unsigned: refused for an administrator
	uns := r.release("v1.4.0", false)
	resp = api.Post("/system/releases", bytes.NewReader(uns.Tgz), "Content-Type: application/gzip", "X-Release-SHA256: "+uns.SHA256)
	if resp.Code != http.StatusUnprocessableEntity || !strings.Contains(resp.Body.String(), "release.unsigned") {
		t.Fatalf("unsigned by an admin: %d %s", resp.Code, resp.Body)
	}
	// a release older than min_upgrade_from, unknown version
	if resp := api.Post("/system/upgrade", map[string]any{"version": "v9.9.9"}); resp.Code != http.StatusNotFound {
		t.Fatalf("unknown version: %d %s", resp.Code, resp.Body)
	}

	resp = api.Post("/system/upgrade", map[string]any{"version": "v1.1.0"}, "Idempotency-Key: k1")
	if resp.Code != http.StatusAccepted {
		t.Fatalf("upgrade: %d %s", resp.Code, resp.Body)
	}
	var acc UpgradeAccepted
	_ = json.Unmarshal(resp.Body.Bytes(), &acc)
	// the retry returns the first job
	resp = api.Post("/system/upgrade", map[string]any{"version": "v1.1.0"}, "Idempotency-Key: k1")
	var acc2 UpgradeAccepted
	_ = json.Unmarshal(resp.Body.Bytes(), &acc2)
	if acc2.JobID != acc.JobID {
		t.Fatalf("idempotency: %s vs %s", acc.JobID, acc2.JobID)
	}
	last := waitUpgrade(t, api, "succeeded")
	if res, _ := last["result"].(map[string]any); res["safety_backup"] != "safety.backup" || res["to"] != "v1.1.0" {
		t.Fatalf("result = %v", last["result"])
	}
	if resp := api.Post("/system/upgrade", map[string]any{"version": "v1.2.0"}); resp.Code != http.StatusAccepted {
		t.Fatalf("second upgrade: %d %s", resp.Code, resp.Body)
	}
	waitUpgrade(t, api, "succeeded")
	// the previous one cannot be deleted; a staged one can
	if resp := api.Delete("/system/releases/v1.1.0"); resp.Code != http.StatusConflict {
		t.Fatalf("delete the previous: %d %s", resp.Code, resp.Body)
	}
	// restore_backup is not done by a rollback
	if resp := api.Post("/system/upgrade/rollback", map[string]any{"restore_backup": true}); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("restore_backup: %d", resp.Code)
	}
	resp = api.Post("/system/upgrade/rollback", map[string]any{"to_version": "v1.1.0"})
	if resp.Code != http.StatusAccepted {
		t.Fatalf("rollback: %d %s", resp.Code, resp.Body)
	}
	// wait for the rollback job (the newest) to finish
	for i := 0; i < 400 && r.installed() != "v1.1.0"; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	last = waitUpgrade(t, api, "succeeded")
	if last["kind"] != "release.rollback" || r.installed() != "v1.1.0" {
		t.Fatalf("rollback: %v installed %s", last, r.installed())
	}
	resp = api.Get("/system/releases")
	var list ReleaseList
	_ = json.Unmarshal(resp.Body.Bytes(), &list)
	if len(list.Releases) != 2 || len(list.Keys) != 1 || list.Keys[0] != "org" {
		t.Fatalf("list = %+v", list)
	}
	// every state-changing call was audited
	seen := map[string]int{}
	for _, e := range au {
		seen[e.Action]++
	}
	for _, a := range []string{"release.upload", "upgrade.start", "upgrade.rollback"} {
		if seen[a] == 0 {
			t.Errorf("no audit entry %s: %v", a, seen)
		}
	}
}

func TestStandbyScopeUpgradesTheStandbyWithTheOwnerToken(t *testing.T) {
	rr := newScopeRig(t) // a standby; only the owner token passes
	r := newRelRig(t)
	rr.s.d.Releases = r.mgr
	rr.h = rr.s.StandbyHandler()
	rel := r.release("v1.1.0", true)
	do := func(method, path string, body []byte, token string, hdr ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.RemoteAddr = "192.0.2.50:4444"
		req.Header.Set("Authorization", "Bearer "+token)
		for _, h := range hdr {
			k, v, _ := strings.Cut(h, ": ")
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		rr.h.ServeHTTP(w, req)
		return w
	}
	// not the owner's token: refused, and nothing is staged
	if w := do("POST", "/api/v1/system/releases", rel.Tgz, "eims_other", "Content-Type: application/gzip"); w.Code == http.StatusCreated {
		t.Fatalf("another token uploaded a release: %d", w.Code)
	}
	if w := do("GET", "/api/v1/system/releases", nil, ""); w.Code == http.StatusOK {
		t.Fatalf("no token read the releases: %d", w.Code)
	}
	w := do("POST", "/api/v1/system/releases", rel.Tgz, "eims_owner", "Content-Type: application/gzip", "X-Release-SHA256: "+rel.SHA256)
	if w.Code != http.StatusCreated {
		t.Fatalf("upload on the standby: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/api/v1/system/releases", nil, "eims_owner"); w.Code != 200 || !strings.Contains(w.Body.String(), "v1.1.0") {
		t.Fatalf("list on the standby: %d %s", w.Code, w.Body)
	}
	// the standby needs no force, and no switchover
	w = do("POST", "/api/v1/system/upgrade", []byte(`{"version":"v1.1.0"}`), "eims_owner", "Content-Type: application/json")
	if w.Code != http.StatusAccepted {
		t.Fatalf("upgrade on the standby: %d %s", w.Code, w.Body)
	}
	for i := 0; i < 400; i++ {
		w = do("GET", "/api/v1/system/upgrade", nil, "eims_owner")
		if strings.Contains(w.Body.String(), `"state":"succeeded"`) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(w.Body.String(), `"state":"succeeded"`) || r.installed() != "v1.1.0" {
		t.Fatalf("status: %s installed %s", w.Body, r.installed())
	}
	// audited to the standby's queue (the active node gets it), not the database
	q, err := audit.PeekQueue(audit.QueuePath(rr.state), 20)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range q {
		seen[e.Entry.Action] = true
		if e.Entry.Action != "standby.auth_denied" && e.Entry.Actor.Name != "easymanager" {
			t.Errorf("actor = %+v", e.Entry.Actor)
		}
	}
	if !seen["release.upload"] || !seen["upgrade.start"] {
		t.Fatalf("queued audit entries: %v", seen)
	}
}
