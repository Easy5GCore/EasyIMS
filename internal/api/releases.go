package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-HA/release"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/owner"
	"github.com/paulmataruso/easyims/internal/relnode"
	"github.com/paulmataruso/easyims/internal/version"
)

// The release-push upgrade (EasyManager api-coverage-audit 2.2). EasyManager
// pushes a release tarball to this node's API; the node verifies it (sha256,
// ed25519 signature against /etc/easyims/release-keys.d) and the root agent
// unpacks it (job release.stage); a later call installs it (job release.install,
// detached, because it restarts the API) after a safety backup. The state is
// kept in the job files, so GET /system/upgrade answers across the restart, and
// a standby (read-only database) serves all of it to the owner token.

// ReleaseEntry is one release on the node (the manifest is release.Manifest of EasyCore-HA: product,
// version, commit, built_at, files[], min_upgrade_from, schema, standby_compatible, pair_order, requires, offline).
type ReleaseEntry struct {
	Version  string         `json:"version"`
	Status   string         `json:"status" enum:"staged,installed,previous"`
	SHA256   string         `json:"sha256,omitempty" doc:"The tarball's sha256."`
	SignedBy string         `json:"signed_by,omitempty" doc:"The release key that verified it; empty on the sha256-pinned path."`
	Pinned   bool           `json:"pinned,omitempty" doc:"Accepted on its pinned sha256 alone (unsigned; owner token only)."`
	StagedAt time.Time      `json:"staged_at,omitzero"`
	Manifest map[string]any `json:"manifest,omitempty" doc:"release.json."`
}

// ReleaseStaged is the 201 answer of POST /system/releases.
type ReleaseStaged struct {
	Version  string         `json:"version"`
	SHA256   string         `json:"sha256"`
	SignedBy string         `json:"signed_by,omitempty"`
	Pinned   bool           `json:"pinned,omitempty"`
	Manifest map[string]any `json:"manifest" doc:"release.json."`
}

// ReleaseActor says who asked for a job.
type ReleaseActor struct {
	Type string `json:"type" doc:"user, manager or system"`
	ID   string `json:"id"`
	Via  string `json:"via,omitempty"`
}

// ReleaseResult is what an install or rollback did.
type ReleaseResult struct {
	From         string `json:"from,omitempty" doc:"The version before."`
	To           string `json:"to" doc:"The version now."`
	SafetyBackup string `json:"safety_backup,omitempty" doc:"The name of the full backup taken first (its passphrase is root-only, in /var/lib/easyims/release-safety/)."`
	RolledBack   bool   `json:"rolled_back,omitempty"`
}

// ReleaseJob is the install or rollback job.
type ReleaseJob struct {
	JobID    string         `json:"job_id"`
	Kind     string         `json:"kind" enum:"release.install,release.rollback"`
	State    string         `json:"state" enum:"queued,running,succeeded,failed,reverted,canceled"`
	Step     string         `json:"step,omitempty"`
	Progress int            `json:"progress" doc:"0 to 100."`
	LogTail  []string       `json:"log_tail,omitempty"`
	Result   *ReleaseResult `json:"result,omitempty"`
	Error    string         `json:"error,omitempty" doc:"Starts with a stable code (release.health_failed, release.install_failed...), then the text. After an automatic rollback it ends with 'rolled back to <version>'."`
	Started  *time.Time     `json:"started,omitempty"`
	Finished *time.Time     `json:"finished,omitempty"`
	Args     map[string]any `json:"args,omitempty"`
	Actor    ReleaseActor   `json:"actor"`
}

// ReleaseList is GET /system/releases.
type ReleaseList struct {
	Releases []ReleaseEntry `json:"releases" doc:"Staged, installed and previous releases, newest version first."`
	Running  string         `json:"running_version" doc:"The version of the running API."`
	Keys     []string       `json:"trusted_keys" doc:"Names of the release public keys this node trusts (the *.pub files in /etc/easyims/release-keys.d)."`
}

// releaseUpload is POST /system/releases: the body is the tarball, streamed.
type releaseUpload struct {
	SHA256    string `header:"X-Release-SHA256" required:"false" maxLength:"64" doc:"The sha256 (hex) the tarball must have. With no signature this is the whole trust, and only the owner token may rely on it."`
	Signature string `header:"X-Release-Signature" required:"false" maxLength:"512" doc:"A detached ed25519 signature over release.json (base64 or hex), used instead of the release.sig inside the tarball."`
	body      io.Reader
	length    int64
}

