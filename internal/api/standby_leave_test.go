package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/hajoin"
	"github.com/paulmataruso/easyims/internal/hapair"
	"github.com/paulmataruso/easyims/internal/owner"
)

// fakeVerifier knows admin / pw.
type fakeVerifier struct{ calls int }

func (f *fakeVerifier) Verify(_ context.Context, user, pw, _, _ string, perm auth.Permission) (*auth.Principal, error) {
	f.calls++
	if user != "admin" || pw != "pw" || perm != auth.PermHAWrite {
		return nil, auth.ErrInvalidCredentials
	}
	return &auth.Principal{UserID: 1, Username: "admin"}, nil
}

// VerifyToken knows eims_good (a service account with ha.write) and eims_ro
// (one without).
func (f *fakeVerifier) VerifyToken(_ context.Context, tok, _ string, perm auth.Permission) (*auth.Principal, error) {
	f.calls++
	switch {
	case tok == "eims_good" && perm == auth.PermHAWrite:
		return &auth.Principal{UserID: 7, Username: "easymanager", Via: "token"}, nil
	case tok == "eims_ro":
		return nil, auth.ErrStandbyNotAllowed
	}
	return nil, auth.ErrUnauthenticated
}

// leaveAgent answers POST /v1/ha/leave with progress (and records the requests).
func leaveAgent(t *testing.T, progress hajoin.Progress, got *[]agentapi.HALeaveRequest) *agentapi.Client {
	t.Helper()
	var mu sync.Mutex
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/ha/leave", func(w http.ResponseWriter, r *http.Request) {
		var req agentapi.HALeaveRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		*got = append(*got, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(progress)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return agentapi.NewClient(sock)
}

type leaveRig struct {
	h      http.Handler
	v      *fakeVerifier
	agent  []agentapi.HALeaveRequest
	audits []audit.Entry
	state  string
}

func newLeaveRig(t *testing.T, role ha.Role, progress hajoin.Progress) *leaveRig {
	t.Helper()
	var calls []string
	r := &leaveRig{v: &fakeVerifier{}, state: t.TempDir()}
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), HA: haFixture(t, role, &calls), StandbyAuth: r.v,
		Agent: leaveAgent(t, progress, &r.agent), Config: appconfig.Config{StateDir: r.state}}}
	s.onAudit = func(e audit.Entry) { r.audits = append(r.audits, e) }
	r.h = s.StandbyHandler()
	return r
}

func (r *leaveRig) token(t *testing.T) string {
	t.Helper()
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, httptest.NewRequest("GET", PathLeaveToken, nil))
	var out map[string]string
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out["csrf_token"]) != 64 {
		t.Fatalf("token: %d %s", w.Code, w.Body)
	}
	return out["csrf_token"]
}

func (r *leaveRig) post(body, token string, mod func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", PathLeave, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-CSRF-Token", token)
	}
	if mod != nil {
		mod(req)
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	return w
}

const goodLeave = `{"username":"admin","password":"pw"}`

func TestStandbyLeaveCSRF(t *testing.T) {
	r := newLeaveRig(t, ha.RoleStandby, hajoin.Progress{State: hajoin.StateDone})
	tok := r.token(t)
	for name, tc := range map[string]struct {
		token string
		mod   func(*http.Request)
	}{
		"no token":           {"", nil},
		"unknown token":      {strings.Repeat("ab", 32), nil},
		"form post":          {tok, func(q *http.Request) { q.Header.Set("Content-Type", "application/x-www-form-urlencoded") }},
		"cross-site request": {tok, func(q *http.Request) { q.Header.Set("Origin", "https://evil.example") }},
	} {
		if w := r.post(goodLeave, tc.token, tc.mod); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "ha.csrf") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if r.v.calls != 0 || len(r.agent) != 0 {
		t.Fatal("a request without a valid CSRF token reached the credential check")
	}
	// Each token works once.
	tok = r.token(t)
	if w := r.post(goodLeave, tok, nil); w.Code != 200 {
		t.Fatalf("leave: %d %s", w.Code, w.Body)
	}
	if w := r.post(goodLeave, tok, nil); w.Code != http.StatusForbidden {
		t.Errorf("a token used again: %d", w.Code)
	}
	// POST only.
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, httptest.NewRequest("GET", PathLeave, nil))
	if w.Code == 200 || len(r.agent) != 1 {
		t.Errorf("GET %s: %d", PathLeave, w.Code)
	}
}

