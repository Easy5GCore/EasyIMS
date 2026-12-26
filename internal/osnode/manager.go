package osnode

import (
	"context"
	"sort"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
)

// Manager is the API's side: it queues the root jobs and reads their state
// from the job files, so it works on a standby (read-only database) and across
// a restart of the API.
type Manager struct {
	Env Env
	// Kick asks the agent to start a queued job now (the agent also sweeps by
	// itself every few seconds); nil: wait for the sweep.
	Kick func(ctx context.Context, id string) error
}

func (m *Manager) submitter() *hostjob.Submitter {
	return &hostjob.Submitter{
		Store:    &hostjob.Store{FS: hostjob.OSFS{}, Dir: m.Env.JobsDir()},
		Registry: m.Env.NewRegistry(),
		Clock:    hostjob.SystemClock{},
	}
}

// Submit queues a job and asks the agent to start it. idem makes a retried
// call return the first job.
func (m *Manager) Submit(ctx context.Context, kind string, args any, actor hostjob.Actor, idem string) (*hostjob.Job, error) {
	j, created, err := m.submitter().Submit(hostjob.Submission{Kind: kind, Args: args, Actor: actor, IdempotencyKey: idem})
	if err != nil {
		return nil, err
	}
	if created && m.Kick != nil {
		_ = m.Kick(ctx, j.Request.ID) // a failed kick is not an error: the agent's sweep starts the job
	}
	return j, nil
}

// Job returns one job.
func (m *Manager) Job(id string) (*hostjob.Job, error) { return m.submitter().Get(id) }

// Act asks root to confirm, revert or cancel a job.
func (m *Manager) Act(id, action string, actor hostjob.Actor) error {
	return m.submitter().Act(id, action, actor)
}

// Kinds are the kinds this manager queues (the ones of osKinds).
var osKinds = map[string]bool{KindUpdatesApply: true, KindUpdatesPolicy: true, KindShutdown: true, KindSwap: true,
	KindSysctl: true, KindAccess: true, KindStorageGrow: true}

// IsOSKind reports whether kind belongs to this package.
func IsOSKind(kind string) bool { return osKinds[kind] }

// Recent returns the newest limit jobs of these kinds, newest first.
func (m *Manager) Recent(limit int) ([]hostjob.Job, error) {
	all, err := m.submitter().List()
	if err != nil {
		return nil, err
	}
	var out []hostjob.Job
	for i := len(all) - 1; i >= 0 && len(out) < limit; i-- {
		if osKinds[all[i].Request.Kind] {
			out = append(out, all[i])
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Request.Created.After(out[b].Request.Created) })
	return out, nil
}

// Wait polls a job until it is finished or ctx is done.
func (m *Manager) Wait(ctx context.Context, id string, every time.Duration) (*hostjob.Job, error) {
	if every <= 0 {
		every = 200 * time.Millisecond
	}
	for {
		j, err := m.Job(id)
		if err != nil {
			return nil, err
		}
		if j.State.Status.Terminal() || j.State.Status == hostjob.AwaitingConfirm {
			return j, nil
		}
		select {
		case <-ctx.Done():
			return j, ctx.Err()
		case <-time.After(every):
		}
	}
}
