package observability

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/paulmataruso/easyims/internal/auth"
)

// principalOf builds a principal with the permissions of a built-in role.
func principalOf(t *testing.T, role string) *auth.Principal {
	t.Helper()
	for _, r := range auth.BuiltinRoles {
		if r.Name == role {
			perms := map[auth.Permission]bool{}
			for _, p := range r.Permissions {
				perms[p] = true
			}
			return &auth.Principal{UserID: 7, Username: "alice", DisplayName: "Alice Example", Roles: []string{role}, Permissions: perms, Via: "session"}
		}
	}
	t.Fatalf("no built-in role %q", role)
	return nil
}

// seen is what the fake Grafana received.
type seen struct {
	header http.Header
	host   string
	path   string
}

// fakeGrafana records every request and answers 200; /grafana/api/live/ws
// accepts a WebSocket and echoes.
func fakeGrafana(t *testing.T) (*httptest.Server, chan seen) {
	t.Helper()
	ch := make(chan seen, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ch <- seen{header: r.Header.Clone(), host: r.Host, path: r.URL.RequestURI()}
		if r.URL.Path == "/grafana/api/live/ws" {
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"localhost"}})
			if err != nil {
				return
			}
			defer c.CloseNow()
			typ, msg, err := c.Read(r.Context())
			if err != nil {
				return
			}
			_ = c.Write(r.Context(), typ, append([]byte("echo:"), msg...))
			return
		}
		w.Header().Set("X-Frame-Options", "deny")
		w.Header().Set("Content-Security-Policy", "script-src 'self'")
		_, _ = io.WriteString(w, "grafana")
	}))
	t.Cleanup(srv.Close)
	return srv, ch
}

