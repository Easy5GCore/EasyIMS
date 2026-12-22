package configengine

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Revision sources.
const (
	SourceEasyIMS  = "easyims"
	SourceExternal = "external"
	SourceInitial  = "initial"
	SourceRestore  = "restore"
	SourceUpgrade  = "upgrade"
	SourceBase     = "base"
)

// RevisionMeta describes a stored revision (without content).
type RevisionMeta struct {
	ID         uint64    `json:"id"`
	Component  string    `json:"component"`
	Path       string    `json:"path"`
	SHA256     string    `json:"sha256"`
	RawSHA     string    `json:"-"`
	Source     string    `json:"source"`
	ChangeID   *uint64   `json:"change_id,omitempty"`
	AuthorName string    `json:"author_name"`
	Reason     string    `json:"reason"`
	CreatedAt  time.Time `json:"created_at"`
	// Restorable is true for a state the live file had (and can be rolled
	// back to); false for an IMS-setup rendering that was merged with the
	// admin's edits before it was written.
	Restorable bool `json:"restorable"`
	// Deleted marks the file's removal (its content is empty).
	Deleted bool `json:"deleted,omitempty"`
}

// Revision includes content (secrets as placeholders).
type Revision struct {
	RevisionMeta
	Content string `json:"content"`
}

type revisionInsert struct {
	component, path, content, rawSHA, source, author, reason string
	changeID                                                 *uint64
	authorID                                                 uint64
	deleted                                                  bool
}

