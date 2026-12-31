// Command easyims-api serves the EasyIMS web UI and REST API. It runs as
// the unprivileged easyims user; privileged operations go through
// easyims-agent.
package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"github.com/paulmataruso/easyims/internal/live"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/diag"
	"github.com/Easy5GCore/EasyCore-HA/hactl"

	mmtel "github.com/Easy5GCore/EasyCore-MMTel/admin"
	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/api"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/callrecords"
	"github.com/paulmataruso/easyims/internal/chargingrec"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/devices"
	"github.com/paulmataruso/easyims/internal/easydns"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/listenfollow"
	"github.com/paulmataruso/easyims/internal/logging"
	"github.com/paulmataruso/easyims/internal/logs"
	"github.com/paulmataruso/easyims/internal/mmtelnode"
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/osnode"
	"github.com/paulmataruso/easyims/internal/owner"
	"github.com/paulmataruso/easyims/internal/packetcore"
	"github.com/paulmataruso/easyims/internal/relenv"
	"github.com/paulmataruso/easyims/internal/relnode"
	"github.com/paulmataruso/easyims/internal/secrets"
	"github.com/paulmataruso/easyims/internal/secretstore"
	"github.com/paulmataruso/easyims/internal/subscribers"
	"github.com/paulmataruso/easyims/internal/testphone"
	"github.com/paulmataruso/easyims/internal/tlsutil"
	"github.com/paulmataruso/easyims/internal/tracing"
	"github.com/paulmataruso/easyims/internal/version"
	"github.com/paulmataruso/easyims/internal/watchdogcfg"
	"github.com/paulmataruso/easyims/internal/ws"
)