func TestStandbyLeave(t *testing.T) {
	r := newLeaveRig(t, ha.RoleStandby, hajoin.Progress{State: hajoin.StateDone})
	// Wrong credentials: one generic answer, audited, the agent not asked.
	w := r.post(`{"username":"admin","password":"nope"}`, r.token(t), nil)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), auth.ErrInvalidCredentials.Error()) || len(r.agent) != 0 {
		t.Fatalf("bad password: %d %s", w.Code, w.Body)
	}
	// A forced leave needs the typed confirmation.
	if w := r.post(`{"username":"admin","password":"pw","force":true,"confirm":"yes"}`, r.token(t), nil); w.Code != http.StatusUnprocessableEntity || len(r.agent) != 0 {
		t.Fatalf("force, no phrase: %d %s", w.Code, w.Body)
	}
	if w := r.post(`{"username":"admin","password":"pw","force":true,"confirm":"Leave the pair"}`, r.token(t), nil); w.Code != 200 {
		t.Fatalf("forced leave: %d %s", w.Code, w.Body)
	}
	if len(r.agent) != 1 || !r.agent[0].Force || r.agent[0].DryRun {
		t.Fatalf("agent %+v", r.agent)
	}
	var actions []string
	for _, e := range r.audits {
		actions = append(actions, e.Action+"/"+e.Result)
	}
	if strings.Join(actions, ",") != "ha.leave.auth_failed/denied,ha.leave/success" {
		t.Errorf("audits %q", actions)
	}
	// Both are spooled for the audit log (the replica cannot take them).
	b, err := os.ReadFile(audit.SpoolPath(r.state))
	if err != nil || strings.Count(string(b), "\n") != 2 || strings.Contains(string(b), `"pw"`) {
		t.Errorf("spool: %v\n%s", err, b)
	}
}

