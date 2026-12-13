package chfgw

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulmataruso/easyims/internal/chargingrec"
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

	// Sessions read back from state.dir at start: restored carried on,
	// orphans (idle beyond their limit) are released once Serve runs.
	restored int
	orphans  []*session
	released atomic.Int64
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
	if cfg.State.Dir != "" {
		sd, err := newStateDir(cfg.State.Dir)
		if err != nil {
			return nil, err
		}
		g.srv.store.state = sd
		if cfg.State.Records {
			g.srv.records = &chargingrec.Spool{Path: filepath.Join(cfg.State.Dir, "records.jsonl")}
		}
		g.restore(time.Now())
	}
	g.registerGauges()
	return g, nil
}

// restore reads the saved sessions back: those still within their idle
// limit carry on, the others are kept aside for release.
func (g *Gateway) restore(now time.Time) {
	st := g.srv.store
	saved, bad := st.state.load()
	for _, err := range bad {
		g.m.inc("easyims_chfgw_state_errors_total")
		g.log.Warn("unreadable charging session file removed", "err", err)
	}
	for _, v := range saved {
		s := v.restore()
		switch {
		case st.idle(s, now):
			g.orphans = append(g.orphans, s)
		case !st.insert(s):
			g.log.Warn("saved charging session not restored (duplicate, or sessions.max reached); releasing it",
				"session", s.id)
			g.orphans = append(g.orphans, s)
		default:
			st.seedReplay(s, now)
			g.restored++
		}
	}
	if len(saved) > 0 {
		g.m.add("easyims_chfgw_sessions_restored_total", float64(g.restored))
		g.log.Info("charging sessions restored from the state directory", "restored", g.restored,
			"to_release", len(g.orphans), "dir", g.cfg.State.Dir)
	}
}

// releaseOrphans releases the sessions found idle beyond their limit at
// start.
func (g *Gateway) releaseOrphans(ctx context.Context) {
	for _, s := range g.orphans {
		if ctx.Err() != nil {
			return
		}
		g.srv.releaseIdle(ctx, s, chargingrec.ResultReleased)
		g.released.Add(1)
		g.m.inc("easyims_chfgw_sessions_orphans_released_total")
	}
	g.orphans = nil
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
	wg.Add(3)
	go func() { defer wg.Done(); g.chf.probeLoop(ctx) }()
	go func() { defer wg.Done(); g.expireLoop(ctx) }()
	go func() { defer wg.Done(); g.releaseOrphans(ctx) }()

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
			g.expire(ctx, now)
		}
	}
}

func (g *Gateway) expire(ctx context.Context, now time.Time) {
	for _, s := range g.srv.store.expire(now) {
		g.m.inc("easyims_chfgw_sessions_expired_total")
		g.log.Info("charging session expired without a CCR-Termination", "session", s.id, "chf", s.apiRoot,
			"subscriber", s.sub.masked())
		go g.srv.releaseIdle(ctx, s, chargingrec.ResultExpired)
	}
}

func addrString(l net.Listener) string {
	if l == nil {
		return ""
	}
	return l.Addr().String()
}
