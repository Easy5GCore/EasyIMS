package daemon

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/store"
)

// HSSDirectory finds subscribers in pyHSS's REST API.
type HSSDirectory struct {
	Base, Key string
	Client    *http.Client
}

var digits15 = regexp.MustCompile(`^[0-9]{15}$`)

// Lookup returns the IMSI and MSISDN of an IMS subscriber by IMSI or
// MSISDN.
func (h HSSDirectory) Lookup(ctx context.Context, key string) (string, string, bool, error) {
	if key == "" || strings.ContainsAny(key, "/?#") {
		return "", "", false, nil
	}
	path := "/ims_subscriber/ims_subscriber_msisdn/"
	if digits15.MatchString(key) {
		path = "/ims_subscriber/ims_subscriber_imsi/"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(h.Base, "/")+path+url.PathEscape(key), nil)
	if err != nil {
		return "", "", false, err
	}
	if h.Key != "" {
		req.Header.Set("Provisioning-Key", h.Key)
	}
	c := h.Client
	if c == nil {
		c = &http.Client{Timeout: 3 * time.Second}
	}
	res, err := c.Do(req)
	if err != nil {
		return "", "", false, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return "", "", false, nil
	}
	if res.StatusCode != http.StatusOK {
		return "", "", false, fmt.Errorf("pyHSS answered %s", res.Status)
	}
	var v struct {
		IMSI   string `json:"imsi"`
		MSISDN string `json:"msisdn"`
	}
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		return "", "", false, err
	}
	if !digits15.MatchString(v.IMSI) {
		return "", "", false, nil
	}
	return v.IMSI, store.Key(v.MSISDN), true, nil
}

// Run opens the database, migrates it and serves until ctx ends.
func Run(ctx context.Context, cfg Config, log *slog.Logger) error {
	var st *store.Store
	var err error
	for i := 0; ; i++ {
		st, err = store.Open(ctx, cfg.Database.Address, cfg.Database.Password)
		if err == nil || i >= 10 || ctx.Err() != nil {
			break
		}
		log.Warn("database not reachable yet", "err", err)
		time.Sleep(3 * time.Second)
	}
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	var dir Directory
	if cfg.Ut.HSS != "" {
		dir = HSSDirectory{Base: cfg.Ut.HSS, Key: cfg.Ut.HSSKey}
	}
	srv := New(cfg, st, dir, log)
	go srv.StatsLoop(ctx, time.Minute)

	errc := make(chan error, 8)
	var servers []*http.Server
	serve := func(addr string, h http.Handler, tlsCfg *tls.Config) {
		hs := &http.Server{Addr: addr, Handler: h, TLSConfig: tlsCfg, ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 120 * time.Second,
			MaxHeaderBytes: 32 << 10}
		servers = append(servers, hs)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			errc <- fmt.Errorf("listen %s: %w", addr, err)
			return
		}
		log.Info("listening", "addr", addr, "tls", tlsCfg != nil)
		go func() {
			var err error
			if tlsCfg != nil {
				err = hs.ServeTLS(ln, "", "")
			} else {
				err = hs.Serve(ln)
			}
			if !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}
	if cfg.Conference.Enabled {
		ctl, ev, err := srv.Conference()
		if err != nil {
			return err
		}
		go ctl.Run(ctx)
		go func() {
			if err := ev.Serve(ctx); err != nil {
				errc <- fmt.Errorf("conference events: %w", err)
			}
		}()
		log.Info("conference focus", "ari", cfg.Conference.ARI, "events", ev.Addr())
	}
	if cfg.Voicemail.Enabled {
		svc, err := srv.Voicemail(st)
		if err != nil {
			return err
		}
		if n := svc.Notifier; n != nil {
			if err := n.Load(ctx); err != nil {
				log.Warn("voicemail: stored MWI subscriptions not loaded", "err", err)
			}
			go func() {
				if err := n.Serve(ctx); err != nil {
					errc <- fmt.Errorf("MWI listener: %w", err)
				}
			}()
		}
		log.Info("voicemail", "pilot", cfg.Voicemail.Pilot, "mwi_sip", cfg.Voicemail.MWI.SIP, "mwi_sms", cfg.Voicemail.MWI.SMS)
	}
	serve(cfg.Control, srv.Control(), nil)
	if cfg.Ut.Enabled {
		for _, l := range cfg.Ut.Listen {
			serve(l, srv.Ut(), nil)
		}
		if len(cfg.Ut.TLSListen) > 0 {
			made, err := EnsureCertificate(cfg.Ut.Cert, cfg.Ut.Key, cfg.Ut.Names, cfg.Ut.TLSListen)
			if err != nil {
				return fmt.Errorf("ut certificate: %w", err)
			}
			if made {
				log.Info("created a self-signed Ut certificate", "cert", cfg.Ut.Cert)
			}
			cert, err := tls.LoadX509KeyPair(cfg.Ut.Cert, cfg.Ut.Key)
			if err != nil {
				return fmt.Errorf("ut certificate: %w", err)
			}
			tc := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
			for _, l := range cfg.Ut.TLSListen {
				serve(l, srv.Ut(), tc)
			}
		}
	}
	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, hs := range servers {
		_ = hs.Shutdown(sctx)
	}
	return err
}
