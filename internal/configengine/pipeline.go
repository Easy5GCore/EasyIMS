package configengine

import (
	"context"
	"errors"
	"fmt"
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
	Conflict bool   `json:"conflict,omitempty"` // live file changed since the draft started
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
	c, err := e.Component(name)
	if err != nil {
		return nil, err
	}
	d, err := e.loadDraft(ctx, name)
	if err != nil {
		return nil, err
	}
	if d == nil || len(d.Files) == 0 {
		return nil, ErrNoChanges
	}
	r := &Review{Component: name, Units: c.Units, Action: c.Apply, Disruptive: c.Disruptive}
	paths := make([]string, 0, len(d.Files))
	for p := range d.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	overlay := map[string]string{}
	var secretNames []string
	for _, p := range paths {
		df := d.Files[p]
		live, fi, err := e.readMasked(ctx, c, p)
		if err != nil {
			return nil, err
		}
		fc := FileChange{Path: p, Rel: e.rel(c, p), Language: languageFor(p), Original: live, Modified: df.Content,
			New: !fi.Exists, Delete: df.Delete}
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
		if c.Root != "" && strings.HasPrefix(p, c.Root+"/") && !df.Delete {
			overlay[e.rel(c, p)] = df.Content
		}
		if err := checkPlaceholders(df.Content); err != nil {
			return nil, err
		}
		secretNames = append(secretNames, Placeholders(df.Content)...)
	}
	if len(r.Files) == 0 {
		return nil, ErrNoChanges
	}
	if c.Validator != "" {
		vals, err := e.secrets.GetMany(ctx, secretNames)
		if err != nil {
			return nil, err
		}
		vr, err := e.agent.Validate(ctx, agentapi.ValidateRequest{
			Validator: c.Validator, Root: c.Root, Entry: c.Entry, Overlay: overlay, Args: c.ValidatorArgs, Secrets: vals,
		})
		if err != nil {
			return nil, fmt.Errorf("validator: %w", err)
		}
		r.Validation = vr
	}
	return r, nil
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
	// Force applies even if the live file changed since the draft started
	// (after the admin reviewed the three-way situation).
	Force bool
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
	e.mu.Lock()
	if e.applying[c.Name] {
		e.mu.Unlock()
		return 0, errors.New("an apply is already running for this component")
	}
	e.applying[c.Name] = true
	e.mu.Unlock()
	release := func() {
		e.mu.Lock()
		delete(e.applying, c.Name)
		e.mu.Unlock()
	}

	// The review (live files read, native validation) runs before the job
	// exists; its events become the job's first ones.
	pre := jobs.NewPrelude()
	rev, err := e.Review(jobs.WithLog(ctx, pre), c.Name)
	if err != nil {
		release()
		return 0, err
	}
	if rev.Conflicts && !req.Force {
		release()
		return 0, ErrConflict
	}
	logReview(pre, c, rev)
	if rev.Validation != nil && !rev.Validation.OK {
		release()
		return 0, fmt.Errorf("%w: %s", ErrValidation, firstLine(rev.Validation.Output))
	}
	d, err := e.loadDraft(ctx, c.Name)
	if err != nil {
		release()
		return 0, err
	}

	var (
		snapshot []snapshotFile
		written  []agentapi.FileInfo
		before   = map[string]agentapi.UnitStatus{}
	)
	actor := audit.Actor{Type: "user", ID: req.ActorID, Name: req.ActorName, IP: req.ActorIP}
	files := rev.Files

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
					if base := d.Files[f.Path].BaseRawSHA; f.SHA256 != base {
						if !req.Force {
							return fmt.Errorf("%s changed on disk since the draft was started", f.Path)
						}
						sc.Log.Warn(f.Path + " changed on disk since the draft was started; replacing it anyway (forced)")
					}
				}
				sc.Log.Infof("Checked %d live files against the versions the draft started from", len(st))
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
						Path: f.Path, Content: d.Files[f.Path].Content, Delete: f.Delete,
						ExpectSHA256: snapshotSHA(snapshot, f.Path), ExpectAbsent: f.New && !req.Force,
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
					after := d.Files[f.Path].Content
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
				c.Name, "applied", nullID(req.ActorID), req.ActorName, req.Reason, sc.JobID)
			if err != nil {
				return err
			}
			id, _ := res.LastInsertId()
			changeID = uint64(id)
			shaByPath := map[string]string{}
			for _, w := range written {
				shaByPath[w.Path] = w.SHA256
			}
			for _, f := range files {
				if f.Delete {
					continue
				}
				if _, err := insertRevision(sc, tx, revisionInsert{component: c.Name, path: f.Path, content: d.Files[f.Path].Content,
					rawSHA: shaByPath[f.Path], source: SourceEasyIMS, author: req.ActorName, authorID: req.ActorID,
					reason: req.Reason, changeID: &changeID}); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(sc, `DELETE FROM config_drafts WHERE component = ?`, c.Name); err != nil {
				return err
			}
			if err := tx.Commit(); err != nil {
				return err
			}
			e.mu.Lock()
			for p, s := range shaByPath {
				e.rawSHA[p] = s
			}
			e.mu.Unlock()
			sc.Log.Infof("Recorded change #%d in the configuration history and cleared the %s draft", changeID, c.Title)
			return nil
		},
	})

	paths := make([]string, len(files))
	stats := make([]map[string]any, len(files))
	for i, f := range files {
		paths[i] = f.Path
		stats[i] = map[string]any{"path": f.Path, "added": f.Added, "removed": f.Removed}
	}
	trigger := "Review & apply of the " + c.Title + " draft"
	if req.Reason != "" {
		trigger += ": " + req.Reason
	}
	jobID, err := e.jobs.Start(ctx, jobs.Spec{
		Kind: "config.apply", Title: "Apply " + c.Title + " configuration", CreatedBy: req.ActorID,
		Input:   map[string]any{"component": c.Name, "files": paths, "reason": req.Reason},
		Trigger: trigger,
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
					c.Name, j.Status, nullID(req.ActorID), req.ActorName, req.Reason, jobID)
			}
			_ = e.audit.Write(ctx, audit.Entry{Actor: actor, Action: "config.apply", TargetType: "component", TargetID: c.Name,
				Result: result, Error: j.Error, Details: map[string]any{"files": stats, "reason": req.Reason, "job_id": jobID, "status": j.Status}})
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
		pre.Warn("A live file changed on disk since the draft was started; applying anyway (forced after review)")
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
