package api

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/hajoin"
)

func TestHAPagePermissions(t *testing.T) {
	var calls []string
	var au []audit.Entry
	c := haFixture(t, ha.RoleActive, &calls)

	// ha.read reads, never writes.
	viewer := haAPI(t, c, &au, auth.PermHARead)
	for _, p := range []string{"/ha/settings", "/ha/pairing", "/ha/archives", "/ha/operation"} {
		if r := viewer.Get(p); r.Code == http.StatusForbidden || r.Code == http.StatusUnauthorized {
			t.Errorf("viewer GET %s: %d", p, r.Code)
		}
	}
	writes := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/ha/reseed", nil},
		{http.MethodPost, "/ha/force", map[string]any{"action": "release", "confirm": "release node a"}},
		{http.MethodPost, "/ha/dissolve", map[string]any{"dry_run": true}},
		{http.MethodPost, "/ha/rekey", map[string]any{"node": "both", "dry_run": true}},
		{http.MethodPost, "/ha/leave/finish", nil},
		{http.MethodPut, "/ha/settings/upstream", map[string]any{"upstream_rid": "198.51.100.1"}},
		{http.MethodPut, "/ha/settings/transit-bfd", map[string]any{"enabled": true}},
		{http.MethodPost, "/ha/pairing/offer", nil},
		{http.MethodDelete, "/ha/pairing/offer", nil},
		{http.MethodGet, "/ha/pairing/peer-certificate?address=198.51.100.11", nil},
		{http.MethodPost, "/ha/pairing/session", map[string]any{"mode": "pair", "peer_address": "198.51.100.11", "fingerprint": "AB", "code": "x"}},
		{http.MethodPost, "/ha/pairing/session/confirm", nil},
		{http.MethodPost, "/ha/pairing/session/retry", nil},
		{http.MethodDelete, "/ha/pairing/session", nil},
	}
	for _, w := range writes {
		args := []any{}
		if w.body != nil {
			args = append(args, w.body)
		}
		if r := viewer.Do(w.method, w.path, args...); r.Code != http.StatusForbidden {
			t.Errorf("viewer %s %s: %d", w.method, w.path, r.Code)
		}
	}
	none := haAPI(t, c, &au)
	for _, p := range []string{"/ha/settings", "/ha/pairing", "/ha/events", "/ha/archives"} {
		if r := none.Get(p); r.Code != http.StatusForbidden {
			t.Errorf("no permission GET %s: %d", p, r.Code)
		}
	}
	if len(au) != 0 {
		t.Fatalf("refused requests were audited: %+v", au)
	}
	if len(calls) != 0 {
		t.Fatalf("refused requests reached the controller: %v", calls)
	}
}

func TestHAPageConfirmations(t *testing.T) {
	var calls []string
	var au []audit.Entry
	c := haFixture(t, ha.RoleActive, &calls)
	admin := haAPI(t, c, &au, auth.PermHARead, auth.PermHAWrite)
	for _, body := range []map[string]any{
		{"action": "release", "confirm": "release"},
		{"action": "release", "confirm": "release node b"},
		{"action": "release", "confirm": "release node a", "override_routing": true},
		{"action": "promote", "confirm": "promote node a"},
	} {
		if r := admin.Post("/ha/force", body); r.Code != http.StatusUnprocessableEntity {
			t.Errorf("force %v: %d", body, r.Code)
		}
	}
	// The right confirmation passes the check (the agent is absent here).
	if r := admin.Post("/ha/force", map[string]any{"action": "release", "confirm": "Release node a"}); r.Code != http.StatusServiceUnavailable {
		t.Errorf("force with the confirmation: %d %s", r.Code, r.Body)
	}
	if r := admin.Post("/ha/dissolve", map[string]any{"dry_run": false}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("dissolve without the confirmation: %d", r.Code)
	}
	if r := admin.Post("/ha/dissolve", map[string]any{"dry_run": false, "confirm": "dissolve the pair"}); r.Code != http.StatusServiceUnavailable {
		t.Errorf("dissolve with the confirmation: %d", r.Code)
	}
	// Finishing a leave is for a node that already left: a node of a pair
	// is refused before the agent is asked.
	if r := admin.Post("/ha/leave/finish"); r.Code != http.StatusConflict {
		t.Errorf("finish a leave on a paired node: %d %s", r.Code, r.Body)
	}
	if len(au) != 0 {
		t.Fatalf("refused requests were audited: %+v", au)
	}
}

