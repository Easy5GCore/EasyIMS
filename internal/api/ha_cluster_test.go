package api

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hanode"

	"github.com/paulmataruso/easyims/internal/cluster"
	"github.com/paulmataruso/easyims/internal/corelink"
)

func tp(b bool) *bool { return &b }

func testNode() hanode.Node {
	return hanode.Node{ID: "a", Hostname: "ims-a", Management: netip.MustParseAddr("192.0.2.10"), Transit: netip.MustParseAddr("198.51.100.10"),
		Loopback: netip.MustParseAddr("203.0.113.10"), Link: netip.MustParseAddr("192.0.2.1"),
		Peer: hanode.Peer{ID: "b", Hostname: "ims-b", Management: netip.MustParseAddr("192.0.2.11"), Transit: netip.MustParseAddr("198.51.100.11"),
			Loopback: netip.MustParseAddr("203.0.113.11"), Link: netip.MustParseAddr("192.0.2.2")}}
}

func testPair(hb, repl bool, roleB string) *corelink.Pair {
	return &corelink.Pair{Node: "a", Service: []string{"203.0.113.50"},
		Health: &corelink.PairHealth{LinkUp: tp(true), HeartbeatUp: tp(hb), ReplicationOK: tp(repl)},
		Nodes: []corelink.PairNode{
			{ID: "b", Hostname: "ims-b", Role: roleB, Management: "192.0.2.11", BGPAddress: "203.0.113.11", Version: "1.2.3"},
			{ID: "a", Hostname: "ims-a", Role: "active", Management: "192.0.2.10", BGPAddress: "203.0.113.10", Version: "1.2.4", Holds: tp(true)},
		}}
}

func TestBuildLocalIMSPair(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	seen := now.Add(-time.Second)
	p := buildLocalIMS(localIMS{Pair: testPair(true, true, "standby"), Paired: true, Node: testNode(), PeerSeen: seen, Now: now})
	if p.State != "ok" || !p.Paired || p.Active != "a" || p.Source != "local" || p.Name != "ims-a" || p.Product != "EasyIMS" {
		t.Fatalf("pair: %+v", p)
	}
	if len(p.Nodes) != 2 || p.Nodes[0].ID != "a" || p.Nodes[0].Transit != "198.51.100.10" || p.Nodes[0].Link != "192.0.2.1" || p.Nodes[1].Link != "192.0.2.2" {
		t.Fatalf("nodes: %+v", p.Nodes)
	}
	if !*p.Nodes[0].Answering || !*p.Nodes[1].Answering || p.Nodes[1].LastHeard == nil || !p.Nodes[1].LastHeard.Equal(seen) {
		t.Fatalf("answering: %+v", p.Nodes)
	}
	if len(p.Floating) != 1 || p.Floating[0].Purpose != "ims" || p.Floating[0].Holder != "a" || p.Health.LastPulse == nil {
		t.Fatalf("floating/health: %+v %+v", p.Floating, p.Health)
	}
	d := buildLocalIMS(localIMS{Pair: testPair(false, true, ""), Paired: true, Node: testNode(), Now: now})
	if d.State != "degraded" || !d.Degraded || d.Nodes[1].Role != "unknown" || *d.Nodes[1].Answering {
		t.Fatalf("degraded: %+v", d)
	}
	if r := buildLocalIMS(localIMS{Pair: testPair(true, false, "standby"), Paired: true, Node: testNode(), Now: now}); r.State != "degraded" {
		t.Fatalf("replication: %+v", r)
	}
	if u := buildLocalIMS(localIMS{Paired: true, Node: testNode(), Now: now}); u.State != "unknown" || len(u.Nodes) != 2 {
		t.Fatalf("no status: %+v", u)
	}
}

func TestBuildLocalIMSSingle(t *testing.T) {
	p := buildLocalIMS(localIMS{Hostname: "ims-a", Now: time.Now()})
	if p.Paired || p.Active != "a" || p.State != "ok" || len(p.Nodes) != 1 || p.Nodes[0].Role != "single" || p.Floating == nil {
		t.Fatalf("single: %+v", p)
	}
}

func clusterKinds(m cluster.Model) string {
	var k []string
	for _, p := range m.Pairs {
		k = append(k, p.Kind)
	}
	return strings.Join(k, ",")
}

func TestAssembleClusterReplacesOwnPair(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	core := &cluster.Model{SchemaID: cluster.Schema, At: at, Reporter: "b", Pairs: []cluster.Pair{
		{Kind: "core", Product: "EasyOpen5GS", State: "ok", Source: "local"},
		{Kind: "ims", Product: "EasyIMS", State: "unknown", Source: "link", Name: "stale"},
		cluster.Absent("epdg", "EasyCore-ePDG"), cluster.Absent("dns", "EasyDNS")},
		BGP: []cluster.BGPSession{{From: cluster.BGPEnd{Pair: "core", Node: "b"}, To: cluster.BGPEnd{Pair: "ims", Node: "a"}, State: "Established"}}}
	own := cluster.Pair{Kind: "ims", Product: "EasyIMS", State: "ok", Source: "local", Name: "ims-a"}
	m := assembleCluster(core, "", own, time.Now())
	if len(m.BGP) != 1 || m.BGP[0].To != (cluster.BGPEnd{Pair: "ims", Node: "a"}) {
		t.Errorf("the core's BGP sessions are kept: %+v", m.BGP)
	}
	if clusterKinds(m) != "core,ims,epdg,dns" || m.Pairs[1].Name != "ims-a" || m.Reporter != "b" || !m.At.Equal(at) || m.SchemaID != cluster.Schema {
		t.Fatalf("merge: %+v", m)
	}
	if core.Pairs[1].Name != "stale" {
		t.Fatal("the core's model was changed")
	}
	// A core model without an ims pair gets it appended.
	core.Pairs = []cluster.Pair{{Kind: "core", Product: "EasyOpen5GS", State: "ok"}}
	if m := assembleCluster(core, "", own, time.Now()); clusterKinds(m) != "core,ims" {
		t.Fatalf("append: %s", clusterKinds(m))
	}
	b, _ := json.Marshal(m)
	if strings.Contains(string(b), "null") {
		t.Fatalf("null in %s", b)
	}
}

func TestAssembleClusterWithoutCore(t *testing.T) {
	own := cluster.Pair{Kind: "ims", Product: "EasyIMS", State: "ok", Source: "local"}
	own.Normalize()
	m := assembleCluster(nil, "this EasyIMS is not linked to a packet core", own, time.Now())
	if m.SchemaID != "easycore.cluster/v1" || m.Reporter != "" || clusterKinds(m) != "core,ims,epdg,dns" {
		t.Fatalf("fallback: %+v", m)
	}
	for i, want := range map[int]string{0: "EasyOpen5GS", 2: "EasyCore-ePDG", 3: "EasyDNS"} {
		p := m.Pairs[i]
		if p.Product != want || p.State != "unknown" || p.Source != "none" || p.Reason == "" {
			t.Fatalf("pair %d: %+v", i, p)
		}
	}
	b, _ := json.Marshal(m)
	if strings.Contains(string(b), "null") {
		t.Fatalf("null in %s", b)
	}
}
