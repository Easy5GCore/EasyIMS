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
		`INSERT INTO config_revisions (component, path, content, sha256, raw_sha256, source, change_id, author_id, author_name, reason)
		 VALUES (?,?,?,?,?,?,?,?,?,?)`,
		r.component, r.path, r.content, shaHex(r.content), r.rawSHA, r.source, changeID, authorID, r.author, r.reason)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return uint64(id), nil
}

const revCols = `id, component, path, sha256, raw_sha256, source, change_id, author_name, reason, created_at`

func scanMeta(sc interface{ Scan(...any) error }) (RevisionMeta, error) {
	var m RevisionMeta
	var change sql.NullInt64
	if err := sc.Scan(&m.ID, &m.Component, &m.Path, &m.SHA256, &m.RawSHA, &m.Source, &change, &m.AuthorName, &m.Reason, &m.CreatedAt); err != nil {
		return m, err
	}
	if change.Valid {
		v := uint64(change.Int64)
		m.ChangeID = &v
	}
	return m, nil
}

func (e *Engine) latestRevision(ctx context.Context, component, path string) (*RevisionMeta, error) {
	row := e.db.QueryRowContext(ctx, `SELECT `+revCols+` FROM config_revisions WHERE component = ? AND path = ? ORDER BY id DESC LIMIT 1`, component, path)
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
	err := row.Scan(&r.ID, &r.Component, &r.Path, &r.SHA256, &r.RawSHA, &r.Source, &change, &r.AuthorName, &r.Reason, &r.CreatedAt, &r.Content)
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
	return &r, nil
}

// RestoreToDraft loads a revision's content into the draft for review.
func (e *Engine) RestoreToDraft(ctx context.Context, id uint64, userID uint64) (*Revision, error) {
	r, err := e.GetRevision(ctx, id)
	if err != nil {
		return nil, err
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
	err := e.db.QueryRowContext(ctx, `SELECT id FROM config_revisions WHERE component = ? AND path = ? AND source = ? ORDER BY id DESC LIMIT 1`,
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
