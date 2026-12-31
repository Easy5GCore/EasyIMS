// Package api exposes the EasyIMS REST API (OpenAPI 3.1 via huma), the
// WebSocket endpoint and the static UI.
package api

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/paulmataruso/easyims/internal/live"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/Easy5GCore/EasyCore-HA/diag"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-MMTel/admin"
	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/callrecords"
	"github.com/paulmataruso/easyims/internal/chargingrec"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/coreimport"
	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/devices"
	"github.com/paulmataruso/easyims/internal/easydns"
	"github.com/paulmataruso/easyims/internal/haendpoint"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/logs"
	"github.com/paulmataruso/easyims/internal/mmtelnode"
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/osnode"
	"github.com/paulmataruso/easyims/internal/owner"
	"github.com/paulmataruso/easyims/internal/packetcore"
	"github.com/paulmataruso/easyims/internal/relnode"
	"github.com/paulmataruso/easyims/internal/secretstore"
	"github.com/paulmataruso/easyims/internal/smssend"
	"github.com/paulmataruso/easyims/internal/subbackup"
	"github.com/paulmataruso/easyims/internal/subscribers"
	"github.com/paulmataruso/easyims/internal/testphone"
	"github.com/paulmataruso/easyims/internal/tlsutil"
	"github.com/paulmataruso/easyims/internal/tracing"
	"github.com/paulmataruso/easyims/internal/version"
	"github.com/paulmataruso/easyims/internal/watchdogcfg"
	"github.com/paulmataruso/easyims/internal/ws"
)

// SessionCookie is the session cookie name.
const SessionCookie = "easyims_session"

// Deps are the services the API uses.
type Deps struct {
	Config  appconfig.Config
	DB      *sql.DB
	Auth    *auth.Service
	Audit   *audit.Logger
	Agent   *agentapi.Client
	Jobs    *jobs.Runner
	Hub     *ws.Hub
	Live    *live.Manager
	Config2 *configengine.Engine
	Secrets *secretstore.Store
	IMS     *ims.Provisioner
	// StandbyIMS builds, on first use, the provisioner of a standby node over
	// the read-only replica (it only renders and reads; nothing writes).
	StandbyIMS func(context.Context) (*ims.Provisioner, error)
	// Subscribers manages HSS subscribers.
	Subscribers *subscribers.Service
	Network     *network.Service
	PacketCore  *packetcore.Service
	// CoreLink is the link to an EasyOpen5GS core (subscriber import).
	CoreLink *corelink.Service
	// EasyDNS hands EasyIMS's DNS over to the EasyDNS pair the core owns;
	// EasyDNSPub publishes the IMS zone records to the core.
	EasyDNS    *easydns.Manager
	EasyDNSPub *easydns.Publisher
	TLS        *tlsutil.Store
	Logs       *logs.Service // central logging and log shipping
	Trace      *tracing.Service
	MMTel      *admin.Service // subscribers' supplementary services (MMTel)
	// ChargingRecords stores and lists charged calls and SMS (ADR-0031).
	ChargingRecords *chargingrec.Service
	// CallRecords builds and lists call records (ADR-0036).
	CallRecords *callrecords.Service
	// Devices keeps the last device seen behind each subscriber identity.
	Devices *devices.Service
	// WatchdogSync keeps the self-recovery switches in the database and the agent equal (ADR-0043).
	WatchdogSync *watchdogcfg.Sync
	// TestPhone is the built-in test phone (ADR-0037).
	TestPhone *testphone.Service
	// Owner keeps the EasyManager that owns this node (nil: no ownership).
	Owner *owner.Service
	Log   *slog.Logger
	// NodeExporterURL is the node exporter GET /metrics/node relays (empty: DefaultNodeExporter; tests set it).
	NodeExporterURL string
	// SetupToken is non-empty while no administrator exists.
	SetupToken func() string
	// SetupDone is called after the first administrator is created.
	SetupDone func()
	// HA reaches this node's high-availability controller (the zero value
	// uses the default paths; a single node has none and answers paired=false).
	// Releases is the release-push upgrade (nil: /system/releases and /system/upgrade answer 503).
	Releases *relnode.Manager
	// MMTelNode is the MMTel Server component of this node (build, upgrade, rollback); nil: /system/mmtel answers 503.
	MMTelNode *mmtelnode.Manager
	// OSNode is the node's OS settings beyond the host and time pages: swap,
	// sysctl, SSH access, storage, the OS update run, shutdown (nil: those
	// answer 503).
	OSNode *osnode.Manager
	// Diag is the diagnostics toolbox (ping, traceroute, dig, capture, support bundle); nil: /diag answers 503.
	Diag *diag.Manager
	HA   hactl.Control
	// StandbyAuth checks an administrator's credentials on a standby node
	// (its Leave the pair dialog; nil: the standby cannot check any).
	StandbyAuth StandbyVerifier
}

