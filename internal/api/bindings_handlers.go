package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/network"
)

// Service addresses: which host address every IMS component listens on,
// edited on the Network page and applied as a change that is rolled back
// unless confirmed (ADR-0011, ADR-0010).

// BindingsState is the service-address editor's data.
type BindingsState struct {
	Slots []ims.BindingSlot `json:"slots"`
	Hosts []ims.BindingHost `json:"hosts"`
	// Issues are the address problems (errors block saving) and warnings.
	Issues []ims.BindingIssue `json:"issues"`
	// SiteProblems are the saved site's other problems: applying needs
	// them fixed (in IMS setup or PSTN).
	SiteProblems []string `json:"site_problems"`
	Deployed     bool     `json:"deployed"`
	// Unapplied are saved addresses that differ from the ones in force.
	Unapplied []ims.BindingDiff `json:"unapplied"`
	// Tx is the last service-address change.
	Tx             *ims.AddressTx `json:"tx,omitempty" required:"false"`
	BrowserAddress string         `json:"browser_address" doc:"The host address this browser connected to"`
	// Network is what the service-bindings diagram draws around the
	// addresses: UE pools, routing protocols and what they announce.
	Network BindingsNetwork `json:"network"`
}

// BindingsNetwork is the host's routing context for the service diagram.
type BindingsNetwork struct {
	UEPools []string `json:"ue_pools" doc:"Declared UE address pools"`
	OSPF    bool     `json:"ospf"`
	// OSPFAreas are the areas of the transit links.
	OSPFAreas  []string         `json:"ospf_areas"`
	BGP        bool             `json:"bgp"`
	BGPASN     uint32           `json:"bgp_asn,omitempty" required:"false"`
	BGPPeers   []string         `json:"bgp_peers" doc:"BGP neighbors, as address (AS number)"`
	Transits   []string         `json:"transits" doc:"Interfaces that speak a routing protocol"`
	Advertised []BindingsAdvert `json:"advertised" doc:"Prefixes this host announces"`
}

// BindingsAdvert is one prefix announced by a routing protocol.
type BindingsAdvert struct {
	Prefix    string   `json:"prefix"`
	Interface string   `json:"interface,omitempty" required:"false"`
	Via       []string `json:"via"`
}

// bindingsNetwork reads the routing context; a failure leaves it empty,
// the diagram then shows addresses only.
func (s *Server) bindingsNetwork(ctx context.Context) BindingsNetwork {
	out := BindingsNetwork{UEPools: []string{}, OSPFAreas: []string{}, BGPPeers: []string{}, Transits: []string{}, Advertised: []BindingsAdvert{}}
	if s.d.Network == nil {
		return out
	}
	m, err := s.d.Network.Current(ctx)
	if err != nil {
		return out
	}
	out.UEPools = m.UEPools()
	r := m.Routing
	if r == nil {
		return out
	}
	out.OSPF, out.BGP = r.OSPF != nil, r.BGP != nil
	for _, t := range r.Transits {
		out.Transits = append(out.Transits, t.Interface)
		if t.OSPF != nil && !slices.Contains(out.OSPFAreas, t.OSPF.Area) {
			out.OSPFAreas = append(out.OSPFAreas, t.OSPF.Area)
		}
	}
	if r.BGP != nil {
		out.BGPASN = r.BGP.ASN
		for _, n := range r.BGP.Neighbors {
			out.BGPPeers = append(out.BGPPeers, fmt.Sprintf("%s (AS%d)", n.Address, n.RemoteASN))
		}
	}
	for _, a := range r.Advertise {
		out.Advertised = append(out.Advertised, BindingsAdvert{Prefix: a.Prefix, Interface: a.Interface, Via: append([]string{}, a.Via...)})
	}
	return out
}

type bindingsBody struct {
	Body struct {
		Changes []ims.BindingChange `json:"changes" maxItems:"200"`
	}
}

