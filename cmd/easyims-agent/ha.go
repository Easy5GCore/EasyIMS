package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/user"
	"strconv"
	"sync"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hadb"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/agent"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/backup"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/hafiles"
	"github.com/paulmataruso/easyims/internal/hanet"
	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
	"github.com/paulmataruso/easyims/internal/logging"
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/secrets"
	"github.com/paulmataruso/easyims/internal/secretstore"
	"github.com/paulmataruso/easyims/internal/version"
)

// haCommand is `easyims-agent ha`: with no subcommand it runs the
// high-availability controller (easyims-ha.service; a host without a
// node identity is a single node and it exits at once); the subcommands
// pair the nodes (haPairCommand).
func haCommand(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		return haPairCommand(ctx, args[0], args[1:])
	}
	return haRun(ctx, args)
}

// haRun runs the controller.
func haRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("ha", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "configuration file (log, database and secret settings)")
	nodePath := fs.String("node", hanode.Path, "node identity file")
	keyPath := fs.String("key", ha.PairKeyFile, "pair key file")
	serviceUser := fs.String("user", "easyims", "the user easyims-api runs as; it may use the control socket")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := appconfig.Load(*cfgPath)
	if err != nil {
		cfg = appconfig.Defaults()
	}
	log := logging.New(logging.Options{Level: logging.ParseLevel(cfg.Log.Level), JSON: cfg.Log.JSON})

	node, err := hanode.Load(*nodePath)
	if errors.Is(err, hanode.ErrNotPaired) {
		log.Info("single node (no node identity): the HA controller has nothing to do", "file", *nodePath)
		return nil
	}
	if err != nil {
		return fmt.Errorf("node identity: %w", err)
	}
	key, err := ha.LoadPairKey(*keyPath)
	if err != nil {
		return fmt.Errorf("pair key: %w", err)
	}

	// The network and services part renders the role's frr.conf and
	// floating addresses from the replicated network configuration (the
	// same renderer as a deployment) and applies FRR through the agent's
	// own path; the data part drives MariaDB (every IMS database: the
	// binary log replicates the whole server). The files outside MariaDB
	// (voicemail, the SQLite stores) follow over the pair link: served
	// while this node is active, fetched every 30 s while it is not, and
	// never while it is becoming active (hafiles.Network pauses them).
	src := &roleSource{cfg: cfg}
	defer src.close()
	files := hafiles.New(node, key, log)
	go files.Serve(ctx)
	go files.Run(ctx)
	network := hafiles.Network{Network: hanet.New(node, src, agent.FRRApplier{}, hanet.WithLogger(log)), Files: files}
	data := hadb.New(node, hadb.Deps{Log: log})
	defer data.Close()
	actions, err := ha.NewActions(network, data)
	if err != nil {
		return err
	}

	gid := -1
	var uids []uint32
	if u, err := user.Lookup(*serviceUser); err == nil {
		if n, err := strconv.ParseUint(u.Uid, 10, 32); err == nil {
			uids = append(uids, uint32(n))
		}
		if g, err := strconv.Atoi(u.Gid); err == nil {
			gid = g
		}
	} else {
		log.Warn("service user not found; only root may use the control socket", "user", *serviceUser)
	}
	ctl, err := ha.New(ha.Config{
		Node:        node,
		Key:         key,
		Actions:     actions,
		Log:         log,
		SocketGID:   gid,
		AllowedUIDs: uids,
	})
	if err != nil {
		return err
	}
	log.Info("starting the HA controller", "version", version.Version, "node", string(node.ID), "peer", string(node.Peer.ID))
	return ctl.Run(ctx)
}

// roleSource is the network service the controller renders a role with. It
// connects on first use (and keeps trying on later calls): the controller
// starts and keeps its heartbeats while MariaDB is down; only applying a
// role needs the replicated configuration. As root it connects as
// MariaDB's root over the socket; the secret store's key is unsealed from
// the installer's credential.
type roleSource struct {
	cfg appconfig.Config

	mu  sync.Mutex
	db  *sql.DB
	svc *network.Service
}

var _ hanet.Source = (*roleSource)(nil)

func (s *roleSource) RoleFiles(ctx context.Context, h network.HA) (network.RoleFiles, error) {
	svc, err := s.service(ctx)
	if err != nil {
		return network.RoleFiles{}, err
	}
	return svc.RoleFiles(ctx, h)
}

func (s *roleSource) service(ctx context.Context) (*network.Service, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.svc != nil {
		return s.svc, nil
	}
	kek, err := loadKEK(ctx, s.cfg)
	if err != nil {
		return nil, fmt.Errorf("the key-encryption key: %w", err)
	}
	box, err := secrets.New(kek)
	clear(kek)
	if err != nil {
		return nil, err
	}
	dbc := s.cfg.Database
	if dbc.Socket != "" {
		dbc.User, dbc.Password = "root", "" // root over the socket (unix_socket)
	}
	d, err := db.Open(ctx, dbc)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	svc := network.NewService(d, nil, nil, nil)
	svc.SetSecrets(secretstore.New(d, box))
	svc.SetFRRExporterPort(func(context.Context) int { return network.DefaultFRRExporterPort })
	s.db, s.svc = d, svc
	return svc, nil
}

func (s *roleSource) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		_ = s.db.Close()
	}
}

// loadKEK reads the key-encryption key: from the unit's credentials when it
// has them, else by unsealing the installer's credential (root).
func loadKEK(ctx context.Context, cfg appconfig.Config) ([]byte, error) {
	if k, err := secrets.LoadKEK(cfg.Secrets.KEKCredential, cfg.Secrets.KEKFile); err == nil {
		return k, nil
	}
	raw, err := kekStore(cfg).Read(ctx)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	return secrets.ParseKEK(raw)
}

// kekStore is the sealed key-encryption key of this host.
func kekStore(cfg appconfig.Config) backup.SystemdCreds {
	name := cfg.Secrets.KEKCredential
	if name == "" {
		name = "easyims-kek"
	}
	k := backup.SystemdCreds{Name: name, Path: backup.DefaultKEKPath}
	if cfg.Secrets.KEKFile != "" {
		if _, err := os.Stat(backup.DefaultKEKPath); err != nil {
			k.File = cfg.Secrets.KEKFile
		}
	}
	return k
}

// The product's secret store is what hadb accepts as its optional store.
var _ hadb.SecretStore = (*secretstore.Store)(nil)
