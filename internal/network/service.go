package network

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

const modelSetting = "network.model"

// Agent is the part of the agent client the service uses.
type Agent interface {
	NetState(ctx context.Context) (*agentapi.NetState, error)
	NetApply(ctx context.Context, req agentapi.NetApplyRequest) (*agentapi.NetTx, error)
	NetCommit(ctx context.Context, id string) (*agentapi.NetTx, error)
	NetRollback(ctx context.Context, id string) (*agentapi.NetTx, error)
	NetTransactions(ctx context.Context) ([]agentapi.NetTx, error)
	RoutingCheck(ctx context.Context, req agentapi.RoutingCheckRequest) (*agentapi.RoutingCheckResponse, error)
	RoutingQuery(ctx context.Context, req agentapi.RoutingQueryRequest) (*agentapi.RoutingQueryResponse, error)
	RoutingDisable(ctx context.Context) (*agentapi.NetRoutingState, error)
}

// Services describes what EasyIMS runs, for address checks and firewall rules.
type Services struct {
	Bindings []Binding
	// CorePeers are packet-core addresses known from the IMS site (Rx/N5 peers).
	CorePeers []string
	// CarrierPeers are the PSTN carriers' addresses (resolved hosts and
	// their extra source networks).
	CarrierPeers []string
	// UIListen is host:port the web UI and API listen on now: a change that
	// moves its address is followed (listen-follow) instead of warned about.
	UIListen string
}

// Service manages the host network.
type Service struct {
	db       *sql.DB
	agent    Agent
	audit    *audit.Logger
	services func(ctx context.Context) Services
	// guard refuses a change while another kind of change waits for
	// confirmation (see SetGuard).
	guard func(ctx context.Context) error
	// history records each confirmed model (see SetHistory).
	history HistoryFunc
	// secrets holds routing keys and passwords (see SetSecrets).
	secrets *secretstore.Store
	// frrPort is prometheus-frr-exporter's port (see SetFRRExporterPort).
	frrPort func(ctx context.Context) int
	// jobs runs each change as a job (see SetJobs).
	jobs *jobs.Runner
	// rt is the routing status watcher's state.
	rt routingWatch
	// haLoad reads this host's HA identity; nil means LoadHA (tests set it).
	haLoad func() (*HA, error)
	// corePools reads the packet core's UE pools (see SetCorePools).
	corePools func(ctx context.Context) []CorePool
}

// ha is this host's HA view: nil on a single node.
func (s *Service) ha() (*HA, error) {
	if s.haLoad != nil {
		return s.haLoad()
	}
	return LoadHA()
}

// haOrNil is ha for the callers that cannot fail: every path that applies
// something has asked for the rendering before and has already failed on an
// unusable node.yaml.
func (s *Service) haOrNil() *HA {
	h, _ := s.ha()
	return h
}

// render is Render for this host (HA aware).
func (s *Service) render(m Model) ([]Rendered, error) {
	h, err := s.ha()
	if err != nil {
		return nil, err
	}
	return RenderHA(m, h), nil
}

// HistoryFunc records a confirmed model in the settings history. before is
// the model confirmed until now (nil if none was); rollbackOf is the
// version the change rolled back to (0 for an ordinary change).
type HistoryFunc func(ctx context.Context, before *Model, after Model, rollbackOf uint64, actor audit.Actor, summary string)

// SetHistory sets the recorder of confirmed models.
func (s *Service) SetHistory(f HistoryFunc) { s.history = f }

// NewService returns the network service. services reports what EasyIMS
// listens on, so a change can't silently remove an address, and so the
// firewall can be generated.
func NewService(db *sql.DB, agent Agent, al *audit.Logger, services func(ctx context.Context) Services) *Service {
	return &Service{db: db, agent: agent, audit: al, services: services}
}

func (s *Service) auto(svc Services) map[string][]string {
	return map[string][]string{"core": svc.CorePeers, "carriers": svc.CarrierPeers}
}

