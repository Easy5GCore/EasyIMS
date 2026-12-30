package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/mmtelnode"
)

// The MMTel Server component (ADR-0047): easyims-mmtel is built on the node
// from the module EasyCore-MMTel at a tag. EasyManager reads each node's
// component, lists the repository's tags, and upgrades or rolls the node back,
// the standby first. The jobs are host jobs (files), so a standby serves and
// follows them; GET /jobs/{id} answers for them with EasyIMS's own status values.

// MMTelBuild is one installed build.
type MMTelBuild struct {
	Tag     string    `json:"tag" doc:"The EasyCore-MMTel tag it was built from."`
	Commit  string    `json:"commit" doc:"The commit of the tag (40 hex)."`
	Schema  int       `json:"schema" doc:"The mmtel.yaml and store schema it reads."`
	BuiltAt time.Time `json:"built_at"`
}

// MMTelPinned is what this EasyIMS release pins.
type MMTelPinned struct {
	Repo   string `json:"repo"`
	Tag    string `json:"tag"`
	Commit string `json:"commit"`
	Schema int    `json:"schema" doc:"The schema this EasyIMS renders; only tags of this schema are compatible."`
}

// MMTelRunning is what the daemon's binary says about itself.
type MMTelRunning struct {
	Version string `json:"version" doc:"The tag, from easyims-mmtel -version."`
	Commit  string `json:"commit"`
}

// MMTelJobRef is the newest MMTel Server job of the node.
type MMTelJobRef struct {
	ID    string `json:"id" doc:"Follow it on GET /jobs/{id}."`
	Kind  string `json:"kind" enum:"mmtel.upgrade,mmtel.rollback"`
	State string `json:"state" enum:"pending,running,succeeded,failed,rolled_back" doc:"The job status values of GET /jobs/{id}."`
}

// MMTelComponent is GET /system/mmtel.
type MMTelComponent struct {
	Installed *MMTelBuild   `json:"installed" doc:"The build in use (null before the installer has run here)."`
	Previous  *MMTelBuild   `json:"previous" doc:"The build kept for a rollback."`
	Pinned    MMTelPinned   `json:"pinned"`
	Running   *MMTelRunning `json:"running" doc:"What the installed binary reports with -version; null while the service is not active or the binary does not answer."`
	Service   string        `json:"service" doc:"The systemd ActiveState of easyims-mmtel.service."`
	Job       *MMTelJobRef  `json:"job" doc:"The newest MMTel Server job (finished or not); null when there has been none."`
}

// MMTelTag is one tag of the repository.
type MMTelTag struct {
	Tag        string `json:"tag"`
	Commit     string `json:"commit"`
	Schema     int    `json:"schema"`
	Compatible bool   `json:"compatible" doc:"The tag's schema equals the pinned schema."`
}

// MMTelTags is GET /system/mmtel/tags.
type MMTelTags struct {
	Repo      string     `json:"repo"`
	FetchedAt time.Time  `json:"fetched_at"`
	Tags      []MMTelTag `json:"tags" doc:"Newest first."`
}

// MMTelUpgradeRequest is POST /system/mmtel/upgrade.
type MMTelUpgradeRequest struct {
	Ref            string `json:"ref" minLength:"1" maxLength:"32" doc:"A tag of the repository, v<major>.<minor>.<patch>."`
	ExpectedCommit string `json:"expected_commit" doc:"The commit the tag must name (40 lower-case hex); the job fails if the tag resolves to another."`
	Confirm        bool   `json:"confirm" doc:"Must be true."`
}

// MMTelRollbackRequest is POST /system/mmtel/rollback.
type MMTelRollbackRequest struct {
	Confirm bool `json:"confirm" doc:"Must be true."`
}

// MMTelAccepted is the 202 answer.
type MMTelAccepted struct {
	JobID string `json:"job_id" doc:"Follow it on GET /jobs/{id}."`
}

func buildOf(b *mmtelnode.Build) *MMTelBuild {
	if b == nil {
		return nil
	}
	return &MMTelBuild{Tag: b.Tag, Commit: b.Commit, Schema: b.Schema, BuiltAt: b.BuiltAt}
}