// bindingHosts are the host's addresses, the interfaces carrying the web
// UI's address or the browser's marked as management.
func (s *Server) bindingHosts(ctx context.Context) []ims.BindingHost {
	out := []ims.BindingHost{}
	h, err := s.d.Agent.Host(ctx)
	if err != nil {
		return out
	}
	// The kind of each interface and its default gateway come from the
	// live network; without them the addresses are still listed.
	kind, gateway := map[string]string{}, map[string]string{}
	if st, err := s.d.Agent.NetState(ctx); err == nil {
		for _, l := range st.Links {
			kind[l.Name] = l.Kind
		}
		for _, r := range st.Routes {
			if r.Table == 254 && r.Family == 4 && r.Destination == "0.0.0.0/0" && r.Gateway != "" && gateway[r.Interface] == "" {
				gateway[r.Interface] = r.Gateway
			}
		}
	}
	mgmt := map[string]bool{}
	ui, _, _ := net.SplitHostPort(s.d.Config.HTTP.Listen)
	srv := adminOf(ctx).ServerAddr
	for _, i := range h.Interfaces {
		for _, a := range i.Addresses {
			p, err := netip.ParsePrefix(a)
			if err != nil {
				continue
			}
			if ad := p.Addr().Unmap().String(); (ad == ui || ad == srv) && !p.Addr().IsLoopback() {
				mgmt[i.Name] = true
			}
		}
	}
	for _, a := range hostAddresses(h) {
		out = append(out, ims.BindingHost{Interface: a.Interface, Address: a.Address, Prefix: a.Prefix, Family: a.Family, Up: a.Up, Management: mgmt[a.Interface], Kind: kind[a.Interface], Gateway: gateway[a.Interface]})
	}
	return out
}

// webUISlot is the management listener, set in the configuration file.
func (s *Server) webUISlot() *ims.BindingSlot {
	host, port, err := net.SplitHostPort(s.d.Config.HTTP.Listen)
	if err != nil {
		return nil
	}
	n, _ := strconv.Atoi(port)
	return &ims.BindingSlot{ID: "webui", Component: "EasyIMS", Purpose: "Web UI and API (administration)", Face: ims.FaceOAM, Address: host, Port: n,
		Ports: port, Proto: "tcp", Active: true, Note: "Set in /etc/easyims/easyims.yaml (http.listen); it isn't changed here."}
}

// bindingsFor builds the editor's data for a site.
func (s *Server) bindingsFor(ctx context.Context, st ims.State, site ims.Site, hosts []ims.BindingHost) BindingsState {
	eff := site
	eff.Normalize()
	slots := ims.Bindings(eff)
	if w := s.webUISlot(); w != nil {
		slots = append(slots, *w)
	}
	out := BindingsState{Slots: slots, Hosts: hosts, Issues: ims.CheckBindings(slots, hosts), SiteProblems: eff.Problems(),
		Deployed: st.Deployed, Unapplied: []ims.BindingDiff{}, BrowserAddress: adminOf(ctx).ServerAddr, Network: s.bindingsNetwork(ctx)}
	if st.Deployed {
		out.Unapplied = ims.DiffBindings(st.Live(), eff)
	}
	if tx, err := s.d.IMS.Addresses().Current(ctx); err == nil {
		out.Tx = tx
	}
	return out
}

func blocking(issues []ims.BindingIssue) []string {
	var out []string
	for _, i := range issues {
		if i.Severity == "error" {
			out = append(out, i.Message)
		}
	}
	return out
}

// newProblems are the problems after that weren't there before.
func newProblems(before, after []string) []string {
	had := map[string]bool{}
	for _, p := range before {
		had[p] = true
	}
	var out []string
	for _, p := range after {
		if !had[p] {
			out = append(out, p)
		}
	}
	return out
}

// AddressReview is what applying the saved service addresses would do,
// besides the files (POST /ims/site/preview shows those).
type AddressReview struct {
	Changes  []ims.BindingDiff    `json:"changes"`
	Firewall network.FirewallPlan `json:"firewall"`
	// Problems block applying; Warnings need acknowledging.
	Problems []string `json:"problems"`
	Warnings []string `json:"warnings"`
	// Site is the saved site the change deploys.
	Site ims.Site `json:"site"`
}

