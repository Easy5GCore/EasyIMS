// Package backup makes and restores full EasyIMS backups. It runs in the
// root agent (and in easyimsctl), which alone can read the databases, the
// state directories and the encryption key.
//
// A full backup holds every EasyIMS-managed MariaDB database, EasyIMS's
// configuration and state directories, the SMSC's, Asterisk's and
// Grafana's SQLite databases, and the key-encryption key (KEK) in the
// clear, so it restores onto a new host. The KEK exists in the clear only
// inside the encrypted archive and in memory. Prometheus data is never
// included.
package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/backupfmt"
)

// DefaultDir holds the backups (root only).
const DefaultDir = "/var/lib/easyims-backups"

// DB is the database server, as root.
type DB interface {
	// Databases lists the databases that exist.
	Databases(ctx context.Context) ([]string, error)
	// Size is a database's size on disk, an estimate of its dump.
	Size(ctx context.Context, db string) (int64, error)
	// Dump writes a dump of db that recreates it from scratch (dropping
	// it first); the tables in schemaOnly are dumped without their rows.
	Dump(ctx context.Context, db string, schemaOnly []string, w io.Writer) error
	// Load runs a dump made by Dump.
	Load(ctx context.Context, r io.Reader) error
	// Query runs SQL and returns its tab-separated output.
	Query(ctx context.Context, sql string) (string, error)
}

// Units starts and stops services.
type Units interface {
	// Active lists the units matching the patterns that are active.
	Active(ctx context.Context, patterns []string) ([]string, error)
	Stop(ctx context.Context, unit string) error
	Start(ctx context.Context, unit string) error
}

// KEK reads and replaces the key-encryption key.
type KEK interface {
	Read(ctx context.Context) ([]byte, error)
	Write(ctx context.Context, kek []byte) error
}

// Engine makes, stores and restores backups.
type Engine struct {
	// Dir holds the backups, uploads, work and staging areas (root only).
	Dir string
	// Root prefixes every host path (tests); "" on a real host.
	Root    string
	DB      DB
	Units   Units
	KEK     KEK
	Version string
	// AppDB is EasyIMS's own database (easyims).
	AppDB string
	// Listen is the web UI's address (host facts).
	Listen string
	Log    *slog.Logger
	// SQLiteBackup copies a live SQLite database consistently (sqlite3's
	// .backup); nil or a missing sqlite3 falls back to copying the files.
	SQLiteBackup func(ctx context.Context, src, dst string) error
	// RAMDir is where SQLite copies are made before they are encrypted
	// ("" for /dev/shm).
	RAMDir string
	Now    func() time.Time

	mu       sync.Mutex // one backup or restore at a time
	stagesMu sync.Mutex
	stages   map[string]*stage
	statusMu sync.Mutex
}

// Databases EasyIMS manages (the same list the agent may provision).
var Databases = []string{"easyims", "ims_hss_db", "pcscf", "icscf", "scscf", "mmtel", "mms"}

var dbDescriptions = map[string]string{
	"easyims":    "EasyIMS: users, roles, settings, the IMS configuration and its history, secrets (encrypted with the KEK), audit log",
	"ims_hss_db": "pyHSS: subscribers with their keys, APNs, IMS records",
	"pcscf":      "P-CSCF (Kamailio): registrations and dialogs",
	"icscf":      "I-CSCF (Kamailio): S-CSCF capabilities, trusted domains",
	"scscf":      "S-CSCF (Kamailio): registrations, dialogs, charging",
	"mmtel":      "MMTel TAS: supplementary services and their history",
	"mms":        "MMS: phones' MMS identities (hashed tokens, static addresses) and counters",
}

// historyTables are left out (schema only) unless history is included.
var historyTables = map[string][]string{"easyims": {"trace_messages", "trace_dialogs", "job_events", "job_files"}}

// alwaysSchemaOnly are never backed up with rows: sign-in sessions end
// with every restore anyway.
var alwaysSchemaOnly = map[string][]string{"easyims": {"sessions"}}

// dirSource is a directory a full backup copies.
type dirSource struct {
	Path string
	// Skip are relative paths never backed up.
	Skip []string
	// KeepHost are relative paths backed up but, on a restore, kept as
	// the host has them: they describe the host itself (its listen
	// address, its firewall, its network change records).
	KeepHost    []string
	Description string
	// MMSContent marks the MMS content store: backed up only when asked
	// (IncludeMMSContent).
	MMSContent bool
}