// State is everything the network pages show.
type State struct {
	Model    Model               `json:"model"`
	Source   string              `json:"source" enum:"easyims,netplan,live" doc:"Where the model came from"`
	Owned    bool                `json:"owned" doc:"EasyIMS has taken over the network configuration"`
	Warnings []string            `json:"warnings" doc:"Settings found in netplan that EasyIMS does not carry over"`
	Links    []agentapi.NetLink  `json:"links"`
	Routes   []agentapi.NetRoute `json:"routes"`
	Pending  *Tx                 `json:"pending,omitempty" required:"false"`
	Bindings []Binding           `json:"bindings"`
	Netplan  []string            `json:"netplan_files"`
	// Firewall state.
	FirewallActive bool          `json:"firewall_active" doc:"EasyIMS's nftables table is loaded"`
	ServiceRules   []ServiceRule `json:"service_rules" doc:"Rules generated from the services"`
	AutoCorePeers  []string      `json:"auto_core_peers" doc:"Core peers added from the IMS site"`
	Exposure       []Exposure    `json:"exposure" doc:"Every listening socket and who can reach it"`
	Ruleset        string        `json:"ruleset" doc:"The nftables ruleset in force"`
	OtherFirewalls []string      `json:"other_firewalls" doc:"Other firewall tools that are active"`
	// Dynamic routing (FRR).
	RoutingService RoutingService `json:"routing_service"`
	RoutingDrift   RoutingDrift   `json:"routing_drift"`
	// Restored is a restored backup's network configuration that differs
	// from this host's: offered as a change, never applied by itself.
	Restored *RestoredModel `json:"restored,omitempty" required:"false"`
}

// Tx is a network transaction as the UI sees it.
type Tx struct {
	ID       string `json:"id"`
	Status   string `json:"status" enum:"pending,committed,rolled_back,failed"`
	Reason   string `json:"reason,omitempty" required:"false"`
	Summary  string `json:"summary"`
	Takeover bool   `json:"takeover"`
	Created  string `json:"created"`
	Deadline string `json:"deadline"`
	Finished string `json:"finished,omitempty" required:"false"`
	// ActorName is who started the change.
	ActorName string             `json:"actor_name,omitempty" required:"false"`
	Links     []agentapi.NetLink `json:"links,omitempty" required:"false"`
	Errors    []string           `json:"errors,omitempty" required:"false"`
	// Routing is what happened to FRR: started, reloaded, restarted or stopped.
	Routing string `json:"routing,omitempty" required:"false"`
	// RoutingResidual are Advanced-snippet lines FRR didn't take as written.
	RoutingResidual []string `json:"routing_residual,omitempty" required:"false"`
	// JobID is the job that ran the change (its log has every step).
	JobID uint64 `json:"job_id,omitempty" required:"false"`
}

type txMeta struct {
	Model Model `json:"model"`
	// RollbackOf is the history version the change rolls back to.
	RollbackOf uint64 `json:"rollback_of,omitempty"`
	// Actor is who started the change.
	Actor string `json:"actor,omitempty"`
	// RoutingConf is the frr.conf rendered for the change (placeholders).
	RoutingConf string `json:"routing_conf,omitempty"`
	// Secrets are the routing secrets entered with the change (names
	// only): kept when the change is confirmed.
	Secrets []string `json:"secrets,omitempty"`
	// JobID is the job that ran the change.
	JobID uint64 `json:"job_id,omitempty"`
	// RoutingTouched is true when the change carried FRR's configuration.
	RoutingTouched bool `json:"routing_touched,omitempty"`
}

func toTx(t *agentapi.NetTx) *Tx {
	if t == nil {
		return nil
	}
	out := &Tx{ID: t.ID, Status: t.Status, Reason: t.Reason, Summary: t.Summary, Takeover: t.Takeover,
		Created: t.Created.UTC().Format("2006-01-02T15:04:05Z"), Deadline: t.Deadline.UTC().Format("2006-01-02T15:04:05Z"),
		Links: t.Links, Errors: t.Errors, Routing: t.Routing, RoutingResidual: t.RoutingResidual}
	var m struct {
		Actor string `json:"actor"`
		JobID uint64 `json:"job_id"`
	}
	if json.Unmarshal([]byte(t.Meta), &m) == nil {
		out.ActorName, out.JobID = m.Actor, m.JobID
	}
	if !t.Finished.IsZero() {
		out.Finished = t.Finished.UTC().Format("2006-01-02T15:04:05Z")
	}
	return out
}