func (s *Server) mmtelNode() (*mmtelnode.Manager, error) {
	if s.d.MMTelNode == nil {
		return nil, problem(http.StatusServiceUnavailable, "mmtel.unavailable", "the MMTel Server component is not managed on this node")
	}
	return s.d.MMTelNode, nil
}

// mmtelServiceState is the unit's ActiveState ("unknown" when the agent cannot say).
func (s *Server) mmtelServiceState(ctx context.Context, unit string) string {
	if s.d.Agent == nil {
		return "unknown"
	}
	us, err := s.d.Agent.Units(ctx, []string{unit})
	if err != nil || len(us) == 0 || us[0].ActiveState == "" {
		return "unknown"
	}
	return us[0].ActiveState
}

// mmtelBusy is the 409 for a running MMTel job or release job.
func (s *Server) mmtelBusy(m *mmtelnode.Manager) error {
	busy, err := m.Busy()
	if err != nil {
		return s.internal(err)
	}
	if !busy && s.d.Releases != nil {
		if last, err := s.d.Releases.Last(); err == nil && last != nil && !hostjob.Status(last.State).Terminal() {
			busy = true
		}
	}
	if busy {
		return problem(http.StatusConflict, mmtelnode.CodeBusy, "an MMTel Server or release job is running on this node: wait for it (GET /system/mmtel)")
	}
	return nil
}

func (s *Server) mmtelSubmitErr(err error) error {
	switch {
	case errors.Is(err, hostjob.ErrConflict), errors.Is(err, hostjob.ErrBusy):
		return problem(http.StatusConflict, mmtelnode.CodeBusy, "an MMTel Server job is running on this node: wait for it (GET /system/mmtel)")
	case errors.Is(err, hostjob.ErrInvalid), errors.Is(err, hostjob.ErrUnknownKind):
		return problem(http.StatusUnprocessableEntity, "mmtel.invalid", err.Error())
	}
	return s.internal(err)
}

