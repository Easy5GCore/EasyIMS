package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/backupfmt"
)

// StageTTL is how long a verified backup waits for its restore.
const StageTTL = 30 * time.Minute

// stage is a verified full backup waiting to be restored: its files in a
// spool (encrypted to a key in memory), with their archive metadata.
type stage struct {
	id      string
	sp      *spool
	m       backupfmt.Manifest
	entries []stagedEntry
	expires time.Time
	upload  string
	name    string
	// mask hides secrets in the mock restore: its key lives in memory
	// only, for this stage.
	mask    *masker
	itemsMu sync.Mutex
	items   *stageItems
}

type stagedEntry struct {
	name  string
	dir   bool
	mode  int64
	uid   int
	gid   int
	uname string
	gname string
	mtime time.Time
}

func (e *Engine) expireStages() {
	e.stagesMu.Lock()
	defer e.stagesMu.Unlock()
	for id, st := range e.stages {
		if time.Now().After(st.expires) {
			_ = st.sp.remove()
			delete(e.stages, id)
		}
	}
}

func (e *Engine) getStage(id string) (*stage, error) {
	e.expireStages()
	e.stagesMu.Lock()
	defer e.stagesMu.Unlock()
	st, ok := e.stages[id]
	if !ok {
		return nil, fmt.Errorf("%w: the verified backup expired (after %s) or the agent restarted: open the backup again", ErrNotFound, StageTTL)
	}
	return st, nil
}

// DiscardStage forgets a verified backup that won't be restored (the
// preview was closed), with the upload it came from.
func (e *Engine) DiscardStage(id string) error {
	e.stagesMu.Lock()
	st, ok := e.stages[id]
	e.stagesMu.Unlock()
	if !ok {
		return fmt.Errorf("%w: no verified backup %q", ErrNotFound, id)
	}
	e.dropStage(id)
	if st.upload != "" {
		_ = e.DeleteUpload(st.upload)
	}
	return nil
}

// uploadTTL is how long an uploaded backup that no verified backup uses
// is kept (a wrong passphrase can be retried in the meantime).
const uploadTTL = 2 * time.Hour

// Sweep removes expired verified backups and old uploads.
func (e *Engine) Sweep() {
	e.expireStages()
	e.stagesMu.Lock()
	inUse := map[string]bool{}
	for _, st := range e.stages {
		if st.upload != "" {
			inUse[st.upload+".upload"] = true
		}
	}
	e.stagesMu.Unlock()
	ents, _ := os.ReadDir(e.dir("uploads"))
	for _, x := range ents {
		if fi, err := x.Info(); err == nil && !inUse[x.Name()] && time.Since(fi.ModTime()) > uploadTTL {
			_ = os.Remove(filepath.Join(e.dir("uploads"), x.Name()))
		}
	}
}

// RunSweeper calls Sweep every interval until ctx ends.
func (e *Engine) RunSweeper(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.Sweep()
		}
	}
}

func (e *Engine) dropStage(id string) {
	e.stagesMu.Lock()
	defer e.stagesMu.Unlock()
	if st, ok := e.stages[id]; ok {
		_ = st.sp.remove()
		delete(e.stages, id)
	}
}