func main() {
	cfgPath := flag.String("config", "", "configuration file (default /etc/easyims/easyims.yaml or $EASYIMS_CONFIG)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	dumpSpec := flag.Bool("openapi", false, "print the OpenAPI document and exit")
	renderStandby := flag.Bool("ha-render-standby", false, "render this standby HA node's files from the replicated data once and exit (easyims-ha-render.service)")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.Version, version.Commit)
		return
	}
	if *dumpSpec {
		b, err := api.OpenAPISpec()
		if err != nil {
			fmt.Fprintln(os.Stderr, "easyims-api:", err)
			os.Exit(1)
		}
		os.Stdout.Write(append(b, '\n'))
		return
	}
	if *renderStandby {
		if err := runRenderStandby(*cfgPath); err != nil {
			fmt.Fprintln(os.Stderr, "easyims-api:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(*cfgPath); err != nil {
		fmt.Fprintln(os.Stderr, "easyims-api:", err)
		if errors.Is(err, errModeChange) {
			os.Exit(exitModeChange)
		}
		os.Exit(1)
	}
}

func run(cfgPath string) error {
	cfg, err := appconfig.Load(cfgPath)
	if err != nil {
		return err
	}
	log := logging.New(logging.Options{Level: logging.ParseLevel(cfg.Log.Level), JSON: cfg.Log.JSON})
	slog.SetDefault(log)
	log.Info("starting", "version", version.Version, "commit", version.Commit, "listen", cfg.HTTP.Listen)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// High availability: a paired node whose controller does not publish the
	// role "active" runs as the standby, with no database access at all (its
	// MariaDB is a read-only replica): nothing below runs there (no
	// migration, no seeding, no job recovery, no background writer, no
	// HEP collector, no core link). A single node (no node.yaml) is
	// unchanged.
	ctl := hactl.Control{}
	mode, err := ctl.Mode()
	if err != nil {
		return fmt.Errorf("high availability: %w", err)
	}
	if mode.Standby() {
		return runStandby(ctx, cfg, log, ctl)
	}
	var modeChanged atomic.Bool
	if mode.Paired {
		go func() {
			if ctl.Watch(ctx, true) {
				log.Warn("this node is no longer active: restarting as the standby")
				modeChanged.Store(true)
				stop()
			}
		}()
		// What this node's standby renderings wrote is forgotten: as the
		// active node its files come from its deployments.
		if err := os.Remove(ims.StandbyRecordFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Warn("high availability: forgetting the standby renderings' record", "err", err)
		}
	}

	kek, err := secrets.LoadKEK(cfg.Secrets.KEKCredential, cfg.Secrets.KEKFile)
	if err != nil {
		return fmt.Errorf("load key-encryption key: %w", err)
	}
	box, err := secrets.New(kek)
	if err != nil {
		return err
	}
	clear(kek)

	database, err := db.Open(ctx, cfg.Database)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer database.Close()
	if err := db.Migrate(ctx, database); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}

	authSvc := auth.NewService(database, box, cfg.Auth)
	if err := authSvc.SeedBuiltinRoles(ctx); err != nil {
		return fmt.Errorf("seed roles: %w", err)
	}
	auditLog := audit.New(database)
	// Entries written where the database could not take them (a standby, the
	// root CLI) and what this node, as a standby, could not send to the
	// active node (its owner-token scope's audit): written to the log now
	// and every 30 s while the API runs.
	importSpool := func(n int, err error) {
		if err != nil {
			log.Warn("audit spool", "imported", n, "err", err)
		} else {
			log.Info("audit spool imported", "entries", n)
		}
	}
	for _, path := range []string{audit.SpoolPath(cfg.StateDir), audit.QueuePath(cfg.StateDir)} {
		if n, err := auditLog.ImportSpool(ctx, path); n > 0 || err != nil {
			importSpool(n, err)
		}
		go audit.WatchSpool(ctx, path, 30*time.Second, auditLog.Write, importSpool)
	}
	hub := ws.NewHub(log)
	liveMgr := live.New(hub)
	runner := jobs.NewRunner(database, hub, log)
	if err := runner.RecoverInterrupted(ctx); err != nil {
		log.Warn("recover interrupted jobs", "err", err)
	}
	agent := agentapi.NewClient(cfg.Agent.Socket)
	store := secretstore.New(database, box)
	// Workflows that run as jobs use the traced agent: every privileged
	// operation they make is recorded in the job's detailed log.
	traced := jobs.Trace(agent)
	engine := configengine.New(database, traced, store, runner, auditLog, hub, log, configengine.DefaultComponents())
	provisioner := ims.NewProvisioner(database, traced, store, runner, auditLog, engine, log)
	subs := subscribers.New(store, log)
	// MMTel services: the GUI reads and writes the documents easyims-mmtel
	// serves to phones, in the mmtel database the IMS deployment creates.
	mmtelSvc := mmtel.New("127.0.0.1:3306", func(ctx context.Context) (string, error) {
		pw, err := store.Get(ctx, ims.MMTelDBSecret())
		if errors.Is(err, secretstore.ErrNotFound) {
			return "", mmtel.ErrNotDeployed
		}
		return pw, err
	})
	netSvc := network.NewService(database, agent, auditLog, func(ctx context.Context) network.Services {
		out := network.Services{}
		if host, port, err := net.SplitHostPort(currentListen(cfg)); err == nil {
			out.UIListen = net.JoinHostPort(host, port)
			out.Bindings = append(out.Bindings, network.Binding{Address: host, UsedBy: "The EasyIMS web UI", Proto: "tcp", Ports: port, From: network.FromMgmt})
		}
		st, err := provisioner.Load(ctx)
		if err != nil || !st.Deployed {
			return out
		}
		// The site in force, not the draft: the firewall follows what runs.
		site := st.Live()
		out.Bindings = append(out.Bindings, ims.FirewallBindings(site)...)
		out.CorePeers, out.CarrierPeers = ims.FirewallPeers(ctx, site)
		return out
	})
	provisioner.SetNetwork(netSvc)
	// Dynamic routing: keys and passwords in the secret store, each change
	// as a job, and the FRR exporter's port from the monitoring settings.
	netSvc.SetSecrets(store)
	netSvc.SetJobs(runner)
	netSvc.SetFRRExporterPort(func(ctx context.Context) int {
		st, err := provisioner.Load(ctx)
		if err != nil || !st.Deployed {
			return 0
		}
		return st.Live().Metrics.Ports.FRR
	})
	// One change waits for confirmation at a time: a network change is
	// refused while a service-address change is pending.
	netSvc.SetGuard(provisioner.Addresses().Busy)
	// A service-address change left pending or half-done by a previous
	// run is rolled back now if its deadline passed (or re-armed).
	if err := provisioner.Addresses().Recover(ctx); err != nil {
		log.Warn("recover the service-address change", "err", err)
	}

	known := map[string]bool{"easyims-api.service": true, "easyims-agent.service": true}
	for _, c := range engine.Components() {
		for _, u := range c.Units {
			known[u] = true
		}
	}
	logSvc := logs.NewService(database, agent, store, auditLog, engine.Components, log)
	logStarter := api.LogStreamStarter(agent, func(u string) bool { return known[u] }, logSvc.StartStream)
	hub.SetStreamStarter(func(c context.Context, topic string, emit func(ws.Event)) (func(), error) {
		if live.Handles(topic) {
			return liveMgr.Start(c, topic, emit)
		}
		return logStarter(c, topic, emit)
	})
	hub.SetReplay(liveMgr.Current)
	// Events that already flow (jobs, deploys, service and call state) refresh
	// the statuses they move, at once instead of at the next poll.
	hub.SetObserver(func(e ws.Event) {
		switch head, _, _ := strings.Cut(e.Topic, ":"); head {
		case "job", "jobs":
			liveMgr.Changed("status:jobs")
			liveMgr.Changed("status:jobs-recent")
			liveMgr.Changed("status:alerts")
		case "config":
			for _, t := range []string{"status:services", "status:health", "status:ims-overview", "status:bindings", "status:bindings-tx", "status:network", "status:network-tx", "status:pstn", "status:charging", "status:mmtel", "status:sms", "status:mms"} {
				liveMgr.Changed(t)
			}
		case "services":
			liveMgr.Changed("status:services")
			liveMgr.Changed("status:health")
		case "testphone":
			liveMgr.Changed("status:testphone")
			liveMgr.Changed("status:testphone-call")
		case "trace":
			liveMgr.Changed("status:trace")
		}
	})

	setup, err := newSetupToken(ctx, cfg.StateDir, authSvc, log)
	if err != nil {
		return err
	}

	tlsStore, err := setupTLS(ctx, cfg, log)
	if err != nil {
		return err
	}

	traceSvc := tracing.New(database, provisioner, agent, hub, log)
	traceSvc.SetSubscriberFinder(func(ctx context.Context, id string) (string, string, bool) {
		x, err := subs.Find(ctx, id)
		if err != nil {
			return "", "", false
		}
		return x.IMSI, x.MSISDN, true
	})
	// Charging records: the spools of the S-CSCF, the SMSC and
	// easyims-chfgw, collected through the agent (ADR-0031).
	chargeRecs := chargingrec.New(database, agent, func(ctx context.Context) (string, string) {
		st, err := provisioner.Load(ctx)
		if err != nil {
			return "", ""
		}
		site := st.Live()
		mode := ""
		if site.Charging.Enabled {
			mode = site.Charging.Mode
		}
		return mode, site.ChargingGatewayHost()
	}, log)
	// The built-in test phone (ADR-0037): two synthetic lines in the HSS
	// only, run through the P-CSCF on a schedule.
	testPhone := testphone.New(database, store, subs, func(ctx context.Context) (testphone.SiteInfo, error) {
		st, err := provisioner.Load(ctx)
		if err != nil {
			return testphone.SiteInfo{}, err
		}
		site := st.Live()
		return testphone.SiteInfo{Deployed: st.Applied != nil, Domain: site.Domain, MCC: site.MCC, MNC: site.MNC,
			ProxyAddr:   net.JoinHostPort(site.PCSCF.IP, strconv.Itoa(site.PCSCF.Port)),
			SMSCBuiltin: site.SMSC.Builtin(), SMSCNumber: site.SMSC.SCAddress, EmergencyNumbers: site.PSTN.Emergency.Numbers}, nil
	}, log)
	// A call from a test line to a phone: its progress on the websocket
	// ("testphone" topic; the page then reads GET /testphone/calls/current).
	testPhone.SetNotify(func() { hub.Publish(ws.Event{Topic: "testphone", Type: "update"}) })
	subs.SetSynthetic(testPhone.Synthetic)
	callRecs := callrecords.New(database, agent, log)
	// Calls to or from a test line are flagged synthetic and left out of usage reports.
	callRecs.Synthetic = testPhone.IsSyntheticNumber
	devs := devices.New(database, log)
	devs.Read = func(ctx context.Context) (*ims.AccessState, error) { return provisioner.UEAccess(ctx, agent) }
	wdSync := watchdogcfg.NewSync(watchdogcfg.NewStore(database), agent, log)
	coreLink := corelink.New(database, store, log)
	// The device of each subscriber, for the core's Subscribers page.
	coreLink.Devices = func(ctx context.Context) ([]corelink.DeviceReport, error) {
		live, err := provisioner.UEAccess(ctx, agent)
		if err == nil {
			_ = devs.Observe(ctx, live, time.Now())
		} else {
			live = nil
		}
		list, err := devs.List(ctx, live)
		if err != nil {
			return nil, err
		}
		cache := map[string]string{}
		return corelink.ReportsFrom(list, func(id string) string {
			if v, ok := cache[id]; ok {
				return v
			}
			imsi := ""
			if sub, err := subs.Find(ctx, id); err == nil && !sub.Synthetic {
				imsi = sub.IMSI
			}
			cache[id] = imsi
			return imsi
		}), nil
	}
	packetCore := packetcore.NewService(database, provisioner, netSvc, agent)
	coreLink.Routing = func(ctx context.Context, r corelink.Routing) error {
		c := packetcore.CoreRouting{Mode: r.Mode, AnnouncesBGP: r.AnnouncesBGP, NextHop: r.NextHop, Pools: r.Pools, Revision: r.Revision,
			NextHopFloating: r.NextHopFloating, ASN: r.ASN}
		for _, p := range r.Peers {
			c.Peers = append(c.Peers, packetcore.CorePeer{Node: p.Node, Hostname: p.Hostname, Address: p.Address, Role: p.Role})
		}
		return packetCore.SetCoreRouting(ctx, c)
	}
	// The FRR import always accepts the core's UE pools (its data networks),
	// so EasyIMS tracks the core's pools without a frozen accept list: a pool
	// added to the core is accepted on the next render (startup, operator
	// apply, or HA failover). EasyManager still triggers the live apply.
	netSvc.SetCorePools(func(ctx context.Context) []network.CorePool {
		cr, ok, err := packetCore.CoreRoutingView(ctx)
		if err != nil || !ok {
			return nil
		}
		out := make([]network.CorePool, 0, len(cr.Pools))
		for _, p := range cr.Pools {
			out = append(out, network.CorePool{Subnet: p})
		}
		return out
	})
	// The IMS zone records go to the core (which owns EasyDNS) after every
	// heartbeat; the handover moves this host's DNS onto the EasyDNS pair.
	dnsKV := easydns.SQLKV{DB: database}
	dnsPub := &easydns.Publisher{KV: dnsKV, Site: func(ctx context.Context) (ims.Site, bool, error) {
		st, err := provisioner.Load(ctx)
		if err != nil {
			return ims.Site{}, false, err
		}
		return st.Live(), st.Deployed, nil
	}}
	coreLink.AfterBeat = dnsPub.AfterBeat
	dnsMgr := &easydns.Manager{Link: coreLink, Sites: provisioner, Deploy: provisioner, Pub: dnsPub, KV: dnsKV}
	ownerSvc := owner.New(owner.Options{DB: database, Box: box, Accounts: authSvc, Audit: auditLog,
		Instance: coreLink.InstanceID, Version: version.Version, Log: log})
	// Claim at birth: an owner preseed the installer left becomes the offer.
	takeOwnerPreseed(ctx, cfg, ownerSvc, tlsStore, log)
	deps := api.Deps{
		Owner:   ownerSvc,
		EasyDNS: dnsMgr, EasyDNSPub: dnsPub,
		Devices: devs, WatchdogSync: wdSync,
		Config: cfg, DB: database, Auth: authSvc, Audit: auditLog, Agent: agent, Jobs: runner, Hub: hub, Live: liveMgr, IMS: provisioner, Subscribers: subs, Network: netSvc,
		PacketCore: packetCore, CoreLink: coreLink, TLS: tlsStore,
		Config2: engine, Secrets: store, Log: log, SetupToken: setup.get, SetupDone: setup.done,
		Logs: logSvc, Trace: traceSvc, MMTel: mmtelSvc, ChargingRecords: chargeRecs, CallRecords: callRecs, TestPhone: testPhone,
		HA: ctl, Releases: newReleases(cfg, agent), MMTelNode: newMMTelNode(cfg, agent), OSNode: newOSNode(cfg, agent), Diag: newDiag(cfg, agent),
	}
	apiServer := api.NewServer(deps)
	handler := apiServer.Handler()
	// The core's HA page draws both IMS nodes of a pair from the heartbeat.
	coreLink.HAPair = apiServer.CorePair
	coreLink.HASingle = apiServer.CoreSingle
	// A switchover of this pair asked for on another product's HA diagram
	// reaches this node through the core (corelink RunPair).
	coreLink.Switchover = apiServer.RunCoreSwitch
	// The linked core's NTP: this host's preferred time sources.
	coreLink.TimeFromCore = func(ctx context.Context, servers []string) error {
		_, err := agent.TimeCore(ctx, servers)
		return err
	}

	_ = auditLog.Write(ctx, audit.Entry{Actor: audit.SystemActor, Action: "system.start", Details: map[string]any{"version": version.Version}})

	// SIP trace: HEP collector on loopback, capture reader, retention.
	traceSvc.Run(ctx)

	var bg sync.WaitGroup
	bg.Add(18) // one per goroutine below that defers bg.Done()
	go func() { defer bg.Done(); chargeRecs.Run(ctx) }()
	go func() { defer bg.Done(); callRecs.Run(ctx) }()
	go func() { defer bg.Done(); devs.Run(ctx) }()
	// Self-recovery switches: the database's values reach the agent at start, after a restore and on change.
	go func() { defer bg.Done(); wdSync.Run(ctx) }()
	go func() { defer bg.Done(); testPhone.Loop(ctx) }()
	// Voicemail: heard messages past the site's retention, hourly.
	go func() { defer bg.Done(); api.VoicemailRetention(ctx, deps) }()
	// Its Prometheus metrics, on loopback, for the site's monitoring port.
	{
		port := ims.DefaultMetrics().Ports.TestPhone
		if st, err := provisioner.Load(ctx); err == nil {
			if p := st.Live().Metrics.Ports.TestPhone; p > 0 {
				port = p
			}
		}
		// The VoWiFi dashboard's gauges (scrape job vowifi) share it.
		msrv := testPhone.Serve(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), map[string]http.Handler{
			"GET /metrics/vowifi": provisioner.VoWiFiMetricsHandler(agent),
		})
		go func() { <-ctx.Done(); _ = msrv.Close() }()
	}
	// After a full restore the restored IMS configuration is deployed
	// first; the watcher starts once that is done (it would record this
	// host's old files as changes made outside EasyIMS).
	restored := api.FinishRestore(ctx, agent, provisioner, runner, auditLog, log)
	go func() {
		defer bg.Done()
		select {
		case <-restored:
		case <-ctx.Done():
			return
		}
		engine.Watch(ctx, 20*time.Second)
	}()
	// Routing neighbor states, for the events list and the pending
	// change's job log.
	go func() { defer bg.Done(); netSvc.WatchRouting(ctx) }()
	// Packet core metrics (read-only), so "no phone for 15 minutes" is
	// known when nobody has the page open.
	go func() { defer bg.Done(); deps.PacketCore.RunMetricsWatcher(ctx) }()
	// The link to an EasyOpen5GS core: a heartbeat every minute while linked.
	go func() { defer bg.Done(); coreLink.Run(ctx) }()
	// This pair's state to the core every 3 s (its HA page draws it as fresh as ours).
	go func() { defer bg.Done(); coreLink.RunPair(ctx) }()
	// Re-mask secret values stored in the history under older masking
	// rules, once per rules version (counts only in the log and audit).
	go func() {
		defer bg.Done()
		rep, err := engine.ScrubHistoryOnce(ctx)
		switch {
		case err != nil:
			log.Error("history scrub failed", "err", err)
		case rep != nil:
			log.Info("history scrub done", "rules_version", rep.RulesVersion, "rows_changed", rep.RowsChanged,
				"values_masked", rep.ValuesMasked, "kept_in_store", rep.Kept, "remaining", rep.Remaining, "audit_records_flagged", rep.AuditRecords)
		}
	}()
	// The Overview's trends of calls and IPsec SAs, which Prometheus lacks.
	go func() { defer bg.Done(); provisioner.RecordOverview(ctx, agent) }()
	// Log shipping runs here, reading the journal through the agent: the
	// private keys stay in this process (decrypted from the secret store
	// only when used) and the root agent never talks to remote servers.
	go func() { defer bg.Done(); logSvc.Run(ctx) }()
	// Scheduled backups (ADR-0034): starts the jobs of the Backup & restore schedules.
	go func() { defer bg.Done(); apiServer.RunBackupSchedule(ctx) }()
	// Alerts (ADR-0042): evaluates the alert rules and sends notifications.
	go func() { defer bg.Done(); apiServer.RunAlerts(ctx) }()
	// MMS (ADR-0030): the MMSC's SMPP link to the SMSC and the MMS phone gateway's
	// subscriber list, kept in step.
	go func() { defer bg.Done(); apiServer.RunMMS(ctx) }()
	go func() {
		defer bg.Done()
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := authSvc.PurgeExpiredSessions(ctx); err != nil {
					log.Warn("purge sessions", "err", err)
				}
			}
		}
	}()

	// High availability: a redeploy requested by the pairing commands (a
	// node that joined or left a pair renders differently) runs now, as a
	// normal deployment job.
	bg.Add(1)
	go func() { defer bg.Done(); api.FinishHARedeploy(ctx, provisioner, runner, log) }()

	// EasyManager pins both nodes of the pair from either one: this node
	// keeps its own row (letter, host name, API URL, certificate
	// fingerprint) in the replicated database current.
	if tlsStore != nil && !cfg.HTTP.Insecure {
		ownerSvc.KeepNodes(ctx, network.HANodePath, cfg.HTTP.Listen, func() string {
			ci, err := tlsStore.Info()
			if err != nil {
				return ""
			}
			return ci.Fingerprint
		}, apiServer.PeerOwnerNode, func(err error) { log.Warn("owner node row", "err", err) })
	}

	srv := &http.Server{
		Addr:              cfg.HTTP.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	watchListen(ctx, log, cfg, tlsStore, func() { modeChanged.Store(true); stop() })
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
			stop()
			bg.Wait()
			return err
		}
	}
	log.Info("shutting down")
	shCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = srv.Shutdown(shCtx)
	bg.Wait()
	runner.Wait()
	if modeChanged.Load() {
		return errModeChange
	}
	return nil
}