var dirSources = []dirSource{
	{Path: "/etc/easyims", Skip: []string{"credentials"}, KeepHost: []string{"easyims.yaml", "firewall.nft"},
		Description: "EasyIMS configuration (the sealed key in credentials/ is replaced by the plain key below)"},
	{Path: "/var/lib/easyims", Skip: []string{"build", "setup-token", "setup-token.sha256", "owner-preseed.json"}, KeepHost: []string{"net"},
		Description: "EasyIMS state: the web UI's certificate and the appliance CA, network change records"},
	{Path: "/var/lib/easyims-mmtel", Description: "MMTel TAS state (the Ut server's certificate)"},
	{Path: "/var/lib/easyims-chfgw", Description: "Charging gateway state and its record spool"},
	{Path: "/var/lib/vectorcore-mmsc/store", MMSContent: true, Description: "MMS content: the pictures, videos and text of stored picture messages"},
	{Path: "/var/lib/asterisk-voicemail/spool", Description: "Voicemail messages and greetings"},
}

var keepHostWhy = map[string]string{
	"/etc/easyims/easyims.yaml": "the web UI's listen address belongs to this host",
	"/etc/easyims/firewall.nft": "the firewall follows this host's network; it is regenerated",
	"/var/lib/easyims/net":      "records of this host's own network changes",
}

// sqliteSource is a SQLite database a full backup copies.
type sqliteSource struct {
	Path        string
	Unit        string
	Description string
}

func (e *Engine) sqliteSources() []sqliteSource {
	out := []sqliteSource{{Path: "/var/lib/vectorcore-smsc/smsc.db", Unit: "vectorcore-smsc.service", Description: "SMSC: queued and stored SMS"},
		{Path: "/var/lib/vectorcore-mmsc/mmsc.db", Unit: "vectorcore-mmsc.service", Description: "MMSC: picture messages and their state (their content is in the MMS content store)"}}
	matches, _ := filepath.Glob(e.path("/var/lib/asterisk*/astdb.sqlite3"))
	sort.Strings(matches)
	for _, m := range matches {
		p := strings.TrimPrefix(m, e.Root)
		dir := filepath.Base(filepath.Dir(p))
		out = append(out, sqliteSource{Path: p, Unit: dir + ".service", Description: "Asterisk (" + dir + "): its internal database (astdb)"})
	}
	out = append(out, sqliteSource{Path: "/var/lib/grafana/grafana.db", Unit: "grafana-server.service", Description: "Grafana: users, dashboards and settings"})
	return out
}

// stopPatterns are the services stopped during a restore: everything
// that uses a restored database or file. MariaDB, the network, DNS and
// the firewall keep running.
var stopPatterns = []string{"easyims-api.service", "easyims-mmtel.service", "easyims-chfgw.service", "kamailio*.service", "pyhss*.service",
	"vectorcore-smsc.service", "vectorcore-mmsc.service", "easyims-mm1.service", "asterisk.service", "asterisk-conference.service", "asterisk-voicemail.service", "grafana-server.service"}

const kekEntry = "kek/easyims-kek"

func (e *Engine) path(p string) string { return e.Root + p }

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

func (e *Engine) dir(sub string) string { return filepath.Join(e.Dir, sub) }

