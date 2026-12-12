package ims

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/jobs"
)

const addressTxSetting = "ims.address_tx"

// addrBackend is the real addressBackend: deployments, versions and jobs.
type addrBackend struct {
	p *Provisioner
	// mu guards release, the configuration-engine reservation the change
	// holds from apply until it is kept or rolled back, so nothing else
	// rewrites the files a rollback restores.
	mu      sync.Mutex
	release func()
}

func (p *Provisioner) loadAddressTx(ctx context.Context) (*AddressTx, error) {
	var raw string
	err := p.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, addressTxSetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	tx := &AddressTx{}
	if err := json.Unmarshal([]byte(raw), tx); err != nil {
		return nil, err
	}
	return tx, nil
}

func (b *addrBackend) load(ctx context.Context) (*AddressTx, error) { return b.p.loadAddressTx(ctx) }

func (b *addrBackend) store(ctx context.Context, tx *AddressTx) error {
	raw, err := json.Marshal(tx)
	if err != nil {
		return err
	}
	_, err = b.p.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, addressTxSetting, string(raw))
	return err
}

func (b *addrBackend) networkPending(ctx context.Context) (string, error) {
	if b.p.net == nil {
		return "", nil
	}
	return b.p.net.PendingChange(ctx)
}

func (b *addrBackend) reserve() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.release != nil {
		return nil
	}
	r, err := b.p.engine.Reserve(Components...)
	if err != nil {
		return err
	}
	b.release = r
	return nil
}

func (b *addrBackend) finish(context.Context, *AddressTx) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.release != nil {
		b.release()
		b.release = nil
	}
}

func (b *addrBackend) resume(_ context.Context, tx *AddressTx) {
	if err := b.reserve(); err != nil {
		b.p.log.Warn("service-address change: could not reserve the IMS components", "tx", tx.ID, "err", err)
	}
}

func (b *addrBackend) audit(ctx context.Context, actor audit.Actor, action string, tx *AddressTx, err error) {
	e := audit.Entry{Actor: actor, Action: "ims.addresses." + action, TargetType: "ims", TargetID: tx.ID, Result: audit.ResultSuccess,
		Details: map[string]any{"summary": tx.Summary, "reason": tx.Reason, "rollback_to": tx.RollbackTo, "apply_job": tx.ApplyJob, "rollback_job": tx.RollbackJob}}
	if err != nil {
		e.Result, e.Error = audit.ResultFailure, err.Error()
	}
	_ = b.p.audit.Write(context.WithoutCancel(ctx), e)
}

// watch calls done when the job ends.
func (b *addrBackend) watch(id uint64, done func(ok bool, reason string)) {
	go func() {
		ctx := context.Background()
		for {
			time.Sleep(time.Second)
			j, err := b.p.jobs.Get(ctx, id)
			if err != nil {
				done(false, err.Error())
				return
			}
			if j.FinishedAt != nil {
				done(j.Status == jobs.StatusSucceeded, j.Error)
				return
			}
		}
	}()
}

func (b *addrBackend) startApply(ctx context.Context, tx *AddressTx, req AddressApplyRequest, recorded func(uint64), done func(bool, string)) (uint64, error) {
	if req.Restore != nil {
		return b.startRestore(ctx, req, recorded, done)
	}
	p := b.p
	if err := b.reserve(); err != nil {
		return 0, err
	}
	st, err := p.Load(ctx)
	if err != nil {
		return 0, err
	}
	actor := req.Actor
	record := jobs.Step{Name: "Record the configuration in force", Do: func(sc *jobs.StepContext) error {
		v, err := p.snapshotVersion(sc, st, st.Site, VersionSnapshot, actor, sc.JobID)
		if err != nil {
			return fmt.Errorf("could not record the configuration in force, so nothing was changed: %w", err)
		}
		recorded(v)
		sc.Detail(fmt.Sprintf("version %d: a rollback restores it", v))
		return nil
	}}
	id, err := p.Deploy(ctx, DeployRequest{Site: st.Site, Overwrite: req.Overwrite, ActorID: actor.ID, ActorName: actor.Name, ActorIP: actor.IP,
		Source: VersionAddresses, Title: "Apply service addresses", Trigger: "Service addresses on the Network page",
		Before: []jobs.Step{record}, reserved: true, inTx: true, strictFirewall: true})
	if err != nil {
		return 0, err
	}
	b.watch(id, done)
	return id, nil
}

