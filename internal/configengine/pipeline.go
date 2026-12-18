package configengine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/aymanbagabas/go-udiff"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/jobs"
)

// FileChange is one file in a review.
type FileChange struct {
	Path     string `json:"path"`
	Rel      string `json:"rel"`
	Language string `json:"language"`
	Original string `json:"original"` // live, secrets masked
	Modified string `json:"modified"` // draft
	Diff     string `json:"diff"`     // unified diff
	Added    int    `json:"added"`
	Removed  int    `json:"removed"`
	New      bool   `json:"new,omitempty"`
	Delete   bool   `json:"delete,omitempty"`
	Conflict bool   `json:"conflict,omitempty"` // live file changed since the draft started and the change couldn't be merged
	// Rebased: the live file changed outside EasyIMS after the draft was
	// started and the draft's edits were merged onto it.
	Rebased bool `json:"rebased,omitempty" required:"false"`
	// Conflicts are the places where the draft and that change clash: each
	// needs an answer (keep the live lines, or use the draft's) to apply.
	Conflicts []FileConflict `json:"conflicts,omitempty" required:"false"`

	liveSHA string // sha256 of the live file the review read ("" if absent)
}

// Review is what an admin sees before applying.
type Review struct {
	Component  string                     `json:"component"`
	Files      []FileChange               `json:"files"`
	Units      []string                   `json:"units"`
	Action     string                     `json:"action"` // restart | reload | none
	Disruptive string                     `json:"disruptive,omitempty"`
	Validation *agentapi.ValidateResponse `json:"validation,omitempty"`
	Conflicts  bool                       `json:"conflicts"`
}

// changedPaths are the paths of the files a review changes.
func changedPaths(files []FileChange) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	return out
}

func diffStats(d string) (added, removed int) {
	for _, l := range strings.Split(d, "\n") {
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
		case strings.HasPrefix(l, "+"):
			added++
		case strings.HasPrefix(l, "-"):
			removed++
		}
	}
	return
}

// Review builds the review of the component's draft, including native
// validation of the draft.
func (e *Engine) Review(ctx context.Context, name string) (*Review, error) {
	return e.review(ctx, name, false)
}

// review is Review; locked says the caller holds the component (an apply).
// The draft first follows the live files (see draftFor).
func (e *Engine) review(ctx context.Context, name string, locked bool) (*Review, error) {
	c, err := e.Component(name)
	if err != nil {
		return nil, err
	}
	d, conflicts, err := e.draftFor(ctx, c, locked)
	if err != nil {
		return nil, err
	}
	if d == nil || len(d.Files) == 0 {
		return nil, ErrNoChanges
	}
	r, err := e.reviewFiles(ctx, c, d.Files)
	if err != nil {
		return nil, err
	}
	for i := range r.Files {
		f := &r.Files[i]
		f.Rebased = d.Files[f.Path].Rebased
		f.Conflicts = conflicts[f.Path]
	}
	return r, nil
}

// reviewFiles diffs the given file contents against the live files and runs
// the component's native validator on them: the review of a draft, or of a
// rollback.
func (e *Engine) reviewFiles(ctx context.Context, c Component, content map[string]DraftFile) (*Review, error) {
	r, err := e.diffFiles(ctx, c, content)
	if err != nil {
		return nil, err
	}
	if err := e.validateReview(ctx, c, r, content); err != nil {
		return nil, err
	}
	return r, nil
}

// diffFiles diffs the given file contents against the live files (without
// validation). A file whose live sha256 differs from its BaseRawSHA is
// marked as a conflict.
func (e *Engine) diffFiles(ctx context.Context, c Component, content map[string]DraftFile) (*Review, error) {
	r := &Review{Component: c.Name, Units: c.Units, Action: c.Apply, Disruptive: c.Disruptive}
	paths := make([]string, 0, len(content))
	for p := range content {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		df := content[p]
		live, fi, err := e.readMasked(ctx, c, p)
		if err != nil {
			return nil, err
		}
		fc := FileChange{Path: p, Rel: e.rel(c, p), Language: languageFor(p), Original: live, Modified: df.Content,
			New: !fi.Exists, Delete: df.Delete, liveSHA: fi.SHA256}
		if df.Delete {
			fc.Modified = ""
		}
		if fi.SHA256 != df.BaseRawSHA {
			fc.Conflict = true
			r.Conflicts = true
		}
		fc.Diff = udiff.Unified("a/"+fc.Rel, "b/"+fc.Rel, fc.Original, fc.Modified)
		fc.Added, fc.Removed = diffStats(fc.Diff)
		if fc.Diff == "" && !fc.Conflict {
			continue
		}
		r.Files = append(r.Files, fc)
		if err := checkPlaceholders(df.Content); err != nil {
			return nil, err
		}
	}
	if len(r.Files) == 0 {
		return nil, ErrNoChanges
	}
	ac := c.withFollowers(changedPaths(r.Files))
	r.Units, r.Action, r.Disruptive = ac.Units, ac.Apply, ac.Disruptive
	return r, nil
}

