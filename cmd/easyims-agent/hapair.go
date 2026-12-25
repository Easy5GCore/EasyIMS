package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hadb"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/hapair"
	"github.com/paulmataruso/easyims/internal/logging"
	"github.com/paulmataruso/easyims/internal/network"
)

const haUsage = `easyims-agent ha: high availability (run as root)

  easyims-agent ha                 run the HA controller (easyims-ha.service)
  easyims-agent ha keygen          make this node's WireGuard key; print the public key
  easyims-agent ha init  ...       write this node's identity (node.yaml) and WireGuard key
                                       (flags, or --bundle F on node b)
  easyims-agent ha adopt ...       convert this live single node into node a of a pair
                                       (--upstream-rid: the router ID of the pair's upstream router)
  easyims-agent ha bundle --out F  (node a) write the pair bundle for node b (0600)
  easyims-agent ha join --bundle F (node b, freshly installed) join the pair as the standby
  easyims-agent ha render          (standby) render this node's files from the replicated data
  easyims-agent ha status          show the controller's status
  easyims-agent ha set-upstream --upstream-rid R
                                       change the pair's upstream router (run on both nodes)
  easyims-agent ha promote --force [--override-routing --confirm "override routing"]
                                       make this node active now, past the eligibility checks
                                       (never past X: another holder, unless --override-routing)
  easyims-agent ha release --force make this active node give up its role now (no
                                       successor needed; the service stops when none takes over)
  easyims-agent ha reseed          re-seed the standby: it archives its data, then the
                                       active node rebuilds it (run on either node)
  easyims-agent ha archives        list what this node set aside: the data archives taken
                                       before re-seeds, and the identity and keys a dissolve
                                       or a leave took off it
  easyims-agent ha transit-bfd --enable|--disable
                                       OSPF BFD on this node's transit interface (both nodes)
  easyims-agent ha replace --peer-wireguard-key KEY [--peer-hostname H]
                                       (active node, peer gone) prepare for the replacement of
                                       the failed peer; then ha bundle here and ha join there
  easyims-agent ha rekey [--node both|this|peer] [--yes]
                                       rotate the pair link's WireGuard keys on a running pair
                                       (either node): new keys are made and staged on both,
                                       exchanged over the management network (proved with the
                                       pair key), then both switch together; ha0 is down for
                                       about 2 to 5 s while the management heartbeat keeps the
                                       pair up. The old keys are put back if the other node
                                       does not confirm the new link. Default: both nodes
  easyims-agent ha dissolve        (active node, peer gone) turn this node back into a
                                       single node that keeps serving
  easyims-agent ha leave [--force] [--yes]
                                       (a node that is not active) take this node out of its
                                       pair: after the other node dissolved the pair or
                                       replaced this node; --force when the other node is
                                       silent or reports this node lost (then Replace this
                                       node from it). Serves nothing afterwards; offers a
                                       join code again

Pairing commands, replace, rekey, dissolve, leave and transit-bfd take --dry-run: they change
nothing and print every step.
promote and release are root's, audited in the controller's log.
Order: ha keygen on node b; ha adopt on node a (with node b's public key);
ha bundle on node a; copy the bundle to node b (scp); ha join on node b.
`

