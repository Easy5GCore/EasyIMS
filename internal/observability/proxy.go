package observability

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/paulmataruso/easyims/internal/auth"
)

// Role is a Grafana organisation role.
type Role string

// Grafana organisation roles.
const (
	RoleViewer Role = "Viewer"
	RoleEditor Role = "Editor"
	RoleAdmin  Role = "Admin"
)

// RoleFor maps an EasyIMS principal to a Grafana role by what the principal
// may do in EasyIMS, so custom roles map sensibly too: whoever manages
// users (the admin role) is a Grafana Admin, whoever may change settings
// (operator) an Editor, and whoever may see service state (viewer) a
// Viewer. Anyone else gets no access.
func RoleFor(p *auth.Principal) (Role, bool) {
	switch {
	case p == nil:
		return "", false
	case p.Can(auth.PermUsersManage):
		return RoleAdmin, true
	case p.Can(auth.PermConfigWrite):
		return RoleEditor, true
	case p.Can(auth.PermServicesRead):
		return RoleViewer, true
	}
	return "", false
}

// Upstream is where Grafana listens: a Unix socket path, or (for tests) a
// base URL such as http://127.0.0.1:3000.
type Upstream struct {
	Socket string
	URL    string
}

// ProxyOptions configure the Grafana proxy.
type ProxyOptions struct {
	Upstream Upstream
	// Principal returns the authenticated EasyIMS user of a request, or nil.
	Principal func(*http.Request) *auth.Principal
	// DropCookies are cookies that never reach Grafana (the EasyIMS session).
	DropCookies []string
	// LoginPath is where unauthenticated browsers are sent.
	LoginPath string
	// Prefix returns the path prefix the page is served under (the validated
	// X-Forwarded-Prefix of EasyManager's /p/<seg> proxy), or "". When set,
	// Grafana's HTML and redirects are rewritten to live under it.
	Prefix func(*http.Request) string
	Log    *slog.Logger
}

// NewProxy returns the /grafana/ handler. Every request is checked against
// the EasyIMS session: without one, browsers are sent to the login page and
// other clients get 401. Headers a client could use to pose as someone else
// in Grafana are removed, and the auth.proxy headers are set from the
// session. WebSocket upgrades (Grafana Live) pass through.
func NewProxy(o ProxyOptions) http.Handler {
	if o.LoginPath == "" {
		o.LoginPath = "/login"
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	target := &url.URL{Scheme: "http", Host: GrafanaHost}
	tr := &http.Transport{
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 2 * time.Minute,
	}
	if o.Upstream.Socket != "" {
		sock := o.Upstream.Socket
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}
	} else if u, err := url.Parse(o.Upstream.URL); err == nil {
		target = u
	}
	p := &proxy{opts: o}
	p.rp = &httputil.ReverseProxy{
		Transport: tr,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			// Grafana compares Origin with Host (CSRF) and with root_url
			// (Live); the proxy already checked the browser's Origin against
			// EasyIMS's own host, so it presents Grafana's own origin.
			pr.Out.Host = GrafanaHost
			if pr.Out.Header.Get("Origin") != "" {
				pr.Out.Header.Set("Origin", GrafanaOrigin)
			}
			pr.Out.Header.Del("Referer")
			if requestPrefix(pr.In) != "" {
				// The HTML and JSON are rewritten, so they must arrive as
				// identity or gzip, which rewriteResponse can undo.
				if pr.Out.Header.Get("Accept-Encoding") != "" {
					pr.Out.Header.Set("Accept-Encoding", "gzip")
				}
			}
			u := userFrom(pr.In.Context())
			setIdentity(pr.Out.Header, u)
		},
		ModifyResponse: func(res *http.Response) error {
			// easyims-api sets these for /grafana/ itself.
			for _, h := range []string{"X-Frame-Options", "Content-Security-Policy", "X-Content-Type-Options", "Referrer-Policy", "Strict-Transport-Security"} {
				res.Header.Del(h)
			}
			if prefix := requestPrefix(res.Request); prefix != "" {
				return rewriteResponse(res, prefix)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if !errors.Is(err, context.Canceled) {
				o.Log.Warn("grafana proxy", "path", r.URL.Path, "err", err)
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("Grafana is not answering. Check grafana-server.service in Services.\n"))
		},
	}
	return p
}