// validateReview runs the component's native validator on the reviewed
// files, staged over the live configuration directory.
func (e *Engine) validateReview(ctx context.Context, c Component, r *Review, content map[string]DraftFile) error {
	files := map[string]DraftFile{}
	for _, f := range r.Files {
		files[f.Path] = content[f.Path]
	}
	vr, err := e.validateFiles(ctx, c, files, nil)
	if err != nil {
		return err
	}
	r.Validation = vr
	return nil
}

// ValidateFiles runs a component's native validator on its live
// configuration with files (content with secret placeholders, or removed)
// in place. Placeholders take the stored secret values, then extra. It
// returns nil when the component has no validator.
func (e *Engine) ValidateFiles(ctx context.Context, name string, files map[string]DraftFile, extra map[string]string) (*agentapi.ValidateResponse, error) {
	c, err := e.Component(name)
	if err != nil {
		return nil, err
	}
	return e.validateFiles(ctx, c, files, extra)
}

func (e *Engine) validateFiles(ctx context.Context, c Component, files map[string]DraftFile, extra map[string]string) (*agentapi.ValidateResponse, error) {
	if c.Validator == "" {
		return nil, nil
	}
	root := c.Root
	overlay := map[string]string{}
	var remove []string
	var secretNames []string
	for path, df := range files {
		if root != "" && strings.HasPrefix(path, root+"/") {
			rel := strings.TrimPrefix(path, root+"/")
			if df.Delete {
				remove = append(remove, rel)
			} else {
				overlay[rel] = df.Content
			}
		}
		secretNames = append(secretNames, Placeholders(df.Content)...)
	}
	sort.Strings(remove)
	vals, err := e.secrets.GetMany(ctx, secretNames)
	if err != nil {
		return nil, err
	}
	if vals == nil {
		vals = map[string]string{}
	}
	for n, v := range extra {
		if _, ok := vals[n]; !ok {
			vals[n] = v
		}
	}
	vr, err := e.agent.Validate(ctx, agentapi.ValidateRequest{
		Validator: c.Validator, Root: root, Entry: c.Entry, Overlay: overlay, Remove: remove, Args: c.ValidatorArgs, Secrets: vals,
	})
	if err != nil {
		return nil, fmt.Errorf("validator: %w", err)
	}
	return vr, nil
}

func languageFor(p string) string {
	return cfgLanguage(p)
}

// ApplyRequest starts an apply.
type ApplyRequest struct {
	Component string
	Reason    string
	ActorID   uint64
	ActorName string
	ActorIP   string
	// Resolutions answer the draft's conflicts with the live file, by
	// path and conflict id: ChoiceLive or ChoiceMine. Every conflict needs
	// an answer.
	Resolutions map[string]map[string]string
}

type snapshotFile struct {
	path    string
	existed bool
	content string // masked
	rawSHA  string
}

