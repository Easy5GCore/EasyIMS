package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/listenfollow"
	"github.com/paulmataruso/easyims/internal/tlsutil"
)

// listenSettle is how long a committed change of the listen address must have
// stood before the API restarts to read it (the confirm's own answer goes out
// first, and EasyManager's follow-up calls on the new address).
const listenSettle = 20 * time.Second

// currentListen is the address the API serves on now: the follow state's last
// address (the new one during a confirm window and after it), else the
// configured one.
func currentListen(cfg appconfig.Config) string {
	w := listenfollow.Wanted(stateDirOf(cfg), cfg.HTTP.Listen)
	return w[len(w)-1]
}

// watchListen calls onChange once when the listen address the follow state
// settled on is not the one this process was configured with (a confirmed
// change moved it, or a revert after a restart inside the window put the old
// one back): the listeners already follow, the UI certificate is signed again for the new
// address first (same key), and the restart makes everything that reads http.listen (HA endpoint record, links, the owner's node record) read
// the new one.
func watchListen(ctx context.Context, log *slog.Logger, cfg appconfig.Config, tlsStore *tlsutil.Store, onChange func()) {
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			st, ok := listenfollow.Read(stateDirOf(cfg))
			if !ok || len(st.Addresses) != 1 || st.Addresses[0] == cfg.HTTP.Listen {
				continue
			}
			if fi, err := os.Stat(listenfollow.Path(stateDirOf(cfg))); err != nil || time.Since(fi.ModTime()) < listenSettle {
				continue
			}
			log.Info("the listen address changed: restarting to use it", "from", cfg.HTTP.Listen, "to", st.Addresses[0])
			followCertificate(log, tlsStore, cfg.HTTP.Listen, st.Addresses[0])
			onChange()
			return
		}
	}()
}

// followCertificate signs the self-signed or appliance-CA UI certificate again for the new listen address, with the
// same key (the SPKI pins stay valid); the old address leaves the names unless this host still holds it. The store
// serves the new certificate at once, so no restart is needed for it (the listen change restarts the API anyway).
// An uploaded certificate is left alone. A failure is logged and does not hold the restart back.
func followCertificate(log *slog.Logger, store *tlsutil.Store, from, to string) {
	if store == nil {
		return
	}
	add, drop := tlsutil.ListenChange(from, to, tlsutil.HostHolds)
	notes, err := store.FollowAddress(add, drop)
	for _, n := range notes {
		log.Info(n)
	}
	if err != nil {
		log.Warn("the UI certificate was not signed again for the new address", "err", err)
	}
}
