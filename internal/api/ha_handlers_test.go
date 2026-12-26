package api

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
)

const haNodeYAML = `id: a
hostname: core-a
management: 192.0.2.10
transit: 198.51.100.10
loopback: 198.51.100.110
link: 192.0.2.110
peer:
  id: b
  hostname: core-b
  management: 192.0.2.11
  transit: 198.51.100.11
  loopback: 198.51.100.111
  link: 192.0.2.111
`

// haFixture is a paired node with a fake controller on its control socket.
func haFixture(t *testing.T, role ha.Role, calls *[]string) hactl.Control {
	t.Helper()
	return haFixtureWith(t, role, calls, haNodeYAML)
}

// haFixtureWith is haFixture for the node.yaml given.
func haFixtureWith(t *testing.T, role ha.Role, calls *[]string, nodeYAML string) hactl.Control {
	t.Helper()
	dir, err := os.MkdirTemp("", "ha")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	c := hactl.Control{NodePath: filepath.Join(dir, "node.yaml"), StatusPath: filepath.Join(dir, "status.json"), Socket: filepath.Join(dir, "c.sock")}
	if err := os.WriteFile(c.NodePath, []byte(nodeYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	st := ha.Status{Node: "a", Role: role, Term: 4, Updated: time.Now(), Peer: ha.PeerView{Node: "b", Management: "192.0.2.11"}}
	b, _ := json.Marshal(st)
	if err := os.WriteFile(c.StatusPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", c.Socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		*calls = append(*calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/status":
			_ = json.NewEncoder(w).Encode(st)
		case "/switchover":
			_, _ = w.Write([]byte(`{"accepted":true,"reason":"started"}`))
		case "/maintenance":
			st.Maintenance = true
			_ = json.NewEncoder(w).Encode(st)
		}
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return c
}

func haAPI(t *testing.T, c hactl.Control, audits *[]audit.Entry, perms ...auth.Permission) humatest.TestAPI {
	t.Helper()
	_, api := humatest.New(t)
	p := &auth.Principal{UserID: 1, Username: "pat", Permissions: map[auth.Permission]bool{}}
	for _, x := range perms {
		p.Permissions[x] = true
	}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) { next(huma.WithValue(ctx, principalKey, p)) })
	s := &Server{api: api, d: Deps{Log: slog.New(slog.DiscardHandler), HA: c}, onAudit: func(e audit.Entry) { *audits = append(*audits, e) }}
	s.registerHA()
	return api
}

func TestHAPermissions(t *testing.T) {
	// ha.read: viewer and up; ha.write: admin only.
	has := func(role string, p auth.Permission) bool {
		for _, r := range auth.BuiltinRoles {
			if r.Name == role {
				for _, x := range r.Permissions {
					if x == p {
						return true
					}
				}
			}
		}
		return false
	}
	for _, role := range []string{"viewer", "operator", "admin"} {
		if !has(role, auth.PermHARead) {
			t.Errorf("%s lacks ha.read", role)
		}
	}
	for _, role := range []string{"viewer", "operator"} {
		if has(role, auth.PermHAWrite) {
			t.Errorf("%s has ha.write", role)
		}
	}
	if !has("admin", auth.PermHAWrite) {
		t.Error("admin lacks ha.write")
	}

	var calls []string
	var au []audit.Entry
	c := haFixture(t, ha.RoleActive, &calls)
	viewer := haAPI(t, c, &au, auth.PermHARead)
	if r := viewer.Get("/ha/status"); r.Code != http.StatusOK {
		t.Fatalf("viewer status: %d", r.Code)
	}
	for _, p := range []string{"/ha/switchover"} {
		if r := viewer.Post(p); r.Code != http.StatusForbidden {
			t.Fatalf("viewer %s: %d", p, r.Code)
		}
	}
	if r := viewer.Post("/ha/maintenance", map[string]any{"on": true}); r.Code != http.StatusForbidden {
		t.Fatalf("viewer maintenance: %d", r.Code)
	}
	none := haAPI(t, c, &au)
	if r := none.Get("/ha/status"); r.Code != http.StatusForbidden {
		t.Fatalf("no permission status: %d", r.Code)
	}
	if len(au) != 0 {
		t.Fatalf("refused requests were audited: %+v", au)
	}
	for _, c := range calls {
		if c != "GET /status" {
			t.Fatalf("a refused request reached the controller: %v", calls)
		}
	}
}