// Apply runs the change pipeline as a job and returns the job ID.
func (e *Engine) Apply(ctx context.Context, req ApplyRequest) (uint64, error) {
	c, err := e.Component(req.Component)
	if err != nil {
		return 0, err
	}
	release, err := e.lock(c.Name)
	if err != nil {
		return 0, err
	}

	// The review (live files read, native validation) runs before the job
	// exists; its events become the job's first ones.
	pre := jobs.NewPrelude()
	rev, err := e.review(jobs.WithLog(ctx, pre), c.Name, true)
	if err != nil {
		release()
		return 0, err
	}
	if rev.Conflicts {
		// Settle the conflicts with the admin's choices (the default in
		// the review is to keep the live lines), then review what that
		// leaves.
		if err := e.resolveDraft(ctx, c, req.Resolutions, req.ActorID); err != nil {
			release()
			return 0, err
		}
		if rev, err = e.review(jobs.WithLog(ctx, pre), c.Name, true); err != nil {
			release()
			return 0, err
		}
		if rev.Conflicts {
			release()
			return 0, ErrConflict
		}
	}
	logReview(pre, c, rev)
	for _, f := range rev.Files {
		if f.Rebased {
			pre.Infof("%s changed outside EasyIMS after the draft was started; the draft's edits were merged onto it", f.Path)
		}
	}
	if rev.Validation != nil && !rev.Validation.OK {
		release()
		return 0, fmt.Errorf("%w: %s", ErrValidation, firstLine(rev.Validation.Output))
	}
	d, err := e.loadDraft(ctx, c.Name)
	if err != nil {
		release()
		return 0, err
	}
	if d == nil {
		release()
		return 0, ErrNoChanges
	}
	trigger := "Review & apply of the " + c.Title + " draft"
	if req.Reason != "" {
		trigger += ": " + req.Reason
	}
	return e.runPlan(ctx, &applyPlan{
		c: c, files: rev.Files, content: d.Files, since: "the draft was started", basis: "the draft started from",
		source: SourceEasyIMS, reason: req.Reason,
		actorID: req.ActorID, actorName: req.ActorName, actorIP: req.ActorIP,
		kind: "config.apply", title: "Apply " + c.Title + " configuration", trigger: trigger,
		input:       map[string]any{"reason": req.Reason},
		auditAction: "config.apply", auditDetails: map[string]any{"reason": req.Reason},
		recorded: "and cleared the " + c.Title + " draft",
		afterRecord: func(sc *jobs.StepContext, tx *sql.Tx, _ uint64) error {
			_, err := tx.ExecContext(sc, `DELETE FROM config_drafts WHERE component = ?`, c.Name)
			return err
		},
	}, pre, release)
}

// lock marks a component busy for one change; call the returned function
// when the change is over.
func (e *Engine) lock(name string) (func(), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.applying[name] {
		return nil, errors.New("an apply is already running for this component")
	}
	e.applying[name] = true
	return func() {
		e.mu.Lock()
		delete(e.applying, name)
		e.mu.Unlock()
	}, nil
}

// applyPlan is a reviewed set of file contents to make live, and how to
// record it: a draft apply or a rollback.
type applyPlan struct {
	c       Component
	files   []FileChange         // the files that differ from the live ones (from the review)
	content map[string]DraftFile // content to write, and the live sha256 it was reviewed against
	force   bool                 // write even if a live file changed since then
	since   string               // "the draft was started": when the live files were last seen
	basis   string               // "the draft started from": what the live files are checked against

	source    string // revision source of the new revisions
	reason    string // stored with the change set and its revisions
	actorID   uint64
	actorName string
	actorIP   string

	kind, title, trigger string
	input                map[string]any // job input besides the component and files
	auditAction          string
	auditDetails         map[string]any // audit details besides files, job and status
	recorded             string         // appended to "Recorded change #N in the configuration history"
	// extra revisions are recorded under the change before its files
	// (e.g. the IMS-setup base of a rolled-back file).
	extra []revisionInsert
	// afterRecord runs in the recording transaction (e.g. draft cleanup).
	afterRecord func(sc *jobs.StepContext, tx *sql.Tx, changeID uint64) error
}

