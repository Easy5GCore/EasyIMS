package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/backup"
	"github.com/paulmataruso/easyims/internal/backupfmt"
)

// backupCmd makes, checks and restores full backups. create and restore
// go through easyims-agent (it does the privileged work, one backup or
// restore at a time, as for the web UI); inspect only reads the file.
func backupCmd(cfgPath string, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: easyimsctl backup create|inspect|restore|keygen [flags]")
	}
	sub := args[0]
	fs := flag.NewFlagSet("backup "+sub, flag.ContinueOnError)
	passFile := fs.String("passphrase-file", "", "read the passphrase from the first line of `FILE` (else it is asked for)")
	idFile := fs.String("identity-file", "", "inspect, restore: open the backup with the age identity in `FILE` (a backup made to an age public key) instead of a passphrase")
	recipient := fs.String("recipient", "", "create: encrypt to this age public key (age1...) instead of a passphrase")
	output := fs.String("output", "", "keygen: write the identity (secret key) to `FILE` (else it is printed)")
	history := fs.Bool("include-history", false, "create: include call traces and job history")
	confirm := fs.String("confirm-hostname", "", "restore: this host's name, to confirm without being asked")
	rest, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
	}
	cfg, err := appconfig.Load(cfgPath)
	if err != nil {
		cfg = appconfig.Defaults()
	}
	switch sub {
	case "create":
		if len(rest) != 0 {
			return errors.New("usage: easyimsctl backup create [--include-history] [--passphrase-file FILE]")
		}
		return backupCreate(cfg, *passFile, *recipient, *history)
	case "inspect":
		if len(rest) != 1 {
			return errors.New("usage: easyimsctl backup inspect [--passphrase-file FILE | --identity-file FILE] FILE")
		}
		return backupInspect(rest[0], *passFile, *idFile)
	case "restore":
		if len(rest) != 1 {
			return errors.New("usage: easyimsctl backup restore [--passphrase-file FILE | --identity-file FILE] [--confirm-hostname NAME] FILE")
		}
		return backupRestore(cfg, rest[0], *passFile, *idFile, *confirm)
	case "keygen":
		if len(rest) != 0 {
			return errors.New("usage: easyimsctl backup keygen [--output FILE]")
		}
		return backupKeygen(*output)
	}
	return fmt.Errorf("unknown backup command %q (create, inspect, restore or keygen)", sub)
}

// parseInterspersed parses flags given before or after the arguments.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return rest, nil
		}
		rest = append(rest, args[0])
		args = args[1:]
	}
}

// readPassphrase reads a passphrase from file, or asks for it (twice when
// it is a new one).
func readPassphrase(file string, isNew bool) (string, error) {
	if file != "" {
		f, err := os.Open(file)
		if err != nil {
			return "", err
		}
		defer f.Close()
		line, err := bufio.NewReader(f).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("%s is empty", file)
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", errors.New("no terminal to ask for the passphrase: use --passphrase-file")
	}
	fmt.Fprint(os.Stderr, "Backup passphrase: ")
	a, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if !isNew {
		return string(a), nil
	}
	if err := backupfmt.CheckPassphrase(string(a)); err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "Repeat: ")
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		return "", errors.New("the passphrases don't match")
	}
	return string(a), nil
}

func whoami() string {
	name := os.Getenv("SUDO_USER")
	if name == "" {
		if u, err := user.Current(); err == nil {
			name = u.Username
		}
	}
	return "easyimsctl (" + name + ")"
}

// readSecret returns what opens (or encrypts) a backup: the text of an
// age identity file, or a passphrase from a file or the terminal.
func readSecret(passFile, idFile string, isNew bool) (string, error) {
	if idFile != "" {
		if passFile != "" {
			return "", errors.New("give --identity-file or --passphrase-file, not both")
		}
		b, err := os.ReadFile(idFile)
		if err != nil {
			return "", err
		}
		secret := string(b)
		if err := backupfmt.CheckSecret(secret); err != nil {
			return "", fmt.Errorf("%s: %w", idFile, err)
		}
		if !backupfmt.IsIdentity(secret) {
			return "", fmt.Errorf("%s holds no age identity (an AGE-SECRET-KEY line)", idFile)
		}
		return secret, nil
	}
	return readPassphrase(passFile, isNew)
}

