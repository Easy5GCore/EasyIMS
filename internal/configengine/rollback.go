package configengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/cfgformat"
	"github.com/paulmataruso/easyims/internal/jobs"
)

// Rollback errors.
var (
	ErrBadTarget       = errors.New("unknown rollback target")
	ErrStalePreview    = errors.New("a live file changed since the rollback was previewed; review it again")
	ErrExternalChanges = errors.New("a live file holds changes made outside EasyIMS; confirm that the rollback overwrites them (they are kept in the history)")
	ErrDraftChoice     = errors.New("the draft has unapplied edits to files this rollback changes; choose to keep or discard them")
	ErrMissingSecrets  = errors.New("the version references secrets that are no longer stored")
	ErrBusy            = errors.New("a configuration change is already running for this component")
	ErrNotRestorable   = errors.New("this revision is an IMS-setup rendering that was merged with your edits and never live on its own; roll back to the revision written with it")
	ErrTargetRequired  = errors.New("give either a revision (one file) or a version (the whole component)")
)

// Draft choices for a rollback that changes files the draft also edits.
const (
	DraftKeep    = "keep"
	DraftDiscard = "discard"
)

// What made a component version.
const (
	VersionGUI            = "gui"             // a reviewed draft applied from the GUI
	VersionIMSDeploy      = "ims_deploy"      // an IMS-setup deployment
	VersionPSTNDeploy     = "pstn_deploy"     // a deployment of the PSTN gateway (Asterisk)
	VersionSMSDeploy      = "sms_deploy"      // a deployment from the SMS page (the SMSC)
	VersionMMTelDeploy    = "mmtel_deploy"    // a deployment of the MMTel services (TAS, Ut)
	VersionWiFiDeploy     = "wifi_deploy"     // a deployment from the Wi-Fi Calling page (the P-CSCF)
	VersionChargingDeploy = "charging_deploy" // a deployment from the Charging page
	VersionMMSDeploy      = "mms_deploy"      // a deployment from the MMS page (the MMSC, easyims-mm1)
	VersionAddresses      = "addresses"       // a service-address change (Network page)
	VersionRollback       = "rollback"        // a rollback to an earlier version
	VersionExternal       = "external"        // changed outside EasyIMS
	VersionInitial        = "initial"         // first seen by EasyIMS
	VersionUpgrade        = "upgrade"         // a package upgrade
)

// versionGap groups revisions recorded without a change set (older
// deployments, the first scan, external edits) when they follow each other
// this closely.
const versionGap = 30 * time.Second

// versionScan bounds how many revisions the version list reads.
const versionScan = 5000

// VersionFile is a file a version changed.
type VersionFile struct {
	Path       string `json:"path"`
	Rel        string `json:"rel"`
	Language   string `json:"language"`
	RevisionID uint64 `json:"revision_id"`
	// PrevRevisionID is the file's state before the version (0: the version
	// is the first record of the file).
	PrevRevisionID uint64 `json:"prev_revision_id,omitempty"`
	Source         string `json:"source"`
	// Deleted: the version removed the file.
	Deleted bool `json:"deleted,omitempty"`
}

// ComponentVersion is a component's configuration after one change: an
// apply, a deployment, a rollback or an edit made outside EasyIMS. Its files
// are the ones the change wrote; every other file stays as it was.
type ComponentVersion struct {
	// ID is the newest revision of the version: the component as of that
	// revision is the version.
	ID       uint64  `json:"id"`
	ChangeID *uint64 `json:"change_id,omitempty"`
	JobID    *uint64 `json:"job_id,omitempty"`
	// JobStatus is the status of the job that wrote the version, when one
	// did (a failed deployment restores the previous files).
	JobStatus  string        `json:"job_status,omitempty"`
	Source     string        `json:"source" enum:"gui,ims_deploy,pstn_deploy,sms_deploy,mmtel_deploy,wifi_deploy,charging_deploy,mms_deploy,addresses,rollback,external,initial,upgrade"`
	AuthorName string        `json:"author_name"`
	Reason     string        `json:"reason"`
	CreatedAt  time.Time     `json:"created_at"`
	Files      []VersionFile `json:"files"`
	// Current marks the newest version.
	Current bool `json:"current"`
}