// runPlan runs the change pipeline for a plan as a job: check the live files,
// snapshot them (recording changes made outside EasyIMS first), write,
// restart or reload, verify, record. Any failure restores the snapshot.
// release is called when the job ends (or if it can't start).
func (e *Engine) runPlan(ctx context.Context, p *applyPlan, pre *jobs.Log, release func()) (uint64, error) {
	c, files, content, req := p.c, p.files, p.content, p
	// Services of other components that read a changed file restart after
	// the component's own (restore and verification include them).
	own := c.Units
	c = c.withFollowers(changedPaths(files))
	var (
		snapshot []snapshotFile
		written  []agentapi.FileInfo
		before   = map[string]agentapi.UnitStatus{}
	)
	actor := audit.Actor{Type: "user", ID: req.actorID, Name: req.actorName, IP: req.actorIP}

	writeBatch := func(ctx context.Context, items []agentapi.FileWrite) ([]agentapi.FileInfo, error) {
		var names []string
		for _, it := range items {
			if err := checkPlaceholders(it.Content); err != nil {
				return nil, err
			}
			names = append(names, Placeholders(it.Content)...)
		}
		vals, err := e.secrets.GetMany(ctx, names)
		if err != nil {
			return nil, err
		}
		return e.agent.WriteFiles(ctx, agentapi.FileWriteBatchRequest{Files: items, Secrets: vals})
	}
	restore := func(sc *jobs.StepContext) error {
		var items []agentapi.FileWrite
		cur := map[string]string{}
		for _, w := range written {
			cur[w.Path] = w.SHA256
		}
		for _, s := range snapshot {
			it := agentapi.FileWrite{Path: s.path, ExpectSHA256: cur[s.path]}
			if s.existed {
				it.Content = s.content
			} else {
				it.Delete = true
			}
			items = append(items, it)
		}
		sc.Detail("Restoring the previous files")
		if _, err := writeBatch(sc, items); err != nil {
			return fmt.Errorf("restore files: %w", err)
		}
		if c.Apply == "restart" || c.Apply == "reload" {
			for _, u := range c.Units {
				sc.Detail("Restarting " + u + " with the previous configuration")
				if _, err := e.agent.UnitAction(sc, u, "restart"); err != nil {
					return fmt.Errorf("restart %s: %w", u, err)
				}
			}
			if err := e.verifyUnits(sc, c, before, 10*time.Second); err != nil {
				return fmt.Errorf("previous configuration did not come back cleanly: %w", err)
			}
		}
		return nil
	}

	steps := []jobs.Step{
		{
			Name: "Check that the live files are unchanged",
			Do: func(sc *jobs.StepContext) error {
				paths := make([]string, len(files))
				for i, f := range files {
					paths[i] = f.Path
				}
				st, err := e.agent.StatFiles(sc, paths)
				if err != nil {
					return err
				}
				for _, f := range st {
					if base := content[f.Path].BaseRawSHA; f.SHA256 != base {
						if !req.force {
							return fmt.Errorf("%s changed on disk since %s", f.Path, req.since)
						}
						sc.Log.Warn(f.Path + " changed on disk since " + req.since + "; replacing it anyway (forced)")
					}
				}
				sc.Log.Infof("Checked %d live files against the versions %s", len(st), req.basis)
				return nil
			},
		},
		{
			Name: "Snapshot the current configuration",
			Do: func(sc *jobs.StepContext) error {
				for _, f := range files {
					masked, fi, err := e.readMasked(sc, c, f.Path)
					if err != nil {
						return err
					}
					snapshot = append(snapshot, snapshotFile{path: f.Path, existed: fi.Exists, content: masked, rawSHA: fi.SHA256})
					// Record the pre-change state if it was never recorded or drifted.
					last, err := e.latestRevision(sc, c.Name, f.Path)
					if err != nil {
						return err
					}
					if !fi.Exists && last != nil && !last.Deleted {
						// Removed outside EasyIMS: keep that in the history too.
						if _, err := insertRevision(sc, e.db, revisionInsert{component: c.Name, path: f.Path, deleted: true,
							source: SourceExternal, reason: "removal recorded before change"}); err != nil {
							return err
						}
						sc.Log.Infof("Recorded in the configuration history that %s was removed outside EasyIMS", f.Path)
					}
					if fi.Exists && (last == nil || last.RawSHA != fi.SHA256) {
						src := SourceExternal
						if last == nil {
							src = SourceInitial
						}
						if _, err := insertRevision(sc, e.db, revisionInsert{component: c.Name, path: f.Path, content: masked,
							rawSHA: fi.SHA256, source: src, author: "", reason: "recorded before change"}); err != nil {
							return err
						}
						sc.Log.Infof("Saved the live %s to the configuration history first (%s: it wasn't recorded yet)", f.Path, src)
					}
				}
				if len(c.Units) > 0 {
					us, err := e.agent.Units(sc, c.Units)
					if err == nil {
						for _, u := range us {
							before[u.Name] = u
						}
					}
				}
				sc.Detail(fmt.Sprintf("%d file(s) captured", len(snapshot)))
				return nil
			},
		},
		{
			Name: "Write the new files",
			Do: func(sc *jobs.StepContext) error {
				var items []agentapi.FileWrite
				for _, f := range files {
					items = append(items, agentapi.FileWrite{
						Path: f.Path, Content: content[f.Path].Content, Delete: f.Delete,
						ExpectSHA256: snapshotSHA(snapshot, f.Path), ExpectAbsent: f.New && !req.force,
					})
				}
				out, err := writeBatch(sc, items)
				if err != nil {
					return err
				}
				written = out
				for _, f := range files {
					var before snapshotFile
					for _, s := range snapshot {
						if s.path == f.Path {
							before = s
						}
					}
					after := content[f.Path].Content
					if f.Delete {
						after = ""
					}
					sc.Log.File(jobs.FileDiff{Component: c.Name, Path: f.Path, Language: f.Language, Before: before.content, After: after,
						Existed: before.existed, Removed: f.Delete})
				}
				return nil
			},
			Undo: restore,
		},
	}
	unitsChanged := false
	for _, f := range files {
		if strings.HasPrefix(f.Path, "/etc/systemd/system/") {
			unitsChanged = true
		}
	}
	if unitsChanged && len(c.Units) > 0 {
		steps = append(steps, jobs.Step{
			Name: "Reload systemd unit definitions",
			Do: func(sc *jobs.StepContext) error {
				_, err := e.agent.UnitAction(sc, c.Units[0], "daemon-reload")
				return err
			},
		})
	}
	if c.Apply == "restart" || c.Apply == "reload" {
		steps = append(steps,
			jobs.Step{
				Name: strings.ToUpper(c.Apply[:1]) + c.Apply[1:] + " " + strings.Join(c.Units, ", "),
				Do: func(sc *jobs.StepContext) error {
					for _, u := range c.Units {
						action := c.Apply
						if st, ok := before[u]; ok && st.ActiveState != "active" && action == "reload" {
							action = "restart"
						}
						if !slices.Contains(own, u) {
							// A follower: its restart picks the changed file up.
							action = "restart"
							sc.Log.Infof("Restarting %s too: it reads a changed file of %s", u, c.Title)
						}
						sc.Detail(action + " " + u)
						res, err := e.agent.UnitAction(sc, u, action)
						if err != nil {
							return err
						}
						if res.Result != "done" {
							return fmt.Errorf("%s %s: %s", action, u, res.Result)
						}
					}
					return nil
				},
			},
			jobs.Step{
				Name: "Verify the services are healthy",
				Do: func(sc *jobs.StepContext) error {
					return e.verifyUnits(sc, c, before, 10*time.Second)
				},
			},
		)
	}
	var changeID uint64
	steps = append(steps, jobs.Step{
		Name: "Record the new revision",
		Do: func(sc *jobs.StepContext) error {
			tx, err := e.db.BeginTx(sc, nil)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }()
			res, err := tx.ExecContext(sc, `INSERT INTO config_changes (component, status, author_id, author_name, reason, job_id) VALUES (?,?,?,?,?,?)`,
				c.Name, "applied", nullID(req.actorID), req.actorName, req.reason, sc.JobID)
			if err != nil {
				return err
			}
			id, _ := res.LastInsertId()
			changeID = uint64(id)
			shaByPath := map[string]string{}
			for _, w := range written {
				shaByPath[w.Path] = w.SHA256
			}
			for _, x := range req.extra {
				x.changeID = &changeID
				if _, err := insertRevision(sc, tx, x); err != nil {
					return err
				}
			}
			for _, f := range files {
				if f.Delete {
					// The removal is a state of the file too.
					if _, err := insertRevision(sc, tx, revisionInsert{component: c.Name, path: f.Path, deleted: true, source: req.source,
						author: req.actorName, authorID: req.actorID, reason: req.reason, changeID: &changeID}); err != nil {
						return err
					}
					continue
				}
				if _, err := insertRevision(sc, tx, revisionInsert{component: c.Name, path: f.Path, content: content[f.Path].Content,
					rawSHA: shaByPath[f.Path], source: req.source, author: req.actorName, authorID: req.actorID,
					reason: req.reason, changeID: &changeID}); err != nil {
					return err
				}
			}
			if req.afterRecord != nil {
				if err := req.afterRecord(sc, tx, changeID); err != nil {
					return err
				}
			}
			if err := tx.Commit(); err != nil {
				return err
			}
			e.mu.Lock()
			for p, s := range shaByPath {
				e.rawSHA[p] = s
			}
			e.mu.Unlock()
			msg := fmt.Sprintf("Recorded change #%d in the configuration history", changeID)
			if req.recorded != "" {
				msg += " " + req.recorded
			}
			sc.Log.Info(msg)
			return nil
		},
	})

	paths := make([]string, len(files))
	stats := make([]map[string]any, len(files))
	for i, f := range files {
		paths[i] = f.Path
		stats[i] = map[string]any{"path": f.Path, "added": f.Added, "removed": f.Removed}
	}
	input := map[string]any{"component": c.Name, "files": paths}
	for k, v := range req.input {
		input[k] = v
	}
	jobID, err := e.jobs.Start(ctx, jobs.Spec{
		Kind: req.kind, Title: req.title, CreatedBy: req.actorID,
		Input:   input,
		Trigger: req.trigger,
		Prelude: pre,
		Steps:   steps,
		Result: func(*jobs.StepContext) any {
			return map[string]any{"change_id": changeID}
		},
	})
	if err != nil {
		release()
		return 0, err
	}
	// Audit and release when the job ends.
	go func() {
		defer release()
		ctx := context.WithoutCancel(ctx)
		for {
			time.Sleep(500 * time.Millisecond)
			j, err := e.jobs.Get(ctx, jobID)
			if err != nil {
				return
			}
			if j.FinishedAt == nil {
				continue
			}
			result := audit.ResultSuccess
			if j.Status != jobs.StatusSucceeded {
				result = audit.ResultFailure
				_, _ = e.db.ExecContext(ctx, `INSERT INTO config_changes (component, status, author_id, author_name, reason, job_id) VALUES (?,?,?,?,?,?)`,
					c.Name, j.Status, nullID(req.actorID), req.actorName, req.reason, jobID)
			}
			details := map[string]any{"files": stats, "job_id": jobID, "status": j.Status}
			for k, v := range req.auditDetails {
				details[k] = v
			}
			_ = e.audit.Write(ctx, audit.Entry{Actor: actor, Action: req.auditAction, TargetType: "component", TargetID: c.Name,
				Result: result, Error: j.Error, Details: details})
			e.publish(c.Name, "applied", map[string]any{"job_id": jobID, "status": j.Status})
			return
		}
	}()
	return jobID, nil
}

