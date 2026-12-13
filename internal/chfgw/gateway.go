package chfgw

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulmataruso/easyims/internal/version"
)

// Gateway is a running easyims-chfgw: the Diameter listener, the CHF
// client, the status listener and, when configured, the notification
// listener.
type Gateway struct {
	cfg     *Config
	log     *slog.Logger
	m       *metrics
	chf     *chfClient
	srv     *server
	version string
	started time.Time

	dln, hln, nln net.Listener
	listening     atomic.Bool
}

// New builds a gateway from a configuration that came from Load or Parse.
func New(cfg *Config, log *slog.Logger) (*Gateway, error) {
	m := newMetrics()
	chf, err := newCHFClient(cfg, log, m)
	if err != nil {
		return nil, err
	}
	g := &Gateway{cfg: cfg, log: log, m: m, chf: chf, srv: newServer(cfg, log, m, chf),
		version: version.Version, started: time.Now()}
	g.registerGauges()
	return g, nil
}

// Listen binds the listeners (so a port already in use fails at start).
func (g *Gateway) Listen() error {
	var err error
	if g.dln, err = net.Listen("tcp", g.cfg.Diameter.Listen); err != nil {
		return err
	}
	if g.hln, err = net.Listen("tcp", g.cfg.HTTP.Listen); err != nil {
		g.dln.Close()
		return err
	}
	if g.cfg.Notify.Listen != "" {
		if g.nln, err = net.Listen("tcp", g.cfg.Notify.Listen); err != nil {
			g.dln.Close()
			g.hln.Close()
			return err
		}
	}
	return nil
}

// DiameterAddr, HTTPAddr and NotifyAddr are the bound addresses (after
// Listen; NotifyAddr is nil without notifications).
func (g *Gateway) DiameterAddr() net.Addr { return g.dln.Addr() }

// HTTPAddr is the status listener's address.
func (g *Gateway) HTTPAddr() net.Addr { return g.hln.Addr() }

// NotifyAddr is the notification listener's address, or nil.
func (g *Gateway) NotifyAddr() net.Addr {
	if g.nln == nil {
		return nil
	}
	return g.nln.Addr()
}

// Serve runs until ctx ends, then disconnects the peers (DPR) and stops.
func (g *Gateway) Serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	errc := make(chan error, 3)

	statusSrv := &http.Server{Handler: g.statusMux(), ReadHeaderTimeout: 5 * time.Second}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := statusSrv.Serve(g.hln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	var notifySrv *http.Server
	if g.nln != nil {
		p := new(http.Protocols)
		p.SetHTTP1(true)
		p.SetUnencryptedHTTP2(true)
		notifySrv = &http.Server{Handler: g.srv.notifyHandler(), ReadHeaderTimeout: 5 * time.Second, Protocols: p}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := notifySrv.Serve(g.nln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}

	if g.chf.disc != nil {
		wg.Add(1)
		go func() { defer wg.Done(); g.chf.disc.run(ctx) }()
	}
	wg.Add(2)
	go func() { defer wg.Done(); g.chf.probeLoop(ctx) }()
	go func() { defer wg.Done(); g.expireLoop(ctx) }()

	// Peers run on their own context so shutdown can still send DPRs.
	peerCtx, stopPeers := context.WithCancel(context.Background())
	defer stopPeers()
	var peers sync.WaitGroup
	g.listening.Store(true)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := g.dln.Accept()
			if err != nil {
				if ctx.Err() == nil {
					errc <- err
				}
				return
			}
			peers.Add(1)
			go func() { defer peers.Done(); g.srv.serveConn(peerCtx, conn) }()
		}
	}()
	g.log.Info("listening", "diameter", g.dln.Addr().String(), "http", g.hln.Addr().String(),
		"notify", addrString(g.nln), "chf", g.cfg.CHF.APIRoots, "nrf", g.cfg.CHF.NRF.Enabled)

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errc:
		g.log.Error("listener failed", "err", runErr)
	}
	g.listening.Store(false)
	cancel()
	_ = g.dln.Close()
	sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer scancel()
	g.srv.shutdown(sctx)
	stopPeers()
	peers.Wait()
	_ = statusSrv.Shutdown(sctx)
	if notifySrv != nil {
		_ = notifySrv.Shutdown(sctx)
	}
	wg.Wait()
	return runErr
}

// Run binds and serves until ctx ends.
func Run(ctx context.Context, cfg *Config, log *slog.Logger) error {
	g, err := New(cfg, log)
	if err != nil {
		return err
	}
	if err := g.Listen(); err != nil {
		return err
	}
	return g.Serve(ctx)
}

// expireLoop drops idle sessions.
func (g *Gateway) expireLoop(ctx context.Context) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			g.expire(now)
		}
	}
}

func (g *Gateway) expire(now time.Time) {
	for _, s := range g.srv.store.expire(now) {
		g.m.inc("easyims_chfgw_sessions_expired_total")
		g.log.Info("charging session expired without a CCR-Termination", "session", s.id, "chf", s.apiRoot,
			"subscriber", s.sub.masked())
	}
}

func addrString(l net.Listener) string {
	if l == nil {
		return ""
	}
	return l.Addr().String()
}