func (s *Server) registerMMTelComponent() {
	tags := []string{"system"}

	huma.Register(s.api, huma.Operation{OperationID: "getMMTelComponent", Method: http.MethodGet, Path: "/system/mmtel", Tags: tags,
		Summary: "The MMTel Server component of this node",
		Description: "The installed build and the one kept for a rollback (tag, commit, schema), what this EasyIMS pins (the repository, tag, commit and the schema it renders), " +
			"what the binary reports with -version while the service is active, the unit's ActiveState and the newest MMTel Server job. Works on a standby with the owner token. Needs system.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body MMTelComponent }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			m, err := s.mmtelNode()
			if err != nil {
				return nil, err
			}
			p := m.Env.Pinned()
			out := MMTelComponent{Installed: buildOf(m.Env.Installed()), Previous: buildOf(m.Env.Previous()),
				Pinned:  MMTelPinned{Repo: p.Repo, Tag: p.Tag, Commit: p.Commit, Schema: p.Schema},
				Service: s.mmtelServiceState(ctx, m.Env.UnitName())}
			if out.Service == "active" {
				if r := m.Env.RunningBuild(ctx); r != nil {
					out.Running = &MMTelRunning{Version: r.Version, Commit: r.Commit}
				}
			}
			j, err := m.Latest()
			if err != nil {
				return nil, s.internal(err)
			}
			if j != nil {
				out.Job = &MMTelJobRef{ID: j.Request.ID, Kind: j.Request.Kind, State: mmtelnode.StateOf(j.State.Status)}
			}
			return &struct{ Body MMTelComponent }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listMMTelTags", Method: http.MethodGet, Path: "/system/mmtel/tags", Tags: tags,
		Summary: "The release tags of the MMTel repository",
		Description: "The v<major>.<minor>.<patch> tags of the repository (git ls-remote; annotated tags give their commit), newest first. A tag is compatible when its minor version " +
			"equals the schema this EasyIMS renders. 502 mmtel.repo_unreachable when the repository cannot be listed. Needs system.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body MMTelTags }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			m, err := s.mmtelNode()
			if err != nil {
				return nil, err
			}
			l, err := m.Tags(ctx)
			if err != nil {
				return nil, problem(http.StatusBadGateway, mmtelnode.CodeUnreachable, err.Error())
			}
			out := MMTelTags{Repo: l.Repo, FetchedAt: l.FetchedAt, Tags: make([]MMTelTag, 0, len(l.Tags))}
			for _, t := range l.Tags {
				out.Tags = append(out.Tags, MMTelTag{Tag: t.Tag, Commit: t.Commit, Schema: t.Schema, Compatible: t.Compatible})
			}
			return &struct{ Body MMTelTags }{Body: out}, nil
		})

	type upgradeIn struct {
		IdempotencyKey string `header:"Idempotency-Key" required:"false" maxLength:"128" doc:"A retried call with the same key returns the first job."`
		Body           MMTelUpgradeRequest
	}
	huma.Register(s.api, huma.Operation{OperationID: "upgradeMMTel", Method: http.MethodPost, Path: "/system/mmtel/upgrade", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Build and install a tag of the MMTel server (a job)",
		Description: "Runs install-mmtel.sh as a root job: the tag is fetched, checked against expected_commit, built, installed next to the current build (which stays as the rollback) and " +
			"the service is restarted once, with a switch back when it does not stay up. Another schema than this EasyIMS renders is refused: 409 mmtel.schema. 409 mmtel.busy while an MMTel Server or release job runs. " +
			"422 when confirm is not true or ref or expected_commit is malformed. Follow the job on GET /jobs/{id}. Audited as mmtel.upgrade. Needs system.power (admin role only); works on a standby with the owner token."},
		func(ctx context.Context, in *upgradeIn) (*struct{ Body MMTelAccepted }, error) {
			if _, err := require(ctx, auth.PermSystemPower); err != nil {
				return nil, err
			}
			m, err := s.mmtelNode()
			if err != nil {
				return nil, err
			}
			if !in.Body.Confirm {
				return nil, problem(http.StatusUnprocessableEntity, "mmtel.confirm", "set confirm to true to build and install the tag")
			}
			args := mmtelnode.UpgradeArgs{Ref: in.Body.Ref, ExpectedCommit: in.Body.ExpectedCommit}
			if err := args.Validate(); err != nil {
				return nil, problem(http.StatusUnprocessableEntity, "mmtel.invalid", err.Error())
			}
			d := map[string]any{"ref": args.Ref, "expected_commit": args.ExpectedCommit}
			pin := m.Env.Pinned()
			if mmtelnode.TagSchema(args.Ref) != pin.Schema {
				err := problem(http.StatusConflict, mmtelnode.CodeSchema, args.Ref+" reads schema "+strconv.Itoa(mmtelnode.TagSchema(args.Ref))+", this EasyIMS renders schema "+strconv.Itoa(pin.Schema)+": another schema comes with an EasyIMS upgrade")
				s.auditWrite(ctx, audit.Entry{Action: "mmtel.upgrade", TargetType: "mmtel", TargetID: args.Ref, Result: audit.ResultDenied, Error: errText(err), Details: d})
				return nil, err
			}
			if err := s.mmtelBusy(m); err != nil {
				return nil, err
			}
			j, err := m.Submit(ctx, mmtelnode.KindUpgrade, args, releaseActor(ctx), in.IdempotencyKey)
			if j != nil {
				d["job_id"] = j.Request.ID
			}
			s.auditWrite(ctx, audit.Entry{Action: "mmtel.upgrade", TargetType: "mmtel", TargetID: args.Ref, Result: resultOf(err), Error: errText(err), Details: d})
			if err != nil {
				return nil, s.mmtelSubmitErr(err)
			}
			return &struct{ Body MMTelAccepted }{Body: MMTelAccepted{JobID: j.Request.ID}}, nil
		})

	type rollbackIn struct {
		IdempotencyKey string `header:"Idempotency-Key" required:"false" maxLength:"128" doc:"A retried call with the same key returns the first job."`
		Body           MMTelRollbackRequest
	}
	huma.Register(s.api, huma.Operation{OperationID: "rollbackMMTel", Method: http.MethodPost, Path: "/system/mmtel/rollback", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Switch the MMTel server back to the previous build (a job)",
		Description: "Makes the build kept before the current one current again (the two swap, so a second rollback goes forward) and restarts the service once. 409 mmtel.no_previous when there is no previous build, " +
			"409 mmtel.busy while a job runs, 422 when confirm is not true. The next EasyIMS upgrade installs its own pin again. Audited as mmtel.rollback. Needs system.power (admin role only); works on a standby with the owner token."},
		func(ctx context.Context, in *rollbackIn) (*struct{ Body MMTelAccepted }, error) {
			if _, err := require(ctx, auth.PermSystemPower); err != nil {
				return nil, err
			}
			m, err := s.mmtelNode()
			if err != nil {
				return nil, err
			}
			if !in.Body.Confirm {
				return nil, problem(http.StatusUnprocessableEntity, "mmtel.confirm", "set confirm to true to switch back")
			}
			if m.Env.Previous() == nil {
				return nil, problem(http.StatusConflict, mmtelnode.CodeNoPrevious, "there is no previous build to roll back to")
			}
			if err := s.mmtelBusy(m); err != nil {
				return nil, err
			}
			j, err := m.Submit(ctx, mmtelnode.KindRollback, mmtelnode.RollbackArgs{}, releaseActor(ctx), in.IdempotencyKey)
			d := map[string]any{}
			if j != nil {
				d["job_id"] = j.Request.ID
			}
			s.auditWrite(ctx, audit.Entry{Action: "mmtel.rollback", TargetType: "mmtel", Result: resultOf(err), Error: errText(err), Details: d})
			if err != nil {
				return nil, s.mmtelSubmitErr(err)
			}
			return &struct{ Body MMTelAccepted }{Body: MMTelAccepted{JobID: j.Request.ID}}, nil
		})
}

