package backup

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/backupfmt"
)

const statusName = "restore-status.json"

var restorePhases = []struct{ name, title string }{
	{"verify", "Verify the backup"},
	{"safety_copy", "Back up this host first (safety copy)"},
	{"stop", "Stop the IMS and EasyIMS services"},
	{"databases", "Restore the databases"},
	{"files", "Restore configuration and state files"},
	{"sqlite", "Restore the SMSC, Asterisk and Grafana databases"},
	{"key", "Restore the encryption key"},
	{"start", "Start the services"},
	{"deploy", "Deploy the restored IMS configuration (easyims-api)"},
}

// The settings EasyIMS keeps for this host across a restore (see
// fixupAppDB).
const (
	networkModelSetting    = "network.model"
	networkRestoredSetting = "network.restored"
)

// TokenHash is the hash a restore's status token is checked against.
func TokenHash(token string) string {
	h := sha256.Sum256([]byte("easyims-restore:" + token))
	return hex.EncodeToString(h[:])
}

// CheckToken reports whether token opens st.
func CheckToken(st *agentapi.RestoreStatus, token string) bool {
	return st != nil && token != "" && subtle.ConstantTimeCompare([]byte(TokenHash(token)), []byte(st.TokenHash)) == 1
}

// Status returns the last restore's status, or nil.
func (e *Engine) Status() (*agentapi.RestoreStatus, error) {
	e.statusMu.Lock()
	defer e.statusMu.Unlock()
	return e.readStatus()
}