func (u *releaseUpload) Resolve(ctx huma.Context) []error {
	u.body = ctx.BodyReader()
	u.length = -1
	if n, err := strconv.ParseInt(ctx.Header("Content-Length"), 10, 64); err == nil {
		u.length = n
	}
	return nil
}

var gzipBody = &huma.RequestBody{Required: true, Description: "The release tarball (make dist)", Content: map[string]*huma.MediaType{
	"application/gzip": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
}}

// UpgradeRequest is POST /system/upgrade.
type UpgradeRequest struct {
	Version        string `json:"version" minLength:"1" maxLength:"64" doc:"A staged release (GET /system/releases)."`
	ExpectCurrent  string `json:"expect_current,omitempty" maxLength:"64" doc:"Refuse unless this is the installed version (EasyManager sends what it saw)."`
	SafetyBackup   *bool  `json:"safety_backup,omitempty" doc:"Make a local full backup first (default true). Its name is in the result; its passphrase is in /var/lib/easyims/release-safety/ (root only)."`
	AllowDowngrade bool   `json:"allow_downgrade,omitempty" doc:"Allow a version older than the installed one."`
	Force          bool   `json:"force,omitempty" doc:"Upgrade the ACTIVE node of a pair. Without it that is refused (409 upgrade.active_node): upgrade the standby, make it active, then upgrade the other one."`
}

// RollbackRequest is POST /system/upgrade/rollback.
type RollbackRequest struct {
	ToVersion     string `json:"to_version,omitempty" maxLength:"64" doc:"Must be the previous release, if given."`
	RestoreBackup bool   `json:"restore_backup,omitempty" doc:"Not done by this call: a database restore is its own operation. true is refused (422); restore the safety backup named in the upgrade result with POST /backups/full/restore."`
	Force         bool   `json:"force,omitempty" doc:"Roll back the ACTIVE node of a pair."`
}

// UpgradeAccepted is the 202 answer.
type UpgradeAccepted struct {
	JobID  string `json:"job_id" doc:"Follow it on GET /system/upgrade."`
	Kind   string `json:"kind" doc:"release.install or release.rollback."`
	Status string `json:"status" doc:"queued."`
}

// UpgradeStatus is GET /system/upgrade.
type UpgradeStatus struct {
	Running string      `json:"running_version" doc:"The version of the running API (after the install it is the new one)."`
	Last    *ReleaseJob `json:"last,omitempty" doc:"The newest install or rollback job; absent when there has been none."`
}

