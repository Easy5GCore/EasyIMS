// Command easyimsctl is the local recovery and maintenance tool. It talks
// to the management database directly and is meant for root on the
// appliance (for example when every administrator is locked out).
package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/owner"
	"github.com/paulmataruso/easyims/internal/secrets"
	"github.com/paulmataruso/easyims/internal/settingsver"
	"github.com/paulmataruso/easyims/internal/version"
)

const usage = `easyimsctl: EasyIMS local maintenance

Usage:
  easyimsctl [-config FILE] <command> [args]

Commands:
  version                         print the version
  migrate                         apply database migrations
  db-status                       show the schema version
  user list                       list users
  user create USER [ROLE...]      create a user (password prompted; default role admin)
  user reset-password USER        set a new password (ends the user's sessions)
  user unlock USER                clear a lockout and re-enable the account
  user disable-mfa USER           remove two-factor sign-in (authenticator app and passkeys)
  owner status                    show whether EasyManager owns this node
  owner code [--json] [--address IP[:PORT]]
                                  make an owner code for EasyManager (the break-glass way to
                                  claim this node; --json for a guest agent: code, address,
                                  fingerprint, expires)
  owner release                   end the ownership (the emergency way out; settings stay)
  audit verify                    verify the audit log hash chain
  routing disable                 stop dynamic routing (FRR) now and turn it off in the
                                  saved network settings: the recovery when a routing
                                  change went wrong and the web UI can't be reached
  hostjob run|revert|confirm ID | process | guard | reconcile
                                  root job runner (the release-push upgrade's detached units and the
                                  agent's helpers run it; not for typing by hand)
  kek generate                    print a new random key-encryption key (hex)
  backup create [--include-history] [--passphrase-file FILE | --recipient AGE1KEY]
                                  make a full backup (stored in /var/lib/easyims-backups)
  backup inspect [--passphrase-file FILE | --identity-file FILE] FILE
                                  decrypt a backup, verify every checksum, show what it holds
  backup restore [--passphrase-file FILE | --identity-file FILE] [--confirm-hostname NAME] FILE
                                  restore a full backup (a file, or a stored backup's name)
                                  onto this host, after a safety copy; works on a fresh install
  backup keygen [--output FILE]   make an age key pair for scheduled backups (the public key
                                  goes into the schedule; the identity file opens the backups)
`

func main() {
	cfgPath := flag.String("config", "", "configuration file")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*cfgPath, args); err != nil {
		fmt.Fprintln(os.Stderr, "easyimsctl:", err)
		os.Exit(1)
	}
}