func (e *Engine) readStatus() (*agentapi.RestoreStatus, error) {
	b, err := os.ReadFile(filepath.Join(e.Dir, statusName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st agentapi.RestoreStatus
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (e *Engine) saveStatus(st *agentapi.RestoreStatus) {
	e.statusMu.Lock()
	defer e.statusMu.Unlock()
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	p := filepath.Join(e.Dir, statusName)
	if err := os.WriteFile(p+".tmp", append(b, '\n'), 0o600); err == nil {
		_ = os.Rename(p+".tmp", p)
	}
}

func (e *Engine) setPhase(st *agentapi.RestoreStatus, name, state, detail string) {
	now := time.Now().UTC()
	for i := range st.Phases {
		p := &st.Phases[i]
		if p.Name != name {
			continue
		}
		if state == "running" && p.Started == nil {
			p.Started = &now
		}
		if state == "done" || state == "failed" || state == "skipped" {
			if p.Started == nil {
				p.Started = &now
			}
			p.Finished = &now
		}
		p.State = state
		if detail != "" {
			p.Detail = detail
		}
	}
	e.saveStatus(st)
}

// StartRestore starts restoring a staged full backup in the background.
// The caller must have shown the operator what the backup holds; the
// host's name, typed by the operator, confirms it.
func (e *Engine) StartRestore(req agentapi.RestoreStartRequest) (*agentapi.RestoreStarted, error) {
	st, err := e.getStage(req.Stage)
	if err != nil {
		return nil, err
	}
	host := e.Hostname()
	if strings.TrimSpace(req.ConfirmHostname) != host {
		return nil, fmt.Errorf("%w: type this host's name, %s, to confirm the restore", ErrInvalid, host)
	}
	if err := backupfmt.CheckSecret(req.Passphrase); err != nil {
		// The safety copy is encrypted to the same passphrase or key.
		return nil, fmt.Errorf("%w: %v (the safety copy made first is encrypted with it)", ErrInvalid, err)
	}
	if !e.mu.TryLock() {
		return nil, ErrBusy
	}
	token := randomID() + randomID()
	now := time.Now().UTC()
	status := &agentapi.RestoreStatus{ID: randomID(), State: agentapi.RestoreRunning, Actor: req.Actor, ActorIP: req.ActorIP, Started: now,
		Warnings: []string{}, TokenHash: TokenHash(token),
		Source: agentapi.RestoreSource{Name: st.name, Hostname: st.m.Hostname, Created: st.m.Created, CreatedBy: st.m.CreatedBy, EasyIMSVersion: st.m.EasyIMSVersion}}
	if status.Source.Name == "" {
		status.Source.Name = "uploaded file"
	}
	for _, p := range restorePhases {
		status.Phases = append(status.Phases, agentapi.RestorePhase{Name: p.name, Title: p.title, State: "pending"})
	}
	e.setPhase(status, "verify", "done", fmt.Sprintf("%d entries, every checksum matches", len(st.entries)))
	go func() {
		defer e.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Hour)
		defer cancel()
		e.runRestore(ctx, st, req.Passphrase, status)
	}()
	return &agentapi.RestoreStarted{ID: status.ID, Token: token}, nil
}

func (e *Engine) runRestore(ctx context.Context, st *stage, passphrase string, status *agentapi.RestoreStatus) {
	log := e.log().With("restore", status.ID)
	var stopped []string
	fail := func(phase string, err error) {
		log.Error("restore failed", "phase", phase, "err", err)
		e.setPhase(status, phase, "failed", err.Error())
		status.State = agentapi.RestoreFailed
		status.Error = err.Error()
		if len(stopped) > 0 {
			// Bring back what was stopped, so the host isn't left down.
			for _, u := range startOrder(stopped) {
				if err := e.Units.Start(ctx, u); err != nil {
					status.Warnings = append(status.Warnings, fmt.Sprintf("start %s: %v", u, err))
				}
			}
		}
		now := time.Now().UTC()
		status.Finished = &now
		e.saveStatus(status)
	}

	// 1. A safety copy of the host as it is.
	e.setPhase(status, "safety_copy", "running", "")
	safety := CreateOptions{Passphrase: passphrase}
	if backupfmt.IsIdentity(passphrase) {
		// Restored from an age identity: the safety copy goes to its key.
		pub, err := backupfmt.RecipientsOf(passphrase)
		if err != nil {
			fail("safety_copy", err)
			return
		}
		safety = CreateOptions{Recipient: pub}
	}
	safety.CreatedBy = "restore (" + status.Actor + ")"
	safety.Label = "pre-restore"
	info, err := e.create(ctx, safety, nil)
	if err != nil {
		fail("safety_copy", fmt.Errorf("the safety copy failed, so nothing was changed: %w", err))
		return
	}
	status.SafetyCopy = info.Name
	e.setPhase(status, "safety_copy", "done", fmt.Sprintf("%s (%s), encrypted the same way", info.Name, fmtBytes(info.Size)))
	log.Info("restore: safety copy made", "name", info.Name)

	// 2. Stop what uses the data.
	e.setPhase(status, "stop", "running", "")
	active, err := e.Units.Active(ctx, stopPatterns)
	if err != nil {
		fail("stop", err)
		return
	}
	for _, u := range stopOrder(active) {
		if err := e.Units.Stop(ctx, u); err != nil {
			fail("stop", fmt.Errorf("stop %s: %w", u, err))
			return
		}
		stopped = append(stopped, u)
		e.saveStatus(status)
	}
	e.setPhase(status, "stop", "done", strings.Join(stopped, ", "))

	// 3. Databases.
	e.setPhase(status, "databases", "running", "")
	before, err := e.setting(ctx, networkModelSetting)
	if err != nil {
		fail("databases", err)
		return
	}
	var restored []string
	for _, it := range st.m.Contents {
		if it.Type != "database" {
			continue
		}
		e.setPhase(status, "databases", "running", "Restoring "+it.Name)
		r, _, err := st.sp.open(it.Path)
		if err != nil {
			fail("databases", err)
			return
		}
		err = e.DB.Load(ctx, r)
		_ = r.Close()
		if err != nil {
			fail("databases", fmt.Errorf("restore database %s: %w", it.Name, err))
			return
		}
		restored = append(restored, it.Name)
	}
	if have, err := e.DB.Databases(ctx); err == nil {
		for _, d := range Databases {
			if slices.Contains(have, d) && !slices.Contains(restored, d) {
				status.Warnings = append(status.Warnings, fmt.Sprintf("Database %s exists on this host but not in the backup: it was left as it is.", d))
			}
		}
	}
	pending, err := e.fixupAppDB(ctx, before, st.m)
	if err != nil {
		fail("databases", err)
		return
	}
	status.NetworkPending = pending
	e.setPhase(status, "databases", "done", strings.Join(restored, ", ")+"; everyone was signed out")

	// 4. Files.
	e.setPhase(status, "files", "running", "")
	n, kept, warn, err := e.restoreFiles(st)
	status.Warnings = append(status.Warnings, warn...)
	if err != nil {
		fail("files", err)
		return
	}
	filesDetail := fmt.Sprintf("%d files", n)
	if kept > 0 {
		filesDetail += fmt.Sprintf("; %d kept as this host has them (listen address, firewall, network change records)", kept)
	}
	e.setPhase(status, "files", "done", filesDetail)

	// 5. SQLite databases.
	e.setPhase(status, "sqlite", "running", "")
	names, warn, err := e.restoreSQLite(st)
	status.Warnings = append(status.Warnings, warn...)
	if err != nil {
		fail("sqlite", err)
		return
	}
	if len(names) == 0 {
		e.setPhase(status, "sqlite", "skipped", "none in the backup")
	} else {
		e.setPhase(status, "sqlite", "done", strings.Join(names, ", "))
	}

	// 6. The key, sealed again for this host.
	e.setPhase(status, "key", "running", "")
	r, _, err := st.sp.open(kekEntry)
	if err != nil {
		fail("key", err)
		return
	}
	kek, err := io.ReadAll(io.LimitReader(r, 4096))
	_ = r.Close()
	if err == nil {
		err = e.KEK.Write(ctx, kek)
	}
	clear(kek)
	if err != nil {
		fail("key", fmt.Errorf("restore the encryption key: %w", err))
		return
	}
	e.setPhase(status, "key", "done", "sealed with systemd-creds for this host")

	// 7. Start the services again; easyims-api deploys when it starts.
	e.setPhase(status, "start", "running", "")
	order := startOrder(stopped)
	if !slices.Contains(order, "easyims-api.service") {
		order = append(order, "easyims-api.service")
	}
	status.State = agentapi.RestoreAwaitingDeploy
	e.setPhase(status, "deploy", "pending", "Waiting for easyims-api to start")
	var startWarn []string
	for _, u := range order {
		if err := e.Units.Start(ctx, u); err != nil {
			startWarn = append(startWarn, fmt.Sprintf("%s: %v", u, err))
		}
	}
	status.Warnings = append(status.Warnings, startWarn...)
	detail := strings.Join(order, ", ")
	if len(startWarn) > 0 {
		detail += " (some failed to start; the deployment starts them with the restored configuration)"
	}
	e.setPhase(status, "start", "done", detail)
	log.Info("restore: files and databases restored; waiting for easyims-api to deploy")
	e.dropStage(st.id)
	if st.upload != "" {
		_ = e.DeleteUpload(st.upload)
	}
}

// Report records easyims-api's deployment after a restore.
func (e *Engine) Report(r agentapi.RestoreReport) (*agentapi.RestoreStatus, error) {
	st, err := e.Status()
	if err != nil {
		return nil, err
	}
	if st == nil || st.ID != r.ID {
		return nil, ErrNotFound
	}
	switch r.State {
	case agentapi.RestoreDeploying:
		st.State, st.DeployJobID = r.State, r.DeployJobID
		e.setPhase(st, "deploy", "running", r.Detail)
		return st, nil
	case agentapi.RestoreDone:
		state := "done"
		if r.DeployJobID == 0 && st.DeployJobID == 0 {
			state = "skipped"
		}
		st.State = r.State
		if r.DeployJobID != 0 {
			st.DeployJobID = r.DeployJobID
		}
		e.setPhase(st, "deploy", state, r.Detail)
	case agentapi.RestoreDeployFailed:
		st.State, st.Error = r.State, r.Error
		if r.DeployJobID != 0 {
			st.DeployJobID = r.DeployJobID
		}
		e.setPhase(st, "deploy", "failed", r.Error)
	default:
		return nil, fmt.Errorf("%w: state %q", ErrInvalid, r.State)
	}
	now := time.Now().UTC()
	st.Finished = &now
	e.saveStatus(st)
	return st, nil
}

// stopOrder stops easyims-api first: it writes to the databases.
func stopOrder(units []string) []string {
	out := []string{}
	if slices.Contains(units, "easyims-api.service") {
		out = append(out, "easyims-api.service")
	}
	for _, u := range units {
		if u != "easyims-api.service" {
			out = append(out, u)
		}
	}
	return out
}

// startOrder starts easyims-api last.
func startOrder(units []string) []string {
	var out []string
	for _, u := range units {
		if u != "easyims-api.service" {
			out = append(out, u)
		}
	}
	if slices.Contains(units, "easyims-api.service") {
		out = append(out, "easyims-api.service")
	}
	return out
}

func sqlQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\x00", `\0`, "\n", `\n`, "\r", `\r`, "\x1a", `\Z`)
	return "'" + r.Replace(s) + "'"
}

// setting reads an app_settings value ("" when unset).
func (e *Engine) setting(ctx context.Context, name string) (string, error) {
	out, err := e.DB.Query(ctx, fmt.Sprintf("SELECT HEX(value) FROM `%s`.app_settings WHERE name = %s", e.appDB(), sqlQuote(name)))
	if err != nil {
		if strings.Contains(err.Error(), "doesn't exist") || strings.Contains(err.Error(), "Unknown database") {
			return "", nil
		}
		return "", err
	}
	b, err := hex.DecodeString(strings.TrimSpace(out))
	if err != nil {
		return "", fmt.Errorf("read setting %s: %w", name, err)
	}
	return string(b), nil
}

func sameJSON(a, b string) bool {
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return a == b
	}
	return reflect.DeepEqual(x, y)
}

