package network

import (
	"context"
	"net/netip"
)

// CorePool is one UE address pool of the packet core (one of its data
// networks): DNN is the data-network name, Subnet the pool CIDR. The FRR
// import always accepts these, so EasyIMS tracks the core's pools without a
// frozen accept list.
type CorePool struct {
	DNN    string
	Subnet string
}

// SetCorePools sets where the packet core's UE pools come from (the core
// routing EasyIMS learns from its paired core). Unset: no pools are added
// and the FRR render is identical to before this hook existed.
func (s *Service) SetCorePools(f func(ctx context.Context) []CorePool) { s.corePools = f }

// CorePools are the packet core's UE pools, or nil when no source is set.
func (s *Service) CorePools(ctx context.Context) []CorePool {
	if s.corePools == nil {
		return nil
	}
	return s.corePools(ctx)
}

// corePoolPrefixes are the core's UE pools as masked prefixes, for the FRR
// renderer to always accept (FRRInput.CorePools). A pool that does not parse
// is skipped.
func (s *Service) corePoolPrefixes(ctx context.Context) []netip.Prefix {
	var out []netip.Prefix
	for _, c := range s.CorePools(ctx) {
		if p, err := netip.ParsePrefix(c.Subnet); err == nil {
			out = append(out, p.Masked())
		}
	}
	return out
}