// haPairCommand runs a pairing subcommand.
func haPairCommand(ctx context.Context, sub string, args []string) error {
	switch sub {
	case "status":
		return haStatus(ctx)
	case "help", "-h", "--help":
		fmt.Print(haUsage)
		return nil
	case "promote", "release":
		return haForce(ctx, sub, args)
	case "reseed":
		return haReseed(ctx, args)
	case "archives":
		return haArchives(args)
	}
	fs := flag.NewFlagSet("ha "+sub, flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "change nothing; print every step")
	cfgPath := fs.String("config", "", "configuration file")
	var id idFlags
	var out, bundlePath, upstream, peerKey, peerHost, rekeyNode string
	var yes, replace, enable, disable, force bool
	switch sub {
	case "keygen", "render":
	case "init", "adopt":
		id.register(fs, sub == "adopt")
		if sub == "init" {
			fs.BoolVar(&replace, "replace", false, "replace an existing, different node identity")
			fs.StringVar(&bundlePath, "bundle", "", "take node b's identity from the pair bundle instead of the flags")
		}
		if sub == "adopt" {
			fs.BoolVar(&yes, "yes", false, "adopt: convert without asking (the node keeps serving)")
			fs.StringVar(&upstream, "upstream-rid", "", "the router ID of the pair's upstream router (both nodes attach to it; the walk must reach it)")
		}
	case "set-upstream":
		fs.StringVar(&upstream, "upstream-rid", "", "the router ID of the pair's upstream router")
	case "bundle":
		fs.StringVar(&out, "out", "", "the bundle file to write (0600), e.g. /root/easyims-ha-bundle.yaml")
	case "join":
		fs.StringVar(&bundlePath, "bundle", "", "the pair bundle made on node a (ha bundle)")
		fs.BoolVar(&replace, "replace", false, "replace an existing, different node identity")
	case "dissolve":
		fs.BoolVar(&yes, "yes", false, "dissolve without asking (the node keeps serving as a single node)")
	case "leave":
		fs.BoolVar(&yes, "yes", false, "leave without asking")
		fs.BoolVar(&force, "force", false, "leave although the peer is silent, or reports this node lost (this node is the failed one); never while the peer still hears it")
	case "rekey":
		fs.StringVar(&rekeyNode, "node", hapair.RekeyBoth, "whose key is replaced: both (default), this (the node this runs on) or peer (the other node)")
		fs.BoolVar(&yes, "yes", false, "rotate without asking (ha0 is down for a few seconds; the pair stays up on the management heartbeat)")
	case "replace":
		fs.StringVar(&peerKey, "peer-wireguard-key", "", "the replacement node's WireGuard public key (ha keygen on it)")
		fs.StringVar(&peerHost, "peer-hostname", "", "the replacement node's host name (default: the failed node's)")
	case "transit-bfd":
		fs.BoolVar(&enable, "enable", false, "turn OSPF BFD on on this node's transit interface")
		fs.BoolVar(&disable, "disable", false, "turn it off")
	default:
		fmt.Fprint(os.Stderr, haUsage)
		return fmt.Errorf("unknown command ha %s", sub)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("ha %s: unexpected argument %q", sub, fs.Arg(0))
	}
	if os.Geteuid() != 0 && !*dry {
		return errors.New("run as root (sudo)")
	}
	cfg, err := appconfig.Load(*cfgPath)
	if err != nil {
		cfg = appconfig.Defaults()
	}
	log := logging.New(logging.Options{Level: logging.ParseLevel(cfg.Log.Level), JSON: cfg.Log.JSON})
	env := newHAEnv(cfg, log, os.Stdout, *dry)

	switch sub {
	case "keygen":
		_, err := env.Keygen(ctx)
		return err
	case "render":
		return env.Render(ctx)
	case "init":
		var own, peer hapair.Identity
		if bundlePath != "" {
			b, err := hapair.LoadBundle(bundlePath)
			if err != nil {
				return err
			}
			own, peer = b.B, b.A
		} else if own, peer, err = id.identities(); err != nil {
			return err
		}
		_, err = env.Init(ctx, hapair.InitInput{Own: own, Peer: peer, Replace: replace})
		return err
	case "adopt":
		own, peer, err := id.identities()
		if err != nil {
			return err
		}
		if !*dry && !yes {
			if !confirm(fmt.Sprintf("Convert this live node (%s) into node a of a pair? It keeps serving; MariaDB and MongoDB restart once.", own.Management)) {
				return errors.New("cancelled")
			}
		}
		up, err := upstreamFlag(upstream)
		if err != nil {
			return err
		}
		return env.Adopt(ctx, hapair.AdoptInput{Own: own, Peer: peer, Upstream: up})
	case "set-upstream":
		up, err := upstreamFlag(upstream)
		if err != nil {
			return err
		}
		return env.SetUpstream(ctx, up)
	case "bundle":
		if out == "" {
			return errors.New("ha bundle: --out FILE is required")
		}
		return env.MakeBundle(ctx, out)
	case "join":
		if bundlePath == "" {
			return errors.New("ha join: --bundle FILE is required")
		}
		b, err := hapair.LoadBundle(bundlePath)
		if err != nil {
			return err
		}
		return env.Join(ctx, hapair.JoinInput{Bundle: b, Replace: replace})
	case "dissolve":
		if !*dry && !yes {
			if !confirm("Dissolve the pair? This node keeps serving as a single node; the other node must be off or dissolved already.") {
				return errors.New("cancelled")
			}
		}
		return env.Dissolve(ctx)
	case "leave":
		if !*dry && !yes {
			q := "Take this node out of its pair? It stops being the standby and serves nothing until it is paired again."
			if force {
				q = "Force this node out of its pair? The other node is left with no standby and, when it returns, runs alone."
			}
			if !confirm(q) {
				return errors.New("cancelled")
			}
		}
		err := env.Leave(ctx, hapair.LeaveInput{Force: force})
		if !*dry {
			e := audit.Entry{Actor: audit.Actor{Type: "agent", Name: "root (easyims-agent ha leave)"}, Action: "ha.leave", TargetType: "ha",
				Result: audit.ResultSuccess, Details: map[string]any{"force": force, "via": "cli"}}
			if err != nil {
				e.Result, e.Error = audit.ResultFailure, err.Error()
			}
			if aerr := audit.AppendSpool(audit.SpoolPath(cfg.StateDir), time.Now(), e); aerr != nil {
				log.Warn("audit spool", "err", aerr)
			}
			log.Info("audit", "action", e.Action, "result", e.Result, "actor", e.Actor.Name, "error", e.Error)
		}
		return err
	case "rekey":
		if !*dry && !yes {
			if !confirm("Rotate the pair link keys? ha0 is down for a few seconds; the management heartbeat keeps the pair up.") {
				return errors.New("cancelled")
			}
		}
		err := env.Rekey(ctx, hapair.RekeyInput{Scope: rekeyNode})
		if !*dry {
			e := audit.Entry{Actor: audit.Actor{Type: "agent", Name: "root (easyims-agent ha rekey)"}, Action: "ha.rekey", TargetType: "ha",
				Result: audit.ResultSuccess, Details: map[string]any{"node": rekeyNode, "via": "cli"}}
			if err != nil {
				e.Result, e.Error = audit.ResultFailure, err.Error()
			}
			if aerr := audit.AppendSpool(audit.SpoolPath(cfg.StateDir), time.Now(), e); aerr != nil {
				log.Warn("audit spool", "err", aerr)
			}
			log.Info("audit", "action", e.Action, "result", e.Result, "actor", e.Actor.Name, "error", e.Error)
		}
		return err
	case "replace":
		return env.ReplacePeer(ctx, hapair.ReplaceInput{PeerWireGuardKey: strings.TrimSpace(peerKey), PeerHostname: peerHost})
	case "transit-bfd":
		if enable == disable {
			return errors.New("ha transit-bfd: give --enable or --disable")
		}
		return env.SetTransitBFD(ctx, enable)
	}
	return nil
}