// StandbyVerifier checks credentials against a standby's read-only replica
// (auth.StandbyCheck).
type StandbyVerifier interface {
	Verify(ctx context.Context, username, password, code, ip string, perm auth.Permission) (*auth.Principal, error)
	VerifyToken(ctx context.Context, token, ip string, perm auth.Permission) (*auth.Principal, error)
}

// StandbyNodes is a StandbyVerifier that also reads both nodes' rows
// (GET /owner/nodes) from the replica.
type StandbyNodes interface {
	OwnerNodes(ctx context.Context) (*owner.PairNodes, error)
}

// StandbyOwner is a StandbyVerifier that also reads the owner record from
// the replica: an owned node leaves only with the owner token, and the
// standby node scope takes only the owner's.
type StandbyOwner interface {
	OwnerRecord(ctx context.Context) (*owner.Record, error)
}

// Server holds the router and dependencies.
type Server struct {
	smsSend *smssend.Service
	d       Deps
	api     huma.API
	inner   http.Handler // the whole router, for the live status producers
	// overview caches the Overview page's figures.
	overview overviewCache
	// Opened subscriber backups and uploaded Open5GS dumps: they hold SIM
	// keys, so they stay in memory only, for a while.
	subOpen *held[*subOpened]
	dumps   *held[*heldDump]
	// coreGate lets one import from the linked core run at a time.
	coreGate coreimport.Gate
	// bk is the scheduled backups' runtime state (ADR-0034).
	bk backupRuntime
	// mms is MMS's phones database and reconciler (ADR-0030).
	mms mmsRuntime
	// alerts is the alert evaluator (ADR-0042).
	alerts alertRuntime
	// leaveTokens are the standby's CSRF tokens for Leave the pair.
	leaveTokens standbyTokens
	// power replaces the HA controller for reboot and shutdown (tests);
	// switchWait and switchPoll bound and pace the wait for the peer to be
	// active, osWaitFor how long an OS job request waits for its job.
	power      powerHA
	switchWait time.Duration
	switchPoll time.Duration
	osWaitFor  time.Duration
	// leaveRuns counts the Leave the pair runs in flight (WaitLeaves).
	leaveRuns sync.WaitGroup
	// peerSPKI is the HA peer API key as the last handshake showed it (GET /owner/nodes).
	peerSPKI atomic.Pointer[string]
	// haCore reads and serves the BGP sessions of the pair (GET /ha/core).
	haCore *coreReporter
	// ownerPeerFetch and ownerPeerDial read the peer for GET /owner/nodes (tests replace them).
	ownerPeerFetch func(ctx context.Context, base, node string, key []byte) (haendpoint.Record, error)
	ownerPeerDial  func(ctx context.Context, hostport string) ([]*x509.Certificate, error)
	// onAudit sees every audit entry before it is written (tests).
	onAudit func(audit.Entry)
	// standby: this server is the standby node scope's copy (see
	// standby_scope.go): it writes no database, and audits to the queue.
	standby bool
	// auditKick wakes the standby audit forwarder (nil: none).
	auditKick chan struct{}
	// peerRep reads the pair key and the peer's address for the standby
	// audit (peerURL, when set, is where the peer answers: tests).
	peerRep     *coreReporter
	peerRepOnce sync.Once
	peerURL     string
	// peerAudit are the ids of the standby audit entries imported lately.
	peerAudit peerAuditSeen
	// coreSwitch replaces the link's POST /link/cluster-switchover (tests).
	coreSwitch func(ctx context.Context, in corelink.ClusterSwitchRequest) (*corelink.ClusterSwitchResult, error)
}

func init() {
	// Responses always use [] rather than null for empty lists.
	huma.DefaultArrayNullable = false
}

type ctxKey int

const (
	principalKey ctxKey = iota
	clientIPKey
	requestInfoKey
)

func principalFrom(ctx context.Context) *auth.Principal {
	p, _ := ctx.Value(principalKey).(*auth.Principal)
	return p
}

