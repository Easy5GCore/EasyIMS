package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestRenderIndexPrefix(t *testing.T) {
	index := []byte(`<!doctype html><html><head><link rel="icon" href="./favicon.svg"><script type="module" src="./assets/index-1.js"></script><link rel="stylesheet" href="./assets/index-1.css"></head><body><a href="#x"></a></body></html>`)
	out, src := renderIndex(index, EasyEnv{Base: "/c/ims", Embed: true})
	s := string(out)
	if strings.Contains(s, "<base") {
		t.Error("a <base> tag breaks SVG url(#id) and #anchors")
	}
	for _, want := range []string{`href="/c/ims/favicon.svg"`, `src="/c/ims/assets/index-1.js"`, `href="/c/ims/assets/index-1.css"`, `window.__EASY__={"base":"/c/ims","embed":true};`, `href="#x"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
	if !strings.HasPrefix(src, "'sha256-") {
		t.Errorf("csp source %q", src)
	}
	out, _ = renderIndex(index, EasyEnv{})
	if !strings.Contains(string(out), `src="/assets/index-1.js"`) || strings.Contains(string(out), `"./`) || strings.Contains(string(out), "<base") {
		t.Errorf("no prefix: %s", out)
	}
}

func TestEasyEnvOf(t *testing.T) {
	for in, want := range map[string]string{"/c/ims": "/c/ims", "/c/ims/": "/c/ims", "": "", "//evil": "", "/a b": "", "https://x": ""} {
		r, _ := newReq(in)
		if got := easyEnvOf(r).Base; got != want {
			t.Errorf("prefix %q: %q, want %q", in, got, want)
		}
	}
}

func newReq(prefix string) (*http.Request, error) {
	r, err := http.NewRequest("GET", "/", nil)
	if prefix != "" {
		r.Header.Set("X-Forwarded-Prefix", prefix)
	}
	return r, err
}