// startRestore rolls back to a recorded version: it records the
// configuration in force (what a revert puts back), then restores the
// version like a rollback does.
func (b *addrBackend) startRestore(ctx context.Context, req AddressApplyRequest, recorded func(uint64), done func(bool, string)) (uint64, error) {
	p := b.p
	v, err := p.Version(ctx, req.Restore.Version)
	if err != nil {
		return 0, err
	}
	if err := b.reserve(); err != nil {
		return 0, err
	}
	st, err := p.Load(ctx)
	if err != nil {
		return 0, err
	}
	actor := req.Actor
	record := jobs.Step{Name: "Record the configuration in force", Do: func(sc *jobs.StepContext) error {
		id, err := p.snapshotVersion(sc, st, v.Site, VersionSnapshot, actor, sc.JobID, v.Files...)
		if err != nil {
			return fmt.Errorf("could not record the configuration in force, so nothing was changed: %w", err)
		}
		recorded(id)
		sc.Detail(fmt.Sprintf("version %d: reverting the rollback restores it", id))
		return nil
	}}
	spec := p.restoreSpec(v, VersionRollback, actor, fmt.Sprintf("Roll back the IMS configuration to version %d", v.ID))
	steps := []jobs.Step{record}
	for _, s := range spec.Steps {
		steps = append(steps, s)
		if s.Name == restoreSiteStep && req.Restore.ReplaceDraft {
			steps = append(steps, jobs.Step{Name: "Put the version's settings in the IMS setup draft", Do: func(sc *jobs.StepContext) error {
				cur, err := p.Load(sc)
				if err != nil {
					return err
				}
				cur.Site = v.Site
				if err := p.save(sc, cur); err != nil {
					return err
				}
				sc.Detail("the draft now holds the restored settings")
				return nil
			}})
		}
	}
	spec.Steps = steps
	spec.Trigger = "History: roll back the IMS configuration"
	spec.Input = map[string]any{"version": v.ID, "source": VersionRollback, "draft": map[bool]string{true: "replace", false: "keep"}[req.Restore.ReplaceDraft]}
	id, err := p.jobs.Start(ctx, spec)
	if err != nil {
		return 0, err
	}
	b.watch(id, done)
	return id, nil
}

func (b *addrBackend) startRollback(ctx context.Context, tx *AddressTx, done func(bool, string)) (uint64, error) {
	p := b.p
	if tx.RollbackTo == 0 {
		return 0, errors.New("no configuration version was recorded before the change")
	}
	if err := b.reserve(); err != nil {
		return 0, err
	}
	v, err := p.Version(ctx, tx.RollbackTo)
	if err != nil {
		return 0, err
	}
	source := VersionRollback
	if tx.AutoReverted {
		source = VersionAutoRollback
	}
	actor := systemActor
	if !tx.AutoReverted {
		actor = audit.Actor{Type: "user", ID: tx.ActorID, Name: tx.ActorName}
	}
	id, err := p.jobs.Start(ctx, p.restoreSpec(v, source, actor, "Roll back service-address change "+tx.ID+": "+tx.Reason))
	if err != nil {
		return 0, err
	}
	b.watch(id, done)
	return id, nil
}

