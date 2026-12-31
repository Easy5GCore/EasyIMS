package network

// Dynamic routing in the network service (l3-routing-plan §6): secrets,
// the routing part of a preview and an apply, keeping or reverting the
// secrets with the change, and drift.
//
// Secrets: the model's Key and Password fields are write-only. They are
// taken out of the model as soon as a request arrives, kept in the secret
// store as "pending" entries while the change waits for confirmation, and
// promoted when it is kept (dropped when it is reverted). Only the payload
// sent to the agent holds them in clear; previews, transactions, history,
// audit records and job logs carry «secret:…» placeholders.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

const (
	// routingConfSetting is the frr.conf of the last kept change, with
	// placeholders: the baseline the Dynamic routing tab diffs against.
	routingConfSetting = "network.routing.conf"
	routingSecretRoot  = "network.routing."
	// pendingSecretPrefix holds secrets entered for a change that waits
	// for confirmation.
	pendingSecretPrefix = "network.routing.pending."
)

// RoutingService is FRR's service state.
type RoutingService struct {
	Installed      bool     `json:"installed" doc:"FRR is installed"`
	Enabled        bool     `json:"enabled" doc:"frr.service starts at boot"`
	Active         bool     `json:"active" doc:"frr.service is running"`
	Managed        bool     `json:"managed" doc:"EasyIMS manages FRR's configuration"`
	Daemons        []string `json:"daemons" doc:"FRR daemons running"`
	ExporterActive bool     `json:"exporter_active" doc:"prometheus-frr-exporter is running"`
}

// RoutingDrift tells whether FRR runs something other than EasyIMS applied.
type RoutingDrift struct {
	FileChanged    bool   `json:"file_changed" doc:"frr.conf was edited (or written from vtysh) since EasyIMS applied it"`
	RunningDiffers bool   `json:"running_differs" doc:"FRR's running configuration differs from frr.conf (changed in vtysh without saving); from the last status check"`
	Checked        string `json:"checked,omitempty" required:"false" doc:"When running_differs was last checked"`
}

// RoutingSecretState is one secret a routing configuration needs.
type RoutingSecretState struct {
	Name  string `json:"name" doc:"Secret-store name"`
	What  string `json:"what"`
	State string `json:"state" enum:"stored,new,missing" doc:"stored: kept from before; new: entered in this change; missing: needed but not entered"`
}

// RoutingPreview is the routing part of a preview.
type RoutingPreview struct {
	Enabled  bool                    `json:"enabled" doc:"Dynamic routing is on after the change"`
	RouterID string                  `json:"router_id"`
	Checked  bool                    `json:"checked" doc:"FRR checked the rendered file (vtysh -C)"`
	SyntaxOK bool                    `json:"syntax_ok"`
	Issues   []agentapi.RoutingIssue `json:"issues"`
	// DeltaComputed is true when FRR runs and the delta against its
	// running configuration could be computed.
	DeltaComputed bool                 `json:"delta_computed"`
	Delta         ReloadDelta          `json:"delta"`
	Impact        []RoutingImpact      `json:"impact"`
	Restart       bool                 `json:"restart" doc:"FRR restarts to start or stop a daemon"`
	Guard         []string             `json:"guard" doc:"Prefixes the import guard protects, with why"`
	Secrets       []RoutingSecretState `json:"secrets"`
}

// routingApply is what an apply sends to the agent for FRR.
type routingApply struct {
	req      *agentapi.NetRouting
	conf     string            // with placeholders
	entered  map[string]string // new secrets, by secret-store name
	secrets  map[string]string // every value substituted (for log scrubbing)
	advanced []string
}

// SetSecrets connects the secret store (routing keys and passwords).
func (s *Service) SetSecrets(st *secretstore.Store) { s.secrets = st }

// SetFRRExporterPort sets where prometheus-frr-exporter's port on
// 127.0.0.1 comes from (the IMS site's monitoring ports).
func (s *Service) SetFRRExporterPort(f func(ctx context.Context) int) { s.frrPort = f }

