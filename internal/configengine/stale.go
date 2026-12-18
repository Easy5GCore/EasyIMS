package configengine

import (
	"context"
	"database/sql"
	"errors"
	"sort"

	"github.com/paulmataruso/easyims/internal/textmerge"
)

// Drafts follow the live file. A draft file records the sha256 of the live
// file it was started from (DraftFile.BaseRawSHA). When the live file
// changes under it (a deployment renders it again, a rollback, an edit in a
// terminal), the draft is stale: writing it back as it is would silently
// undo that change. So wherever a draft is read, reviewed or applied, a
// stale file is rebased onto the live file: the draft's edits are merged
// into the new live file with the same line-based three-way merge the IMS
// deployment uses for hand edits, and the new live sha256 becomes the
// draft's base. Only where both sides changed the same line differently is
// there a conflict; the admin settles each one at Review, and the live
// (hand-edited) line is the default.

// Choices for a conflict.
const (
	ChoiceLive = "live" // keep the live file's lines (the hand edit)
	ChoiceMine = "mine" // use the draft's lines
)

// ErrUnresolved: the draft has conflicts with the live file that were not
// answered.
var ErrUnresolved = errors.New("the draft conflicts with changes made to the live file outside EasyIMS; choose for every conflict whether to keep the live lines or use your edit")

// FileConflict is one place where the live file and the draft changed the
// same lines differently.
type FileConflict struct {
	ID   string `json:"id" doc:"Identifies the conflict; send it back with the choice"`
	Line int    `json:"line" doc:"Line of the file the draft started from where the conflict begins"`
	Live string `json:"live" doc:"The live file's lines (the hand edit)"`
	Mine string `json:"mine" doc:"The draft's lines; empty when the draft removes the file"`
	// Delete: the draft removes the file, which changed since.
	Delete bool `json:"delete,omitempty" required:"false"`
}

func fileConflicts(cs []textmerge.Conflict) []FileConflict {
	out := make([]FileConflict, len(cs))
	for i, c := range cs {
		out[i] = FileConflict{ID: c.ID, Line: c.Line, Live: c.Theirs, Mine: c.Ours}
	}
	return out
}

// deleteConflictID names the single conflict of a draft that removes a file
// that changed since.
const deleteConflictID = "delete"

// baseContent is the content (secrets as placeholders) the live file had
// when its sha256 was rawSHA, from the history. A file that didn't exist
// has "" with ok; ok is false when the history doesn't have the version.
func (e *Engine) baseContent(ctx context.Context, component, path, rawSHA string) (string, bool, error) {
	if rawSHA == "" {
		return "", true, nil
	}
	var content string
	err := e.db.QueryRowContext(ctx, `SELECT content FROM config_revisions WHERE component = ? AND path = ? AND raw_sha256 = ? ORDER BY id DESC LIMIT 1`,
		component, path, rawSHA).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return content, true, nil
}

// draftFor loads a component's draft and brings it up to date with the live
// files (see the comment above). conflicts names, per path, what the merge
// couldn't settle: those files stay as they are, stale. The rebased draft
// is saved, unless the component is being applied right now (locked: by the
// caller, which is that apply).
func (e *Engine) draftFor(ctx context.Context, c Component, locked bool) (*Draft, map[string][]FileConflict, error) {
	d, err := e.loadDraft(ctx, c.Name)
	if err != nil || d == nil || len(d.Files) == 0 {
		return d, nil, err
	}
	changed, conflicts, err := e.syncDraft(ctx, c, d, nil)
	if err != nil {
		return nil, nil, err
	}
	if changed && (locked || !e.IsBusy(c.Name)) {
		var by uint64
		if d.UpdatedBy != nil {
			by = *d.UpdatedBy
		}
		if err := e.saveDraft(ctx, d, by); err != nil {
			return nil, nil, err
		}
	}
	return d, conflicts, nil
}

// syncDraft rebases every stale file of d onto its live file, in memory. A
// file whose conflicts have an answer in choices (path -> conflict id ->
// ChoiceLive/ChoiceMine) is settled with it; with no answer, a conflicting
// file is left alone and listed in conflicts. A draft file whose edits the
// live file already has is dropped.
func (e *Engine) syncDraft(ctx context.Context, c Component, d *Draft, choices map[string]map[string]string) (changed bool, conflicts map[string][]FileConflict, err error) {
	paths := make([]string, 0, len(d.Files))
	for p := range d.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		df := d.Files[p]
		live, fi, err := e.readMasked(ctx, c, p)
		if err != nil {
			return false, nil, err
		}
		if fi.SHA256 == df.BaseRawSHA {
			continue
		}
		answers := choices[p]
		if df.Delete {
			if !fi.Exists {
				delete(d.Files, p) // already gone
				changed = true
				continue
			}
			switch answers[deleteConflictID] {
			case ChoiceMine:
				df.BaseRawSHA = fi.SHA256
				d.Files[p] = df
			case ChoiceLive:
				delete(d.Files, p)
			default:
				if conflicts == nil {
					conflicts = map[string][]FileConflict{}
				}
				conflicts[p] = []FileConflict{{ID: deleteConflictID, Line: 1, Live: live, Delete: true}}
				continue
			}
			changed = true
			continue
		}
		// A version the history doesn't have is merged as if the file were
		// new: the whole file is then one conflict.
		base, _, err := e.baseContent(ctx, c.Name, p, df.BaseRawSHA)
		if err != nil {
			return false, nil, err
		}
		unanswered := false
		merged, cs := textmerge.Merge(base, df.Content, live, func(x textmerge.Conflict) bool {
			switch answers[x.ID] {
			case ChoiceMine:
				return true
			case ChoiceLive:
				return false
			}
			unanswered = true
			return false
		})
		if unanswered {
			if conflicts == nil {
				conflicts = map[string][]FileConflict{}
			}
			conflicts[p] = fileConflicts(cs)
			continue
		}
		changed = true
		if merged == live && fi.Exists {
			delete(d.Files, p) // the live file already has the draft's edits
			continue
		}
		d.Files[p] = DraftFile{Content: merged, BaseRawSHA: fi.SHA256, Rebased: true}
	}
	return changed, conflicts, nil
}

// resolveDraft settles the conflicts of a component's draft with the admin's
// choices (path -> conflict id -> ChoiceLive/ChoiceMine) and saves the
// result. Every conflict needs an answer.
func (e *Engine) resolveDraft(ctx context.Context, c Component, choices map[string]map[string]string, userID uint64) error {
	d, err := e.loadDraft(ctx, c.Name)
	if err != nil || d == nil {
		return err
	}
	_, conflicts, err := e.syncDraft(ctx, c, d, choices)
	if err != nil {
		return err
	}
	if len(conflicts) > 0 {
		return ErrUnresolved
	}
	return e.saveDraft(ctx, d, userID)
}