// hostJobView shows a host job in the shape of GET /jobs/{id}.
func hostJobView(j *hostjob.Job) *jobs.Job {
	out := &jobs.Job{Ref: j.Request.ID, Kind: j.Request.Kind, Status: mmtelnode.StateOf(j.State.Status), Error: j.State.Error,
		Progress: j.State.Progress, CreatedAt: j.Request.Created, StartedAt: j.State.Started, FinishedAt: j.State.Finished,
		Trigger: j.Request.Actor.Via, CreatedByName: j.Request.Actor.ID, Steps: []jobs.JobStep{}}
	switch j.Request.Kind {
	case mmtelnode.KindUpgrade:
		out.Title = "Upgrade the MMTel Server"
	case mmtelnode.KindRollback:
		out.Title = "Roll the MMTel Server back"
	default:
		out.Title = j.Request.Kind
	}
	if len(j.Request.Args) > 0 {
		out.Input = j.Request.Args
	}
	if len(j.State.Result) > 0 {
		out.Result = j.State.Result
	}
	if j.State.Step != "" {
		st := jobs.StepRunning
		if j.State.Status.Terminal() {
			st = jobs.StepSucceeded
			if j.State.Status != hostjob.Succeeded {
				st = jobs.StepFailed
			}
		}
		out.Steps = append(out.Steps, jobs.JobStep{Seq: 0, Name: j.State.Step, Status: st, StartedAt: j.State.Started, FinishedAt: j.State.Finished})
	}
	return out
}

// hostJobEvents shows the log tail of a host job as events (the id is the line number).
func hostJobEvents(j *hostjob.Job, after uint64, limit int) *jobs.EventPage {
	page := &jobs.EventPage{Events: []jobs.Event{}, Last: after}
	for i, line := range j.State.LogTail {
		id := uint64(i + 1)
		if id <= after {
			continue
		}
		if len(page.Events) >= limit {
			page.More = true
			break
		}
		lvl := "info"
		if strings.Contains(line, "mmtel: build:") || strings.Contains(line, "did not") || strings.Contains(line, "failed") {
			lvl = "warn"
		}
		page.Events = append(page.Events, jobs.Event{ID: id, Seq: -1, TS: j.State.Updated, Kind: jobs.KindInfo, Level: lvl, Message: line})
		page.Last = id
	}
	return page
}
