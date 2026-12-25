package ims

// The standby node of a high-availability pair keeps the IMS's files as the
// active node runs them, so that it can take over with its configuration in
// place. It writes nothing to the database (a read-only replica), starts
// nothing in the HA target (the IMS services are only linked into it) and
// leaves FRR to the HA controller.
//
// What it writes:
//   - the files of the IMS components as the active node's live files are
//     recorded in the replicated history (config_revisions, the newest state
//     the live file had: written or removed), with their secrets from the
//     replicated secret store. So the active node's hand edits come over,
//     and its deployments' renderings. A file the history does not know yet
//     is this node's own rendering of the site in force.
//   - the files that belong to this host: /etc/hosts (the IMS block spliced
//     into this host's own file) and the monitoring stack (it runs on both
//     nodes): this node's own rendering of the site in force; and the HA
//     drop-ins of the IMS services.
//
// A file changed by hand on this node since the last standby rendering
// wrote it is kept (hand edits win) and reported.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/hanet"
	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

// ErrNotStandby means this host is not the standby node of a pair.
var ErrNotStandby = errors.New("not the standby node of a high-availability pair")

// StandbyRecordFile is what the standby renderings wrote (path -> sha256 of
// the content written): a later difference is a hand edit on this node.
var StandbyRecordFile = "/var/lib/easyims/ha-standby-render.json"

// haNodePath is the node identity (tests change it).
var haNodePath = hanode.Path

// StandbyReport is what RenderStandby did, line by line.
type StandbyReport struct {
	Lines []string
}

func (r *StandbyReport) add(format string, args ...any) {
	r.Lines = append(r.Lines, fmt.Sprintf(format, args...))
}

// StandbyNetwork is the network service's standby rendering.
type StandbyNetwork interface {
	ApplyStandby(ctx context.Context) (network.StandbyResult, error)
}

// maxConnAgent raises MariaDB's connection limit without any other change
// (a deployment's ProvisionDB also creates accounts: never on a standby).
type maxConnAgent interface {
	DBMaxConnections(ctx context.Context, n int) error
}

// ownRendering are the components whose files belong to this host: they
// are rendered here, never copied from the active node.
func ownRendering(component string) bool {
	return component == "" || component == "hosts" || component == MonitoringComponent || component == GrafanaComponent
}

// ensureHAUnits writes the HA target and the drop-ins of the IMS services
// a deployment of s enables, on a node of a pair (nothing on a single
// node), and reports whether one changed (the caller reloads systemd). A
// drop-in must exist before its unit is enabled: the agent then links it
// into the HA target instead of multi-user.target.
func (p *Provisioner) ensureHAUnits(ctx context.Context, s Site) (bool, error) {
	n, err := hanode.LoadOrNil(haNodePath)
	if err != nil || n == nil {
		return false, err
	}
	units := hanet.UnitFiles(startOrder(s))
	paths := make([]string, len(units))
	for i, f := range units {
		paths[i] = f.Path
	}
	stats, err := p.agent.StatFiles(ctx, paths)
	if err != nil {
		return false, err
	}
	have := map[string]agentapi.FileInfo{}
	for _, x := range stats {
		have[x.Path] = x
	}
	var items []agentapi.FileWrite
	for _, f := range units {
		if x := have[f.Path]; x.Exists && x.SHA256 == shaOf(f.Content) {
			continue
		}
		items = append(items, agentapi.FileWrite{Path: f.Path, Content: f.Content, Mode: f.Mode, Owner: "root", Group: "root"})
	}
	if len(items) == 0 {
		return false, nil
	}
	if _, err := p.agent.WriteFiles(ctx, agentapi.FileWriteBatchRequest{Files: items}); err != nil {
		return false, fmt.Errorf("the HA unit drop-ins: %w", err)
	}
	return true, nil
}

