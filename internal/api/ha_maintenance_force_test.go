package api

import (
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
)

// POST /ha/maintenance {on:false, force:true} lifts the mode and has the
// root agent clear the installer's marker; force without it leaves the
// marker, and force with on=true is refused.
func TestHAMaintenanceForceClearsTheInstallerMarker(t *testing.T) {
	var mu sync.Mutex
	var cleared int
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /v1/ha/maintenance/marker", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		cleared++
		mu.Unlock()
		_, _ = w.Write([]byte(`{"removed":true}`))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	var calls []string
	var audits []audit.Entry
	_, api := humatest.New(t)
	p := &auth.Principal{UserID: 1, Username: "pat", Permissions: map[auth.Permission]bool{auth.PermHAWrite: true}}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) { next(huma.WithValue(ctx, principalKey, p)) })
	s := &Server{api: api, d: Deps{Log: slog.New(slog.DiscardHandler), HA: haFixture(t, ha.RoleActive, &calls), Agent: agentapi.NewClient(sock)},
		onAudit: func(e audit.Entry) { audits = append(audits, e) }}
	s.registerHA()

	if r := api.Post("/ha/maintenance", map[string]any{"on": false}); r.Code != 200 || cleared != 0 {
		t.Fatalf("plain: %d %s (marker cleared %d)", r.Code, r.Body, cleared)
	}
	if r := api.Post("/ha/maintenance", map[string]any{"on": true, "force": true}); r.Code != http.StatusUnprocessableEntity || cleared != 0 {
		t.Fatalf("force with on: %d %s", r.Code, r.Body)
	}
	if r := api.Post("/ha/maintenance", map[string]any{"on": false, "force": true, "reason": "stuck upgrade"}); r.Code != 200 || cleared != 1 {
		t.Fatalf("force: %d %s (marker cleared %d)", r.Code, r.Body, cleared)
	}
	last := audits[len(audits)-1]
	if last.Action != "ha.maintenance" || last.Result != audit.ResultSuccess || last.Details["marker_cleared"] != true || last.Details["force"] != true {
		t.Errorf("audit %+v", last)
	}
	if !strings.Contains(strings.Join(calls, ","), "POST /maintenance") {
		t.Errorf("controller calls %v", calls)
	}
}