func TestStandbyLeaveNeedsForce(t *testing.T) {
	r := newLeaveRig(t, ha.RoleStandby, hajoin.Progress{State: hajoin.StateFailed, Error: "step 1 (Check this node and the peer): " + hapair.ErrLeaveNeedsForce.Error() + ": node a answers on neither path"})
	w := r.post(`{"username":"admin","password":"pw","dry_run":true}`, r.token(t), nil)
	var res standbyLeaveResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || !res.NeedsForce {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(r.audits) != 0 {
		t.Errorf("a dry run was audited: %+v", r.audits)
	}
}

// The active node never leaves (it serves the core): refused before the
// credential check.
func TestStandbyLeaveRefusesTheActiveNode(t *testing.T) {
	r := newLeaveRig(t, ha.RoleActive, hajoin.Progress{State: hajoin.StateDone})
	if w := r.post(goodLeave, r.token(t), nil); w.Code != http.StatusConflict || r.v.calls != 0 || len(r.agent) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// A leave moves the identity aside half-way, which restarts the standby
// API in normal mode: the restart waits for the run (WaitLeaves), and a
// browser that drops meanwhile does not cancel it nor lose its audit.
// Seen live: the API restarted mid-leave, the dialog showed a dropped
// connection and the audit log had no ha.leave.
func TestStandbyLeaveOutlivesTheRestart(t *testing.T) {
	gate, asked := make(chan struct{}), make(chan struct{})
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/ha/leave", func(w http.ResponseWriter, r *http.Request) {
		close(asked)
		<-gate
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(hajoin.Progress{State: hajoin.StateDone})
	})
	asrv := &http.Server{Handler: mux}
	go func() { _ = asrv.Serve(ln) }()
	t.Cleanup(func() { _ = asrv.Close() })

	var calls []string
	var mu sync.Mutex
	var audits []audit.Entry
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), HA: haFixture(t, ha.RoleStandby, &calls), StandbyAuth: &fakeVerifier{},
		Agent: agentapi.NewClient(sock), Config: appconfig.Config{StateDir: t.TempDir()}}}
	s.onAudit = func(e audit.Entry) { mu.Lock(); audits = append(audits, e); mu.Unlock() }
	r := &leaveRig{h: s.StandbyHandler()}
	tok := r.token(t)

	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan int)
	go func() {
		w := r.post(goodLeave, tok, func(q *http.Request) { *q = *q.WithContext(ctx) })
		finished <- w.Code
	}()
	<-asked
	cancel() // the browser drops

	waited := make(chan struct{})
	go func() { s.WaitLeaves(context.Background()); close(waited) }()
	select {
	case <-waited:
		t.Fatal("WaitLeaves returned while the leave was still running")
	case <-time.After(100 * time.Millisecond):
	}
	close(gate)
	<-waited
	<-finished
	mu.Lock()
	defer mu.Unlock()
	if len(audits) != 1 || audits[0].Action != "ha.leave" || audits[0].Result != audit.ResultSuccess {
		t.Fatalf("audits %+v", audits)
	}

	// Nothing in flight: WaitLeaves returns at once.
	short, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	s.WaitLeaves(short)
	if short.Err() != nil {
		t.Fatal("WaitLeaves waited with no leave in flight")
	}
}

// An API client (EasyManager, the owner) leaves with its token: no
// credentials, no CSRF token; a wrong token is refused; an owned node takes
// only the owner's token.
func TestStandbyLeaveByToken(t *testing.T) {
	r := newLeaveRig(t, ha.RoleStandby, hajoin.Progress{State: hajoin.StateDone})
	bearer := func(tok string) func(*http.Request) {
		return func(q *http.Request) { q.Header.Set("Authorization", "Bearer "+tok) }
	}
	if w := r.post(`{}`, "", bearer("eims_nope")); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "auth.token_invalid") || len(r.agent) != 0 {
		t.Fatalf("bad token: %d %s", w.Code, w.Body)
	}
	if w := r.post(`{}`, "", bearer("eims_ro")); w.Code != http.StatusForbidden || len(r.agent) != 0 {
		t.Fatalf("read-only token: %d %s", w.Code, w.Body)
	}
	if w := r.post(`{}`, "", bearer("eims_good")); w.Code != 200 || len(r.agent) != 1 {
		t.Fatalf("leave by token: %d %s", w.Code, w.Body)
	}
	last := r.audits[len(r.audits)-1]
	if last.Action != "ha.leave" || last.Actor.Type != "token" || last.Actor.Name != "easymanager" {
		t.Errorf("audit %+v", last)
	}
	// An owned node: the owner's token only.
	v := &scopeVerifier{rec: &owner.Record{Name: "mgr", AccountID: 7}}
	var agent []agentapi.HALeaveRequest
	var calls []string
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), HA: haFixture(t, ha.RoleStandby, &calls), StandbyAuth: v,
		Agent: leaveAgent(t, hajoin.Progress{State: hajoin.StateDone}, &agent), Config: appconfig.Config{StateDir: t.TempDir()}}}
	h := &leaveRig{h: s.StandbyHandler()}
	if w := h.post(`{}`, "", bearer("eims_other")); w.Code != http.StatusConflict || len(agent) != 0 {
		t.Fatalf("another account's token on an owned node: %d %s", w.Code, w.Body)
	}
	if w := h.post(`{}`, "", bearer("eims_owner")); w.Code != 200 || len(agent) != 1 {
		t.Fatalf("owner token: %d %s", w.Code, w.Body)
	}
}