// Inspect decrypts a full backup (an upload or a stored one), verifies
// every checksum and stages it for a restore. Nothing on the host changes.
func (e *Engine) Inspect(ctx context.Context, upload, name, passphrase string) (*agentapi.BackupInspection, error) {
	if passphrase == "" {
		return nil, fmt.Errorf("%w: enter the backup's passphrase or age identity", ErrInvalid)
	}
	f, err := e.Open(name, upload)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		need := fi.Size()*8 + 256<<20
		if free, err := freeBytes(e.Dir); err == nil && free < need {
			return nil, fmt.Errorf("not enough free space in %s to verify this backup: about %s needed, %s free", e.Dir, fmtBytes(need), fmtBytes(free))
		}
	}
	e.expireStages()
	r, err := backupfmt.Open(f, passphrase)
	if err != nil {
		return nil, err
	}
	m := r.Manifest()
	if m.Kind != backupfmt.KindFull {
		return nil, fmt.Errorf("%w: this is a subscriber backup: restore it on the Subscribers page", ErrInvalid)
	}
	id := randomID()
	sp, err := newSpool(e.dir("staging/" + id))
	if err != nil {
		return nil, err
	}
	st := &stage{id: id, sp: sp, m: m, upload: upload, name: name, mask: newMasker(newMaskKey())}
	ok := false
	defer func() {
		if !ok {
			_ = sp.remove()
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		en, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		h := en.Header
		se := stagedEntry{name: strings.TrimSuffix(h.Name, "/"), dir: h.Typeflag == '5', mode: h.Mode, uid: h.Uid, gid: h.Gid,
			uname: h.Uname, gname: h.Gname, mtime: h.ModTime}
		if !se.dir {
			if _, err := sp.put(se.name, en.Body); err != nil {
				return nil, err
			}
		}
		st.entries = append(st.entries, se)
	}
	for _, it := range m.Contents {
		switch it.Type {
		case "database", "sqlite", "key":
			if !sp.has(it.Path) {
				return nil, fmt.Errorf("%w: %s is listed in the manifest but missing", backupfmt.ErrChecksum, it.Path)
			}
		}
	}
	st.expires = time.Now().Add(StageTTL)
	e.stagesMu.Lock()
	if e.stages == nil {
		e.stages = map[string]*stage{}
	}
	e.stages[id] = st
	e.stagesMu.Unlock()
	ok = true
	return &agentapi.BackupInspection{Stage: id, Expires: st.expires, Manifest: m, Host: e.hostCheck(m.Host), Version: e.Version,
		Warnings: e.warnings(m)}, nil
}

// hostCheck compares the backup's host with this one.
func (e *Engine) hostCheck(src *backupfmt.HostFacts) agentapi.BackupHostCheck {
	here := e.hostFacts()
	out := agentapi.BackupHostCheck{Hostname: here.Hostname, Missing: []string{}}
	if src == nil {
		return out
	}
	out.SameHostname = src.Hostname == here.Hostname
	out.SameMachine = src.MachineID != "" && src.MachineID == here.MachineID
	have := map[string]bool{}
	for _, i := range here.Interfaces {
		for _, a := range i.Addresses {
			have[strings.Split(a, "/")[0]] = true
		}
	}
	for _, i := range src.Interfaces {
		for _, a := range i.Addresses {
			if ip := strings.Split(a, "/")[0]; !have[ip] && !slices.Contains(out.Missing, ip) {
				out.Missing = append(out.Missing, ip)
			}
		}
	}
	out.SameAddresses = len(out.Missing) == 0
	return out
}

// warnings are what the operator should know before restoring m here.
func (e *Engine) warnings(m backupfmt.Manifest) []string {
	w := []string{}
	if m.EasyIMSVersion != e.Version {
		w = append(w, fmt.Sprintf("Made by EasyIMS %s; this host runs %s. The restored database is brought up to this version when easyims-api starts; a backup from a newer version may not work on an older one.",
			m.EasyIMSVersion, e.Version))
	}
	hc := e.hostCheck(m.Host)
	if m.Host != nil && !hc.SameMachine {
		w = append(w, fmt.Sprintf("Made on %s, another machine. The network settings in the backup are not applied: if they differ from this host's they wait on the Network page. An IMS deployment that uses addresses this host lacks fails until they are fixed.", m.Hostname))
	}
	if !hc.SameAddresses {
		w = append(w, "Addresses the backup's host had are missing here: "+strings.Join(hc.Missing, ", ")+".")
	}
	if !m.Options.IncludeHistory {
		w = append(w, "Call traces and job history were not included: after the restore they are empty (job and trace lists start again).")
	}
	w = append(w, m.Notes...)
	return w
}
