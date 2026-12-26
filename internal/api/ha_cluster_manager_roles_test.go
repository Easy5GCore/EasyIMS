package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/cluster"
	"github.com/paulmataruso/easyims/internal/owner"
)

const mgrFP = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"

// The role round trip: the PUT /owner body EasyManager sends is accepted and
// stored (role, addresses, health per node), and the core's model, whose
// manager.nodes carry the roles, passes through this node's assembled model
// unchanged, so the shared diagram draws the live pair.
func TestManagerRolesRoundTrip(t *testing.T) {
	body := `{"name":"mgr","product":"easymanager","version":"1","url":"https://203.0.113.5:8443","caller_addresses":[],
	  "nodes":[{"name":"mgr-a","url":"https://203.0.113.5:8443","fingerprint":"` + mgrFP + `","role":"standby","management":"203.0.113.5","transit":"198.51.100.5","loopback":"203.0.113.6","health":"ok"},
	           {"name":"mgr-b","url":"https://203.0.113.7:8443","fingerprint":"` + mgrFP + `","role":"active","management":"203.0.113.7","transit":"198.51.100.7","loopback":"203.0.113.8","health":"failing"}]}`
	var u owner.Update
	if err := json.Unmarshal([]byte(body), &u); err != nil {
		t.Fatal(err)
	}
	rec, err := owner.CheckUpdate(u)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(rec.Nodes)
	var stored []owner.ManagerNode
	if err := json.Unmarshal(b, &stored); err != nil || len(stored) != 2 || stored[0].Role != "standby" || stored[1].Role != "active" ||
		stored[1].Health != "failing" || stored[1].Loopback != "203.0.113.8" {
		t.Fatalf("stored: %+v %v", stored, err)
	}
	u.Nodes[1].Role = "boss"
	if _, err := owner.CheckUpdate(u); err == nil {
		t.Error("an unknown role is refused")
	}
	if rec.Stale(rec.UpdatedAt.Add(owner.StaleAfter + time.Second)) != true {
		t.Error("a record older than three resend intervals is stale")
	}

	// The core's model, as the link delivers it.
	core := cluster.Model{SchemaID: cluster.Schema, Manager: &cluster.Manager{Name: "mgr", Nodes: []cluster.ManagerNode{
		{ID: "a", Name: "mgr-a", Role: "standby", Health: "ok", Management: "203.0.113.5"},
		{ID: "b", Name: "mgr-b", Role: "active", Health: "ok", Management: "203.0.113.7", Loopback: "203.0.113.8"}}}}
	raw, _ := json.Marshal(core)
	var in cluster.Model
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	m := assembleCluster(&in, "", cluster.Pair{Kind: cluster.KindIMS}, time.Now())
	if m.Manager == nil || len(m.Manager.Nodes) != 2 || m.Manager.Nodes[1].Role != "active" || m.Manager.Nodes[0].Role != "standby" {
		t.Fatalf("manager nodes lost: %+v", m.Manager)
	}
}
