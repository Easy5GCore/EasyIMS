package network

// The Dynamic routing tab's helpers: FRR's files and drift, capturing
// out-of-band changes into the Advanced snippet, and the wizard's
// suggestions.

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// ErrNoRouting means dynamic routing is not configured.
var ErrNoRouting = errors.New("dynamic routing is not configured")

// RoutingConfig is FRR's files as EasyIMS last applied them and as they
// are on the host (secrets masked in both).
type RoutingConfig struct {
	Committed    string         `json:"committed" doc:"frr.conf as EasyIMS last applied and kept it"`
	Live         string         `json:"live" doc:"/etc/frr/frr.conf on the host"`
	Daemons      string         `json:"daemons" doc:"/etc/frr/daemons on the host"`
	Exporter     string         `json:"exporter" doc:"prometheus-frr-exporter's settings on the host"`
	Drift        RoutingDrift   `json:"drift"`
	RunningDelta ReloadDelta    `json:"running_delta" doc:"What FRR runs beyond (add) or without (delete) frr.conf: changes made in vtysh and not saved"`
	Service      RoutingService `json:"service"`
}

// RoutingConfigFiles returns FRR's files and the drift, checking the
// running configuration now.
func (s *Service) RoutingConfigFiles(ctx context.Context) (*RoutingConfig, error) {
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return nil, err
	}
	committed, err := s.RoutingConf(ctx)
	if err != nil {
		return nil, err
	}
	out := &RoutingConfig{Committed: committed, Live: st.Routing.FRRConf, Daemons: st.Routing.DaemonsConf, Exporter: st.Routing.Exporter,
		RunningDelta: ReloadDelta{Add: []string{}, Delete: []string{}}, Service: routingService(st.Routing)}
	if st.Routing.Active && st.Routing.Managed {
		out.RunningDelta = s.runningDelta(ctx, st)
	}
	out.Drift = s.drift(st)
	return out, nil
}

// DriftCapture is a draft model that keeps FRR's out-of-band changes.
type DriftCapture struct {
	Model    Model    `json:"model" doc:"The saved model with the captured lines appended to the Advanced snippet"`
	Captured []string `json:"captured" doc:"Lines appended"`
	Skipped  []string `json:"skipped" doc:"Lines that can't be captured (removals, and lines EasyIMS renders itself)"`
}

// deltaToConfig turns delta lines ("ctx > ctx > line") back into FRR
// configuration blocks.
func deltaToConfig(lines []string) string {
	var b strings.Builder
	var open []string
	closeTo := func(n int) {
		for len(open) > n {
			depth := len(open) - 1
			if strings.HasPrefix(open[depth], "address-family") {
				b.WriteString(strings.Repeat(" ", depth) + "exit-address-family\n")
			} else {
				b.WriteString(strings.Repeat(" ", depth) + "exit\n")
			}
			open = open[:depth]
		}
	}
	for _, l := range lines {
		parts := strings.Split(l, DeltaSep)
		ctxs, leaf := parts[:len(parts)-1], parts[len(parts)-1]
		common := 0
		for common < len(open) && common < len(ctxs) && open[common] == ctxs[common] {
			common++
		}
		closeTo(common)
		for i := common; i < len(ctxs); i++ {
			b.WriteString(strings.Repeat(" ", i) + ctxs[i] + "\n")
			open = append(open, ctxs[i])
		}
		b.WriteString(strings.Repeat(" ", len(ctxs)) + leaf + "\n")
	}
	closeTo(0)
	return strings.TrimRight(b.String(), "\n")
}

