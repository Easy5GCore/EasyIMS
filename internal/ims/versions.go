package ims

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

// Deployed-configuration history. Every IMS or PSTN deployment, every
// service-address change (with the configuration found before it) and
// every rollback records a version: the site, the rendered files as
// deployed (secrets as placeholders), the services' state and the
// firewall ruleset. A version can be restored exactly (restoreVersion);
// the confirm-or-rollback transaction of a service-address change points
// at the version it would roll back to.

// Version sources.
const (
	VersionIMSDeploy      = "ims_deploy"
	VersionPSTNDeploy     = "pstn_deploy"
	VersionSMSDeploy      = "sms_deploy"
	VersionMMTelDeploy    = "mmtel_deploy"
	VersionWiFiDeploy     = "wifi_deploy"
	VersionChargingDeploy = "charging_deploy"
	VersionMMSDeploy      = "mms_deploy"
	VersionAddresses      = "addresses_apply"
	VersionSnapshot       = "live_snapshot"
	VersionRollback       = "rollback"
	VersionAutoRollback   = "auto_rollback"
)

// keepVersions is the retention limit; older versions are pruned.
const keepVersions = 100

// VersionFile is one file of a version.
type VersionFile struct {
	Path      string `json:"path"`
	Component string `json:"component"`
	Exists    bool   `json:"exists"`
	// SHA256 is the raw file's hash (with secret values), for comparing
	// with the live file.
	SHA256 string `json:"sha256,omitempty"`
	Mode   uint32 `json:"mode,omitempty"`
	Owner  string `json:"owner,omitempty"`
	Group  string `json:"group,omitempty"`
	// Content has secrets as «secret:…» placeholders.
	Content string `json:"content,omitempty"`
	// Base is the configuration engine's base revision for the file (what
	// EasyIMS rendered), restored with the file so the admin's own edits
	// are still told apart afterwards.
	Base    string `json:"base,omitempty"`
	HasBase bool   `json:"has_base,omitempty"`
}

// VersionUnit is a service's state in a version.
type VersionUnit struct {
	Name   string `json:"name"`
	Active bool   `json:"active"`
	// FileState is systemd's unit file state (enabled, disabled, static…).
	FileState string `json:"file_state"`
}

// SiteVersionMeta describes a version without its content.
type SiteVersionMeta struct {
	ID        uint64    `json:"id"`
	Created   time.Time `json:"created"`
	Source    string    `json:"source" enum:"ims_deploy,pstn_deploy,sms_deploy,mmtel_deploy,wifi_deploy,charging_deploy,mms_deploy,addresses_apply,live_snapshot,rollback,auto_rollback"`
	JobID     uint64    `json:"job_id,omitempty" required:"false"`
	ActorID   uint64    `json:"actor_id,omitempty" required:"false"`
	ActorName string    `json:"actor_name"`
	Summary   string    `json:"summary"`
}

// SiteVersion is a recorded deployed configuration.
type SiteVersion struct {
	SiteVersionMeta
	Site     Site                   `json:"site"`
	Files    []VersionFile          `json:"files"`
	Units    []VersionUnit          `json:"units"`
	Firewall *network.FirewallState `json:"firewall,omitempty" required:"false"`
	// secretRef names the secret-store entry with the extra secret values.
	secretRef string
}

