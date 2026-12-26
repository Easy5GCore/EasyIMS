package api

// A single EasyIMS node (no pair, still L3 and owned by EasyManager): the
// cluster view still needs its management, transit and loopback addresses
// and the service /32s it announces, so the EasyCore diagram can draw it.
// With no pair record they come from the host's network model.

import (
	"context"
	"net/netip"
	"os"
	"slices"

	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/network"
)

// singleIdent is a single node's identity as its network model says it.
type singleIdent struct {
	Management string
	Transit    string
	Loopback   string
	Service    []string
}

func firstV4(addrs []string) string {
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a); err == nil && p.Addr().Is4() {
			return p.Addr().String()
		}
	}
	return ""
}

// singleIdentOf reads a single node's identity from its network model: the
// management address is the first address of the interface with the default
// gateway, the transit address the first of the OSPF transit link, the
// loopback the update source of the BGP neighbors, and the service /32s the
// advertised service addresses (the loopback and the transit address are
// not services).
func singleIdentOf(m network.Model) singleIdent {
	var id singleIdent
	byName := map[string]network.Interface{}
	for _, f := range m.Interfaces {
		byName[f.Name] = f
	}
	r := m.Routing
	transit := map[string]bool{}
	if r != nil {
		for _, t := range r.Transits {
			transit[t.Interface] = true
			if id.Transit == "" && t.OSPF != nil {
				id.Transit = firstV4(byName[t.Interface].Addresses)
			}
		}
		if r.BGP != nil {
			for _, n := range r.BGP.Neighbors {
				if a, err := netip.ParseAddr(n.UpdateSource); err == nil && a.Is4() {
					id.Loopback = a.String()
					break
				}
			}
		}
	}
	for _, f := range m.Interfaces {
		if f.Enabled && f.Gateway4 != "" && !transit[f.Name] {
			if id.Management = firstV4(f.Addresses); id.Management != "" {
				break
			}
		}
	}
	if r != nil {
		for _, a := range r.Advertise {
			if a.Kind != network.AdvServiceAddress {
				continue
			}
			p, err := netip.ParsePrefix(a.Prefix)
			if err != nil || !p.Addr().Is4() || p.Bits() != 32 {
				continue
			}
			if s := p.Addr().String(); s != id.Loopback && s != id.Transit {
				id.Service = append(id.Service, s)
			}
		}
	}
	slices.Sort(id.Service)
	id.Service = slices.Compact(id.Service)
	return id
}

// singleIdentNow reads this host's identity now (empty without a network
// service or model).
func (s *Server) singleIdentNow(ctx context.Context) singleIdent {
	if s.d.Network == nil {
		return singleIdent{}
	}
	m, err := s.d.Network.Current(ctx)
	if err != nil {
		return singleIdent{}
	}
	return singleIdentOf(m)
}

// CoreSingle is the single node's identity for the heartbeat (status.single):
// nil on a node in a pair.
func (s *Server) CoreSingle(ctx context.Context) *corelink.Single {
	if mode, err := s.d.HA.Mode(); err == nil && mode.Paired {
		return nil
	}
	id := s.singleIdentNow(ctx)
	host, _ := os.Hostname()
	return &corelink.Single{Hostname: host, Management: id.Management, Transit: id.Transit, BGPAddress: id.Loopback, Service: id.Service}
}
