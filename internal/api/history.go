package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/callrecords"
	"github.com/paulmataruso/easyims/internal/cfgformat"
	"github.com/paulmataruso/easyims/internal/chargingrec"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/logs"
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/packetcore"
	"github.com/paulmataruso/easyims/internal/settingsver"
	"github.com/paulmataruso/easyims/internal/tracing"
)

// Version history of the settings that aren't single configuration files
// (those have the configuration engine's history): the deployed IMS site
// (site_versions), the network model, trace retention, the log shipping
// destinations, the sign-in policy and the packet-core profile
// (settings_versions). Any version can be rolled back to: the IMS site and
// the network as a change that is reverted unless confirmed in time, the
// others at once, after the same checks as saving them.

// History kinds.
const (
	histSite       = "site"
	histNetwork    = settingsver.KindNetwork
	histTracing    = settingsver.KindTracing
	histLogShip    = settingsver.KindLogShip
	histAuth       = settingsver.KindAuth
	histPacketCore = settingsver.KindPacketCore
	histChargeRecs = settingsver.KindChargingRecords
	histCallRecs   = settingsver.KindCallRecords
)

var historyTitles = map[string]string{
	histSite:       "IMS configuration",
	histNetwork:    "Network",
	histTracing:    "Trace retention",
	histLogShip:    "Log shipping destinations",
	histAuth:       "Sign-in policy",
	histPacketCore: "Packet core profile",
	histChargeRecs: "Charging record retention",
	histCallRecs:   "Call record retention",
}

// HistoryVersion is one version of a history.
type HistoryVersion struct {
	ID        uint64    `json:"id"`
	Created   time.Time `json:"created"`
	Source    string    `json:"source" doc:"How the version came about: initial, save, apply, rollback; for the IMS configuration ims_deploy, pstn_deploy, sms_deploy, mmtel_deploy, wifi_deploy, charging_deploy, mms_deploy, addresses_apply, live_snapshot, rollback, auto_rollback"`
	ActorName string    `json:"actor_name"`
	Summary   string    `json:"summary"`
	JobID     uint64    `json:"job_id,omitempty" required:"false"`
	// Current marks the version in force.
	Current bool `json:"current"`
}

// HistoryList is a history, newest first.
type HistoryList struct {
	Kind     string           `json:"kind"`
	Title    string           `json:"title"`
	Versions []HistoryVersion `json:"versions"`
	// CanRollback: the caller may roll back.
	CanRollback bool `json:"can_rollback"`
	// Confirm: a rollback waits for confirmation and is reverted otherwise.
	Confirm bool `json:"confirm"`
}

// HistoryDetail is a version's settings, as formatted JSON with secrets
// redacted, with the version before it and what is in force now.
type HistoryDetail struct {
	Version  HistoryVersion `json:"version"`
	Value    string         `json:"value"`
	Previous string         `json:"previous" doc:"The version before it (empty for the first)"`
	Current  string         `json:"current"`
}

// HistoryFile is a configuration file a rollback writes.
type HistoryFile struct {
	Path     string `json:"path"`
	Status   string `json:"status" enum:"changed,added,removed"`
	Language string `json:"language"`
	Before   string `json:"before"`
	After    string `json:"after"`
	// External: changed outside EasyIMS since the history recorded it.
	External bool `json:"external"`
}

// HistoryCheck is a native check of the configuration a rollback writes.
type HistoryCheck struct {
	Title   string `json:"title"`
	OK      bool   `json:"ok"`
	Command string `json:"command"`
	Output  string `json:"output"`
}

// HistoryPreview is what rolling back to a version would do.
type HistoryPreview struct {
	Kind    string         `json:"kind"`
	Version HistoryVersion `json:"version"`
	Current string         `json:"current" doc:"The settings in force (formatted JSON)"`
	Target  string         `json:"target" doc:"The version's settings (formatted JSON)"`
	// Unchanged: the version is what is in force.
	Unchanged bool `json:"unchanged"`
	// Changes lists the settings that change.
	Changes []string `json:"changes"`
	// Effects is what else happens (services restarted, keys, …).
	Effects []string       `json:"effects"`
	Files   []HistoryFile  `json:"files"`
	Checks  []HistoryCheck `json:"checks"`
	// Problems: the version's settings don't pass today's checks.
	Problems []string `json:"problems"`
	// Warnings must be acknowledged.
	Warnings []string `json:"warnings"`
	// Blockers: other reasons the rollback can't run now.
	Blockers   []string `json:"blockers"`
	Confirm    bool     `json:"confirm"`
	TimeoutSec int      `json:"timeout_sec"`
	// DraftDiffers: the IMS setup draft holds undeployed settings; the
	// rollback must be told to keep or replace them.
	DraftDiffers bool `json:"draft_differs"`
	// Secrets the version uses (their current values are used, or for the
	// IMS configuration the values saved with it); MissingSecrets have none.
	Secrets        []string `json:"secrets"`
	MissingSecrets []string `json:"missing_secrets"`
	Expect         string   `json:"expect" doc:"Pass to the rollback: it is refused if anything changed since this preview"`
}

