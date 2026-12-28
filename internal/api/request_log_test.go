package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A successful GET /api/v1/logs is not logged (EasyManager reads it every
// second); a failed one and every other request still are.
func TestRequestLogSkipsSuccessfulLogReads(t *testing.T) {
	var buf bytes.Buffer
	s := &Server{d: Deps{Log: slog.New(slog.NewTextHandler(&buf, nil))}}
	status := http.StatusOK
	h := s.requestLog(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	do := func(method, path string, st int) string {
		buf.Reset()
		status = st
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, path, nil))
		return buf.String()
	}
	if out := do("GET", "/api/v1/logs?fn=system", 200); out != "" {
		t.Errorf("a successful log read was logged: %s", out)
	}
	for name, tc := range map[string]struct {
		method, path string
		status       int
	}{
		"failed log read":  {"GET", "/api/v1/logs", 401},
		"log export":       {"GET", "/api/v1/logs/export", 200},
		"other read":       {"GET", "/api/v1/system", 200},
		"log destinations": {"POST", "/api/v1/logs/destinations", 200},
	} {
		if out := do(tc.method, tc.path, tc.status); !strings.Contains(out, "path="+tc.path) {
			t.Errorf("%s was not logged: %q", name, out)
		}
	}
}
