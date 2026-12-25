package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
)

// Service-address changes (the IMS's bindings) change the generated
// firewall rules. These helpers let the IMS side show the rule changes
// before it applies them, snapshot the ruleset in force, and put it back
// exactly when the change is rolled back.

// RuleChange is a generated service rule a change opens or closes.
type RuleChange struct {
	Change  string `json:"change" enum:"open,close"`
	Service string `json:"service"`
	Address string `json:"address"`
	Proto   string `json:"proto"`
	Ports   string `json:"ports"`
	From    string `json:"from" doc:"Source set: mgmt, ue, core, carriers or any"`
}

// DiffServiceRules lists the service rules that are opened and closed
// when the services' bindings change from before to after.
func DiffServiceRules(f *Firewall, before, after []Binding) []RuleChange {
	if f == nil {
		f = DefaultFirewall()
	}
	key := func(r ServiceRule) string {
		return r.Service + "|" + r.Address + "|" + r.Proto + "|" + r.Ports + "|" + r.From
	}
	b, a := map[string]ServiceRule{}, map[string]ServiceRule{}
	for _, r := range ServiceRules(f, before) {
		b[key(r)] = r
	}
	for _, r := range ServiceRules(f, after) {
		a[key(r)] = r
	}
	out := []RuleChange{}
	for k, r := range b {
		if _, ok := a[k]; !ok {
			out = append(out, RuleChange{Change: "close", Service: r.Service, Address: r.Address, Proto: r.Proto, Ports: r.Ports, From: r.From})
		}
	}
	for k, r := range a {
		if _, ok := b[k]; !ok {
			out = append(out, RuleChange{Change: "open", Service: r.Service, Address: r.Address, Proto: r.Proto, Ports: r.Ports, From: r.From})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Service != out[j].Service {
			return out[i].Service < out[j].Service
		}
		return out[i].Change < out[j].Change
	})
	return out
}

// FirewallState is the EasyIMS ruleset in force, for restoring it exactly.
type FirewallState struct {
	// Managed is false when EasyIMS doesn't manage the host network or
	// its firewall; then nothing is restored.
	Managed bool   `json:"managed"`
	Ruleset string `json:"ruleset"`
	Active  bool   `json:"active"`
}

// FirewallSnapshot returns the ruleset in force.
func (s *Service) FirewallSnapshot(ctx context.Context) (FirewallState, error) {
	m, err := s.saved(ctx)
	if err != nil {
		return FirewallState{}, err
	}
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return FirewallState{}, err
	}
	if m == nil || m.Firewall == nil || !st.Owned {
		return FirewallState{}, nil
	}
	return FirewallState{Managed: true, Ruleset: st.Firewall, Active: st.FirewallActive}, nil
}

// restoreRequest is the network transaction that loads fs's ruleset
// without changing the interfaces (their files are rendered unchanged).
func restoreRequest(m Model, fs FirewallState, h *HA) agentapi.NetApplyRequest {
	files := []agentapi.NetFile{}
	for _, f := range RenderHA(m, h) {
		files = append(files, agentapi.NetFile{Name: f.Name, Content: f.Content})
	}
	meta, _ := json.Marshal(txMeta{Model: m})
	r := fs.Ruleset
	return agentapi.NetApplyRequest{Files: files, Delete: []string{}, Reconfigure: []string{}, TimeoutSec: 60,
		Meta: string(meta), Summary: "restore the firewall of the previous service addresses", Firewall: &r}
}

// RestoreFirewall puts a snapshot's ruleset back and commits it at once.
// It does nothing when the snapshot is unmanaged or already in force.
func (s *Service) RestoreFirewall(ctx context.Context, fs FirewallState, actor audit.Actor) error {
	if !fs.Managed {
		return nil
	}
	m, err := s.saved(ctx)
	if err != nil {
		return err
	}
	if m == nil {
		return errors.New("the network model is gone; the firewall can't be restored")
	}
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return err
	}
	if st.Firewall == fs.Ruleset && (st.FirewallActive || !fs.Active) {
		return nil
	}
	t, err := s.agent.NetApply(ctx, restoreRequest(*m, fs, s.haOrNil()))
	if err == nil {
		if _, err = s.agent.NetCommit(ctx, t.ID); err != nil {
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
	_ = s.audit.Write(context.WithoutCancel(ctx), audit.Entry{Actor: actor, Action: "network.firewall_restore", TargetType: "network", TargetID: id,
		Result: result, Error: errText})
	return err
}

// PendingChange returns the ID of the network change waiting for
// confirmation, or "".
func (s *Service) PendingChange(ctx context.Context) (string, error) {
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return "", err
	}
	if st.Pending == nil {
		return "", nil
	}
	return st.Pending.ID, nil
}

// ErrOtherChangePending means another change (of the network or of the
// service addresses) is waiting for confirmation; only one may be.
var ErrOtherChangePending = errors.New("another change is waiting for confirmation; keep or revert it first")

// SetGuard sets a check Apply runs first; an error refuses the change
// (another change, such as a service-address change, is waiting for
// confirmation).
func (s *Service) SetGuard(fn func(ctx context.Context) error) { s.guard = fn }

// FirewallPlan is what a change of the services does to the firewall.
type FirewallPlan struct {
	Managed bool         `json:"managed" doc:"EasyIMS generates the firewall; otherwise nothing changes in it"`
	Mode    string       `json:"mode"`
	Changes []RuleChange `json:"changes"`
	// Warnings are the management-access checks.
	Warnings []string `json:"warnings"`
}

// PlanServices shows how the firewall changes when the services' bindings
// change, with the management-access checks of a network change.
func (s *Service) PlanServices(ctx context.Context, before, after []Binding, admin Admin) (*FirewallPlan, error) {
	out := &FirewallPlan{Changes: []RuleChange{}, Warnings: []string{}}
	m, err := s.saved(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return nil, err
	}
	if m == nil || m.Firewall == nil || !st.Owned {
		out.Mode = FirewallOff
		return out, nil
	}
	f := m.Firewall
	out.Managed, out.Mode = f.Mode != FirewallOff, f.Mode
	if !out.Managed {
		return out, nil
	}
	out.Changes = DiffServiceRules(f, before, after)
	if ca, err := netip.ParseAddr(admin.ClientAddr); err == nil && !ca.Unmap().IsLoopback() && !MgmtAllowed(f, ca.Unmap()) {
		out.Warnings = append(out.Warnings, fmt.Sprintf("Your browser's address (%s) is not in the management sources, so the firewall blocks this page. If you can't confirm in time, the change is reverted.", ca.Unmap()))
	}
	if sa, err := netip.ParseAddr(admin.ServerAddr); err == nil {
		sa = sa.Unmap()
		for _, c := range out.Changes {
			if c.Change == "close" && c.Address == sa.String() && c.From == FromMgmt {
				out.Warnings = append(out.Warnings, fmt.Sprintf("The rule for %s on %s, the address this page uses, is removed.", c.Service, sa))
			}
		}
	}
	for _, c := range out.Changes {
		if c.Change == "open" && f.SSHPort > 0 && c.Ports == fmt.Sprint(f.SSHPort) && (c.Proto == "tcp" || c.Proto == "tcp+udp") {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s would take TCP port %d, the SSH port, on %s.", c.Service, f.SSHPort, c.Address))
		}
	}
	for _, o := range st.OtherFirewalls {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%s is active and has its own rules; packets must pass both.", o))
	}
	return out, nil
}
