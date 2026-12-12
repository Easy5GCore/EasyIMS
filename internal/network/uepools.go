package network

import "context"

// UEPools are the UE address pools the operator declared: the UE pool
// routes, then the firewall's UE pools, each once, in that order.
func (m Model) UEPools() []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, r := range m.Routes {
		if r.Purpose == PurposeUEPool {
			add(r.Destination)
		}
	}
	if m.Firewall != nil {
		for _, p := range m.Firewall.UEPools {
			add(p)
		}
	}
	return out
}

// UEPools reads the declared UE pools of the network in force.
func (s *Service) UEPools(ctx context.Context) ([]string, error) {
	st, err := s.agent.NetState(ctx)
	if err != nil {
		return nil, err
	}
	m, _, _, err := s.current(ctx, st)
	if err != nil {
		return nil, err
	}
	return m.UEPools(), nil
}