func TestHAPeerEndpointsArePublic(t *testing.T) {
	var calls []string
	c := haFixture(t, ha.RoleActive, &calls)
	_, api := humatest.New(t)
	var au []audit.Entry
	s := &Server{api: api, d: Deps{Log: slog.New(slog.DiscardHandler), HA: c}, onAudit: func(e audit.Entry) { au = append(au, e) }}
	s.registerHA()
	// No principal: the peer endpoints answer (503 without an agent), the
	// rest need a sign-in.
	if r := api.Get("/ha/pairing/progress"); r.Code != http.StatusServiceUnavailable {
		t.Errorf("progress: %d", r.Code)
	}
	// The protocol's own messages pass the API's validation (503: no
	// agent here, not 422).
	fp := strings.TrimSuffix(strings.Repeat("AB:", 32), ":")
	snd, err := hajoin.NewSender("easyims", hajoin.NewCode(), fp)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	h := snd.Hello(hajoin.NodeInfo{Product: "easyims", Version: "dev", Hostname: "core-a", Management: "192.0.2.10"}, now)
	m, err := snd.Bundle("c2VydmVy", []byte("bundle"), now)
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]any{"/ha/pairing/peer/hello": h, "/ha/pairing/peer/bundle": m, "/ha/pairing/peer/retry": snd.Retry(now)} {
		if r := api.Post(path, body); r.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: %d %s", path, r.Code, r.Body)
		}
	}
	if r := api.Get("/ha/settings"); r.Code != http.StatusUnauthorized {
		t.Errorf("settings: %d", r.Code)
	}
}

func TestHAPeerRateLimit(t *testing.T) {
	peerLimiter.Lock()
	clear(peerLimiter.m)
	peerLimiter.Unlock()
	n := 0
	for range 50 {
		if peerAllowed("203.0.113.9") {
			n++
		}
	}
	if n < 10 || n > 11 {
		t.Fatalf("allowed %d of 50 at once, want the burst of 10", n)
	}
	if !peerAllowed("203.0.113.10") {
		t.Fatal("another source is limited too")
	}
}

func TestHAEventFromLog(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		line  string
		kind  string
		level string
		title string
	}{
		{`time=2026-12-20T10:00:00Z level=INFO msg=role from=standby to=promoting reason="peer lost: no heartbeat on either path"`, "role", "warning", "standby → promoting"},
		{`time=2026-12-20T10:00:00Z level=INFO msg=role from=promoting to=active reason=promoted`, "role", "info", "promoting → active"},
		{`time=2026-12-20T10:00:00Z level=WARN msg=alert key=pair_degraded level=critical text="no standby can take over"`, "alert", "critical", "no standby can take over"},
		{`{"time":"2026-12-20T10:00:00Z","level":"WARN","msg":"alert","key":"maintenance_long","level":"warning","text":"maintenance for 2h"}`, "alert", "warning", "maintenance for 2h"},
		{`time=2026-12-20T10:00:00Z level=INFO msg="alert cleared" key=pair_degraded`, "alert_cleared", "info", "cleared: pair_degraded"},
		{`{"time":"2026-12-20T10:00:00Z","level":"INFO","msg":"role","from":"active","to":"fault","reason":"unit failed"}`, "role", "critical", "active → fault"},
	}
	for _, c := range cases {
		ev, ok := eventFromLog(at, c.line)
		if !ok || ev.Kind != c.kind || ev.Level != c.level || ev.Title != c.title {
			t.Errorf("%s:\n got %+v %v", c.line, ev, ok)
		}
	}
	if _, ok := eventFromLog(at, `time=x level=INFO msg="heartbeat sent"`); ok {
		t.Error("a non-event line became an event")
	}
	if ev, _ := eventFromLog(at, cases[0].line); ev.Detail != "peer lost: no heartbeat on either path" {
		t.Errorf("reason: %q", ev.Detail)
	}
}

func TestHATimersHaveReasons(t *testing.T) {
	for _, tm := range haTimers() {
		if tm.Seconds <= 0 || tm.Label == "" || tm.Meaning == "" || tm.Why == "" {
			t.Errorf("timer %s is not fully explained: %+v", tm.Key, tm)
		}
	}
}

// probeAgent is a stand-in agent for the certificate probe: it refuses
// loopback (as the real one does) and answers one peer.
func probeAgent(t *testing.T, queries *[]string, mu *sync.Mutex) *agentapi.Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ha/pair/peer-certificate", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*queries = append(*queries, r.URL.RawQuery)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("address") == "127.0.0.1" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(agentapi.Error{Code: "refused", Error: "refused pairing target: 127.0.0.1 is a loopback address"})
			return
		}
		_ = json.NewEncoder(w).Encode(agentapi.HACertProbe{Target: r.URL.Query().Get("address") + ":8443", CertSummary: hajoin.CertSummary{Fingerprint: fpB, Subject: "CN=node-b"}})
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return agentapi.NewClient(sock)
}

const fpB = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"

