package corelink

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCoreInfoDecodesCluster(t *testing.T) {
	var with CoreInfo
	js := `{"instance_id":"x","cluster":{"schema":"easycore.cluster/v1","at":"2026-01-02T03:04:05Z","reporter":"a","pairs":[{"kind":"core","product":"EasyOpen5GS","state":"ok","paired":true,"degraded":false,"floating":[],"nodes":[],"source":"local"}]}}`
	if err := json.Unmarshal([]byte(js), &with); err != nil || with.Cluster == nil || with.Cluster.Reporter != "a" || len(with.Cluster.Pairs) != 1 {
		t.Fatalf("with: %v %+v", err, with.Cluster)
	}
	var without CoreInfo
	if err := json.Unmarshal([]byte(`{"instance_id":"x"}`), &without); err != nil || without.Cluster != nil {
		t.Fatalf("without: %v %+v", err, without.Cluster)
	}
}

func TestServiceKeepsCluster(t *testing.T) {
	s := &Service{}
	if m, at := s.Cluster(); m != nil || !at.IsZero() {
		t.Fatal("nothing kept yet")
	}
	var info CoreInfo
	_ = json.Unmarshal([]byte(`{"cluster":{"schema":"easycore.cluster/v1","pairs":[]}}`), &info)
	s.KeepCluster(info.Cluster)
	if m, at := s.Cluster(); m == nil || time.Since(at) > time.Minute {
		t.Fatal("kept model not returned")
	}
}