type changeInfo struct {
	status, author, reason string
	jobID                  *uint64
	jobStatus              string
	jobKind                string // e.g. ims.deploy, ims.rollback
	jobSource              string // the job input's "source" (ims_deploy, pstn_deploy, addresses_apply, ...)
}

// versionSource maps a revision (and its change set) to what made it.
func versionSource(component string, r RevisionMeta, ch *changeInfo) string {
	deploy := VersionIMSDeploy
	switch {
	case ch != nil && ch.jobKind == "ims.rollback":
		deploy = VersionRollback // the IMS site rolled back to an earlier deployment
	case ch != nil && ch.jobSource == "pstn_deploy", ch == nil && component == "asterisk":
		deploy = VersionPSTNDeploy
	case ch != nil && ch.jobSource == "sms_deploy", ch == nil && component == "smsc":
		deploy = VersionSMSDeploy
	case ch != nil && ch.jobSource == "mmtel_deploy", ch == nil && (component == "tas" || component == "mmtel" || component == "conference"):
		deploy = VersionMMTelDeploy
	case ch != nil && ch.jobSource == "wifi_deploy":
		deploy = VersionWiFiDeploy
	case ch != nil && ch.jobSource == "charging_deploy", ch == nil && component == "chfgw":
		deploy = VersionChargingDeploy
	case ch != nil && ch.jobSource == "mms_deploy", ch == nil && (component == "mms" || component == "mm1"):
		deploy = VersionMMSDeploy
	case ch != nil && ch.jobSource == "addresses_apply":
		deploy = VersionAddresses
	}
	switch r.Source {
	case SourceRestore:
		return VersionRollback
	case SourceExternal:
		return VersionExternal
	case SourceInitial:
		return VersionInitial
	case SourceUpgrade:
		return VersionUpgrade
	case SourceBase:
		return deploy
	}
	// easyims: a GUI apply records it under an applied change set; an IMS
	// deployment that kept the admin's edits records it under its job's.
	if ch != nil && ch.status == "applied" {
		return VersionGUI
	}
	return deploy
}

// groupVersions groups a component's revisions (oldest first) into versions,
// newest first. Revisions of one change set form one version; revisions
// recorded without one are grouped while they share what made them and
// their author and follow each other within versionGap. Renderings that were
// never live on their own, and records of an unchanged file (an IMS
// deployment saves what it replaces), are left out.
func groupVersions(component string, revs []RevisionMeta, changes map[uint64]*changeInfo, rel func(string) string) []ComponentVersion {
	var out []*ComponentVersion
	byChange := map[uint64]*ComponentVersion{}
	prevLive := map[string]uint64{}
	prevSHA := map[string]string{}
	var cur *ComponentVersion // the open group of revisions without a change set
	var curKey string
	var curLast time.Time
	for _, r := range revs {
		if !r.Restorable {
			continue
		}
		if (r.Source == SourceExternal || r.Source == SourceInitial) && prevSHA[r.Path] == r.RawSHA {
			continue // a record of what was already recorded, not a change
		}
		var ch *changeInfo
		if r.ChangeID != nil {
			ch = changes[*r.ChangeID]
		}
		src := versionSource(component, r, ch)
		var v *ComponentVersion
		if r.ChangeID != nil {
			cur = nil
			v = byChange[*r.ChangeID]
			if v == nil {
				v = &ComponentVersion{ChangeID: r.ChangeID, Source: src, AuthorName: r.AuthorName, Reason: r.Reason}
				if ch != nil {
					v.AuthorName, v.Reason, v.JobID, v.JobStatus = ch.author, ch.reason, ch.jobID, ch.jobStatus
				}
				byChange[*r.ChangeID] = v
				out = append(out, v)
			} else if src == VersionRollback {
				v.Source = src
			}
		} else {
			key := src + "\x00" + r.AuthorName
			if cur == nil || key != curKey || r.CreatedAt.Sub(curLast) > versionGap || out[len(out)-1] != cur {
				cur = &ComponentVersion{Source: src, AuthorName: r.AuthorName, Reason: r.Reason}
				curKey = key
				out = append(out, cur)
			}
			curLast = r.CreatedAt
			v = cur
		}
		i := slices.IndexFunc(v.Files, func(f VersionFile) bool { return f.Path == r.Path })
		if i < 0 {
			v.Files = append(v.Files, VersionFile{Path: r.Path, Rel: rel(r.Path), Language: cfgformat.LanguageFor(r.Path), RevisionID: r.ID,
				PrevRevisionID: prevLive[r.Path], Source: r.Source, Deleted: r.Deleted})
		} else {
			v.Files[i].RevisionID, v.Files[i].Source, v.Files[i].Deleted = r.ID, r.Source, r.Deleted
		}
		if r.ID > v.ID {
			v.ID = r.ID
			v.CreatedAt = r.CreatedAt
		}
		prevLive[r.Path] = r.ID
		prevSHA[r.Path] = r.RawSHA
	}
	res := make([]ComponentVersion, len(out))
	for i, v := range out {
		sort.Slice(v.Files, func(a, b int) bool { return v.Files[a].Path < v.Files[b].Path })
		res[i] = *v
	}
	sort.Slice(res, func(a, b int) bool { return res[a].ID > res[b].ID })
	if len(res) > 0 {
		res[0].Current = true
	}
	return res
}

