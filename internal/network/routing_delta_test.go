package network

import (
	"os"
	"testing"
)

func impactOf(imps []RoutingImpact, line string) string {
	for _, i := range imps {
		for _, l := range i.Lines {
			if l == line {
				return i.Class
			}
		}
	}
	return ""
}

func TestClassifyDelta(t *testing.T) {
	b, err := os.ReadFile("../agentapi/testdata/frr-reload-test.txt")
	if err != nil {
		t.Fatal(err)
	}
	imps := ClassifyDelta(ParseReloadOutput(string(b)), []string{"vlan100"})
	cases := map[string]string{
		"router bgp 65010 > neighbor 10.0.100.1 password NewPw1":                                                    ImpactBGPReset,
		"router bgp 65010 > no neighbor 10.0.100.1 bfd":                                                             ImpactBGPReset,
		"router bgp 65010 > no neighbor 10.0.100.1 bfd profile easyims":                                             ImpactHitless,
		"router bgp 65010 > bgp router-id 10.250.0.2":                                                               ImpactBGPResetMaybe,
		"router bgp 65010 > address-family ipv4 unicast > network 10.20.31.0/24":                                    ImpactHitless,
		"router bgp 65010 > address-family ipv4 unicast > neighbor 10.0.100.1 maximum-prefix 2000 restart 15 force": ImpactHitless,
		"interface vlan100 > ip ospf cost 50":                                                                       ImpactHitless,
		"interface vlan100 > ip ospf hello-interval 5":                                                              ImpactOSPFDrop,
		"key chain EASYIMS-OSPF-vlan100 > key 1 > key-string NewKey2":                                               ImpactOSPFDrop,
	}
	for line, want := range cases {
		if got := impactOf(imps, line); got != want {
			t.Errorf("%s: got %q, want %q", line, got, want)
		}
	}
	// A stub interface never drops an adjacency.
	imps = ClassifyDelta(ReloadDelta{Add: []string{"interface ims0 > ip ospf area 0.0.0.1 10.250.0.1", "interface vlan100 > ip ospf area 0.0.0.1", "router ospf > ospf router-id 10.0.0.9", "ip prefix-list EASYIMS-IMPORT-V4 seq 5 permit 0.0.0.0/0"}}, []string{"vlan100"})
	for line, want := range map[string]string{
		"interface ims0 > ip ospf area 0.0.0.1 10.250.0.1":        ImpactHitless,
		"interface vlan100 > ip ospf area 0.0.0.1":                ImpactOSPFDrop,
		"router ospf > ospf router-id 10.0.0.9":                   ImpactOSPFClear,
		"ip prefix-list EASYIMS-IMPORT-V4 seq 5 permit 0.0.0.0/0": ImpactHitless,
	} {
		if got := impactOf(imps, line); got != want {
			t.Errorf("%s: got %q, want %q", line, got, want)
		}
	}
}