// Init prepares the backup directory and removes what a previous run left
// behind (work and staging spools, unreadable without their keys; uploads
// older than a day).
func (e *Engine) Init() error {
	if err := os.MkdirAll(e.Dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(e.Dir, 0o700); err != nil {
		return err
	}
	for _, d := range []string{"work", "staging"} {
		_ = os.RemoveAll(e.dir(d))
	}
	if err := os.MkdirAll(e.dir("uploads"), 0o700); err != nil {
		return err
	}
	e.cleanUploads(24 * time.Hour)
	// A restore the agent was running when it stopped can't go on.
	if st, err := e.Status(); err == nil && st != nil && st.State == agentapi.RestoreRunning {
		st.State = agentapi.RestoreFailed
		st.Error = "easyims-agent stopped while the restore was running; the host may be partly restored"
		if st.SafetyCopy != "" {
			st.Error += ": restore the safety copy " + st.SafetyCopy
		}
		now := time.Now().UTC()
		st.Finished = &now
		for i := range st.Phases {
			if st.Phases[i].State == "running" {
				st.Phases[i].State = "failed"
			}
		}
		e.saveStatus(st)
	}
	return nil
}

func (e *Engine) cleanUploads(age time.Duration) {
	ents, _ := os.ReadDir(e.dir("uploads"))
	for _, x := range ents {
		if fi, err := x.Info(); err == nil && time.Since(fi.ModTime()) > age {
			_ = os.Remove(filepath.Join(e.dir("uploads"), x.Name()))
		}
	}
}

// Hostname is this host's name.
func (e *Engine) Hostname() string {
	if b, err := os.ReadFile(e.path("/etc/hostname")); err == nil && e.Root != "" {
		return strings.TrimSpace(string(b))
	}
	h, _ := os.Hostname()
	return h
}

// hostFacts describes this host.
func (e *Engine) hostFacts() *backupfmt.HostFacts {
	f := &backupfmt.HostFacts{Hostname: e.Hostname(), Listen: e.Listen, Interfaces: []backupfmt.Interface{}}
	if b, err := os.ReadFile(e.path("/etc/machine-id")); err == nil {
		h := sha256.Sum256([]byte("easyims-backup:" + strings.TrimSpace(string(b))))
		f.MachineID = hex.EncodeToString(h[:16])
	}
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagLoopback != 0 {
			continue
		}
		x := backupfmt.Interface{Name: i.Name, MAC: i.HardwareAddr.String(), Addresses: []string{}}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLinkLocalUnicast() {
				x.Addresses = append(x.Addresses, ipn.String())
			}
		}
		f.Interfaces = append(f.Interfaces, x)
	}
	return f
}

// freeBytes is the space available in dir's filesystem.
func freeBytes(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

func fmtBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// CreateOptions are the choices for a full backup.
type CreateOptions struct {
	// Passphrase or Recipient say who the backup is encrypted to: a
	// passphrase, or age public keys (one "age1..." per line) for backups
	// made without a person present. Exactly one is given.
	Passphrase     string
	Recipient      string
	IncludeHistory bool
	// IncludeMMSContent adds the MMS content store (left out by default:
	// it is subscribers' pictures, and large).
	IncludeMMSContent bool
	CreatedBy         string
	// Label marks a special backup (pre-restore) in its name.
	Label string
}

// Recipients resolves the choice of passphrase or public keys.
func (o CreateOptions) Recipients() (backupfmt.Recipients, error) {
	switch {
	case o.Passphrase != "" && o.Recipient != "":
		return nil, fmt.Errorf("%w: give a passphrase or an age public key, not both", ErrInvalid)
	case o.Recipient != "":
		return backupfmt.ParseRecipients(o.Recipient)
	}
	return backupfmt.PassphraseRecipients(o.Passphrase)
}

// fileEntry is a file or directory copied into a backup.
type fileEntry struct {
	name string // archive entry name
	dir  bool
	meta backupfmt.FileMeta
}

func ownerNames(uid, gid int) (string, string) {
	un, gn := "", ""
	if u, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		un = u.Username
	}
	if g, err := user.LookupGroupId(strconv.Itoa(gid)); err == nil {
		gn = g.Name
	}
	return un, gn
}

func metaOf(fi fs.FileInfo) backupfmt.FileMeta {
	m := backupfmt.FileMeta{Mode: int64(fi.Mode().Perm() | (fi.Mode() & (fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky))), ModTime: fi.ModTime()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		m.UID, m.GID = int(st.Uid), int(st.Gid)
		m.Uname, m.Gname = ownerNames(m.UID, m.GID)
	}
	return m
}

func skipped(rel string, list []string) bool {
	for _, s := range list {
		if rel == s || strings.HasPrefix(rel, s+"/") {
			return true
		}
	}
	return false
}

// Create makes a full backup and stores it. progress may be nil.
func (e *Engine) Create(ctx context.Context, opt CreateOptions, progress func(agentapi.BackupProgress)) (*agentapi.BackupInfo, error) {
	if !e.mu.TryLock() {
		return nil, ErrBusy
	}
	defer e.mu.Unlock()
	return e.create(ctx, opt, progress)
}