func (s *Server) addressReview(ctx context.Context) (*AddressReview, error) {
	st, err := s.d.IMS.Load(ctx)
	if err != nil {
		return nil, err
	}
	draft, live := st.Site, st.Live()
	draft.Normalize()
	live.Normalize()
	out := &AddressReview{Changes: ims.DiffBindings(live, draft), Problems: []string{}, Warnings: []string{}, Site: st.Site}
	if !st.Deployed {
		out.Problems = append(out.Problems, "The IMS core hasn't been deployed yet: deploy it from IMS setup first.")
	}
	hosts := s.bindingHosts(ctx)
	slots := ims.Bindings(draft)
	if w := s.webUISlot(); w != nil {
		slots = append(slots, *w)
	}
	for _, i := range ims.CheckBindings(slots, hosts) {
		if i.Severity == "error" {
			out.Problems = append(out.Problems, i.Message)
		}
	}
	out.Problems = append(out.Problems, draft.Problems()...)
	admin := adminOf(ctx)
	plan, err := s.d.Network.PlanServices(ctx, ims.FirewallBindings(live), ims.FirewallBindings(draft), admin)
	if err != nil {
		return nil, err
	}
	out.Firewall = *plan
	out.Warnings = append(out.Warnings, plan.Warnings...)
	if sa, err := netip.ParseAddr(admin.ServerAddr); err == nil && !sa.IsLoopback() {
		sa = sa.Unmap()
		for _, c := range out.Changes {
			if strings.Contains(c.From, sa.String()) || strings.Contains(c.To, sa.String()) {
				out.Warnings = append(out.Warnings, fmt.Sprintf("This page is reached on %s, an address this change moves services on or off (%s). The web UI keeps its address, but if this page stops responding the change is rolled back by itself when the confirmation window ends.", sa, c.Purpose))
				break
			}
		}
	}
	for _, c := range out.Changes {
		if c.Slot == "pcscf" {
			out.Warnings = append(out.Warnings, "Phones learn the P-CSCF address from your packet core: change the SMF/PGW P-CSCF address list too, or phones keep using the old one.")
		}
		if strings.HasPrefix(c.Slot, "trunk:") {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: the carrier must allow-list the new trunk address before calls work.", c.Purpose))
		}
	}
	if len(out.Changes) == 0 {
		out.Problems = append(out.Problems, "The saved service addresses are the ones in force: nothing to apply.")
	}
	return out, nil
}

func (s *Server) addrErr(err error) error {
	switch {
	case errors.Is(err, network.ErrOtherChangePending):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, ims.ErrTxNotPending):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, ims.ErrBindingNotEditable):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return s.imsErr(err)
}

type addrTxPath struct {
	ID string `path:"id" pattern:"^[0-9]{8}t[0-9]{6}-[0-9a-f]{6}$"`
}

