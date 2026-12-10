package ims

import "testing"

func TestParseCDPPeers(t *testing.T) {
	raw := []byte(`{"Realm":"ims.example","Peer count":2,
	"Peers":{"FQDN":"hss.ims.example","Details":{"State":"I_Open","Disabled":"False","Last used":0,
		"Applications":{"appid:vendorid":"16777216:10415","appid:vendorid":"16777216:0","appid:vendorid":"16777217:10415"}}},
	"Peers":{"FQDN":"ocs.epc.example","Details":{"State":"Closed","Disabled":"False","Applications":{"appid:vendorid":"4:0"}}}}`)
	got := ParseCDPPeers(raw, "S-CSCF")
	if len(got) != 2 {
		t.Fatalf("peers: %+v", got)
	}
	if got[0].Peer != "hss.ims.example" || !got[0].Up || len(got[0].Apps) != 2 || got[0].Apps[0] != "Cx" || got[0].Apps[1] != "Sh" {
		t.Fatalf("first: %+v", got[0])
	}
	if got[1].Peer != "ocs.epc.example" || got[1].Up || got[1].State != "Closed" || got[1].Apps[0] != "Ro/Gy" {
		t.Fatalf("second: %+v", got[1])
	}
}