func (e *Engine) create(ctx context.Context, opt CreateOptions, progress func(agentapi.BackupProgress)) (*agentapi.BackupInfo, error) {
	enc, err := opt.Recipients()
	if err != nil {
		return nil, err
	}
	if progress == nil {
		progress = func(agentapi.BackupProgress) {}
	}
	if err := os.MkdirAll(e.Dir, 0o700); err != nil {
		return nil, err
	}
	host := e.Hostname()
	now := e.now().UTC().Truncate(time.Second)
	name := e.freeName(backupfmt.KindFull, host, now, opt.Label)

	// What it will hold, and whether it fits.
	dbs, err := e.databases(ctx)
	if err != nil {
		return nil, err
	}
	var estimate int64
	for _, db := range dbs {
		if n, err := e.DB.Size(ctx, db); err == nil {
			estimate += n
		}
	}
	for _, src := range dirSources {
		if src.MMSContent && !opt.IncludeMMSContent {
			continue
		}
		estimate += dirSize(e.path(src.Path))
	}
	for _, sq := range e.sqliteSources() {
		if fi, err := os.Stat(e.path(sq.Path)); err == nil {
			estimate += fi.Size()
		}
	}
	if free, err := freeBytes(e.Dir); err == nil && free < estimate*3/2+256<<20 {
		return nil, fmt.Errorf("not enough free space in %s: a backup needs about %s while it is made, %s is free", e.Dir, fmtBytes(estimate*3/2+256<<20), fmtBytes(free))
	}

	sp, err := newSpool(filepath.Join(e.dir("work"), randomID()))
	if err != nil {
		return nil, err
	}
	defer func() { _ = sp.remove() }()

	m := backupfmt.Manifest{Kind: backupfmt.KindFull, Created: now, EasyIMSVersion: e.Version, Hostname: host, Host: e.hostFacts(),
		CreatedBy: opt.CreatedBy, Label: opt.Label, Counts: map[string]int{}, Options: backupfmt.Options{IncludeHistory: opt.IncludeHistory}}

	// Databases.
	var dbItems []backupfmt.Item
	for i, db := range dbs {
		progress(agentapi.BackupProgress{Stage: "databases", Message: "Dumping database " + db, Done: i, Total: len(dbs)})
		schemaOnly := slices.Clone(alwaysSchemaOnly[db])
		if !opt.IncludeHistory {
			schemaOnly = append(schemaOnly, historyTables[db]...)
		}
		path := "databases/" + db + ".sql"
		w, err := sp.create(path)
		if err != nil {
			return nil, err
		}
		if err := e.DB.Dump(ctx, db, schemaOnly, w); err != nil {
			w.Abort()
			return nil, fmt.Errorf("dump database %s: %w", db, err)
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
		dbItems = append(dbItems, backupfmt.Item{Type: "database", Name: db, Path: path, Bytes: w.n, SchemaOnly: schemaOnly,
			Description: dbDescriptions[db], Restore: "restore"})
	}
	m.Counts["databases"] = len(dbs)
	e.count(ctx, m.Counts, dbs)

	// Directories.
	progress(agentapi.BackupProgress{Stage: "files", Message: "Copying configuration and state directories", Done: 0, Total: 1})
	var files []fileEntry
	var dirItems []backupfmt.Item
	for _, src := range dirSources {
		if src.MMSContent && !opt.IncludeMMSContent {
			if _, err := os.Stat(e.path(src.Path)); err == nil {
				m.Notes = append(m.Notes, "The MMS content store was left out (the MMS page's backup setting includes it): restored picture messages that were still waiting can't be fetched")
			}
			continue
		}
		root := e.path(src.Path)
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue // not on this host
		}
		item := backupfmt.Item{Type: "directory", Name: src.Path, Path: "files" + src.Path, Description: src.Description, Restore: "restore"}
		err = filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(real, p)
			rel = filepath.ToSlash(rel)
			if rel != "." && skipped(rel, src.Skip) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			name := "files" + src.Path
			if rel != "." {
				name += "/" + rel
			}
			fi, err := os.Lstat(p)
			if err != nil {
				return err
			}
			switch {
			case fi.IsDir():
				files = append(files, fileEntry{name: name, dir: true, meta: metaOf(fi)})
			case fi.Mode().IsRegular():
				f, err := os.Open(p)
				if err != nil {
					return err
				}
				n, err := sp.put(name, f)
				_ = f.Close()
				if err != nil {
					return fmt.Errorf("%s: %w", p, err)
				}
				files = append(files, fileEntry{name: name, meta: metaOf(fi)})
				item.Files++
				item.Bytes += n
			default:
				m.Notes = append(m.Notes, fmt.Sprintf("%s was not backed up: only regular files and directories are", strings.TrimPrefix(p, e.Root)))
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("copy %s: %w", src.Path, err)
		}
		dirItems = append(dirItems, item)
		for _, k := range src.KeepHost {
			if _, err := os.Lstat(filepath.Join(real, k)); err == nil {
				dirItems = append(dirItems, backupfmt.Item{Type: "file", Name: src.Path + "/" + k, Path: "files" + src.Path + "/" + k, Restore: "keep_host",
					Description: "In the backup for reference; a restore keeps this host's own: " + keepHostWhy[src.Path+"/"+k]})
			}
		}
	}
	m.Counts["files"] = 0
	for _, it := range dirItems {
		m.Counts["files"] += it.Files
	}

	// SQLite databases.
	var sqItems []backupfmt.Item
	var sqFiles []fileEntry
	srcs := e.sqliteSources()
	for i, sq := range srcs {
		fi, err := os.Stat(e.path(sq.Path))
		if err != nil {
			continue
		}
		progress(agentapi.BackupProgress{Stage: "sqlite", Message: "Copying " + sq.Path, Done: i, Total: len(srcs)})
		item, names, note, err := e.copySQLite(ctx, sp, sq)
		if err != nil {
			return nil, fmt.Errorf("copy %s: %w", sq.Path, err)
		}
		if note != "" {
			m.Notes = append(m.Notes, note)
		}
		sqItems = append(sqItems, item)
		for _, n := range names {
			sqFiles = append(sqFiles, fileEntry{name: n, meta: metaOf(fi)})
		}
	}

	// The key.
	progress(agentapi.BackupProgress{Stage: "key", Message: "Reading the encryption key", Done: 0, Total: 1})
	kek, err := e.KEK.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the encryption key: %w", err)
	}
	defer clear(kek)
	keyItem := backupfmt.Item{Type: "key", Name: "EasyIMS key-encryption key (KEK)", Path: kekEntry, Bytes: int64(len(kek)), Restore: "restore",
		Description: "Decrypts the secrets in the easyims database; a restore seals it again for the new host with systemd-creds"}

	m.Contents = append(append(append(dbItems, dirItems...), sqItems...), keyItem)

	// The archive.
	progress(agentapi.BackupProgress{Stage: "archive", Message: "Compressing and encrypting", Done: 0, Total: 1})
	info, err := e.writeArchive(name, enc, m, func(bw *backupfmt.Writer) error {
		for _, it := range dbItems {
			if err := e.addSpooled(bw, sp, it.Path, backupfmt.FileMeta{Mode: 0o600, ModTime: now}); err != nil {
				return err
			}
		}
		for _, f := range files {
			if f.dir {
				if err := bw.AddDir(f.name, f.meta); err != nil {
					return err
				}
				continue
			}
			if err := e.addSpooled(bw, sp, f.name, f.meta); err != nil {
				return err
			}
		}
		for _, f := range sqFiles {
			if err := e.addSpooled(bw, sp, f.name, f.meta); err != nil {
				return err
			}
		}
		return bw.AddBytes(kekEntry, kek, 0o600)
	})
	if err != nil {
		return nil, err
	}
	info.CreatedBy, info.IncludeHistory = opt.CreatedBy, opt.IncludeHistory
	progress(agentapi.BackupProgress{Stage: "done", Message: "Backup stored as " + info.Name, Done: 1, Total: 1})
	return info, nil
}