// fixupAppDB adjusts the restored EasyIMS database to this host: every
// sign-in session ends, and the host's own network settings stay in force.
// When the backup's network settings differ, they are kept as a pending
// restored model the Network page offers to apply (with its usual
// confirmation). It reports whether they are pending.
func (e *Engine) fixupAppDB(ctx context.Context, before string, m backupfmt.Manifest) (bool, error) {
	db := "`" + e.appDB() + "`"
	stmts := []string{"DELETE FROM " + db + ".sessions;", "DELETE FROM " + db + ".app_settings WHERE name = " + sqlQuote(networkRestoredSetting) + ";"}
	after, err := e.setting(ctx, networkModelSetting)
	if err != nil {
		return false, err
	}
	pending := false
	if after != "" && (before == "" || !sameJSON(before, after)) {
		pending = true
		val, _ := json.Marshal(map[string]any{"model": json.RawMessage(after), "hostname": m.Hostname, "created": m.Created})
		stmts = append(stmts, fmt.Sprintf("INSERT INTO %s.app_settings (name, value) VALUES (%s, CONVERT(UNHEX('%s') USING utf8mb4));",
			db, sqlQuote(networkRestoredSetting), hex.EncodeToString(val)))
		if before != "" {
			stmts = append(stmts, fmt.Sprintf("UPDATE %s.app_settings SET value = CONVERT(UNHEX('%s') USING utf8mb4) WHERE name = %s;",
				db, hex.EncodeToString([]byte(before)), sqlQuote(networkModelSetting)))
		} else {
			stmts = append(stmts, "DELETE FROM "+db+".app_settings WHERE name = "+sqlQuote(networkModelSetting)+";")
		}
	}
	if _, err := e.DB.Query(ctx, strings.Join(stmts, "\n")); err != nil {
		return false, fmt.Errorf("adjust the restored %s database: %w", e.appDB(), err)
	}
	return pending, nil
}

