package api

import (
	"context"
	"net/http"
	"net/netip"
	"sort"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/network"
)

// The IMS setup wizard's Addressing card: from one subnet (L3) or an
// interface's subnet (L2), suggest every service's address and check what
// is already there. It edits the site it is sent and returns it; nothing
// is saved or configured on the host.

type addrPlanBody struct {
	Body struct {
		Site ims.Site `json:"site" doc:"The wizard's site, as edited so far"`
		Mode string   `json:"mode" enum:"l3,l2"`
		// Subnet: l3, the subnet reserved for the service /32s; l2, the
		// interface's subnet (blank: the interface's own).
		Subnet    string `json:"subnet,omitempty" required:"false" maxLength:"43"`
		Interface string `json:"interface,omitempty" required:"false" maxLength:"15" doc:"l2: the interface the services share"`
		// Start is required: the first address handed out. Never .1, the
		// network or broadcast address or the gateway.
		Start  string `json:"start" required:"false" maxLength:"45" doc:"The address to start handing out from (required; never the subnet's .1, its network or broadcast address, or the gateway). Services that already have an address in the subnet keep it"`
		Assign bool   `json:"assign" doc:"Fill the services that have no address in the subnet; false only checks"`
		Probe  bool   `json:"probe" doc:"l2: ask the host which candidate addresses answer ARP (read-only; needs config.write)"`
	}
}

// AddrPlanResult is the plan plus what the host told us.
type AddrPlanResult struct {
	ims.AddrPlan
	Interface string `json:"interface,omitempty" required:"false"`
	Gateway   string `json:"gateway,omitempty" required:"false"`
	// Probed lists the addresses that answered; ProbeNote says why no probe ran.
	Probed    []string `json:"probed"`
	ProbeNote string   `json:"probe_note,omitempty" required:"false"`
	UEPools   []string `json:"ue_pools"`
}

func (s *Server) planAddresses(ctx context.Context, in *addrPlanBody) (*AddrPlanResult, error) {
	b := in.Body
	hosts := s.bindingHosts(ctx)
	in2 := ims.AddrPlanInput{Site: b.Site, Mode: b.Mode, Hosts: hosts, Assign: b.Assign}
	out := &AddrPlanResult{Probed: []string{}, UEPools: []string{}}
	if s.d.Network != nil {
		if pools, err := s.d.Network.UEPools(ctx); err == nil {
			for _, p := range pools {
				if pp, err := netip.ParsePrefix(p); err == nil {
					in2.UEPools = append(in2.UEPools, pp.Masked())
					out.UEPools = append(out.UEPools, p)
				}
			}
		}
	}
	if b.Subnet != "" {
		p, err := netip.ParsePrefix(b.Subnet)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("the subnet must be CIDR, such as 10.100.0.0/24")
		}
		in2.Subnet = p
	}
	if b.Mode == ims.AddrL2 {
		if b.Interface == "" {
			return nil, huma.Error422UnprocessableEntity("choose the interface the services share")
		}
		out.Interface = b.Interface
		var own []netip.Prefix
		for _, h := range hosts {
			if h.Interface == b.Interface && h.Family == "ipv4" {
				a, _ := netip.ParseAddr(h.Address)
				own = append(own, netip.PrefixFrom(a, h.Prefix))
				if h.Gateway != "" && !in2.Gateway.IsValid() {
					in2.Gateway, _ = netip.ParseAddr(h.Gateway)
				}
			}
		}
		if len(own) == 0 {
			return nil, huma.Error422UnprocessableEntity("the interface " + b.Interface + " has no IPv4 address")
		}
		if !in2.Subnet.IsValid() {
			in2.Subnet = own[0]
		} else {
			ok := false
			for _, p := range own {
				ok = ok || p.Masked() == in2.Subnet.Masked()
			}
			if !ok {
				return nil, huma.Error422UnprocessableEntity("the subnet " + in2.Subnet.String() + " is not a subnet of " + b.Interface)
			}
		}
		if in2.Gateway.IsValid() {
			out.Gateway = in2.Gateway.String()
		}
		if b.Probe {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			used, note := s.probeFree(ctx, b.Interface, in2)
			in2.Used, out.ProbeNote = used, note
			for _, a := range used {
				out.Probed = append(out.Probed, a.String())
			}
		}
	} else if !in2.Subnet.IsValid() {
		return nil, huma.Error422UnprocessableEntity("enter the subnet the service addresses are taken from, such as 10.100.0.0/24")
	}
	if st := strings.TrimSpace(b.Start); st != "" {
		a, err := netip.ParseAddr(st)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("the start address must be an IPv4 address such as 10.100.0.30")
		}
		in2.Start = a
	} else {
		return nil, huma.Error422UnprocessableEntity("enter the address to start from: a plan never starts at the first address of the subnet")
	}
	plan, err := ims.PlanAddresses(in2)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	out.AddrPlan = plan
	// Addresses the plan hands out are checked like any binding: the ones
	// still to configure are reported by the wizard, not as errors here.
	return out, nil
}