func clientIP(ctx context.Context) string {
	s, _ := ctx.Value(clientIPKey).(string)
	return s
}

func actorOf(ctx context.Context) audit.Actor {
	p := principalFrom(ctx)
	a := audit.Actor{Type: "anonymous", IP: clientIP(ctx)}
	if p != nil {
		a.Type = "user"
		if p.Via == "token" {
			a.Type = "token"
		}
		a.ID = p.UserID
		a.Name = p.Username
		if p.ViaOwner {
			a.Name = p.OwnerUser + " via EasyManager"
		}
	}
	return a
}

// require returns the principal if it holds perm, or a 401/403 error.
func require(ctx context.Context, perm auth.Permission) (*auth.Principal, error) {
	p := principalFrom(ctx)
	if p == nil {
		return nil, huma.Error401Unauthorized("authentication required")
	}
	if perm != "" && !p.Can(perm) {
		return nil, huma.Error403Forbidden("missing permission " + string(perm))
	}
	return p, nil
}

// opAuth is what an operation's handler checks before it runs.
type opAuth struct {
	Public      bool     // no sign-in needed
	Permissions []string // always checked; empty = any signed-in user
	Conditional []string // checked only for some inputs (e.g. secret fields)
}

// annotateOperation adds the x-permission extension (from
// permissions_gen.go) so the API reference can show what each operation
// needs: space-separated permissions that are all required ("" = any
// signed-in user), x-permission-conditional for those needed only for some
// inputs, and x-public for operations that need no sign-in.
func annotateOperation(_ *huma.OpenAPI, op *huma.Operation) {
	a, ok := operationAuth[op.OperationID]
	if !ok {
		return
	}
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	if a.Public {
		op.Extensions["x-public"] = true
		return
	}
	if standbyScopeOp(op.OperationID) {
		op.Extensions["x-standby"] = true
	}
	op.Extensions["x-permission"] = strings.Join(a.Permissions, " ")
	if len(a.Conditional) > 0 {
		op.Extensions["x-permission-conditional"] = strings.Join(a.Conditional, " ")
	}
}

// OpenAPISpec returns the API's OpenAPI 3.1 document (no services needed).
func OpenAPISpec() ([]byte, error) {
	s := &Server{}
	_ = s.handler()
	return json.MarshalIndent(s.api.OpenAPI(), "", "  ")
}

// New builds the HTTP handler.
func New(d Deps) http.Handler { return NewServer(d).Handler() }

// NewServer builds the server; Handler serves it, RunBackupSchedule
// (ADR-0034) makes the scheduled backups and RunMMS (ADR-0030) keeps the
// MMS links in step.
func NewServer(d Deps) *Server {
	s := &Server{d: d}
	s.mms.kick = make(chan struct{}, 1)
	s.initAlerts()
	s.haCore = newCoreReporter(d)
	return s
}

// Handler builds the HTTP handler.
func (s *Server) Handler() http.Handler {
	h := s.handler()
	s.inner = h
	s.registerLive()
	go func() {
		for range time.Tick(time.Minute) {
			s.subOpen.sweep()
			s.dumps.sweep()
		}
	}()
	return h
}