// haPairEnv is the pairing commands' environment for the agent daemon (the
// web UI's pairing and HA operations).
func haPairEnv(cfg appconfig.Config, log *slog.Logger) func(out io.Writer, dry bool) *hapair.Env {
	return func(out io.Writer, dry bool) *hapair.Env {
		return newHAEnv(cfg, log, out, dry)
	}
}

// newHAEnv is the host's pairing environment; the peer's web UI is on this
// node's port.
func newHAEnv(cfg appconfig.Config, log *slog.Logger, out io.Writer, dry bool) *hapair.Env {
	env := hapair.NewEnv(out, dry, func(n hanode.Node) hapair.DataSetup { return hadb.New(n, hadb.Deps{Log: log}) }, kekStore(cfg))
	env.PeerRole = hapair.HTTPPeerRole(webPort(cfg))
	env.Peer = hapair.HTTPRekeyPeer(webPort(cfg))
	env.Model = func(ctx context.Context) (*network.Model, error) { return savedModel(ctx, cfg) }
	return env
}

// savedModel reads the confirmed network model (nil: none yet) from the
// database as root over its socket: adopt refuses a model a pair cannot
// serve (hapair.CheckModel).
func savedModel(ctx context.Context, cfg appconfig.Config) (*network.Model, error) {
	dbc := cfg.Database
	if dbc.Socket != "" {
		dbc.User, dbc.Password = "root", "" // root over the socket (unix_socket)
	}
	d, err := db.Open(ctx, dbc)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	defer func() { _ = d.Close() }()
	return network.NewService(d, nil, nil, nil).Saved(ctx)
}

