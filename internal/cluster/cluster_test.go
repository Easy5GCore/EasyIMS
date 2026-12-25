package cluster

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAbsentNeverHasNullLists(t *testing.T) {
	b, err := json.Marshal(Absent(KindDNS, "EasyDNS"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `"floating":[]`) || !strings.Contains(s, `"nodes":[]`) || !strings.Contains(s, `"state":"absent"`) {
		t.Fatalf("got %s", s)
	}
}

func TestNormalizeSortsNodesAndFillsLists(t *testing.T) {
	p := Pair{Nodes: []Node{{ID: "b"}, {ID: "a"}}}
	p.Normalize()
	if p.Nodes[0].ID != "a" || p.Floating == nil {
		t.Fatalf("got %+v", p)
	}
	var e Pair
	e.Normalize()
	if e.Nodes == nil || e.Floating == nil {
		t.Fatal("lists must be empty, not nil")
	}
}
