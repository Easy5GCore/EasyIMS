package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/Easy5GCore/EasyCore-HA/standbyauth"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
)

// The standby node scope. A standby runs a read-only replica of the
// database, so it has no sessions and writes nothing. EasyManager, the
// owner, still has to manage the node itself: upgrade it, reboot it, set its
// name and time, renew its certificate, read its services and logs. It does
// that here, with the owner token only (package standbyauth: no other token,
// however privileged, and no session, opens it; the caller must come from
// the owner record's caller addresses).
//
// The scope is the operations in standbyScopeOps, the same handlers the
// active node serves, run on this node's agent; everything else under /api/
// stays 503 ha.standby. Nothing is written to the database: each
// state-changing call writes its audit entry to the standby audit queue
// (audit.QueuePath), which is sent to the active node over the pair link
// (POST /ha/peer/audit, see ha_peer_audit.go) and kept until it got there.
// Only the owner token can be refused or accepted here: a standby of an
// unowned node answers 409 standby.not_owned.

// standbyScopeOps are the operations a standby serves to the owner token
// (their operation ids). A later batch adds the upgrade hooks and the OS
// settings here; add an operation to this list and nothing else.
var standbyScopeOps = map[string]bool{
	// Status: version, host and health.
	"getSystem": true,
	// The rendered files and the overrides, read only.
	"listRenderedFiles":   true,
	"getRenderedFile":     true,
	"listConfigOverrides": true,
	// Services and logs: read, and restart (standbyUnitRefused narrows it).
	"listServices":  true,
	"serviceAction": true,
	"serviceLogs":   true,
	// The node's whole journal, read by EasyManager every second (the
	// query-only logs service of the standby: no database behind it).
	"queryLogs":        true,
	"listLogFunctions": true,
	// System time, host name and zone, reboot, and the OS update report.
	"getSystemVersions": true,
	"getHostTime":       true,
	"syncHostTime":      true,
	"setHostTime":       true,
	"putHostTime":       true,
	"listTimezones":     true,
	"putHostSettings":   true,
	"rebootHost":        true,
	"getOSUpdates":      true,
	// The OS settings: shutdown, update run and policy, storage, swap,
	// kernel parameters, SSH access, and the jobs behind them.
	"shutdownHost":      true,
	"applyOSUpdates":    true,
	"getOSUpdatePolicy": true,
	"putOSUpdatePolicy": true,
	"getOSStorage":      true,
	"growStorage":       true,
	"getSwap":           true,
	"putSwap":           true,
	"getSysctl":         true,
	"putSysctl":         true,
	"getAccess":         true,
	"putAccess":         true,
	"listOSJobs":        true,
	"getOSJob":          true,
	"confirmOSJob":      true,
	"revertOSJob":       true,
	"cancelOSJob":       true,
	// TLS: the certificate, a new one from the appliance CA, an uploaded one.
	"getTLS":     true,
	"issueTLS":   true,
	"uploadTLS":  true,
	"downloadCA": true,
	// The release-push upgrade: stage a release, install it, read its status,
	// roll back. The standby is upgraded first, with no switchover.
	"listReleases":    true,
	"uploadRelease":   true,
	"deleteRelease":   true,
	"startUpgrade":    true,
	"getUpgrade":      true,
	"rollbackUpgrade": true,
	// The MMTel Server component (built from EasyCore-MMTel at a tag): read it, list the tags, upgrade it, roll it
	// back, and follow its job (EasyManager upgrades the standby first).
	"getMMTelComponent": true, "listMMTelTags": true, "upgradeMMTel": true, "rollbackMMTel": true,
	"getJob": true, "getJobEvents": true,
	// Diagnostics: the tools, a capture and the support bundle (the owner token
	// troubleshoots a standby too).
	"getDiag": true, "runDiagPing": true, "runDiagTraceroute": true, "runDiagDig": true, "runDiagPort": true,
	"runDiagDump": true, "runDiagSockets": true, "runDiagJournal": true, "startDiagCapture": true,
	"listDiagJobs": true, "getDiagJob": true, "cancelDiagJob": true,
	"downloadDiagCapture": true, "deleteDiagCapture": true,
	"startSupportBundle": true, "downloadSupportBundle": true, "deleteSupportBundle": true,
	// A deliberate key change: stage, acknowledge (owner token), activate.
	"stageTLS":          true,
	"discardStagedTLS":  true,
	"activateTLS":       true,
	"createOwnerPinAck": true,
	// Both nodes' addresses and pins, read only, owner token only: how EasyManager finds the active node.
	"getOwnerNodes": true,
	// This host's node-exporter text, owner token only: EasyManager feeds it to the core's Prometheus.
	"getNodeMetrics": true,
	// This node's own active alerts (the OS update report), owner token only: EasyManager's alert engine reads them from every node.
	"getActiveAlerts": true,
}

