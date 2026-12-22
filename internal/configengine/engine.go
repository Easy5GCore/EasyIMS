// Package configengine implements the Cockpit-style configuration engine
// (ADR-0014): live files are the source of truth; the GUI view and Advanced
// mode edit one shared draft per component; every change goes through
// review → native validation → snapshot → atomic write → restart/reload →
// verify → commit, with automatic rollback on failure. Changes made outside
// EasyIMS are recorded as "external" revisions and never reverted
// automatically.
package configengine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/catalog"
	"github.com/paulmataruso/easyims/internal/cfgformat"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/secretstore"
	"github.com/paulmataruso/easyims/internal/ws"
)

// Errors.
var (
	ErrUnknownComponent = errors.New("unknown component")
	ErrUnknownFile      = errors.New("file is not managed by this component")
	ErrNoChanges        = errors.New("the draft has no changes")
	ErrConflict         = errors.New("the live file changed since the draft was started")
	ErrValidation       = errors.New("validation failed")
	ErrReservedSecret   = errors.New("reserved secret")
)

// Agent is the subset of the agent client the engine uses.
type Agent interface {
	ReadFile(ctx context.Context, path string) (*agentapi.FileInfo, error)
	StatFiles(ctx context.Context, paths []string) ([]agentapi.FileInfo, error)
	ListFiles(ctx context.Context, dir string) ([]agentapi.FileInfo, error)
	WriteFiles(ctx context.Context, req agentapi.FileWriteBatchRequest) ([]agentapi.FileInfo, error)
	Validate(ctx context.Context, req agentapi.ValidateRequest) (*agentapi.ValidateResponse, error)
	Units(ctx context.Context, names []string) ([]agentapi.UnitStatus, error)
	UnitAction(ctx context.Context, unit, action string) (*agentapi.UnitActionResponse, error)
}

// Engine is the configuration engine.
type Engine struct {
	db      *sql.DB
	agent   Agent
	secrets *secretstore.Store
	jobs    *jobs.Runner
	audit   *audit.Logger
	hub     *ws.Hub
	log     *slog.Logger

	components []Component
	byName     map[string]Component

	mu       sync.Mutex
	rawSHA   map[string]string // path -> last seen raw sha (watcher cache)
	applying map[string]bool   // component -> apply in progress
}

// New returns an engine for the given components.
func New(db *sql.DB, agent Agent, st *secretstore.Store, runner *jobs.Runner, al *audit.Logger, hub *ws.Hub, log *slog.Logger, comps []Component) *Engine {
	e := &Engine{db: db, agent: agent, secrets: st, jobs: runner, audit: al, hub: hub, log: log,
		components: comps, byName: map[string]Component{}, rawSHA: map[string]string{}, applying: map[string]bool{}}
	for i := range comps {
		if comps[i].Units == nil {
			comps[i].Units = []string{}
		}
		e.byName[comps[i].Name] = comps[i]
	}
	return e
}

// Components returns the managed components.
func (e *Engine) Components() []Component { return e.components }

// Component returns one component.
func (e *Engine) Component(name string) (Component, error) {
	c, ok := e.byName[name]
	if !ok {
		return c, ErrUnknownComponent
	}
	return c, nil
}

func shaHex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// ManagedFile describes one live file of a component.
type ManagedFile struct {
	Path     string `json:"path"`
	Rel      string `json:"rel"`
	Language string `json:"language"`
	Format   string `json:"format,omitempty"` // "kamailio" | "yaml" | "ini" | "redis" | "env" | "" (Advanced only)
	Exists   bool   `json:"exists"`
	Size     int64  `json:"size"`
	// Drift is true when the live file differs from the latest recorded
	// revision (changed outside EasyIMS and not yet recorded).
	Drift        bool   `json:"drift"`
	LastRevision uint64 `json:"last_revision,omitempty"`
	InDraft      bool   `json:"in_draft"`
}

func (e *Engine) rel(c Component, p string) string {
	if c.Root != "" {
		if r, err := filepath.Rel(c.Root, p); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
	}
	return p
}

