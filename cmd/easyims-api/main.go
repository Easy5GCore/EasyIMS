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
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/api"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/logging"
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/secrets"
	"github.com/paulmataruso/easyims/internal/secretstore"
	"github.com/paulmataruso/easyims/internal/subscribers"
	"github.com/paulmataruso/easyims/internal/tlsutil"
	"github.com/paulmataruso/easyims/internal/version"
	"github.com/paulmataruso/easyims/internal/ws"
)

func main() {
	cfgPath := flag.String("config", "", "configuration file (default /etc/easyims/easyims.yaml or $EASYIMS_CONFIG)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	dumpSpec := flag.Bool("openapi", false, "print the OpenAPI document and exit")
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
	if err := run(*cfgPath); err != nil {
		fmt.Fprintln(os.Stderr, "easyims-api:", err)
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
	hub := ws.NewHub(log)
	runner := jobs.NewRunner(database, hub, log)
	if err := runner.RecoverInterrupted(ctx); err != nil {
		log.Warn("recover interrupted jobs", "err", err)
	}
	agent := agentapi.NewClient(cfg.Agent.Socket)
	store := secretstore.New(database, box)
	engine := configengine.New(database, agent, store, runner, auditLog, hub, log, configengine.DefaultComponents())
	provisioner := ims.NewProvisioner(database, agent, store, runner, auditLog, engine, log)
	subs := subscribers.New(store, log)
	netSvc := network.NewService(database, agent, auditLog, func(ctx context.Context) []network.Binding {
		out := []network.Binding{}
		if host, _, err := net.SplitHostPort(cfg.HTTP.Listen); err == nil {
			out = append(out, network.Binding{Address: host, UsedBy: "The EasyIMS web UI"})
		}
		st, err := provisioner.Load(ctx)
		if err != nil || !st.Deployed {
			return out
		}
		site := st.Site
		site.Normalize()
		for _, b := range []network.Binding{
			{Address: site.PCSCF.IP, UsedBy: "The P-CSCF"}, {Address: site.ICSCF.IP, UsedBy: "The I-CSCF"},
			{Address: site.SCSCF.IP, UsedBy: "The S-CSCF"}, {Address: site.HSS.IP, UsedBy: "The HSS"},
			{Address: site.Media.IP, UsedBy: "rtpengine (media)"},
		} {
			if b.Address != "" {
				out = append(out, b)
			}
		}
		for _, ip := range site.DNS.ServeIPs {
			out = append(out, network.Binding{Address: ip, UsedBy: "The DNS server"})
		}
		return out
	})

	known := map[string]bool{"easyims-api.service": true, "easyims-agent.service": true}
	for _, c := range engine.Components() {
		for _, u := range c.Units {
			known[u] = true
		}
	}
	hub.SetStreamStarter(api.LogStreamStarter(agent, func(u string) bool { return known[u] }))

	setup, err := newSetupToken(ctx, cfg.StateDir, authSvc, log)
	if err != nil {
		return err
	}

	handler := api.New(api.Deps{
		Config: cfg, DB: database, Auth: authSvc, Audit: auditLog, Agent: agent, Jobs: runner, Hub: hub, IMS: provisioner, Subscribers: subs, Network: netSvc,
		Config2: engine, Secrets: store, Log: log, SetupToken: setup.get, SetupDone: setup.done,
	})

	_ = auditLog.Write(ctx, audit.Entry{Actor: audit.SystemActor, Action: "system.start", Details: map[string]any{"version": version.Version}})

	var bg sync.WaitGroup
	bg.Add(2)
	go func() { defer bg.Done(); engine.Watch(ctx, 20*time.Second) }()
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

	srv := &http.Server{
		Addr:              cfg.HTTP.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	ln, err := net.Listen("tcp", cfg.HTTP.Listen)
	if err != nil {
		return err
	}
	errCh := make(chan error, 1)
	go func() {
		if cfg.HTTP.Insecure {
			log.Warn("serving plain HTTP (http.insecure is set); use only for development")
			errCh <- srv.Serve(ln)
			return
		}
		host, _, _ := net.SplitHostPort(cfg.HTTP.Listen)
		var ips []net.IP
		if ip := net.ParseIP(host); ip != nil && !ip.IsLoopback() {
			ips = append(ips, ip)
		}
		created, err := tlsutil.EnsureSelfSigned(cfg.HTTP.TLSCert, cfg.HTTP.TLSKey, ips)
		if err != nil {
			errCh <- fmt.Errorf("tls: %w", err)
			return
		}
		if created {
			log.Info("created a self-signed TLS certificate", "cert", cfg.HTTP.TLSCert)
		}
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		errCh <- srv.ServeTLS(ln, cfg.HTTP.TLSCert, cfg.HTTP.TLSKey)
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
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Warn("remove setup token", "err", err)
	}
}