func run(cfgPath string, args []string) error {
	switch args[0] {
	case "version":
		fmt.Println(version.Version, version.Commit)
		return nil
	case "kek":
		if len(args) < 2 || args[1] != "generate" {
			return errors.New("usage: easyimsctl kek generate")
		}
		k, err := secrets.GenerateKEK()
		if err != nil {
			return err
		}
		fmt.Println(k)
		return nil
	case "backup":
		return backupCmd(cfgPath, args[1:])
	case "hostjob":
		return hostjobCmd(cfgPath, args[1:])
	}

	cfg, err := appconfig.Load(cfgPath)
	if err != nil {
		var vErr interface{ Unwrap() []error }
		if !errors.As(err, &vErr) {
			return err
		}
		// Listener validation errors don't matter here.
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	d, err := db.Open(ctx, cfg.Database)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer d.Close()

	switch args[0] {
	case "migrate":
		if err := db.Migrate(ctx, d); err != nil {
			return err
		}
		cur, latest, err := db.Status(ctx, d)
		if err != nil {
			return err
		}
		fmt.Printf("schema at version %d (latest %d)\n", cur, latest)
		return nil
	case "db-status":
		cur, latest, err := db.Status(ctx, d)
		if err != nil {
			return err
		}
		fmt.Printf("schema at version %d (latest %d)\n", cur, latest)
		return nil
	case "audit":
		if len(args) < 2 || args[1] != "verify" {
			return errors.New("usage: easyimsctl audit verify")
		}
		res, err := audit.New(d).Verify(ctx)
		if err != nil {
			return err
		}
		if res.OK {
			fmt.Printf("audit chain intact (%d records)\n", res.Checked)
			return nil
		}
		return fmt.Errorf("audit chain broken at record %d: %s", res.BrokenAt, res.Reason)
	case "user":
		return userCmd(ctx, cfg, d, args[1:])
	case "owner":
		return ownerCmd(ctx, cfg, d, args[1:])
	case "routing":
		if len(args) < 2 || args[1] != "disable" {
			return errors.New("usage: easyimsctl routing disable")
		}
		return routingDisable(ctx, cfg, d)
	}
	flag.Usage()
	return fmt.Errorf("unknown command %q", args[0])
}

func userCmd(ctx context.Context, cfg appconfig.Config, d *sql.DB, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: easyimsctl user <list|create|reset-password|unlock|disable-mfa>")
	}
	kek, err := secrets.LoadKEK(cfg.Secrets.KEKCredential, cfg.Secrets.KEKFile)
	if err != nil {
		return fmt.Errorf("load key-encryption key: %w", err)
	}
	box, err := secrets.New(kek)
	if err != nil {
		return err
	}
	svc := auth.NewService(d, box, cfg.Auth)
	if err := svc.SeedBuiltinRoles(ctx); err != nil {
		return err
	}
	al := audit.New(d)
	actor := audit.Actor{Type: "system", Name: "easyimsctl"}
	find := func(name string) (*auth.User, error) {
		us, err := svc.ListUsers(ctx)
		if err != nil {
			return nil, err
		}
		for i := range us {
			if strings.EqualFold(us[i].Username, name) {
				return &us[i], nil
			}
		}
		return nil, fmt.Errorf("no user %q", name)
	}
	switch args[0] {
	case "list":
		us, err := svc.ListUsers(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tUSERNAME\tROLES\tAPP CODE\tPASSKEYS\tDISABLED\tLAST LOGIN")
		for _, u := range us {
			last := "-"
			if u.LastLoginAt != nil {
				last = u.LastLoginAt.Local().Format(time.DateTime)
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%v\t%d\t%v\t%s\n", u.ID, u.Username, strings.Join(u.Roles, ","), u.TOTPEnabled, u.Passkeys, u.Disabled, last)
		}
		return tw.Flush()
	case "create":
		if len(args) < 2 {
			return errors.New("usage: easyimsctl user create USER [ROLE...]")
		}
		roles := args[2:]
		if len(roles) == 0 {
			roles = []string{"admin"}
		}
		pw, err := promptPassword()
		if err != nil {
			return err
		}
		u, err := svc.CreateUser(ctx, args[1], "", pw, roles)
		if err != nil {
			return err
		}
		_ = al.Write(ctx, audit.Entry{Actor: actor, Action: "user.create", TargetType: "user", TargetID: u.Username, Details: map[string]any{"roles": roles}})
		fmt.Printf("created %s\n", u.Username)
		return nil
	case "reset-password":
		if len(args) < 2 {
			return errors.New("usage: easyimsctl user reset-password USER")
		}
		u, err := find(args[1])
		if err != nil {
			return err
		}
		pw, err := promptPassword()
		if err != nil {
			return err
		}
		if err := svc.SetPassword(ctx, u.ID, pw, nil); err != nil {
			return err
		}
		_ = al.Write(ctx, audit.Entry{Actor: actor, Action: "user.password_reset", TargetType: "user", TargetID: u.Username})
		fmt.Printf("password set for %s; their sessions were ended\n", u.Username)
		return nil
	case "unlock":
		if len(args) < 2 {
			return errors.New("usage: easyimsctl user unlock USER")
		}
		u, err := find(args[1])
		if err != nil {
			return err
		}
		f := false
		if _, err := svc.UpdateUser(ctx, u.ID, auth.UserUpdate{Unlock: true, Disabled: &f}); err != nil {
			return err
		}
		_ = al.Write(ctx, audit.Entry{Actor: actor, Action: "user.unlock", TargetType: "user", TargetID: u.Username})
		fmt.Printf("%s unlocked and enabled\n", u.Username)
		return nil
	case "disable-mfa":
		if len(args) < 2 {
			return errors.New("usage: easyimsctl user disable-mfa USER")
		}
		u, err := find(args[1])
		if err != nil {
			return err
		}
		if err := svc.ResetMFA(ctx, u.ID); err != nil {
			return err
		}
		_ = al.Write(ctx, audit.Entry{Actor: actor, Action: "auth.mfa_reset", TargetType: "user", TargetID: u.Username})
		fmt.Printf("two-factor sign-in removed for %s (authenticator app and passkeys); their sessions were ended\n", u.Username)
		return nil
	}
	return fmt.Errorf("unknown user command %q", args[0])
}

func promptPassword() (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		// Non-interactive: read one line from stdin.
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", errors.New("no password on stdin")
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprint(os.Stderr, "New password: ")
	a, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "Repeat: ")
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		return "", errors.New("passwords don't match")
	}
	if err := auth.CheckPolicy(string(a)); err != nil {
		return "", err
	}
	return string(a), nil
}

