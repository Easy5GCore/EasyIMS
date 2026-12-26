package api

import (
	"net/http"
	"testing"
)

func TestGrafanaPrefix(t *testing.T) {
	for in, want := range map[string]string{
		"":               "",
		"/p/core":        "/p/core",
		"/p/core/":       "/p/core",
		"/p/core-a":      "/p/core-a",
		"p/core":         "",
		"//evil.example": "",
		"/p//core":       "",
		"/p/c ore":       "",
		"/p/c?x=1":       "",
		"http://x/p":     "",
		"/p/\"><script>": "",
	} {
		r, _ := http.NewRequest(http.MethodGet, "/grafana/", nil)
		if in != "" {
			r.Header.Set("X-Forwarded-Prefix", in)
		}
		if got := grafanaPrefix(r); got != want {
			t.Errorf("X-Forwarded-Prefix %q: got %q, want %q", in, got, want)
		}
	}
}
