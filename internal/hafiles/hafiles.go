// Package hafiles copies the IMS state that does not live in MariaDB from
// the active node of a pair to the standby, over the pair link (ha0): the
// voicemail spool, the SQLite stores of the SMSC, the MMSC and Asterisk, the
// MMS content, the Ut server's certificate, the charging gateway's record
// spool and the S-CSCF's record of the stored service profiles. MariaDB
// replicates everything else (the module's hadb).
//
// The active node serves the files (filesync.Server on its link address,
// port network.FileSyncPort, a token derived from the pair key, answered
// only while the node is active); the standby passes every 30 s and never
// while it is, or is becoming, active: the network part's Activate pauses
// the passes first (Network).
package hafiles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/filesync"
	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"

	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
	"github.com/paulmataruso/easyims/internal/network"
)

// Paths are the single files the pair copies. A file missing on the
// active is left alone on the standby.
var Paths = []string{
	// The S-CSCF drops every stored registration at start when this record
	// differs from the HSS's default iFC (packaging/kamailio/
	// scscf-profile-reset): without it a promoted node would make every
	// phone register again.
	"/var/lib/easyims/scscf-default-ifc.sha256",
	// The charging gateway's record spool (append only).
	"/var/lib/private/easyims-chfgw/records.jsonl",
	"/var/lib/vectorcore-smsc/smsc.db",
	"/var/lib/vectorcore-mmsc/mmsc.db",
	"/var/lib/asterisk/astdb.sqlite3",
	"/var/lib/asterisk-voicemail/astdb.sqlite3",
	"/var/lib/asterisk-conference/astdb.sqlite3",
	// The link's chrony source (the linked core's NTP service): the standby
	// keeps the same time source; its agent reloads chrony on a change.
	"/etc/chrony/sources.d/easyims-core.sources",
}

// Snapshotted are the Paths that are SQLite databases: read through
// SQLite's online backup, so a busy database is copied consistently.
var Snapshotted = []string{
	"/var/lib/vectorcore-smsc/smsc.db",
	"/var/lib/vectorcore-mmsc/mmsc.db",
	"/var/lib/asterisk/astdb.sqlite3",
	"/var/lib/asterisk-voicemail/astdb.sqlite3",
	"/var/lib/asterisk-conference/astdb.sqlite3",
}

// Trees are the directory trees the pair copies. A file that vanished on
// the active goes to the standby's trash (TrashDir), and a pass that would
// trash a large part of a tree is refused (an alert).
var Trees = []string{
	"/var/lib/asterisk-voicemail/spool",
	// A DynamicUser service's state directory (systemd hands it to the
	// dynamic user at the service's start).
	"/var/lib/private/easyims-mmtel",
	"/var/lib/vectorcore-mmsc/store",
}

// TrashDir keeps what vanished from a tree on the active for 30 days.
var TrashDir = "/var/lib/easyims/ha/trash"

// MaxSize bounds one file (MMS content, the record spool).
const MaxSize = 64 << 20

// Interval is how often a standby passes.
const Interval = 30 * time.Second

// StatusFile is the last pass's result, for the HA page and the alerts.
var StatusFile = hanode.RunDir + "/filesync.json"

// Status is a standby's file sync state.
type Status struct {
	At      time.Time `json:"at"`
	OK      bool      `json:"ok"`
	Error   string    `json:"error,omitempty"`
	Checked int       `json:"checked"`
	Written int       `json:"written"`
	Trashed int       `json:"trashed"`
	// Refused are the trees whose deletions the guard refused.
	Refused []string `json:"refused,omitempty"`
	// LastOK is the last pass that succeeded.
	LastOK time.Time `json:"last_ok"`
}

// ReadStatus reads the published status (false: none).
func ReadStatus() (Status, bool) {
	b, err := os.ReadFile(StatusFile)
	if err != nil {
		return Status{}, false
	}
	var s Status
	if json.Unmarshal(b, &s) != nil {
		return Status{}, false
	}
	return s, true
}

// Snapshot reads an SQLite database consistently: sqlite3's .backup to a
// temporary file. Without sqlite3 the file is read as it is.
func Snapshot(ctx context.Context, path string) ([]byte, error) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		return os.ReadFile(path)
	}
	dir, err := os.MkdirTemp("", "easyims-hafiles-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	dst := filepath.Join(dir, "snap.db")
	cmd := exec.CommandContext(ctx, "sqlite3", "-cmd", ".timeout 15000", path, ".backup '"+dst+"'")
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("sqlite3 .backup %s: %v: %s", path, err, out)
	}
	return os.ReadFile(dst)
}

// Files is the file part of a pair node.
type Files struct {
	node   hanode.Node
	token  string
	log    *slog.Logger
	marker string

	// Root prefixes every path (tests).
	Root string
	// Source replaces the peer (tests).
	Source filesync.Source

	mu      sync.Mutex
	paused  bool
	cancel  context.CancelFunc
	running chan struct{}
	last    Status
}

// New returns the file part of node (key: the pair key).
func New(node hanode.Node, key []byte, log *slog.Logger) *Files {
	if log == nil {
		log = slog.Default()
	}
	return &Files{node: node, token: filesync.Token(key), log: log, marker: hanode.ActiveMarker}
}

func (f *Files) snapshots() map[string]func(context.Context, string) ([]byte, error) {
	out := map[string]func(context.Context, string) ([]byte, error){}
	for _, p := range Snapshotted {
		out[p] = Snapshot
	}
	return out
}

