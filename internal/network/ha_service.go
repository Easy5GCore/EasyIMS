package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
)

// ErrNoModel means no network configuration was ever confirmed, so there is
// nothing for a role to render.
var ErrNoModel = errors.New("no network configuration has been confirmed yet")

// RoleFiles renders what a role of an HA node needs: frr.conf for the role
// and cost (the same renderer and inputs as a deployment, so a later
// deployment's delta keeps them), and the floating addresses by persistent
// file. Secrets are substituted, so the result never leaves the controller.
func (s *Service) RoleFiles(ctx context.Context, h HA) (RoleFiles, error) {
	m, err := s.saved(ctx)
	if err != nil {
		return RoleFiles{}, err
	}
	if m == nil {
		return RoleFiles{}, ErrNoModel
	}
	out := RoleFiles{Floating: h.FloatingFiles(*m)}
	out.Links = floatingLinks(RenderHA(*m, &h), out.Floating)
	if m.Routing == nil {
		return out, nil
	}
	files := RenderFRR(*m, FRRInput{Guard: guardExtra(*m, Admin{}), ExporterPort: s.exporterPort(ctx), HA: &h, CorePools: s.corePoolPrefixes(ctx)})
	names := SecretPlaceholders(files.Conf)
	values := map[string]string{}
	if len(names) > 0 {
		if s.secrets == nil {
			return RoleFiles{}, errors.New("the secret store is not connected to the network service")
		}
		slices.Sort(names)
		if values, err = s.secrets.GetMany(ctx, names); err != nil {
			return RoleFiles{}, err
		}
	}
	conf, missing := SubstituteSecrets(files.Conf, values)
	if len(missing) > 0 {
		return RoleFiles{}, fmt.Errorf("routing secrets missing: %v", missing)
	}
	out.FRRConf = conf
	out.Daemons = files.Daemons
	return out, nil
}

// StandbyResult is what ApplyStandby did.
type StandbyResult struct {
	// Changed: files or the firewall changed and the change was kept.
	Changed bool
	// Files are the networkd files written, changed or removed.
	Files []string
	// Firewall: the ruleset was (re)loaded.
	Firewall bool
	// TxID is the agent's transaction.
	TxID string
}

// ApplyStandby puts the confirmed network model, as this node renders it
// (its own identity, the floating addresses left to the HA controller, the
// pair link), on the standby node of an HA pair, with its firewall. It never
// touches FRR (the controller applies the role's frr.conf) and writes
// nothing to the database (a standby's is a read-only replica), so it
// records no history and no audit entry. The change is kept at once when
// this node's management address is still on the host afterwards, and
// rolled back otherwise. An interface of the model that this host lacks is
// refused before anything is written.
func (s *Service) ApplyStandby(ctx context.Context) (StandbyResult, error) {
	var res StandbyResult
	h, err := s.ha()
	if err != nil {
		return res, err
	}
	if h == nil {
		return res, errors.New("not a node of a high-availability pair")
	}
	m, err := s.saved(ctx)
	if err != nil {
		return res, err
	}
	if m == nil {
		return res, ErrNoModel
	}
	return s.applyStandby(ctx, *m, h)
}