func insertRevision(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, r revisionInsert) (uint64, error) {
	var authorID any
	if r.authorID != 0 {
		authorID = r.authorID
	}
	var changeID any
	if r.changeID != nil {
		changeID = *r.changeID
	}
	res, err := q.ExecContext(ctx,
		`INSERT INTO config_revisions (component, path, content, sha256, raw_sha256, deleted, source, change_id, author_id, author_name, reason)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		r.component, r.path, r.content, shaHex(r.content), r.rawSHA, r.deleted, r.source, changeID, authorID, r.author, r.reason)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return uint64(id), nil
}

const revCols = `id, component, path, sha256, raw_sha256, deleted, source, change_id, author_name, reason, created_at`

// liveState selects the revisions that are states the live file had: as
// written (with its raw sha256) or removed.
const liveState = `(raw_sha256 <> '' OR deleted)`

func scanMeta(sc interface{ Scan(...any) error }) (RevisionMeta, error) {
	var m RevisionMeta
	var change sql.NullInt64
	if err := sc.Scan(&m.ID, &m.Component, &m.Path, &m.SHA256, &m.RawSHA, &m.Deleted, &m.Source, &change, &m.AuthorName, &m.Reason, &m.CreatedAt); err != nil {
		return m, err
	}
	m.Restorable = m.RawSHA != "" || m.Deleted
	if change.Valid {
		v := uint64(change.Int64)
		m.ChangeID = &v
	}
	return m, nil
}

// latestRevision returns the newest recorded state of a live file: as
// written (with its raw sha256) or removed. An IMS-setup rendering that was
// only merged doesn't count. A removed file's RawSHA is "", like the sha256
// the agent reports for a missing file.
func (e *Engine) latestRevision(ctx context.Context, component, path string) (*RevisionMeta, error) {
	row := e.db.QueryRowContext(ctx, `SELECT `+revCols+` FROM config_revisions WHERE component = ? AND path = ? AND `+liveState+` ORDER BY id DESC LIMIT 1`, component, path)
	m, err := scanMeta(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// Revisions lists a file's revisions (or all files' when path is empty).
func (e *Engine) Revisions(ctx context.Context, component, path string, limit int) ([]RevisionMeta, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := `SELECT ` + revCols + ` FROM config_revisions WHERE component = ?`
	args := []any{component}
	if path != "" {
		q += ` AND path = ?`
		args = append(args, path)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := e.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RevisionMeta{}
	for rows.Next() {
		m, err := scanMeta(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetRevision returns one revision with content.
func (e *Engine) GetRevision(ctx context.Context, id uint64) (*Revision, error) {
	row := e.db.QueryRowContext(ctx, `SELECT `+revCols+`, content FROM config_revisions WHERE id = ?`, id)
	var r Revision
	var change sql.NullInt64
	err := row.Scan(&r.ID, &r.Component, &r.Path, &r.SHA256, &r.RawSHA, &r.Deleted, &r.Source, &change, &r.AuthorName, &r.Reason, &r.CreatedAt, &r.Content)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("revision not found")
	}
	if err != nil {
		return nil, err
	}
	if change.Valid {
		v := uint64(change.Int64)
		r.ChangeID = &v
	}
	r.Restorable = r.RawSHA != "" || r.Deleted
	return &r, nil
}

// RestoreToDraft loads a revision's content into the draft for review.
func (e *Engine) RestoreToDraft(ctx context.Context, id uint64, userID uint64) (*Revision, error) {
	r, err := e.GetRevision(ctx, id)
	if err != nil {
		return nil, err
	}
	if r.Deleted {
		return nil, errors.New("this revision records the file's removal; roll back to it instead")
	}
	if err := e.PutDraftFile(ctx, r.Component, r.Path, r.Content, userID); err != nil {
		return nil, err
	}
	return r, nil
}

// ChangeSet is a committed change set.
type ChangeSet struct {
	ID         uint64         `json:"id"`
	Component  string         `json:"component"`
	Status     string         `json:"status"`
	AuthorName string         `json:"author_name"`
	Reason     string         `json:"reason"`
	JobID      *uint64        `json:"job_id,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
	Revisions  []RevisionMeta `json:"revisions,omitempty"`
}

// Changes lists recent change sets for a component ("" for all).
func (e *Engine) Changes(ctx context.Context, component string, limit int) ([]ChangeSet, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT id, component, status, author_name, reason, job_id, created_at FROM config_changes`
	args := []any{}
	if component != "" {
		q += ` WHERE component = ?`
		args = append(args, component)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := e.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChangeSet{}
	for rows.Next() {
		var c ChangeSet
		var job sql.NullInt64
		if err := rows.Scan(&c.ID, &c.Component, &c.Status, &c.AuthorName, &c.Reason, &job, &c.CreatedAt); err != nil {
			return nil, err
		}
		if job.Valid {
			v := uint64(job.Int64)
			c.JobID = &v
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// LastBase returns the content EasyIMS last rendered for a file (its "base"
// revision), used to tell the admin's own edits from EasyIMS's changes.
func (e *Engine) LastBase(ctx context.Context, component, path string) (string, bool, error) {
	var id uint64
	err := e.db.QueryRowContext(ctx, `SELECT id FROM config_revisions WHERE component = ? AND path = ? AND source = ? AND NOT deleted ORDER BY id DESC LIMIT 1`,
		component, path, SourceBase).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	r, err := e.GetRevision(ctx, id)
	if err != nil {
		return "", false, err
	}
	return r.Content, true, nil
}

// LatestState returns the newest recorded state of a live file with its
// content (secrets as placeholders), or nil when the history has none.
func (e *Engine) LatestState(ctx context.Context, component, path string) (*Revision, error) {
	m, err := e.latestRevision(ctx, component, path)
	if err != nil || m == nil {
		return nil, err
	}
	return e.GetRevision(ctx, m.ID)
}

// RecordedPaths lists the files of a component whose newest recorded live
// state exists (not deleted): what the node that recorded them runs, files
// added there by hand included.
func (e *Engine) RecordedPaths(ctx context.Context, component string) ([]string, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT r.path FROM config_revisions r
		JOIN (SELECT path, MAX(id) AS id FROM config_revisions WHERE component = ? AND `+liveState+` GROUP BY path) l ON l.id = r.id
		WHERE NOT r.deleted ORDER BY r.path`, component)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		if haOwned(p) {
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LiveRecorded reports whether a live file's state (its raw sha256, "" when
// the file is missing) is the newest one the history has, that is, the
// file wasn't changed outside EasyIMS since. A file the history doesn't
// know is recorded only if it is missing too.
func (e *Engine) LiveRecorded(ctx context.Context, component, path, liveSHA string) (bool, error) {
	last, err := e.latestRevision(ctx, component, path)
	if err != nil {
		return false, err
	}
	if last == nil {
		return liveSHA == "", nil
	}
	return last.RawSHA == liveSHA, nil
}