func (s *Service) saved(ctx context.Context) (*Model, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, modelSetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m Model
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	m.Normalize()
	// On an HA node this node's own identity wins over what the replicated
	// model says (it may come from the peer).
	h, err := s.ha()
	if err != nil {
		return nil, err
	}
	if h != nil {
		m = h.identity(m)
	}
	return &m, nil
}

// Saved returns the confirmed model (nil until a change was confirmed).
func (s *Service) Saved(ctx context.Context) (*Model, error) { return s.saved(ctx) }

// Current returns the model in force: the confirmed one, or the one read
// from netplan or the running interfaces before EasyIMS managed the network.
func (s *Service) Current(ctx context.Context) (Model, error) {
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return Model{}, err
	}
	m, _, _, err := s.current(ctx, st)
	return m, err
}

func (s *Service) save(ctx context.Context, m Model) error {
	b, _ := json.Marshal(m)
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, modelSetting, string(b))
	return err
}

func liveForImport(st *agentapi.NetState) ([]LiveLink, map[string]string, map[string]string) {
	var live []LiveLink
	for _, l := range st.Links {
		ll := LiveLink{Name: l.Name, Kind: l.Kind, PermMAC: l.PermMAC, MAC: l.MAC}
		for _, a := range l.Addresses {
			if !a.Dynamic && a.Scope == "global" {
				ll.Static = append(ll.Static, a.CIDR)
			}
		}
		live = append(live, ll)
	}
	gw4, gw6 := map[string]string{}, map[string]string{}
	for _, r := range st.Routes {
		if r.Table == 254 && r.Gateway != "" && (r.Destination == "0.0.0.0/0" || r.Destination == "::/0") && r.Protocol != "ra" && r.Protocol != "dhcp" {
			if r.Family == 4 {
				gw4[r.Interface] = r.Gateway
			} else {
				gw6[r.Interface] = r.Gateway
			}
		}
	}
	return live, gw4, gw6
}

// current returns the model in force and where it came from.
func (s *Service) current(ctx context.Context, st *agentapi.NetState) (Model, string, []string, error) {
	if m, err := s.saved(ctx); err != nil {
		return Model{}, "", nil, err
	} else if m != nil {
		return *m, "easyims", []string{}, nil
	}
	live, gw4, gw6 := liveForImport(st)
	if st.Netplan != "" {
		m, warn, err := ImportNetplan(st.Netplan, live)
		if err == nil {
			if warn == nil {
				warn = []string{}
			}
			return m, "netplan", warn, nil
		}
	}
	return ImportLive(live, gw4, gw6), "live", []string{"No netplan configuration was found; the model was read from the running interfaces (DHCP settings can't be detected)."}, nil
}

// State returns the model and live state.
func (s *Service) State(ctx context.Context) (*State, error) {
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return nil, err
	}
	m, src, warn, err := s.current(ctx, st)
	if err != nil {
		return nil, err
	}
	svc := s.services(ctx)
	out := &State{Model: m, Source: src, Owned: st.Owned, Warnings: warn, Links: st.Links, Routes: st.Routes,
		Pending: toTx(st.Pending), Bindings: svc.Bindings, Netplan: st.NetplanFiles,
		FirewallActive: st.FirewallActive, AutoCorePeers: svc.CorePeers, Ruleset: st.Firewall, OtherFirewalls: st.OtherFirewalls,
		ServiceRules: []ServiceRule{}}
	if out.Netplan == nil {
		out.Netplan = []string{}
	}
	if out.AutoCorePeers == nil {
		out.AutoCorePeers = []string{}
	}
	if out.OtherFirewalls == nil {
		out.OtherFirewalls = []string{}
	}
	fw := m.Firewall
	if fw == nil {
		fw = DefaultFirewall()
	}
	out.ServiceRules = append(out.ServiceRules, ServiceRules(fw, svc.Bindings)...)
	out.ServiceRules = append(out.ServiceRules, RoutingServiceRules(m)...)
	out.RoutingService = routingService(st.Routing)
	out.RoutingDrift = s.drift(st)
	if s.secrets != nil {
		stored, pending, err := s.storedRoutingSecrets(ctx)
		if err != nil {
			return nil, err
		}
		out.Model.MarkStoredSecrets(func(n string) bool { return stored[n] })
		if st.Pending == nil && len(pending) > 0 {
			// The change they were entered for was reverted (by its timer).
			if err := s.dropPendingSecrets(ctx); err != nil {
				return nil, err
			}
		}
	}
	var ls []Listener
	for _, l := range st.Listeners {
		ls = append(ls, Listener{Proto: l.Proto, Address: l.Address, Port: l.Port, Process: l.Process})
	}
	out.Exposure = Audit(m, svc.Bindings, s.auto(svc), ls)
	out.Restored = s.restoredFor(ctx, m)
	return out, nil
}