// Versions lists a component's versions, newest first.
func (e *Engine) Versions(ctx context.Context, name string, limit int) ([]ComponentVersion, error) {
	c, err := e.Component(name)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := e.db.QueryContext(ctx, `SELECT `+revCols+` FROM config_revisions WHERE component = ? ORDER BY id DESC LIMIT ?`, name, versionScan)
	if err != nil {
		return nil, err
	}
	var revs []RevisionMeta
	minChange := uint64(0)
	for rows.Next() {
		m, err := scanMeta(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		if m.ChangeID != nil && (minChange == 0 || *m.ChangeID < minChange) {
			minChange = *m.ChangeID
		}
		revs = append(revs, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.Reverse(revs)
	changes, err := e.changeInfos(ctx, name, minChange)
	if err != nil {
		return nil, err
	}
	vs := groupVersions(name, revs, changes, func(p string) string { return e.rel(c, p) })
	if len(vs) > limit {
		vs = vs[:limit]
	}
	return vs, nil
}

// changeInfos loads a component's change sets from minID on, with the
// status of the job that wrote each.
func (e *Engine) changeInfos(ctx context.Context, component string, minID uint64) (map[uint64]*changeInfo, error) {
	out := map[uint64]*changeInfo{}
	if minID == 0 {
		return out, nil
	}
	rows, err := e.db.QueryContext(ctx, `SELECT c.id, c.status, c.author_name, c.reason, c.job_id, COALESCE(j.status, ''), COALESCE(j.kind, ''),
		COALESCE(JSON_UNQUOTE(JSON_EXTRACT(j.input, '$.source')), '')
		FROM config_changes c LEFT JOIN jobs j ON j.id = c.job_id WHERE c.component = ? AND c.id >= ?`, component, minID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uint64
		var ci changeInfo
		var job sql.NullInt64
		if err := rows.Scan(&id, &ci.status, &ci.author, &ci.reason, &job, &ci.jobStatus, &ci.jobKind, &ci.jobSource); err != nil {
			return nil, err
		}
		if job.Valid {
			v := uint64(job.Int64)
			ci.jobID = &v
		}
		out[id] = &ci
	}
	return out, rows.Err()
}

// RollbackTarget names what to roll back to: one file's revision, or a whole
// component version.
type RollbackTarget struct {
	Revision uint64 `json:"revision,omitempty" doc:"Roll one file back to this revision"`
	Version  uint64 `json:"version,omitempty" doc:"Roll the whole component back to this version (its id)"`
}

// RollbackFile is a file a rollback changes.
type RollbackFile struct {
	FileChange
	// LiveSHA is the sha256 of the live file the preview read ("" if it
	// doesn't exist). The rollback request sends it back, so a file that
	// changes in between is never overwritten unseen.
	LiveSHA    string `json:"live_sha"`
	RevisionID uint64 `json:"revision_id"`
	// External: the live file holds changes made outside EasyIMS; rolling
	// back overwrites them (after they are saved in the history).
	External bool `json:"external,omitempty"`
	// Unrecorded: those changes aren't in the history yet.
	Unrecorded bool `json:"unrecorded,omitempty"`
	// InDraft: the draft has unapplied edits to the file.
	InDraft bool `json:"in_draft,omitempty"`
}

// RollbackPreview is what an admin sees before a rollback: the diff from the
// live files to the target, the native validation of the target, what is
// restarted, and what needs an explicit choice.
type RollbackPreview struct {
	Component string         `json:"component"`
	Target    RollbackTarget `json:"target"`
	// TargetAt is when the target revision or version was recorded.
	TargetAt time.Time `json:"target_at"`
	// Files differ from the target and are rewritten.
	Files []RollbackFile `json:"files"`
	// Unchanged files already match the target.
	Unchanged []string `json:"unchanged"`
	// Untracked live files have no record at the target version; they are
	// left as they are.
	Untracked  []string                   `json:"untracked,omitempty"`
	Units      []string                   `json:"units"`
	Action     string                     `json:"action"`
	Disruptive string                     `json:"disruptive,omitempty"`
	Validation *agentapi.ValidateResponse `json:"validation,omitempty"`
	// External: some file holds changes made outside EasyIMS; the rollback
	// needs overwrite_external.
	External bool `json:"external"`
	// DraftFiles have unapplied draft edits; the rollback needs a draft
	// choice (keep or discard).
	DraftFiles []string `json:"draft_files,omitempty"`
	// OtherDraftFiles have draft edits the rollback doesn't touch.
	OtherDraftFiles []string `json:"other_draft_files,omitempty"`
	// Secrets are the secret placeholders the target uses: they are written
	// with the values stored now (secret values aren't versioned).
	Secrets        []string `json:"secrets,omitempty"`
	MissingSecrets []string `json:"missing_secrets,omitempty"`
	// Blockers say why the rollback can't run (empty: it can).
	Blockers []string `json:"blockers,omitempty"`
}

type rollbackState struct {
	preview *RollbackPreview
	review  *Review
	content map[string]DraftFile
	targets map[string]*Revision
	label   string
}

// targetRevisions resolves a rollback target to the revision each file
// returns to.
func (e *Engine) targetRevisions(ctx context.Context, c Component, t RollbackTarget) (map[string]*Revision, time.Time, string, error) {
	if (t.Revision == 0) == (t.Version == 0) {
		return nil, time.Time{}, "", ErrTargetRequired
	}
	id := t.Revision + t.Version
	r, err := e.GetRevision(ctx, id)
	if err != nil || r.Component != c.Name {
		return nil, time.Time{}, "", ErrBadTarget
	}
	if !r.Restorable {
		return nil, time.Time{}, "", ErrNotRestorable
	}
	if t.Revision != 0 {
		if ok, _ := e.managed(ctx, c, r.Path); !ok {
			return nil, time.Time{}, "", ErrUnknownFile
		}
		return map[string]*Revision{r.Path: r}, r.CreatedAt, fmt.Sprintf("revision #%d of %s", r.ID, e.rel(c, r.Path)), nil
	}
	rows, err := e.db.QueryContext(ctx, `SELECT MAX(id) FROM config_revisions WHERE component = ? AND id <= ? AND `+liveState+` GROUP BY path`, c.Name, id)
	if err != nil {
		return nil, time.Time{}, "", err
	}
	var ids []uint64
	for rows.Next() {
		var x uint64
		if err := rows.Scan(&x); err != nil {
			rows.Close()
			return nil, time.Time{}, "", err
		}
		ids = append(ids, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, "", err
	}
	out := map[string]*Revision{}
	for _, x := range ids {
		rv, err := e.GetRevision(ctx, x)
		if err != nil {
			return nil, time.Time{}, "", err
		}
		if ok, _ := e.managed(ctx, c, rv.Path); ok {
			out[rv.Path] = rv
		}
	}
	return out, r.CreatedAt, fmt.Sprintf("version #%d", id), nil
}

// rollbackPlan reads the live files, diffs them against the target and
// validates the target with the component's native validator. With expect
// (the live sha256s a preview showed), each file is checked against what the
// admin saw instead of what is live now.
func (e *Engine) rollbackPlan(ctx context.Context, c Component, t RollbackTarget, expect map[string]string) (*rollbackState, error) {
	targets, at, label, err := e.targetRevisions(ctx, c, t)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(targets))
	for p := range targets {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	pv := &RollbackPreview{Component: c.Name, Target: t, TargetAt: at, Files: []RollbackFile{}, Unchanged: []string{},
		Units: c.Units, Action: c.Apply, Disruptive: c.Disruptive}
	st := &rollbackState{preview: pv, targets: targets, label: label, content: map[string]DraftFile{}}
	if len(paths) == 0 {
		return st, nil
	}
	live, err := e.agent.StatFiles(ctx, paths)
	if err != nil {
		return nil, err
	}
	liveSHA := map[string]string{}
	for _, f := range live {
		if f.Exists {
			liveSHA[f.Path] = f.SHA256
		}
	}
	for _, p := range paths {
		base := liveSHA[p]
		if x, ok := expect[p]; ok {
			base = x
		}
		st.content[p] = DraftFile{Content: targets[p].Content, BaseRawSHA: base, Delete: targets[p].Deleted}
	}
	rev, err := e.diffFiles(ctx, c, st.content)
	if errors.Is(err, ErrNoChanges) {
		pv.Unchanged = e.relAll(c, paths)
		pv.Blockers = append(pv.Blockers, "Nothing to roll back: the live files already match "+label+".")
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	st.review = rev
	pv.Units, pv.Action, pv.Disruptive = rev.Units, rev.Action, rev.Disruptive
	draft, err := e.loadDraft(ctx, c.Name)
	if err != nil {
		return nil, err
	}
	changed := map[string]bool{}
	var names []string
	for _, f := range rev.Files {
		changed[f.Path] = true
		rf := RollbackFile{FileChange: f, LiveSHA: f.liveSHA, RevisionID: targets[f.Path].ID}
		last, err := e.latestRevision(ctx, c.Name, f.Path)
		if err != nil {
			return nil, err
		}
		if last != nil {
			rf.Unrecorded = last.RawSHA != f.liveSHA
		} else {
			rf.Unrecorded = f.liveSHA != ""
		}
		rf.External = rf.Unrecorded || (last != nil && last.Source == SourceExternal)
		if draft != nil {
			_, rf.InDraft = draft.Files[f.Path]
		}
		if rf.External {
			pv.External = true
		}
		if rf.InDraft {
			pv.DraftFiles = append(pv.DraftFiles, f.Rel)
		}
		if f.Conflict {
			pv.Blockers = append(pv.Blockers, f.Rel+" changed since the rollback was previewed; review it again.")
		} else if _, ok := expect[f.Path]; expect != nil && !ok {
			pv.Blockers = append(pv.Blockers, f.Rel+" now differs from the target but didn't when the rollback was previewed; review it again.")
		}
		names = append(names, Placeholders(f.Modified)...)
		pv.Files = append(pv.Files, rf)
	}
	for _, p := range paths {
		if !changed[p] {
			pv.Unchanged = append(pv.Unchanged, e.rel(c, p))
		}
	}
	if draft != nil {
		for p := range draft.Files {
			if !changed[p] {
				pv.OtherDraftFiles = append(pv.OtherDraftFiles, e.rel(c, p))
			}
		}
		sort.Strings(pv.OtherDraftFiles)
	}
	if t.Version != 0 {
		if files, err := e.listPaths(ctx, c); err == nil {
			for _, f := range files {
				if _, ok := targets[f.Path]; !ok {
					pv.Untracked = append(pv.Untracked, e.rel(c, f.Path))
				}
			}
		}
	}
	slices.Sort(names)
	pv.Secrets = slices.Compact(names)
	if len(pv.Secrets) > 0 {
		found, err := e.secrets.GetMany(ctx, pv.Secrets)
		if err != nil {
			return nil, err
		}
		for _, n := range pv.Secrets {
			if _, ok := found[n]; !ok {
				pv.MissingSecrets = append(pv.MissingSecrets, n)
			}
		}
	}
	if len(pv.MissingSecrets) > 0 {
		// The validator can't stage the files without them.
		pv.Blockers = append(pv.Blockers, fmt.Sprintf("%s: %s.", ErrMissingSecrets.Error(), strings.Join(pv.MissingSecrets, ", ")))
		return st, nil
	}
	if err := e.validateReview(ctx, c, rev, st.content); err != nil {
		return nil, err
	}
	pv.Validation = rev.Validation
	if v := rev.Validation; v != nil && !v.OK {
		pv.Blockers = append(pv.Blockers, "Validation failed: "+firstLine(v.Output))
	}
	return st, nil
}

func (e *Engine) relAll(c Component, paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = e.rel(c, p)
	}
	return out
}

// PreviewRollback shows what rolling a file or the whole component back to
// a target would change, with the native validation of the result. It
// changes nothing.
func (e *Engine) PreviewRollback(ctx context.Context, name string, t RollbackTarget) (*RollbackPreview, error) {
	c, err := e.Component(name)
	if err != nil {
		return nil, err
	}
	st, err := e.rollbackPlan(ctx, c, t, nil)
	if err != nil {
		return nil, err
	}
	if e.IsBusy(name) {
		st.preview.Blockers = append(st.preview.Blockers, ErrBusy.Error()+"; try again when it has finished.")
	}
	return st.preview, nil
}

// RollbackRequest starts a rollback.
type RollbackRequest struct {
	Component string
	Target    RollbackTarget
	Reason    string
	ActorID   uint64
	ActorName string
	ActorIP   string
	// Expect maps each file the preview showed to the live sha256 it read.
	Expect map[string]string
	// OverwriteExternal confirms overwriting changes made outside EasyIMS.
	OverwriteExternal bool
	// Draft is DraftKeep or DraftDiscard: what happens to unapplied draft
	// edits of the files the rollback changes.
	Draft string
}

// Rollback makes a file revision or a component version live again through
// the same pipeline as an apply: native validation first (nothing is written
// if it fails), snapshot, write, restart or reload, verify, automatic restore
// on failure. Secret placeholders are filled from the secret store as on
// any apply. The rollback is recorded as a new version; history is never
// rewritten.
func (e *Engine) Rollback(ctx context.Context, req RollbackRequest) (uint64, error) {
	c, err := e.Component(req.Component)
	if err != nil {
		return 0, err
	}
	if req.Draft != "" && req.Draft != DraftKeep && req.Draft != DraftDiscard {
		return 0, fmt.Errorf("%w: draft must be %q or %q", ErrDraftChoice, DraftKeep, DraftDiscard)
	}
	release, err := e.lock(c.Name)
	if err != nil {
		return 0, ErrBusy
	}
	fail := func(err error) (uint64, error) {
		release()
		return 0, err
	}
	pre := jobs.NewPrelude()
	expect := req.Expect
	if expect == nil {
		expect = map[string]string{}
	}
	st, err := e.rollbackPlan(jobs.WithLog(ctx, pre), c, req.Target, expect)
	if err != nil {
		return fail(err)
	}
	pv := st.preview
	if st.review == nil {
		return fail(ErrNoChanges)
	}
	for _, f := range pv.Files {
		if _, ok := expect[f.Path]; f.Conflict || !ok {
			return fail(ErrStalePreview)
		}
	}
	if len(pv.MissingSecrets) > 0 {
		return fail(fmt.Errorf("%w: %s", ErrMissingSecrets, strings.Join(pv.MissingSecrets, ", ")))
	}
	if v := pv.Validation; v != nil && !v.OK {
		return fail(fmt.Errorf("%w: %s", ErrValidation, firstLine(v.Output)))
	}
	if pv.External && !req.OverwriteExternal {
		return fail(ErrExternalChanges)
	}
	if len(pv.DraftFiles) > 0 && req.Draft == "" {
		return fail(ErrDraftChoice)
	}

	reason := "Rolled back to " + st.label
	if r := strings.TrimSpace(req.Reason); r != "" {
		reason += ": " + r
	}
	if len(reason) > 512 {
		reason = reason[:509] + "..."
	}

	var list strings.Builder
	var external, drafted []string
	for _, f := range pv.Files {
		fmt.Fprintf(&list, "%s (+%d -%d) → revision #%d\n", f.Path, f.Added, f.Removed, f.RevisionID)
		if f.External {
			external = append(external, f.Path)
		}
		if f.InDraft {
			drafted = append(drafted, f.Path)
		}
	}
	pre.Record(jobs.Event{Kind: jobs.KindInfo, Level: jobs.LevelInfo, Output: list.String(),
		Message: fmt.Sprintf("Rolling %s back to %s: %d files differ from the live configuration", c.Title, st.label, len(pv.Files))})
	if len(external) > 0 {
		pre.Warn("Overwriting changes made outside EasyIMS (confirmed): " + strings.Join(external, ", ") + "; they stay in the history")
	}
	if len(drafted) > 0 {
		pre.Info(fmt.Sprintf("Unapplied draft edits of %s: %s (confirmed)", strings.Join(drafted, ", "), map[string]string{DraftKeep: "kept in the draft", DraftDiscard: "discarded"}[req.Draft]))
	}
	if c.Validator == "" {
		pre.Info("This component has no native validator; the files are written as recorded")
	}
	if len(pv.Secrets) > 0 {
		pre.Info(fmt.Sprintf("%d secret placeholders are filled with the values stored now", len(pv.Secrets)))
	}

	extra, err := e.rollbackBases(ctx, c, st, req)
	if err != nil {
		return fail(err)
	}
	target := map[string]any{}
	if req.Target.Revision != 0 {
		target["revision"] = req.Target.Revision
	} else {
		target["version"] = req.Target.Version
	}
	title := "Roll back " + c.Title + " configuration"
	if req.Target.Revision != 0 && len(pv.Files) == 1 {
		title = "Roll back " + pv.Files[0].Rel
	}
	recorded := ""
	if req.Draft == DraftDiscard && len(drafted) > 0 {
		recorded = "and discarded the draft edits of the rolled-back files"
	}
	return e.runPlan(ctx, &applyPlan{
		c: c, files: st.review.Files, content: st.content,
		since: "the rollback was previewed", basis: "the rollback was previewed against",
		source: SourceRestore, reason: reason,
		actorID: req.ActorID, actorName: req.ActorName, actorIP: req.ActorIP,
		kind: "config.rollback", title: title, trigger: "Rollback from the " + c.Title + " history to " + st.label,
		input:       map[string]any{"target": target, "reason": req.Reason},
		auditAction: "config.rollback",
		auditDetails: map[string]any{"target": target, "reason": req.Reason, "overwrite_external": req.OverwriteExternal,
			"external_files": external, "draft_files": drafted, "draft": req.Draft},
		recorded: recorded,
		extra:    extra,
		afterRecord: func(sc *jobs.StepContext, tx *sql.Tx, _ uint64) error {
			if req.Draft != DraftDiscard || len(drafted) == 0 {
				return nil
			}
			return discardDraftPaths(sc, tx, c.Name, drafted)
		},
	}, pre, release)
}

// rollbackBases keeps the IMS-setup base of each rolled-back file in step
// with it: the base the target was written against, or the target itself
// when it predates IMS setup. Otherwise the next deployment would take the
// restored content for the admin's own edits and merge it into the new
// rendering (the IMS-setup rollback does the same).
func (e *Engine) rollbackBases(ctx context.Context, c Component, st *rollbackState, req RollbackRequest) ([]revisionInsert, error) {
	var out []revisionInsert
	for _, f := range st.review.Files {
		if f.Delete {
			continue
		}
		cur, ok, err := e.LastBase(ctx, c.Name, f.Path)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue // never written by IMS setup
		}
		t := st.targets[f.Path]
		want := t.Content
		var id uint64
		err = e.db.QueryRowContext(ctx, `SELECT id FROM config_revisions WHERE component = ? AND path = ? AND source = ? AND id <= ? ORDER BY id DESC LIMIT 1`,
			c.Name, f.Path, SourceBase, t.ID).Scan(&id)
		switch {
		case err == nil:
			b, err := e.GetRevision(ctx, id)
			if err != nil {
				return nil, err
			}
			want = b.Content
		case !errors.Is(err, sql.ErrNoRows):
			return nil, err
		}
		if want == cur {
			continue
		}
		out = append(out, revisionInsert{component: c.Name, path: f.Path, content: want, source: SourceBase,
			author: req.ActorName, authorID: req.ActorID, reason: "IMS-setup base after rolling back to revision #" + fmt.Sprint(t.ID)})
	}
	return out, nil
}

// discardDraftPaths drops some files from a component's draft.
func discardDraftPaths(ctx context.Context, tx *sql.Tx, component string, paths []string) error {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT files FROM config_drafts WHERE component = ? FOR UPDATE`, component).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	files := map[string]DraftFile{}
	if err := json.Unmarshal([]byte(raw), &files); err != nil {
		return err
	}
	for _, p := range paths {
		delete(files, p)
	}
	if len(files) == 0 {
		_, err = tx.ExecContext(ctx, `DELETE FROM config_drafts WHERE component = ?`, component)
		return err
	}
	b, err := json.Marshal(files)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE config_drafts SET files = ? WHERE component = ?`, string(b), component)
	return err
}
