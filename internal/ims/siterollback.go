package ims

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

// Rolling the deployed IMS configuration back to a version of its history
// (site_versions). The rollback is a service-address transaction: the
// configuration in force is recorded first, the version is restored, and
// it is reverted unless confirmed before the deadline.

// SiteRollbackFile is a file a rollback changes.
type SiteRollbackFile struct {
	Path      string `json:"path"`
	Component string `json:"component"`
	Status    string `json:"status" enum:"changed,added,removed"`
	// External: the live file was changed outside EasyIMS since the history
	// last recorded it (it is recorded before the rollback replaces it).
	External bool `json:"external"`
	// Before and After are the live and the restored content, secrets
	// masked.
	Before string `json:"before"`
	After  string `json:"after"`
}

// SiteCheck is a component's native configuration check of the restored
// files.
type SiteCheck struct {
	Component string `json:"component"`
	Title     string `json:"title"`
	OK        bool   `json:"ok"`
	Command   string `json:"command"`
	Output    string `json:"output,omitempty"`
}

// SiteRollbackPreview is what rolling back to a version would do.
type SiteRollbackPreview struct {
	Version SiteVersionMeta `json:"version"`
	// Current is the site in force; Target the version's.
	Current Site `json:"-"`
	Target  Site `json:"-"`
	// Changes are the service addresses that change.
	Changes []BindingDiff      `json:"changes"`
	Files   []SiteRollbackFile `json:"files"`
	Checks  []SiteCheck        `json:"checks"`
	// Units: what happens to the services.
	Units []string `json:"units"`
	// Firewall: the version's firewall ruleset is put back.
	Firewall bool `json:"firewall"`
	// DraftDiffers: the IMS setup draft holds settings that aren't
	// deployed, so the rollback must be told to keep or replace them.
	DraftDiffers bool `json:"draft_differs"`
	// Secrets are the secret names the files use; MissingSecrets those with
	// no value (neither stored nor saved with the version).
	Secrets        []string `json:"secrets"`
	MissingSecrets []string `json:"missing_secrets"`
	Blockers       []string `json:"blockers"`
	Unchanged      bool     `json:"unchanged"`
	// Expect identifies the state previewed; a rollback with another is
	// refused (something changed since).
	Expect string `json:"expect"`
}

// ErrSiteChanged means the configuration in force changed since the preview.
var ErrSiteChanged = errors.New("the configuration in force changed since the preview; review the rollback again")

// siteKey is a site as compared and shown: normalized, without the write-only
// carrier passwords.
func siteKey(s Site) Site {
	s.Normalize()
	s.PSTN.Carriers = append([]Carrier(nil), s.PSTN.Carriers...)
	for i := range s.PSTN.Carriers {
		s.PSTN.Carriers[i].Password = ""
	}
	return s
}

func sameSite(a, b Site) bool {
	x, _ := json.Marshal(siteKey(a))
	y, _ := json.Marshal(siteKey(b))
	return string(x) == string(y)
}

