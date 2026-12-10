// Package jobs runs durable, multi-step workflows (wizards, provisioning
// sagas, config applies) with per-step progress, compensation and live
// events.
//
// A job is a sequence of steps. Each step has a Do and an optional Undo.
// If a step fails, completed steps are compensated in reverse order. If a
// compensation also fails, the job ends "partial" and the UI shows exactly
// which components are in which state, so nothing is hidden.
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/ws"
)

// Status values.
const (
	StatusPending    = "pending"
	StatusRunning    = "running"
	StatusSucceeded  = "succeeded"
	StatusFailed     = "failed"
	StatusRolledBack = "rolled_back"
	StatusPartial    = "partial"

	StepPending            = "pending"
	StepRunning            = "running"
	StepSucceeded          = "succeeded"
	StepFailed             = "failed"
	StepSkipped            = "skipped"
	StepCompensated        = "compensated"
	StepCompensationFailed = "compensation_failed"
)

// StepContext is passed to step functions.
type StepContext struct {
	context.Context
	JobID uint64
	// Detail records a human-readable note for the current step.
	Detail func(string)
	// Values carries data between steps of the same job.
	Values map[string]any
}

// Step is one unit of work.
type Step struct {
	Name string
	Do   func(*StepContext) error
	Undo func(*StepContext) error // optional compensation
}

// Spec describes a job to run.
type Spec struct {
	Kind      string
	Title     string
	CreatedBy uint64
	Input     any
	Steps     []Step
	// Result, if set, produces the job's result after all steps succeed.
	Result func(*StepContext) any
}

// Job is a stored job with its steps.
type Job struct {
	ID         uint64          `json:"id"`
	Kind       string          `json:"kind"`
	Title      string          `json:"title"`
	Status     string          `json:"status"`
	CreatedBy  *uint64         `json:"created_by,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      string          `json:"error,omitempty"`
	Progress   int             `json:"progress"`
	CreatedAt  time.Time       `json:"created_at"`
	StartedAt  *time.Time      `json:"started_at,omitempty"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
	Steps      []JobStep       `json:"steps"`
}

// JobStep is a stored step.
type JobStep struct {
	Seq        int        `json:"seq"`
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	Detail     string     `json:"detail,omitempty"`
	Error      string     `json:"error,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Runner executes jobs.
type Runner struct {
	db  *sql.DB
	hub *ws.Hub
	log *slog.Logger
	wg  sync.WaitGroup
}

// NewRunner returns a runner.
func NewRunner(db *sql.DB, hub *ws.Hub, log *slog.Logger) *Runner {
	return &Runner{db: db, hub: hub, log: log}
}

// Wait blocks until running jobs finish (used at shutdown).
func (r *Runner) Wait() { r.wg.Wait() }

// RecoverInterrupted marks jobs left "running" by a previous process as
// failed, so they are visible and can be retried. Call once at startup.
func (r *Runner) RecoverInterrupted(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, error = 'interrupted by a restart of easyims-api', finished_at = ?
		  WHERE status IN (?, ?)`, StatusFailed, time.Now().UTC(), StatusRunning, StatusPending)
	return err
}

// Start records the job and runs it in the background. It returns the job ID.
func (r *Runner) Start(ctx context.Context, spec Spec) (uint64, error) {
	id, err := r.create(ctx, spec)
	if err != nil {
		return 0, err
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		// Jobs outlive the HTTP request that started them.
		_ = r.run(context.WithoutCancel(ctx), id, spec)
	}()
	return id, nil
}

// Run records and runs the job synchronously, returning its final state.
func (r *Runner) Run(ctx context.Context, spec Spec) (*Job, error) {
	id, err := r.create(ctx, spec)
	if err != nil {
		return nil, err
	}
	runErr := r.run(ctx, id, spec)
	j, err := r.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return j, runErr
}

