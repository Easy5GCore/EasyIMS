package ims

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Cause next to the symptom: for each peer that is down, the agent
// resolves its name (and says which resolver answered), looks up the route
// the host would use (interface, gateway, where the route came from, and
// whether it is the management link's default route) and tries one TCP or
// SCTP connection. The agent runs it (it is read-only, cached for 20 s and
// rate limited there); the API only picks the targets and writes the
// cause next to the peer.

// PeerDiagAgent is the agent's diagnosis endpoint; the agent client has it.
type PeerDiagAgent interface {
	DiagPeers(ctx context.Context, req agentapi.DiagRequest) (*agentapi.DiagResponse, error)
}

// HTTPPeer is a peer reached over HTTP (N5 to the SCP) as the P-CSCF sees
// it: reachable or not, from a connection test.
type HTTPPeer struct {
	From    string `json:"from"`
	Name    string `json:"name"`
	Address string `json:"address" doc:"host:port"`
	Up      bool   `json:"up" doc:"A TCP connection to it works"`
	// Diagnosis is set while it is down.
	Diagnosis *agentapi.DiagResult `json:"diagnosis,omitempty" required:"false"`
}

// diameterTarget finds where a Diameter peer listens: the configured
// address of the packet core's PCRF, the charging peers and EasyIMS's own
// functions; any other peer is its name on Diameter's default port.
func diameterTarget(s Site, peer string) (host string, port int, proto string) {
	peer = strings.ToLower(peer)
	switch {
	case s.Rx.Enabled && peer == s.Rx.PeerFQDN:
		return peer, orPort(s.Rx.Port, 3868), "tcp"
	case peer == "hss."+s.Domain:
		return peer, orPort(s.HSS.DiameterPort, 3868), "tcp"
	case peer == "icscf."+s.Domain:
		return peer, orPort(s.ICSCF.DiameterPort, 3868), "tcp"
	case peer == "scscf."+s.Domain:
		return peer, orPort(s.SCSCF.DiameterPort, 3868), "tcp"
	case peer == "pcscf."+s.Domain:
		return peer, orPort(s.PCSCF.DiameterPort, 3868), "tcp"
	}
	for _, c := range s.ChargingPeers() {
		if strings.EqualFold(c.Host, peer) {
			proto := "tcp"
			if c.Transport == "sctp" {
				proto = "sctp"
			}
			return peer, orPort(c.Port, 3868), proto
		}
	}
	return peer, 3868, "tcp"
}

func orPort(p, def int) int {
	if p > 0 {
		return p
	}
	return def
}

// diagnosePeers fills in the cause of every down Diameter peer and of the
// N5 SCP, and appends it to the function's problem line (which the
// Overview shows). It never fails the health check: without an answer the
// peers keep the symptom only.
func diagnosePeers(ctx context.Context, ag any, s Site, h *Health, fns []*NFHealth) {
	da, ok := ag.(PeerDiagAgent)
	if !ok {
		return
	}
	type want struct {
		id     string
		peer   *DiameterPeer
		http   *HTTPPeer
		target agentapi.DiagTarget
	}
	var wants []want
	for i := range h.Peers {
		p := &h.Peers[i]
		if p.Up || p.Disabled {
			continue
		}
		host, port, proto := diameterTarget(s, p.Peer)
		id := "diameter:" + p.From + ":" + p.Peer
		wants = append(wants, want{id: id, peer: p, target: agentapi.DiagTarget{ID: id, Host: host, Port: port, Proto: proto}})
	}
	// N5: the SCP the P-CSCF sends its requests to. A connection test
	// every time (the agent caches it), reported only while it fails.
	h.HTTPPeers = []HTTPPeer{}
	if s.N5.Enabled && s.N5.SCPIP != "" {
		for _, f := range fns {
			if f.Key == "pcscf" && unitsActive(f) {
				port := orPort(s.N5.SCPPort, 7777)
				hp := &HTTPPeer{From: f.Name, Name: "N5 SCP", Address: net.JoinHostPort(s.N5.SCPIP, strconv.Itoa(port))}
				id := "n5:scp"
				wants = append(wants, want{id: id, http: hp, target: agentapi.DiagTarget{ID: id, Host: s.N5.SCPIP, Port: port, Proto: "tcp"}})
			}
		}
	}
	if len(wants) == 0 {
		return
	}
	if len(wants) > 16 {
		wants = wants[:16]
	}
	req := agentapi.DiagRequest{}
	for _, w := range wants {
		req.Targets = append(req.Targets, w.target)
	}
	dctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	resp, err := da.DiagPeers(dctx, req)
	if err != nil || resp == nil {
		return
	}
	byID := map[string]*agentapi.DiagResult{}
	for i := range resp.Results {
		byID[resp.Results[i].ID] = &resp.Results[i]
	}
	for _, w := range wants {
		r := byID[w.id]
		if r == nil {
			continue
		}
		switch {
		case w.peer != nil:
			w.peer.Diagnosis = r
			for _, f := range fns {
				if f.Name != w.peer.From {
					continue
				}
				prefix := fmt.Sprintf("Diameter peer %s is %s", w.peer.Peer, w.peer.State)
				for i, pr := range f.Problems {
					if pr == prefix {
						f.Problems[i] = prefix + ": " + r.Cause
					}
				}
			}
		case w.http != nil:
			w.http.Up = r.Connect != nil && r.Connect.Result == "ok"
			if !w.http.Up {
				w.http.Diagnosis = r
				for _, f := range fns {
					if f.Name == w.http.From {
						f.Problems = append(f.Problems, fmt.Sprintf("N5 SCP %s is not reachable: %s", w.http.Address, r.Cause))
					}
				}
			}
			h.HTTPPeers = append(h.HTTPPeers, *w.http)
		}
	}
}