// sourceOf finds the directory source a backed-up path belongs to.
func sourceOf(hostPath string) (*dirSource, string, bool) {
	for i := range dirSources {
		s := &dirSources[i]
		if hostPath == s.Path {
			return s, "", true
		}
		if rel, ok := strings.CutPrefix(hostPath, s.Path+"/"); ok {
			return s, rel, true
		}
	}
	return nil, "", false
}

// owner resolves an entry's owner on this host: by name, else the
// owner of fallback (the directory it goes into).
func owner(en stagedEntry, fallback string) (int, int) {
	uid, gid := -1, -1
	if en.uname == "root" || (en.uname == "" && en.uid == 0) {
		uid = 0
	} else if u, err := user.Lookup(en.uname); err == nil && en.uname != "" {
		uid, _ = strconv.Atoi(u.Uid)
	}
	if en.gname == "root" || (en.gname == "" && en.gid == 0) {
		gid = 0
	} else if g, err := user.LookupGroup(en.gname); err == nil && en.gname != "" {
		gid, _ = strconv.Atoi(g.Gid)
	}
	if uid < 0 || gid < 0 {
		if fi, err := os.Stat(fallback); err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				if uid < 0 {
					uid = int(st.Uid)
				}
				if gid < 0 {
					gid = int(st.Gid)
				}
			}
		}
	}
	return max(uid, 0), max(gid, 0)
}

