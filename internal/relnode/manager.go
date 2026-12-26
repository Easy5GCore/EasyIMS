package relnode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/release"
)

// Manager is the API's side: it receives an upload, queues the root jobs and
// reads their state from the job files (so it works on a standby, with a
// read-only database, and across a restart of the API).
type Manager struct {
	Env Env
	// Kick asks the agent to start a queued job now (the agent also sweeps by
	// itself every few seconds); nil: wait for the sweep.
	Kick func(ctx context.Context, id string) error
	// Poll is how often Upload waits on the job (default 200 ms).
	Poll time.Duration
}

func (m *Manager) submitter() *hostjob.Submitter {
	return &hostjob.Submitter{
		Store:    &hostjob.Store{FS: hostjob.OSFS{}, Dir: m.Env.JobsDir()},
		Registry: m.Env.NewRegistry(),
		Clock:    hostjob.SystemClock{},
	}
}

func (m *Manager) poll() time.Duration {
	if m.Poll > 0 {
		return m.Poll
	}
	return 200 * time.Millisecond
}

// Submit queues a job and asks the agent to start it.
func (m *Manager) Submit(ctx context.Context, kind string, args any, actor hostjob.Actor, idem string) (*hostjob.Job, error) {
	j, created, err := m.submitter().Submit(hostjob.Submission{Kind: kind, Args: args, Actor: actor, IdempotencyKey: idem})
	if err != nil {
		return nil, err
	}
	if created && m.Kick != nil {
		// A failed kick is not an error: the agent's own sweep starts the job.
		_ = m.Kick(ctx, j.Request.ID)
	}
	return j, nil
}

// Wait polls a job until it is finished or ctx is done.
func (m *Manager) Wait(ctx context.Context, id string) (*hostjob.Job, error) {
	s := m.submitter()
	for {
		j, err := s.Get(id)
		if err != nil {
			return nil, err
		}
		if j.State.Status.Terminal() {
			return j, nil
		}
		select {
		case <-ctx.Done():
			return j, ctx.Err()
		case <-time.After(m.poll()):
		}
	}
}

// Job returns one job.
func (m *Manager) Job(id string) (*hostjob.Job, error) { return m.submitter().Get(id) }