// snapshotVersion records the configuration in force (the files the
// current and the next site render, as they are on disk; the services'
// state; the firewall) as a version, and returns its ID.
func (p *Provisioner) snapshotVersion(ctx context.Context, st State, next Site, source string, actor audit.Actor, jobID uint64, also ...VersionFile) (uint64, error) {
	live := st.Live()
	live.Normalize()
	next.Normalize()
	a, err := p.renderAll(ctx, next)
	if err != nil {
		return 0, err
	}
	b, err := p.renderAll(ctx, live)
	if err != nil {
		return 0, err
	}
	// also: the files a restored version holds that neither site renders.
	all := append(a, b...)
	for _, f := range also {
		all = append(all, File{Path: f.Path, Component: f.Component, Mode: f.Mode, Owner: f.Owner, Group: f.Group})
	}
	files, found, err := p.captureFiles(ctx, all)
	if err != nil {
		return 0, err
	}
	extras, err := p.missingSecrets(ctx, found)
	if err != nil {
		return 0, err
	}
	units := managedUnits(live)
	for _, u := range managedUnits(next) {
		if !slices.Contains(units, u) {
			units = append(units, u)
		}
	}
	us, err := p.captureUnits(ctx, units)
	if err != nil {
		return 0, err
	}
	fw, err := p.captureFirewall(ctx)
	if err != nil {
		return 0, err
	}
	v := &SiteVersion{SiteVersionMeta: SiteVersionMeta{Source: source, JobID: jobID, ActorID: actor.ID, ActorName: actor.Name,
		Summary: versionSummary(source, live)}, Site: live, Files: files, Units: us, Firewall: fw}
	return p.recordVersion(ctx, v, extras)
}

// restoreSiteStep is the restore job's step that puts the version's site
// back in force.
const restoreSiteStep = "Put the previous site settings back in force"