// CaptureDrift builds a draft model with the lines FRR runs beyond
// frr.conf appended to the Advanced snippet. Nothing is applied: the
// draft goes through the normal review.
func (s *Service) CaptureDrift(ctx context.Context) (*DriftCapture, error) {
	m, err := s.saved(ctx)
	if err != nil {
		return nil, err
	}
	if m == nil || m.Routing == nil {
		return nil, ErrNoRouting
	}
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return nil, err
	}
	d := s.runningDelta(ctx, st)
	out := &DriftCapture{Model: *m, Captured: []string{}, Skipped: []string{}}
	for _, l := range d.Add {
		if strings.Contains(l, "«secret:") {
			out.Skipped = append(out.Skipped, l+" (holds a secret: enter it in the neighbor or link settings)")
			continue
		}
		out.Captured = append(out.Captured, l)
	}
	for _, l := range d.Delete {
		out.Skipped = append(out.Skipped, l+" (a removal: change the setting it comes from instead)")
	}
	if len(out.Captured) > 0 {
		r := *m.Routing
		adv := strings.TrimRight(r.Advanced, "\n")
		if adv != "" {
			adv += "\n"
		}
		r.Advanced = adv + "! Captured from FRR's running configuration\n" + deltaToConfig(out.Captured)
		out.Model.Routing = &r
	}
	return out, nil
}

// RoutingSuggestion is the wizard's defaults for a transit interface.
type RoutingSuggestion struct {
	Interface         string   `json:"interface"`
	Address           string   `json:"address,omitempty" required:"false" doc:"The interface's IPv4 address"`
	Neighbor          string   `json:"neighbor,omitempty" required:"false" doc:"The other address of a /30 or /31: the likely neighbor"`
	RouterID          string   `json:"router_id,omitempty" required:"false" doc:"Router ID candidate"`
	MTU               int      `json:"mtu,omitempty" required:"false"`
	Network           string   `json:"network" enum:"point-to-point,broadcast" doc:"OSPF link type to propose"`
	CarriesManagement string   `json:"carries_management,omitempty" required:"false" doc:"Why the interface carries management traffic, when it does"`
	Candidates        []string `json:"candidates" doc:"Interfaces that can be transits (ethernet, bond or VLAN with a static IPv4 address)"`
}

// SuggestRouting proposes wizard defaults for a transit interface (or,
// with iface empty, only the candidates).
func (s *Service) SuggestRouting(ctx context.Context, iface string, admin Admin) (*RoutingSuggestion, error) {
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return nil, err
	}
	m, _, _, err := s.current(ctx, st)
	if err != nil {
		return nil, err
	}
	out := &RoutingSuggestion{Interface: iface, Network: "broadcast", Candidates: []string{}}
	for _, f := range m.Interfaces {
		if !f.Enabled || f.DHCP4 || (f.Kind != KindEthernet && f.Kind != KindBond && f.Kind != KindVLAN) || m.MasterOf(f.Name) != "" {
			continue
		}
		for _, a := range f.Addresses {
			if p, err := netip.ParsePrefix(a); err == nil && p.Addr().Is4() {
				out.Candidates = append(out.Candidates, f.Name)
				break
			}
		}
	}
	m2 := m
	m2.Routing = &Routing{}
	out.RouterID = m2.ResolvedRouterID()
	if iface == "" {
		return out, nil
	}
	f := m.Find(iface)
	if f == nil {
		return nil, fmt.Errorf("%s is not a managed interface", iface)
	}
	out.MTU = f.MTU
	if out.MTU == 0 {
		for _, l := range st.Links {
			if l.Name == iface {
				out.MTU = l.MTU
			}
		}
	}
	for _, a := range f.Addresses {
		p, err := netip.ParsePrefix(a)
		if err != nil || !p.Addr().Is4() {
			continue
		}
		out.Address = p.String()
		switch p.Bits() {
		case 31:
			out.Network = "point-to-point"
			base := p.Masked().Addr()
			if base == p.Addr() {
				out.Neighbor = base.Next().String()
			} else {
				out.Neighbor = base.String()
			}
		case 30:
			out.Network = "point-to-point"
			first := p.Masked().Addr().Next()
			if first == p.Addr() {
				out.Neighbor = first.Next().String()
			} else {
				out.Neighbor = first.String()
			}
		}
		break
	}
	if out.RouterID == "" && out.Address != "" {
		out.RouterID = strings.Split(out.Address, "/")[0]
	}
	out.CarriesManagement = carriesManagement(m, iface, admin)
	return out, nil
}