// HistoryRollbackRequest starts a rollback.
type HistoryRollbackRequest struct {
	Expect      string `json:"expect" doc:"The preview's expect"`
	Reason      string `json:"reason,omitempty" required:"false" maxLength:"300"`
	Acknowledge bool   `json:"acknowledge,omitempty" required:"false" doc:"The preview's warnings were shown and accepted"`
	Draft       string `json:"draft,omitempty" required:"false" enum:"keep,replace" doc:"IMS configuration: keep the undeployed draft, or replace it with the version's settings"`
	TimeoutSec  int    `json:"timeout_sec,omitempty" required:"false" minimum:"30" maximum:"900" doc:"Seconds to confirm before the rollback is reverted (IMS configuration and network)"`
}

// HistoryRollbackResult is a rollback that ran or waits for confirmation.
type HistoryRollbackResult struct {
	Kind   string `json:"kind"`
	Status string `json:"status" enum:"done,pending"`
	// VersionID is the version the rollback recorded (done).
	VersionID uint64 `json:"version_id,omitempty" required:"false"`
	// NetworkTx or SiteTx waits for confirmation (pending).
	NetworkTx *network.Tx    `json:"network_tx,omitempty" required:"false"`
	SiteTx    *ims.AddressTx `json:"site_tx,omitempty" required:"false"`
	Notes     []string       `json:"notes"`
}

var errHistoryStale = errors.New("the settings changed since the preview; review the rollback again")

// historyRead checks the caller may read a history: the permission of the
// page showing those settings.
func historyRead(ctx context.Context, kind string) (*auth.Principal, error) {
	switch kind {
	case histSite, histPacketCore:
		return require(ctx, auth.PermConfigRead)
	case histNetwork:
		return require(ctx, auth.PermNetworkRead)
	case histTracing, histLogShip, histChargeRecs:
		return require(ctx, auth.PermLogsRead)
	case histCallRecs:
		return require(ctx, auth.PermCDRRead)
	case histAuth:
		return require(ctx, auth.PermUsersManage)
	}
	return nil, huma.Error404NotFound("unknown history " + kind)
}

// historyWrite checks the caller may roll a history back: the permission
// that saving those settings needs.
func historyWrite(ctx context.Context, kind string) (*auth.Principal, error) {
	switch kind {
	case histSite, histPacketCore:
		return require(ctx, auth.PermConfigWrite)
	case histNetwork:
		return require(ctx, auth.PermNetworkWrite)
	case histTracing, histLogShip, histChargeRecs, histCallRecs:
		return require(ctx, auth.PermSystemWrite)
	case histAuth:
		return require(ctx, auth.PermUsersManage)
	}
	return nil, huma.Error404NotFound("unknown history " + kind)
}

func historyCan(p *auth.Principal, kind string) bool {
	switch kind {
	case histSite, histPacketCore:
		return p.Can(auth.PermConfigWrite)
	case histNetwork:
		return p.Can(auth.PermNetworkWrite)
	case histTracing, histLogShip, histChargeRecs, histCallRecs:
		return p.Can(auth.PermSystemWrite)
	case histAuth:
		return p.Can(auth.PermUsersManage)
	}
	return false
}

func (s *Server) settingsHistory() *settingsver.Store { return settingsver.New(s.d.DB) }

// recordSetting records a saved setting in its history. A failure is
// logged: the setting is saved either way.
func (s *Server) recordSetting(ctx context.Context, kind string, before, after any, source string, actor audit.Actor, summary string) uint64 {
	if s.d.DB == nil {
		return 0
	}
	if summary == "" {
		summary = changeSummary(before, after)
	}
	id, err := s.settingsHistory().Record(context.WithoutCancel(ctx), kind, before, after, source, actor, summary)
	if err != nil {
		s.d.Log.Warn("settings history: not recorded", "kind", kind, "err", err)
	}
	return id
}