func pendingSecretName(name string) string {
	return pendingSecretPrefix + strings.TrimPrefix(name, routingSecretRoot)
}

// storedRoutingSecrets lists the kept (not pending) routing secrets.
func (s *Service) storedRoutingSecrets(ctx context.Context) (map[string]bool, []string, error) {
	out := map[string]bool{}
	var pending []string
	if s.secrets == nil {
		return out, nil, nil
	}
	l, err := s.secrets.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, m := range l {
		switch {
		case strings.HasPrefix(m.Name, pendingSecretPrefix):
			pending = append(pending, m.Name)
		case strings.HasPrefix(m.Name, routingSecretRoot):
			out[m.Name] = true
		}
	}
	return out, pending, nil
}

// guardExtra are the guard's inputs besides the model: the management
// sources and the browser's own address.
func guardExtra(m Model, admin Admin) []netip.Prefix {
	var out []netip.Prefix
	if m.Firewall != nil {
		for _, s := range m.Firewall.MgmtSources {
			if p, err := netip.ParsePrefix(s); err == nil {
				out = append(out, p.Masked())
			} else if a, err := netip.ParseAddr(s); err == nil {
				out = append(out, netip.PrefixFrom(a, a.BitLen()))
			}
		}
	}
	if ca, err := netip.ParseAddr(admin.ClientAddr); err == nil {
		ca = ca.Unmap()
		if !ca.IsLoopback() && !ca.IsUnspecified() && !ca.IsLinkLocalUnicast() {
			out = append(out, netip.PrefixFrom(ca, ca.BitLen()))
		}
	}
	return out
}

func (s *Service) frrInput(ctx context.Context, m Model, admin Admin) FRRInput {
	return FRRInput{Guard: guardExtra(m, admin), ExporterPort: s.exporterPort(ctx), HA: s.haOrNil(), CorePools: s.corePoolPrefixes(ctx)}
}

func fileChange(name, path, before, after string, exists bool) FileChange {
	fc := FileChange{Name: name, Path: path, Before: before, After: after}
	switch {
	case !exists && after != "":
		fc.Status = "added"
	case after == "" && exists:
		fc.Status = "removed"
	case before == after:
		fc.Status = "unchanged"
	default:
		fc.Status = "changed"
	}
	return fc
}