// count fills the manifest's counts that help a reader recognise the backup.
func (e *Engine) count(ctx context.Context, counts map[string]int, dbs []string) {
	q := func(key, db, sql string) {
		if !slices.Contains(dbs, db) {
			return
		}
		out, err := e.DB.Query(ctx, sql)
		if err != nil {
			return
		}
		if n, err := strconv.Atoi(strings.TrimSpace(out)); err == nil {
			counts[key] = n
		}
	}
	q("subscribers", "ims_hss_db", "SELECT COUNT(*) FROM ims_hss_db.subscriber")
	q("users", e.appDB(), "SELECT COUNT(*) FROM `"+e.appDB()+"`.users")
	q("mmtel_services", "mmtel", "SELECT COUNT(*) FROM mmtel.services")
}

func (e *Engine) appDB() string {
	if e.AppDB == "" {
		return "easyims"
	}
	return e.AppDB
}

// databases lists the managed databases this host has.
func (e *Engine) databases(ctx context.Context) ([]string, error) {
	have, err := e.DB.Databases(ctx)
	if err != nil {
		return nil, fmt.Errorf("list databases: %w", err)
	}
	want := slices.Clone(Databases)
	if !slices.Contains(want, e.appDB()) {
		want = append([]string{e.appDB()}, want...)
	}
	var out []string
	for _, d := range want {
		if slices.Contains(have, d) {
			out = append(out, d)
		}
	}
	if !slices.Contains(out, e.appDB()) {
		return nil, fmt.Errorf("the %s database doesn't exist", e.appDB())
	}
	return out, nil
}