// Handler serves this node's files to the standby while this node is
// active (503 otherwise: a standby never serves its copy).
func (f *Files) Handler() http.Handler {
	srv := &filesync.Server{Paths: Paths, Trees: Trees, Root: f.Root, Token: f.token, MaxSize: MaxSize, Snapshots: f.snapshots(), Log: f.log}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !f.active() {
			http.Error(w, "this node is not active", http.StatusServiceUnavailable)
			return
		}
		srv.ServeHTTP(w, r)
	})
}

func (f *Files) active() bool {
	_, err := os.Stat(f.marker)
	return err == nil
}

// Serve listens on this node's link address until ctx ends (retrying while
// ha0 is not up yet).
func (f *Files) Serve(ctx context.Context) {
	addr := net.JoinHostPort(f.node.Link.String(), strconv.Itoa(network.FileSyncPort))
	hs := &http.Server{Handler: f.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	for ctx.Err() == nil {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			f.log.Debug("file sync: the pair link is not up yet", "addr", addr, "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		if err := hs.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			f.log.Warn("file sync server stopped", "err", err)
		}
	}
}

func (f *Files) syncer() *filesync.Syncer {
	src := f.Source
	if src == nil {
		base := "http://" + net.JoinHostPort(f.node.Peer.Link.String(), strconv.Itoa(network.FileSyncPort))
		src = filesync.HTTPSource{Base: base, Token: f.token, MaxSize: MaxSize, Client: &http.Client{Timeout: 2 * time.Minute}}
	}
	return &filesync.Syncer{Source: src, Paths: Paths, Trees: Trees, Root: f.Root, TrashDir: TrashDir, MaxSize: MaxSize, Log: f.log}
}

// Pause stops the passes (the node is becoming active): a running pass is
// cancelled and waited for. Resume undoes it.
func (f *Files) Pause() {
	f.mu.Lock()
	f.paused = true
	cancel, running := f.cancel, f.running
	f.mu.Unlock()
	if cancel != nil {
		cancel()
		<-running
	}
}

// Resume allows the passes again (the node is not active).
func (f *Files) Resume() {
	f.mu.Lock()
	f.paused = false
	f.mu.Unlock()
}

// Pass runs one standby pass unless the node is active or paused.
func (f *Files) Pass(ctx context.Context) (filesync.Result, error) {
	f.mu.Lock()
	if f.paused || f.active() {
		f.mu.Unlock()
		return filesync.Result{}, nil
	}
	pctx, cancel := context.WithCancel(ctx)
	running := make(chan struct{})
	f.cancel, f.running = cancel, running
	f.mu.Unlock()
	defer func() {
		cancel()
		f.mu.Lock()
		f.cancel, f.running = nil, nil
		f.mu.Unlock()
		close(running)
	}()
	// systemd wants /var/lib/private to be root's alone.
	if err := os.MkdirAll(filepath.Join(f.Root, "/var/lib/private"), 0o700); err != nil {
		return filesync.Result{}, err
	}
	res, err := f.syncer().Pass(pctx)
	f.publish(res, err)
	return res, err
}

func (f *Files) publish(res filesync.Result, err error) {
	f.mu.Lock()
	s := Status{At: time.Now().UTC(), OK: err == nil, Checked: res.Checked, Written: len(res.Changed), Trashed: len(res.Trashed),
		Refused: res.Refused, LastOK: f.last.LastOK}
	if err != nil {
		s.Error = err.Error()
	} else {
		s.LastOK = s.At
	}
	f.last = s
	f.mu.Unlock()
	if b, merr := json.Marshal(s); merr == nil {
		tmp := StatusFile + ".tmp"
		if os.WriteFile(tmp, b, 0o644) == nil {
			_ = os.Rename(tmp, StatusFile)
		}
	}
	switch {
	case errors.Is(err, filesync.ErrMassDelete):
		f.log.Error("file sync: refused to trash files the active no longer lists", "trees", res.Refused)
	case err != nil:
		f.log.Warn("file sync pass failed", "err", err)
	}
}

// Run passes every Interval until ctx ends.
func (f *Files) Run(ctx context.Context) {
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		_, _ = f.Pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Network is the node's ha.Network with the file passes paused before the
// node becomes active and allowed again once it is not.
type Network struct {
	ha.Network
	Files *Files
}

// Activate pauses the passes, then activates.
func (n Network) Activate(ctx context.Context, cost int) error {
	n.Files.Pause()
	return n.Network.Activate(ctx, cost)
}

// Standby makes the node standby, then allows the passes.
func (n Network) Standby(ctx context.Context, role ha.Role) error {
	err := n.Network.Standby(ctx, role)
	if err == nil {
		n.Files.Resume()
	}
	return err
}

// Release gives the service up, then allows the passes.
func (n Network) Release(ctx context.Context) error {
	err := n.Network.Release(ctx)
	if err == nil {
		n.Files.Resume()
	}
	return err
}

// ReleaseStaged is Release with the controller's early notice (ha.StagedReleaser):
// the wrapped network calls held once the addresses are off. One that cannot
// stage calls held after the whole release, which is Release as it was.
func (n Network) ReleaseStaged(ctx context.Context, held func(context.Context) error) error {
	var err error
	if sr, ok := n.Network.(ha.StagedReleaser); ok {
		err = sr.ReleaseStaged(ctx, held)
	} else if err = n.Network.Release(ctx); err == nil && held != nil {
		err = held(ctx)
	}
	if err == nil {
		n.Files.Resume()
	}
	return err
}

// Kill gives the service up at once; the passes resume at the next
// Standby.
func (n Network) Kill(ctx context.Context) error { return n.Network.Kill(ctx) }

var (
	_ ha.Network        = Network{}
	_ ha.StagedReleaser = Network{}
)

// LinkAddr is the address the file server listens on (tests).
func LinkAddr(n hanode.Node) netip.AddrPort {
	return netip.AddrPortFrom(n.Link, network.FileSyncPort)
}