func (s *Server) registerBindings() {
	tags := []string{"ims"}
	prov := s.d.IMS

	huma.Register(s.api, huma.Operation{OperationID: "getBindings", Method: http.MethodGet, Path: "/ims/bindings",
		Summary: "Service addresses: the host address each IMS component listens on, the host's addresses and the last change", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body BindingsState }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := prov.Load(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body BindingsState }{Body: s.bindingsFor(ctx, st, st.Site, s.bindingHosts(ctx))}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "checkBindings", Method: http.MethodPost, Path: "/ims/bindings/check",
		Summary: "Check service-address changes against the saved site without saving them", Tags: tags},
		func(ctx context.Context, in *bindingsBody) (*struct{ Body BindingsState }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := prov.Load(ctx)
			if err != nil {
				return nil, err
			}
			site, err := ims.ApplyBindings(st.Site, in.Body.Changes)
			if err != nil {
				return nil, s.addrErr(err)
			}
			return &struct{ Body BindingsState }{Body: s.bindingsFor(ctx, st, site, s.bindingHosts(ctx))}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "saveBindings", Method: http.MethodPut, Path: "/ims/bindings",
		Summary: "Save service-address changes to the site draft (never deploys); refused when an address is invalid, not on this host or clashes", Tags: tags},
		func(ctx context.Context, in *bindingsBody) (*struct{ Body BindingsState }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			st, err := prov.Load(ctx)
			if err != nil {
				return nil, err
			}
			site, err := ims.ApplyBindings(st.Site, in.Body.Changes)
			if err != nil {
				return nil, s.addrErr(err)
			}
			hosts := s.bindingHosts(ctx)
			check := s.bindingsFor(ctx, st, site, hosts)
			before := st.Site
			before.Normalize()
			after := site
			after.Normalize()
			if p := append(blocking(check.Issues), newProblems(before.Problems(), after.Problems())...); len(p) > 0 {
				s.auditWrite(ctx, audit.Entry{Action: "ims.addresses.save", TargetType: "ims", Result: audit.ResultFailure, Error: strings.Join(p, "; ")})
				return nil, huma.Error422UnprocessableEntity("the service addresses were not saved: " + strings.Join(p, "; "))
			}
			if err := prov.SaveDraft(ctx, site); err != nil {
				return nil, s.addrErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "ims.addresses.save", TargetType: "ims", Result: audit.ResultSuccess,
				Details: map[string]any{"changes": ims.DiffBindings(before, after)}})
			st, err = prov.Load(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body BindingsState }{Body: s.bindingsFor(ctx, st, st.Site, hosts)}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "reviewBindings", Method: http.MethodPost, Path: "/ims/bindings/review",
		Summary: "What applying the saved service addresses changes: addresses, firewall rules opened and closed, and risks (no side effects)", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body AddressReview }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			r, err := s.addressReview(ctx)
			if err != nil {
				return nil, s.addrErr(err)
			}
			return &struct{ Body AddressReview }{Body: *r}, nil
		})

	type applyIn struct {
		Body struct {
			Overwrite   []string `json:"overwrite,omitempty" required:"false" doc:"Files where the new configuration replaces your conflicting edits"`
			Acknowledge bool     `json:"acknowledge" required:"false" doc:"The review's warnings were shown and accepted"`
			TimeoutSec  int      `json:"timeout_sec" required:"false" minimum:"30" maximum:"900" default:"180" doc:"Seconds to confirm before the change is rolled back"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "applyBindings", Method: http.MethodPost, Path: "/ims/bindings/apply",
		Summary: "Deploy the saved service addresses with their firewall rules; rolled back unless confirmed before the deadline", Tags: tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *applyIn) (*struct{ Body ims.AddressTx }, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			r, err := s.addressReview(ctx)
			if err != nil {
				return nil, s.addrErr(err)
			}
			if len(r.Problems) > 0 {
				return nil, huma.Error422UnprocessableEntity("fix these first: " + strings.Join(r.Problems, "; "))
			}
			if len(r.Warnings) > 0 && !in.Body.Acknowledge {
				return nil, huma.Error409Conflict("the change has risks that must be acknowledged: " + strings.Join(r.Warnings, "; "))
			}
			var parts []string
			for _, c := range r.Changes {
				parts = append(parts, fmt.Sprintf("%s: %s → %s", c.Purpose, c.From, c.To))
			}
			tx, err := prov.Addresses().Apply(ctx, ims.AddressApplyRequest{Overwrite: in.Body.Overwrite, TimeoutSec: in.Body.TimeoutSec,
				Actor: audit.Actor{Type: "user", ID: p.UserID, Name: p.Username, IP: clientIP(ctx)}, Summary: strings.Join(parts, "; "), Changes: r.Changes})
			if err != nil {
				return nil, s.addrErr(err)
			}
			return &struct{ Body ims.AddressTx }{Body: *tx}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getBindingsTx", Method: http.MethodGet, Path: "/ims/bindings/tx",
		Summary: "The last service-address change and its confirmation state", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body BindingsTx }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			tx, err := prov.Addresses().Current(ctx)
			if err != nil {
				return nil, err
			}
			return &struct{ Body BindingsTx }{Body: BindingsTx{Tx: tx}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "confirmBindingsTx", Method: http.MethodPost, Path: "/ims/bindings/tx/{id}/confirm",
		Summary: "Keep a pending service-address change", Tags: tags},
		func(ctx context.Context, in *addrTxPath) (*struct{ Body ims.AddressTx }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			tx, err := prov.Addresses().Confirm(ctx, in.ID, actorOf(ctx))
			if err != nil {
				return nil, s.addrErr(err)
			}
			return &struct{ Body ims.AddressTx }{Body: *tx}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "revertBindingsTx", Method: http.MethodPost, Path: "/ims/bindings/tx/{id}/revert",
		Summary: "Roll a pending service-address change back now", Tags: tags},
		func(ctx context.Context, in *addrTxPath) (*struct{ Body ims.AddressTx }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			tx, err := prov.Addresses().Revert(ctx, in.ID, actorOf(ctx))
			if err != nil {
				return nil, s.addrErr(err)
			}
			return &struct{ Body ims.AddressTx }{Body: *tx}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "listSiteVersions", Method: http.MethodGet, Path: "/ims/versions",
		Summary: "Deployed-configuration history: every IMS or PSTN deployment, service-address change and rollback, newest first", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []ims.SiteVersionMeta }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			v, err := prov.Versions(ctx, 0)
			if err != nil {
				return nil, err
			}
			return &struct{ Body []ims.SiteVersionMeta }{Body: v}, nil
		})
}

// BindingsTx wraps the last change, which may be absent.
type BindingsTx struct {
	Tx *ims.AddressTx `json:"tx,omitempty" required:"false"`
}