func (s *Server) handler() http.Handler {
	s.subOpen = newHeld(func(o *subOpened) { subbackup.Wipe(o.records) }, 3)
	s.dumps = newHeld(func(d *heldDump) { d.dump.Clear() }, 3)
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(s.securityHeaders)
	r.Use(s.withClientIP)
	r.Use(s.requestLog)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok\n"))
	})

	r.Route("/api/v1", func(ar chi.Router) {
		ar.Use(s.authenticate)
		ar.Use(s.csrf)
		ar.Use(s.liveAfterWrite)
		ar.Use(compressConfig)
		ar.Get("/ws", s.serveWS)
		// huma's own docs page loads its renderer from a CDN, which an
		// offline appliance can't reach; the web UI has the API reference.
		ar.Get("/docs", func(w http.ResponseWriter, r *http.Request) {
			redirectTo(w, r, "/docs/api", http.StatusFound)
		})

		// The path haendpoint.FetchReport reads is the signed report as well
		// (GET /ha/core-report is the documented name).
		ar.Get(strings.TrimPrefix(haendpoint.Path, "/api/v1"), s.serveEndpoint)
		ar.Get(strings.TrimPrefix(haendpoint.ReportPath, "/api/v1"), func(w http.ResponseWriter, req *http.Request) {
			s.standbyCoreReport(w, req, func(w http.ResponseWriter, v any) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "no-store")
				_ = json.NewEncoder(w).Encode(v)
			})
		})

		cfg := humaConfig()
		s.api = humachi.New(ar, cfg)
		s.api.OpenAPI().OnAddOperation = append(s.api.OpenAPI().OnAddOperation, annotateOperation)

		// Owned writes (owner_handlers.go): while EasyManager owns the node
		// every configuration write but its own answers 409.
		s.api.UseMiddleware(s.ownedWrites)

		s.registerSetup()
		s.registerAuth()
		s.registerOwner()
		s.registerMFA()
		s.registerUsers()
		s.registerSystem()
		s.registerOSUpdates()
		s.registerReboot()
		s.registerReleases()
		s.registerMMTelComponent()
		s.registerOSNode()
		s.registerDiag()
		s.registerSecrets()
		s.registerServices()
		s.registerJobs()
		s.registerConfig()
		s.registerRendered()
		s.registerIMS()
		s.registerPSTN()
		s.registerSMS()
		s.registerSMSSend()
		s.registerMMTel()
		s.registerMMTelFleet()
		s.registerMMS()
		s.registerVoicemail()
		s.registerWiFi()
		s.registerCharging()
		s.registerChargingRecords()
		s.registerCallRecords()
		s.registerDevices()
		s.registerTestPhone()
		s.registerBindings()
		s.registerAddrPlan()
		s.registerAddrPlanHost()
		s.registerAddrPlanHostL2()
		s.registerSubscribers()
		s.registerOpen5GS()
		s.registerBackup()
		s.registerBackupSchedule()
		s.registerAlerts()
		s.registerNetwork()
		s.registerRouting()
		s.registerPacketCore()
		s.registerCoreLink()
		s.registerEasyDNS()
		s.registerHost()
		s.registerHA()
		s.registerHACore()
		s.registerHACoreDiagram()
		s.registerHACluster()
		s.registerHAPeerAudit()
		s.registerClusterSwitchover()
		s.registerLogs()
		s.registerTrace()
		s.registerObservability()
		s.registerNodeMetrics()
		s.registerOverview()
		s.registerUINav()
		s.registerHistory()
	})

	// Single sign-on of the owner's people (owner_handlers.go): outside the
	// API (it sets the session cookie and redirects).
	r.Get("/sso", s.ssoHandler)

	// Grafana (ADR-0019): the EasyIMS session, no CSRF token (Grafana's
	// frontend doesn't send one; the SameSite=Strict cookie and the proxy's
	// Origin check stand in for it).
	gp := s.grafanaProxy()
	r.With(s.authenticate).Handle("/grafana", gp)
	r.With(s.authenticate).Handle("/grafana/*", gp)

	r.NotFound(s.staticHandler().ServeHTTP)
	return r
}

// contentSecurityPolicy is the UI's policy; scriptExtra adds one source to
// script-src (the hash of the inline window.__EASY__ script of index.html).
func contentSecurityPolicy(scriptExtra string, embed bool) string {
	ancestors := "'none'"
	if embed {
		ancestors = "'self'"
	}
	if scriptExtra != "" {
		scriptExtra = " " + scriptExtra
	}
	return "default-src 'self'; script-src 'self'" + scriptExtra + "; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; worker-src 'self' blob:; frame-ancestors " + ancestors + "; base-uri 'self'; form-action 'self'"
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		embed := r.Header.Get("X-Easy-Embed") == "1" // EasyManager frames the pages through its own proxy (same origin)
		if embed {
			h.Set("X-Frame-Options", "SAMEORIGIN")
		} else {
			h.Set("X-Frame-Options", "DENY")
		}
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if r.URL.Path == "/grafana" || strings.HasPrefix(r.URL.Path, "/grafana/") {
			// Grafana runs inline scripts; only EasyIMS may frame it.
			h.Set("X-Frame-Options", "SAMEORIGIN")
			h.Set("Content-Security-Policy", "frame-ancestors 'self'")
		} else {
			// Monaco needs blob: workers and inline styles.
			h.Set("Content-Security-Policy", contentSecurityPolicy("", embed))
		}
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withClientIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		ctx := context.WithValue(r.Context(), clientIPKey, host)
		ctx = context.WithValue(ctx, requestInfoKey, requestInfo{host: r.Host, tls: r.TLS != nil, ua: r.UserAgent()})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// quietRequest is a request that is not logged: a successful read of the
// log itself. EasyManager reads GET /api/v1/logs every second, and a log
// line per read would fill the journal it is reading with its own reads.
func quietRequest(r *http.Request, status int) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/v1/logs" && status == http.StatusOK
}