// probeAPI is the HA page's API signed in as session (an admin's sign-in).
func probeAPI(t *testing.T, a *agentapi.Client, audits *[]audit.Entry, session string) humatest.TestAPI {
	t.Helper()
	var calls []string
	c := haFixture(t, ha.RoleActive, &calls)
	_, api := humatest.New(t)
	p := &auth.Principal{UserID: 1, Username: "pat", Via: "session", SessionHash: []byte(session), Permissions: map[auth.Permission]bool{auth.PermHARead: true, auth.PermHAWrite: true}}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) { next(huma.WithValue(ctx, principalKey, p)) })
	s := &Server{api: api, d: Deps{Log: slog.New(slog.DiscardHandler), HA: c, Agent: a}, onAudit: func(e audit.Entry) { *audits = append(*audits, e) }}
	s.registerHA()
	return api
}

func TestHAPeerCertificateProbe(t *testing.T) {
	probeLimiter.Lock()
	clear(probeLimiter.m)
	probeLimiter.Unlock()
	var queries []string
	var mu sync.Mutex
	a := probeAgent(t, &queries, &mu)
	var au []audit.Entry
	api := probeAPI(t, a, &au, "session-1")

	// A peer: fingerprint and subject only; the agent gets the address and
	// no port (the agent uses the web UI port).
	r := api.Get("/ha/pairing/peer-certificate?address=192.0.2.11")
	if r.Code != http.StatusOK {
		t.Fatalf("probe: %d %s", r.Code, r.Body)
	}
	var got map[string]any
	_ = json.Unmarshal(r.Body.Bytes(), &got)
	delete(got, "$schema")
	if len(got) != 2 || got["fingerprint"] != fpB || got["subject"] != "CN=node-b" {
		t.Fatalf("answer %v", got)
	}
	if len(queries) != 1 || queries[0] != "address=192.0.2.11" {
		t.Fatalf("agent queries %v", queries)
	}
	if len(au) != 1 || au[0].Action != "ha.pairing.peer_certificate" || au[0].Result != audit.ResultSuccess ||
		au[0].Details["target"] != "192.0.2.11:8443" || au[0].Details["fingerprint"] != fpB {
		t.Fatalf("audit %+v", au)
	}

	// A refused target: 400, audited with the target as typed.
	if r := api.Get("/ha/pairing/peer-certificate?address=127.0.0.1"); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "loopback") {
		t.Fatalf("loopback: %d %s", r.Code, r.Body)
	}
	if len(au) != 2 || au[1].Result != audit.ResultFailure || au[1].Details["target"] != "127.0.0.1" {
		t.Fatalf("audit %+v", au[1:])
	}

	// A port cannot be passed through: there is no port parameter.
	if r := api.Get("/ha/pairing/peer-certificate?address=192.0.2.11&port=22"); r.Code != http.StatusOK || queries[len(queries)-1] != "address=192.0.2.11" {
		t.Fatalf("port parameter: %d %v", r.Code, queries)
	}
}

func TestHAPeerCertificateProbeRateLimit(t *testing.T) {
	probeLimiter.Lock()
	clear(probeLimiter.m)
	probeLimiter.Unlock()
	var queries []string
	var mu sync.Mutex
	a := probeAgent(t, &queries, &mu)
	var au []audit.Entry
	one := probeAPI(t, a, &au, "session-1")
	ok := 0
	for range 15 {
		if r := one.Get("/ha/pairing/peer-certificate?address=192.0.2.11"); r.Code == http.StatusOK {
			ok++
		} else if r.Code != http.StatusTooManyRequests {
			t.Fatalf("probe: %d %s", r.Code, r.Body)
		}
	}
	if ok < 10 || ok > 11 {
		t.Fatalf("%d of 15 probes at once went through, want the burst of 10", ok)
	}
	if len(queries) != ok {
		t.Fatalf("the agent got %d probes, %d were allowed", len(queries), ok)
	}
	// Every probe is audited, the limited ones too.
	limited := 0
	for _, e := range au {
		if e.Action != "ha.pairing.peer_certificate" || e.Details["target"] == nil {
			t.Fatalf("audit %+v", e)
		}
		if e.Result == audit.ResultFailure {
			limited++
		}
	}
	if len(au) != 15 || limited != 15-ok {
		t.Fatalf("%d audit entries, %d limited", len(au), limited)
	}
	// Another session has its own budget.
	two := probeAPI(t, a, &au, "session-2")
	if r := two.Get("/ha/pairing/peer-certificate?address=192.0.2.11"); r.Code != http.StatusOK {
		t.Fatalf("another session: %d", r.Code)
	}
	if probeKey(&auth.Principal{Via: "token", UserID: 7}) == probeKey(&auth.Principal{Via: "token", UserID: 8}) {
		t.Fatal("two API tokens share a budget")
	}
}