// scopedAdapter drops the operations outside the scope when they register:
// the standby's router then has no route for them, and they answer 503.
type scopedAdapter struct {
	huma.Adapter
	// served collects the operation ids that got a route (the test that
	// every operation of the scope is served reads it).
	served map[string]bool
}

func (a scopedAdapter) Handle(op *huma.Operation, h func(huma.Context)) {
	if standbyScopeOps[op.OperationID] {
		if a.served != nil {
			a.served[op.OperationID] = true
		}
		a.Adapter.Handle(op, h)
	}
}

type scopedAPI struct {
	huma.API
	ad huma.Adapter
}

func (a scopedAPI) Adapter() huma.Adapter { return a.ad }

// holderKey carries the auth principal the verifier found for the request.
type holderKey struct{}

type principalHolder struct{ p *auth.Principal }

// standbyScopeHandler is the router of the scope: the gate, then the
// operations in standbyScopeOps (served by a copy of the server that knows
// it is a standby). A request outside the scope falls through (503).
func (s *Server) standbyScopeHandler() http.Handler {
	h, _ := s.standbyScope()
	return h
}

// standbyScope is standbyScopeHandler and the operation ids it registered.
func (s *Server) standbyScope() (http.Handler, map[string]bool) {
	served := map[string]bool{}
	ns := &Server{d: s.d, onAudit: s.onAudit, standby: true, auditKick: s.auditKick, osWaitFor: s.osWaitFor}
	gate := &standbyauth.Gate{
		Verifier: standbyauth.VerifierFunc(ns.standbyVerify),
		Owners:   standbyauth.OwnerSourceFunc(ns.standbyOwner),
		Audit:    ns.standbyGateAudit,
	}
	r := chi.NewRouter()
	r.NotFound(standbyRefused)
	r.MethodNotAllowed(standbyRefused)
	mw := func(next http.Handler) http.Handler {
		g := gate.Middleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			// The owner's principal: the real one the replica holds (its
			// permissions and token limits still apply to each operation).
			ctx := req.Context()
			if h, _ := ctx.Value(holderKey{}).(*principalHolder); h != nil && h.p != nil {
				ctx = context.WithValue(ctx, principalKey, h.p)
			}
			next.ServeHTTP(w, req.WithContext(ctx))
		}))
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := context.WithValue(req.Context(), holderKey{}, &principalHolder{})
			g.ServeHTTP(w, req.WithContext(ctx))
		})
	}
	r.Route("/api/v1", func(ar chi.Router) {
		// Only the routes of the scope are behind the gate: any other path
		// is 503 whoever asks (and with whatever token).
		gr := ar.With(ns.withClientIP, mw)
		cfg := humaConfig()
		cfg.OpenAPIPath, cfg.DocsPath, cfg.SchemasPath = "", "", ""
		api := humachi.New(gr, cfg)
		ns.api = scopedAPI{API: api, ad: scopedAdapter{Adapter: api.Adapter(), served: served}}
		ns.registerSystem()
		ns.registerRendered()
		ns.registerOSUpdates()
		ns.registerReboot()
		ns.registerOSNode()
		ns.registerDiag()
		ns.registerReleases()
		ns.registerMMTelComponent()
		ns.registerJobs()
		ns.registerServices()
		ns.registerLogs()
		ns.registerHost()
		ns.registerOwner()
		ns.registerNodeMetrics()
		ns.registerAlerts()
	})
	return r, served
}

func standbyRefused(w http.ResponseWriter, _ *http.Request) {
	writeProblem(w, problem(http.StatusServiceUnavailable, "ha.standby",
		"this node is the standby of a high-availability pair: use the active node"))
}