func (s *Server) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		if quietRequest(r, ww.Status()) {
			return
		}
		if r.URL.Path == "/healthz" || !strings.HasPrefix(r.URL.Path, "/api/") || r.Header.Get(liveHeader) != "" {
			return
		}
		s.d.Log.Info("http", "method", r.Method, "path", r.URL.Path, "status", ww.Status(),
			"duration_ms", time.Since(start).Milliseconds(), "ip", clientIP(r.Context()))
	})
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var p *auth.Principal
		if r.URL.Path == haendpoint.PeerAuditPath {
			// The standby's audit batch carries a MAC under the pair key, not an API token.
			next.ServeHTTP(w, r)
			return
		}
		if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
			if pp, err := s.d.Auth.AuthenticateAPIToken(ctx, strings.TrimPrefix(h, "Bearer "), clientIP(ctx)); err == nil {
				p = pp
			} else if !errors.Is(err, auth.ErrUnauthenticated) {
				s.d.Log.Error("token auth failed", "err", err)
			}
		} else if c, err := r.Cookie(SessionCookie); err == nil {
			if pp, err := s.d.Auth.Authenticate(ctx, c.Value); err == nil {
				p = pp
			} else if !errors.Is(err, auth.ErrUnauthenticated) {
				s.d.Log.Error("session auth failed", "err", err)
			}
		}
		if p != nil && p.MFASetupRequired && !enrolAllowed(r) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"title":"Forbidden","status":403,"detail":"` + auth.ErrSetupNeeded.Error() + `"}`))
			return
		}
		if p != nil {
			ctx = context.WithValue(ctx, principalKey, p)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// enrolAllowed lists what a session may do while the sign-in policy
// requires it to set up two-factor sign-in first.
func enrolAllowed(r *http.Request) bool {
	p := strings.TrimPrefix(r.URL.Path, "/api/v1")
	if strings.HasPrefix(p, "/auth/login") || strings.HasPrefix(p, "/auth/passkey-signin") {
		return true
	}
	switch r.Method + " " + p {
	case "GET /auth/me", "POST /auth/logout", "GET /auth/security", "GET /auth/sign-in-options", "GET /setup/status",
		"POST /auth/totp/begin", "POST /auth/totp/confirm", "POST /auth/passkeys/options", "POST /auth/passkeys":
		return true
	}
	return false
}

// csrfExempt endpoints are reachable without a session.
var csrfExempt = map[string]bool{
	"/api/v1/auth/login":                  true,
	"/api/v1/auth/login/totp":             true,
	"/api/v1/auth/login/passkey/options":  true,
	"/api/v1/auth/login/passkey":          true,
	"/api/v1/auth/passkey-signin/options": true,
	"/api/v1/auth/passkey-signin":         true,
	"/api/v1/setup/admin":                 true,
}

func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if !csrfExempt[r.URL.Path] {
				if p := principalFrom(r.Context()); p != nil && !auth.CheckCSRF(p, r.Header.Get("X-CSRF-Token")) {
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"title":"Forbidden","status":403,"detail":"missing or invalid CSRF token"}`))
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) sessionCookie(token string, expires time.Time) http.Cookie {
	return http.Cookie{
		Name: SessionCookie, Value: token, Path: "/", Expires: expires,
		HttpOnly: true, Secure: s.d.Config.Auth.CookieSecure, SameSite: http.SameSiteStrictMode,
	}
}

func (s *Server) auditWrite(ctx context.Context, e audit.Entry) {
	if s.standby {
		if e.Actor.Type == "" {
			e.Actor = actorOf(ctx)
		}
		s.standbyQueueAudit(ctx, e)
		return
	}
	if s.onAudit != nil {
		s.onAudit(e)
	}
	if s.d.Audit == nil {
		return
	}
	if e.Actor.Type == "" {
		e.Actor = actorOf(ctx)
	}
	if err := s.d.Audit.Write(context.WithoutCancel(ctx), e); err != nil {
		s.d.Log.Error("audit write failed", "action", e.Action, "err", err)
	}
}