// probeFree asks the agent which of the subnet's candidate addresses
// answer. Only the next addresses that could be handed out are probed.
func (s *Server) probeFree(ctx context.Context, iface string, in ims.AddrPlanInput) ([]netip.Addr, string) {
	// Candidates: the unused addresses from the start of the subnet.
	dry := in
	dry.Assign = false
	plan, err := ims.PlanAddresses(dry)
	if err != nil {
		return nil, err.Error()
	}
	var addrs []string
	for _, f := range plan.Free {
		addrs = append(addrs, f)
		if len(addrs) == agentapi.MaxProbeAddresses {
			break
		}
	}
	if len(addrs) == 0 {
		return nil, "no free addresses to probe"
	}
	res, err := s.d.Agent.NetProbe(ctx, agentapi.NetProbeRequest{Interface: iface, Addresses: addrs})
	if err != nil {
		return nil, "the probe could not run: " + err.Error()
	}
	var out []netip.Addr
	for _, a := range res.InUse {
		if p, err := netip.ParseAddr(a); err == nil {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Less(out[j]) })
	return out, ""
}

func (s *Server) registerAddrPlan() {
	huma.Register(s.api, huma.Operation{OperationID: "planAddresses", Method: http.MethodPost, Path: "/ims/addressing/plan",
		Summary: "Suggest service addresses from one subnet (L3 /32s) or an interface's subnet (L2) and check them; saves nothing", Tags: []string{"ims"}},
		func(ctx context.Context, in *addrPlanBody) (*struct{ Body AddrPlanResult }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			r, err := s.planAddresses(ctx, in)
			if err != nil {
				return nil, err
			}
			return &struct{ Body AddrPlanResult }{Body: *r}, nil
		})
}

type hostPlanBody struct {
	Body struct {
		Addresses []network.ServiceAddr `json:"addresses" maxItems:"64" doc:"The plan's L3 service addresses (/32 each)"`
	}
}

// registerAddrPlanHost derives the host side of an L3 plan: the network model
// with the /32s on a dummy interface and announced by the routing that is
// configured. It saves and applies nothing; the Network page stages the
// returned model for review and apply (ADR-0044).
func (s *Server) registerAddrPlanHost() {
	huma.Register(s.api, huma.Operation{OperationID: "planAddressingHost", Method: http.MethodPost, Path: "/ims/addressing/host-plan",
		Summary: "Derive the network changes (dummy interface, addresses, routing announcements) an L3 addressing plan needs; saves and applies nothing", Tags: []string{"ims"}},
		func(ctx context.Context, in *hostPlanBody) (*struct{ Body network.HostPlan }, error) {
			if _, err := require(ctx, auth.PermNetworkRead); err != nil {
				return nil, err
			}
			if s.d.Network == nil {
				return nil, huma.Error503ServiceUnavailable("the network service is not available")
			}
			cur, err := s.d.Network.Current(ctx)
			if err != nil {
				return nil, netErr(err)
			}
			outside := map[string]bool{}
			for _, h := range s.bindingHosts(ctx) {
				outside[h.Address] = true
			}
			return &struct{ Body network.HostPlan }{Body: network.PlanServiceHost(cur, in.Body.Addresses, outside)}, nil
		})
}

type l2HostPlanBody struct {
	Body struct {
		Interface string                `json:"interface" maxLength:"15" doc:"The interface the services share"`
		Subnet    string                `json:"subnet" maxLength:"43" doc:"The shared subnet (CIDR); its prefix length is put on every address"`
		Addresses []network.ServiceAddr `json:"addresses" maxItems:"64" doc:"The plan's L2 service addresses"`
	}
}

// registerAddrPlanHostL2 derives the host side of an L2 plan: the model with
// the service addresses on the shared interface, carrying the subnet's
// prefix. Like the L3 one it saves and applies nothing.
func (s *Server) registerAddrPlanHostL2() {
	huma.Register(s.api, huma.Operation{OperationID: "planAddressingHostL2", Method: http.MethodPost, Path: "/ims/addressing/host-plan-l2",
		Summary: "Derive the network changes (addresses on the shared interface, with the subnet's prefix) an L2 addressing plan needs, and list the static UE pool routes; saves and applies nothing", Tags: []string{"ims"}},
		func(ctx context.Context, in *l2HostPlanBody) (*struct{ Body network.L2HostPlan }, error) {
			if _, err := require(ctx, auth.PermNetworkRead); err != nil {
				return nil, err
			}
			if s.d.Network == nil {
				return nil, huma.Error503ServiceUnavailable("the network service is not available")
			}
			p, err := netip.ParsePrefix(in.Body.Subnet)
			if err != nil || !p.Addr().Is4() {
				return nil, huma.Error422UnprocessableEntity("the subnet must be CIDR, such as 10.100.0.0/24")
			}
			cur, err := s.d.Network.Current(ctx)
			if err != nil {
				return nil, netErr(err)
			}
			outside := map[string]bool{}
			for _, h := range s.bindingHosts(ctx) {
				outside[h.Address] = true
			}
			return &struct{ Body network.L2HostPlan }{Body: network.PlanServiceHostL2(cur, in.Body.Interface, p.Bits(), in.Body.Addresses, outside)}, nil
		})
}