// RenderStandby renders this standby node's files from the replicated site
// in force. active reports whether the node became active meanwhile (asked
// before anything is written and again before the services are touched).
func (p *Provisioner) RenderStandby(ctx context.Context, active func() bool) (*StandbyReport, error) {
	rep := &StandbyReport{}
	if active() {
		return rep, ErrNotStandby
	}
	st, err := p.Load(ctx)
	if err != nil {
		return rep, err
	}
	if !st.Deployed || st.Applied == nil {
		rep.add("the active node has not deployed the IMS yet: nothing to render")
		return rep, nil
	}
	s := *st.Applied
	files, err := p.renderAll(ctx, s)
	if err != nil {
		return rep, fmt.Errorf("render the site in force: %w", err)
	}
	stale, err := p.staleZoneFiles(ctx, files)
	if err != nil {
		return rep, err
	}
	files = append(files, stale...)

	// What to write: the active node's recorded state, or this node's own
	// rendering.
	desired := make([]File, 0, len(files))
	var fromActive, own int
	for _, f := range files {
		if ownRendering(f.Component) || p.engine == nil {
			desired = append(desired, f)
			own++
			continue
		}
		rev, err := p.engine.LatestState(ctx, f.Component, f.Path)
		if err != nil {
			return rep, fmt.Errorf("%s: the active node's recorded state: %w", f.Path, err)
		}
		if rev == nil {
			desired = append(desired, f)
			own++
			continue
		}
		g := f
		g.Delete = rev.Deleted
		if !rev.Deleted {
			g.Content = rev.Content
		}
		desired = append(desired, g)
		fromActive++
	}
	// Files the active node runs that EasyIMS does not render (added there
	// by hand in a component's directory): mirrored as recorded.
	if p.engine != nil {
		extra, err := p.recordedExtras(ctx, files)
		if err != nil {
			return rep, err
		}
		desired = append(desired, extra...)
		fromActive += len(extra)
	}
	rep.add("%d files from the active node's recorded state, %d rendered on this node", fromActive, own)
	if active() {
		return rep, ErrNotStandby
	}
	changed, err := p.writeStandbyFiles(ctx, desired, rep)
	if err != nil {
		return rep, err
	}
	rep.add("%d of %d files written", len(changed), len(desired))
	haUnits, err := p.ensureHAUnits(ctx, s)
	if err != nil {
		return rep, err
	}
	if haUnits || slices.ContainsFunc(changed, func(path string) bool { return strings.HasPrefix(path, "/etc/systemd/system/") }) {
		if _, err := p.agent.UnitAction(ctx, StartOrder[0], "daemon-reload"); err != nil {
			return rep, err
		}
		rep.add("systemd unit definitions reloaded")
	}
	if active() {
		return rep, ErrNotStandby
	}

	// What the deployment does besides files.
	if s.PSTN.Ringback != RingbackNetwork {
		if _, err := p.agent.Ringback(ctx, s.PSTN.RingbackZone()); err != nil {
			rep.add("ringback tone %q: %v", s.PSTN.RingbackZone(), err)
		}
	}
	if mc, ok := p.agent.(maxConnAgent); ok && s.Database.MaxConnections > 0 {
		if err := mc.DBMaxConnections(ctx, s.Database.MaxConnections); err != nil {
			rep.add("MariaDB connection limit %d: %v", s.Database.MaxConnections, err)
		}
	}

	// Services: the IMS services are linked into the HA target (never
	// started here); what runs on both nodes restarts as a deployment
	// restarts it.
	in := planInput{Site: s, Changed: map[string]bool{}, DB: map[string]string{}, Status: p.unitStates(ctx, planUnits(s)), Old: map[string]string{}}
	for _, c := range changed {
		in.Changed[c] = true
	}
	for _, f := range desired {
		in.Files = append(in.Files, planFile{Path: f.Path, Component: f.Component, Delete: f.Delete, Content: f.Content})
	}
	linked, acted, err := p.runStandbyPlan(ctx, planServices(in))
	if err != nil {
		return rep, err
	}
	rep.add("%d IMS services linked into the HA target (not started)", linked)
	for _, a := range acted {
		rep.add("%s %s (%s)", a.Action, a.Unit, a.Reason)
	}

	// The host network and the firewall.
	sn, ok := p.net.(StandbyNetwork)
	if !ok || p.net == nil {
		rep.add("the network service cannot render a standby node: the host network is left alone")
		return rep, nil
	}
	nr, err := sn.ApplyStandby(ctx)
	switch {
	case errors.Is(err, network.ErrNoModel):
		rep.add("no network configuration was confirmed on the active node: the host network is left alone")
	case err != nil:
		return rep, fmt.Errorf("host network: %w", err)
	case nr.Changed:
		rep.add("host network applied and kept (change %s): %d files; firewall reloaded %t", nr.TxID, len(nr.Files), nr.Firewall)
	default:
		rep.add("the host network already matches")
	}
	return rep, nil
}