// routingDisable stops FRR through the agent (it refuses while a network
// change awaits confirmation), then turns routing off in the saved model
// with a history version and an audit record.
func routingDisable(ctx context.Context, cfg appconfig.Config, d *sql.DB) error {
	st, err := agentapi.NewClient(cfg.Agent.Socket).RoutingDisable(ctx)
	if err != nil {
		return fmt.Errorf("agent: %w", err)
	}
	fmt.Println("FRR stopped and disabled; the routing firewall rules are removed.")
	if st.Installed {
		fmt.Println("FRR's files are back to what the package installed (EasyIMS's versions stay in the network history).")
	}
	res, err := network.TurnRoutingOffInModel(ctx, d)
	if err != nil {
		return fmt.Errorf("FRR is stopped, but the saved network settings could not be changed: %w", err)
	}
	actor := audit.Actor{Type: "system", Name: "easyimsctl"}
	if u := os.Getenv("SUDO_USER"); u != "" {
		actor.Name = "easyimsctl (" + u + ")"
	}
	changed := res.Before != nil && res.Before.Routing != nil
	if changed {
		summary := "dynamic routing turned off by easyimsctl routing disable"
		if _, err := settingsver.New(d).Record(ctx, settingsver.KindNetwork, *res.Before, *res.After, settingsver.SourceApply, actor, summary); err != nil {
			fmt.Fprintln(os.Stderr, "warning: network history not recorded:", err)
		}
		fmt.Println("Dynamic routing is now off in the saved network settings.")
		for _, p := range res.Pools {
			fmt.Printf("UE pool %s was learned; it is a static route to its packet core again from the next network change.\n", p)
		}
	} else {
		fmt.Println("Dynamic routing was already off in the saved network settings.")
	}
	return audit.New(d).Write(ctx, audit.Entry{Actor: actor, Action: "network.routing.disable", TargetType: "network", TargetID: "routing",
		Details: map[string]any{"model_changed": changed, "pools_now_static": res.Pools}})
}

// ownerCmd is the local way to see and end the ownership by EasyManager.
func ownerCmd(ctx context.Context, cfg appconfig.Config, d *sql.DB, args []string) error {
	if len(args) > 0 && args[0] == "code" {
		return ownerCodeCmd(ctx, cfg, d, args, os.Stdout)
	}
	if len(args) == 0 || (args[0] != "status" && args[0] != "release") {
		return errors.New("usage: easyimsctl owner <status|code|release>")
	}
	kek, err := secrets.LoadKEK(cfg.Secrets.KEKCredential, cfg.Secrets.KEKFile)
	if err != nil {
		return fmt.Errorf("load key-encryption key: %w", err)
	}
	box, err := secrets.New(kek)
	if err != nil {
		return err
	}
	svc := owner.New(owner.Options{DB: d, Box: box, Accounts: auth.NewService(d, box, cfg.Auth), Audit: audit.New(d), Version: version.Version})
	rec, err := svc.Current(ctx)
	if err != nil {
		return err
	}
	if rec == nil {
		fmt.Println("this node has no owner")
		return nil
	}
	if args[0] == "status" {
		fmt.Printf("owned by EasyManager %q (%s), claimed %s from %s\n", rec.Name, rec.ManagerURL(), rec.ClaimedAt.Local().Format(time.DateTime), rec.ClaimedFrom)
		return nil
	}
	if _, err := svc.Release(ctx, "cli", audit.Actor{Type: "system", Name: "easyimsctl"}); err != nil {
		return err
	}
	fmt.Printf("released from EasyManager %q: this node runs standalone, every setting stays\n", rec.Name)
	return nil
}