func newTestProxy(grafana *httptest.Server, p *auth.Principal) http.Handler {
	return NewProxy(ProxyOptions{
		Upstream:    Upstream{URL: grafana.URL},
		Principal:   func(*http.Request) *auth.Principal { return p },
		DropCookies: []string{"easyims_session"},
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

func TestRoleFor(t *testing.T) {
	cases := map[string]Role{"admin": RoleAdmin, "operator": RoleEditor, "viewer": RoleViewer}
	for name, want := range cases {
		got, ok := RoleFor(principalOf(t, name))
		if !ok || got != want {
			t.Errorf("%s: got %q %v, want %q", name, got, ok, want)
		}
	}
	if _, ok := RoleFor(nil); ok {
		t.Error("nil principal mapped to a role")
	}
	none := &auth.Principal{Username: "x", Permissions: map[auth.Permission]bool{auth.PermSubscribersRead: true}}
	if _, ok := RoleFor(none); ok {
		t.Error("principal without services.read mapped to a role")
	}
	// An admin's API token restricted to services.read is only a Viewer.
	tok := principalOf(t, "admin")
	tok.TokenPerms = []auth.Permission{auth.PermServicesRead}
	if got, _ := RoleFor(tok); got != RoleViewer {
		t.Errorf("restricted token: got %q, want Viewer", got)
	}
}

func TestProxyStripsSpoofedIdentity(t *testing.T) {
	grafana, ch := fakeGrafana(t)
	h := newTestProxy(grafana, principalOf(t, "viewer"))

	req := httptest.NewRequest(http.MethodGet, "https://ims.example/grafana/api/dashboards/uid/x", nil)
	req.Host = "ims.example"
	// Every way a client could try to choose its Grafana identity.
	req.Header.Set("X-WEBAUTH-USER", "admin")
	req.Header.Set("X-Webauth-Role", "Admin")
	req.Header["X_WEBAUTH_USER"] = []string{"admin"}
	req.Header["x-webauth-name"] = []string{"Mallory"}
	req.Header.Set("Authorization", "Basic YWRtaW46YWRtaW4=")
	req.Header.Set("X-CSRF-Token", "easyims-csrf")
	req.Header.Set("Cookie", "easyims_session=secret; grafana_session_expiry=1; other=2")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	got := <-ch
	if v := got.header.Values(HeaderUser); len(v) != 1 || v[0] != "alice" {
		t.Errorf("%s = %q, want [alice]", HeaderUser, v)
	}
	if v := got.header.Values(HeaderRole); len(v) != 1 || v[0] != "Viewer" {
		t.Errorf("%s = %q, want [Viewer]", HeaderRole, v)
	}
	if v := got.header.Get(HeaderName); v != "Alice Example" {
		t.Errorf("%s = %q", HeaderName, v)
	}
	ours := map[string]bool{}
	for _, n := range []string{HeaderUser, HeaderName, HeaderRole} {
		ours[http.CanonicalHeaderKey(n)] = true
	}
	for name, v := range got.header {
		if !isIdentityHeader(name) {
			continue
		}
		if !ours[name] || len(v) != 1 {
			t.Errorf("spoofed header %s reached Grafana: %q", name, v)
		}
	}
	if got.header.Get("Authorization") != "" {
		t.Error("Authorization reached Grafana")
	}
	if got.header.Get("X-Csrf-Token") != "" {
		t.Error("EasyIMS CSRF token reached Grafana")
	}
	if c := got.header.Get("Cookie"); strings.Contains(c, "easyims_session") || !strings.Contains(c, "other=2") {
		t.Errorf("Cookie = %q: the session must be dropped, others kept", c)
	}
	if got.host != GrafanaHost {
		t.Errorf("Host = %q, want %q", got.host, GrafanaHost)
	}
	// easyims-api sets the framing headers for /grafana/ itself.
	if rec.Header().Get("X-Frame-Options") != "" || rec.Header().Get("Content-Security-Policy") != "" {
		t.Errorf("Grafana's framing headers were passed on: %v", rec.Header())
	}
}

func TestProxyHeaderSafeName(t *testing.T) {
	grafana, ch := fakeGrafana(t)
	p := principalOf(t, "admin")
	p.DisplayName = "Zoë\r\nX-WEBAUTH-ROLE: Admin"
	h := newTestProxy(grafana, p)
	req := httptest.NewRequest(http.MethodGet, "https://ims.example/grafana/", nil)
	h.ServeHTTP(httptest.NewRecorder(), req)
	got := <-ch
	if v := got.header.Get(HeaderName); v != "alice" {
		t.Errorf("%s = %q: a name unsafe for a header falls back to the login", HeaderName, v)
	}
	if v := got.header.Get(HeaderRole); v != "Admin" {
		t.Errorf("%s = %q", HeaderRole, v)
	}
}

func TestProxyRoles(t *testing.T) {
	grafana, ch := fakeGrafana(t)
	for role, want := range map[string]string{"admin": "Admin", "operator": "Editor", "viewer": "Viewer"} {
		h := newTestProxy(grafana, principalOf(t, role))
		req := httptest.NewRequest(http.MethodGet, "https://ims.example/grafana/api/user", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", role, rec.Code)
		}
		if got := (<-ch).header.Get(HeaderRole); got != want {
			t.Errorf("%s: role header %q, want %q", role, got, want)
		}
	}
}

func TestProxyRefusals(t *testing.T) {
	grafana, ch := fakeGrafana(t)
	anon := newTestProxy(grafana, nil)

	// A browser without a session goes to the login page and comes back.
	req := httptest.NewRequest(http.MethodGet, "https://ims.example/grafana/d/easyims-overview?orgId=1", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	rec := httptest.NewRecorder()
	anon.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login?next=%2Fgrafana%2Fd%2Feasyims-overview%3ForgId%3D1" {
		t.Errorf("browser without session: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	// Anything else without a session: 401, even with spoofed headers.
	req = httptest.NewRequest(http.MethodGet, "https://ims.example/grafana/api/dashboards/home", nil)
	req.Header.Set(HeaderUser, "admin")
	rec = httptest.NewRecorder()
	anon.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("API without session: %d", rec.Code)
	}

	// A user whose role has no services.read.
	none := &auth.Principal{Username: "bob", Permissions: map[auth.Permission]bool{auth.PermSubscribersRead: true}}
	rec = httptest.NewRecorder()
	newTestProxy(grafana, none).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://ims.example/grafana/", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("no role: %d", rec.Code)
	}

	// Another site posting with the user's cookie.
	h := newTestProxy(grafana, principalOf(t, "admin"))
	req = httptest.NewRequest(http.MethodPost, "https://ims.example/grafana/api/dashboards/db", strings.NewReader("{}"))
	req.Host = "ims.example"
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-origin POST: %d", rec.Code)
	}

	// Paths outside /grafana/ are not proxied; /grafana redirects.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://ims.example/grafana", nil))
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != SubPath {
		t.Errorf("/grafana: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	select {
	case s := <-ch:
		t.Errorf("a refused request reached Grafana: %s", s.path)
	default:
	}

	// A same-origin POST goes through with Grafana's own Origin.
	req = httptest.NewRequest(http.MethodPost, "https://ims.example/grafana/api/ds/query", strings.NewReader("{}"))
	req.Host = "ims.example"
	req.Header.Set("Origin", "https://ims.example")
	req.Header.Set("Referer", "https://ims.example/grafana/d/x")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin POST: %d", rec.Code)
	}
	got := <-ch
	if got.header.Get("Origin") != GrafanaOrigin || got.header.Get("Referer") != "" {
		t.Errorf("Origin %q Referer %q", got.header.Get("Origin"), got.header.Get("Referer"))
	}
}

func TestProxyUpstreamDown(t *testing.T) {
	h := NewProxy(ProxyOptions{
		Upstream:  Upstream{Socket: t.TempDir() + "/missing.sock"},
		Principal: func(*http.Request) *auth.Principal { return principalOf(t, "viewer") },
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://ims.example/grafana/", nil))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "grafana-server.service") {
		t.Errorf("%d %q", rec.Code, rec.Body)
	}
}

// TestProxyWebSocket checks that Grafana Live's WebSocket passes through,
// signed in, with the Origin Grafana expects.
func TestProxyWebSocket(t *testing.T) {
	grafana, ch := fakeGrafana(t)
	front := httptest.NewServer(newTestProxy(grafana, principalOf(t, "operator")))
	defer front.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hdr := http.Header{}
	hdr.Set("Origin", front.URL)
	hdr.Set(HeaderUser, "admin")
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(front.URL, "http")+"/grafana/api/live/ws", &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err := c.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	_, msg, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(msg) != "echo:ping" {
		t.Errorf("got %q", msg)
	}
	got := <-ch
	if got.header.Get("Origin") != GrafanaOrigin {
		t.Errorf("Origin = %q", got.header.Get("Origin"))
	}
	if got.header.Get(HeaderUser) != "alice" || got.header.Get(HeaderRole) != "Editor" {
		t.Errorf("identity %q/%q", got.header.Get(HeaderUser), got.header.Get(HeaderRole))
	}

	// A WebSocket from another site is refused.
	hdr.Set("Origin", "https://evil.example")
	if _, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(front.URL, "http")+"/grafana/api/live/ws", &websocket.DialOptions{HTTPHeader: hdr}); err == nil {
		t.Error("cross-origin WebSocket accepted")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin WebSocket: %v", err)
	}
}
