package network

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
)

// testdata/frrjson was captured from FRR 10.5.1: "this host" (AS 65010,
// 10.199.98.20) peering over OSPF (area 0.0.0.51, HMAC), BGP and BFD with
// a neighbor (AS 65001, 10.199.98.21) that sends a default, a UE pool,
// 198.51.100.0/25 (inside a protected management range) and 198.18.0.0/24,
// plus this host's own prefix back; and a configured neighbor that doesn't
// exist (10.199.98.29).
func fx(t *testing.T, name string) json.RawMessage {
	t.Helper()
	b, err := os.ReadFile("testdata/frrjson/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseBGPNeighbors(t *testing.T) {
	ns, err := parseBGPNeighbors(fx(t, "bgp_neighbors"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 2 {
		t.Fatalf("neighbors: %+v", ns)
	}
	a, b := ns[0], ns[1]
	if a.Address != "10.199.98.21" || a.State != "Established" || a.RemoteAS != 65001 || a.Description != "core-router-a" ||
		a.Accepted != 3 || a.Sent != 1 || a.MaxPrefix != 1000 || a.BFD != "up" || a.UpMs == 0 {
		t.Errorf("established neighbor: %+v", a)
	}
	if c, err := parsePrefixCounts(fx(t, "bgp_prefix_counts")); err != nil || c != 5 {
		t.Errorf("prefix counts: %d %v", c, err)
	}
	if b.Address != "10.199.98.29" || b.State != "Active" || b.UpMs != 0 || b.Accepted != 0 || b.BFD != "" {
		t.Errorf("absent neighbor: %+v", b)
	}
	ns, err = parseBGPNeighbors(fx(t, "bgp_neighbor_pfxct"))
	if err != nil {
		t.Fatal(err)
	}
	if ns[0].State != "Idle" || !strings.Contains(ns[0].Reason, "max-prefix") {
		t.Errorf("max-prefix tripped: %+v", ns[0])
	}
	if ns, err := parseBGPNeighbors(json.RawMessage("{}")); err != nil || len(ns) != 0 {
		t.Errorf("empty: %v %v", ns, err)
	}
}

func TestParseOSPF(t *testing.T) {
	ns, err := parseOSPFNeighbors(fx(t, "ospf_neighbors"), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 1 || ns[0].RouterID != "10.199.98.21" || ns[0].State != "Full" || ns[0].Role != "Backup" || ns[0].Interface != "eth0" || ns[0].Address != "10.199.98.21" {
		t.Errorf("neighbors: %+v", ns)
	}
	is, err := parseOSPFInterfaces(fx(t, "ospf_interfaces"))
	if err != nil {
		t.Fatal(err)
	}
	if len(is) != 1 || is[0].Area != "0.0.0.51" || is[0].Auth != "key chain" || is[0].State != "DR" || is[0].Adjacent != 1 || is[0].HelloS != 10 || is[0].DeadS != 40 {
		t.Errorf("interfaces: %+v", is)
	}
	if ns, err := parseOSPFNeighbors(json.RawMessage(""), true); err != nil || len(ns) != 0 {
		t.Errorf("empty OSPFv3: %v %v", ns, err)
	}
}

func TestParseBFD(t *testing.T) {
	ps, err := parseBFDPeers(fx(t, "bfd_peers"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].Peer != "10.199.98.21" || ps[0].Status != "up" || ps[0].RxMs != 300 || ps[0].Multiplier != 3 {
		t.Errorf("bfd: %+v", ps)
	}
}

func TestParseRIB(t *testing.T) {
	rs, err := parseRIB(fx(t, "rib"))
	if err != nil {
		t.Fatal(err)
	}
	find := func(prefix, proto string) RIBRoute {
		for _, r := range rs {
			if r.Prefix == prefix && r.Protocol == proto {
				return r
			}
		}
		t.Fatalf("no %s %s", proto, prefix)
		return RIBRoute{}
	}
	if r := find("0.0.0.0/0", "bgp"); r.Explanation != "in use" || r.Distance != 20 {
		t.Errorf("default: %+v", r)
	}
	if r := find("10.45.0.0/16", "ospf"); !strings.Contains(r.Explanation, "a BGP route wins (distance 20 against 110)") {
		t.Errorf("ospf behind bgp: %+v", r)
	}
	if r := find("198.51.100.0/25", "ospf"); r.Explanation != "filtered by the import policy (not installed)" {
		t.Errorf("guarded ospf route: %+v", r)
	}
	if r := find("10.199.98.0/24", "ospf"); !strings.Contains(r.Explanation, "the connected subnet wins") {
		t.Errorf("connected wins: %+v", r)
	}
	os, err := parseOSPFRoutes(fx(t, "ospf_routes"), rs)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range os {
		switch o.Prefix {
		case "203.0.113.0/24":
			if o.Type != "external-2" || !o.Installed || o.Cost != 20 {
				t.Errorf("E2: %+v", o)
			}
		case "198.51.100.0/25":
			if o.Installed || o.Note == "" {
				t.Errorf("guarded: %+v", o)
			}
		case "10.199.98.0/24":
			if o.Type != "intra-area" || o.Installed {
				t.Errorf("intra: %+v", o)
			}
		}
	}
	if len(os) != 5 {
		t.Errorf("router entries must be left out: %d", len(os))
	}
}

func TestFilterReasons(t *testing.T) {
	conf, err := os.ReadFile("testdata/frr/ospf-and-bgp.conf")
	if err != nil {
		t.Fatal(err)
	}
	rcv, err := parseBGPRouteTable(fx(t, "bgp_received"), "receivedRoutes")
	if err != nil {
		t.Fatal(err)
	}
	acc, err := parseBGPRouteTable(fx(t, "bgp_routes"), "routes")
	if err != nil {
		t.Fatal(err)
	}
	if len(rcv) != 5 || len(acc) != 3 {
		t.Fatalf("received %d, accepted %d", len(rcv), len(acc))
	}
	if r := filterReason(string(conf), 65010, "", rcv["10.250.0.1/32"]); !strings.Contains(r, "own AS (65010) is in the path") {
		t.Errorf("loop: %s", r)
	}
	if r := filterReason(string(conf), 65010, "", rcv["198.51.100.0/25"]); !strings.Contains(r, "inside 198.51.100.0/24") {
		t.Errorf("guard: %s", r)
	}
	if r := filterReason(string(conf), 65010, "", frrBGPRoute{Network: "198.51.100.0/16", Path: "65001"}); !strings.Contains(r, "covers protected addresses") {
		t.Errorf("covering: %s", r)
	}
	// A preset that accepts only the default.
	only := RenderFRR(routingFixtures()["import-default-only"], fixtureInput()).Conf
	if r := filterReason(only, 65010, "", rcv["198.18.0.0/24"]); r != "not accepted by the import policy" {
		t.Errorf("import: %s", r)
	}
}

func TestRoutingEvents(t *testing.T) {
	s := &Service{}
	ns, _ := parseBGPNeighbors(fx(t, "bgp_neighbors"))
	st := &RoutingStatus{BGP: &BGPStatus{Neighbors: ns}}
	s.observe(context.Background(), st)
	if len(s.RoutingEvents(0)) != 0 {
		t.Error("the first poll is the baseline")
	}
	tripped, _ := parseBGPNeighbors(fx(t, "bgp_neighbor_pfxct"))
	st2 := &RoutingStatus{BGP: &BGPStatus{Neighbors: []BGPNeighbor{tripped[0], ns[1]}}}
	s.observe(context.Background(), st2)
	ev := s.RoutingEvents(0)
	if len(ev) != 1 || ev[0].Neighbor != "10.199.98.21" || ev[0].From != "Established" || ev[0].To != "Idle" || !strings.Contains(ev[0].Reason, "max-prefix") {
		t.Errorf("events: %+v", ev)
	}
}

func TestPrefixListMatch(t *testing.T) {
	l := prefixLists("ip prefix-list X seq 5 permit 10.0.0.0/8 le 24\nip prefix-list X seq 10 permit 0.0.0.0/0\nip prefix-list Y seq 5 permit 192.0.2.0/24 ge 26 le 28\n")
	for p, want := range map[string]bool{"10.1.0.0/16": true, "10.1.1.0/24": true, "10.1.1.0/25": false, "0.0.0.0/0": true, "0.0.0.0/1": false} {
		if _, ok := listMatches(l["X"], netip.MustParsePrefix(p)); ok != want {
			t.Errorf("X %s: %v", p, ok)
		}
	}
	for p, want := range map[string]bool{"192.0.2.0/24": false, "192.0.2.64/26": true, "192.0.2.16/28": true, "192.0.2.0/29": false} {
		if _, ok := listMatches(l["Y"], netip.MustParsePrefix(p)); ok != want {
			t.Errorf("Y %s: %v", p, ok)
		}
	}
}

// TestCaptureDelta: a vtysh change shows in the running delta as a line to
// delete (FRR runs it, frr.conf lacks it) and is captured as it runs; the
// EasyIMS line it replaced, a line to add, is skipped (seen live, L14).
func TestCaptureDelta(t *testing.T) {
	d := ReloadDelta{
		Add:    []string{"router bgp 65010" + DeltaSep + "neighbor 198.51.100.252 description lab-r2"},
		Delete: []string{"router bgp 65010" + DeltaSep + "no neighbor 198.51.100.252 description drift-test", "router bgp 65010" + DeltaSep + "bgp default ipv4-unicast"},
	}
	c := captureDelta(Model{}, d)
	want := []string{"router bgp 65010" + DeltaSep + "neighbor 198.51.100.252 description drift-test", "router bgp 65010" + DeltaSep + "no bgp default ipv4-unicast"}
	if !slices.Equal(c.Captured, want) {
		t.Errorf("captured %q, want %q", c.Captured, want)
	}
	if len(c.Skipped) != 1 || !strings.Contains(c.Skipped[0], "description lab-r2") {
		t.Errorf("skipped %q", c.Skipped)
	}
	if got := deltaToConfig(c.Captured); got != "router bgp 65010\n neighbor 198.51.100.252 description drift-test\n no bgp default ipv4-unicast\nexit" {
		t.Errorf("config %q", got)
	}
}
