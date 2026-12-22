package api

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/paulmataruso/easyims/internal/jobs"
)

// HARedeployer deploys the IMS configuration in force for a node that joined or
// left an HA pair (provision.Provisioner).
type HARedeployer interface {
	RedeployHA(ctx context.Context, reason string) (uint64, error)
}

// HARedeployFiles are the request and report files (tests change them).
var HARedeployFiles = struct{ Request, Status string }{hactl.RedeployRequestFile, hactl.RedeployStatusFile}

// haRedeployPoll is how often the deployment job is checked.
var haRedeployPoll = 2 * time.Second

// JobGetter reads a job (jobs.Runner).
type JobGetter interface {
	Get(ctx context.Context, id uint64) (*jobs.Job, error)
}

// FinishHARedeploy takes a redeploy request of the pairing commands
// (easyims-agent ha adopt, as root) when the API starts in normal mode:
// it deploys the plan in force through the normal path and reports in the
// status file, which the command waits for. The request is removed once the
// deployment ended (either way); a request the API cannot read is reported
// failed and removed.
func FinishHARedeploy(ctx context.Context, core HARedeployer, runner JobGetter, log interface {
	Info(string, ...any)
	Warn(string, ...any)
	Error(string, ...any)
}) {
	req, ok, err := hactl.ReadRedeployRequest(HARedeployFiles.Request)
	if !ok && err == nil {
		return
	}
	report := func(s hactl.RedeployStatus) {
		s.ID, s.Updated = req.ID, time.Now().UTC()
		if err := hactl.WriteRedeployStatus(HARedeployFiles.Status, s); err != nil {
			log.Warn("HA redeploy: writing the report failed", "err", err)
		}
	}
	done := func(s hactl.RedeployStatus) {
		report(s)
		if err := os.Remove(HARedeployFiles.Request); err != nil && !os.IsNotExist(err) {
			log.Warn("HA redeploy: removing the request failed", "err", err)
		}
	}
	if err != nil {
		log.Error("HA redeploy: unreadable request", "err", err)
		done(hactl.RedeployStatus{State: hactl.RedeployFailed, Error: err.Error()})
		return
	}
	log.Info("HA redeploy: deploying the IMS configuration in force", "request", req.ID, "reason", req.Reason)
	jobID, err := core.RedeployHA(ctx, req.Reason)
	if err != nil {
		log.Error("HA redeploy: the deployment didn't start", "err", err)
		done(hactl.RedeployStatus{State: hactl.RedeployFailed, Error: "The deployment didn't start: " + err.Error()})
		return
	}
	if jobID == 0 {
		done(hactl.RedeployStatus{State: hactl.RedeployDone, Detail: "no IMS configuration was ever deployed: nothing to redeploy"})
		return
	}
	report(hactl.RedeployStatus{State: hactl.RedeployStarted, JobID: jobID, Detail: fmt.Sprintf("job %d", jobID)})
	waiting := ""
	for {
		select {
		case <-ctx.Done():
			return // the request stays: the next start takes it again
		case <-time.After(haRedeployPoll):
		}
		j, err := runner.Get(ctx, jobID)
		if err != nil {
			continue
		}
		if j.FinishedAt == nil {
			if d := networkWait(j); d != "" && d != waiting {
				waiting = d
				report(hactl.RedeployStatus{State: hactl.RedeployStarted, JobID: jobID,
					Detail: fmt.Sprintf("job %d: %s. Sign in and keep it on the Network page, or it is rolled back and the deployment fails", jobID, d)})
			}
			continue
		}
		if j.Status == jobs.StatusSucceeded {
			log.Info("HA redeploy: done", "job", jobID)
			done(hactl.RedeployStatus{State: hactl.RedeployDone, JobID: jobID, Detail: fmt.Sprintf("deployed (job %d)", jobID)})
		} else {
			log.Error("HA redeploy: the deployment failed", "job", jobID, "err", j.Error)
			done(hactl.RedeployStatus{State: hactl.RedeployFailed, JobID: jobID, Error: fmt.Sprintf("the deployment (job %d) failed: %s", jobID, j.Error)})
		}
		return
	}
}

// networkWait is the detail of the deployment step that waits for a
// network change to be kept, or "".
func networkWait(j *jobs.Job) string {
	for _, s := range j.Steps {
		if s.Status == jobs.StatusRunning && strings.Contains(s.Detail, "waits for Keep") {
			return s.Detail
		}
	}
	return ""
}