// restoreSpec is a job that puts a version back exactly: its files (with
// the configuration engine's base revisions), the site in force, the
// firewall ruleset and the services' state. The draft keeps what it holds
// (for a rolled-back change, the rejected settings, to fix and retry).
func (p *Provisioner) restoreSpec(v *SiteVersion, source string, actor audit.Actor, title string) jobs.Spec {
	changed := map[string]bool{}
	var used map[string]string
	// fwErr is reported at the end: the services are restarted with the
	// restored files even when the firewall couldn't be put back.
	var fwErr error
	steps := []jobs.Step{
		{Name: "Restore the configuration files", Do: func(sc *jobs.StepContext) error {
			secrets, err := p.versionSecrets(sc, v)
			if err != nil {
				return err
			}
			used = secrets
			paths := make([]string, len(v.Files))
			for i, f := range v.Files {
				paths[i] = f.Path
			}
			st, err := p.agent.StatFiles(sc, paths)
			if err != nil {
				return err
			}
			cur := map[string]agentapi.FileInfo{}
			for _, x := range st {
				cur[x.Path] = x
			}
			var items []agentapi.FileWrite
			var restored []VersionFile
			before := map[string]string{}
			for _, f := range v.Files {
				x := cur[f.Path]
				if !f.Exists {
					if x.Exists {
						items = append(items, agentapi.FileWrite{Path: f.Path, Delete: true, ExpectSHA256: x.SHA256})
						restored = append(restored, f)
					}
					continue
				}
				if x.Exists && f.SHA256 != "" && x.SHA256 == f.SHA256 {
					continue // already as in the version
				}
				if x.Exists {
					live, err := p.agent.ReadFile(sc, f.Path)
					if err != nil {
						return err
					}
					before[f.Path], _ = configengine.Mask(f.Component, f.Path, live.Content)
				}
				it := agentapi.FileWrite{Path: f.Path, Content: f.Content, Mode: f.Mode, Owner: f.Owner, Group: f.Group}
				if x.Exists {
					it.ExpectSHA256 = x.SHA256
				} else {
					it.ExpectAbsent = true
				}
				items = append(items, it)
				restored = append(restored, f)
			}
			if len(items) == 0 {
				sc.Detail(fmt.Sprintf("every file is already as in version %d", v.ID))
				return nil
			}
			written, err := p.agent.WriteFiles(sc, agentapi.FileWriteBatchRequest{Files: items, Secrets: secrets})
			if err != nil {
				return err
			}
			sha := map[string]string{}
			for _, w := range written {
				sha[w.Path] = w.SHA256
			}
			for _, f := range restored {
				changed[f.Path] = true
				_, existed := before[f.Path]
				sc.Log.File(jobs.FileDiff{Component: f.Component, Path: f.Path, Language: languageOf(f.Path), Before: before[f.Path], After: f.Content,
					Existed: existed, Removed: !f.Exists})
				reason := fmt.Sprintf("restored version %d", v.ID)
				if !f.Exists {
					if err := p.engine.RecordDelete(sc, f.Component, f.Path, configengine.SourceEasyIMS, actor.Name, actor.ID, reason+" (removed)"); err != nil {
						return err
					}
					continue
				}
				base := f.Content
				if f.HasBase {
					base = f.Base
				}
				if base != f.Content {
					if err := p.engine.RecordWrite(sc, f.Component, f.Path, base, "", configengine.SourceBase, actor.Name, actor.ID, reason+" (rendered)"); err != nil {
						return err
					}
					if err := p.engine.RecordWrite(sc, f.Component, f.Path, f.Content, sha[f.Path], configengine.SourceEasyIMS, actor.Name, actor.ID, reason); err != nil {
						return err
					}
					continue
				}
				if err := p.engine.RecordWrite(sc, f.Component, f.Path, f.Content, sha[f.Path], configengine.SourceBase, actor.Name, actor.ID, reason); err != nil {
					return err
				}
			}
			sc.Detail(fmt.Sprintf("%d files restored", len(items)))
			return nil
		}},
		{Name: "Reload systemd unit definitions", Do: func(sc *jobs.StepContext) error {
			_, err := p.agent.UnitAction(sc, StartOrder[0], "daemon-reload")
			return err
		}},
		{Name: restoreSiteStep, Do: func(sc *jobs.StepContext) error {
			st, err := p.Load(sc)
			if err != nil {
				return err
			}
			applied := v.Site
			created := v.Created.UTC()
			st.Applied, st.Deployed, st.DeployedAt = &applied, true, &created
			if err := p.save(sc, st); err != nil {
				return err
			}
			sc.Detail("the IMS setup draft keeps what it holds")
			return nil
		}},
		{Name: "Restore the firewall", Do: func(sc *jobs.StepContext) error {
			if v.Firewall == nil || !v.Firewall.Managed || p.net == nil {
				sc.Detail("the firewall isn't managed here")
				return nil
			}
			if err := p.net.RestoreFirewall(sc, *v.Firewall, actor); err != nil {
				fwErr = err
				sc.Log.Error("The previous firewall rules could not be put back (the services are restored anyway): " + err.Error())
				return nil
			}
			sc.Detail("the previous ruleset is in force")
			return nil
		}},
		{Name: "Restart the services with the restored configuration", Do: func(sc *jobs.StepContext) error {
			return p.restoreUnits(sc, v, changed)
		}},
		{Name: "Verify the services stay up", Do: func(sc *jobs.StepContext) error {
			var up []string
			for _, u := range v.Units {
				if u.Active {
					up = append(up, u.Name)
				}
			}
			return p.verify(sc, up, 15*time.Second)
		}},
		{Name: "Check the firewall was restored", Do: func(sc *jobs.StepContext) error {
			if fwErr != nil {
				return fmt.Errorf("the previous firewall rules are not in force (restore them from Network → Firewall): %w", fwErr)
			}
			return nil
		}},
		{Name: "Record the restored version", Do: func(sc *jobs.StepContext) error {
			nv := &SiteVersion{SiteVersionMeta: SiteVersionMeta{Source: source, JobID: sc.JobID, ActorID: actor.ID, ActorName: actor.Name,
				Summary: fmt.Sprintf("%s to version %d", versionSummary(source, v.Site), v.ID)}, Site: v.Site, Files: v.Files, Units: v.Units, Firewall: v.Firewall}
			extras := map[string]string{}
			if v.secretRef != "" && used != nil {
				var err error
				if extras, err = p.missingSecrets(sc, used); err != nil {
					extras = map[string]string{}
				}
			}
			id, err := p.recordVersion(sc, nv, extras)
			if err != nil {
				sc.Log.Warn("Not recorded in the deployment history: " + err.Error())
				return nil
			}
			sc.Detail(fmt.Sprintf("version %d", id))
			return nil
		}},
	}
	return jobs.Spec{Kind: "ims.rollback", Title: title, CreatedBy: actor.ID, Trigger: "Service addresses: " + strings.ReplaceAll(source, "_", " "),
		Input: map[string]any{"version": v.ID, "source": source}, Steps: steps}
}

