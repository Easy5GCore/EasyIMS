package corelink

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSanitisePair(t *testing.T) {
	if SanitisePair(nil) != nil {
		t.Fatal("nil in, nil out")
	}
	if SanitisePair(&Pair{Node: "c", Nodes: []PairNode{{ID: "a"}}}) != nil {
		t.Fatal("a sender other than a or b drops the report")
	}
	long := strings.Repeat("x", 200)
	yes := true
	svc := []string{"192.0.2.30", "::ffff:192.0.2.31", "not-an-address", " 198.51.100.7 "}
	for i := 0; i < 100; i++ {
		svc = append(svc, "203.0.113.1")
	}
	in := &Pair{Node: " a ", Nodes: []PairNode{
		{ID: "a", Hostname: " core-a ", Role: "active", Management: "192.0.2.10", BGPAddress: "198.51.100.1", Version: long, Holds: &yes},
		{ID: "b", Hostname: long, Role: "bogus", Management: "nope", BGPAddress: "::ffff:198.51.100.2"},
		{ID: "c", Role: "active"},
		{ID: "a", Role: "standby"},
	}, Health: &PairHealth{ReplicationFrom: "z"}, Service: svc}
	got := SanitisePair(in)
	if got == nil || got.Node != "a" || len(got.Nodes) != 2 {
		t.Fatalf("pair %+v", got)
	}
	a, b := got.Nodes[0], got.Nodes[1]
	if a.Hostname != "core-a" || a.Role != "active" || len([]rune(a.Version)) != 64 || a.Holds == nil || !*a.Holds {
		t.Errorf("node a %+v", a)
	}
	if len([]rune(b.Hostname)) != 64 || b.Role != "unknown" || b.Management != "" || b.BGPAddress != "198.51.100.2" || b.Holds != nil {
		t.Errorf("node b %+v", b)
	}
	if got.Health == nil || got.Health.ReplicationFrom != "" {
		t.Errorf("health %+v", got.Health)
	}
	if len(got.Service) != 64 || got.Service[0] != "192.0.2.30" || got.Service[1] != "192.0.2.31" || got.Service[2] != "198.51.100.7" {
		t.Errorf("service %v", got.Service)
	}
	if in.Nodes[0].Hostname != " core-a " {
		t.Error("the input was changed")
	}
}

func TestManifestPairAndStore(t *testing.T) {
	var m CoreInfo
	raw := `{"mode":"l3","pair":{"node":"b","nodes":[{"id":"a","hostname":"core-a","role":"standby","management":"192.0.2.10","bgp_address":"198.51.100.1","version":"1.0","holds":false},
	 {"id":"b","hostname":"core-b","role":"active","holds":true}],
	 "health":{"link_up":true,"heartbeat_up":true,"replication_ok":true,"replication_from":"b"},"service":["192.0.2.30"]}}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	p := SanitisePair(m.Pair)
	if p == nil || p.Node != "b" || *p.Nodes[1].Holds != true || *p.Nodes[0].Holds != false || p.Health.ReplicationFrom != "b" || len(p.Service) != 1 {
		t.Fatalf("pair %+v", p)
	}
	var old CoreInfo
	if err := json.Unmarshal([]byte(`{"mode":"l3"}`), &old); err != nil || old.Pair != nil {
		t.Fatalf("older core: %v %+v", err, old.Pair)
	}
	s := &Service{}
	if q, at := s.CorePair(); q != nil || !at.IsZero() {
		t.Fatal("nothing read yet")
	}
	s.setCorePair(p)
	if q, at := s.CorePair(); q != p || at.IsZero() {
		t.Fatal("the pair read is kept with its time")
	}
	s.setCorePair(nil)
	if q, at := s.CorePair(); q != nil || !at.IsZero() {
		t.Fatal("a manifest without a pair clears it")
	}
}
