package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/hajoin"
	"github.com/paulmataruso/easyims/internal/hapair"
	"github.com/paulmataruso/easyims/internal/owner"
)

// Leave the pair on a standby node's page. The standby has no sessions (its
// MariaDB is a read-only replica), so the request carries the
// administrator's credentials, checked against the replica with the
// sign-in's rules (auth.StandbyCheck), and a CSRF token from GET
// /api/v1/ha/leave/token (single use, ten minutes) in X-CSRF-Token, like
// every state-changing call of the API. An API client (EasyManager, the
// owner) sends its API token as the bearer token instead: no credentials
// and no CSRF token (a token is not an ambient credential), the token
// checked against the replica without recording its use; an owned node
// leaves only with the owner's token. The leave itself is the agent's
// (easyims-agent ha leave). Both the leave and a failed credential
// check are audited (ha.leave, ha.leave.auth_failed) to the journal and to
// the audit spool, which the API imports into the audit log once the node
// can write its database (after the leave, as a single node).

// Paths of the standby's Leave the pair.
const (
	PathLeaveToken = "/api/v1/ha/leave/token"
	PathLeave      = "/api/v1/ha/leave"
	// LeaveForcePhrase is the typed confirmation of a forced leave.
	LeaveForcePhrase = "leave the pair"
)

// standbyLeaveInput is POST /api/v1/ha/leave.
type standbyLeaveInput struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Code     string `json:"code"`
	// Force: leave although the peer is silent or reports this node lost;
	// needs Confirm = LeaveForcePhrase.
	Force   bool   `json:"force"`
	Confirm string `json:"confirm"`
	DryRun  bool   `json:"dry_run"`
}

// standbyLeaveResult is its answer.
type standbyLeaveResult struct {
	Progress hajoin.Progress `json:"progress"`
	// NeedsForce: the leave was refused because the peer is silent or
	// reports this node lost; only a forced leave may run.
	NeedsForce bool `json:"needs_force"`
}

// standbyTokens are the CSRF tokens the standby issued.
type standbyTokens struct {
	mu     sync.Mutex
	tokens map[string]time.Time // token -> expiry
}

const (
	leaveTokenTTL = 10 * time.Minute
	leaveTokenMax = 256
)

func (t *standbyTokens) issue(now time.Time) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b[:])
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tokens == nil {
		t.tokens = map[string]time.Time{}
	}
	for k, exp := range t.tokens {
		if !exp.After(now) {
			delete(t.tokens, k)
		}
	}
	if len(t.tokens) >= leaveTokenMax {
		var oldest string
		for k, exp := range t.tokens {
			if oldest == "" || exp.Before(t.tokens[oldest]) {
				oldest = k
			}
		}
		delete(t.tokens, oldest)
	}
	t.tokens[tok] = now.Add(leaveTokenTTL)
	return tok, nil
}

// redeem uses a token up (single use).
func (t *standbyTokens) redeem(tok string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	exp, ok := t.tokens[tok]
	if ok {
		delete(t.tokens, tok)
	}
	return ok && tok != "" && exp.After(now)
}

// sameOrigin refuses a request whose Origin names another site (browsers
// send it on every cross-site POST); no Origin (curl) passes.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