// standbyVerify checks an API token against the replica, without recording
// its use.
func (s *Server) standbyVerify(ctx context.Context, token, ip string) (*standbyauth.Principal, error) {
	if s.d.StandbyAuth == nil {
		return nil, standbyauth.ErrUnavailable
	}
	p, err := s.d.StandbyAuth.VerifyToken(ctx, strings.TrimSpace(token), ip, auth.PermSystemRead)
	switch {
	case err == nil:
	case errors.Is(err, auth.ErrRateLimited):
		return nil, standbyauth.ErrRateLimited
	case errors.Is(err, auth.ErrStandbyNotAllowed):
		return nil, standbyauth.ErrNotAllowed
	case errors.Is(err, auth.ErrUnauthenticated):
		return nil, err
	default:
		s.d.Log.Warn("standby token check", "err", err)
		return nil, standbyauth.ErrUnavailable
	}
	if h, _ := ctx.Value(holderKey{}).(*principalHolder); h != nil {
		h.p = p
	}
	return &standbyauth.Principal{AccountID: strconv.FormatUint(p.UserID, 10), Name: p.Username, Token: p.Via == "token"}, nil
}

// standbyOwner reads the owner record from the replica.
func (s *Server) standbyOwner(ctx context.Context) (*standbyauth.Owner, error) {
	so, ok := s.d.StandbyAuth.(StandbyOwner)
	if !ok {
		return nil, standbyauth.ErrUnavailable
	}
	rec, err := so.OwnerRecord(ctx)
	if err != nil {
		s.d.Log.Warn("standby owner check", "err", err)
		return nil, standbyauth.ErrUnavailable
	}
	if rec == nil {
		return nil, nil
	}
	return &standbyauth.Owner{AccountID: strconv.FormatUint(rec.AccountID, 10), Name: rec.Name, CallerAddresses: rec.CallerAddresses}, nil
}

// standbyGateAudit records a refused request; a granted one is recorded by
// the operation itself when it changes something.
func (s *Server) standbyGateAudit(ev standbyauth.Event) {
	if ev.Result != "denied" {
		return
	}
	s.standbyQueueAudit(context.Background(), audit.Entry{
		Actor:  audit.Actor{Type: "token", Name: ev.Account, IP: ev.IP},
		Action: "standby.auth_denied", TargetType: "standby", Result: audit.ResultDenied, Error: ev.Code,
		Details: map[string]any{"method": ev.Method, "path": ev.Path, "detail": ev.Detail},
	})
}

// standbyUnitRefused is why a standby may not run action on unit ("" when it
// may): only a restart, and never of a unit linked into the active target (a
// standby runs none of those; starting one would make two active nodes).
func (s *Server) standbyUnitRefused(unit, action string) string {
	if !s.standby {
		return ""
	}
	if action != "restart" {
		return "a standby node only restarts services; start, stop, reload, enable and disable are for the active node"
	}
	if hanode.ActiveTargetWants != "" {
		if _, err := os.Lstat(filepath.Join(hanode.ActiveTargetWants, unit)); err == nil {
			return unit + " runs only on the active node of the pair (it belongs to the active target): it is not restarted on a standby"
		}
	}
	return ""
}

// standbyQueueAudit writes e to the journal at once and to the standby audit
// queue, from which it goes to the active node (forwardStandbyAudit).
func (s *Server) standbyQueueAudit(_ context.Context, e audit.Entry) {
	if s.onAudit != nil {
		s.onAudit(e)
	}
	s.d.Log.Info("audit", "action", e.Action, "result", e.Result, "actor", e.Actor.Name, "ip", e.Actor.IP, "error", e.Error, "standby", true)
	dir := s.d.Config.StateDir
	if dir == "" {
		return
	}
	if err := audit.AppendSpool(audit.QueuePath(dir), time.Now(), e); err != nil {
		s.d.Log.Warn("standby audit queue", "action", e.Action, "err", err)
		return
	}
	if s.auditKick != nil {
		select {
		case s.auditKick <- struct{}{}:
		default:
		}
	}
}

// standbyScopeNote is for the OpenAPI extension x-standby.
func standbyScopeOp(id string) bool { return standbyScopeOps[id] }
