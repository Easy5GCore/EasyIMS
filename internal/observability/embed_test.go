package observability

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/paulmataruso/easyims/internal/auth"
)

// grafanaIndex is the page Grafana 13.0.2 (the version install-observability.sh
// pins) serves for a dashboard with root_url http://localhost/grafana/ and
// serve_from_sub_path, taken from the real container.
func grafanaIndex(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/grafana-13.0.2-index.html")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeSubPathGrafana serves the real index page (gzipped if the client
// accepts it and gz is set), a JSON dashboard answer, a redirect and the
// Live WebSocket. It records the Accept-Encoding it was asked with.
func fakeSubPathGrafana(t *testing.T, gz bool) (*httptest.Server, *string) {
	t.Helper()
	index := grafanaIndex(t)
	var acceptEnc string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		acceptEnc = r.Header.Get("Accept-Encoding")
		switch {
		case r.URL.Path == "/grafana/api/live/ws":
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
		case r.URL.Path == "/grafana/login":
			http.Redirect(w, r, "/grafana/d/eo5gs-nrf?orgId=1", http.StatusFound)
		case r.URL.Path == "/grafana/abs":
			w.Header().Set("Location", "http://localhost/grafana/dashboards")
			w.WriteHeader(http.StatusFound)
		case r.URL.Path == "/grafana/other":
			w.Header().Set("Location", "https://grafana.com/docs/")
			w.WriteHeader(http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/grafana/api/dashboards/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"meta":{"url":"/grafana/d/eo5gs-nrf/nrf","folderUrl":"/grafana/dashboards/f/easyopen5gs/","slug":"nrf"},"dashboard":{"links":[{"url":"/d/eo5gs-5gc"}]}}`)
		case strings.HasPrefix(r.URL.Path, "/grafana/public/build/"):
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = io.WriteString(w, `var base="/grafana/";`)
		default:
			w.Header().Set("Content-Type", "text/html; charset=UTF-8")
			if gz && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				var buf bytes.Buffer
				zw := gzip.NewWriter(&buf)
				_, _ = zw.Write(index)
				_ = zw.Close()
				w.Header().Set("Content-Encoding", "gzip")
				_, _ = w.Write(buf.Bytes())
				return
			}
			_, _ = w.Write(index)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &acceptEnc
}

func prefixOf(r *http.Request) string {
	if p := r.Header.Get("X-Forwarded-Prefix"); strings.HasPrefix(p, "/p/") {
		return p
	}
	return ""
}

func prefixedProxy(t *testing.T, gz bool) (*httptest.Server, *string) {
	t.Helper()
	g, enc := fakeSubPathGrafana(t, gz)
	h := NewProxy(ProxyOptions{
		Upstream: Upstream{URL: g.URL}, Prefix: prefixOf, DropCookies: []string{"s"},
		Principal: func(*http.Request) *auth.Principal { return principalOf(t, "operator") },
	})
	front := httptest.NewServer(h)
	t.Cleanup(front.Close)
	return front, enc
}

func get(t *testing.T, url string, h map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	for k, v := range h {
		req.Header.Set(k, v)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{DisableCompression: true}}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func TestGrafanaIndexHasSubPathReferences(t *testing.T) {
	// The fixture is the real page: it must carry the references the rewrite
	// exists for, so a Grafana upgrade that moves them fails here.
	idx := string(grafanaIndex(t))
	for _, want := range []string{`<base href="/grafana/" />`, `"appSubUrl":"/grafana"`, `"appUrl":"http://localhost/grafana/"`, `"url":"/grafana/dashboards"`} {
		if !strings.Contains(idx, want) {
			t.Errorf("fixture lacks %s", want)
		}
	}
}

func TestProxyPrefixRewritesHTML(t *testing.T) {
	front, _ := prefixedProxy(t, false)
	res, body := get(t, front.URL+"/grafana/d/eo5gs-nrf", map[string]string{"X-Forwarded-Prefix": "/p/core", "X-Easy-Embed": "1"})
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	s := string(body)
	if m := subPathRe.FindString(s); m != "" {
		i := strings.Index(s, m)
		t.Errorf("unprefixed Grafana path left: %q", s[max(0, i-40):min(len(s), i+60)])
	}
	for _, want := range []string{`<base href="/p/core/grafana/" />`, `"appSubUrl":"/p/core/grafana"`, `"url":"/p/core/grafana/dashboards"`, `"appUrl":"http://` + strings.TrimPrefix(front.URL, "http://") + `/p/core/grafana/"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s", want)
		}
	}
	// Links that are not Grafana's own stay as they are.
	if !strings.Contains(s, `https://github.com/grafana/grafana/issues/new`) || !strings.Contains(s, `public/plugins/grafana/img`) {
		t.Error("foreign grafana URLs were touched")
	}
	if res.Header.Get("Content-Length") != strconv.Itoa(len(body)) || res.ContentLength != int64(len(body)) {
		t.Errorf("Content-Length %q for %d bytes", res.Header.Get("Content-Length"), len(body))
	}
}