// listPaths returns the component's live files.
func (e *Engine) listPaths(ctx context.Context, c Component) ([]agentapi.FileInfo, error) {
	var out []agentapi.FileInfo
	if c.Root != "" {
		fs, err := e.agent.ListFiles(ctx, c.Root)
		if err != nil && !agentapi.IsCode(err, "not_found") {
			return nil, err
		}
		for _, f := range fs {
			if strings.Contains(f.Path, "/.") || strings.HasSuffix(f.Path, "~") || strings.HasSuffix(f.Path, ".dpkg-old") || strings.HasSuffix(f.Path, ".dpkg-dist") {
				continue
			}
			if !c.includes(strings.TrimPrefix(f.Path, c.Root+"/")) || haOwned(f.Path) {
				continue
			}
			out = append(out, f)
		}
	}
	if len(c.Files) > 0 {
		fs, err := e.agent.StatFiles(ctx, c.Files)
		if err != nil {
			return nil, err
		}
		for _, f := range fs {
			if f.Exists {
				out = append(out, f)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (e *Engine) managed(ctx context.Context, c Component, path string) (bool, error) {
	if haOwned(path) {
		return false, nil
	}
	if slices.Contains(c.Files, path) {
		return true, nil
	}
	if c.Root != "" && strings.HasPrefix(path, c.Root+"/") && !strings.Contains(path, "/.") && c.includes(strings.TrimPrefix(path, c.Root+"/")) {
		return true, nil
	}
	return false, nil
}

// Files lists a component's files with drift and draft state.
func (e *Engine) Files(ctx context.Context, name string) ([]ManagedFile, error) {
	c, err := e.Component(name)
	if err != nil {
		return nil, err
	}
	live, err := e.listPaths(ctx, c)
	if err != nil {
		return nil, err
	}
	draft, err := e.loadDraft(ctx, name)
	if err != nil {
		return nil, err
	}
	out := make([]ManagedFile, 0, len(live))
	for _, f := range live {
		mf := ManagedFile{Path: f.Path, Rel: e.rel(c, f.Path), Language: cfgformat.LanguageFor(f.Path), Exists: f.Exists, Size: f.Size}
		if ff := formatFor(c.Name, f.Path); ff != nil {
			mf.Format = ff.Name()
		}
		if rev, err := e.latestRevision(ctx, name, f.Path); err == nil && rev != nil {
			mf.LastRevision = rev.ID
			mf.Drift = rev.RawSHA != f.SHA256
		}
		if draft != nil {
			_, mf.InDraft = draft.Files[f.Path]
		}
		out = append(out, mf)
	}
	return out, nil
}

// readMasked reads a live file and masks secrets, storing found values.
func (e *Engine) readMasked(ctx context.Context, c Component, path string) (masked string, raw *agentapi.FileInfo, err error) {
	fi, err := e.agent.ReadFile(ctx, path)
	if err != nil {
		return "", nil, err
	}
	if !fi.Exists {
		return "", fi, nil
	}
	m, found := Mask(c.Name, path, fi.Content)
	for name, val := range found {
		if _, err := e.secrets.Put(ctx, name, val, "found in "+path); err != nil {
			return "", nil, fmt.Errorf("store secret: %w", err)
		}
	}
	fi.Content = "" // never keep the raw content around
	return m, fi, nil
}

// FileContent is a file's live (masked) content plus its draft, if any.
type FileContent struct {
	ManagedFile
	Live     string              `json:"live"`
	LiveSHA  string              `json:"live_sha"`
	Draft    *string             `json:"draft,omitempty"`
	Settings []cfgformat.Setting `json:"settings,omitempty"`
	// Catalog is the settings-catalog view of the file (nil for files no
	// catalog documents).
	Catalog   *catalog.FileCatalog `json:"catalog,omitempty"`
	ParseErr  string               `json:"parse_error,omitempty"`
	Secrets   []string             `json:"secrets,omitempty"`
	Revisions []RevisionMeta       `json:"revisions,omitempty"`
	// Rebased: the file was changed outside EasyIMS after the draft was
	// started and the draft's edits were merged onto it.
	Rebased bool `json:"rebased,omitempty" required:"false"`
	// Conflicts are the places where the draft and such a change clash;
	// Review settles them.
	Conflicts []FileConflict `json:"conflicts,omitempty" required:"false"`
}

// FileOptions select optional parts of a file view.
type FileOptions struct {
	// AllModules lists the parameters of Kamailio modules the component
	// doesn't load, besides those of the loaded ones.
	AllModules bool
}

// File returns one file's content, draft and parsed settings (from the
// draft when present, so both views show the same state).
func (e *Engine) File(ctx context.Context, name, path string) (*FileContent, error) {
	return e.FileWith(ctx, name, path, FileOptions{})
}

// FileWith is File with options. Parsed settings carry their settings-catalog
// key, and Catalog lists the catalog settings the file doesn't set.
func (e *Engine) FileWith(ctx context.Context, name, path string, opts FileOptions) (*FileContent, error) {
	c, err := e.Component(name)
	if err != nil {
		return nil, err
	}
	if ok, _ := e.managed(ctx, c, path); !ok {
		return nil, ErrUnknownFile
	}
	live, fi, err := e.readMasked(ctx, c, path)
	if err != nil {
		return nil, err
	}
	out := &FileContent{
		ManagedFile: ManagedFile{Path: path, Rel: e.rel(c, path), Language: cfgformat.LanguageFor(path), Exists: fi.Exists, Size: fi.Size},
		Live:        live, LiveSHA: fi.SHA256,
	}
	if f := formatFor(c.Name, path); f != nil {
		out.Format = f.Name()
	}
	d, conflicts, err := e.draftFor(ctx, c, false)
	if err != nil {
		return nil, err
	}
	effective := live
	if d != nil {
		if df, ok := d.Files[path]; ok {
			out.Rebased = df.Rebased
			out.Conflicts = conflicts[path]
			s := df.Content
			out.Draft = &s
			out.InDraft = true
			effective = df.Content
		}
	}
	if f := formatFor(c.Name, path); f != nil {
		if st, err := f.Parse(effective); err != nil {
			out.ParseErr = err.Error()
		} else {
			var liveByKey map[string]cfgformat.Setting
			if out.Draft != nil {
				if ls, err := f.Parse(live); err == nil {
					liveByKey = make(map[string]cfgformat.Setting, len(ls))
					for _, x := range ls {
						liveByKey[x.Key] = x
					}
				}
			}
			for i := range st {
				if isPlaceholder(st[i].Value) {
					st[i].Secret = true
				}
				if liveByKey != nil {
					if l, ok := liveByKey[st[i].Key]; !ok {
						st[i].New, st[i].Changed = true, true
					} else if l.Value != st[i].Value || l.Enabled != st[i].Enabled {
						st[i].Changed = true
					}
				}
			}
			out.Settings = st
			if err := e.attachCatalog(ctx, c, d, path, out, opts); err != nil {
				return nil, err
			}
		}
	}
	out.Secrets = Placeholders(effective)
	revs, err := e.Revisions(ctx, name, path, 20)
	if err == nil {
		out.Revisions = revs
		if len(revs) > 0 {
			out.LastRevision = revs[0].ID
		}
		for _, r := range revs {
			if r.Restorable { // the newest recorded state of the live file
				out.Drift = r.RawSHA != fi.SHA256
				break
			}
		}
	}
	return out, nil
}

// --- drafts ---

// DraftFile is one file's draft.
type DraftFile struct {
	Content    string `json:"content"`
	BaseRawSHA string `json:"base_raw_sha"` // live file sha when the draft started ("" = new file)
	Delete     bool   `json:"delete,omitempty"`
	// Rebased: the live file was changed outside the draft (a hand edit, a
	// deployment) after the draft was started, and the draft's edits were
	// merged onto it.
	Rebased bool `json:"rebased,omitempty" required:"false"`
}

// Draft is a component's shared draft.
type Draft struct {
	Component string               `json:"component"`
	Files     map[string]DraftFile `json:"files"`
	UpdatedAt time.Time            `json:"updated_at"`
	UpdatedBy *uint64              `json:"updated_by,omitempty"`
}

func (e *Engine) loadDraft(ctx context.Context, name string) (*Draft, error) {
	var raw string
	var at time.Time
	var by sql.NullInt64
	err := e.db.QueryRowContext(ctx, `SELECT files, updated_at, updated_by FROM config_drafts WHERE component = ?`, name).Scan(&raw, &at, &by)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d := &Draft{Component: name, Files: map[string]DraftFile{}, UpdatedAt: at}
	if by.Valid {
		v := uint64(by.Int64)
		d.UpdatedBy = &v
	}
	if err := json.Unmarshal([]byte(raw), &d.Files); err != nil {
		return nil, err
	}
	return d, nil
}

func (e *Engine) saveDraft(ctx context.Context, d *Draft, userID uint64) error {
	if len(d.Files) == 0 {
		_, err := e.db.ExecContext(ctx, `DELETE FROM config_drafts WHERE component = ?`, d.Component)
		return err
	}
	b, err := json.Marshal(d.Files)
	if err != nil {
		return err
	}
	var by any
	if userID != 0 {
		by = userID
	}
	_, err = e.db.ExecContext(ctx,
		`INSERT INTO config_drafts (component, files, updated_by) VALUES (?,?,?)
		 ON DUPLICATE KEY UPDATE files = VALUES(files), updated_by = VALUES(updated_by)`, d.Component, string(b), by)
	if err == nil {
		e.publish(d.Component, "draft", map[string]any{"files": len(d.Files)})
	}
	return err
}

// GetDraft returns the component's draft (nil if none).
func (e *Engine) GetDraft(ctx context.Context, name string) (*Draft, error) {
	if _, err := e.Component(name); err != nil {
		return nil, err
	}
	c, _ := e.Component(name)
	d, _, err := e.draftFor(ctx, c, false)
	return d, err
}

// PutDraftFile sets a file's draft content (Advanced mode).
func (e *Engine) PutDraftFile(ctx context.Context, name, path, content string, userID uint64) error {
	c, err := e.Component(name)
	if err != nil {
		return err
	}
	if ok, _ := e.managed(ctx, c, path); !ok {
		return ErrUnknownFile
	}
	if err := checkPlaceholders(content); err != nil {
		return err
	}
	if len(content) > 4<<20 {
		return errors.New("file too large")
	}
	d, _, err := e.draftFor(ctx, c, false)
	if err != nil {
		return err
	}
	if d == nil {
		d = &Draft{Component: name, Files: map[string]DraftFile{}}
	}
	df, ok := d.Files[path]
	if !ok {
		live, fi, err := e.readMasked(ctx, c, path)
		if err != nil {
			return err
		}
		if live == content && fi.Exists {
			return nil // no change
		}
		df.BaseRawSHA = fi.SHA256
	}
	df.Content = content
	df.Delete = false
	d.Files[path] = df
	return e.saveDraft(ctx, d, userID)
}

// ErrSecretPermission: the change sets a secret, which needs the permission
// to change secrets.
var ErrSecretPermission = errors.New("this change sets a secret, which needs the config.advanced permission")

// ApplySettings edits settings in the draft (GUI view). A change with
// Create adds a setting the file doesn't have yet; its kind, section, name
// and type are taken from the settings catalog when the client omits them.
// A change with Secret carries a new secret value: it is stored in the
// secret store and only its placeholder goes into the draft (as is any
// secret-looking value typed into an ordinary field). Storing secrets needs
// canSetSecrets. It returns the updated file and the names of the secrets
// it stored.
func (e *Engine) ApplySettings(ctx context.Context, name, path string, changes []cfgformat.Change, userID uint64, canSetSecrets bool, opts FileOptions) (*FileContent, []string, error) {
	c, err := e.Component(name)
	if err != nil {
		return nil, nil, err
	}
	if ok, _ := e.managed(ctx, c, path); !ok {
		return nil, nil, ErrUnknownFile
	}
	f := formatFor(c.Name, path)
	if f == nil {
		return nil, nil, errors.New("this file has no GUI settings view; use Advanced mode")
	}
	d, _, err := e.draftFor(ctx, c, false)
	if err != nil {
		return nil, nil, err
	}
	if d == nil {
		d = &Draft{Component: name, Files: map[string]DraftFile{}}
	}
	live, fi, err := e.readMasked(ctx, c, path)
	if err != nil {
		return nil, nil, err
	}
	df, ok := d.Files[path]
	if !ok {
		df = DraftFile{Content: live, BaseRawSHA: fi.SHA256}
	}
	newContent, secrets, err := settingsEdit(c.Name, path, f, df.Content, live, changes)
	if err != nil {
		return nil, nil, err
	}
	if len(secrets) > 0 && !canSetSecrets {
		// Typed into an ordinary field, a password would become a secret.
		return nil, nil, ErrSecretPermission
	}
	names := make([]string, 0, len(secrets))
	for n, v := range secrets {
		if _, err := e.secrets.Put(ctx, n, v, "set in the settings view of "+path); err != nil {
			return nil, nil, fmt.Errorf("store secret %s: %w", n, err)
		}
		names = append(names, n)
	}
	sort.Strings(names)
	df.Content = newContent
	d.Files[path] = df
	if err := e.saveDraft(ctx, d, userID); err != nil {
		return nil, nil, err
	}
	fc, err := e.FileWith(ctx, name, path, opts)
	return fc, names, err
}

// DiscardDraft drops the whole draft, or one file of it.
func (e *Engine) DiscardDraft(ctx context.Context, name, path string, userID uint64) error {
	d, err := e.loadDraft(ctx, name)
	if err != nil || d == nil {
		return err
	}
	if path == "" {
		d.Files = map[string]DraftFile{}
	} else {
		delete(d.Files, path)
	}
	return e.saveDraft(ctx, d, userID)
}

func (e *Engine) publish(component, typ string, data any) {
	if e.hub != nil {
		e.hub.Publish(ws.Event{Topic: "config:" + component, Type: typ, Data: data})
	}
}

// Reserve marks components busy so that applies are refused and the
// external-change watcher skips them while another workflow (such as IMS
// provisioning) writes their files. Call the returned function when done.
func (e *Engine) Reserve(names ...string) (func(), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, n := range names {
		if e.applying[n] {
			return nil, fmt.Errorf("%s: a configuration change is already running", n)
		}
	}
	for _, n := range names {
		e.applying[n] = true
	}
	return func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, n := range names {
			delete(e.applying, n)
		}
	}, nil
}

// RecordWrite stores a revision for a file another workflow wrote. Content
// must already carry secret placeholders (not values).
func (e *Engine) RecordWrite(ctx context.Context, component, path, content, rawSHA, source, author string, authorID uint64, reason string) error {
	return e.record(ctx, revisionInsert{component: component, path: path, content: content, rawSHA: rawSHA,
		source: source, author: author, authorID: authorID, reason: reason})
}

// RecordDelete stores the removal of a file another workflow deleted.
func (e *Engine) RecordDelete(ctx context.Context, component, path, source, author string, authorID uint64, reason string) error {
	return e.record(ctx, revisionInsert{component: component, path: path, deleted: true,
		source: source, author: author, authorID: authorID, reason: reason})
}

func (e *Engine) record(ctx context.Context, ins revisionInsert) error {
	if _, err := e.Component(ins.component); err != nil {
		return err
	}
	if ins.deleted || ((ins.source == SourceExternal || ins.source == SourceInitial) && ins.rawSHA != "") {
		// Saving what was live before a change, or a removal: nothing to
		// save if the history already has that state.
		last, err := e.latestRevision(ctx, ins.component, ins.path)
		if err != nil {
			return err
		}
		if (ins.deleted && (last == nil || last.Deleted)) || (!ins.deleted && last != nil && last.RawSHA == ins.rawSHA) {
			e.mu.Lock()
			e.rawSHA[ins.path] = ins.rawSHA
			e.mu.Unlock()
			return nil
		}
	}
	// Files a job writes form one change set per component, so the
	// component's history shows the deployment as one version. What was
	// live before (external, initial) stays a version of its own.
	if job := jobs.JobID(ctx); job != 0 && ins.source != SourceExternal && ins.source != SourceInitial {
		id, err := e.jobChange(ctx, ins.component, job, ins.author, ins.authorID, ins.reason)
		if err != nil {
			return err
		}
		ins.changeID = &id
	}
	if _, err := insertRevision(ctx, e.db, ins); err != nil {
		return err
	}
	e.mu.Lock()
	e.rawSHA[ins.path] = ins.rawSHA
	e.mu.Unlock()
	e.publish(ins.component, "provisioned", map[string]any{"path": ins.path})
	return nil
}

// RecordedFile is a file another workflow wrote: its content with secret
// placeholders and the raw file's sha256.
type RecordedFile struct {
	Path    string
	Content string
	RawSHA  string
	// Deleted records the file's removal (no content).
	Deleted bool
}

// RecordChange records files another page of EasyIMS wrote or removed (such
// as the host time settings) as one change set, like a GUI apply: one
// version of the component. Files already recorded as they are are skipped.
func (e *Engine) RecordChange(ctx context.Context, component string, files []RecordedFile, author string, authorID uint64, reason string) error {
	if _, err := e.Component(component); err != nil {
		return err
	}
	var todo []RecordedFile
	for _, f := range files {
		last, err := e.latestRevision(ctx, component, f.Path)
		if err != nil {
			return err
		}
		if f.Deleted {
			if last != nil && !last.Deleted {
				todo = append(todo, f)
			}
			continue
		}
		if last == nil || last.RawSHA != f.RawSHA {
			todo = append(todo, f)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var job any
	if j := jobs.JobID(ctx); j != 0 {
		job = j
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO config_changes (component, status, author_id, author_name, reason, job_id) VALUES (?,?,?,?,?,?)`,
		component, "applied", nullID(authorID), author, reason, job)
	if err != nil {
		return err
	}
	n, _ := res.LastInsertId()
	changeID := uint64(n)
	for _, f := range todo {
		if _, err := insertRevision(ctx, tx, revisionInsert{component: component, path: f.Path, content: f.Content, rawSHA: f.RawSHA, deleted: f.Deleted,
			source: SourceEasyIMS, author: author, authorID: authorID, reason: reason, changeID: &changeID}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	e.mu.Lock()
	for _, f := range todo {
		e.rawSHA[f.Path] = f.RawSHA
	}
	e.mu.Unlock()
	e.publish(component, "provisioned", map[string]any{"files": len(todo)})
	return nil
}

// StatusDeployed is the status of a change set another workflow (an IMS
// deployment) wrote.
const StatusDeployed = "deployed"

// jobChange returns the change set grouping the files a job writes to a
// component, creating it on first use.
func (e *Engine) jobChange(ctx context.Context, component string, jobID uint64, author string, authorID uint64, reason string) (uint64, error) {
	var id uint64
	err := e.db.QueryRowContext(ctx, `SELECT id FROM config_changes WHERE component = ? AND job_id = ? AND status = ? ORDER BY id LIMIT 1`,
		component, jobID, StatusDeployed).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	res, err := e.db.ExecContext(ctx, `INSERT INTO config_changes (component, status, author_id, author_name, reason, job_id) VALUES (?,?,?,?,?,?)`,
		component, StatusDeployed, nullID(authorID), author, reason, jobID)
	if err != nil {
		return 0, err
	}
	n, _ := res.LastInsertId()
	return uint64(n), nil
}
