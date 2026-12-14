package backup

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/appconfig"
)

// This file holds the real host's implementations of DB, Units and KEK:
// MariaDB's command-line tools as root, systemctl and systemd-creds.

var identRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

// MariaDB is the local MariaDB server, reached as root over its socket.
type MariaDB struct{}

func run(ctx context.Context, stdin io.Reader, stdout io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout = stdin, stdout
	var stderr bytes.Buffer
	cmd.Stderr = &limitedBuffer{b: &stderr, max: 8 << 10}
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return fmt.Errorf("%s: %w", name, err)
		}
		return fmt.Errorf("%s: %w: %s", name, err, msg)
	}
	return nil
}

type limitedBuffer struct {
	b   *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.b.Len(); room > 0 {
		l.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// Query runs SQL (on stdin, so values never show in the process list).
func (MariaDB) Query(ctx context.Context, sql string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var out bytes.Buffer
	err := run(ctx, strings.NewReader(sql), &out, "mariadb", "--batch", "--skip-column-names")
	return out.String(), err
}

// Databases lists the databases.
func (m MariaDB) Databases(ctx context.Context) ([]string, error) {
	out, err := m.Query(ctx, "SHOW DATABASES;")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

// Size is a database's data and index size.
func (m MariaDB) Size(ctx context.Context, db string) (int64, error) {
	if !identRe.MatchString(db) {
		return 0, fmt.Errorf("bad database name %q", db)
	}
	out, err := m.Query(ctx, "SELECT COALESCE(SUM(data_length + index_length), 0) FROM information_schema.tables WHERE table_schema = '"+db+"';")
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(out), 10, 64)
}

func (m MariaDB) tables(ctx context.Context, db string) ([]string, error) {
	out, err := m.Query(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema = '"+db+"';")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

// Dump writes a dump that drops and recreates db; schemaOnly tables are
// dumped without rows. --single-transaction gives a consistent copy of
// InnoDB tables without locking out the running services.
func (m MariaDB) Dump(ctx context.Context, db string, schemaOnly []string, w io.Writer) error {
	if !identRe.MatchString(db) {
		return fmt.Errorf("bad database name %q", db)
	}
	have, err := m.tables(ctx, db)
	if err != nil {
		return err
	}
	var empty []string
	for _, t := range schemaOnly {
		if identRe.MatchString(t) && slices.Contains(have, t) {
			empty = append(empty, t)
		}
	}
	args := []string{"--single-transaction", "--quick", "--routines", "--triggers", "--events", "--hex-blob",
		"--default-character-set=utf8mb4", "--add-drop-database", "--databases", db}
	for _, t := range empty {
		args = append(args, "--ignore-table="+db+"."+t)
	}
	bw := bufio.NewWriterSize(w, 1<<20)
	if err := run(ctx, nil, bw, "mariadb-dump", args...); err != nil {
		return err
	}
	if len(empty) > 0 {
		if _, err := fmt.Fprintf(bw, "\n-- Tables backed up without their rows\nUSE `%s`;\n", db); err != nil {
			return err
		}
		args := append([]string{"--no-data", "--single-transaction", "--skip-triggers", "--default-character-set=utf8mb4", db}, empty...)
		if err := run(ctx, nil, bw, "mariadb-dump", args...); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// Load runs a dump.
func (MariaDB) Load(ctx context.Context, r io.Reader) error {
	return run(ctx, bufio.NewReaderSize(r, 1<<20), io.Discard, "mariadb", "--batch", "--max-allowed-packet=1G", "--default-character-set=utf8mb4")
}

// Systemctl starts and stops units with systemctl.
type Systemctl struct{}

// Active lists the active (or starting) units matching patterns.
func (Systemctl) Active(ctx context.Context, patterns []string) ([]string, error) {
	var out bytes.Buffer
	args := append([]string{"list-units", "--type=service", "--state=active,activating,reloading", "--plain", "--no-legend", "--no-pager"}, patterns...)
	if err := run(ctx, nil, &out, "systemctl", args...); err != nil {
		return nil, err
	}
	var units []string
	for _, line := range strings.Split(out.String(), "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && strings.HasSuffix(f[0], ".service") && !strings.Contains(f[0], "@") {
			units = append(units, f[0])
		}
	}
	return units, nil
}

// Stop stops a unit and waits for it.
func (Systemctl) Stop(ctx context.Context, unit string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	return run(ctx, nil, io.Discard, "systemctl", "stop", unit)
}

// Start starts a unit; easyims-api is not waited for (it deploys when
// it starts).
func (Systemctl) Start(ctx context.Context, unit string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	args := []string{"start", unit}
	if unit == "easyims-api.service" {
		args = []string{"start", "--no-block", unit}
	}
	return run(ctx, nil, io.Discard, "systemctl", args...)
}

// SystemdCreds keeps the KEK sealed with systemd-creds (the host's key,
// and its TPM when it has one), or, on a development host, in a plain
// file.
type SystemdCreds struct {
	// Name is the credential's name (easyims-kek).
	Name string
	// Path is the sealed credential.
	Path string
	// File is the development fallback: the KEK in a plain file.
	File string
}

// DefaultKEKPath is where the installer seals the KEK.
const DefaultKEKPath = "/etc/easyims/credentials/easyims-kek.cred"

// Read unseals the KEK.
func (k SystemdCreds) Read(ctx context.Context) ([]byte, error) {
	if k.File != "" {
		return os.ReadFile(k.File)
	}
	var out bytes.Buffer
	if err := run(ctx, nil, &out, "systemd-creds", "decrypt", "--name="+k.Name, k.Path, "-"); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// CheckKEK checks a KEK's form: 32 raw bytes or 64 hex characters.
func CheckKEK(b []byte) error {
	if len(b) == 32 {
		return nil
	}
	s := strings.TrimSpace(string(b))
	if len(s) == 64 && strings.Trim(strings.ToLower(s), "0123456789abcdef") == "" {
		return nil
	}
	return errors.New("the key in the backup is not a valid EasyIMS KEK")
}

// Write seals kek for this host in place of the current one.
func (k SystemdCreds) Write(ctx context.Context, kek []byte) error {
	if err := CheckKEK(kek); err != nil {
		return err
	}
	dst := k.Path
	if k.File != "" {
		dst = k.File
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp := dst + ".new"
	_ = os.Remove(tmp)
	if k.File != "" {
		if err := os.WriteFile(tmp, kek, 0o600); err != nil {
			return err
		}
	} else if err := run(ctx, bytes.NewReader(kek), io.Discard, "systemd-creds", "encrypt", "--name="+k.Name, "-", tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// SQLite3Backup copies a live SQLite database with sqlite3's online
// backup, which is consistent while the owning service writes to it.
func SQLite3Backup(ctx context.Context, src, dst string) error {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		return errors.New("sqlite3 is not installed")
	}
	if strings.ContainsAny(dst, "'\"\n") {
		return fmt.Errorf("bad path %q", dst)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	return run(ctx, nil, io.Discard, "sqlite3", "-cmd", ".timeout 15000", src, ".backup '"+dst+"'")
}

// NewEngine returns the engine for this host, configured from EasyIMS's
// configuration.
func NewEngine(cfg appconfig.Config, version string, log *slog.Logger) *Engine {
	name := cfg.Secrets.KEKCredential
	if name == "" {
		name = "easyims-kek"
	}
	kek := SystemdCreds{Name: name, Path: DefaultKEKPath}
	if cfg.Secrets.KEKFile != "" {
		if _, err := os.Stat(DefaultKEKPath); err != nil {
			kek.File = cfg.Secrets.KEKFile
		}
	}
	return &Engine{Dir: DefaultDir, DB: MariaDB{}, Units: Systemctl{}, KEK: kek, Version: version, AppDB: cfg.Database.Name,
		Listen: cfg.HTTP.Listen, Log: log, SQLiteBackup: SQLite3Backup}
}