// logReview records what the review found in the job's prelude.
func logReview(pre *jobs.Log, c Component, rev *Review) {
	var list strings.Builder
	for _, f := range rev.Files {
		state := "modified"
		switch {
		case f.Delete:
			state = "removed"
		case f.New:
			state = "new"
		}
		fmt.Fprintf(&list, "%-9s %s (+%d -%d)\n", state, f.Path, f.Added, f.Removed)
	}
	pre.Record(jobs.Event{Kind: jobs.KindInfo, Level: jobs.LevelInfo, Output: list.String(),
		Message: fmt.Sprintf("Reviewed the %s draft: %d files differ from the live configuration", c.Title, len(rev.Files))})
	if rev.Conflicts {
		pre.Warn("A live file changed on disk since the draft was started")
	}
	if c.Validator == "" {
		pre.Info("This component has no native validator; the files are written as reviewed")
	}
}

func nullID(id uint64) any {
	if id == 0 {
		return nil
	}
	return id
}

func snapshotSHA(s []snapshotFile, p string) string {
	for _, f := range s {
		if f.path == p {
			return f.rawSHA
		}
	}
	return ""
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// verifyUnits waits until every unit is active and stays active, without
// new restarts, for a short settle period.
func (e *Engine) verifyUnits(ctx context.Context, c Component, before map[string]agentapi.UnitStatus, settle time.Duration) error {
	if len(c.Units) == 0 {
		return nil
	}
	deadline := time.Now().Add(settle + 20*time.Second)
	stableSince := time.Time{}
	for {
		us, err := e.agent.Units(ctx, c.Units)
		if err != nil {
			return err
		}
		allOK := true
		var problem string
		for _, u := range us {
			if u.ActiveState != "active" {
				allOK = false
				problem = fmt.Sprintf("%s is %s (%s)", u.Name, u.ActiveState, u.SubState)
				if u.ActiveState == "failed" {
					return errors.New(problem)
				}
			}
			if b, ok := before[u.Name]; ok && u.NRestarts > b.NRestarts+1 {
				return fmt.Errorf("%s restarted %d times after the change", u.Name, u.NRestarts-b.NRestarts)
			}
		}
		now := time.Now()
		if allOK {
			if stableSince.IsZero() {
				stableSince = now
			}
			if now.Sub(stableSince) >= settle/2 {
				jobs.From(ctx).Infof("%s stayed active for %s without unexpected restarts", strings.Join(c.Units, ", "), settle/2)
				return nil
			}
		} else {
			stableSince = time.Time{}
		}
		if now.After(deadline) {
			if problem == "" {
				problem = "services did not settle"
			}
			jobs.From(ctx).Error("Gave up waiting for the services to settle: " + problem)
			return errors.New(problem)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// IsBusy reports whether an apply is running for the component.
func (e *Engine) IsBusy(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.applying[name]
}