func (r *Runner) create(ctx context.Context, spec Spec) (uint64, error) {
	var input any
	if spec.Input != nil {
		b, err := json.Marshal(spec.Input)
		if err != nil {
			return 0, err
		}
		input = string(b)
	}
	var createdBy any
	if spec.CreatedBy != 0 {
		createdBy = spec.CreatedBy
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `INSERT INTO jobs (kind, title, status, created_by, input) VALUES (?,?,?,?,?)`,
		spec.Kind, spec.Title, StatusPending, createdBy, input)
	if err != nil {
		return 0, err
	}
	id64, _ := res.LastInsertId()
	for i, s := range spec.Steps {
		if _, err := tx.ExecContext(ctx, `INSERT INTO job_steps (job_id, seq, name, status) VALUES (?,?,?,?)`,
			id64, i, s.Name, StepPending); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	id := uint64(id64)
	r.publish(id, "created", map[string]any{"kind": spec.Kind, "title": spec.Title})
	return id, nil
}

func (r *Runner) publish(id uint64, typ string, data any) {
	if r.hub == nil {
		return
	}
	r.hub.Publish(ws.Event{Topic: fmt.Sprintf("job:%d", id), Type: typ, Data: data})
}

func (r *Runner) setStep(ctx context.Context, id uint64, seq int, status, detail, errStr string) {
	now := time.Now().UTC()
	var q string
	switch status {
	case StepRunning:
		q = `UPDATE job_steps SET status = ?, started_at = ?, detail = COALESCE(NULLIF(?, ''), detail), error = NULLIF(?, '') WHERE job_id = ? AND seq = ?`
	default:
		q = `UPDATE job_steps SET status = ?, finished_at = ?, detail = COALESCE(NULLIF(?, ''), detail), error = NULLIF(?, '') WHERE job_id = ? AND seq = ?`
	}
	if _, err := r.db.ExecContext(ctx, q, status, now, detail, errStr, id, seq); err != nil {
		r.log.Error("job step update failed", "job", id, "seq", seq, "err", err)
	}
	r.publish(id, "step", map[string]any{"seq": seq, "status": status, "detail": detail, "error": errStr})
}

func (r *Runner) setJob(ctx context.Context, id uint64, status string, progress int, errStr string, result any, finished bool) {
	var resJSON any
	if result != nil {
		if b, err := json.Marshal(result); err == nil {
			resJSON = string(b)
		}
	}
	now := time.Now().UTC()
	var err error
	if finished {
		_, err = r.db.ExecContext(ctx, `UPDATE jobs SET status = ?, progress = ?, error = NULLIF(?, ''), result = COALESCE(?, result), finished_at = ? WHERE id = ?`,
			status, progress, errStr, resJSON, now, id)
	} else {
		_, err = r.db.ExecContext(ctx, `UPDATE jobs SET status = ?, progress = ?, started_at = COALESCE(started_at, ?) WHERE id = ?`,
			status, progress, now, id)
	}
	if err != nil {
		r.log.Error("job update failed", "job", id, "err", err)
	}
	r.publish(id, "status", map[string]any{"status": status, "progress": progress, "error": errStr, "result": result})
}

func (r *Runner) run(ctx context.Context, id uint64, spec Spec) error {
	sc := &StepContext{Context: ctx, JobID: id, Values: map[string]any{}}
	n := len(spec.Steps)
	r.setJob(ctx, id, StatusRunning, 0, "", nil, false)

	done := []int{}
	var failErr error
	failedAt := -1
	for i, s := range spec.Steps {
		seq := i
		sc.Detail = func(d string) { r.setStep(ctx, id, seq, StepRunning, d, "") }
		r.setStep(ctx, id, i, StepRunning, "", "")
		err := safeCall(s.Do, sc)
		if err != nil {
			r.setStep(ctx, id, i, StepFailed, "", err.Error())
			failErr = err
			failedAt = i
			break
		}
		r.setStep(ctx, id, i, StepSucceeded, "", "")
		done = append(done, i)
		r.setJob(ctx, id, StatusRunning, (i+1)*100/max(n, 1), "", nil, false)
	}

	if failErr == nil {
		var result any
		if spec.Result != nil {
			result = spec.Result(sc)
		}
		r.setJob(ctx, id, StatusSucceeded, 100, "", result, true)
		return nil
	}

	for i := failedAt + 1; i < n; i++ {
		r.setStep(ctx, id, i, StepSkipped, "", "")
	}
	compensationFailed := false
	for k := len(done) - 1; k >= 0; k-- {
		i := done[k]
		s := spec.Steps[i]
		if s.Undo == nil {
			continue
		}
		seq := i
		sc.Detail = func(d string) { r.setStep(ctx, id, seq, StepSucceeded, d, "") }
		if err := safeCall(s.Undo, sc); err != nil {
			compensationFailed = true
			r.setStep(ctx, id, i, StepCompensationFailed, "", err.Error())
		} else {
			r.setStep(ctx, id, i, StepCompensated, "", "")
		}
	}
	status := StatusRolledBack
	if compensationFailed {
		status = StatusPartial
	} else if len(done) == 0 {
		status = StatusFailed
	}
	r.setJob(ctx, id, status, 100, failErr.Error(), nil, true)
	return failErr
}

func safeCall(f func(*StepContext) error, sc *StepContext) (err error) {
	if f == nil {
		return nil
	}
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("internal error: %v", p)
		}
	}()
	return f(sc)
}