// backupKeygen makes an age key pair for backups made without a person
// present: the public key goes into the schedule's settings (or
// "backup create --recipient"); the identity opens the backups.
func backupKeygen(output string) error {
	identity, recipient, err := backupfmt.GenerateIdentity()
	if err != nil {
		return err
	}
	if output == "" {
		fmt.Print(identity)
		fmt.Fprintln(os.Stderr, "Public key:", recipient)
		return nil
	}
	f, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(identity); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Printf("Identity written to %s (keep it away from this host).\nPublic key: %s\n", output, recipient)
	return nil
}

func backupCreate(cfg appconfig.Config, passFile, recipient string, history bool) error {
	var pass string
	if recipient != "" {
		if _, err := backupfmt.ParseRecipients(recipient); err != nil {
			return err
		}
	} else {
		var err error
		if pass, err = readPassphrase(passFile, true); err != nil {
			return err
		}
		if err := backupfmt.CheckPassphrase(pass); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()
	c := agentapi.NewClient(cfg.Agent.Socket)
	info, err := c.CreateBackup(ctx, agentapi.BackupCreateRequest{Passphrase: pass, Recipient: recipient, IncludeHistory: history, CreatedBy: whoami()},
		func(p agentapi.BackupProgress) {
			if p.Message != "" {
				fmt.Fprintln(os.Stderr, p.Message)
			}
		})
	if err != nil {
		return err
	}
	fmt.Printf("Backup stored: %s (%d bytes)\nSHA-256: %s\n", filepath.Join(backup.DefaultDir, info.Name), info.Size, info.SHA256)
	if recipient != "" {
		fmt.Println("Encrypted to the age public key: only its identity file opens the backup.")
		return nil
	}
	fmt.Println("Keep the passphrase safe: the backup can't be opened without it.")
	return nil
}

// backupFile resolves a backup given as a path or a stored backup's name.
func backupFile(arg string) (path, stored string) {
	if _, err := os.Stat(arg); err == nil {
		abs, _ := filepath.Abs(arg)
		if filepath.Dir(abs) == backup.DefaultDir && backupfmt.ValidName(filepath.Base(abs)) {
			return abs, filepath.Base(abs)
		}
		return abs, ""
	}
	if backupfmt.ValidName(arg) {
		p := filepath.Join(backup.DefaultDir, arg)
		if _, err := os.Stat(p); err == nil {
			return p, arg
		}
	}
	return arg, ""
}

func backupInspect(arg, passFile, idFile string) error {
	path, _ := backupFile(arg)
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	pass, err := readSecret(passFile, idFile, false)
	if err != nil {
		return err
	}
	v, err := backupfmt.Verify(f, pass)
	if err != nil {
		return err
	}
	printManifest(v.Manifest)
	fmt.Printf("\nVerified: %d files (%d bytes) and %d directories; every checksum matches.\n", v.Files, v.Bytes, v.Dirs)
	return nil
}

func printManifest(m backupfmt.Manifest) {
	fmt.Printf("Kind:     %s\nCreated:  %s by %s\nHost:     %s\nVersion:  EasyIMS %s\n", m.Kind, m.Created.Format(time.RFC3339), m.CreatedBy, m.Hostname, m.EasyIMSVersion)
	if m.Label != "" {
		fmt.Printf("Label:    %s\n", m.Label)
	}
	if m.Kind == backupfmt.KindFull {
		fmt.Printf("History:  %v (call traces and job history)\n", m.Options.IncludeHistory)
	}
	var counts []string
	for k, n := range m.Counts {
		counts = append(counts, fmt.Sprintf("%s %d", k, n))
	}
	fmt.Printf("Counts:   %s\n\n", strings.Join(counts, ", "))
	if len(m.Contents) > 0 {
		tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "TYPE\tNAME\tBYTES\tON RESTORE\tNOTE")
		for _, it := range m.Contents {
			note := ""
			if len(it.SchemaOnly) > 0 {
				note = "without rows: " + strings.Join(it.SchemaOnly, ", ")
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n", it.Type, it.Name, it.Bytes, it.Restore, note)
		}
		_ = tw.Flush()
	}
	for _, n := range m.Notes {
		fmt.Println("Note:", n)
	}
}

func backupRestore(cfg appconfig.Config, arg, passFile, idFile, confirm string) error {
	path, stored := backupFile(arg)
	pass, err := readSecret(passFile, idFile, false)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()
	c := agentapi.NewClient(cfg.Agent.Socket)
	req := agentapi.BackupInspectRequest{Name: stored, Passphrase: pass}
	if stored == "" {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Copying the backup to the host's backup directory...")
		up, err := c.UploadBackup(ctx, f, 0)
		_ = f.Close()
		if err != nil {
			return err
		}
		req = agentapi.BackupInspectRequest{Upload: up.ID, Passphrase: pass}
	}
	fmt.Fprintln(os.Stderr, "Decrypting and verifying...")
	ins, err := c.InspectBackup(ctx, req)
	if err != nil {
		return err
	}
	printManifest(ins.Manifest)
	for _, w := range ins.Warnings {
		fmt.Println("Warning:", w)
	}
	fmt.Println()
	fmt.Println("The restore replaces this host's EasyIMS databases, configuration and key with the backup's,")
	fmt.Println("after making a safety copy of the host as it is now. Everyone is signed out.")
	if confirm == "" {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("no terminal to confirm on: use --confirm-hostname")
		}
		fmt.Fprintf(os.Stderr, "Type this host's name (%s) to restore: ", ins.Host.Hostname)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		confirm = strings.TrimSpace(line)
	}
	started, err := c.StartRestore(ctx, agentapi.RestoreStartRequest{Stage: ins.Stage, Passphrase: pass, ConfirmHostname: confirm, Actor: whoami()})
	if err != nil {
		return err
	}
	return followRestore(ctx, c, started.ID)
}