// webPort is the web UI's port from the configuration (8443 by default).
func webPort(cfg appconfig.Config) uint16 {
	if _, p, err := net.SplitHostPort(cfg.HTTP.Listen); err == nil {
		if n, err := strconv.ParseUint(p, 10, 16); err == nil && n > 0 {
			return uint16(n)
		}
	}
	return hapair.DefaultWebPort
}

// haReseed asks the controller for the operator's re-seed of the standby.
func haReseed(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("ha reseed: unexpected argument %q", args[0])
	}
	if os.Geteuid() != 0 {
		return errors.New("run as root (sudo)")
	}
	r, err := hactl.Control{}.Reseed(ctx)
	if err != nil {
		return err
	}
	if !r.Accepted {
		return fmt.Errorf("the controller refused: %s", r.Reason)
	}
	fmt.Printf("accepted: %s\n", orDash(r.Reason))
	return nil
}

// haArchives lists the data archives taken before re-seeds.
func haArchives(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("ha archives: unexpected argument %q", args[0])
	}
	as, err := hapair.ListArchives("")
	if err != nil {
		return err
	}
	if len(as) == 0 {
		fmt.Println("no archive (" + hadb.ArchiveDir + ", " + hapair.DissolvedDir + ", " + hapair.LeftDir + ")")
		return nil
	}
	for _, a := range as {
		fmt.Printf("%s  %-8s  %8.1f MB  %s\n    %s\n", a.At.Format(time.RFC3339), a.Kind, float64(a.Bytes)/1e6, a.Path, orDash(a.Reason))
	}
	return nil
}

func upstreamFlag(v string) (netip.Addr, error) {
	a, err := netip.ParseAddr(strings.TrimSpace(v))
	if err != nil || !a.Is4() {
		return netip.Addr{}, errors.New("--upstream-rid: the IPv4 router ID of the pair's upstream router is required")
	}
	return a, nil
}

// haForce is `ha promote --force` and `ha release --force`: root only,
// through the controller's control socket (which checks the caller is
// root and audits the request).
func haForce(ctx context.Context, kind string, args []string) error {
	fs := flag.NewFlagSet("ha "+kind, flag.ContinueOnError)
	force := fs.Bool("force", false, "required: this bypasses the controller's own decision")
	override := false
	confirmText := ""
	if kind == "promote" {
		fs.BoolVar(&override, "override-routing", false, "also promote while another router holds the floating addresses or this node is not attached (only when an upstream router keeps a dead node attached)")
		fs.StringVar(&confirmText, "confirm", "", `with --override-routing: the words "`+ha.OverrideConfirm+`"`)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("ha %s: unexpected argument %q", kind, fs.Arg(0))
	}
	if !*force {
		return fmt.Errorf("ha %s: --force is required (the controller decides on its own otherwise)", kind)
	}
	if override && confirmText != ha.OverrideConfirm {
		return fmt.Errorf(`ha promote --override-routing: add --confirm "%s"`, ha.OverrideConfirm)
	}
	if os.Geteuid() != 0 {
		return errors.New("run as root (sudo)")
	}
	r, err := hactl.Control{}.Force(ctx, kind, override, confirmText)
	if err != nil {
		return err
	}
	if !r.Accepted {
		return fmt.Errorf("the controller refused: %s", r.Reason)
	}
	fmt.Printf("accepted: %s\n", orDash(r.Reason))
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func confirm(q string) bool {
	fi, err := os.Stdin.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false // not a terminal: --yes is required
	}
	fmt.Printf("%s [y/N] ", q)
	l, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	l = strings.ToLower(strings.TrimSpace(l))
	return l == "y" || l == "yes"
}