func TestHAProxyAndAudit(t *testing.T) {
	var calls []string
	var au []audit.Entry
	c := haFixture(t, ha.RoleActive, &calls)
	adm := haAPI(t, c, &au, auth.PermHARead, auth.PermHAWrite)

	r := adm.Get("/ha/status")
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"paired":true`) || !strings.Contains(r.Body.String(), `"term":4`) {
		t.Fatalf("status: %d %s", r.Code, r.Body)
	}
	if r := adm.Post("/ha/switchover"); r.Code != 200 || !strings.Contains(r.Body.String(), `"accepted":true`) {
		t.Fatalf("switchover: %d %s", r.Code, r.Body)
	}
	if r := adm.Post("/ha/maintenance", map[string]any{"on": true}); r.Code != 200 || !strings.Contains(r.Body.String(), `"maintenance":true`) {
		t.Fatalf("maintenance: %d %s", r.Code, r.Body)
	}
	var got []string
	for _, e := range au {
		got = append(got, e.Action+":"+e.Result)
	}
	if strings.Join(got, ",") != "ha.switchover:success,ha.maintenance:success" {
		t.Fatalf("audit: %v", got)
	}

	// The controller is down: 503 and the failure is audited.
	c.Socket = filepath.Join(filepath.Dir(c.Socket), "gone.sock")
	down := haAPI(t, c, &au, auth.PermHARead, auth.PermHAWrite)
	if r := down.Post("/ha/switchover"); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("no controller: %d", r.Code)
	}
	if last := au[len(au)-1]; last.Action != "ha.switchover" || last.Result != audit.ResultFailure {
		t.Fatalf("failure audit: %+v", last)
	}
}

func TestHASingleNode(t *testing.T) {
	var au []audit.Entry
	c := hactl.Control{NodePath: filepath.Join(t.TempDir(), "node.yaml")}
	api := haAPI(t, c, &au, auth.PermHARead)
	if r := api.Get("/ha/role"); r.Code != 200 || !strings.Contains(r.Body.String(), `"paired":false`) {
		t.Fatalf("role: %d %s", r.Code, r.Body)
	}
	if r := api.Get("/ha/status"); r.Code != 200 || !strings.Contains(r.Body.String(), `"paired":false`) {
		t.Fatalf("status: %d %s", r.Code, r.Body)
	}
}

func TestHARoleIsPublic(t *testing.T) {
	var calls []string
	var au []audit.Entry
	c := haFixture(t, ha.RoleStandby, &calls)
	api := haAPI(t, c, &au) // no principal permissions at all
	r := api.Get("/ha/role")
	if r.Code != 200 {
		t.Fatalf("role: %d", r.Code)
	}
	var got HARoleInfo
	if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Paired || got.Node != "a" || got.Role != "standby" || got.Term != 4 || got.PeerManagement != "192.0.2.11" {
		t.Fatalf("role: %+v", got)
	}
}

func TestStandbyHandler(t *testing.T) {
	var calls []string
	c := haFixture(t, ha.RoleStandby, &calls)
	h := (&Server{d: Deps{Log: slog.New(slog.DiscardHandler), HA: c}}).StandbyHandler()
	get := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	if w := get("GET", "/healthz"); w.Code != 200 {
		t.Fatalf("healthz: %d", w.Code)
	}
	if w := get("GET", "/api/v1/ha/role"); w.Code != 200 || !strings.Contains(w.Body.String(), `"role":"standby"`) {
		t.Fatalf("role: %d %s", w.Code, w.Body)
	}
	if w := get("GET", "/api/v1/ha/status"); w.Code != 200 || !strings.Contains(w.Body.String(), `"paired":true`) {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
	// Everything else under /api is refused with a stable code; writes too.
	for _, tc := range [][2]string{{"GET", "/api/v1/auth/me"}, {"POST", "/api/v1/auth/login"}, {"POST", "/api/v1/ha/switchover"}, {"GET", "/api/v1/subscribers"}} {
		w := get(tc[0], tc[1])
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"ha.standby"`) {
			t.Fatalf("%v: %d %s", tc, w.Code, w.Body)
		}
	}
	for _, x := range calls {
		if x != "GET /status" {
			t.Fatalf("the standby called the controller with %q", x)
		}
	}
}