// Upload is the whole of POST /system/releases: it streams body to the
// incoming directory under the size cap, checks the sha256 the caller gave,
// queues release.stage and waits for it. The error of a failed job comes back
// as a *CodedError (or the plain error text when it has no code).
func (m *Manager) Upload(ctx context.Context, body io.Reader, contentLength int64, pin, signature string, allowPinned bool, actor hostjob.Actor) (*StageResult, error) {
	if pin != "" && !reHex.MatchString(pin) {
		return nil, coded(CodeSHAMismatch, errors.New("X-Release-SHA256 must be 64 hex digits"))
	}
	if signature != "" {
		if _, err := release.ParseSignature([]byte(signature)); err != nil {
			return nil, coded(CodeBadSignature, err)
		}
	}
	if err := os.MkdirAll(m.Env.IncomingDir(), 0o700); err != nil {
		return nil, err
	}
	rcv, err := release.Receive(body, m.Env.IncomingDir(), m.Env.maxUpload(), contentLength)
	if err != nil {
		if errors.Is(err, release.ErrTooLarge) {
			return nil, coded(CodeTooLarge, err)
		}
		return nil, err
	}
	queued := false
	defer func() {
		if !queued {
			_ = os.Remove(rcv.Path)
		}
	}()
	if pin != "" && !strings.EqualFold(pin, rcv.SHA256) {
		return nil, coded(CodeSHAMismatch, fmt.Errorf("the upload has sha256 %s, not the %s that was pinned", rcv.SHA256, strings.ToLower(pin)))
	}
	args := StageArgs{Incoming: filepath.Base(rcv.Path), SHA256: rcv.SHA256, Pin: strings.ToLower(pin), Signature: signature, AllowPinned: allowPinned}
	j, err := m.Submit(ctx, KindStage, args, actor, "")
	if err != nil {
		return nil, err
	}
	queued = true
	j, err = m.Wait(ctx, j.Request.ID)
	if err != nil {
		return nil, err
	}
	if j.State.Status != hostjob.Succeeded {
		return nil, jobError(j)
	}
	var res StageResult
	if err := json.Unmarshal(j.State.Result, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// jobError turns a failed job into an error carrying its code.
func jobError(j *hostjob.Job) error {
	msg := j.State.Error
	if msg == "" {
		msg = "the job ended " + string(j.State.Status)
	}
	if code := CodeOf(msg); code != "" {
		return &CodedError{Code: code, Err: errors.New(strings.TrimPrefix(msg, code+": "))}
	}
	return errors.New(msg)
}

// JobError is jobError for callers outside the package.
func JobError(j *hostjob.Job) error { return jobError(j) }

// List is GET /system/releases.
func (m *Manager) List() ([]release.Entry, error) {
	es, err := m.Env.Store().List()
	if err != nil {
		return nil, err
	}
	if es == nil {
		es = []release.Entry{}
	}
	return es, nil
}

// Delete queues release.delete and waits for it.
func (m *Manager) Delete(ctx context.Context, version string, actor hostjob.Actor) error {
	if err := release.ValidVersion(version); err != nil {
		return coded(CodeNotFound, err)
	}
	j, err := m.Submit(ctx, KindDelete, DeleteArgs{Version: version}, actor, "")
	if err != nil {
		return err
	}
	j, err = m.Wait(ctx, j.Request.ID)
	if err != nil {
		return err
	}
	if j.State.Status != hostjob.Succeeded {
		return jobError(j)
	}
	return nil
}

// StartInstall queues release.install (detached) and returns the job at once.
// idem makes a retried call return the first job.
func (m *Manager) StartInstall(ctx context.Context, a InstallArgs, actor hostjob.Actor, idem string) (*hostjob.Job, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	es, err := m.Env.Store().List()
	if err != nil {
		return nil, err
	}
	found := false
	for _, e := range es {
		if SameVersion(e.Version, a.Version) {
			found = true
			a.Version = e.Version
		}
	}
	if !found {
		return nil, coded(CodeNotFound, fmt.Errorf("release %s is not staged", a.Version))
	}
	return m.Submit(ctx, KindInstall, a, actor, idem)
}

// StartRollback queues release.rollback.
func (m *Manager) StartRollback(ctx context.Context, a RollbackArgs, actor hostjob.Actor, idem string) (*hostjob.Job, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	if _, err := m.Env.Store().RollbackTarget(); err != nil {
		return nil, coded(CodeNoPrevious, err)
	}
	return m.Submit(ctx, KindRollback, a, actor, idem)
}

// Upgrade is GET /system/upgrade: the last install or rollback job.
type Upgrade struct {
	JobID    string          `json:"job_id"`
	Kind     string          `json:"kind"`
	State    string          `json:"state"`
	Step     string          `json:"step,omitempty"`
	Progress int             `json:"progress"`
	Log      []string        `json:"log_tail,omitempty"`
	Result   *InstallResult  `json:"result,omitempty"`
	Error    string          `json:"error,omitempty"`
	Started  *time.Time      `json:"started,omitempty"`
	Finished *time.Time      `json:"finished,omitempty"`
	Args     json.RawMessage `json:"args,omitempty"`
	Actor    hostjob.Actor   `json:"actor"`
}

// Last returns the newest install or rollback job (nil: none yet). It reads the
// job files, so it answers the same before, during and after the restart of the API.
func (m *Manager) Last() (*Upgrade, error) {
	jobs, err := m.submitter().List()
	if err != nil {
		return nil, err
	}
	for i := len(jobs) - 1; i >= 0; i-- {
		j := jobs[i]
		if j.Request.Kind != KindInstall && j.Request.Kind != KindRollback {
			continue
		}
		u := &Upgrade{JobID: j.Request.ID, Kind: j.Request.Kind, State: string(j.State.Status), Step: j.State.Step,
			Progress: j.State.Progress, Log: j.State.LogTail, Error: j.State.Error, Started: j.State.Started,
			Finished: j.State.Finished, Args: j.Request.Args, Actor: j.Request.Actor}
		if u.State == "" {
			u.State = string(hostjob.Queued)
		}
		if len(j.State.Result) > 0 {
			var r InstallResult
			if json.Unmarshal(j.State.Result, &r) == nil {
				u.Result = &r
			}
		}
		return u, nil
	}
	return nil, nil
}
