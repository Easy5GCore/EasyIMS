package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/owner"
	"github.com/paulmataruso/easyims/internal/tlsutil"
)

// Ownership by EasyManager (/owner): the node's owner code, the claim that
// makes an EasyManager its owner (public: the proof is the authentication),
// the owner's own operations (owner token only), single sign-on (/sso) and
// the owned writes: while an EasyManager owns the node, every configuration
// write answers 409 managed_by_easymanager unless the caller is the owner
// token or an owner single sign-on session (ownedWrites). The contract is
// docs/guides/easymanager-ownership.md.

// ManagedCode is the stable problem code of an owned write.
const ManagedCode = "managed_by_easymanager"

// opOwnership is an operation's place in the ownership policy: an owned
// Area, or an Exempt reason.
type opOwnership struct {
	Area   owner.Area
	Exempt string
}

// managedProblem is the 409 of an owned write or an owner-only operation.
func managedProblem(rec *owner.Record, detail string) *ProblemDetails {
	p := problem(http.StatusConflict, ManagedCode, detail)
	p.ManagerURL = rec.ManagerURL()
	return p
}

func ownedDetail(rec *owner.Record, what string) string {
	return fmt.Sprintf("%s is managed by EasyManager %q: make this change there (or release this node from Administration → Owner to manage it here again).", what, rec.Name)
}

// ownedWrites is the central owned-area check: a huma middleware that
// answers 409 managed_by_easymanager to a write operation in an owned area
// when an EasyManager owns the node and the caller is neither its token nor
// one of its single sign-on sessions. Nothing else is touched: reads,
// exempt operations and signed-out calls go on to their handlers.
func (s *Server) ownedWrites(hc huma.Context, next func(huma.Context)) {
	op := hc.Operation()
	if s.d.Owner == nil || op == nil || hc.Method() == http.MethodGet || hc.Method() == http.MethodHead {
		next(hc)
		return
	}
	pol, known := ownershipPolicy[op.OperationID]
	if known && pol.Area == "" {
		next(hc) // exempt
		return
	}
	ctx := hc.Context()
	p := principalFrom(ctx)
	if p == nil {
		next(hc) // the handler answers 401
		return
	}
	rec, err := s.d.Owner.Current(ctx)
	if err != nil {
		s.writeProblemCtx(hc, problem(http.StatusInternalServerError, "", "reading the owner record failed; see the easyims-api log"))
		return
	}
	if rec == nil || owner.IsOwner(rec, p) {
		next(hc)
		return
	}
	area := pol.Area
	if !known {
		area = owner.AreaServices // a new operation nobody classified is owned (TestOwnershipPolicy fails it)
	}
	s.writeProblemCtx(hc, managedProblem(rec, ownedDetail(rec, "Changing "+area.Label())))
}

// writeProblemCtx answers a huma request with a problem from a middleware.
func (s *Server) writeProblemCtx(hc huma.Context, p *ProblemDetails) {
	for k, vs := range p.GetHeaders() {
		for _, v := range vs {
			hc.AppendHeader(k, v)
		}
	}
	hc.SetHeader("Content-Type", "application/problem+json")
	hc.SetStatus(p.Status)
	enc := json.NewEncoder(hc.BodyWriter())
	enc.SetEscapeHTML(false)
	_ = enc.Encode(p)
}

// ownerAccountGuard refuses changing the owner's service account (or its
// tokens) while the node is owned.
func (s *Server) ownerAccountGuard(ctx context.Context, userID uint64) error {
	if s.d.Owner == nil {
		return nil
	}
	if p := principalFrom(ctx); p != nil && p.ViaOwner {
		if is, err := s.d.Auth.IsService(ctx, userID); err == nil && is {
			if rec, err := s.d.Owner.Current(ctx); err == nil && rec != nil && rec.AccountID == userID {
				return ssoSessionProblem()
			}
		}
	}
	rec, err := s.d.Owner.Current(ctx)
	if err != nil {
		return s.internal(err)
	}
	if rec == nil || rec.AccountID != userID {
		return nil
	}
	return managedProblem(rec, "the "+owner.AccountName+" service account belongs to the ownership: release the node from Administration → Owner instead of changing it")
}

