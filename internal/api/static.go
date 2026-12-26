package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/paulmataruso/easyims/web"
)

// staticHandler serves the built UI: from Config.WebDir when set (useful
// in development), otherwise from the copy embedded at build time. Unknown
// paths fall back to index.html for client-side routing.
func (s *Server) staticHandler() http.Handler {
	var root fs.FS
	if s.d.Config.WebDir != "" {
		root = os.DirFS(s.d.Config.WebDir)
	} else {
		sub, err := fs.Sub(web.Dist, "dist")
		if err != nil {
			return http.NotFoundHandler()
		}
		root = sub
	}
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if st, err := fs.Stat(root, p); err != nil || st.IsDir() {
			if _, err := fs.Stat(root, "index.html"); err != nil {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("The EasyIMS web UI was not included in this build. The API is described at /api/v1/openapi.json.\n"))
				return
			}
			s.serveIndex(w, r, root)
			return
		} else if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		if p == "index.html" {
			s.serveIndex(w, r, root)
			return
		}
		files.ServeHTTP(w, r)
	})
}

// prefixRe is what X-Forwarded-Prefix may hold: EasyManager's reverse proxy
// serves this app under /p/<name> (docs/guides/easymanager-ownership.md).
var prefixRe = regexp.MustCompile(`^/[A-Za-z0-9/_-]{1,64}$`)

// EasyEnv is what index.html tells the page about how it is served
// (window.__EASY__): the base path of the proxy and whether the page is
// embedded in EasyManager's console (no sidebar, top bar or sign-in page).
type EasyEnv struct {
	Base  string `json:"base"`
	Embed bool   `json:"embed"`
}

// easyEnvOf reads the proxy's headers: X-Forwarded-Prefix (validated, else
// no base path) and X-Easy-Embed: 1.
func easyEnvOf(r *http.Request) EasyEnv {
	var e EasyEnv
	if p := strings.TrimRight(r.Header.Get("X-Forwarded-Prefix"), "/"); prefixRe.MatchString(p) && !strings.Contains(p, "//") {
		e.Base = p
	}
	e.Embed = r.Header.Get("X-Easy-Embed") == "1"
	return e
}

// redirectTo is http.Redirect for a path of this app: behind EasyManager's
// proxy (X-Forwarded-Prefix) the Location carries the prefix.
func redirectTo(w http.ResponseWriter, r *http.Request, path string, code int) {
	if strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") {
		path = easyEnvOf(r).Base + path
	}
	http.Redirect(w, r, path, code)
}

var relAssetRe = regexp.MustCompile(`(src|href)="\./`)

// renderIndex makes the page for env: the built index.html has relative
// asset URLs (Vite base ./); they become absolute under the base path, and
// window.__EASY__ is injected before the first script. It returns the page
// and the CSP source of the injected inline script.
func renderIndex(index []byte, env EasyEnv) ([]byte, string) {
	b, _ := json.Marshal(env)
	inline := "window.__EASY__=" + string(b) + ";"
	sum := sha256.Sum256([]byte(inline))
	src := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	out := relAssetRe.ReplaceAll(index, []byte(`$1="`+env.Base+`/`))
	tag := []byte("<script>" + inline + "</script>")
	if i := bytes.Index(out, []byte("<head>")); i >= 0 {
		i += len("<head>")
		out = append(out[:i:i], append(tag, out[i:]...)...)
	} else {
		out = append(tag, out...)
	}
	return out, src
}

// serveIndex answers a client-side route (and /) with the page.
func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request, root fs.FS) {
	index, err := fs.ReadFile(root, "index.html")
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("The EasyIMS web UI was not included in this build. The API is described at /api/v1/openapi.json.\n"))
		return
	}
	page, hash := renderIndex(index, easyEnvOf(r))
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Vary", "X-Forwarded-Prefix, X-Easy-Embed")
	h.Set("Content-Security-Policy", contentSecurityPolicy(hash, r.Header.Get("X-Easy-Embed") == "1"))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(page)
}