func TestProxyWithoutPrefixIsUnchanged(t *testing.T) {
	front, _ := prefixedProxy(t, true)
	idx := grafanaIndex(t)
	for _, hdr := range []map[string]string{
		nil,
		{"X-Easy-Embed": "1"},
		{"X-Forwarded-Prefix": "/not-a-p-prefix"}, // this test's Prefix func refuses it, like the real validators refuse bad values
	} {
		h := map[string]string{"Accept-Encoding": "gzip"}
		for k, v := range hdr {
			h[k] = v
		}
		res, body := get(t, front.URL+"/grafana/d/eo5gs-nrf", h)
		if res.Header.Get("Content-Encoding") != "gzip" {
			t.Errorf("%v: Content-Encoding = %q, the upstream's gzip must pass through", hdr, res.Header.Get("Content-Encoding"))
		}
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		plain, _ := io.ReadAll(zr)
		if !bytes.Equal(plain, idx) {
			t.Errorf("%v: HTML changed without a valid prefix", hdr)
		}
	}
	res, _ := get(t, front.URL+"/grafana/login", nil)
	if loc := res.Header.Get("Location"); loc != "/grafana/d/eo5gs-nrf?orgId=1" {
		t.Errorf("Location without prefix = %q", loc)
	}
}

func TestProxyPrefixLocation(t *testing.T) {
	front, _ := prefixedProxy(t, false)
	h := map[string]string{"X-Forwarded-Prefix": "/p/core"}
	for path, want := range map[string]string{
		"/grafana/login": "/p/core/grafana/d/eo5gs-nrf?orgId=1",
		"/grafana/abs":   "/p/core/grafana/dashboards",
		"/grafana/other": "https://grafana.com/docs/",
	} {
		res, _ := get(t, front.URL+path, h)
		if loc := res.Header.Get("Location"); loc != want {
			t.Errorf("%s: Location = %q, want %q", path, loc, want)
		}
	}
	// The /grafana redirect and the login redirect carry the prefix too.
	res, _ := get(t, front.URL+"/grafana", h)
	if loc := res.Header.Get("Location"); loc != "/p/core/grafana/" {
		t.Errorf("/grafana -> %q", loc)
	}
}

func TestProxyPrefixGzip(t *testing.T) {
	front, enc := prefixedProxy(t, true)
	res, body := get(t, front.URL+"/grafana/d/eo5gs-nrf", map[string]string{"X-Forwarded-Prefix": "/p/core", "Accept-Encoding": "br, gzip, zstd"})
	if *enc != "gzip" {
		t.Errorf("upstream Accept-Encoding = %q, want gzip only", *enc)
	}
	if res.Header.Get("Content-Encoding") != "" {
		t.Errorf("Content-Encoding %q on a rewritten page", res.Header.Get("Content-Encoding"))
	}
	if !strings.Contains(string(body), `<base href="/p/core/grafana/" />`) || subPathRe.Match(body) {
		t.Error("gzipped page was not rewritten")
	}
	if res.ContentLength != int64(len(body)) {
		t.Errorf("Content-Length %d for %d bytes", res.ContentLength, len(body))
	}
}

func TestProxyPrefixJSONAndAssets(t *testing.T) {
	front, _ := prefixedProxy(t, false)
	h := map[string]string{"X-Forwarded-Prefix": "/p/core"}
	_, body := get(t, front.URL+"/grafana/api/dashboards/uid/eo5gs-nrf", h)
	want := `{"meta":{"url":"/p/core/grafana/d/eo5gs-nrf/nrf","folderUrl":"/p/core/grafana/dashboards/f/easyopen5gs/","slug":"nrf"},"dashboard":{"links":[{"url":"/d/eo5gs-5gc"}]}}`
	if string(body) != want {
		t.Errorf("JSON = %s", body)
	}
	// Scripts are not rewritten.
	_, js := get(t, front.URL+"/grafana/public/build/app.js", h)
	if string(js) != `var base="/grafana/";` {
		t.Errorf("script changed: %s", js)
	}
}

func TestProxyPrefixWebSocket(t *testing.T) {
	front, _ := prefixedProxy(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hdr := http.Header{}
	hdr.Set("Origin", front.URL)
	hdr.Set("X-Forwarded-Prefix", "/p/core")
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(front.URL, "http")+"/grafana/api/live/ws", &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err := c.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	_, msg, err := c.Read(ctx)
	if err != nil || string(msg) != "echo:ping" {
		t.Errorf("got %q, %v", msg, err)
	}
}

func TestPrefixSubPathLeavesForeignURLs(t *testing.T) {
	in := `<a href="https://github.com/grafana/grafana">x</a> "public/plugins/grafana/img/a.svg" "/grafanaX" "/grafana/d/a" '/grafana' "/grafana"`
	got := string(prefixSubPath([]byte(in), "/p/n", "http://h"))
	want := `<a href="https://github.com/grafana/grafana">x</a> "public/plugins/grafana/img/a.svg" "/grafanaX" "/p/n/grafana/d/a" '/p/n/grafana' "/p/n/grafana"`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
