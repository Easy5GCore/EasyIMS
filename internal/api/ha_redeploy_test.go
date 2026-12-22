package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/paulmataruso/easyims/internal/jobs"
)

type fakeRedeployer struct {
	job    uint64
	err    error
	reason string
}

func (f *fakeRedeployer) RedeployHA(_ context.Context, reason string) (uint64, error) {
	f.reason = reason
	return f.job, f.err
}

type fakeJobs struct {
	mu    sync.Mutex
	calls int
	// done after this many reads, with this status.
	after  int
	status string
}

func (f *fakeJobs) Get(_ context.Context, id uint64) (*jobs.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	j := &jobs.Job{ID: id, Status: jobs.StatusRunning}
	if f.calls >= f.after {
		now := time.Now()
		j.Status, j.FinishedAt = f.status, &now
		if f.status != jobs.StatusSucceeded {
			j.Error = "a unit did not start"
		}
	}
	return j, nil
}

func redeployFiles(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	old, oldPoll := HARedeployFiles, haRedeployPoll
	HARedeployFiles.Request, HARedeployFiles.Status = filepath.Join(dir, "req.json"), filepath.Join(dir, "status.json")
	haRedeployPoll = time.Millisecond
	t.Cleanup(func() { HARedeployFiles, haRedeployPoll = old, oldPoll })
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestFinishHARedeploy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		core   *fakeRedeployer
		jobs   *fakeJobs
		state  string
		jobID  uint64
		reason string
	}{
		{name: "deployed", core: &fakeRedeployer{job: 9}, jobs: &fakeJobs{after: 3, status: jobs.StatusSucceeded}, state: hactl.RedeployDone, jobID: 9},
		{name: "failed", core: &fakeRedeployer{job: 9}, jobs: &fakeJobs{after: 1, status: jobs.StatusFailed}, state: hactl.RedeployFailed, jobID: 9},
		{name: "not started", core: &fakeRedeployer{err: errors.New("busy")}, jobs: &fakeJobs{}, state: hactl.RedeployFailed},
		{name: "nothing deployed", core: &fakeRedeployer{}, jobs: &fakeJobs{}, state: hactl.RedeployDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redeployFiles(t)
			req := hactl.RedeployRequest{ID: "abc", Reason: "HA conversion", Requested: time.Now()}
			if err := hactl.WriteJSON(HARedeployFiles.Request, req, 0o644); err != nil {
				t.Fatal(err)
			}
			FinishHARedeploy(context.Background(), tc.core, tc.jobs, quiet())
			st, ok, err := hactl.ReadRedeployStatus(HARedeployFiles.Status)
			if err != nil || !ok {
				t.Fatalf("no report: %v", err)
			}
			if st.ID != "abc" || st.State != tc.state || st.JobID != tc.jobID {
				t.Fatalf("report %+v, want state %s job %d", st, tc.state, tc.jobID)
			}
			if tc.core.reason != "HA conversion" {
				t.Errorf("reason %q", tc.core.reason)
			}
			if _, err := os.Stat(HARedeployFiles.Request); !os.IsNotExist(err) {
				t.Error("the request is still there")
			}
		})
	}
}

func TestFinishHARedeployWithoutRequest(t *testing.T) {
	redeployFiles(t)
	core := &fakeRedeployer{job: 1}
	FinishHARedeploy(context.Background(), core, &fakeJobs{}, quiet())
	if core.reason != "" {
		t.Fatal("deployed without a request")
	}
	if _, err := os.Stat(HARedeployFiles.Status); !os.IsNotExist(err) {
		t.Fatal("a report without a request")
	}
}

// A stop (the API shutting down) leaves the request for the next start.
func TestFinishHARedeployKeepsRequestOnStop(t *testing.T) {
	redeployFiles(t)
	if err := hactl.WriteJSON(HARedeployFiles.Request, hactl.RedeployRequest{ID: "x"}, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	FinishHARedeploy(ctx, &fakeRedeployer{job: 4}, &fakeJobs{after: 1000}, quiet())
	if _, err := os.Stat(HARedeployFiles.Request); err != nil {
		t.Fatal("the request was dropped on a stop")
	}
}