// runStandbyPlan runs a deployment's service plan the standby's way: an
// HA-managed service is only enabled (linked into the HA target) or, when
// the plan stops it, disabled; the others run their actions.
func (p *Provisioner) runStandbyPlan(ctx context.Context, plan []ServiceAction) (linked int, acted []ServiceAction, err error) {
	for _, a := range plan {
		managed := slices.Contains(hanet.ManagedUnits, a.Unit)
		switch {
		case a.Action == actStop:
			_, _ = p.agent.UnitAction(ctx, a.Unit, "disable")
			if !managed {
				_, _ = p.agent.UnitAction(ctx, a.Unit, "stop")
			}
			acted = append(acted, a)
			continue
		case managed:
			if _, err := p.agent.UnitAction(ctx, a.Unit, "enable"); err != nil {
				return linked, acted, fmt.Errorf("link %s into the HA target: %w", a.Unit, err)
			}
			linked++
			continue
		}
		if a.Unit != resolvedUnit {
			if _, err := p.agent.UnitAction(ctx, a.Unit, "enable"); err != nil {
				return linked, acted, fmt.Errorf("enable %s: %w", a.Unit, err)
			}
		}
		if a.Action == actNone {
			continue
		}
		res, err := p.agent.UnitAction(ctx, a.Unit, a.Action)
		if err != nil {
			return linked, acted, fmt.Errorf("%s %s: %w", a.Action, a.Unit, err)
		}
		if res.Result != "done" {
			return linked, acted, fmt.Errorf("%s %s: %s", a.Action, a.Unit, res.Result)
		}
		acted = append(acted, a)
	}
	return linked, acted, nil
}

func loadStandbyRecord() map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(StandbyRecordFile)
	if err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func saveStandbyRecord(m map[string]string) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(StandbyRecordFile), 0o750); err != nil {
		return err
	}
	tmp := StandbyRecordFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, StandbyRecordFile)
}

// writeStandbyFiles writes the files that differ from the live ones, keeps
// the ones changed by hand on this node since the last standby rendering,
// and returns the paths written or removed.
func (p *Provisioner) writeStandbyFiles(ctx context.Context, files []File, rep *StandbyReport) ([]string, error) {
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	stats, err := p.agent.StatFiles(ctx, paths)
	if err != nil {
		return nil, err
	}
	cur := map[string]agentapi.FileInfo{}
	for _, x := range stats {
		cur[x.Path] = x
	}
	record := loadStandbyRecord()
	secrets := map[string]string{}
	var items []agentapi.FileWrite
	var changed, kept, missing []string
	for _, f := range files {
		x := cur[f.Path]
		if w, ok := record[f.Path]; ok && x.Exists && x.SHA256 != w {
			kept = append(kept, f.Path)
			continue
		}
		if f.Delete {
			if x.Exists {
				items = append(items, agentapi.FileWrite{Path: f.Path, Delete: true, ExpectSHA256: x.SHA256})
				changed = append(changed, f.Path)
			}
			delete(record, f.Path)
			continue
		}
		names := configengine.Placeholders(f.Content)
		ok := true
		for _, n := range names {
			if _, have := secrets[n]; have {
				continue
			}
			v, err := p.secrets.Get(ctx, n)
			if errors.Is(err, secretstore.ErrNotFound) {
				missing = append(missing, fmt.Sprintf("%s («secret:%s»)", f.Path, n))
				ok = false
				break
			}
			if err != nil {
				return nil, err
			}
			secrets[n] = v
		}
		if !ok {
			continue
		}
		resolved := f.Content
		for _, n := range names {
			resolved = strings.ReplaceAll(resolved, "«secret:"+n+"»", secrets[n])
		}
		if x.Exists && x.SHA256 == shaOf(resolved) {
			record[f.Path] = x.SHA256
			continue
		}
		items = append(items, agentapi.FileWrite{Path: f.Path, Content: f.Content, Mode: f.Mode, Owner: f.Owner, Group: f.Group,
			ExpectSHA256: x.SHA256, ExpectAbsent: !x.Exists})
		changed = append(changed, f.Path)
	}
	if len(kept) > 0 {
		sort.Strings(kept)
		rep.add("%d files keep edits made by hand on this node: %s", len(kept), strings.Join(kept, ", "))
	}
	if len(missing) > 0 {
		rep.add("not written, a secret is missing from the replicated store: %s", strings.Join(missing, ", "))
	}
	if len(items) > 0 {
		written, err := p.agent.WriteFiles(ctx, agentapi.FileWriteBatchRequest{Files: items, Secrets: secrets})
		clear(secrets)
		if err != nil {
			return nil, err
		}
		for _, w := range written {
			if w.Exists {
				record[w.Path] = w.SHA256
			} else {
				delete(record, w.Path)
			}
		}
	}
	if err := saveStandbyRecord(record); err != nil {
		rep.add("recording what was written (%s): %v; edits made by hand here are not told apart next time", StandbyRecordFile, err)
	}
	return changed, nil
}

