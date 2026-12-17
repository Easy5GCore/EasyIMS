package ims

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

type diagFake struct {
	got  agentapi.DiagRequest
	resp map[string]agentapi.DiagResult
}

func (d *diagFake) DiagPeers(_ context.Context, req agentapi.DiagRequest) (*agentapi.DiagResponse, error) {
	d.got = req
	out := &agentapi.DiagResponse{}
	for _, t := range req.Targets {
		r, ok := d.resp[t.ID]
		if !ok {
			r = agentapi.DiagResult{Level: "ok", Cause: "fine"}
		}
		r.ID = t.ID
		out.Results = append(out.Results, r)
	}
	return out, nil
}

func TestDiameterTargets(t *testing.T) {
	s := Defaults()
	s.Domain = "ims.example.net"
	s.Rx = Rx{Enabled: true, PeerFQDN: "pcrf.epc.example.net", PeerIP: "10.100.0.5", Port: 3870}
	if h, p, pr := diameterTarget(s, "PCRF.epc.example.net"); h != "pcrf.epc.example.net" || p != 3870 || pr != "tcp" {
		t.Fatalf("%s %d %s", h, p, pr)
	}
	if _, p, _ := diameterTarget(s, "hss.ims.example.net"); p != s.HSS.DiameterPort {
		t.Fatalf("hss port %d", p)
	}
	if h, p, _ := diameterTarget(s, "other.example"); h != "other.example" || p != 3868 {
		t.Fatalf("%s %d", h, p)
	}
}

func TestDiagnosePeersWritesTheCauseNextToTheSymptom(t *testing.T) {
	s := Defaults()
	s.Domain = "ims.example.net"
	s.Rx = Rx{Enabled: true, PeerFQDN: "pcrf.epc.example.net", PeerIP: "10.100.0.5", Port: 3868}
	s.N5 = N5{Enabled: true, SCPIP: "10.100.0.6", SCPPort: 7777}
	pc := &NFHealth{Key: "pcscf", Name: "P-CSCF", Units: []UnitBrief{{Name: "kamailio-pcscf.service", Active: "active"}},
		Problems: []string{"Diameter peer pcrf.epc.example.net is Closed"}}
	// The N5 line is only added while the function itself runs, so the
	// problem above must not stop the N5 check: give it no problems.
	pc2 := &NFHealth{Key: "pcscf", Name: "P-CSCF", Units: pc.Units, Problems: []string{}}
	h := &Health{Peers: []DiameterPeer{
		{From: "P-CSCF", Peer: "pcrf.epc.example.net", State: "Closed"},
		{From: "P-CSCF", Peer: "hss.ims.example.net", State: "I_Open", Up: true},
	}}
	ag := &diagFake{resp: map[string]agentapi.DiagResult{
		"diameter:P-CSCF:pcrf.epc.example.net": {Level: "err", Cause: "reached by the default route"},
		"n5:scp":                               {Level: "err", Cause: "refused", Connect: &agentapi.DiagConnect{Result: "refused"}},
	}}
	diagnosePeers(context.Background(), ag, s, h, []*NFHealth{pc2})
	if len(ag.got.Targets) != 2 {
		t.Fatalf("up peers must not be diagnosed: %+v", ag.got.Targets)
	}
	if h.Peers[0].Diagnosis == nil || h.Peers[1].Diagnosis != nil {
		t.Fatalf("diagnosis on the down peer only: %+v", h.Peers)
	}
	if len(h.HTTPPeers) != 1 || h.HTTPPeers[0].Up || h.HTTPPeers[0].Diagnosis == nil {
		t.Fatalf("%+v", h.HTTPPeers)
	}
	if len(pc2.Problems) != 1 || !strings.Contains(pc2.Problems[0], "N5 SCP 10.100.0.6:7777") {
		t.Fatalf("%v", pc2.Problems)
	}
	// The peer's own problem line carries the cause.
	h.Peers[0].Diagnosis = nil
	diagnosePeers(context.Background(), ag, s, h, []*NFHealth{pc})
	if pc.Problems[0] != "Diameter peer pcrf.epc.example.net is Closed: reached by the default route" {
		t.Fatalf("%q", pc.Problems[0])
	}
	// An agent without the endpoint leaves the symptoms alone.
	diagnosePeers(context.Background(), struct{}{}, s, h, []*NFHealth{pc})
}

func TestEPDGCauses(t *testing.T) {
	def := &agentapi.DiagRoute{Interface: "eth0", Gateway: "192.0.2.1", Source: "default", ViaMgmt: true}
	d := epdgCause(&IKEPing{Address: "10.100.0.9:500", Result: "unreachable"}, def)
	if !strings.Contains(d.Cause, "nothing listens on UDP 500") || !strings.Contains(d.Cause, "management") {
		t.Fatal(d.Cause)
	}
	d = epdgCause(&IKEPing{Address: "10.100.0.9:500", Result: "no_answer"}, nil)
	if !strings.Contains(d.Cause, "No answer") || !strings.Contains(d.Cause, "firewall") {
		t.Fatal(d.Cause)
	}
	d = epdgCause(&IKEPing{Address: "10.100.0.9:500", Result: "no_route"}, &agentapi.DiagRoute{Error: "Network is unreachable"})
	if !strings.HasPrefix(d.Cause, "No route") {
		t.Fatal(d.Cause)
	}
}

func TestEPDGSummaryDistinguishes(t *testing.T) {
	mk := func(res string) *EPDGProbeResult { return &EPDGProbeResult{IKE: []IKEPing{{Result: res}}} }
	for res, want := range map[string]string{"unreachable": "nothing listens on UDP 500", "no_route": "No route", "no_answer": "No answer on UDP 500"} {
		_, sum := summarizeProbe(mk(res))
		if !strings.Contains(sum, want) {
			t.Errorf("%s: %s", res, sum)
		}
	}
}

func TestIsNoRoute(t *testing.T) {
	if !isNoRoute(syscall.ENETUNREACH) || !isNoRoute(errors.Join(errors.New("x"), syscall.EHOSTUNREACH)) || isNoRoute(syscall.ECONNREFUSED) {
		t.Fatal("isNoRoute")
	}
}