// setupToken guards first-run administrator creation: while no user exists
// a random token is written to <state>/setup-token (mode 0600, readable by
// whoever installed the appliance) and must be presented to the setup
// wizard. It's removed once the first administrator exists.
type setupToken struct {
	mu    sync.Mutex
	token string
	path  string
	log   *slog.Logger
}

func newSetupToken(ctx context.Context, stateDir string, a *auth.Service, log *slog.Logger) (*setupToken, error) {
	st := &setupToken{path: filepath.Join(stateDir, "setup-token"), log: log}
	n, err := a.UserCount(ctx)
	if err != nil {
		return nil, err
	}
	if n > 0 {
		_ = os.Remove(st.path)
		_ = os.Remove(st.hashPath())
		return st, nil
	}
	// A preseeded token (the installer's answers file, setup_token_sha256):
	// only its hash is on the node, and the clear token is the manager's.
	if h, ok := api.ReadSetupTokenHash(st.hashPath()); ok {
		st.token = h
		log.Warn("no administrator exists yet: create one with the preseeded setup token", "hash_file", st.hashPath())
		return st, nil
	}
	if b, err := os.ReadFile(st.path); err == nil && len(b) >= 32 {
		st.token = string(trimNL(b))
	} else {
		raw := make([]byte, 24)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		st.token = hex.EncodeToString(raw)
		if err := os.MkdirAll(stateDir, 0o750); err != nil {
			return nil, err
		}
		if err := os.WriteFile(st.path, []byte(st.token+"\n"), 0o600); err != nil {
			return nil, fmt.Errorf("write setup token: %w", err)
		}
	}
	log.Warn("no administrator exists yet: open the web UI and enter the setup token", "token_file", st.path)
	return st, nil
}