// versionSecretState resolves the secrets a version's files use: their
// values (stored now, else saved with the version) and the names with none.
func (p *Provisioner) versionSecretState(ctx context.Context, v *SiteVersion) (names []string, vals map[string]string, missing []string, err error) {
	seen := map[string]bool{}
	for _, f := range v.Files {
		for _, n := range configengine.Placeholders(f.Content) {
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	sort.Strings(names)
	vals, err = p.secrets.GetMany(ctx, names)
	if err != nil {
		return nil, nil, nil, err
	}
	if vals == nil {
		vals = map[string]string{}
	}
	if v.secretRef != "" {
		raw, err := p.secrets.Get(ctx, v.secretRef)
		if err != nil && !errors.Is(err, secretstore.ErrNotFound) {
			return nil, nil, nil, err
		}
		extras := map[string]string{}
		if raw != "" {
			_ = json.Unmarshal([]byte(raw), &extras)
		}
		for n, x := range extras {
			if _, ok := vals[n]; !ok && seen[n] {
				vals[n] = x
			}
		}
	}
	for _, n := range names {
		if _, ok := vals[n]; !ok {
			missing = append(missing, n)
		}
	}
	return names, vals, missing, nil
}

// PreviewSiteRollback shows what rolling back to version id would do, with
// the restored files checked by each component's validator.
func (p *Provisioner) PreviewSiteRollback(ctx context.Context, id uint64) (*SiteRollbackPreview, error) {
	v, err := p.Version(ctx, id)
	if err != nil {
		return nil, err
	}
	st, err := p.Load(ctx)
	if err != nil {
		return nil, err
	}
	cur := st.Live()
	out := &SiteRollbackPreview{Version: v.SiteVersionMeta, Current: siteKey(cur), Target: siteKey(v.Site),
		Changes: DiffBindings(cur, v.Site), Files: []SiteRollbackFile{}, Checks: []SiteCheck{}, Units: []string{},
		Secrets: []string{}, MissingSecrets: []string{}, Blockers: []string{}}
	if out.Changes == nil {
		out.Changes = []BindingDiff{}
	}
	out.DraftDiffers = st.Applied != nil && !sameSite(st.Site, *st.Applied)

	// Files.
	paths := make([]string, len(v.Files))
	for i, f := range v.Files {
		paths[i] = f.Path
	}
	live := map[string]agentapi.FileInfo{}
	if len(paths) > 0 {
		stat, err := p.agent.StatFiles(ctx, paths)
		if err != nil {
			return nil, err
		}
		for _, x := range stat {
			live[x.Path] = x
		}
	}
	h := sha256.New()
	fmt.Fprintf(h, "v%d\n", v.ID)
	byComp := map[string]map[string]configengine.DraftFile{}
	for _, f := range v.Files {
		x := live[f.Path]
		fmt.Fprintf(h, "%s %t %s\n", f.Path, x.Exists, x.SHA256)
		var status string
		switch {
		case !f.Exists && x.Exists:
			status = "removed"
		case f.Exists && !x.Exists:
			status = "added"
		case f.Exists && (f.SHA256 == "" || f.SHA256 != x.SHA256):
			status = "changed"
		}
		if status == "" {
			continue
		}
		rf := SiteRollbackFile{Path: f.Path, Component: f.Component, Status: status, After: f.Content}
		if x.Exists {
			lf, err := p.agent.ReadFile(ctx, f.Path)
			if err != nil {
				return nil, err
			}
			rf.Before, _ = configengine.Mask(f.Component, f.Path, lf.Content)
			if status == "changed" && rf.Before == f.Content && f.SHA256 == "" {
				continue // same content (a version recorded without hashes)
			}
		}
		liveSHA := ""
		if x.Exists {
			liveSHA = x.SHA256
		}
		if ok, err := p.engine.LiveRecorded(ctx, f.Component, f.Path, liveSHA); err == nil {
			rf.External = !ok
		}
		out.Files = append(out.Files, rf)
		if byComp[f.Component] == nil {
			byComp[f.Component] = map[string]configengine.DraftFile{}
		}
		byComp[f.Component][f.Path] = configengine.DraftFile{Content: f.Content, Delete: !f.Exists}
	}

	// Secrets.
	names, vals, missing, err := p.versionSecretState(ctx, v)
	if err != nil {
		return nil, err
	}
	if names != nil {
		out.Secrets = names
	}
	if len(missing) > 0 {
		out.MissingSecrets = missing
		out.Blockers = append(out.Blockers, "The version's files use secrets that no longer exist and weren't saved with it: "+
			strings.Join(missing, ", ")+". Set them again in IMS setup, or choose another version.")
	}

	// Native checks of the restored files, per component.
	if len(missing) == 0 {
		comps := make([]string, 0, len(byComp))
		for c := range byComp {
			comps = append(comps, c)
		}
		sort.Strings(comps)
		for _, name := range comps {
			c, err := p.engine.Component(name)
			if err != nil {
				continue
			}
			vr, err := p.engine.ValidateFiles(ctx, name, byComp[name], vals)
			if err != nil {
				out.Checks = append(out.Checks, SiteCheck{Component: name, Title: c.Title, Output: err.Error()})
				out.Blockers = append(out.Blockers, fmt.Sprintf("%s: the restored configuration could not be checked: %v", c.Title, err))
				continue
			}
			if vr == nil {
				continue
			}
			out.Checks = append(out.Checks, SiteCheck{Component: name, Title: c.Title, OK: vr.OK, Command: vr.Command, Output: strings.TrimSpace(vr.Output)})
			if !vr.OK {
				out.Blockers = append(out.Blockers, fmt.Sprintf("%s: the restored configuration doesn't pass %s; nothing would be changed.", c.Title, vr.Command))
			}
		}
	}

	// Services.
	names2 := make([]string, len(v.Units))
	for i, u := range v.Units {
		names2[i] = u.Name
	}
	now := map[string]agentapi.UnitStatus{}
	if len(names2) > 0 {
		if us, err := p.agent.Units(ctx, names2); err == nil {
			for _, u := range us {
				now[u.Name] = u
			}
		}
	}
	var restart, start, stop []string
	for _, u := range v.Units {
		running := now[u.Name].ActiveState == "active" || now[u.Name].ActiveState == "activating" || now[u.Name].ActiveState == "reloading"
		fmt.Fprintf(h, "%s %t\n", u.Name, running)
		switch {
		case u.Active && len(out.Files) > 0:
			restart = append(restart, u.Name)
		case u.Active && !running:
			start = append(start, u.Name)
		case !u.Active && running:
			stop = append(stop, u.Name)
		}
	}
	if len(restart) > 0 {
		out.Units = append(out.Units, "restart "+strings.Join(restart, ", "))
	}
	if len(start) > 0 {
		out.Units = append(out.Units, "start "+strings.Join(start, ", "))
	}
	if len(stop) > 0 {
		out.Units = append(out.Units, "stop "+strings.Join(stop, ", "))
	}

	// Firewall.
	if v.Firewall != nil && v.Firewall.Managed && p.net != nil {
		if fw, err := p.captureFirewall(ctx); err == nil && fw != nil {
			out.Firewall = fw.Ruleset != v.Firewall.Ruleset || fw.Active != v.Firewall.Active
			fmt.Fprintf(h, "fw %x\n", sha256.Sum256([]byte(fw.Ruleset)))
		}
	}

	// Another change in progress.
	if err := p.addr.Busy(ctx); err != nil {
		out.Blockers = append(out.Blockers, err.Error())
	}
	if p.net != nil {
		if pid, err := p.net.PendingChange(ctx); err == nil && pid != "" {
			out.Blockers = append(out.Blockers, fmt.Sprintf("Network change %s is waiting for confirmation; confirm or revert it first.", pid))
		}
	}
	for _, c := range Components {
		if p.engine.IsBusy(c) {
			out.Blockers = append(out.Blockers, "A configuration change of "+c+" is running; wait for it to finish.")
			break
		}
	}

	cj, _ := json.Marshal(out.Current)
	h.Write(cj)
	out.Unchanged = len(out.Files) == 0 && len(out.Units) == 0 && !out.Firewall && sameSite(cur, v.Site)
	out.Expect = hex.EncodeToString(h.Sum(nil))[:32]
	return out, nil
}

// SiteRollbackRequest starts a rollback.
type SiteRollbackRequest struct {
	Version uint64
	// Expect is the preview's Expect.
	Expect string
	// Draft: "keep" or "replace" (required when the draft differs).
	Draft      string
	TimeoutSec int
	Actor      audit.Actor
	Reason     string
	// Acknowledge: files changed outside EasyIMS may be replaced (they are
	// recorded first).
	Acknowledge bool
}

// ErrSiteExternal means files changed outside EasyIMS would be replaced and
// the rollback wasn't told that is acceptable.
var ErrSiteExternal = errors.New("files were changed outside EasyIMS since the history recorded them: acknowledge that the rollback replaces them (they are recorded first)")

// ErrDraftChoice means the IMS setup draft holds undeployed settings and
// the rollback wasn't told whether to keep them.
var ErrDraftChoice = errors.New("the IMS setup draft holds settings that aren't deployed: choose whether to keep them or replace them with the version's")

// RollbackSite rolls back to a version as a service-address transaction,
// after checking it again exactly as previewed.
func (p *Provisioner) RollbackSite(ctx context.Context, req SiteRollbackRequest) (*AddressTx, *SiteRollbackPreview, error) {
	pv, err := p.PreviewSiteRollback(ctx, req.Version)
	if err != nil {
		return nil, nil, err
	}
	if req.Expect != "" && req.Expect != pv.Expect {
		return nil, pv, ErrSiteChanged
	}
	if len(pv.Blockers) > 0 {
		return nil, pv, fmt.Errorf("the rollback can't run: %s", strings.Join(pv.Blockers, " "))
	}
	if pv.Unchanged {
		return nil, pv, fmt.Errorf("version %d is already in force", req.Version)
	}
	if pv.DraftDiffers && req.Draft != "keep" && req.Draft != "replace" {
		return nil, pv, ErrDraftChoice
	}
	for _, f := range pv.Files {
		if f.External && !req.Acknowledge {
			return nil, pv, ErrSiteExternal
		}
	}
	summary := fmt.Sprintf("roll back to version %d (%s)", pv.Version.ID, pv.Version.Created.UTC().Format("2006-01-02 15:04 UTC"))
	if req.Reason != "" {
		summary += ": " + req.Reason
	}
	tx, err := p.addr.Apply(ctx, AddressApplyRequest{TimeoutSec: req.TimeoutSec, Actor: req.Actor, Summary: summary, Changes: pv.Changes,
		Restore: &SiteRestore{Version: req.Version, ReplaceDraft: req.Draft == "replace" || !pv.DraftDiffers}})
	if err != nil {
		return nil, pv, err
	}
	return tx, pv, nil
}