// ssoSessionProblem: a session opened by EasyManager's single sign-on never
// acts on the owner's own account (403 owner.sso_session).
func ssoSessionProblem() *ProblemDetails {
	return problem(http.StatusForbidden, "owner.sso_session", "a session opened by EasyManager can't change the "+owner.AccountName+" account or its tokens: they are the ownership itself")
}

// ownerTokenGuard is ownerAccountGuard for a token named by its ID.
func (s *Server) ownerTokenGuard(ctx context.Context, tokenID uint64) error {
	if s.d.Owner == nil {
		return nil
	}
	isSvc, err := s.d.Auth.IsServiceToken(ctx, tokenID)
	if err != nil {
		return s.internal(err)
	}
	if !isSvc {
		return nil
	}
	rec, err := s.d.Owner.Current(ctx)
	if err != nil {
		return s.internal(err)
	}
	if rec == nil {
		return nil
	}
	if p := principalFrom(ctx); p != nil && p.ViaOwner {
		return ssoSessionProblem()
	}
	return managedProblem(rec, "the owner's tokens belong to the ownership: rotate the token through EasyManager, or release the node from Administration → Owner")
}

func (s *Server) ownerReady() error {
	if _, ok := s.d.StandbyAuth.(StandbyOwner); ok && s.standby {
		return nil // a standby reads the owner record from the replica
	}
	if s.d.Owner == nil {
		return problem(http.StatusServiceUnavailable, "owner.unavailable", "ownership is not available on this node")
	}
	return nil
}

func (s *Server) ownerErr(err error) error {
	var pe *ownerclaim.Error
	var se huma.StatusError
	switch {
	case errors.As(err, &se):
		return err
	case errors.As(err, &pe):
		return problem(pe.Status, pe.Code, err.Error())
	case errors.Is(err, owner.ErrOwned):
		return problem(http.StatusConflict, "owner.already_owned", err.Error())
	case errors.Is(err, owner.ErrNotOwned):
		return problem(http.StatusNotFound, "owner.not_owned", err.Error())
	case errors.Is(err, owner.ErrNoTLS):
		return problem(http.StatusConflict, "owner.no_tls", err.Error())
	case errors.Is(err, owner.ErrAddress):
		return problem(http.StatusUnprocessableEntity, "owner.address_needed", err.Error(), &huma.ErrorDetail{Location: "body.address", Message: err.Error()})
	case errors.Is(err, owner.ErrInvalid):
		return problem(http.StatusUnprocessableEntity, "owner.invalid", err.Error())
	case errors.Is(err, owner.ErrAccount):
		return problem(http.StatusConflict, "owner.account_exists", err.Error())
	}
	return s.internal(err)
}

// ownerOnly returns the owner record when the caller is the owner's token;
// 404 owner.not_owned or 409 managed_by_easymanager otherwise.
func (s *Server) ownerOnly(ctx context.Context, what string) (*owner.Record, error) {
	var rec *owner.Record
	var err error
	if so, ok := s.d.StandbyAuth.(StandbyOwner); ok && s.standby {
		rec, err = so.OwnerRecord(ctx)
	} else {
		rec, err = s.d.Owner.Current(ctx)
	}
	if err != nil {
		return nil, s.internal(err)
	}
	if rec == nil {
		return nil, problem(http.StatusNotFound, "owner.not_owned", owner.ErrNotOwned.Error())
	}
	if !owner.IsOwnerToken(rec, principalFrom(ctx)) {
		return nil, managedProblem(rec, "only EasyManager's owner token can "+what+" (to leave the ownership: Release in Administration → Owner)")
	}
	return rec, nil
}

// claimLimit applies the per-address limit of the claim endpoints.
func (s *Server) claimLimit(ctx context.Context) error {
	if ok, wait := s.d.Owner.Allow(clientIP(ctx)); !ok {
		return withRetryAfter(problem(http.StatusTooManyRequests, "owner.rate_limited", owner.ErrRateLimit.Error()), int(math.Ceil(wait.Seconds())))
	}
	return nil
}