// hashPath is where a preseeded token's SHA-256 is kept.
func (s *setupToken) hashPath() string { return s.path + ".sha256" }

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}

func (s *setupToken) get() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

func (s *setupToken) done() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = ""
	for _, p := range []string{s.path, s.hashPath()} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("remove setup token", "err", err)
		}
	}
}

// setupTLS opens the UI certificate store: a self-signed certificate on first
// start, then the appliance CA's or an uploaded one, replaced from the GUI
// without a restart and renewed daily (nil with http.insecure).
func setupTLS(ctx context.Context, cfg appconfig.Config, log *slog.Logger) (*tlsutil.Store, error) {
	var tlsStore *tlsutil.Store
	// The UI certificate: created self-signed on first start, then replaced
	// from the GUI (appliance CA or upload) without a restart.
	if !cfg.HTTP.Insecure {
		host, _, _ := net.SplitHostPort(cfg.HTTP.Listen)
		var ips []net.IP
		if ip := net.ParseIP(host); ip != nil && !ip.IsLoopback() && !ip.IsUnspecified() {
			ips = append(ips, ip)
		}
		created, err := tlsutil.EnsureSelfSigned(cfg.HTTP.TLSCert, cfg.HTTP.TLSKey, ips)
		if err != nil {
			return nil, fmt.Errorf("tls: %w", err)
		}
		if tlsStore, err = tlsutil.NewStore(cfg.HTTP.TLSCert, cfg.HTTP.TLSKey); err != nil {
			return nil, fmt.Errorf("tls: %w", err)
		}
		if created {
			// A fresh install: serve a certificate from the appliance CA right
			// away, so trusting the downloadable CA once is enough.
			if _, err := tlsStore.Issue(tlsutil.HostNames(), append(ips, net.IPv4(127, 0, 0, 1))); err != nil {
				log.Warn("issuing the first UI certificate from the appliance CA failed; serving a self-signed one", "err", err)
			} else {
				log.Info("issued the UI certificate from the appliance CA", "cert", cfg.HTTP.TLSCert)
			}
		}
		if renewed, err := tlsStore.RenewIfDue(); err != nil {
			log.Warn("renewing the UI certificate failed", "err", err)
		} else if renewed {
			log.Info("renewed the UI certificate from the appliance CA")
		}
		go func() {
			t := time.NewTicker(24 * time.Hour)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if renewed, err := tlsStore.RenewIfDue(); err != nil {
						log.Warn("renewing the UI certificate failed", "err", err)
					} else if renewed {
						log.Info("renewed the UI certificate from the appliance CA")
					}
				}
			}
		}()
	}
	return tlsStore, nil
}