func dirSize(p string) int64 {
	var n int64
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return 0
	}
	_ = filepath.WalkDir(real, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// copySQLite puts a consistent copy of a live SQLite database into the
// spool: sqlite3's online backup into memory (RAMDir), then encrypted. It
// falls back to copying the database and its WAL when sqlite3 isn't
// installed.
func (e *Engine) copySQLite(ctx context.Context, sp *spool, sq sqliteSource) (backupfmt.Item, []string, string, error) {
	src := e.path(sq.Path)
	path := "sqlite" + sq.Path
	item := backupfmt.Item{Type: "sqlite", Name: sq.Path, Path: path, Description: sq.Description, Restore: "restore"}
	var note string
	if e.SQLiteBackup != nil {
		ram := e.RAMDir
		if ram == "" {
			ram = "/dev/shm"
		}
		tmpDir, err := os.MkdirTemp(ram, "easyims-backup-")
		if err == nil {
			defer os.RemoveAll(tmpDir)
			tmp := filepath.Join(tmpDir, "copy.db")
			if err = e.SQLiteBackup(ctx, src, tmp); err == nil {
				f, err := os.Open(tmp)
				if err != nil {
					return item, nil, "", err
				}
				n, err := sp.put(path, f)
				_ = f.Close()
				_ = os.Remove(tmp)
				item.Bytes = n
				return item, []string{path}, "", err
			}
		}
		note = fmt.Sprintf("%s was copied file by file (%v): install sqlite3 for a consistent online copy", sq.Path, err)
	} else {
		note = sq.Path + " was copied file by file: install sqlite3 for a consistent online copy"
	}
	var names []string
	for _, suffix := range []string{"", "-wal"} {
		f, err := os.Open(src + suffix)
		if errors.Is(err, os.ErrNotExist) && suffix != "" {
			continue
		}
		if err != nil {
			return item, nil, "", err
		}
		n, err := sp.put(path+suffix, f)
		_ = f.Close()
		if err != nil {
			return item, nil, "", err
		}
		item.Bytes += n
		names = append(names, path+suffix)
	}
	return item, names, note, nil
}

func (e *Engine) addSpooled(bw *backupfmt.Writer, sp *spool, name string, meta backupfmt.FileMeta) error {
	r, size, err := sp.open(name)
	if err != nil {
		return err
	}
	defer r.Close()
	return bw.AddFile(name, meta, r, size)
}

// freeName is a backup file name not taken yet.
func (e *Engine) freeName(kind, host string, t time.Time, label string) string {
	for i := 0; ; i++ {
		n := backupfmt.FileName(kind, host, t.Add(time.Duration(i)*time.Second))
		if label != "" {
			ext := backupfmt.Ext(kind)
			n = strings.TrimSuffix(n, ext) + "-" + label + ext
		}
		if _, err := os.Stat(filepath.Join(e.Dir, n)); errors.Is(err, os.ErrNotExist) {
			return n
		}
	}
}
