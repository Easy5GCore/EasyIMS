package ims

import (
	"net/netip"
	"strings"
	"testing"
)

func addrPlanSite() Site {
	s := pstnSite()
	s.PCSCF.IP, s.Media.IP = "", ""
	for i := range s.PSTN.Carriers {
		s.PSTN.Carriers[i].BindIP = ""
	}
	s.MMTel.Enabled = true
	s.MMTel.Ut.Enabled = true
	s.Normalize()
	return s
}

func addrOf(t *testing.T, p AddrPlan, slot string) string {
	t.Helper()
	for _, a := range p.Assignments {
		if a.Slot == slot {
			return a.Address
		}
	}
	t.Fatalf("no assignment for %s in %+v", slot, p.Assignments)
	return ""
}

func TestPlanL3AssignsEveryServiceItsOwn32(t *testing.T) {
	hosts := []BindingHost{{Interface: "ens18", Address: "192.0.2.10", Prefix: 24, Family: "ipv4", Up: true, Management: true, Kind: "ethernet"}}
	p, err := PlanAddresses(AddrPlanInput{Site: addrPlanSite(), Mode: AddrL3, Subnet: netip.MustParsePrefix("10.100.0.0/24"), Hosts: hosts, Assign: true})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, a := range p.Assignments {
		if a.Prefix != 32 {
			t.Errorf("%s: prefix %d, want 32", a.Slot, a.Prefix)
		}
		if o := seen[a.Address]; o != "" {
			t.Errorf("%s and %s share %s", o, a.Slot, a.Address)
		}
		seen[a.Address] = a.Slot
		if a.Address == "10.100.0.0" || a.Address == "10.100.0.255" {
			t.Errorf("%s got %s", a.Slot, a.Address)
		}
	}
	if got := addrOf(t, p, "pcscf"); got != "10.100.0.1" {
		t.Errorf("P-CSCF %s, want 10.100.0.1", got)
	}
	for _, id := range []string{"media", "ut", "pstn.media", "trunk:acme", "trunk:backup"} {
		addrOf(t, p, id)
	}
	if len(p.Configure) != len(p.Assignments) {
		t.Errorf("all %d addresses are new to the host, got %d to configure", len(p.Assignments), len(p.Configure))
	}
	if p.Site.PCSCF.IP != "10.100.0.1" || p.Site.Media.IP != "10.100.0.2" {
		t.Errorf("site not updated: %s %s", p.Site.PCSCF.IP, p.Site.Media.IP)
	}
	for _, i := range p.Issues {
		if i.Severity == "error" {
			t.Errorf("unexpected error: %s", i.Message)
		}
	}
}