// previewRouting adds the routing part to a preview and returns what an
// apply sends to the agent (nil: leave FRR alone).
func (s *Service) previewRouting(ctx context.Context, st *agentapi.NetState, old, m Model, admin Admin, entered map[string]string, p *Preview) (*routingApply, error) {
	live := st.Routing
	if m.Routing == nil {
		if !live.Managed {
			return nil, nil
		}
		p.Routing = &RoutingPreview{Issues: []agentapi.RoutingIssue{}, Delta: ReloadDelta{Add: []string{}, Delete: []string{}}, Impact: []RoutingImpact{}, Guard: []string{}, Secrets: []RoutingSecretState{}}
		if live.Active || live.Enabled {
			p.Changed = true
			p.Files = append(p.Files, FileChange{Name: "frr.conf", Path: FRRConfPath, Status: "removed", Before: live.FRRConf})
			p.Routing.Impact = append(p.Routing.Impact, RoutingImpact{Class: ImpactProcess, Target: "FRR", Text: "FRR stops; its original files are put back", Lines: []string{}})
		}
		p.Warnings = append(p.Warnings, routingRisks(st, old, m, admin, nil, false)...)
		return &routingApply{req: &agentapi.NetRouting{Enabled: false, PromTargets: PromTargets(s.exporterPort(ctx), false)}}, nil
	}
	rp := &RoutingPreview{Enabled: true, RouterID: m.ResolvedRouterID(), Issues: []agentapi.RoutingIssue{},
		Delta: ReloadDelta{Add: []string{}, Delete: []string{}}, Impact: []RoutingImpact{}, Secrets: []RoutingSecretState{}}
	p.Routing = rp
	in := s.frrInput(ctx, m, admin)
	rp.Guard = GuardDescription(m, in)
	if !live.Installed {
		p.Problems = append(p.Problems, "routing: FRR is not installed; run the EasyIMS installer again (it adds frr, frr-pythontools and prometheus-frr-exporter)")
		return nil, nil
	}
	if s.secrets == nil {
		return nil, errors.New("the secret store is not connected to the network service")
	}
	stored, _, err := s.storedRoutingSecrets(ctx)
	if err != nil {
		return nil, err
	}
	need := m.Routing.SecretNames()
	names := make([]string, 0, len(need))
	for n := range need {
		names = append(names, n)
	}
	slices.Sort(names)
	values := map[string]string{}
	var fromStore []string
	for _, n := range names {
		switch {
		case entered[n] != "":
			values[n] = entered[n]
			rp.Secrets = append(rp.Secrets, RoutingSecretState{Name: n, What: need[n], State: "new"})
		case stored[n]:
			fromStore = append(fromStore, n)
			rp.Secrets = append(rp.Secrets, RoutingSecretState{Name: n, What: need[n], State: "stored"})
		default:
			rp.Secrets = append(rp.Secrets, RoutingSecretState{Name: n, What: need[n], State: "missing"})
			p.Problems = append(p.Problems, fmt.Sprintf("routing: %s: enter it (it is not in the secret store)", need[n]))
		}
	}
	for n := range entered {
		if _, ok := need[n]; !ok {
			p.Problems = append(p.Problems, fmt.Sprintf("routing: a secret was entered for %s, which uses no authentication", strings.TrimPrefix(n, routingSecretRoot)))
		}
	}
	if len(fromStore) > 0 {
		got, err := s.secrets.GetMany(ctx, fromStore)
		if err != nil {
			return nil, err
		}
		for k, v := range got {
			values[k] = v
		}
	}
	files := RenderFRR(m, in)
	daemonsChanged := live.DaemonsConf != files.Daemons
	p.Files = append(p.Files,
		fileChange("frr.conf", FRRConfPath, live.FRRConf, files.Conf, live.FRRConf != ""),
		fileChange("daemons", FRRDaemonsPath, live.DaemonsConf, files.Daemons, live.DaemonsConf != ""),
		fileChange("prometheus-frr-exporter", FRRExporterPath, live.Exporter, files.Exporter, live.Exporter != ""))
	for _, f := range p.Files[len(p.Files)-3:] {
		if f.Status != "unchanged" {
			p.Changed = true
		}
	}
	if !live.Active || !live.Managed || len(entered) > 0 {
		p.Changed = true
	}
	if len(p.Problems) > 0 {
		return nil, nil
	}
	conf, missing := SubstituteSecrets(files.Conf, values)
	if len(missing) > 0 {
		p.Problems = append(p.Problems, "routing: secrets missing for "+strings.Join(missing, ", "))
		return nil, nil
	}
	chk, err := s.agent.RoutingCheck(ctx, agentapi.RoutingCheckRequest{FRRConf: conf})
	if err != nil {
		return nil, err
	}
	rp.Checked, rp.SyntaxOK = chk.Checked, chk.SyntaxOK
	if chk.Issues != nil {
		rp.Issues = chk.Issues
	}
	if chk.Checked && !chk.SyntaxOK {
		for _, i := range chk.Issues {
			p.Problems = append(p.Problems, fmt.Sprintf("routing: FRR rejects line %d of frr.conf: %s", i.Line, i.Text))
		}
		if len(chk.Issues) == 0 {
			p.Problems = append(p.Problems, "routing: FRR rejects the configuration: "+chk.Output)
		}
		return nil, nil
	}
	var transits []string
	for _, t := range m.Routing.Transits {
		transits = append(transits, t.Interface)
	}
	if chk.Delta.Computed {
		rp.DeltaComputed = true
		rp.Delta = ReloadDelta{Add: chk.Delta.Add, Delete: chk.Delta.Delete}
		rp.Impact = ClassifyDelta(rp.Delta, transits)
		if len(rp.Delta.Add)+len(rp.Delta.Delete) > 0 {
			p.Changed = true
		}
	}
	if live.Active && daemonsChanged {
		rp.Restart = true
		rp.Impact = append([]RoutingImpact{{Class: ImpactProcess, Target: "FRR", Text: "FRR restarts to start or stop a protocol daemon; every session re-establishes", Lines: []string{}}}, rp.Impact...)
	}
	if !live.Active {
		rp.Impact = append(rp.Impact, RoutingImpact{Class: ImpactProcess, Target: "FRR", Text: "FRR starts with this configuration", Lines: []string{}})
	}
	p.Warnings = append(p.Warnings, routingRisks(st, old, m, admin, rp.Impact, rp.Restart)...)
	return &routingApply{
		req: &agentapi.NetRouting{Enabled: true, FRRConf: conf, Daemons: files.Daemons, Exporter: files.Exporter,
			PromTargets: files.PromTargets, Advanced: m.Routing.AdvancedLines()},
		conf: files.Conf, entered: entered, secrets: values, advanced: m.Routing.AdvancedLines(),
	}, nil
}