// changeSummary describes a change in a line.
func changeSummary(before, after any) string {
	if before == nil {
		return "saved"
	}
	a, _ := json.Marshal(before)
	b, _ := json.Marshal(after)
	ch := jsonChanges(a, b)
	if len(ch) == 0 {
		return "saved (no change)"
	}
	if len(ch) > 4 {
		return strings.Join(ch[:4], "; ") + fmt.Sprintf("; and %d more", len(ch)-4)
	}
	return strings.Join(ch, "; ")
}

// logShipDest is a log shipping destination as versioned: its settings,
// not its keys or state.
type logShipDest struct {
	ID uint64 `json:"id"`
	logs.DestinationInput
}

func (s *Server) logShipValue(ctx context.Context) ([]logShipDest, error) {
	ds, err := s.d.Logs.Destinations(ctx)
	if err != nil {
		return nil, err
	}
	out := []logShipDest{}
	for _, d := range ds {
		out = append(out, logShipDestOf(d))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func logShipDestOf(d *logs.Destination) logShipDest {
	fn := d.Functions
	if fn == nil {
		fn = []string{}
	}
	return logShipDest{ID: d.ID, DestinationInput: logs.DestinationInput{Name: d.Name, Host: d.Host, Port: d.Port, User: d.User, RemoteDir: d.RemoteDir,
		Functions: fn, MaxPriority: d.MaxPriority, IntervalSeconds: d.IntervalSeconds, Format: d.Format, Gzip: d.Gzip, Enabled: d.Enabled}}
}

// recordLogShip records the destinations after a change; before is the
// list until then (nil if it couldn't be read).
func (s *Server) recordLogShip(ctx context.Context, before []logShipDest, summary string) {
	after, err := s.logShipValue(ctx)
	if err != nil {
		s.d.Log.Warn("settings history: not recorded", "kind", histLogShip, "err", err)
		return
	}
	var b any
	if before != nil {
		b = before
	}
	s.recordSetting(ctx, histLogShip, b, after, settingsver.SourceSave, actorOf(ctx), summary)
}

// currentSetting returns the value in force of a settings kind.
func (s *Server) currentSetting(ctx context.Context, kind string) (any, error) {
	switch kind {
	case histNetwork:
		return s.d.Network.Current(ctx)
	case histTracing:
		return s.d.Trace.Settings(ctx)
	case histChargeRecs:
		return s.d.ChargingRecords.Settings(ctx)
	case histCallRecs:
		return s.d.CallRecords.Settings(ctx)
	case histLogShip:
		return s.logShipValue(ctx)
	case histAuth:
		return s.d.Auth.Policy(ctx), nil
	case histPacketCore:
		return s.d.PacketCore.Profile(ctx)
	}
	return nil, huma.Error404NotFound("unknown history " + kind)
}

// historyList returns a kind's versions.
func (s *Server) historyList(ctx context.Context, kind string) ([]HistoryVersion, error) {
	out := []HistoryVersion{}
	if kind == histSite {
		vs, err := s.d.IMS.Versions(ctx, 200)
		if err != nil {
			return nil, err
		}
		for i, v := range vs {
			out = append(out, HistoryVersion{ID: v.ID, Created: v.Created, Source: v.Source, ActorName: v.ActorName, Summary: v.Summary, JobID: v.JobID, Current: i == 0})
		}
		return out, nil
	}
	cur, err := s.currentSetting(ctx, kind)
	if err != nil {
		return nil, err
	}
	_, sum, err := settingsver.Encode(cur)
	if err != nil {
		return nil, err
	}
	vs, err := s.settingsHistory().List(ctx, kind, 200)
	if err != nil {
		return nil, err
	}
	found := false
	for _, v := range vs {
		hv := HistoryVersion{ID: v.ID, Created: v.Created, Source: v.Source, ActorName: v.ActorName, Summary: v.Summary}
		if !found && v.SHA256 == sum {
			hv.Current, found = true, true
		}
		out = append(out, hv)
	}
	return out, nil
}

// historyDetail returns a version's settings with the one before it.
func (s *Server) historyDetail(ctx context.Context, kind string, id uint64) (*HistoryDetail, error) {
	list, err := s.historyList(ctx, kind)
	if err != nil {
		return nil, err
	}
	idx := -1
	for i, v := range list {
		if v.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		return nil, huma.Error404NotFound(fmt.Sprintf("version %d not found", id))
	}
	out := &HistoryDetail{Version: list[idx]}
	value := func(id uint64) (string, error) {
		if kind == histSite {
			v, err := s.d.IMS.Version(ctx, id)
			if err != nil {
				return "", err
			}
			return prettyRedacted(v.Site), nil
		}
		v, err := s.settingsHistory().Get(ctx, kind, id)
		if err != nil {
			return "", err
		}
		return prettyRedacted(v.Value), nil
	}
	if out.Value, err = value(id); err != nil {
		return nil, err
	}
	if idx+1 < len(list) {
		if out.Previous, err = value(list[idx+1].ID); err != nil {
			return nil, err
		}
	}
	if kind == histSite {
		st, err := s.d.IMS.Load(ctx)
		if err != nil {
			return nil, err
		}
		out.Current = prettyRedacted(st.Live())
	} else {
		cur, err := s.currentSetting(ctx, kind)
		if err != nil {
			return nil, err
		}
		out.Current = prettyRedacted(cur)
	}
	return out, nil
}

// settingVersion loads a settings version into v.
func (s *Server) settingVersion(ctx context.Context, kind string, id uint64, v any) (*settingsver.Version, error) {
	ver, err := s.settingsHistory().Get(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(ver.Value, v); err != nil {
		return nil, fmt.Errorf("version %d can't be read: %w", id, err)
	}
	return ver, nil
}

func histVersion(m settingsver.Meta) HistoryVersion {
	return HistoryVersion{ID: m.ID, Created: m.Created, Source: m.Source, ActorName: m.ActorName, Summary: m.Summary}
}

// expectOf identifies the state a preview showed.
func expectOf(id uint64, current any) string {
	b, _ := json.Marshal(current)
	h := sha256.Sum256(append([]byte(fmt.Sprintf("%d\n", id)), b...))
	return hex.EncodeToString(h[:16])
}

// historyPreview shows what rolling back to a version would do.
func (s *Server) historyPreview(ctx context.Context, kind string, id uint64) (*HistoryPreview, error) {
	pv := &HistoryPreview{Kind: kind, Changes: []string{}, Effects: []string{}, Files: []HistoryFile{}, Checks: []HistoryCheck{},
		Problems: []string{}, Warnings: []string{}, Blockers: []string{}, Secrets: []string{}, MissingSecrets: []string{}}
	if kind == histSite {
		return s.sitePreview(ctx, id, pv)
	}
	var target any
	var check func() []string
	switch kind {
	case histNetwork:
		var m network.Model
		ver, err := s.settingVersion(ctx, kind, id, &m)
		if err != nil {
			return nil, err
		}
		pv.Version, target = histVersion(ver.Meta), m
		pv.Confirm, pv.TimeoutSec = true, ims.DefaultAddressTimeout
	case histTracing:
		var t tracing.Settings
		ver, err := s.settingVersion(ctx, kind, id, &t)
		if err != nil {
			return nil, err
		}
		pv.Version, target = histVersion(ver.Meta), t
		check = func() []string { return errList(t.Validate()) }
	case histCallRecs:
		var t callrecords.CallRecordSettings
		ver, err := s.settingVersion(ctx, kind, id, &t)
		if err != nil {
			return nil, err
		}
		pv.Version, target = histVersion(ver.Meta), t
		check = func() []string { return errList(t.Validate()) }
	case histChargeRecs:
		var t chargingrec.ChargingRecordSettings
		ver, err := s.settingVersion(ctx, kind, id, &t)
		if err != nil {
			return nil, err
		}
		pv.Version, target = histVersion(ver.Meta), t
		check = func() []string { return errList(t.Validate()) }
	case histPacketCore:
		var p packetcore.Profile
		ver, err := s.settingVersion(ctx, kind, id, &p)
		if err != nil {
			return nil, err
		}
		pv.Version, target = histVersion(ver.Meta), p
		check = func() []string { return errList(p.Validate()) }
		pv.Effects = append(pv.Effects, "The packet core requirements sheet and checks follow the restored profile.")
	case histAuth:
		var pol auth.Policy
		ver, err := s.settingVersion(ctx, kind, id, &pol)
		if err != nil {
			return nil, err
		}
		pv.Version, target = histVersion(ver.Meta), pol
		check = func() []string {
			if !pol.Require2FA {
				return nil
			}
			pr := principalFrom(ctx)
			if pr == nil {
				return nil
			}
			sec, err := s.d.Auth.Security(ctx, pr.UserID)
			if err != nil {
				return []string{err.Error()}
			}
			if !sec.TOTPEnabled && len(sec.Passkeys) == 0 {
				return []string{auth.ErrNoFactor.Error() + " (the version requires two-factor sign-in)"}
			}
			return nil
		}
		if pol.Require2FA {
			pv.Effects = append(pv.Effects, "Users without a passkey or an authenticator app must set one up at their next sign-in.")
		}
	case histLogShip:
		var ds []logShipDest
		ver, err := s.settingVersion(ctx, kind, id, &ds)
		if err != nil {
			return nil, err
		}
		pv.Version, target = histVersion(ver.Meta), ds
		cur, err := s.logShipValue(ctx)
		if err != nil {
			return nil, err
		}
		plan := planLogShip(cur, ds)
		pv.Effects = append(pv.Effects, plan.effects()...)
		check = func() []string { return s.checkLogShip(plan) }
	default:
		return nil, huma.Error404NotFound("unknown history " + kind)
	}
	cur, err := s.currentSetting(ctx, kind)
	if err != nil {
		return nil, err
	}
	pv.Current, pv.Target = prettyRedacted(cur), prettyRedacted(target)
	a, _ := json.Marshal(cur)
	b, _ := json.Marshal(target)
	pv.Changes = jsonChanges(a, b)
	pv.Unchanged = len(pv.Changes) == 0
	pv.Expect = expectOf(id, cur)
	if kind == histNetwork {
		m := target.(network.Model)
		np, err := s.d.Network.Preview(ctx, m, adminOf(ctx))
		if err != nil {
			return nil, netErr(err)
		}
		pv.Problems = append(pv.Problems, np.Problems...)
		pv.Warnings = append(pv.Warnings, np.Warnings...)
		for _, f := range np.Files {
			if f.Status == "unchanged" {
				continue
			}
			pv.Files = append(pv.Files, HistoryFile{Path: f.Path, Status: f.Status, Language: "ini", Before: f.Before, After: f.After})
		}
		pv.Unchanged = !np.Changed
		if np.Takeover {
			pv.Effects = append(pv.Effects, "EasyIMS takes the network over from netplan.")
		}
		if !pv.Unchanged {
			pv.Effects = append(pv.Effects, "The network is reconfigured; unless confirmed in time, the change is reverted.")
		}
		if pid, err := s.d.Network.PendingChange(ctx); err == nil && pid != "" {
			pv.Blockers = append(pv.Blockers, fmt.Sprintf("Network change %s is waiting for confirmation; confirm or revert it first.", pid))
		}
		if err := s.d.IMS.Addresses().Busy(ctx); err != nil {
			pv.Blockers = append(pv.Blockers, err.Error())
		}
	}
	if check != nil && !pv.Unchanged {
		pv.Problems = append(pv.Problems, check()...)
	}
	return pv, nil
}

func errList(err error) []string {
	if err == nil {
		return nil
	}
	return []string{err.Error()}
}

func (s *Server) sitePreview(ctx context.Context, id uint64, pv *HistoryPreview) (*HistoryPreview, error) {
	sp, err := s.d.IMS.PreviewSiteRollback(ctx, id)
	if err != nil {
		return nil, err
	}
	m := sp.Version
	pv.Version = HistoryVersion{ID: m.ID, Created: m.Created, Source: m.Source, ActorName: m.ActorName, Summary: m.Summary, JobID: m.JobID}
	pv.Current, pv.Target = prettyRedacted(sp.Current), prettyRedacted(sp.Target)
	for _, c := range sp.Changes {
		pv.Changes = append(pv.Changes, fmt.Sprintf("%s: %s → %s", c.Purpose, c.From, c.To))
	}
	a, _ := json.Marshal(sp.Current)
	b, _ := json.Marshal(sp.Target)
	for _, c := range jsonChanges(a, b) {
		if len(pv.Changes) >= 60 {
			break
		}
		pv.Changes = append(pv.Changes, c)
	}
	var external []string
	for _, f := range sp.Files {
		pv.Files = append(pv.Files, HistoryFile{Path: f.Path, Status: f.Status, Language: cfgformat.LanguageFor(f.Path), Before: f.Before, After: f.After, External: f.External})
		if f.External {
			external = append(external, f.Path)
		}
	}
	if len(external) > 0 {
		pv.Warnings = append(pv.Warnings, fmt.Sprintf("%d files were changed outside EasyIMS since the history recorded them (%s). They are recorded before the rollback replaces them.",
			len(external), strings.Join(external, ", ")))
	}
	for _, c := range sp.Checks {
		pv.Checks = append(pv.Checks, HistoryCheck{Title: c.Title, OK: c.OK, Command: c.Command, Output: c.Output})
	}
	if len(sp.Files) > 0 {
		pv.Effects = append(pv.Effects, fmt.Sprintf("%d configuration files are restored.", len(sp.Files)))
	}
	for _, u := range sp.Units {
		pv.Effects = append(pv.Effects, "Services: "+u+".")
	}
	if sp.Firewall {
		pv.Effects = append(pv.Effects, "The firewall ruleset recorded with the version is put back.")
	}
	pv.Effects = append(pv.Effects, "The configuration in force is recorded first; unless the rollback is confirmed in time, it is put back.")
	pv.Blockers = append(pv.Blockers, sp.Blockers...)
	pv.Secrets, pv.MissingSecrets = sp.Secrets, sp.MissingSecrets
	pv.DraftDiffers = sp.DraftDiffers
	pv.Unchanged = sp.Unchanged
	pv.Confirm, pv.TimeoutSec = true, ims.DefaultAddressTimeout
	pv.Expect = sp.Expect
	return pv, nil
}

// historyRollback rolls back to a version, after checking it again exactly
// as previewed.
func (s *Server) historyRollback(ctx context.Context, kind string, id uint64, in HistoryRollbackRequest, p *auth.Principal) (*HistoryRollbackResult, error) {
	actor := actorOf(ctx)
	res := &HistoryRollbackResult{Kind: kind, Status: "done", Notes: []string{}}
	if kind == histSite {
		tx, _, err := s.d.IMS.RollbackSite(ctx, ims.SiteRollbackRequest{Version: id, Expect: in.Expect, Draft: in.Draft, TimeoutSec: in.TimeoutSec,
			Actor: actor, Reason: in.Reason, Acknowledge: in.Acknowledge})
		s.auditWrite(ctx, historyAudit("ims.site.rollback", "ims", id, in, err, tx))
		if err != nil {
			return nil, err
		}
		res.Status, res.SiteTx = "pending", tx
		return res, nil
	}

	pv, err := s.historyPreview(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	if in.Expect != pv.Expect {
		return nil, errHistoryStale
	}
	if pv.Unchanged {
		return nil, huma.Error409Conflict(fmt.Sprintf("version %d is already in force", id))
	}
	if len(pv.Blockers) > 0 {
		return nil, huma.Error409Conflict(strings.Join(pv.Blockers, " "))
	}
	if len(pv.Problems) > 0 {
		return nil, huma.Error422UnprocessableEntity("the version doesn't pass today's checks: " + strings.Join(pv.Problems, "; "))
	}
	if len(pv.Warnings) > 0 && !in.Acknowledge {
		return nil, huma.Error409Conflict("the rollback has risks that must be acknowledged: " + strings.Join(pv.Warnings, "; "))
	}
	summary := fmt.Sprintf("Rolled back to version %d", id)
	if in.Reason != "" {
		summary += ": " + in.Reason
	}
	before, err := s.currentSetting(ctx, kind)
	if err != nil {
		return nil, err
	}
	var applyErr error
	switch kind {
	case histNetwork:
		var m network.Model
		if _, err := s.settingVersion(ctx, kind, id, &m); err != nil {
			return nil, err
		}
		m.Normalize()
		if err := s.requireAdvanced(ctx, m); err != nil {
			return nil, err
		}
		tx, _, err := s.d.Network.Apply(ctx, network.ApplyRequest{Model: m, Acknowledge: in.Acknowledge, TimeoutSec: in.TimeoutSec, Admin: adminOf(ctx), Actor: actor, RollbackOf: id})
		s.auditWrite(ctx, historyAudit("network.rollback", "network", id, in, err, tx))
		if err != nil {
			return nil, err
		}
		res.Status, res.NetworkTx = "pending", tx
		return res, nil
	case histTracing:
		var t tracing.Settings
		if _, err := s.settingVersion(ctx, kind, id, &t); err != nil {
			return nil, err
		}
		applyErr = s.d.Trace.SaveSettings(ctx, t)
	case histCallRecs:
		var t callrecords.CallRecordSettings
		if _, err := s.settingVersion(ctx, kind, id, &t); err != nil {
			return nil, err
		}
		applyErr = s.d.CallRecords.SaveSettings(ctx, t)
	case histChargeRecs:
		var t chargingrec.ChargingRecordSettings
		if _, err := s.settingVersion(ctx, kind, id, &t); err != nil {
			return nil, err
		}
		applyErr = s.d.ChargingRecords.SaveSettings(ctx, t)
	case histPacketCore:
		var pr packetcore.Profile
		if _, err := s.settingVersion(ctx, kind, id, &pr); err != nil {
			return nil, err
		}
		if pr.Acks == nil {
			pr.Acks = map[string]packetcore.Ack{}
		}
		applyErr = s.d.PacketCore.SaveProfile(ctx, pr)
	case histAuth:
		var pol auth.Policy
		if _, err := s.settingVersion(ctx, kind, id, &pol); err != nil {
			return nil, err
		}
		applyErr = s.d.Auth.SetPolicy(ctx, p.UserID, pol)
	case histLogShip:
		var ds []logShipDest
		if _, err := s.settingVersion(ctx, kind, id, &ds); err != nil {
			return nil, err
		}
		cur := before.([]logShipDest)
		notes, err := s.applyLogShip(ctx, planLogShip(cur, ds))
		res.Notes = append(res.Notes, notes...)
		applyErr = err
	}
	// Record what is in force now (after a partial log shipping rollback
	// too).
	after, err := s.currentSetting(ctx, kind)
	if err == nil {
		res.VersionID = s.recordSetting(ctx, kind, before, after, settingsver.SourceRollback, actor, summary)
	}
	s.auditWrite(ctx, historyAudit(kind+".rollback", kind, id, in, applyErr, map[string]any{"version": res.VersionID}))
	if applyErr != nil {
		return nil, applyErr
	}
	return res, nil
}

func historyAudit(action, target string, id uint64, in HistoryRollbackRequest, err error, result any) audit.Entry {
	e := audit.Entry{Action: action, TargetType: target, TargetID: fmt.Sprint(id), Result: audit.ResultSuccess,
		Details: map[string]any{"version": id, "reason": in.Reason, "acknowledged": in.Acknowledge, "draft": in.Draft, "result": result}}
	if err != nil {
		e.Result, e.Error = audit.ResultFailure, err.Error()
	}
	return e
}

// logShipPlan reconciles the destinations with a version's.
type logShipPlan struct {
	update   []logShipDest // in both, settings differ
	recreate []logShipDest // deleted since: created again (new ID and key pair)
	remove   []logShipDest // added since
	hostKey  map[uint64]bool
}

func planLogShip(cur, target []logShipDest) logShipPlan {
	p := logShipPlan{hostKey: map[uint64]bool{}}
	byID := map[uint64]logShipDest{}
	for _, d := range cur {
		byID[d.ID] = d
	}
	keep := map[uint64]bool{}
	for _, t := range target {
		c, ok := byID[t.ID]
		if !ok {
			p.recreate = append(p.recreate, t)
			continue
		}
		keep[t.ID] = true
		a, _ := json.Marshal(c)
		b, _ := json.Marshal(t)
		if string(a) != string(b) {
			p.update = append(p.update, t)
			if c.Host != t.Host || c.Port != t.Port {
				p.hostKey[t.ID] = true
			}
		}
	}
	for _, c := range cur {
		if !keep[c.ID] {
			p.remove = append(p.remove, c)
		}
	}
	return p
}

func (p logShipPlan) effects() []string {
	var out []string
	for _, d := range p.update {
		e := fmt.Sprintf("Destination %q is changed back.", d.Name)
		if p.hostKey[d.ID] {
			e += " Its host or port changes, so its server host key must be accepted again."
		}
		out = append(out, e)
	}
	for _, d := range p.recreate {
		out = append(out, fmt.Sprintf("Destination %q was removed since: it is created again with a new SSH key pair (add the new public key to %s@%s, then accept the server's host key).", d.Name, d.User, d.Host))
	}
	for _, d := range p.remove {
		out = append(out, fmt.Sprintf("Destination %q was added since: it is removed with its key pair.", d.Name))
	}
	return out
}

// checkLogShip validates the destinations as saving them would.
func (s *Server) checkLogShip(p logShipPlan) []string {
	var out []string
	cat := s.d.Logs.Catalog()
	for _, d := range append(append([]logShipDest{}, p.update...), p.recreate...) {
		in := d.DestinationInput
		if err := in.Validate(cat); err != nil {
			out = append(out, fmt.Sprintf("%s: %v", d.Name, err))
		}
	}
	return out
}

// applyLogShip carries a plan out: removals first (they free names), then
// changes, then re-creations.
func (s *Server) applyLogShip(ctx context.Context, p logShipPlan) ([]string, error) {
	notes := []string{}
	for _, d := range p.remove {
		if err := s.d.Logs.DeleteDestination(ctx, d.ID); err != nil {
			return notes, fmt.Errorf("removing %q: %w", d.Name, err)
		}
	}
	for _, d := range p.update {
		if _, _, err := s.d.Logs.UpdateDestination(ctx, d.ID, d.DestinationInput); err != nil {
			return notes, fmt.Errorf("changing %q: %w", d.Name, err)
		}
	}
	for _, d := range p.recreate {
		nd, err := s.d.Logs.CreateDestination(ctx, d.DestinationInput)
		if err != nil {
			return notes, fmt.Errorf("creating %q again: %w", d.Name, err)
		}
		notes = append(notes, fmt.Sprintf("%q was created again with a new SSH key (fingerprint %s): add its public key to %s@%s and accept the server's host key on the Logs page.",
			nd.Name, nd.PublicKeyFingerprint, nd.User, nd.Host))
	}
	return notes, nil
}

// Formatting and comparing settings.

// secretKey reports whether a JSON key names a secret value.
func secretKey(k string) bool {
	k = strings.ToLower(k)
	switch k {
	case "k", "ki", "op", "opc", "amf_key":
		return true
	}
	for _, w := range []string{"password", "passwd", "secret", "private_key", "privatekey", "token"} {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

func redactJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if s, ok := val.(string); ok && s != "" && secretKey(k) {
				x[k] = "«redacted»"
				continue
			}
			x[k] = redactJSON(val)
		}
	case []any:
		for i := range x {
			x[i] = redactJSON(x[i])
		}
	}
	return v
}

// prettyRedacted formats a value as indented JSON with secret-like fields
// redacted (none should be there; this is a second line of defence).
func prettyRedacted(v any) string {
	var raw []byte
	switch x := v.(type) {
	case json.RawMessage:
		raw = x
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		raw = b
	}
	var g any
	if err := json.Unmarshal(raw, &g); err != nil {
		return ""
	}
	out, _ := json.MarshalIndent(redactJSON(g), "", "  ")
	return string(out)
}

// jsonChanges lists the differences between two JSON documents, one line
// per changed leaf ("path: old → new").
func jsonChanges(a, b []byte) []string {
	var x, y any
	_ = json.Unmarshal(a, &x)
	_ = json.Unmarshal(b, &y)
	x, y = redactJSON(x), redactJSON(y)
	fa, fb := map[string]string{}, map[string]string{}
	flattenJSON("", x, fa)
	flattenJSON("", y, fb)
	keys := map[string]bool{}
	for k := range fa {
		keys[k] = true
	}
	for k := range fb {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	out := []string{}
	for _, k := range sorted {
		va, ina := fa[k]
		vb, inb := fb[k]
		switch {
		case ina && inb && va != vb:
			out = append(out, fmt.Sprintf("%s: %s → %s", k, va, vb))
		case ina && !inb:
			out = append(out, fmt.Sprintf("%s: %s → (none)", k, va))
		case !ina && inb:
			out = append(out, fmt.Sprintf("%s: (none) → %s", k, vb))
		}
	}
	return out
}

func flattenJSON(prefix string, v any, out map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 && prefix != "" {
			out[prefix] = "{}"
		}
		for k, val := range x {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			flattenJSON(p, val, out)
		}
	case []any:
		if len(x) == 0 && prefix != "" {
			out[prefix] = "[]"
		}
		for i, val := range x {
			flattenJSON(fmt.Sprintf("%s[%d]", prefix, i), val, out)
		}
	default:
		b, _ := json.Marshal(x)
		s := string(b)
		if len(s) > 80 {
			s = s[:77] + "…"
		}
		out[prefix] = s
	}
}