func TestPlanSkipsUsedAndKeepsExisting(t *testing.T) {
	s := addrPlanSite()
	s.PCSCF.IP = "10.100.0.5" // already chosen, inside the subnet: stays
	s.Rx.Enabled, s.Rx.PeerIP = true, "10.100.0.1"
	s.Normalize()
	hosts := []BindingHost{{Interface: "lo0", Address: "10.100.0.2", Prefix: 32, Family: "ipv4", Up: true, Kind: "dummy"}}
	p, err := PlanAddresses(AddrPlanInput{Site: s, Mode: AddrL3, Subnet: netip.MustParsePrefix("10.100.0.0/24"), Hosts: hosts,
		Used: []netip.Addr{netip.MustParseAddr("10.100.0.3")}, Assign: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := addrOf(t, p, "pcscf"); got != "10.100.0.5" {
		t.Errorf("kept P-CSCF = %s", got)
	}
	for _, a := range p.Assignments {
		switch a.Address {
		case "10.100.0.1", "10.100.0.2", "10.100.0.3":
			t.Errorf("%s got %s, which is taken", a.Slot, a.Address)
		}
	}
	if got := addrOf(t, p, "media"); got != "10.100.0.4" {
		t.Errorf("media = %s, want the first free one, .4", got)
	}
	// Running the plan again changes nothing.
	again, err := PlanAddresses(AddrPlanInput{Site: p.Site, Mode: AddrL3, Subnet: netip.MustParsePrefix("10.100.0.0/24"), Hosts: hosts,
		Used: []netip.Addr{netip.MustParseAddr("10.100.0.3")}, Assign: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, a := range again.Assignments {
		if a.Address != p.Assignments[i].Address || !a.Kept {
			t.Errorf("second run moved %s: %s -> %s", a.Slot, p.Assignments[i].Address, a.Address)
		}
	}
}

func TestPlanSmallSubnetsAndFull(t *testing.T) {
	// A /30 has two usable addresses.
	s := Defaults()
	s.Rx.Enabled = false
	s.PSTN.Enabled = false
	s.Normalize()
	_, err := PlanAddresses(AddrPlanInput{Site: s, Mode: AddrL3, Subnet: netip.MustParsePrefix("10.100.0.0/30"), Assign: true})
	if err != nil {
		t.Fatalf("pcscf and media fit in a /30: %v", err)
	}
	_, err = PlanAddresses(AddrPlanInput{Site: addrPlanSite(), Mode: AddrL3, Subnet: netip.MustParsePrefix("10.100.0.0/30"), Assign: true})
	if err == nil || !strings.Contains(err.Error(), "no free address") {
		t.Errorf("a full pool should say so, got %v", err)
	}
	if _, err := PlanAddresses(AddrPlanInput{Site: s, Mode: AddrL3, Subnet: netip.MustParsePrefix("10.0.0.0/8")}); err == nil {
		t.Error("a /8 pool should be refused")
	}
	if _, err := PlanAddresses(AddrPlanInput{Site: s, Mode: "l9", Subnet: netip.MustParsePrefix("10.100.0.0/24")}); err == nil {
		t.Error("an unknown mode should be refused")
	}
}

func TestPlanL2AvoidsGatewayHostsAndProbed(t *testing.T) {
	hosts := []BindingHost{{Interface: "ens19", Address: "10.100.0.2", Prefix: 24, Family: "ipv4", Up: true, Kind: "ethernet"}}
	p, err := PlanAddresses(AddrPlanInput{Site: addrPlanSite(), Mode: AddrL2, Subnet: netip.MustParsePrefix("10.100.0.2/24"), Gateway: netip.MustParseAddr("10.100.0.1"),
		Hosts: hosts, Used: []netip.Addr{netip.MustParseAddr("10.100.0.3")}, Assign: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.Subnet != "10.100.0.0/24" {
		t.Errorf("subnet %s", p.Subnet)
	}
	if got := addrOf(t, p, "pcscf"); got != "10.100.0.4" {
		t.Errorf("P-CSCF = %s, want .4 (.1 gateway, .2 host, .3 answering)", got)
	}
	for _, a := range p.Assignments {
		if a.Prefix != 24 {
			t.Errorf("%s prefix %d", a.Slot, a.Prefix)
		}
	}
	if len(p.Free) == 0 || p.Free[0] == "10.100.0.1" {
		t.Errorf("free list %v", p.Free)
	}
}

func TestPlanValidation(t *testing.T) {
	hosts := []BindingHost{
		{Interface: "ens18", Address: "10.100.0.9", Prefix: 24, Family: "ipv4", Up: true, Kind: "ethernet"},
		{Interface: "svc0", Address: "10.1.0.1", Prefix: 32, Family: "ipv4", Up: true, Kind: "dummy"},
	}
	pools := []netip.Prefix{netip.MustParsePrefix("10.46.0.0/24")}
	has := func(p AddrPlan, sev, sub string) bool {
		for _, i := range p.Issues {
			if i.Severity == sev && strings.Contains(i.Message, sub) {
				return true
			}
		}
		return false
	}
	// A routed pool inside a connected subnet.
	p, err := PlanAddresses(AddrPlanInput{Site: addrPlanSite(), Mode: AddrL3, Subnet: netip.MustParsePrefix("10.100.0.0/25"), Hosts: hosts, UEPools: pools, Assign: true})
	if err != nil {
		t.Fatal(err)
	}
	if !has(p, "error", "directly connected") {
		t.Errorf("expected an overlap with ens18's subnet: %+v", p.Issues)
	}
	// A pool on a UE pool.
	p, _ = PlanAddresses(AddrPlanInput{Site: addrPlanSite(), Mode: AddrL3, Subnet: netip.MustParsePrefix("10.46.0.0/24"), Hosts: hosts, UEPools: pools, Assign: true})
	if !has(p, "error", "UE pool") {
		t.Errorf("expected a UE pool overlap: %+v", p.Issues)
	}
	// Hand-edited addresses: outside, broadcast, duplicates, in a pool.
	s := addrPlanSite()
	s.PCSCF.IP = "192.0.2.1"
	s.Media.IP = "10.1.0.255"
	s.MMTel.Ut.IP = "10.1.0.7"
	s.PSTN.MediaIP = "10.1.0.7"
	s.PSTN.Carriers[0].BindIP = "10.1.0.8"
	s.PSTN.Carriers[1].BindIP = "10.1.0.9"
	s.Normalize()
	p, err = PlanAddresses(AddrPlanInput{Site: s, Mode: AddrL3, Subnet: netip.MustParsePrefix("10.1.0.0/24"), Hosts: hosts, Assign: false})
	if err != nil {
		t.Fatal(err)
	}
	if !has(p, "error", "is outside 10.1.0.0/24") {
		t.Errorf("outside: %+v", p.Issues)
	}
	if !has(p, "error", "network or broadcast") {
		t.Errorf("broadcast: %+v", p.Issues)
	}
	if !has(p, "warning", "its own /32") {
		t.Errorf("duplicate: %+v", p.Issues)
	}
	if p.Site.PCSCF.IP != "192.0.2.1" {
		t.Error("assign=false must not change the site")
	}
}