// ErrNotFound is returned for unknown jobs.
var ErrNotFound = errors.New("job not found")

// Get returns a job with its steps.
func (r *Runner) Get(ctx context.Context, id uint64) (*Job, error) {
	var j Job
	var createdBy sql.NullInt64
	var input, result, errStr sql.NullString
	var started, finished sql.NullTime
	err := r.db.QueryRowContext(ctx,
		`SELECT id, kind, title, status, created_by, input, result, error, progress, created_at, started_at, finished_at FROM jobs WHERE id = ?`, id).
		Scan(&j.ID, &j.Kind, &j.Title, &j.Status, &createdBy, &input, &result, &errStr, &j.Progress, &j.CreatedAt, &started, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if createdBy.Valid {
		v := uint64(createdBy.Int64)
		j.CreatedBy = &v
	}
	if input.Valid {
		j.Input = json.RawMessage(input.String)
	}
	if result.Valid {
		j.Result = json.RawMessage(result.String)
	}
	j.Error = errStr.String
	if started.Valid {
		j.StartedAt = &started.Time
	}
	if finished.Valid {
		j.FinishedAt = &finished.Time
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT seq, name, status, detail, error, started_at, finished_at FROM job_steps WHERE job_id = ? ORDER BY seq`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	j.Steps = []JobStep{}
	for rows.Next() {
		var s JobStep
		var detail, e sql.NullString
		var st, fi sql.NullTime
		if err := rows.Scan(&s.Seq, &s.Name, &s.Status, &detail, &e, &st, &fi); err != nil {
			return nil, err
		}
		s.Detail, s.Error = detail.String, e.String
		if st.Valid {
			s.StartedAt = &st.Time
		}
		if fi.Valid {
			s.FinishedAt = &fi.Time
		}
		j.Steps = append(j.Steps, s)
	}
	return &j, rows.Err()
}

// List returns recent jobs (without steps), newest first.
func (r *Runner) List(ctx context.Context, kind string, limit int) ([]Job, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT id, kind, title, status, progress, error, created_at, started_at, finished_at FROM jobs`
	args := []any{}
	if kind != "" {
		q += ` WHERE kind = ?`
		args = append(args, kind)
	}
	q += fmt.Sprintf(` ORDER BY id DESC LIMIT %d`, limit)
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		var j Job
		var errStr sql.NullString
		var st, fi sql.NullTime
		if err := rows.Scan(&j.ID, &j.Kind, &j.Title, &j.Status, &j.Progress, &errStr, &j.CreatedAt, &st, &fi); err != nil {
			return nil, err
		}
		j.Steps = []JobStep{}
		j.Error = errStr.String
		if st.Valid {
			j.StartedAt = &st.Time
		}
		if fi.Valid {
			j.FinishedAt = &fi.Time
		}
		j.Steps = []JobStep{}
		out = append(out, j)
	}
	return out, rows.Err()
}