// codeAddress is the management address and port a new code names: the
// one given, or the address and port this request reached the node on.
func (s *Server) codeAddress(ctx context.Context, given string) (netip.AddrPort, error) {
	var local netip.AddrPort
	if la, ok := ctx.Value(http.LocalAddrContextKey).(net.Addr); ok {
		local, _ = netip.ParseAddrPort(la.String())
	}
	port := local.Port()
	if port == 0 {
		if _, p, err := net.SplitHostPort(s.d.Config.HTTP.Listen); err == nil {
			n, _ := strconv.ParseUint(p, 10, 16)
			port = uint16(n)
		}
	}
	if given != "" {
		if ap, err := netip.ParseAddrPort(given); err == nil {
			return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), nil
		}
		a, err := netip.ParseAddr(given)
		if err != nil {
			return netip.AddrPort{}, fmt.Errorf("%w (%q is no IP address)", owner.ErrAddress, given)
		}
		return netip.AddrPortFrom(a.Unmap(), port), nil
	}
	a := local.Addr().Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsUnspecified() {
		return netip.AddrPort{}, owner.ErrAddress
	}
	return netip.AddrPortFrom(a, port), nil
}

// ownerTokenOnly marks the owner's own operations in the spec: only the
// owner token may call them (409 managed_by_easymanager otherwise).
var ownerTokenOnly = map[string]any{"x-owner-token": true}