// managedUnits are the services a deployment of s may start or stop.
func managedUnits(s Site) []string {
	seen := map[string]bool{}
	var out []string
	for _, u := range append(append(append(append(startOrder(s), "named.service", AsteriskUnit, SMSCUnit), MonitoringUnits...), StartOrder...), slices.Concat(MMTelUnits, []string{ConferenceUnit, VoicemailUnit, CHFGWUnit}, MMSUnits)...) {
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

// captureFiles reads the live state of the files (masked) with their base
// revisions. found holds the secret values the live files carry.
func (p *Provisioner) captureFiles(ctx context.Context, files []File) ([]VersionFile, map[string]string, error) {
	out := []VersionFile{}
	found := map[string]string{}
	seen := map[string]bool{}
	for _, f := range files {
		if seen[f.Path] {
			continue
		}
		seen[f.Path] = true
		vf := VersionFile{Path: f.Path, Component: f.Component, Mode: f.Mode, Owner: f.Owner, Group: f.Group}
		live, err := p.agent.ReadFile(ctx, f.Path)
		if err != nil && !agentapi.IsCode(err, "not_found") {
			return nil, nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		if err == nil && live.Exists {
			masked, sec := configengine.Mask(f.Component, f.Path, live.Content)
			for n, v := range sec {
				found[n] = v
			}
			vf.Exists, vf.Content, vf.SHA256 = true, masked, live.SHA256
			if live.Mode != 0 {
				vf.Mode, vf.Owner, vf.Group = live.Mode, live.Owner, live.Group
			}
		}
		if vf.Base, vf.HasBase, err = p.engine.LastBase(ctx, f.Component, f.Path); err != nil {
			return nil, nil, err
		}
		out = append(out, vf)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, found, nil
}

func (p *Provisioner) captureUnits(ctx context.Context, names []string) ([]VersionUnit, error) {
	st, err := p.agent.Units(ctx, names)
	if err != nil {
		return nil, err
	}
	out := []VersionUnit{}
	for _, u := range st {
		if u.LoadState == "not-found" {
			continue
		}
		out = append(out, VersionUnit{Name: u.Name, Active: u.ActiveState == "active" || u.ActiveState == "reloading" || u.ActiveState == "activating",
			FileState: u.UnitFileState})
	}
	return out, nil
}

// captureFirewall returns the ruleset in force, nil when it isn't managed
// here.
func (p *Provisioner) captureFirewall(ctx context.Context) (*network.FirewallState, error) {
	if p.net == nil {
		return nil, nil
	}
	fs, err := p.net.FirewallSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return &fs, nil
}

// recordVersion stores a version. extras are secret values the files need
// that the secret store doesn't hold; they are stored encrypted.
func (p *Provisioner) recordVersion(ctx context.Context, v *SiteVersion, extras map[string]string) (uint64, error) {
	site := v.Site
	site.PSTN.Carriers = append([]Carrier(nil), site.PSTN.Carriers...)
	for i := range site.PSTN.Carriers {
		site.PSTN.Carriers[i].Password = "" // never in a record
	}
	if len(extras) > 0 {
		buf := make([]byte, 8)
		_, _ = rand.Read(buf)
		v.secretRef = "site-version." + hex.EncodeToString(buf)
		b, _ := json.Marshal(extras)
		if _, err := p.secrets.Put(ctx, v.secretRef, string(b), "secret values for restoring a deployed-configuration version"); err != nil {
			return 0, err
		}
	}
	sb, _ := json.Marshal(site)
	fb, _ := json.Marshal(v.Files)
	if v.Units == nil {
		v.Units = []VersionUnit{}
	}
	ub, _ := json.Marshal(v.Units)
	var fw any
	if v.Firewall != nil {
		b, _ := json.Marshal(v.Firewall)
		fw = string(b)
	}
	if len(v.Summary) > 500 {
		v.Summary = v.Summary[:500] + "…"
	}
	res, err := p.db.ExecContext(ctx, `INSERT INTO site_versions (source, job_id, actor_id, actor_name, summary, site, files, units, firewall, secret_ref)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, v.Source, nullID(v.JobID), nullID(v.ActorID), v.ActorName, v.Summary, string(sb), string(fb), string(ub), fw, v.secretRef)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	v.ID = uint64(id)
	p.pruneVersions(ctx)
	return v.ID, nil
}

func nullID(id uint64) any {
	if id == 0 {
		return nil
	}
	return id
}

// pruneVersions keeps the newest keepVersions versions, and always the one
// a pending service-address change would roll back to.
func (p *Provisioner) pruneVersions(ctx context.Context) {
	protect := uint64(0)
	if tx, err := p.loadAddressTx(ctx); err == nil && tx != nil && tx.active() {
		protect = tx.RollbackTo
	}
	rows, err := p.db.QueryContext(ctx, `SELECT id, secret_ref FROM site_versions WHERE id < (SELECT MIN(id) FROM (SELECT id FROM site_versions ORDER BY id DESC LIMIT ?) AS keep) AND id <> ?`,
		keepVersions, protect)
	if err != nil {
		return
	}
	type old struct {
		id  uint64
		ref string
	}
	var drop []old
	for rows.Next() {
		var o old
		if rows.Scan(&o.id, &o.ref) == nil {
			drop = append(drop, o)
		}
	}
	rows.Close()
	for _, o := range drop {
		if o.ref != "" {
			if err := p.secrets.Delete(ctx, o.ref); err != nil && !errors.Is(err, secretstore.ErrNotFound) {
				continue
			}
		}
		_, _ = p.db.ExecContext(ctx, `DELETE FROM site_versions WHERE id = ?`, o.id)
	}
}

const versionMetaCols = `id, created_at, source, COALESCE(job_id, 0), COALESCE(actor_id, 0), actor_name, summary`

func scanVersionMeta(sc interface{ Scan(...any) error }, extra ...any) (SiteVersionMeta, error) {
	var m SiteVersionMeta
	err := sc.Scan(append([]any{&m.ID, &m.Created, &m.Source, &m.JobID, &m.ActorID, &m.ActorName, &m.Summary}, extra...)...)
	return m, err
}

// Versions lists recorded versions, newest first.
func (p *Provisioner) Versions(ctx context.Context, limit int) ([]SiteVersionMeta, error) {
	if limit <= 0 || limit > keepVersions {
		limit = keepVersions
	}
	rows, err := p.db.QueryContext(ctx, `SELECT `+versionMetaCols+` FROM site_versions ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SiteVersionMeta{}
	for rows.Next() {
		m, err := scanVersionMeta(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ErrNoVersion means the version doesn't exist (or was pruned).
var ErrNoVersion = errors.New("no such configuration version")

// Version returns one version with its files.
func (p *Provisioner) Version(ctx context.Context, id uint64) (*SiteVersion, error) {
	var site, files, units string
	var fw sql.NullString
	v := &SiteVersion{}
	row := p.db.QueryRowContext(ctx, `SELECT `+versionMetaCols+`, site, files, units, firewall, secret_ref FROM site_versions WHERE id = ?`, id)
	m, err := scanVersionMeta(row, &site, &files, &units, &fw, &v.secretRef)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoVersion
	}
	if err != nil {
		return nil, err
	}
	v.SiteVersionMeta = m
	if err := json.Unmarshal([]byte(site), &v.Site); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(files), &v.Files); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(units), &v.Units); err != nil {
		return nil, err
	}
	if fw.Valid {
		v.Firewall = &network.FirewallState{}
		if err := json.Unmarshal([]byte(fw.String), v.Firewall); err != nil {
			return nil, err
		}
	}
	return v, nil
}

// LatestVersion returns the newest version's ID, 0 when there is none.
func (p *Provisioner) LatestVersion(ctx context.Context) (uint64, error) {
	var id sql.NullInt64
	err := p.db.QueryRowContext(ctx, `SELECT MAX(id) FROM site_versions`).Scan(&id)
	if err != nil || !id.Valid {
		return 0, err
	}
	return uint64(id.Int64), nil
}

// versionSecrets are the values a version's files reference: the secret
// store's, completed with the version's own extras.
func (p *Provisioner) versionSecrets(ctx context.Context, v *SiteVersion) (map[string]string, error) {
	names := map[string]bool{}
	for _, f := range v.Files {
		for _, n := range configengine.Placeholders(f.Content) {
			names[n] = true
		}
	}
	list := make([]string, 0, len(names))
	for n := range names {
		list = append(list, n)
	}
	out, err := p.secrets.GetMany(ctx, list)
	if err != nil {
		return nil, err
	}
	if v.secretRef != "" {
		raw, err := p.secrets.Get(ctx, v.secretRef)
		if err != nil && !errors.Is(err, secretstore.ErrNotFound) {
			return nil, err
		}
		extras := map[string]string{}
		if raw != "" {
			_ = json.Unmarshal([]byte(raw), &extras)
		}
		for n, val := range extras {
			if _, ok := out[n]; !ok {
				out[n] = val
			}
		}
	}
	var missing []string
	for _, n := range list {
		if _, ok := out[n]; !ok {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("no stored value for %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// missingSecrets returns the found values whose names the store lacks.
func (p *Provisioner) missingSecrets(ctx context.Context, found map[string]string) (map[string]string, error) {
	names := make([]string, 0, len(found))
	for n := range found {
		names = append(names, n)
	}
	have, err := p.secrets.GetMany(ctx, names)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for n, v := range found {
		if _, ok := have[n]; !ok {
			out[n] = v
		}
	}
	return out, nil
}
