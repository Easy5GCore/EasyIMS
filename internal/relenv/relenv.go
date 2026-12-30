// Package relenv builds the release-push upgrade's Env for EasyIMS: its
// paths, how the installed version is read, the safety backup and the health
// gate. The agent, easyimsctl (the detached units) and the API all use it.
package relenv

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/diag"
	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/diagenv"
	"github.com/paulmataruso/easyims/internal/mmtelnode"
	"github.com/paulmataruso/easyims/internal/osnode"
	"github.com/paulmataruso/easyims/internal/relnode"

	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

// Product constants.
const (
	Product = "easyims"
	Ctl     = "/usr/bin/easyimsctl"
	// AgentBinary is asked for the installed version ("<version> <commit>").
	AgentBinary = "/usr/bin/easyims-agent"
	KeysDir     = "/etc/easyims/release-keys.d"
)

// New returns the Env for a configuration.
func New(cfg appconfig.Config) relnode.Env {
	state := cfg.StateDir
	if state == "" {
		state = "/var/lib/easyims"
	}
	e := relnode.Env{Product: Product, Ctl: Ctl, StateDir: state, KeysDir: KeysDir}
	e.InstalledVersion = installedVersion
	e.SafetyBackup = func(ctx context.Context, c *hostjob.Call) (string, error) {
		return safetyBackup(ctx, c, agentapi.NewClient(cfg.Agent.Socket), filepath.Join(state, "release-safety"))
	}
	e.Health = func(ctx context.Context) error { return waitHealthy(ctx, cfg.HTTP.Listen, cfg.HTTP.Insecure) }
	return e
}

// installedVersion runs the installed agent binary (the process that asks may
// be the old one).
func installedVersion(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, AgentBinary, "-version").Output()
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(out))
	if len(f) == 0 {
		return "", fmt.Errorf("%s -version printed nothing", AgentBinary)
	}
	return f[0], nil
}

// safetyBackup makes a full backup through the agent, with a random
// passphrase kept in a root-only file next to it (the backup never leaves the
// host; the file is how an operator restores it by hand).
func safetyBackup(ctx context.Context, c *hostjob.Call, cl *agentapi.Client, passDir string) (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	pass := hex.EncodeToString(raw)
	if err := os.MkdirAll(passDir, 0o700); err != nil {
		return "", err
	}
	info, err := cl.CreateBackup(ctx, agentapi.BackupCreateRequest{Passphrase: pass, IncludeHistory: true, CreatedBy: "release-upgrade"},
		func(p agentapi.BackupProgress) {
			if p.Message != "" {
				c.Logf("backup: %s", p.Message)
			}
		})
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(passDir, info.Name+".passphrase"), []byte(pass+"\n"), 0o600); err != nil {
		return info.Name, fmt.Errorf("the backup %s was made but its passphrase could not be kept: %w", info.Name, err)
	}
	return info.Name, nil
}

// waitHealthy polls the API's public role endpoint (served in both modes, no
// sign-in) until it answers 200, for up to three minutes.
func waitHealthy(ctx context.Context, listen string, plain bool) error {
	scheme := "https"
	if plain {
		scheme = "http"
	}
	if listen == "" {
		return nil
	}
	cl := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec // the node's own address, a liveness check
	deadline := time.Now().Add(3 * time.Minute)
	var last error
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+listen+"/api/v1/ha/role", nil)
		if err != nil {
			return err
		}
		resp, err := cl.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			last = fmt.Errorf("the API answered %s", resp.Status)
		} else {
			last = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return fmt.Errorf("the API did not come up within three minutes: %v", last)
}

// ServiceUser is the account the API runs as; its job requests are accepted.
const ServiceUser = "easyims"

// Executor is the root side of the hostjobs for this node: the agent sweeps
// with it and "easyimsctl hostjob" runs the detached units with it.
func Executor(cfg appconfig.Config) *hostjob.Executor {
	env := New(cfg)
	var uids []int
	gid := -1
	if u, err := user.Lookup(ServiceUser); err == nil {
		if n, err := strconv.Atoi(u.Uid); err == nil {
			uids = append(uids, n)
		}
		if g, err := strconv.Atoi(u.Gid); err == nil {
			gid = g
		}
	}
	reg := env.NewRegistry()
	if err := OSNode(cfg).Register(reg); err != nil {
		panic(err) // a programming error: the kinds are static
	}
	if err := MMTel(cfg).Register(reg); err != nil {
		panic(err)
	}
	if err := diag.Register(reg, diagenv.New(cfg, gid)); err != nil {
		panic(err)
	}
	return env.Executor(reg, uids)
}

// MMTel returns the Env of the MMTel Server component (the installer, the builds, the jobs).
func MMTel(cfg appconfig.Config) mmtelnode.Env {
	state := cfg.StateDir
	if state == "" {
		state = "/var/lib/easyims"
	}
	return mmtelnode.Env{Product: Product, Ctl: Ctl, StateDir: state}
}

// Diag returns the diagnostics' Config (units, files, redactor); gid is the API user's group, who
// reads the captures and bundles.
func Diag(cfg appconfig.Config, gid int) *diag.Config { return diagenv.New(cfg, gid) }

// SysctlFile is the operator's kernel parameter file; it loads after the
// product's own settings.
const SysctlFile = "/etc/sysctl.d/95-easyims-operator.conf"

// Held are the packages the product pins: an unplanned update of them would
// break the IMS (the SIP proxies, the media relay, the PSTN gateway, the
// database) or the routing daemon.
var Held = []string{"kamailio*", "rtpengine*", "asterisk*", "mariadb-server", "frr", "frr-pythontools", "bind9"}

// OSNode returns the Env of the OS settings (swap, sysctl, SSH access,
// storage, the update run, shutdown).
func OSNode(cfg appconfig.Config) osnode.Env {
	state := cfg.StateDir
	if state == "" {
		state = "/var/lib/easyims"
	}
	return osnode.Env{Product: Product, StateDir: state, Held: Held, SysctlFile: SysctlFile,
		MgmtAddr: func() netip.Addr {
			host, _, err := net.SplitHostPort(cfg.HTTP.Listen)
			if err != nil {
				return netip.Addr{}
			}
			a, _ := netip.ParseAddr(host)
			return a
		}}
}

// PrepareDirs creates the hostjob directory (0770 root:<gid>) and the releases
// directory (0755 root). Run by the agent at start.
func PrepareDirs(env relnode.Env, gid int) error {
	if err := os.MkdirAll(env.JobsDir(), 0o770); err != nil {
		return err
	}
	if gid >= 0 {
		if err := os.Chown(env.JobsDir(), 0, gid); err != nil {
			return err
		}
	}
	if err := os.Chmod(env.JobsDir(), 0o770); err != nil {
		return err
	}
	return os.MkdirAll(env.ReleasesDir(), 0o755)
}