func (s *Server) registerOwner() {
	tags := []string{"owner"}

	huma.Register(s.api, huma.Operation{OperationID: "getOwner", Method: http.MethodGet, Path: "/owner", Tags: tags,
		Summary: "Who owns this node (EasyManager) and its owner code",
		Description: "owned and owner: the EasyManager that owns this node (its name, URL, nodes, caller addresses, service account and token " +
			"prefix); areas: what only the owner changes; code: the owner code's state, without its secret. Any signed-in user or token."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body *owner.Status }, error) {
			if _, err := require(ctx, ""); err != nil {
				return nil, err
			}
			if err := s.ownerReady(); err != nil {
				return nil, err
			}
			st, err := s.d.Owner.Status(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body *owner.Status }{Body: st}, nil
		})

	type ownerCodeIn struct {
		Body *struct {
			Address string `json:"address,omitempty" required:"false" maxLength:"64" example:"192.0.2.10" doc:"The management address EasyManager reaches this node on (IP, or IP:port); absent: the address and port this request came in on"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "createOwnerCode", Method: http.MethodPost, Path: "/owner/code", Tags: tags,
		Summary: "Make an owner code for EasyManager (shown once)",
		Description: "201 with the code (paste it into EasyManager) and its description. It names this node's management address and " +
			"port and its HTTPS certificate fingerprint, and holds a one-time secret: one use, valid one hour, burnt after 5 wrong " +
			"attempts; a new code replaces the open one. 409 owner.already_owned when an EasyManager owns the node, owner.no_tls without an HTTPS " +
			"certificate; 422 owner.address_needed when the request came in on a loopback address (give address).",
		DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *ownerCodeIn) (*struct{ Body *owner.NewCode }, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			if err := s.ownerReady(); err != nil {
				return nil, err
			}
			given := ""
			if in.Body != nil {
				given = in.Body.Address
			}
			ap, err := s.codeAddress(ctx, given)
			if err != nil {
				return nil, s.ownerErr(err)
			}
			fp := ""
			if s.d.TLS != nil {
				if ci, err := s.d.TLS.Info(); err == nil {
					fp = ci.Fingerprint
				}
			}
			nc, err := s.d.Owner.MakeCode(ctx, ap, fp, actorOf(ctx))
			if err != nil {
				return nil, s.ownerErr(err)
			}
			return &struct{ Body *owner.NewCode }{Body: nc}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "revokeOwnerCode", Method: http.MethodDelete, Path: "/owner/code", Tags: tags,
		Summary: "Revoke the owner code", Description: "204: the code stops working at once. 404 owner.no_code when there is none.",
		DefaultStatus: http.StatusNoContent},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			if _, err := require(ctx, auth.PermUsersManage); err != nil {
				return nil, err
			}
			if err := s.ownerReady(); err != nil {
				return nil, err
			}
			if err := s.d.Owner.RevokeCode(ctx, actorOf(ctx)); err != nil {
				return nil, s.ownerErr(err)
			}
			return nil, nil
		})

	public := []map[string][]string{}
	huma.Register(s.api, huma.Operation{OperationID: "ownerClaimHello", Method: http.MethodPost, Path: "/owner/claim/hello", Tags: tags,
		Security: public,
		Summary:  "Claim step 1: EasyManager proves the owner code (public; the proof is the authentication)",
		Description: "EasyManager's hello, MACed with a key derived from the code; the answer proves the code back and carries a one-time " +
			"server nonce for the claim. 404 owner.no_code, 410 owner.code_expired or owner.code_burnt, 409 owner.code_used, " +
			"owner.already_owned or owner.replay, 403 owner.bad_proof (counts toward the 5 that burn the code), 422 owner.stale, " +
			"owner.version or owner.malformed, 429 owner.rate_limited (Retry-After). See docs/guides/easymanager-ownership.md."},
		func(ctx context.Context, in *struct{ Body ownerclaim.Hello }) (*struct{ Body *ownerclaim.HelloReply }, error) {
			if err := s.ownerReady(); err != nil {
				return nil, err
			}
			if err := s.claimLimit(ctx); err != nil {
				return nil, err
			}
			r, err := s.d.Owner.Hello(ctx, clientIP(ctx), in.Body)
			if err != nil {
				return nil, s.ownerErr(err)
			}
			return &struct{ Body *ownerclaim.HelloReply }{Body: r}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "ownerClaim", Method: http.MethodPost, Path: "/owner/claim", Tags: tags,
		Security: public,
		Summary:  "Claim step 2: EasyManager becomes the owner and receives the owner token, sealed (public; the proof is the authentication)",
		Description: "The claim names EasyManager (instance ID, name, nodes with their certificate pins, the addresses it calls from), bound to " +
			"the hello's nonces and MACed with a key derived from the code and both nonces. The answer carries the owner token sealed " +
			"(AES-256-GCM) under a key derived the same way. Errors as for the hello, plus 422 owner.invalid (a bad owner record, or " +
			"caller_addresses that don't cover the claim's own address) and 409 owner.account_exists."},
		func(ctx context.Context, in *struct{ Body ownerclaim.Claim }) (*struct{ Body *ownerclaim.ClaimReply }, error) {
			if err := s.ownerReady(); err != nil {
				return nil, err
			}
			if err := s.claimLimit(ctx); err != nil {
				return nil, err
			}
			r, err := s.d.Owner.Claim(ctx, clientIP(ctx), in.Body)
			if err != nil {
				return nil, s.ownerErr(err)
			}
			return &struct{ Body *ownerclaim.ClaimReply }{Body: r}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "updateOwner", Extensions: ownerTokenOnly, Method: http.MethodPut, Path: "/owner", Tags: tags,
		Summary: "EasyManager updates its record (owner token only)",
		Description: "Replaces EasyManager's name, version, url (its web URL), nodes and caller addresses (an EasyManager that became an HA pair, new certificates); the owner " +
			"token's allowed sources follow caller_addresses. 409 managed_by_easymanager for any other caller, 404 owner.not_owned, 422 owner.invalid."},
		func(ctx context.Context, in *struct{ Body owner.Update }) (*struct{ Body *owner.Record }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if err := s.ownerReady(); err != nil {
				return nil, err
			}
			if _, err := s.ownerOnly(ctx, "change the owner record"); err != nil {
				return nil, err
			}
			rec, err := s.d.Owner.UpdateRecord(ctx, in.Body, actorOf(ctx))
			if err != nil {
				return nil, s.ownerErr(err)
			}
			return &struct{ Body *owner.Record }{Body: rec}, nil
		})

	type ownerRotateIn struct {
		Body *struct {
			GraceMinutes int `json:"grace_minutes,omitempty" required:"false" minimum:"0" maximum:"60" doc:"How long the old token keeps working (0-60 minutes; 0 or absent: it stops at once)"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "rotateOwnerToken", Extensions: ownerTokenOnly, Method: http.MethodPost, Path: "/owner/rotate", Tags: tags,
		Summary: "EasyManager rotates its token (owner token only; the new one is shown once)",
		Description: "201 with the new token (same account, same allowed sources). The old token stops at once, or after grace_minutes. " +
			"409 managed_by_easymanager for any other caller.",
		DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *ownerRotateIn) (*struct{ Body *owner.Rotated }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if err := s.ownerReady(); err != nil {
				return nil, err
			}
			if _, err := s.ownerOnly(ctx, "rotate the owner token"); err != nil {
				return nil, err
			}
			grace := 0
			if in.Body != nil {
				grace = in.Body.GraceMinutes
			}
			r, err := s.d.Owner.RotateToken(ctx, grace, actorOf(ctx))
			if err != nil {
				return nil, s.ownerErr(err)
			}
			return &struct{ Body *owner.Rotated }{Body: r}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "ownerSSO", Extensions: ownerTokenOnly, Method: http.MethodPost, Path: "/owner/sso", Tags: tags,
		Summary: "EasyManager asks for a one-time sign-in link for a person (owner token only)",
		Description: "201 with a one-time path, /sso?ticket=..., valid 60 seconds and single use. Opening it on this node starts a normal web " +
			"session marked via-owner: it acts with the given role (admin at most), passes the owned-write check, and is audited as " +
			"\"<user> via EasyManager\". return_to is where the session lands: a path on this node. 409 managed_by_easymanager for any " +
			"other caller, 422 owner.invalid for a bad role or return_to.",
		DefaultStatus: http.StatusCreated},
		func(ctx context.Context, in *struct{ Body owner.SSORequest }) (*struct{ Body *owner.SSOTicket }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if err := s.ownerReady(); err != nil {
				return nil, err
			}
			if _, err := s.ownerOnly(ctx, "ask for a single sign-in"); err != nil {
				return nil, err
			}
			t, err := s.d.Owner.MakeSSO(ctx, in.Body, actorOf(ctx))
			if err != nil {
				return nil, s.ownerErr(err)
			}
			return &struct{ Body *owner.SSOTicket }{Body: t}, nil
		})

	type pinAckIn struct {
		Body struct {
			SPKI string `json:"spki" doc:"The staged key (next_spki of GET /owner/nodes or POST /system/tls/stage) that the owner has recorded as the next pin"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "createOwnerPinAck", Extensions: ownerTokenOnly, Method: http.MethodPost, Path: "/owner/pins/ack", Tags: tags,
		Summary: "The owner confirms it recorded the staged TLS key as the next pin (owner token only)",
		Description: "After POST /system/tls/stage the node shows next_spki. The owner (EasyManager) records it as the next pin of this node and acknowledges here; " +
			"POST /system/tls/activate switches only after the acknowledgement (or with force). 404 owner.not_owned, 409 tls.not_staged, 422 for another SPKI than the staged one."},
		func(ctx context.Context, in *pinAckIn) (*struct{ Body tlsutil.Staged }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if err := s.ownerReady(); err != nil {
				return nil, err
			}
			if _, err := s.ownerOnly(ctx, "acknowledge a staged TLS key"); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("the UI is served without TLS")
			}
			st, err := s.d.TLS.Ack(in.Body.SPKI, "owner")
			switch {
			case errors.Is(err, tlsutil.ErrNotStaged):
				return nil, problem(http.StatusConflict, "tls.not_staged", err.Error())
			case errors.Is(err, tlsutil.ErrStageMismatch):
				return nil, huma.Error422UnprocessableEntity(err.Error())
			case err != nil:
				return nil, s.internal(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "owner.pin_ack", TargetType: "certificate", TargetID: st.Fingerprint, Result: audit.ResultSuccess,
				Details: map[string]any{"next_spki": st.SPKI}})
			return &struct{ Body tlsutil.Staged }{Body: *st}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getOwnerNodes", Method: http.MethodGet, Path: "/owner/nodes", Tags: tags,
		Summary: "Both nodes of this pair, to pin them (owner token or owner single sign-on)",
		Description: "200 with {nodes:[{letter, name, url, fingerprint}]}: each node writes its own row (its letter, host name, API URL and the " +
			"SHA-256 of its API leaf certificate, upper-case colon-hex) into the replicated database at startup and when its certificate " +
			"changes, so either node answers for both. EasyManager reads it over its pinned connection to the claimed node, pins the other " +
			"node from it and asks that node for its own /owner/sso. 409 managed_by_easymanager for any other caller."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body *owner.PairNodes }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			if err := s.ownerReady(); err != nil {
				return nil, err
			}
			var n *owner.PairNodes
			if sn, ok := s.d.StandbyAuth.(StandbyNodes); ok && s.standby {
				// A standby answers the owner token only, from the replica.
				if _, err := s.ownerOnly(ctx, "list the pair's nodes"); err != nil {
					return nil, err
				}
				var err error
				if n, err = sn.OwnerNodes(ctx); err != nil {
					return nil, s.internal(err)
				}
			} else {
				rec, err := s.d.Owner.Current(ctx)
				if err != nil {
					return nil, s.internal(err)
				}
				if rec == nil {
					return nil, problem(http.StatusNotFound, "owner.not_owned", owner.ErrNotOwned.Error())
				}
				if !owner.IsOwner(rec, principalFrom(ctx)) {
					return nil, managedProblem(rec, "only EasyManager (its owner token or a single sign-on session) can list the pair's nodes")
				}
				if n, err = s.d.Owner.Nodes(ctx); err != nil {
					return nil, s.internal(err)
				}
			}
			s.overlayKeys(n)
			return &struct{ Body *owner.PairNodes }{Body: n}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "releaseOwner", Method: http.MethodPost, Path: "/owner/release", Tags: tags,
		Summary: "Release this node from its owner (local administrator; audited)",
		Description: "200 with the released owner record. The owner record, the owner's service account and its tokens and the code go; every setting " +
			"stays (site, network, HA pair, link, subscribers) and EasyIMS runs standalone. Needs users.manage. A session opened by EasyManager's " +
			"single sign-on may not release (it is the owner's own)."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body *owner.Record }, error) {
			p, err := require(ctx, auth.PermUsersManage)
			if err != nil {
				return nil, err
			}
			if err := s.ownerReady(); err != nil {
				return nil, err
			}
			if p.ViaOwner {
				rec, _ := s.d.Owner.Current(ctx)
				if rec != nil {
					return nil, managedProblem(rec, "release this node from a local sign-in: a session opened by EasyManager can't release it")
				}
			}
			rec, err := s.d.Owner.Release(ctx, "admin", actorOf(ctx))
			if err != nil {
				return nil, s.ownerErr(err)
			}
			return &struct{ Body *owner.Record }{Body: rec}, nil
		})
}

// ssoHandler opens the one-time sign-in link (GET /sso?ticket=...): it
// spends the ticket, sets the session cookie and redirects to the ticket's
// return_to. The ticket is 60 seconds, single use.
func (s *Server) ssoHandler(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, msg string) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(msg + "\n"))
	}
	if s.d.Owner == nil {
		fail(http.StatusNotFound, "not found")
		return
	}
	ctx := r.Context()
	if ok, wait := s.d.Owner.Allow(clientIP(ctx)); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		fail(http.StatusTooManyRequests, owner.ErrRateLimit.Error())
		return
	}
	res, to, err := s.d.Owner.OpenSSO(ctx, r.URL.Query().Get("ticket"), clientIP(ctx), r.UserAgent())
	switch {
	case errors.Is(err, auth.ErrUnauthenticated), errors.Is(err, owner.ErrNotOwned):
		fail(http.StatusUnauthorized, "This sign-in link has expired, was already used, or this node is no longer owned. Open it again from EasyManager.")
		return
	case err != nil:
		s.d.Log.Error("owner sso", "err", err)
		fail(http.StatusInternalServerError, "single sign-on failed; see the easyims-api log")
		return
	}
	c := s.sessionCookie(res.SessionToken, res.ExpiresAt)
	http.SetCookie(w, &c)
	w.Header().Set("Cache-Control", "no-store")
	redirectTo(w, r, to, http.StatusSeeOther)
}