type proxy struct {
	opts ProxyOptions
	rp   *httputil.ReverseProxy
}

type userKey struct{}

// User is who Grafana is told the request comes from.
type User struct {
	Login string
	Name  string
	Role  Role
}

func userFrom(ctx context.Context) User {
	u, _ := ctx.Value(userKey{}).(User)
	return u
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path+"/" == SubPath {
		target := SubPath
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		if prefix := p.opts.Prefix; prefix != nil {
			target = prefix(r) + target
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}
	if !strings.HasPrefix(r.URL.Path, SubPath) {
		http.NotFound(w, r)
		return
	}
	if p.opts.Prefix != nil {
		if prefix := p.opts.Prefix(r); prefix != "" {
			ctx := context.WithValue(r.Context(), prefixKey{}, prefix)
			r = r.WithContext(context.WithValue(ctx, originKey{}, externalOrigin(r)))
		}
	}
	pr := p.opts.Principal(r)
	if pr == nil {
		if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
			http.Redirect(w, r, requestPrefix(r)+p.opts.LoginPath+"?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
			return
		}
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	role, ok := RoleFor(pr)
	if !ok {
		http.Error(w, "your EasyIMS role does not include the dashboards", http.StatusForbidden)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && !sameOrigin(o, r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	stripIdentity(r.Header, p.opts.DropCookies)
	u := User{Login: pr.Username, Name: headerSafe(pr.DisplayName), Role: role}
	if u.Name == "" {
		u.Name = u.Login
	}
	p.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
}

// sameOrigin reports whether a browser Origin is EasyIMS itself: the same
// host and port the request was sent to.
func sameOrigin(origin string, r *http.Request) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// isIdentityHeader matches every spelling of the auth.proxy headers, also
// with underscores, which some proxies treat as dashes.
func isIdentityHeader(name string) bool {
	n := strings.ToLower(strings.ReplaceAll(name, "_", "-"))
	return strings.HasPrefix(n, "x-webauth-")
}

// stripIdentity removes everything a client could use to choose its
// Grafana identity, or that Grafana has no business seeing: the auth.proxy
// headers, Authorization (EasyIMS API tokens and Grafana's own token or
// basic auth), the EasyIMS CSRF token and session cookie.
func stripIdentity(h http.Header, dropCookies []string) {
	for name := range h {
		if isIdentityHeader(name) {
			delete(h, name)
		}
	}
	h.Del("Authorization")
	h.Del("X-Csrf-Token")
	if len(dropCookies) == 0 {
		return
	}
	var kept []string
	for _, line := range h.Values("Cookie") {
		for _, part := range strings.Split(line, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			name, _, _ := strings.Cut(part, "=")
			drop := false
			for _, d := range dropCookies {
				if strings.TrimSpace(name) == d {
					drop = true
					break
				}
			}
			if !drop {
				kept = append(kept, part)
			}
		}
	}
	h.Del("Cookie")
	if len(kept) > 0 {
		h.Set("Cookie", strings.Join(kept, "; "))
	}
}

func setIdentity(h http.Header, u User) {
	for name := range h {
		if isIdentityHeader(name) {
			delete(h, name)
		}
	}
	if u.Login == "" {
		return
	}
	h.Set(HeaderUser, u.Login)
	h.Set(HeaderName, u.Name)
	h.Set(HeaderRole, string(u.Role))
}

// headerSafe returns s if it can travel in a header unencoded, else "".
func headerSafe(s string) string {
	for _, r := range s {
		if r > unicode.MaxASCII || r < 0x20 || r == 0x7f {
			return ""
		}
	}
	return strings.TrimSpace(s)
}
