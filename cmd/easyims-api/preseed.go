package main

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"path/filepath"

	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/owner"
	"github.com/paulmataruso/easyims/internal/tlsutil"
)

// preseedFile is where the installer leaves the owner preseed (claim at
// birth): in the state directory, because the API runs unprivileged and must
// be able to shred it (it cannot write /etc).
func preseedFile(cfg appconfig.Config) string { return filepath.Join(cfg.StateDir, "owner-preseed.json") }

// takeOwnerPreseed turns the installer's owner preseed into the owner offer,
// bound to the certificate this start serves, and shreds the file whatever
// the outcome. No preseed: nothing happens.
func takeOwnerPreseed(ctx context.Context, cfg appconfig.Config, svc *owner.Service, tls *tlsutil.Store, log *slog.Logger) {
	if svc == nil || tls == nil {
		return
	}
	host, port, err := net.SplitHostPort(cfg.HTTP.Listen)
	if err != nil {
		return
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return
	}
	pn, err := net.LookupPort("tcp", port)
	if err != nil {
		return
	}
	ci, err := tls.Info()
	if err != nil {
		log.Warn("owner preseed: the certificate is not readable", "err", err)
		return
	}
	taken, err := svc.TakePreseed(ctx, preseedFile(cfg), nil, netip.AddrPortFrom(ip.Unmap(), uint16(pn)), ci.Fingerprint)
	switch {
	case err != nil:
		log.Error("owner preseed refused (it was shredded): the manager makes a new one", "err", err)
	case taken:
		log.Info("owner preseed taken: EasyManager can claim this node with its secret")
	}
}