// haStatus pretty-prints the controller's status.
func haStatus(ctx context.Context) error {
	c := hactl.Control{}
	if !c.Paired() {
		fmt.Println("single node: no HA pair (" + hanode.Path + " does not exist)")
		return nil
	}
	st, stale, err := c.Status(ctx)
	if err != nil {
		return err
	}
	hapair.PrintStatus(os.Stdout, st, stale, time.Now())
	return nil
}

// idFlags are a node's and its peer's identity.
type idFlags struct {
	node, hostname, peerHostname, peerWG string
	mgmt, transit, loopback, link        string
	pMgmt, pTransit, pLoopback, pLink    string
}

func (f *idFlags) register(fs *flag.FlagSet, adopt bool) {
	def := ""
	if adopt {
		def = "a"
	}
	fs.StringVar(&f.node, "node", def, "this node's id in the pair: a (the node the pair is made from) or b")
	fs.StringVar(&f.hostname, "hostname", "", "this node's host name (default: the system's)")
	fs.StringVar(&f.mgmt, "management", "", "this node's own management address")
	fs.StringVar(&f.transit, "transit", "", "this node's transit address (its OSPF router ID)")
	fs.StringVar(&f.loopback, "loopback", "", "this node's BGP loopback /32 address")
	fs.StringVar(&f.link, "link", "", "this node's address inside the pair link (WireGuard ha0)")
	fs.StringVar(&f.peerHostname, "peer-hostname", "", "the peer's host name")
	fs.StringVar(&f.pMgmt, "peer-management", "", "the peer's management address")
	fs.StringVar(&f.pTransit, "peer-transit", "", "the peer's transit address")
	fs.StringVar(&f.pLoopback, "peer-loopback", "", "the peer's BGP loopback address")
	fs.StringVar(&f.pLink, "peer-link", "", "the peer's pair link address")
	fs.StringVar(&f.peerWG, "peer-wireguard-key", "", "the peer's WireGuard public key (ha keygen on the peer prints it)")
}

func (f *idFlags) identities() (own, peer hapair.Identity, err error) {
	var errs []string
	addr := func(name, v string) netip.Addr {
		a, e := netip.ParseAddr(strings.TrimSpace(v))
		if e != nil || !a.Is4() {
			errs = append(errs, fmt.Sprintf("--%s: an IPv4 address is required", name))
		}
		return a
	}
	host := f.hostname
	if host == "" {
		host, _ = os.Hostname()
	}
	own = hapair.Identity{ID: hanode.ID(f.node), Hostname: host, Management: addr("management", f.mgmt), Transit: addr("transit", f.transit),
		Loopback: addr("loopback", f.loopback), Link: addr("link", f.link)}
	pid := hanode.B
	if own.ID == hanode.B {
		pid = hanode.A
	}
	peer = hapair.Identity{ID: pid, Hostname: f.peerHostname, Management: addr("peer-management", f.pMgmt), Transit: addr("peer-transit", f.pTransit),
		Loopback: addr("peer-loopback", f.pLoopback), Link: addr("peer-link", f.pLink), WireGuardKey: strings.TrimSpace(f.peerWG)}
	if own.ID != hanode.A && own.ID != hanode.B {
		errs = append(errs, "--node: a or b")
	}
	if len(errs) > 0 {
		return own, peer, errors.New(strings.Join(errs, "; "))
	}
	return own, peer, nil
}

// guiPort is the web UI's port from http.listen: the only port the HA
// pairing probe and session connect to on the joining node (443 when the
// listen address has none).
func guiPort(listen string) uint16 {
	_, p, err := net.SplitHostPort(listen)
	if err != nil {
		return 443
	}
	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil || n == 0 {
		return 443
	}
	return uint16(n)
}
