package agentapi

import (
	"os"
	"slices"
	"testing"
)

// testdata/frr-reload-test.txt is real frr-reload.py --test --stdout output
// from FRR 10.5.1 (a changed password, key, cost, hello, router ID, BFD,
// network and maximum-prefix).
func TestParseFRRReload(t *testing.T) {
	b, err := os.ReadFile("testdata/frr-reload-test.txt")
	if err != nil {
		t.Fatal(err)
	}
	add, del := ParseFRRReload(string(b))
	wantDel := []string{
		"key chain EASYIMS-OSPF-vlan100 > key 1 > no key-string OldSecret1",
		"interface vlan100 > no ip ospf cost 100",
		"router bgp 65010 > no bgp router-id 10.250.0.1",
		"router bgp 65010 > no neighbor 10.0.100.1 bfd",
		"router bgp 65010 > no neighbor 10.0.100.1 bfd profile easyims",
		"router bgp 65010 > no neighbor 10.0.100.1 password OldSecret1",
		"router bgp 65010 > address-family ipv4 unicast > no network 10.20.30.0/24",
		"router bgp 65010 > address-family ipv4 unicast > no neighbor 10.0.100.1 maximum-prefix 1000 restart 15 force",
	}
	wantAdd := []string{
		"key chain EASYIMS-OSPF-vlan100 > key 1 > key-string NewKey2",
		"interface vlan100 > ip ospf cost 50",
		"interface vlan100 > ip ospf hello-interval 5",
		"router bgp 65010 > bgp router-id 10.250.0.2",
		"router bgp 65010 > neighbor 10.0.100.1 password NewPw1",
		"router bgp 65010 > address-family ipv4 unicast > network 10.20.31.0/24",
		"router bgp 65010 > address-family ipv4 unicast > neighbor 10.0.100.1 maximum-prefix 2000 restart 15 force",
	}
	if !slices.Equal(del, wantDel) {
		t.Errorf("delete:\n got %q\nwant %q", del, wantDel)
	}
	if !slices.Equal(add, wantAdd) {
		t.Errorf("add:\n got %q\nwant %q", add, wantAdd)
	}
}

func TestParseFRRReloadEmpty(t *testing.T) {
	out := "2026-12-12 21:15:15,448  \x1b[91mWARNING\x1b[0m: something\n\nLines To Delete\n===============\nno hostname abc\n\nLines To Add\n============\n"
	add, del := ParseFRRReload(out)
	if len(add)+len(del) != 0 {
		t.Errorf("want an empty delta, got add %q delete %q", add, del)
	}
	out = "Lines To Delete\n===============\nno router ospf\nno ip prefix-list EASYIMS-IMPORT-V4 seq 5 permit 0.0.0.0/0\n\nLines To Add\n============\nrouter ospf\n ospf router-id 10.0.0.1\nexit\n"
	add, del = ParseFRRReload(out)
	if !slices.Equal(del, []string{"no router ospf", "no ip prefix-list EASYIMS-IMPORT-V4 seq 5 permit 0.0.0.0/0"}) || !slices.Equal(add, []string{"router ospf > ospf router-id 10.0.0.1"}) {
		t.Errorf("add %q delete %q", add, del)
	}
}
