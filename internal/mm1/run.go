package mm1

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/paulmataruso/easyims/internal/mms/store"
)

// Run starts the front and its control listener and serves until ctx ends.
func Run(ctx context.Context, cfg *Config, version string, log *slog.Logger) error {
	var st *store.Store
	for {
		var err error
		st, err = store.Open(ctx, cfg.Database.Address, cfg.Database.Password)
		if err == nil {
			err = st.Migrate(ctx)
			if err == nil {
				break
			}
			st.Close()
		}
		log.Error("mm1: the mms database is not available; retrying", "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	defer st.Close()
	srv, err := NewServer(cfg, st, log)
	if err != nil {
		return err
	}
	errc := make(chan error, len(cfg.Listen)+1)
	var servers []*http.Server
	for _, addr := range cfg.Listen {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		hs := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 2 * time.Minute,
			IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
		servers = append(servers, hs)
		log.Info("mm1: listening", "addr", addr, "identity", cfg.Identity.Mode)
		go func() { errc <- hs.Serve(l) }()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(srv.Stats.Snapshot(cfg, version))
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		srv.Stats.WriteMetrics(w)
	})
	ctl := &http.Server{Addr: cfg.Control, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	servers = append(servers, ctl)
	go func() { errc <- ctl.ListenAndServe() }()
	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, hs := range servers {
		_ = hs.Shutdown(sctx)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