// recordedExtras returns the IMS components' recorded live files that the
// rendering does not produce, with the owner and mode of a rendered file of
// the same component (the directory's usual ones).
func (p *Provisioner) recordedExtras(ctx context.Context, rendered []File) ([]File, error) {
	seen := map[string]bool{}
	like := map[string]File{}
	for _, f := range rendered {
		seen[f.Path] = true
		if _, ok := like[f.Component]; !ok && !f.Delete && !f.Unit {
			like[f.Component] = f
		}
	}
	var out []File
	for _, c := range p.engine.Components() {
		if ownRendering(c.Name) {
			continue
		}
		paths, err := p.engine.RecordedPaths(ctx, c.Name)
		if err != nil {
			return nil, fmt.Errorf("%s: the active node's recorded files: %w", c.Name, err)
		}
		for _, path := range paths {
			if seen[path] {
				continue
			}
			rev, err := p.engine.LatestState(ctx, c.Name, path)
			if err != nil {
				return nil, fmt.Errorf("%s: the active node's recorded state: %w", path, err)
			}
			if rev == nil || rev.Deleted {
				continue
			}
			f := File{Path: path, Component: c.Name, Content: rev.Content, Mode: 0o644, Owner: "root", Group: "root"}
			if l, ok := like[c.Name]; ok {
				f.Mode, f.Owner, f.Group = l.Mode, l.Owner, l.Group
			}
			seen[path] = true
			out = append(out, f)
		}
	}
	return out, nil
}

// RedeployHA deploys the IMS configuration in force again for a node that
// joined or left a high-availability pair (easyims-agent ha adopt, leave,
// dissolve): the services are tied to the HA target (or untied) and the
// firewall and routing follow the pair. It returns the deployment's job, or
// 0 when no site was ever deployed.
func (p *Provisioner) RedeployHA(ctx context.Context, reason string) (uint64, error) {
	st, err := p.Load(ctx)
	if err != nil {
		return 0, err
	}
	// The host network first: the IMS deployment does not apply the
	// network model, and the pair's rendering of it differs (the floating
	// addresses leave the persistent files for the controller's, the
	// firewall gains the pair's rules).
	if err := p.reapplyHANetwork(ctx); err != nil {
		return 0, err
	}
	if !st.Deployed {
		return 0, nil
	}
	return p.Deploy(ctx, DeployRequest{Site: st.Live(), ActorName: "high availability", Source: VersionIMSDeploy,
		Title: "Redeploy the IMS for high availability", Trigger: reason, keepDraft: true})
}

// reapplyHANetwork applies the host network model again for this node's
// place in the pair (see network.Service.ReapplyHA).
func (p *Provisioner) reapplyHANetwork(ctx context.Context) error {
	n, ok := p.net.(haNetwork)
	if !ok {
		return nil
	}
	changed, err := n.ReapplyHA(ctx, audit.Actor{Type: "system", Name: "high availability"})
	if err != nil {
		return fmt.Errorf("the host network for the pair: %w", err)
	}
	if changed && p.log != nil {
		p.log.Info("high availability: the host network was applied again for this node's place in the pair")
	}
	return nil
}

// haNetwork is the network service's re-application for the pair.
type haNetwork interface {
	ReapplyHA(ctx context.Context, actor audit.Actor) (bool, error)
}
