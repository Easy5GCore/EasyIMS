package corelink

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/paulmataruso/easyims/internal/version"
)

func TestHeartbeatStatusCarriesVersion(t *testing.T) {
	old := version.Version
	defer func() { version.Version = old }()
	version.Version = "1.2.3"
	st := heartbeatStatus()
	if st["version"] != "1.2.3" || st["mode"] != "subscribers_only" {
		t.Fatalf("status %v", st)
	}
}

func TestHeartbeatStatusCarriesThePair(t *testing.T) {
	s := &Service{}
	if _, ok := s.status(context.Background())["pair"]; ok {
		t.Fatal("a single node sends no pair")
	}
	s.HAPair = func(context.Context) *Pair { return nil }
	if _, ok := s.status(context.Background())["pair"]; ok {
		t.Fatal("no pair answer: no pair")
	}
	s.HAPair = func(context.Context) *Pair {
		return &Pair{Node: "a", Nodes: []PairNode{
			{ID: "a", Hostname: "ims-a", Role: "active", Management: "192.0.2.10", BGPAddress: "198.51.100.1", Version: "1.2.3"},
			{ID: "b", Hostname: "ims-b", Role: "standby", Management: "192.0.2.11", BGPAddress: "198.51.100.2"},
		}}
	}
	b, err := json.Marshal(s.status(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Pair struct {
			Node  string           `json:"node"`
			Nodes []map[string]any `json:"nodes"`
		} `json:"pair"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Pair.Node != "a" || len(got.Pair.Nodes) != 2 || got.Pair.Nodes[1]["bgp_address"] != "198.51.100.2" || got.Pair.Nodes[1]["version"] != "" || got.Pair.Nodes[0]["role"] != "active" {
		t.Fatalf("pair %s", b)
	}
}