// diagnoseEPDG adds the route the host would use to the ePDG's address
// to a failed check, and combines it with what the IKE exchange showed
// (ICMP port unreachable, no answer, no route). The check's own result is
// cached and shared, so a copy is returned.
func diagnoseEPDG(ctx context.Context, ag any, r *EPDGProbeResult) *EPDGProbeResult {
	if r == nil || r.Status == "ok" {
		return r
	}
	out := *r
	var first *IKEPing
	for i := range out.IKE {
		if out.IKE[i].Result == "unreachable" || out.IKE[i].Result == "no_answer" || out.IKE[i].Result == "no_route" {
			first = &out.IKE[i]
			break
		}
	}
	if first == nil {
		return &out
	}
	host, _, err := net.SplitHostPort(first.Address)
	if err != nil {
		return &out
	}
	var route *agentapi.DiagRoute
	if da, ok := ag.(PeerDiagAgent); ok {
		dctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		if resp, err := da.DiagPeers(dctx, agentapi.DiagRequest{Targets: []agentapi.DiagTarget{{ID: "epdg", Host: host, Proto: "none"}}}); err == nil && len(resp.Results) == 1 {
			route = resp.Results[0].Route
		}
	}
	out.Diagnosis = epdgCause(first, route)
	return &out
}

// epdgCause says why the ePDG check got no IKE answer.
func epdgCause(p *IKEPing, rt *agentapi.DiagRoute) *agentapi.DiagResult {
	d := &agentapi.DiagResult{ID: "epdg", Route: rt, Level: "err"}
	d.Resolve = agentapi.DiagResolve{Host: p.Address, Addresses: []string{}}
	if a, err := netip.ParseAddrPort(p.Address); err == nil {
		d.Resolve.Source, d.Resolve.Addresses = "address", []string{a.Addr().String()}
	}
	where := ""
	if rt != nil && rt.Error == "" {
		where = fmt.Sprintf(" Route: via %s", rt.Interface)
		if rt.Gateway != "" {
			where += " gateway " + rt.Gateway
		}
		where += " (" + rt.Source + " route)."
		if rt.ViaMgmt {
			where += " That is the default route out of the management interface, not the service network: check the routing status (OSPF/BGP neighbors)."
			d.Level = "err"
		}
	}
	switch p.Result {
	case "unreachable":
		d.Cause = "ICMP port unreachable: the ePDG's host is up but nothing listens on UDP 500. Is the ePDG process running (a crash-looping service looks exactly like this)?" + where
	case "no_route":
		d.Cause = "No route to the ePDG's address: the network it lives on isn't reachable from this host." + where
		if rt != nil && rt.Error != "" {
			d.Cause += " (" + rt.Error + ")"
		}
	default:
		d.Cause = "No answer to IKE_SA_INIT: the ePDG's host is down, or a firewall drops UDP 500 (a host that is up with nothing listening would have answered with ICMP port unreachable)." + where
	}
	return d
}

// unitsActive is running without recording problems.
func unitsActive(f *NFHealth) bool {
	if len(f.Units) == 0 {
		return false
	}
	for _, u := range f.Units {
		if u.Active != "active" {
			return false
		}
	}
	return true
}