// FileChange is one file in a preview.
type FileChange struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Status string `json:"status" enum:"added,changed,removed,unchanged"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// Preview is what applying a model would do.
type Preview struct {
	Problems []string     `json:"problems" doc:"Errors that block the change"`
	Warnings []string     `json:"warnings" doc:"Risks that need acknowledging"`
	Files    []FileChange `json:"files"`
	Plan     Plan         `json:"plan"`
	Takeover bool         `json:"takeover"`
	Changed  bool         `json:"changed"`
	// Routing is the dynamic-routing part (nil when routing is off and
	// stays off).
	Routing *RoutingPreview `json:"routing,omitempty" required:"false"`
}

// Admin identifies the browser's connection, for the lock-out check.
type Admin struct {
	ServerAddr string // the address the browser connected to
	ClientAddr string
}

// Preview validates m and shows the resulting changes.
func (s *Service) Preview(ctx context.Context, m Model, admin Admin) (*Preview, error) {
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return nil, err
	}
	entered := m.TakeSecrets()
	if err := s.pinRouterID(ctx, st, &m); err != nil {
		return nil, err
	}
	p, _, err := s.preview(ctx, st, m, admin, entered)
	return p, err
}

// pinRouterID applies Model.PinRouterID against the network in force.
func (s *Service) pinRouterID(ctx context.Context, st *agentapi.NetState, m *Model) error {
	if m.Routing == nil || m.Routing.RouterID != "" {
		return nil
	}
	old, _, _, err := s.current(ctx, st)
	if err != nil {
		return err
	}
	m.Normalize()
	m.PinRouterID(old)
	return nil
}

func (s *Service) preview(ctx context.Context, st *agentapi.NetState, m Model, admin Admin, entered map[string]string) (*Preview, *routingApply, error) {
	m.Normalize()
	old, _, _, err := s.current(ctx, st)
	if err != nil {
		return nil, nil, err
	}
	p := &Preview{Problems: m.Validate(), Warnings: []string{}, Takeover: !st.Owned, Files: []FileChange{}}
	if p.Problems == nil {
		p.Problems = []string{}
	}
	p.Warnings = append(p.Warnings, s.risks(ctx, st, old, m, admin)...)
	if len(p.Problems) > 0 {
		return p, nil, nil
	}
	files, err := s.render(m)
	if err != nil {
		return nil, nil, err
	}
	prev := map[string]string{}
	for _, f := range st.ManagedFiles {
		prev[f.Name] = f.Content
	}
	for _, f := range files {
		before, had := prev[f.Name]
		switch {
		case !had:
			p.Files = append(p.Files, FileChange{Name: f.Name, Status: "added", After: f.Content})
		case before == f.Content:
			p.Files = append(p.Files, FileChange{Name: f.Name, Status: "unchanged", Before: before, After: f.Content})
		default:
			p.Files = append(p.Files, FileChange{Name: f.Name, Status: "changed", Before: before, After: f.Content})
		}
	}
	for name, before := range prev {
		if !slices.ContainsFunc(files, func(f Rendered) bool { return f.Name == name }) {
			p.Files = append(p.Files, FileChange{Name: name, Status: "removed", Before: before})
		}
	}
	slices.SortFunc(p.Files, func(a, b FileChange) int { return strings.Compare(a.Name, b.Name) })
	for _, f := range p.Files {
		if f.Status != "unchanged" {
			p.Changed = true
		}
	}
	for i := range p.Files {
		p.Files[i].Path = NetworkDir + "/" + p.Files[i].Name
	}
	if fc := s.firewallChange(ctx, st, m); fc != nil {
		p.Files = append(p.Files, *fc)
		if fc.Status != "unchanged" {
			p.Changed = true
		}
	}
	ra, err := s.previewRouting(ctx, st, old, m, admin, entered, p)
	if err != nil {
		return nil, nil, err
	}
	p.Plan = MakePlan(old, m)
	if p.Takeover {
		p.Changed = true
	} else {
		p.Plan.Reconfigure = linksWithChangedFiles(p.Files, p.Plan.Reconfigure)
	}
	return p, ra, nil
}

// linksWithChangedFiles keeps the links whose networkd files change. A
// routing- or firewall-only change then reconfigures no interface:
// reconfiguring an untouched link gains nothing, and it can make the kernel
// lose routes FRR installed while FRR still lists them (lab-seen).
func linksWithChangedFiles(files []FileChange, links []string) []string {
	changed := map[string]bool{}
	for _, f := range files {
		if f.Status == "unchanged" || !strings.HasPrefix(f.Name, FilePrefix) {
			continue
		}
		base := strings.TrimPrefix(f.Name, FilePrefix)
		if i := strings.LastIndexByte(base, '.'); i > 0 {
			changed[base[:i]] = true
		}
	}
	out := []string{}
	for _, l := range links {
		if changed[l] {
			out = append(out, l)
		}
	}
	return out
}

// firewallRuleset is the ruleset for m, or nil when the firewall isn't managed.
func (s *Service) firewallRuleset(ctx context.Context, m Model) *string {
	if m.Firewall == nil {
		return nil
	}
	svc := s.services(ctx)
	r := RenderFirewallHA(m, svc.Bindings, s.auto(svc), s.haOrNil())
	return &r
}

func (s *Service) firewallChange(ctx context.Context, st *agentapi.NetState, m Model) *FileChange {
	r := s.firewallRuleset(ctx, m)
	if r == nil {
		return nil
	}
	fc := &FileChange{Name: "firewall.nft", Path: FirewallPath, Before: st.Firewall, After: *r}
	switch {
	case st.Firewall == *r:
		fc.Status = "unchanged"
	case st.Firewall == "":
		fc.Status = "added"
	case *r == "":
		fc.Status = "removed"
	default:
		fc.Status = "changed"
	}
	if fc.Status == "unchanged" && *r != "" && !st.FirewallActive {
		fc.Status = "changed" // the file is right but the table isn't loaded
	}
	return fc
}

// risks are the lock-out and service-binding checks.
func (s *Service) risks(ctx context.Context, st *agentapi.NetState, old, m Model, admin Admin) []string {
	var w []string
	has := func(a netip.Addr) (bool, bool) { // (assigned statically, on a DHCP link)
		for _, f := range m.Interfaces {
			if !f.Enabled {
				continue
			}
			for _, c := range f.Addresses {
				if p, err := netip.ParsePrefix(c); err == nil && p.Addr() == a {
					return true, false
				}
			}
		}
		for _, l := range st.Links {
			f := m.Find(l.Name)
			if f == nil || !f.Enabled || !(f.DHCP4 || f.DHCP6 || f.AcceptRA) {
				continue
			}
			for _, la := range l.Addresses {
				if p, err := netip.ParsePrefix(la.CIDR); err == nil && p.Addr() == a && la.Dynamic {
					return false, true
				}
			}
		}
		return false, false
	}
	if sa, err := netip.ParseAddr(admin.ServerAddr); err == nil && !sa.IsLoopback() {
		sa = sa.Unmap()
		static, dyn := has(sa)
		if !static && !dyn {
			w = append(w, fmt.Sprintf("You are connected to %s, which this change removes. Your browser will lose this page; if you can't confirm from the new address in time, the change is reverted.", sa))
		}
		if ca, err := netip.ParseAddr(admin.ClientAddr); err == nil && (static || dyn) {
			ca = ca.Unmap()
			if !reachable(m, ca) {
				w = append(w, fmt.Sprintf("After this change there is no route back to your browser (%s). If you can't confirm in time, the change is reverted.", ca))
			}
		}
	}
	if f := m.Firewall; f != nil && f.Mode != FirewallOff {
		if ca, err := netip.ParseAddr(admin.ClientAddr); err == nil && !ca.Unmap().IsLoopback() && !MgmtAllowed(f, ca.Unmap()) {
			w = append(w, fmt.Sprintf("Your browser's address (%s) is not in the management sources, so the firewall will block this page. If you can't confirm in time, the change is reverted.", ca.Unmap()))
		}
		for _, o := range st.OtherFirewalls {
			w = append(w, fmt.Sprintf("%s is active and has its own rules; packets must pass both. Disable it so EasyIMS's rules are the only ones.", o))
		}
	}
	follow := s.listenFollow(ctx, old, m)
	for _, b := range s.services(ctx).Bindings {
		a, err := netip.ParseAddr(b.Address)
		if err != nil || a.IsLoopback() || a.IsUnspecified() {
			continue
		}
		if follow != nil && b.Address == hostAddr(follow.From).String() && b.Ports == portOf(follow.From) {
			continue // the web UI moves with the change; the confirm must come in on the new address
		}
		if static, dyn := has(a); !static && !dyn {
			w = append(w, fmt.Sprintf("%s listens on %s, which this change removes; it will stop working until its address is changed.", b.UsedBy, a))
		}
	}
	for _, o := range old.Interfaces {
		if m.Find(o.Name) == nil && o.Kind == KindEthernet {
			w = append(w, fmt.Sprintf("%s will no longer be configured (it goes down at the next restart).", o.Name))
		}
	}
	return w
}

// reachable reports whether a client address is on a connected subnet or covered by a route.
func reachable(m Model, a netip.Addr) bool {
	for _, f := range m.Interfaces {
		if !f.Enabled {
			continue
		}
		if f.DHCP4 && a.Is4() || (f.DHCP6 || f.AcceptRA) && a.Is6() {
			return true // routes come from DHCP/RA
		}
		if onSubnet(f.Addresses, a) {
			return true
		}
		if a.Is4() && f.Gateway4 != "" || a.Is6() && f.Gateway6 != "" {
			return true
		}
	}
	for _, r := range m.Routes {
		if p, err := netip.ParsePrefix(r.Destination); err == nil && p.Contains(a) && (r.Table == 0 || r.Table == 254) {
			return true
		}
	}
	return false
}

// ApplyRequest applies a model.
type ApplyRequest struct {
	Model       Model
	Acknowledge bool // the warnings were shown and accepted
	TimeoutSec  int
	Admin       Admin
	Actor       audit.Actor
	// RollbackOf is the history version Model comes from, when the change
	// is a rollback.
	RollbackOf uint64
}

// ErrProblems means the model is invalid; ErrWarnings means risks weren't acknowledged.
var (
	ErrProblems = errors.New("the network configuration is not valid")
	ErrWarnings = errors.New("the change has risks that must be acknowledged")
	ErrNoChange = errors.New("nothing to change")
)

// Apply starts a network transaction. It is reverted automatically unless
// Confirm is called before its deadline.
func (s *Service) Apply(ctx context.Context, req ApplyRequest) (*Tx, *Preview, error) {
	if s.guard != nil {
		if err := s.guard(ctx); err != nil {
			return nil, nil, err
		}
	}
	// Secrets leave the model here: nothing downstream holds them.
	entered := req.Model.TakeSecrets()
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := s.pinRouterID(ctx, st, &req.Model); err != nil {
		return nil, nil, err
	}
	p, ra, err := s.preview(ctx, st, req.Model, req.Admin, entered)
	if err != nil {
		return nil, nil, err
	}
	if len(p.Problems) > 0 {
		return nil, p, ErrProblems
	}
	if len(p.Warnings) > 0 && !req.Acknowledge {
		return nil, p, ErrWarnings
	}
	if !p.Changed {
		return nil, p, ErrNoChange
	}
	req.Model.Normalize()
	files := []agentapi.NetFile{}
	rendered, err := s.render(req.Model)
	if err != nil {
		return nil, p, err
	}
	for _, f := range rendered {
		files = append(files, agentapi.NetFile{Name: f.Name, Content: f.Content})
	}
	meta := txMeta{Model: req.Model, RollbackOf: req.RollbackOf, Actor: req.Actor.Name}
	areq := agentapi.NetApplyRequest{Files: files, Delete: p.Plan.Delete, Reconfigure: p.Plan.Reconfigure,
		Takeover: p.Takeover, TimeoutSec: req.TimeoutSec, Firewall: s.firewallRuleset(ctx, req.Model)}
	if curModel, _, _, cerr := s.current(ctx, st); cerr == nil {
		areq.ListenFollow = s.listenFollow(ctx, curModel, req.Model)
	}
	if ra != nil {
		areq.Routing = ra.req
		meta.RoutingConf, meta.RoutingTouched = ra.conf, true
		if len(ra.entered) > 0 {
			if meta.Secrets, err = s.stagePendingSecrets(ctx, ra.entered); err != nil {
				return nil, p, err
			}
		}
	}
	summary := summarize(p)
	if req.RollbackOf != 0 {
		summary = fmt.Sprintf("roll back to version %d: %s", req.RollbackOf, summary)
	}
	areq.Summary = summary
	send := func(ctx context.Context, meta txMeta) (*agentapi.NetTx, error) {
		mb, _ := json.Marshal(meta)
		areq.Meta = string(mb)
		return s.agent.NetApply(ctx, areq)
	}
	var t *agentapi.NetTx
	if s.jobs != nil {
		t, meta.JobID, err = s.applyJob(ctx, req, p, ra, meta, summary, send)
	} else {
		t, err = send(ctx, meta)
	}
	if err != nil && len(meta.Secrets) > 0 {
		_ = s.dropPendingSecrets(context.WithoutCancel(ctx))
	}
	result := audit.ResultSuccess
	errText := ""
	if err != nil {
		result, errText = audit.ResultFailure, err.Error()
	}
	id := ""
	if t != nil {
		id = t.ID
	}
	details := map[string]any{"summary": summary, "takeover": p.Takeover, "warnings": p.Warnings}
	if req.RollbackOf != 0 {
		details["rollback_of"] = req.RollbackOf
	}
	if ra != nil {
		details["routing"] = map[string]any{"enabled": ra.req.Enabled, "secrets_entered": meta.Secrets}
		if t != nil {
			details["routing"].(map[string]any)["frr"] = t.Routing
		}
	}
	if meta.JobID != 0 {
		details["job_id"] = meta.JobID
	}
	_ = s.audit.Write(context.WithoutCancel(ctx), audit.Entry{Actor: req.Actor, Action: "network.apply", TargetType: "network", TargetID: id,
		Result: result, Error: errText, Details: details})
	if err != nil {
		return nil, p, err
	}
	tx := toTx(t)
	tx.JobID = meta.JobID
	return tx, p, nil
}
func summarize(p *Preview) string {
	var add, chg, del []string
	for _, f := range p.Files {
		if f.Name == "firewall.nft" {
			switch f.Status {
			case "added":
				add = append(add, "firewall")
			case "changed":
				chg = append(chg, "firewall")
			case "removed":
				del = append(del, "firewall")
			}
			continue
		}
		switch f.Status {
		case "added":
			add = append(add, f.Name)
		case "changed":
			chg = append(chg, f.Name)
		case "removed":
			del = append(del, f.Name)
		}
	}
	var parts []string
	if p.Takeover {
		parts = append(parts, "take over from netplan")
	}
	short := func(l []string) string {
		for i, n := range l {
			l[i] = strings.TrimPrefix(n, FilePrefix)
		}
		return strings.Join(l, ", ")
	}
	if len(add) > 0 {
		parts = append(parts, "add "+short(add))
	}
	if len(chg) > 0 {
		parts = append(parts, "change "+short(chg))
	}
	if len(del) > 0 {
		parts = append(parts, "remove "+short(del))
	}
	if len(parts) == 0 {
		return "no file changes"
	}
	return strings.Join(parts, "; ")
}

// Confirm keeps a pending change and makes its model the committed one.
func (s *Service) Confirm(ctx context.Context, id string, actor audit.Actor) (*Tx, error) {
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return nil, err
	}
	if st.Pending == nil || st.Pending.ID != id {
		return nil, fmt.Errorf("network change %s is not waiting for confirmation (it may have been reverted)", id)
	}
	var meta txMeta
	if err := json.Unmarshal([]byte(st.Pending.Meta), &meta); err != nil {
		return nil, fmt.Errorf("network change %s: %w", id, err)
	}
	if err := checkConfirmAddr(ctx, st.Pending.ListenFollow, st.Pending.Created, time.Now()); err != nil {
		return nil, err
	}
	before, err := s.saved(ctx)
	if err != nil {
		return nil, err
	}
	t, err := s.agent.NetCommit(ctx, id)
	result, errText := audit.ResultSuccess, ""
	if err == nil {
		err = s.save(ctx, meta.Model)
	}
	if err == nil && meta.RoutingTouched {
		// The change is kept: so are the secrets entered with it, and its
		// frr.conf becomes the drift baseline.
		if err = s.keepRoutingSecrets(ctx, meta.Model, meta.Secrets); err == nil {
			err = s.saveRoutingConf(ctx, meta.RoutingConf)
		}
	}
	if err == nil && s.history != nil {
		s.history(context.WithoutCancel(ctx), before, meta.Model, meta.RollbackOf, actor, st.Pending.Summary)
	}
	if err != nil {
		result, errText = audit.ResultFailure, err.Error()
	}
	_ = s.audit.Write(context.WithoutCancel(ctx), audit.Entry{Actor: actor, Action: "network.confirm", TargetType: "network", TargetID: id, Result: result, Error: errText})
	if err != nil {
		return nil, err
	}
	return toTx(t), nil
}

// Revert rolls a pending change back now.
func (s *Service) Revert(ctx context.Context, id string, actor audit.Actor) (*Tx, error) {
	t, err := s.agent.NetRollback(ctx, id)
	result, errText := audit.ResultSuccess, ""
	if err == nil {
		// Secrets entered for the reverted change are dropped.
		err = s.dropPendingSecrets(ctx)
	}
	if err != nil {
		result, errText = audit.ResultFailure, err.Error()
	}
	_ = s.audit.Write(context.WithoutCancel(ctx), audit.Entry{Actor: actor, Action: "network.revert", TargetType: "network", TargetID: id, Result: result, Error: errText})
	if err != nil {
		return nil, err
	}
	return toTx(t), nil
}

// Transactions lists recent changes, newest first.
func (s *Service) Transactions(ctx context.Context) ([]Tx, error) {
	ts, err := s.agent.NetTransactions(ctx)
	if err != nil {
		return nil, err
	}
	out := []Tx{}
	for i := range ts {
		out = append(out, *toTx(&ts[i]))
	}
	return out, nil
}

// RefreshFirewall reloads the EasyIMS firewall when the services it
// guards changed (for example an IMS deployment that makes DNS answer on
// a new address). The network model is unchanged, so the management and
// SSH rules stay as confirmed; the change is committed at once. It reports
// whether the ruleset changed.
func (s *Service) RefreshFirewall(ctx context.Context, actor audit.Actor) (bool, error) {
	m, err := s.saved(ctx)
	if err != nil || m == nil || m.Firewall == nil {
		return false, err
	}
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return false, err
	}
	if !st.Owned {
		return false, nil
	}
	r := s.firewallRuleset(ctx, *m)
	if r == nil || (*r == st.Firewall && st.FirewallActive) {
		return false, nil
	}
	files := []agentapi.NetFile{}
	rendered, err := s.render(*m)
	if err != nil {
		return false, err
	}
	for _, f := range rendered {
		files = append(files, agentapi.NetFile{Name: f.Name, Content: f.Content})
	}
	meta, _ := json.Marshal(txMeta{Model: *m})
	t, err := s.agent.NetApply(ctx, agentapi.NetApplyRequest{Files: files, Delete: []string{}, Reconfigure: []string{}, TimeoutSec: 60,
		Meta: string(meta), Summary: "refresh the firewall for changed services", Firewall: r})
	if err == nil {
		_, err = s.agent.NetCommit(ctx, t.ID)
		if err != nil {
			_, _ = s.agent.NetRollback(context.WithoutCancel(ctx), t.ID)
		}
	}
	result, errText, id := audit.ResultSuccess, "", ""
	if err != nil {
		result, errText = audit.ResultFailure, err.Error()
	}
	if t != nil {
		id = t.ID
	}
	_ = s.audit.Write(context.WithoutCancel(ctx), audit.Entry{Actor: actor, Action: "network.firewall_refresh", TargetType: "network", TargetID: id,
		Result: result, Error: errText})
	return err == nil, err
}

func portOf(hostport string) string {
	_, p, _ := net.SplitHostPort(hostport)
	return p
}