// followRestore prints a restore's phases until it ends.
func followRestore(ctx context.Context, c *agentapi.Client, id string) error {
	seen := map[string]string{}
	waitingSince := time.Time{}
	for {
		st, err := c.RestoreStatus(ctx)
		if err == nil && st != nil && st.ID == id {
			for _, p := range st.Phases {
				key := p.State + "|" + p.Detail
				if p.State != "pending" && seen[p.Name] != key {
					seen[p.Name] = key
					line := fmt.Sprintf("[%s] %s", p.State, p.Title)
					if p.Detail != "" {
						line += ": " + p.Detail
					}
					fmt.Println(line)
				}
			}
			switch st.State {
			case agentapi.RestoreDone:
				for _, w := range st.Warnings {
					fmt.Println("Warning:", w)
				}
				fmt.Println("Restore complete.")
				if st.NetworkPending {
					fmt.Println("The backup's network settings differ from this host's: review them on the Network page.")
				}
				return nil
			case agentapi.RestoreFailed, agentapi.RestoreDeployFailed:
				for _, w := range st.Warnings {
					fmt.Println("Warning:", w)
				}
				if st.SafetyCopy != "" {
					fmt.Println("Safety copy of the host before the restore:", filepath.Join(backup.DefaultDir, st.SafetyCopy))
				}
				return errors.New(st.Error)
			case agentapi.RestoreAwaitingDeploy:
				if waitingSince.IsZero() {
					waitingSince = time.Now()
				} else if time.Since(waitingSince) > 15*time.Minute {
					return errors.New("easyims-api hasn't deployed the restored configuration: check `systemctl status easyims-api`")
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}