func toMap(v any) map[string]any {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func releaseJobOf(u *relnode.Upgrade) *ReleaseJob {
	if u == nil {
		return nil
	}
	j := &ReleaseJob{JobID: u.JobID, Kind: u.Kind, State: u.State, Step: u.Step, Progress: u.Progress, LogTail: u.Log, Error: u.Error,
		Started: u.Started, Finished: u.Finished, Args: toMap(u.Args), Actor: ReleaseActor{Type: u.Actor.Type, ID: u.Actor.ID, Via: u.Actor.Via}}
	if u.Result != nil {
		j.Result = &ReleaseResult{From: u.Result.From, To: u.Result.To, SafetyBackup: u.Result.SafetyBackup, RolledBack: u.Result.RolledBack}
	}
	return j
}

func (s *Server) releases() (*relnode.Manager, error) {
	if s.d.Releases == nil {
		return nil, problem(http.StatusServiceUnavailable, "release.unavailable", "release upgrades are not configured on this node")
	}
	return s.d.Releases, nil
}

// releaseActor is the hostjob actor for the caller.
func releaseActor(ctx context.Context) hostjob.Actor {
	a := actorOf(ctx)
	t := "user"
	if a.Type == "token" {
		t = "manager"
	}
	return hostjob.Actor{Type: t, ID: a.Name, Via: "api"}
}

// callerIsOwner: the owner's token, or any caller of the standby scope (its
// gate lets only the owner token in).
func (s *Server) callerIsOwner(ctx context.Context) bool {
	if s.standby {
		return true
	}
	if s.d.Owner == nil {
		return false
	}
	rec, err := s.d.Owner.Current(ctx)
	if err != nil || rec == nil {
		return false
	}
	return owner.IsOwner(rec, principalFrom(ctx))
}

// refuseActive is the 409 for the active node of a pair, unless force.
func (s *Server) refuseActive(force bool) error {
	if force || s.standby {
		return nil
	}
	r := s.d.HA.Role()
	if !r.Paired || r.Role == "standby" {
		return nil
	}
	return problem(http.StatusConflict, "upgrade.active_node",
		"this node is the "+r.Role+" node of a high-availability pair: upgrade the standby first (EasyManager does), make it active, then upgrade this one; or pass force:true to upgrade this node anyway")
}

// releaseErr maps a relnode error to a problem.
func (s *Server) releaseErr(err error) error {
	var ce *relnode.CodedError
	if errors.As(err, &ce) {
		st := http.StatusUnprocessableEntity
		switch ce.Code {
		case relnode.CodeTooLarge:
			st = http.StatusRequestEntityTooLarge
		case relnode.CodeExists, relnode.CodeInUse:
			st = http.StatusConflict
		case relnode.CodeNotFound, relnode.CodeNoPrevious:
			st = http.StatusNotFound
		case relnode.CodeBackup, relnode.CodeInstall, relnode.CodeHealth:
			st = http.StatusInternalServerError
		}
		return problem(st, ce.Code, ce.Err.Error())
	}
	switch {
	case errors.Is(err, hostjob.ErrConflict), errors.Is(err, hostjob.ErrBusy):
		return problem(http.StatusConflict, "release.busy", "another release job is running on this node: wait for it (GET /system/upgrade)")
	case errors.Is(err, hostjob.ErrInvalid), errors.Is(err, hostjob.ErrUnknownKind):
		return problem(http.StatusUnprocessableEntity, "release.invalid", err.Error())
	case errors.Is(err, fs.ErrPermission):
		// An older release job left state.json root-only (0600); the installer heals it.
		s.d.Log.Error("release state unreadable", "err", err)
		return problem(http.StatusInternalServerError, "release.state_unreadable", "release state unreadable: run the installer once")
	}
	return s.internal(err)
}

func (s *Server) registerReleases() {
	tags := []string{"system"}

	huma.Register(s.api, huma.Operation{OperationID: "listReleases", Method: http.MethodGet, Path: "/system/releases", Tags: tags,
		Summary: "List the staged, installed and previous releases",
		Description: "The releases on this node (release-push upgrade): each with its sha256, who signed it (or pinned), when it was staged and its manifest " +
			"(version, schema range, pair order, what it requires). Works on a standby with the owner token. Needs system.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body ReleaseList }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			m, err := s.releases()
			if err != nil {
				return nil, err
			}
			es, err := m.List()
			if err != nil {
				return nil, s.releaseErr(err)
			}
			keys := []string{}
			if k, err := release.LoadDir(m.Env.KeysDir); err == nil {
				keys = k.Names()
			}
			out := make([]ReleaseEntry, 0, len(es))
			for _, e := range es {
				out = append(out, ReleaseEntry{Version: e.Version, Status: e.Status, SHA256: e.SHA256, SignedBy: e.SignedBy, Pinned: e.Pinned, StagedAt: e.StagedAt, Manifest: toMap(e.Manifest)})
			}
			return &struct{ Body ReleaseList }{Body: ReleaseList{Releases: out, Running: version.Version, Keys: keys}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "uploadRelease", Method: http.MethodPost, Path: "/system/releases", Tags: tags,
		Summary: "Upload a release tarball: verify it and stage it", RequestBody: gzipBody, DefaultStatus: http.StatusCreated,
		Description: "The body is the product's `make dist` tarball (application/gzip), streamed to disk under a size cap (2 GiB; 413 beyond it). " +
			"Trust: the signature (release.sig in the tarball, or X-Release-Signature) must verify against a key in /etc/easyims/release-keys.d; " +
			"or, for an unsigned build, the owner token (EasyManager) pins its sha256 in X-Release-SHA256. X-Release-SHA256 is also checked when given with a signature. " +
			"The root agent then unpacks it into /var/lib/easyims/releases/<version>/ only after every path and every file's sha256 matched the manifest. " +
			"Nothing is installed. Answers 201 with the version, sha256, signer and manifest. Errors: release.sha256_mismatch, release.bad_signature, release.unsigned, release.bad_archive (422), " +
			"release.too_large (413), release.exists (409). Audited as release.upload. Needs system.power (admin role only); works on a standby with the owner token."},
		func(ctx context.Context, in *releaseUpload) (*struct{ Body ReleaseStaged }, error) {
			if _, err := require(ctx, auth.PermSystemPower); err != nil {
				return nil, err
			}
			m, err := s.releases()
			if err != nil {
				return nil, err
			}
			res, err := m.Upload(ctx, in.body, in.length, strings.ToLower(in.SHA256), in.Signature, s.callerIsOwner(ctx), releaseActor(ctx))
			d := map[string]any{"sha256_pinned": in.SHA256 != ""}
			if res != nil {
				d["version"], d["sha256"], d["signed_by"], d["pinned"] = res.Version, res.SHA256, res.SignedBy, res.Pinned
			}
			s.auditWrite(ctx, audit.Entry{Action: "release.upload", TargetType: "release", Result: resultOf(err), Error: errText(err), Details: d})
			if err != nil {
				return nil, s.releaseErr(err)
			}
			return &struct{ Body ReleaseStaged }{Body: ReleaseStaged{Version: res.Version, SHA256: res.SHA256, SignedBy: res.SignedBy, Pinned: res.Pinned, Manifest: toMap(res.Manifest)}}, nil
		})

	type versionPath struct {
		Version string `path:"version" maxLength:"64" doc:"A staged version"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "deleteRelease", Method: http.MethodDelete, Path: "/system/releases/{version}", Tags: tags, DefaultStatus: http.StatusNoContent,
		Summary: "Delete a staged release",
		Description: "Removes a staged release from disk. The installed release and the previous one (the rollback target) are refused: 409 release.in_use. " +
			"Audited as release.delete. Needs system.power (admin role only); works on a standby with the owner token."},
		func(ctx context.Context, in *versionPath) (*struct{}, error) {
			if _, err := require(ctx, auth.PermSystemPower); err != nil {
				return nil, err
			}
			m, err := s.releases()
			if err != nil {
				return nil, err
			}
			err = m.Delete(ctx, in.Version, releaseActor(ctx))
			s.auditWrite(ctx, audit.Entry{Action: "release.delete", TargetType: "release", TargetID: in.Version, Result: resultOf(err), Error: errText(err)})
			if err != nil {
				return nil, s.releaseErr(err)
			}
			return nil, nil
		})

	type upgradeIn struct {
		IdempotencyKey string `header:"Idempotency-Key" required:"false" maxLength:"128" doc:"A retried call with the same key returns the first job."`
		Body           UpgradeRequest
	}
	huma.Register(s.api, huma.Operation{OperationID: "startUpgrade", Method: http.MethodPost, Path: "/system/upgrade", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Install a staged release (a detached job)",
		Description: "Checks the release against this node (product, min_upgrade_from, not older unless allow_downgrade, expect_current), takes a local safety backup, then runs the staged release's " +
			"`install.sh --yes --upgrade --offline --job ID` as the detached root job release.install. The API and agent restart during it; the job continues in its own unit and GET /system/upgrade " +
			"keeps answering (from the job file). If the install fails or the node does not come back healthy, the previous release is installed again and the job ends failed. " +
			"Refused with 409 upgrade.active_node on the ACTIVE node of a pair unless force is true (a single node and a standby need none). 409 release.busy while another release job runs. " +
			"Audited as upgrade.start. Needs system.power (admin role only); works on a standby with the owner token."},
		func(ctx context.Context, in *upgradeIn) (*struct{ Body UpgradeAccepted }, error) {
			if _, err := require(ctx, auth.PermSystemPower); err != nil {
				return nil, err
			}
			m, err := s.releases()
			if err != nil {
				return nil, err
			}
			safety := in.Body.SafetyBackup == nil || *in.Body.SafetyBackup
			d := map[string]any{"version": in.Body.Version, "safety_backup": safety, "force": in.Body.Force, "allow_downgrade": in.Body.AllowDowngrade}
			if err := s.refuseActive(in.Body.Force); err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "upgrade.start", TargetType: "release", TargetID: in.Body.Version, Result: audit.ResultDenied, Error: errText(err), Details: d})
				return nil, err
			}
			j, err := m.StartInstall(ctx, relnode.InstallArgs{Version: in.Body.Version, ExpectCurrent: in.Body.ExpectCurrent, SafetyBackup: safety, AllowDowngrade: in.Body.AllowDowngrade},
				releaseActor(ctx), in.IdempotencyKey)
			if j != nil {
				d["job_id"] = j.Request.ID
			}
			s.auditWrite(ctx, audit.Entry{Action: "upgrade.start", TargetType: "release", TargetID: in.Body.Version, Result: resultOf(err), Error: errText(err), Details: d})
			if err != nil {
				return nil, s.releaseErr(err)
			}
			return &struct{ Body UpgradeAccepted }{Body: UpgradeAccepted{JobID: j.Request.ID, Kind: relnode.KindInstall, Status: string(hostjob.Queued)}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getUpgrade", Method: http.MethodGet, Path: "/system/upgrade", Tags: tags,
		Summary: "Status of the current or last upgrade",
		Description: "The newest release.install or release.rollback job: state (queued, running, succeeded, failed, reverted), step, progress 0 to 100, the log tail, the result " +
			"(from, to, safety_backup name) or the error (it starts with a code such as release.health_failed). It is read from the job file, so it is the same before, during and after the restart of the API. " +
			"Needs system.read; works on a standby with the owner token."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body UpgradeStatus }, error) {
			if _, err := require(ctx, auth.PermSystemRead); err != nil {
				return nil, err
			}
			m, err := s.releases()
			if err != nil {
				return nil, err
			}
			last, err := m.Last()
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body UpgradeStatus }{Body: UpgradeStatus{Running: version.Version, Last: releaseJobOf(last)}}, nil
		})

	type rollbackIn struct {
		IdempotencyKey string `header:"Idempotency-Key" required:"false" maxLength:"128" doc:"A retried call with the same key returns the first job."`
		Body           RollbackRequest
	}
	huma.Register(s.api, huma.Operation{OperationID: "rollbackUpgrade", Method: http.MethodPost, Path: "/system/upgrade/rollback", Tags: tags, DefaultStatus: http.StatusAccepted,
		Summary: "Reinstall the previous release (a detached job)",
		Description: "Reinstalls the release that was installed before the current one (404 release.no_previous when there is none: the first push has nothing to go back to; the safety backup is the way back then). " +
			"Runs release.rollback, detached like an install. It does not restore a database: restore_backup:true is refused; restore the safety backup with POST /backups/full/restore when the release ran migrations. " +
			"The same role rule as POST /system/upgrade applies (force for the active node). Audited as upgrade.rollback. Needs system.power (admin role only); works on a standby with the owner token."},
		func(ctx context.Context, in *rollbackIn) (*struct{ Body UpgradeAccepted }, error) {
			if _, err := require(ctx, auth.PermSystemPower); err != nil {
				return nil, err
			}
			m, err := s.releases()
			if err != nil {
				return nil, err
			}
			if in.Body.RestoreBackup {
				return nil, problem(http.StatusUnprocessableEntity, "release.restore_separate",
					"a rollback reinstalls the previous release only; restore the safety backup yourself (POST /backups/full/restore) if the release ran database migrations")
			}
			if err := s.refuseActive(in.Body.Force); err != nil {
				return nil, err
			}
			j, err := m.StartRollback(ctx, relnode.RollbackArgs{ToVersion: in.Body.ToVersion}, releaseActor(ctx), in.IdempotencyKey)
			d := map[string]any{"to_version": in.Body.ToVersion, "force": in.Body.Force}
			if j != nil {
				d["job_id"] = j.Request.ID
			}
			s.auditWrite(ctx, audit.Entry{Action: "upgrade.rollback", TargetType: "release", Result: resultOf(err), Error: errText(err), Details: d})
			if err != nil {
				return nil, s.releaseErr(err)
			}
			return &struct{ Body UpgradeAccepted }{Body: UpgradeAccepted{JobID: j.Request.ID, Kind: relnode.KindRollback, Status: string(hostjob.Queued)}}, nil
		})
}