// applyStandby is ApplyStandby of the model m (this node's identity applied).
func (s *Service) applyStandby(ctx context.Context, model Model, h *HA) (StandbyResult, error) {
	var res StandbyResult
	m := &model
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return res, err
	}
	if st.Pending != nil {
		return res, fmt.Errorf("network change %s is waiting for confirmation", st.Pending.ID)
	}
	have := map[string]bool{}
	for _, l := range st.Links {
		have[l.Name] = true
	}
	var missing []string
	for _, f := range m.Interfaces {
		if f.Kind == KindEthernet && !have[f.Name] {
			missing = append(missing, f.Name)
		}
	}
	if len(missing) > 0 {
		return res, fmt.Errorf("the pair's network configuration uses interfaces this node lacks: %v (both nodes need the same interface names)", missing)
	}
	rendered := RenderHA(*m, h)
	prev := map[string]string{}
	for _, f := range st.ManagedFiles {
		prev[f.Name] = f.Content
	}
	files := make([]agentapi.NetFile, 0, len(rendered))
	changed := map[string]bool{}
	for _, f := range rendered {
		files = append(files, agentapi.NetFile{Name: f.Name, Content: f.Content})
		if before, ok := prev[f.Name]; !ok || before != f.Content {
			changed[f.Name] = true
		}
	}
	for name := range prev {
		if !slices.ContainsFunc(rendered, func(f Rendered) bool { return f.Name == name }) {
			changed[name] = true
		}
	}
	fw := s.firewallRuleset(ctx, *m)
	res.Firewall = fw != nil && (*fw != st.Firewall || (*fw != "" && !st.FirewallActive))
	if len(changed) == 0 && !res.Firewall && st.Owned {
		return res, nil
	}
	var names []FileChange
	for name := range changed {
		res.Files = append(res.Files, name)
		names = append(names, FileChange{Name: name, Status: "changed"})
	}
	slices.Sort(res.Files)
	var links []string
	for _, f := range m.Interfaces {
		links = append(links, f.Name)
	}
	reconfigure := linksWithChangedFiles(names, links)
	if !st.Owned {
		reconfigure = links
	}
	meta, _ := json.Marshal(txMeta{Model: *m, Actor: "high availability (standby rendering)"})
	t, err := s.agent.NetApply(ctx, agentapi.NetApplyRequest{Files: files, Delete: []string{}, Reconfigure: reconfigure, Takeover: !st.Owned,
		TimeoutSec: 120, Meta: string(meta), Summary: "HA standby: render the pair's network configuration", Firewall: fw})
	if err != nil {
		return res, err
	}
	res.TxID = t.ID
	ok, why := s.managementKept(ctx, h.Node.Management)
	if !ok {
		_, rerr := s.agent.NetRollback(context.WithoutCancel(ctx), t.ID)
		return res, errors.Join(fmt.Errorf("rolled back network change %s: %s", t.ID, why), rerr)
	}
	if _, err := s.agent.NetCommit(ctx, t.ID); err != nil {
		_, _ = s.agent.NetRollback(context.WithoutCancel(ctx), t.ID)
		return res, err
	}
	res.Changed = true
	return res, nil
}

// managementKept waits a little for this node's management address to be
// configured again after a network change.
func (s *Service) managementKept(ctx context.Context, mgmt netip.Addr) (bool, string) {
	why := "the management address " + mgmt.String() + " is gone from this host"
	for i := 0; i < 15; i++ {
		st, err := s.agent.NetState(ctx)
		if err == nil {
			for _, l := range st.Links {
				for _, a := range l.Addresses {
					if p, err := netip.ParsePrefix(a.CIDR); err == nil && p.Addr() == mgmt {
						return true, ""
					}
				}
			}
		} else {
			why = err.Error()
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err().Error()
		case <-time.After(time.Second):
		}
	}
	return false, why
}

// ReapplyHA applies the network model in force again for this node's place
// in a pair (adopted, joined, left): the same model, rendered for the pair
// (or for a single node), so the persistent files lose or regain the
// floating addresses, the firewall gains or loses the pair's rules and FRR
// its cost lines. The change is kept at once: the model is the one
// confirmed before, only its rendering for this node changed. It reports
// whether anything changed (false when the host network is not EasyIMS's or
// already matches).
func (s *Service) ReapplyHA(ctx context.Context, actor audit.Actor) (bool, error) {
	m, err := s.saved(ctx)
	if err != nil || m == nil {
		return false, err
	}
	tx, p, err := s.Apply(ctx, ApplyRequest{Model: *m, Acknowledge: true, TimeoutSec: 180, Actor: actor})
	if errors.Is(err, ErrNoChange) {
		return false, nil
	}
	if errors.Is(err, ErrProblems) && p != nil {
		return false, fmt.Errorf("%w: %s", err, strings.Join(p.Problems, "; "))
	}
	if err != nil {
		return false, err
	}
	if _, err := s.Confirm(ctx, tx.ID, actor); err != nil {
		return false, fmt.Errorf("keep network change %s: %w", tx.ID, err)
	}
	return true, nil
}