// newReleases is the release-push upgrade's API side; the agent starts the
// jobs it queues.
func newReleases(cfg appconfig.Config, agent *agentapi.Client) *relnode.Manager {
	return &relnode.Manager{Env: relenv.New(cfg), Kick: agent.DispatchHostjob}
}

// newMMTelNode is the MMTel Server component's API side; the agent starts the jobs it queues.
func newMMTelNode(cfg appconfig.Config, agent *agentapi.Client) *mmtelnode.Manager {
	return &mmtelnode.Manager{Env: relenv.MMTel(cfg), Kick: agent.DispatchHostjob}
}

// newDiag is the diagnostics' API side; the agent starts the jobs it queues. The API reads the
// captures and bundles through its group, so the group id is not needed here.
func newDiag(cfg appconfig.Config, agent *agentapi.Client) *diag.Manager {
	return &diag.Manager{Cfg: relenv.Diag(cfg, -1), Kick: agent.DispatchHostjob}
}

// newOSNode is the OS settings' API side; the agent starts the jobs it queues.
func newOSNode(cfg appconfig.Config, agent *agentapi.Client) *osnode.Manager {
	return &osnode.Manager{Env: relenv.OSNode(cfg), Kick: agent.DispatchHostjob}
}

// stateDirOf is the state directory of a configuration.
func stateDirOf(cfg appconfig.Config) string {
	if cfg.StateDir != "" {
		return cfg.StateDir
	}
	return "/var/lib/easyims"
}

// serveFunc is how one listener is served: plain HTTP in development, else TLS
// with the node's certificate store.
func serveFunc(srv *http.Server, cfg appconfig.Config, tlsStore *tlsutil.Store, log *slog.Logger) (func(net.Listener) error, error) {
	if cfg.HTTP.Insecure {
		log.Warn("serving plain HTTP (http.insecure is set); use only for development")
		return srv.Serve, nil
	}
	if tlsStore == nil {
		return nil, errors.New("tls: no certificate store")
	}
	srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: tlsStore.GetCertificate}
	return func(ln net.Listener) error { return srv.ServeTLS(ln, "", "") }, nil
}