// writeEntry writes a staged file to dst (through a temporary file renamed
// into place) with its owner, mode and time.
func (e *Engine) writeEntry(st *stage, en stagedEntry, dst, ownerFallback string) error {
	r, _, err := st.sp.open(en.name)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	tmp := dst + ".easyims-restore"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		uid, gid := owner(en, ownerFallback)
		err = os.Chown(tmp, uid, gid)
	}
	if err == nil {
		err = os.Chmod(tmp, os.FileMode(en.mode&0o7777))
	}
	if err == nil {
		_ = os.Chtimes(tmp, en.mtime, en.mtime)
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// restoreFiles writes the backed-up directories' files back, except the
// paths kept from this host. It returns how many files it wrote and how
// many it left as this host has them.
func (e *Engine) restoreFiles(st *stage) (int, int, []string, error) {
	n, kept := 0, 0
	var warn []string
	for _, en := range st.entries {
		hostPath, ok := strings.CutPrefix(en.name, "files")
		if !ok || !strings.HasPrefix(hostPath, "/") {
			continue
		}
		src, rel, ok := sourceOf(hostPath)
		if !ok {
			warn = append(warn, fmt.Sprintf("%s is not a path EasyIMS restores: skipped", hostPath))
			continue
		}
		if rel != "" && (skipped(rel, src.KeepHost) || skipped(rel, src.Skip)) {
			if !en.dir && skipped(rel, src.KeepHost) {
				kept++
			}
			continue
		}
		root := e.path(src.Path)
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			if err := os.MkdirAll(root, 0o750); err != nil {
				return n, kept, warn, err
			}
			real = root
		}
		dst := filepath.Join(real, filepath.FromSlash(rel))
		if en.dir {
			if err := os.MkdirAll(dst, 0o750); err != nil {
				return n, kept, warn, err
			}
			if rel != "" || real == root {
				uid, gid := owner(en, filepath.Dir(dst))
				_ = os.Chown(dst, uid, gid)
				_ = os.Chmod(dst, os.FileMode(en.mode&0o7777))
			}
			continue
		}
		if err := e.writeEntry(st, en, dst, real); err != nil {
			return n, kept, warn, fmt.Errorf("restore %s: %w", hostPath, err)
		}
		n++
	}
	return n, kept, warn, nil
}

// restoreSQLite puts the SQLite databases back (their services are
// stopped). A stale WAL of the replaced database is removed first, or
// SQLite would replay it onto the restored one.
func (e *Engine) restoreSQLite(st *stage) ([]string, []string, error) {
	var names, warn []string
	for _, en := range st.entries {
		hostPath, ok := strings.CutPrefix(en.name, "sqlite")
		if !ok || en.dir || strings.HasSuffix(hostPath, "-wal") {
			continue
		}
		if !slices.ContainsFunc(e.sqliteSources(), func(s sqliteSource) bool { return s.Path == hostPath }) &&
			!strings.HasPrefix(hostPath, "/var/lib/asterisk") {
			warn = append(warn, fmt.Sprintf("%s is not a database EasyIMS restores: skipped", hostPath))
			continue
		}
		dst := e.path(hostPath)
		if _, err := os.Stat(filepath.Dir(dst)); err != nil {
			warn = append(warn, fmt.Sprintf("%s was not restored: %s doesn't exist on this host (is the software installed?)", hostPath, filepath.Dir(hostPath)))
			continue
		}
		for _, sfx := range []string{"-wal", "-shm", "-journal"} {
			_ = os.Remove(dst + sfx)
		}
		if err := e.writeEntry(st, en, dst, filepath.Dir(dst)); err != nil {
			return names, warn, fmt.Errorf("restore %s: %w", hostPath, err)
		}
		if i := slices.IndexFunc(st.entries, func(x stagedEntry) bool { return x.name == en.name+"-wal" }); i >= 0 {
			if err := e.writeEntry(st, st.entries[i], dst+"-wal", filepath.Dir(dst)); err != nil {
				return names, warn, fmt.Errorf("restore %s-wal: %w", hostPath, err)
			}
		}
		names = append(names, hostPath)
	}
	return names, warn, nil
}