// internal maps unexpected errors to a 500 without leaking details.
func (s *Server) internal(err error) error {
	s.d.Log.Error("internal error", "err", err)
	return huma.Error500InternalServerError("internal error; see the easyims-api log")
}

// agentErr maps agent errors to HTTP errors.
func (s *Server) agentErr(err error) error {
	var re *agentapi.RemoteError
	if errors.As(err, &re) {
		switch re.Code {
		case "forbidden":
			return huma.Error403Forbidden(re.Msg)
		case "not_found":
			return huma.Error404NotFound(re.Msg)
		case "conflict":
			return huma.Error409Conflict(re.Msg)
		case "invalid":
			return huma.Error422UnprocessableEntity(re.Msg)
		}
		return huma.Error502BadGateway(re.Msg)
	}
	if strings.Contains(err.Error(), "agent unavailable") {
		return huma.Error503ServiceUnavailable("the EasyIMS agent is not running (easyims-agent.service)")
	}
	return s.internal(err)
}

// compressConfig gzips the configuration API's JSON responses: file views
// and the settings catalog are large and compress well.
func compressConfig(next http.Handler) http.Handler {
	gz := middleware.Compress(5, "application/json")(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/config/") {
			gz.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// liveAfterWrite refreshes the live status once a write (a deploy, a service
// action, a pairing step...) has been answered, so the page shows the result
// in about a second instead of at the next poll.
func (s *Server) liveAfterWrite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if s.d.Live != nil && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			s.d.Live.ChangedAll()
		}
	})
}

// humaConfig is the API's huma configuration: the main API's and the
// standby scope's alike, so both name the schemas the same way.
func humaConfig() huma.Config {
	cfg := huma.DefaultConfig("EasyIMS API", version.Version)
	cfg.Info.Description = "Management API for EasyIMS, the IMS stack for VoLTE and VoNR. The web UI uses only this API."
	cfg.Servers = []*huma.Server{{URL: "/api/v1"}}
	cfg.OpenAPIPath = "/openapi"
	cfg.DocsPath = "" // see the /docs redirect above
	cfg.SchemasPath = "/schemas"
	cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"session": {Type: "apiKey", In: "cookie", Name: SessionCookie},
		"bearer":  {Type: "http", Scheme: "bearer", Description: "API token (eims_...)"},
	}
	cfg.Security = []map[string][]string{{"session": {}}, {"bearer": {}}}
	// Types from the network package get a "Network" prefix so their
	// short names (Model, Preview, State...) don't clash with others.
	cfg.Components.Schemas = huma.NewMapRegistry("#/components/schemas/", func(t reflect.Type, hint string) string {
		name := huma.DefaultSchemaNamer(t, hint)
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
			t = t.Elem()
		}
		if strings.HasSuffix(t.PkgPath(), "/internal/network") {
			return "Network" + name
		}
		// The cluster model's short names (Pair, Node, Health...) clash
		// with the link's and the HA page's.
		if strings.HasSuffix(t.PkgPath(), "/internal/cluster") {
			return "Cluster" + name
		}
		if strings.HasSuffix(t.PkgPath(), "/internal/packetcore") {
			return "Core" + name
		}
		if strings.HasSuffix(t.PkgPath(), "/internal/logs") && !strings.HasPrefix(name, "Log") {
			return "Log" + name
		}
		// The high-availability pair: HAStatus, HAHealth, HAOSPF...
		if strings.HasSuffix(t.PkgPath(), "/EasyCore-HA/ha") && !strings.HasPrefix(name, "HA") {
			return "HA" + name
		}
		// The owner's Record, Status, Update... (EasyManager's ownership).
		if (strings.HasSuffix(t.PkgPath(), "/internal/owner") || strings.HasSuffix(t.PkgPath(), "/ownerclaim")) && !strings.HasPrefix(name, "Owner") {
			return "Owner" + name
		}
		if strings.HasSuffix(t.PkgPath(), "/internal/sshkeys") {
			return "Ssh" + name
		}
		if strings.HasSuffix(t.PkgPath(), "/internal/tracing") {
			return "Trace" + name
		}
		if strings.HasSuffix(t.PkgPath(), "/internal/subbackup") {
			return "SubscriberBackup" + name
		}
		if strings.HasSuffix(t.PkgPath(), "/internal/backupfmt") && !strings.HasPrefix(name, "Backup") {
			return "Backup" + name
		}
		return name
	})
	return cfg
}