func (s *Server) standbyLeave(r chi.Router, writeJSON func(http.ResponseWriter, any)) {
	r.Get(PathLeaveToken, func(w http.ResponseWriter, _ *http.Request) {
		tok, err := s.leaveTokens.issue(time.Now())
		if err != nil {
			writeProblem(w, problem(http.StatusInternalServerError, "ha.leave", err.Error()))
			return
		}
		writeJSON(w, map[string]string{"csrf_token": tok})
	})
	r.Post(PathLeave, func(w http.ResponseWriter, req *http.Request) {
		ip, _, err := net.SplitHostPort(req.RemoteAddr)
		if err != nil {
			ip = req.RemoteAddr
		}
		bearer, viaToken := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
		if ct, _, _ := mime.ParseMediaType(req.Header.Get("Content-Type")); ct != "application/json" || !sameOrigin(req) ||
			(!viaToken && !s.leaveTokens.redeem(req.Header.Get("X-CSRF-Token"), time.Now())) {
			writeProblem(w, problem(http.StatusForbidden, "ha.csrf", "missing or invalid CSRF token"))
			return
		}
		var in standbyLeaveInput
		dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, 16<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			writeProblem(w, problem(http.StatusBadRequest, "ha.invalid", "a leave request is required"))
			return
		}
		if role := s.d.HA.Role(); !role.Paired {
			writeProblem(w, problem(http.StatusConflict, "ha.leave", "this node is not part of a pair"))
			return
		} else if role.Role == "active" || role.Role == "promoting" {
			writeProblem(w, problem(http.StatusConflict, "ha.leave", "this node is "+role.Role+": it serves the IMS; switch over first"))
			return
		}
		if in.Force && strings.TrimSpace(strings.ToLower(in.Confirm)) != LeaveForcePhrase {
			writeProblem(w, problem(http.StatusUnprocessableEntity, "ha.leave", `type "`+LeaveForcePhrase+`" to confirm a forced leave`))
			return
		}
		if s.d.StandbyAuth == nil || s.d.Agent == nil {
			writeProblem(w, problem(http.StatusServiceUnavailable, "ha.leave", "this node cannot check credentials: run easyims-agent ha leave as root"))
			return
		}
		var p *auth.Principal
		if viaToken {
			p, err = s.d.StandbyAuth.VerifyToken(req.Context(), strings.TrimSpace(bearer), ip, auth.PermHAWrite)
		} else {
			p, err = s.d.StandbyAuth.Verify(req.Context(), in.Username, in.Password, in.Code, ip, auth.PermHAWrite)
		}
		if err != nil {
			actor := audit.Actor{Type: "anonymous", Name: strings.TrimSpace(in.Username), IP: ip}
			if viaToken {
				actor = audit.Actor{Type: "token", IP: ip}
			}
			s.standbyAudit(req.Context(), audit.Entry{Actor: actor,
				Action: "ha.leave.auth_failed", TargetType: "ha", Result: audit.ResultDenied, Error: err.Error(),
				Details: map[string]any{"force": in.Force, "dry_run": in.DryRun}})
			status, code := http.StatusUnauthorized, "auth.invalid"
			switch {
			case errors.Is(err, auth.ErrRateLimited):
				status, code = http.StatusTooManyRequests, "auth.rate_limited"
			case errors.Is(err, auth.ErrLocked), errors.Is(err, auth.ErrDisabled):
				status, code = http.StatusForbidden, "auth.locked"
			case errors.Is(err, auth.ErrStandbyNotAllowed), errors.Is(err, auth.ErrStandbyPasskeyOnly), errors.Is(err, auth.ErrStandbyNeeds2FA):
				status, code = http.StatusForbidden, "auth.forbidden"
			case errors.Is(err, auth.ErrInvalidCredentials):
			case viaToken && errors.Is(err, auth.ErrUnauthenticated):
				code = "auth.token_invalid"
			default:
				s.d.Log.Warn("standby credential check", "err", err)
				writeProblem(w, problem(http.StatusServiceUnavailable, "ha.leave", "the credentials could not be checked (this node's database did not answer): run easyims-agent ha leave as root"))
				return
			}
			writeProblem(w, problem(status, code, err.Error()))
			return
		}
		// An owned node: only the owner token leaves (as haAuthorize on the
		// active node).
		if so, ok := s.d.StandbyAuth.(StandbyOwner); ok {
			rec, err := so.OwnerRecord(req.Context())
			if err != nil {
				s.d.Log.Warn("standby owner check", "err", err)
				writeProblem(w, problem(http.StatusServiceUnavailable, "ha.leave", "the owner record could not be read (this node's database did not answer): run easyims-agent ha leave as root"))
				return
			}
			if rec != nil && !owner.IsOwnerToken(rec, p) {
				at := "user"
				if viaToken {
					at = "token"
				}
				s.standbyAudit(req.Context(), audit.Entry{Actor: audit.Actor{Type: at, ID: p.UserID, Name: p.Username, IP: ip},
					Action: "ha.leave", TargetType: "ha", Result: audit.ResultDenied, Error: "owner.managed",
					Details: map[string]any{"force": in.Force, "dry_run": in.DryRun, "owner": rec.Name}})
				writeProblem(w, managedProblem(rec, "change high availability there (in an emergency: easyims-agent ha leave as root on this node)"))
				return
			}
		}
		// A real run takes this node's identity away half-way, and the API
		// restarts in the other mode (WaitLeaves holds that until the run
		// is answered and audited). It is not cancelled with the browser's
		// request: the agent finishes it anyway, and its audit must follow.
		ctx := req.Context()
		if !in.DryRun {
			s.leaveRuns.Add(1)
			defer s.leaveRuns.Done()
			ctx = context.WithoutCancel(ctx)
		}
		pr, err := s.d.Agent.HALeave(ctx, agentapi.HALeaveRequest{DryRun: in.DryRun, Force: in.Force})
		if err != nil {
			var re *agentapi.RemoteError
			if errors.As(err, &re) {
				writeProblem(w, problem(re.Status, "ha.leave", re.Msg))
			} else {
				writeProblem(w, problem(http.StatusServiceUnavailable, "ha.agent", err.Error()))
			}
			return
		}
		res := standbyLeaveResult{Progress: *pr, NeedsForce: strings.Contains(pr.Error, hapair.ErrLeaveNeedsForce.Error())}
		if !in.DryRun {
			at := "user"
			if viaToken {
				at = "token"
			}
			e := audit.Entry{Actor: audit.Actor{Type: at, ID: p.UserID, Name: p.Username, IP: ip}, Action: "ha.leave", TargetType: "ha",
				Result: audit.ResultSuccess, Details: map[string]any{"force": in.Force, "state": pr.State, "via": "standby page"}}
			if pr.State != hajoin.StateDone {
				e.Result, e.Error = audit.ResultFailure, pr.Error
			}
			s.standbyAudit(req.Context(), e)
		}
		writeJSON(w, res)
	})
}

// standbyAudit writes e to the journal at once and to the audit spool,
// which the API imports into the audit log when it can write it.
func (s *Server) standbyAudit(_ context.Context, e audit.Entry) {
	if s.onAudit != nil {
		s.onAudit(e)
	}
	s.d.Log.Info("audit", "action", e.Action, "result", e.Result, "actor", e.Actor.Name, "ip", e.Actor.IP, "error", e.Error)
	dir := s.d.Config.StateDir
	if dir == "" {
		return
	}
	if err := audit.AppendSpool(audit.SpoolPath(dir), time.Now(), e); err != nil {
		s.d.Log.Warn("audit spool", "action", e.Action, "err", err)
	}
}

// WaitLeaves waits, at most until ctx ends, for the Leave the pair runs in
// flight. A leave moves this node's identity aside half-way through, which
// restarts the standby API in normal mode: the restart waits for the run's
// answer and its audit entry, or the operator would see a dropped
// connection and the audit log would miss the leave.
func (s *Server) WaitLeaves(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		s.leaveRuns.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}
