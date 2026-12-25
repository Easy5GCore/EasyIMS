package network

import (
	"strings"
	"testing"
)

const labNetplan = `network:
  version: 2
  ethernets:
    eth0:
      match:
        macaddress: "02:00:00:78:59:2c"
      addresses:
      - "198.51.100.220/24"
      nameservers:
        addresses:
        - 8.8.8.8
        search:
        - example.net
      set-name: "eth0"
      routes:
      - to: "default"
        via: "198.51.100.1"
`

func TestImportNetplan(t *testing.T) {
	m, warn, err := ImportNetplan(labNetplan, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(warn) != 0 {
		t.Fatalf("warnings: %v", warn)
	}
	if len(m.Interfaces) != 1 {
		t.Fatalf("interfaces: %+v", m.Interfaces)
	}
	f := m.Interfaces[0]
	if f.Name != "eth0" || f.MAC != "02:00:00:78:59:2c" || f.Gateway4 != "198.51.100.1" || f.Addresses[0] != "198.51.100.220/24" || !f.AcceptRA || f.DNS[0] != "8.8.8.8" {
		t.Fatalf("eth0: %+v", f)
	}
	if p := m.Validate(); len(p) > 0 {
		t.Fatalf("problems: %v", p)
	}
	files := Render(m)
	var names []string
	for _, r := range files {
		names = append(names, r.Name)
	}
	if strings.Join(names, " ") != "05-easyims-eth0.link 05-easyims-eth0.network" {
		t.Fatalf("files: %v", names)
	}
	nw := files[1].Content
	for _, want := range []string{"Name=eth0", "Address=198.51.100.220/24", "Gateway=198.51.100.1", "DNS=8.8.8.8", "Domains=example.net", "IPv6AcceptRA=yes", "DHCP=no"} {
		if !strings.Contains(nw, want+"\n") {
			t.Errorf("network file lacks %q:\n%s", want, nw)
		}
	}
	if !strings.Contains(files[0].Content, "PermanentMACAddress=02:00:00:78:59:2c\n") {
		t.Errorf("link file:\n%s", files[0].Content)
	}
}

func TestVirtualAndPlan(t *testing.T) {
	m, _, _ := ImportNetplan(labNetplan, nil)
	old := m
	m.Interfaces = append(m.Interfaces,
		Interface{Name: "ims0", Kind: KindDummy, Enabled: true, Addresses: []string{"10.250.0.1/32", "fd00:ee::1/128"}},
		Interface{Name: "vlan20", Kind: KindVLAN, Parent: "eth0", VLANID: 20, Enabled: true, Addresses: []string{"192.168.20.2/24"}},
	)
	m.Routes = append(m.Routes, Route{Destination: "10.45.0.0/16", Gateway: "198.51.100.168", Interface: "eth0", Metric: 50})
	m.Normalize()
	if p := m.Validate(); len(p) > 0 {
		t.Fatalf("problems: %v", p)
	}
	got := map[string]string{}
	for _, r := range Render(m) {
		got[r.Name] = r.Content
	}
	if !strings.Contains(got["05-easyims-ims0.netdev"], "Kind=dummy\n") || !strings.Contains(got["05-easyims-vlan20.netdev"], "[VLAN]\nId=20\n") {
		t.Fatalf("netdevs: %v", got)
	}
	if !strings.Contains(got["05-easyims-eth0.network"], "VLAN=vlan20\n") || !strings.Contains(got["05-easyims-eth0.network"], "[Route]\nDestination=10.45.0.0/16\nGateway=198.51.100.168\nMetric=50\n") {
		t.Fatalf("eth0:\n%s", got["05-easyims-eth0.network"])
	}
	if !strings.Contains(got["05-easyims-ims0.network"], "RequiredForOnline=no\n") {
		t.Fatalf("ims0:\n%s", got["05-easyims-ims0.network"])
	}
	// Changing a VLAN ID needs the link recreated; removing a dummy deletes it.
	next := m
	next.Interfaces = []Interface{m.Interfaces[0], m.Interfaces[2]}
	next.Interfaces[1].VLANID = 30
	p := MakePlan(m, next)
	if strings.Join(p.Delete, ",") != "ims0,vlan20" {
		t.Fatalf("delete: %v", p.Delete)
	}
	if len(MakePlan(old, m).Delete) != 0 {
		t.Fatal("adding links must not delete any")
	}
}

func TestValidateProblems(t *testing.T) {
	cases := map[string]Model{
		"reserved":        {Interfaces: []Interface{{Name: "docker0", Kind: KindDummy}}},
		"network address": {Interfaces: []Interface{{Name: "d0", Kind: KindDummy, Addresses: []string{"10.0.0.0/24"}}}},
		"dup address": {Interfaces: []Interface{{Name: "d0", Kind: KindDummy, Addresses: []string{"10.0.0.1/32"}},
			{Name: "d1", Kind: KindDummy, Addresses: []string{"10.0.0.1/32"}}}},
		"vlan parent":   {Interfaces: []Interface{{Name: "v1", Kind: KindVLAN, VLANID: 5, Parent: "nope"}}},
		"gateway":       {Interfaces: []Interface{{Name: "e0", Kind: KindEthernet, Addresses: []string{"10.0.0.2/24"}, Gateway4: "10.9.9.1"}}},
		"two defaults":  {Interfaces: []Interface{{Name: "e0", Kind: KindEthernet, Addresses: []string{"10.0.0.2/24"}, Gateway4: "10.0.0.1"}, {Name: "e1", Kind: KindEthernet, Addresses: []string{"10.1.0.2/24"}, Gateway4: "10.1.0.1"}}},
		"member addr":   {Interfaces: []Interface{{Name: "e0", Kind: KindEthernet, Addresses: []string{"10.0.0.2/24"}}, {Name: "br0", Kind: KindBridge, Members: []string{"e0"}}}},
		"route iface":   {Routes: []Route{{Destination: "10.0.0.0/8", Interface: "x"}}},
		"route hostbit": {Interfaces: []Interface{{Name: "d0", Kind: KindDummy}}, Routes: []Route{{Destination: "10.0.0.1/8", Interface: "d0"}}},
	}
	for name, m := range cases {
		m.Normalize()
		if len(m.Validate()) == 0 {
			t.Errorf("%s: expected a problem", name)
		}
	}
}

func TestUEPoolRoutes(t *testing.T) {
	eth := Interface{Name: "e0", Kind: KindEthernet, Enabled: true, Addresses: []string{"198.51.100.220/24"}}
	ok := Model{Interfaces: []Interface{eth},
		Routes: []Route{{Destination: "10.45.0.0/16", Gateway: "198.51.100.168", Interface: "e0", Purpose: PurposeUEPool, Description: "Open5GS"}}}
	ok.Normalize()
	if p := ok.Validate(); len(p) != 0 {
		t.Fatalf("valid UE pool route refused: %v", p)
	}
	var file string
	for _, r := range Render(ok) {
		if strings.Contains(r.Content, "[Route]") {
			file = r.Content
		}
	}
	if !strings.Contains(file, "Destination=10.45.0.0/16") || !strings.Contains(file, "Gateway=198.51.100.168") {
		t.Errorf("UE pool route not rendered:\n%s", file)
	}
	for name, r := range map[string]Route{
		"no gateway": {Destination: "10.45.0.0/16", Interface: "e0", Purpose: PurposeUEPool},
		"default":    {Destination: "0.0.0.0/0", Gateway: "198.51.100.168", Interface: "e0", Purpose: PurposeUEPool},
		"overlap":    {Destination: "198.51.0.0/16", Gateway: "198.51.100.168", Interface: "e0", Purpose: PurposeUEPool},
		"purpose":    {Destination: "10.45.0.0/16", Gateway: "198.51.100.168", Interface: "e0", Purpose: "nope"},
	} {
		m := Model{Interfaces: []Interface{eth}, Routes: []Route{r}}
		m.Normalize()
		if len(m.Validate()) == 0 {
			t.Errorf("%s: expected a problem", name)
		}
	}
}