func (s *Service) exporterPort(ctx context.Context) int {
	if s.frrPort == nil || s.frrPort(ctx) == 0 {
		return DefaultFRRExporterPort
	}
	return s.frrPort(ctx)
}

// stagePendingSecrets stores the entered secrets as pending; stale pending
// entries from an earlier change are dropped first.
func (s *Service) stagePendingSecrets(ctx context.Context, entered map[string]string) ([]string, error) {
	if err := s.dropPendingSecrets(ctx); err != nil {
		return nil, err
	}
	var names []string
	for n, v := range entered {
		if _, err := s.secrets.Put(ctx, pendingSecretName(n), v, "Entered for a network change waiting for confirmation"); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	slices.Sort(names)
	return names, nil
}

func (s *Service) dropPendingSecrets(ctx context.Context) error {
	if s.secrets == nil {
		return nil
	}
	_, pending, err := s.storedRoutingSecrets(ctx)
	if err != nil {
		return err
	}
	for _, n := range pending {
		if err := s.secrets.Delete(ctx, n); err != nil {
			return err
		}
	}
	return nil
}

// keepRoutingSecrets promotes a kept change's pending secrets and removes
// routing secrets the model no longer uses.
func (s *Service) keepRoutingSecrets(ctx context.Context, m Model, names []string) error {
	if s.secrets == nil {
		return nil
	}
	need := m.Routing.SecretNames()
	for _, n := range names {
		v, err := s.secrets.Get(ctx, pendingSecretName(n))
		if errors.Is(err, secretstore.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		what := need[n]
		if what == "" {
			what = "Dynamic routing"
		}
		if _, err := s.secrets.Put(ctx, n, v, what+" (Network > Dynamic routing)"); err != nil {
			return err
		}
	}
	if err := s.dropPendingSecrets(ctx); err != nil {
		return err
	}
	stored, _, err := s.storedRoutingSecrets(ctx)
	if err != nil {
		return err
	}
	for n := range stored {
		if _, ok := need[n]; !ok {
			if err := s.secrets.Delete(ctx, n); err != nil {
				return err
			}
		}
	}
	return nil
}

// saveRoutingConf records the kept frr.conf render (the drift baseline).
func (s *Service) saveRoutingConf(ctx context.Context, conf string) error {
	v, _ := json.Marshal(conf) // app_settings holds JSON
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, routingConfSetting, string(v))
	return err
}

// RoutingConf returns the frr.conf EasyIMS last applied and kept, with
// placeholders ("" if none).
func (s *Service) RoutingConf(ctx context.Context) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, routingConfSetting).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var conf string
	err = json.Unmarshal([]byte(v), &conf)
	return conf, err
}

func routingService(st agentapi.NetRoutingState) RoutingService {
	d := st.Daemons
	if d == nil {
		d = []string{}
	}
	return RoutingService{Installed: st.Installed, Enabled: st.Enabled, Active: st.Active, Managed: st.Managed, Daemons: d, ExporterActive: st.ExporterActive}
}
