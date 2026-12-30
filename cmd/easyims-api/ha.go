package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/api"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/db"
	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/listenfollow"
	"github.com/paulmataruso/easyims/internal/logging"
	"github.com/paulmataruso/easyims/internal/logs"
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/owner"
	"github.com/paulmataruso/easyims/internal/secrets"
	"github.com/paulmataruso/easyims/internal/secretstore"
	"github.com/paulmataruso/easyims/internal/ws"
)

// exitModeChange is the exit status of an API that stops because its HA mode
// changed (standby to active or back): the unit restarts it on that status
// (RestartForceExitStatus) without counting a failure (SuccessExitStatus).
const exitModeChange = 75

var errModeChange = errors.New("high-availability role changed; restarting in the other mode")

// standbyLogs is the standby's logging service: it reads the node's journal
// through the agent for the owner token (queryLogs, listLogFunctions) and
// nothing else. The catalog comes from the static component list, and the
// query paths never touch the database, secrets or audit log (all nil).
func standbyLogs(agent *agentapi.Client, log *slog.Logger) *logs.Service {
	comps := configengine.DefaultComponents()
	return logs.NewService(nil, agent, nil, nil, func() []configengine.Component { return comps }, log)
}

// runStandby serves the standby node's API (see api.StandbyHandler): no
// migrations, no role seeding, no database connection and no background
// writer; only the UI's standby page, /healthz and the HA endpoints. It
// returns errModeChange when this node becomes active.
func runStandby(ctx context.Context, cfg appconfig.Config, log *slog.Logger, ctl hactl.Control) error {
	log.Info("high availability: this node is not active; serving the standby page only")
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	tlsStore, err := setupTLS(ctx, cfg, log)
	if err != nil {
		return err
	}
	agent := agentapi.NewClient(cfg.Agent.Socket)
	sa := &standbyAuth{cfg: cfg, log: log, agent: agent}
	apiSrv := api.NewServer(api.Deps{Config: cfg, Log: log, HA: ctl, Agent: agent, StandbyAuth: sa, StandbyIMS: sa.provisioner, TLS: tlsStore, Releases: newReleases(cfg, agent), MMTelNode: newMMTelNode(cfg, agent), OSNode: newOSNode(cfg, agent), Diag: newDiag(cfg, agent), Logs: standbyLogs(agent, log)})
	srv := &http.Server{
		Addr:              cfg.HTTP.Listen,
		Handler:           apiSrv.StandbyHandler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	// The owner-token scope's audit entries go to the active node.
	go apiSrv.RunStandbyAuditForwarder(ctx)
	var changed atomic.Bool
	watchListen(ctx, log, cfg, tlsStore, func() { changed.Store(true); stop() })
	go func() {
		if ctl.Watch(ctx, false) {
			log.Info("this node is now active or no longer in a pair: restarting in normal mode")
			changed.Store(true)
			stop()
		}
	}()
	errCh := make(chan error, 1)
	go func() {
		serve, err := serveFunc(srv, cfg, tlsStore, log)
		if err != nil {
			errCh <- err
			return
		}
		// The listener follows a change of the management address (listen.json).
		errCh <- listenfollow.Run(ctx, log, stateDirOf(cfg), cfg.HTTP.Listen, serve, 0)
	}()
	select {
	case <-ctx.Done():
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	if changed.Load() {
		// A Leave the pair run caused the change: answer it first.
		wCtx, wCancel := context.WithTimeout(context.Background(), 3*time.Minute)
		apiSrv.WaitLeaves(wCtx)
		wCancel()
	}
	shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shCtx)
	if changed.Load() {
		return errModeChange
	}
	return nil
}

// standbyAuth is the standby's credential check (Leave the pair): it opens
// the read-only replica and the key-encryption key on first use (the
// standby page needs neither) and again after a failure.
type standbyAuth struct {
	cfg   appconfig.Config
	mu    sync.Mutex
	check *auth.StandbyCheck
	owner *owner.Service
	db    *sql.DB
	box   *secrets.Box
	prov  *ims.Provisioner
	log   *slog.Logger
	agent *agentapi.Client
}

func (a *standbyAuth) get(ctx context.Context) (*auth.StandbyCheck, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.check != nil {
		return a.check, nil
	}
	kek, err := secrets.LoadKEK(a.cfg.Secrets.KEKCredential, a.cfg.Secrets.KEKFile)
	if err != nil {
		return nil, fmt.Errorf("load key-encryption key: %w", err)
	}
	box, err := secrets.New(kek)
	clear(kek)
	if err != nil {
		return nil, err
	}
	database, err := db.Open(ctx, a.cfg.Database)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	a.db, a.box = database, box
	a.check = auth.NewService(database, box, a.cfg.Auth).StandbyCheck()
	a.owner = owner.New(owner.Options{DB: database, Box: box})
	return a.check, nil
}

// OwnerRecord reads the owner record from the replica (nil: no owner).
func (a *standbyAuth) OwnerRecord(ctx context.Context) (*owner.Record, error) {
	if _, err := a.get(ctx); err != nil {
		return nil, err
	}
	a.mu.Lock()
	o := a.owner
	a.mu.Unlock()
	return o.Current(ctx)
}

// OwnerNodes reads both nodes' rows from the replica.
func (a *standbyAuth) OwnerNodes(ctx context.Context) (*owner.PairNodes, error) {
	if _, err := a.get(ctx); err != nil {
		return nil, err
	}
	a.mu.Lock()
	o := a.owner
	a.mu.Unlock()
	return o.Nodes(ctx)
}

func (a *standbyAuth) Verify(ctx context.Context, username, password, code, ip string, perm auth.Permission) (*auth.Principal, error) {
	c, err := a.get(ctx)
	if err != nil {
		return nil, err
	}
	return c.Verify(ctx, username, password, code, ip, perm)
}

func (a *standbyAuth) VerifyToken(ctx context.Context, token, ip string, perm auth.Permission) (*auth.Principal, error) {
	c, err := a.get(ctx)
	if err != nil {
		return nil, err
	}
	return c.VerifyToken(ctx, token, ip, perm)
}

// runRenderStandby renders the standby HA node's files from the replicated
// data once (easyims-ha-render.service, after a join and on a timer): the
// IMS components' files as the active node's live files are recorded, the
// host's own files rendered here, the IMS services linked into the HA
// target, the host network and firewall. Read-only: no migration, no
// seeding, no job, no history, no audit (the standby's database is a
// replica).
func runRenderStandby(cfgPath string) error {
	cfg, err := appconfig.Load(cfgPath)
	if err != nil {
		return err
	}
	log := logging.New(logging.Options{Level: logging.ParseLevel(cfg.Log.Level), JSON: cfg.Log.JSON})
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	ctl := hactl.Control{}
	// Active, or on the way to or from it: the controller owns the host
	// then (it also stops this service when it promotes the node).
	active := func() bool {
		if _, err := os.Stat(hanode.ActiveMarker); err == nil {
			return true
		}
		m, err := ctl.Mode()
		if err != nil || m.Active {
			return true
		}
		st, fresh, _ := ctl.ReadStatus()
		return fresh && (st.Role == ha.RolePromoting || st.Role == ha.RoleDemoting)
	}
	if !ctl.Paired() {
		fmt.Println("single node: nothing to render")
		return nil
	}
	if active() {
		fmt.Println("this node is active: its files come from deployments")
		return nil
	}

	kek, err := secrets.LoadKEK(cfg.Secrets.KEKCredential, cfg.Secrets.KEKFile)
	if err != nil {
		return fmt.Errorf("load key-encryption key: %w", err)
	}
	box, err := secrets.New(kek)
	clear(kek)
	if err != nil {
		return err
	}
	database, err := db.Open(ctx, cfg.Database)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer database.Close()
	agent := agentapi.NewClient(cfg.Agent.Socket)
	store := secretstore.New(database, box)
	// No job runner, audit log or hub: nothing is recorded on a replica.
	var al *audit.Logger
	var runner *jobs.Runner
	hub := ws.NewHub(log)
	engine := configengine.New(database, agent, store, runner, al, hub, log, configengine.DefaultComponents())
	prov := ims.NewProvisioner(database, agent, store, runner, al, engine, log)
	netSvc := network.NewService(database, agent, nil, func(ctx context.Context) network.Services {
		out := network.Services{}
		if host, port, err := net.SplitHostPort(cfg.HTTP.Listen); err == nil {
			out.Bindings = append(out.Bindings, network.Binding{Address: host, UsedBy: "The EasyIMS web UI", Proto: "tcp", Ports: port, From: network.FromMgmt})
		}
		st, err := prov.Load(ctx)
		if err != nil || !st.Deployed {
			return out
		}
		site := st.Live()
		out.Bindings = append(out.Bindings, ims.FirewallBindings(site)...)
		out.CorePeers, out.CarrierPeers = ims.FirewallPeers(ctx, site)
		return out
	})
	netSvc.SetSecrets(store)
	netSvc.SetFRRExporterPort(func(ctx context.Context) int {
		st, err := prov.Load(ctx)
		if err != nil || !st.Deployed {
			return 0
		}
		return st.Live().Metrics.Ports.FRR
	})
	prov.SetNetwork(netSvc)

	rep, err := prov.RenderStandby(ctx, active)
	for _, l := range rep.Lines {
		fmt.Println(l)
	}
	if errors.Is(err, ims.ErrNotStandby) {
		fmt.Println("this node is not the standby (it became active): nothing rendered")
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Println("standby files rendered from the replicated data")
	return nil
}

// provisioner is the standby's IMS provisioner over the read-only replica,
// built on first use: it renders the plan in force against the live files
// (GET /config/rendered, /config/overrides) and writes nothing.
func (a *standbyAuth) provisioner(ctx context.Context) (*ims.Provisioner, error) {
	if _, err := a.get(ctx); err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.prov != nil {
		return a.prov, nil
	}
	auditLog := audit.New(a.db)
	traced := jobs.Trace(a.agent)
	store := secretstore.New(a.db, a.box)
	hub := ws.NewHub(a.log)
	runner := jobs.NewRunner(a.db, hub, a.log)
	engine := configengine.New(a.db, traced, store, runner, auditLog, hub, a.log, configengine.DefaultComponents())
	a.prov = ims.NewProvisioner(a.db, traced, store, runner, auditLog, engine, a.log)
	return a.prov, nil
}
