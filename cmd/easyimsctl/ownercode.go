package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/owner"
	"github.com/paulmataruso/easyims/internal/secrets"
	"github.com/paulmataruso/easyims/internal/tlsutil"
	"github.com/paulmataruso/easyims/internal/version"
)

// ownerCodeCmd is the local, root-only way to make an owner code: the break-glass
// path (and the one a hypervisor's guest agent runs) when EasyManager has no
// other way to claim this node.
func ownerCodeCmd(ctx context.Context, cfg appconfig.Config, d *sql.DB, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "code" {
		return errors.New("usage: easyimsctl owner code [--json] [--address IP[:PORT]]")
	}
	var asJSON bool
	var given string
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--address":
			if i+1 >= len(args) {
				return errors.New("--address needs an IP address")
			}
			i++
			given = args[i]
		default:
			return fmt.Errorf("unknown option %q", args[i])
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
	svc := owner.New(owner.Options{DB: d, Box: box, Audit: audit.New(d), Version: version.Version})
	nc, err := makeLocalCode(ctx, cfg, svc, given)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(codeJSON{Code: nc.Code, Address: nc.Info.Address, Fingerprint: nc.Info.Fingerprint, Expires: nc.Info.ExpiresAt})
	}
	fmt.Fprintf(out, "Owner code (valid until %s, one use):\n%s\n", nc.Info.ExpiresAt.Local().Format(time.DateTime), nc.Code)
	return nil
}

type codeJSON struct {
	Code        string    `json:"code"`
	Address     string    `json:"address"`
	Fingerprint string    `json:"fingerprint"`
	Expires     time.Time `json:"expires"`
}

// makeLocalCode names this node's configured listen address (or the one
// given) and the certificate it serves.
func makeLocalCode(ctx context.Context, cfg appconfig.Config, svc *owner.Service, given string) (*owner.NewCode, error) {
	ap, err := netip.ParseAddrPort(cfg.HTTP.Listen)
	if err != nil {
		return nil, fmt.Errorf("the web UI's listen address %q is not an address and port: %w", cfg.HTTP.Listen, err)
	}
	if given != "" {
		if a, perr := netip.ParseAddrPort(given); perr == nil {
			ap = a
		} else if a, perr := netip.ParseAddr(strings.Trim(given, "[]")); perr == nil {
			ap = netip.AddrPortFrom(a, ap.Port())
		} else {
			return nil, fmt.Errorf("%q is no IP address", given)
		}
	}
	store, err := tlsutil.NewStore(cfg.HTTP.TLSCert, cfg.HTTP.TLSKey)
	if err != nil {
		return nil, fmt.Errorf("the HTTPS certificate is not readable (is the API installed and started once?): %w", err)
	}
	ci, err := store.Info()
	if err != nil {
		return nil, err
	}
	actor := audit.Actor{Type: "system", Name: "easyimsctl"}
	if u := os.Getenv("SUDO_USER"); u != "" {
		actor.Name += " (" + u + ")"
	}
	return svc.MakeCode(ctx, ap, ci.Fingerprint, actor)
}