// restoreUnits brings the services to the version's state: those that ran
// are restarted or reloaded when files they read were restored (the plan a
// deployment of those files would make) and otherwise started (a no-op
// when they run), the others stopped, and enablement put back. Failures
// are collected so every unit is tried.
func (p *Provisioner) restoreUnits(sc *jobs.StepContext, v *SiteVersion, changed map[string]bool) error {
	tc := jobs.Tolerant(sc)
	var failed []string
	in := planInput{Site: v.Site, Changed: changed}
	for _, f := range v.Files {
		in.Files = append(in.Files, planFile{Path: f.Path, Component: f.Component, Delete: !f.Exists})
	}
	planned := map[string]ServiceAction{}
	for _, a := range planServices(in) {
		planned[a.Unit] = a
	}
	if a, ok := planned[resolvedUnit]; ok {
		sc.Detail("restart " + resolvedUnit + " (" + a.Reason + ")")
		if _, err := p.agent.UnitAction(tc, resolvedUnit, "restart"); err != nil {
			failed = append(failed, resolvedUnit+": "+err.Error())
		}
	}
	names := make([]string, len(v.Units))
	want := map[string]VersionUnit{}
	for i, u := range v.Units {
		names[i] = u.Name
		want[u.Name] = u
	}
	now := map[string]agentapi.UnitStatus{}
	if st, err := p.agent.Units(sc, names); err == nil {
		for _, u := range st {
			now[u.Name] = u
		}
	}
	// Start order: the version's site first, then the rest as recorded.
	order := []string{}
	for _, u := range startOrder(v.Site) {
		if _, ok := want[u]; ok {
			order = append(order, u)
		}
	}
	for _, u := range names {
		if !slices.Contains(order, u) {
			order = append(order, u)
		}
	}
	act := func(u, action string) {
		res, err := p.agent.UnitAction(tc, u, action)
		switch {
		case err != nil:
			failed = append(failed, u+" "+action+": "+err.Error())
		case res != nil && res.Result != "" && res.Result != "done":
			failed = append(failed, u+" "+action+": "+res.Result)
		}
	}
	// Stop what didn't run, in reverse order.
	for i := len(order) - 1; i >= 0; i-- {
		u := order[i]
		w, cur := want[u], now[u]
		if !w.Active && (cur.ActiveState == "active" || cur.ActiveState == "activating" || cur.ActiveState == "reloading") {
			sc.Detail("stop " + u)
			p.settleKamailio(tc, u)
			act(u, "stop")
		}
		if w.FileState == "disabled" && cur.UnitFileState == "enabled" {
			act(u, "disable")
		}
	}
	for _, u := range order {
		w, cur := want[u], now[u]
		if w.FileState == "enabled" && cur.UnitFileState != "" && cur.UnitFileState != "enabled" {
			act(u, "enable")
		}
		if !w.Active {
			continue
		}
		action, why := actStart, ""
		if a, ok := planned[u]; ok && (a.Action == actRestart || a.Action == actReload) {
			action, why = a.Action, " ("+a.Reason+")"
		}
		if action == actReload && (cur.ActiveState != "active" || !cur.CanReload) {
			action = actRestart
		}
		sc.Detail(action + " " + u + why)
		if action == actRestart {
			p.settleKamailio(tc, u)
		}
		act(u, action)
	}
	if len(failed) > 0 {
		sort.Strings(failed)
		return fmt.Errorf("%s", strings.Join(failed, "; "))
	}
	return nil
}
