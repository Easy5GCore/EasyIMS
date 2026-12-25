package network

import (
	"context"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/agentapi"
)

// A pair of core nodes in documentation ranges: the replicated model comes
// from node A; the tests render for node B.
func haNodeB() hanode.Node {
	a := netip.MustParseAddr
	return hanode.Node{ID: hanode.B, Hostname: "core-b", Management: a("192.0.2.231"), Transit: a("198.51.100.231"), Loopback: a("203.0.113.30"), Link: a("203.0.113.31"),
		Peer: hanode.Peer{ID: hanode.A, Hostname: "core-a", Management: a("192.0.2.229"), Transit: a("198.51.100.229"), Loopback: a("203.0.113.47"), Link: a("203.0.113.48"),
			WireGuardKey: "bnVtYmVyLW9uZS1wdWJsaWMta2V5LWZvci10ZXN0cy0xMjM="}}
}

// haModelA is the core's network model as node A saved it.
func haModelA() Model {
	dummy := func(name, addr string) Interface {
		return Interface{Name: "dummy-" + name, Kind: KindDummy, Enabled: true, Addresses: []string{addr}}
	}
	m := Model{
		Interfaces: []Interface{
			{Name: "eth0", Kind: KindEthernet, Enabled: true, Addresses: []string{"192.0.2.229/24"}, Gateway4: "192.0.2.1"},
			{Name: "ens19", Kind: KindEthernet, Enabled: true, Addresses: []string{"198.51.100.229/24"}},
			dummy("amf", "192.0.2.32/32"), dummy("mme", "192.0.2.30/32"), dummy("scp", "192.0.2.35/32"), dummy("dns", "192.0.2.39/32"),
			{Name: "dummy-bgp", Kind: KindDummy, Enabled: true, Description: "BGP loopback", Addresses: []string{"203.0.113.47/32"}},
		},
		Routing: &Routing{
			RouterID: "198.51.100.229",
			Transits: []Transit{{Interface: "ens19", OSPF: &OSPFLink{Area: "0.0.0.0", Network: "broadcast", Auth: AuthNone, Dead: 40}}},
			OSPF:     &OSPF{},
			BGP:      &BGP{ASN: 65030, Neighbors: []Neighbor{haBGP("203.0.113.100"), haBGP("203.0.113.101")}},
			Import:   ImportPolicy{Preset: ImportAll},
			Advertise: []Advertised{
				{Prefix: "192.0.2.32/32", Kind: AdvServiceAddress, Interface: "dummy-amf", Via: []string{ProtoOSPF}},
				{Prefix: "192.0.2.30/32", Kind: AdvServiceAddress, Interface: "dummy-mme", Via: []string{ProtoOSPF}},
				{Prefix: "192.0.2.35/32", Kind: AdvServiceAddress, Interface: "dummy-scp", Via: []string{ProtoOSPF}},
				{Prefix: "192.0.2.39/32", Kind: AdvServiceAddress, Interface: "dummy-dns", Via: []string{ProtoOSPF}},
				{Prefix: "203.0.113.47/32", Kind: AdvServiceAddress, Interface: "dummy-bgp", Via: []string{ProtoOSPF}},
				{Prefix: "203.0.113.128/25", Kind: AdvCustom, Via: []string{ProtoBGP}},
			},
		},
	}
	m.Normalize()
	return m
}

func haBGP(addr string) Neighbor {
	n := neighbor(addr, 65010)
	n.BFD, n.Multihop, n.UpdateSource, n.Keepalive, n.Hold = true, 2, "203.0.113.47", 3, 9
	n.Import = &ImportPolicy{Preset: ImportNone}
	return n
}

func named(files []Rendered) map[string]string {
	out := map[string]string{}
	for _, f := range files {
		out[f.Name] = f.Content
	}
	return out
}

// Without a node.yaml (no HA) the renderings are the ones they always were.
func TestHASingleNodeIsUnchanged(t *testing.T) {
	m := haModelA()
	if got, want := RenderHA(m, nil), Render(m); !slices.Equal(got, want) {
		t.Fatal("RenderHA(nil) differs from Render")
	}
	// The persistent files keep the floating addresses.
	if !strings.Contains(named(Render(m))[FilePrefix+"dummy-amf.network"], "Address=192.0.2.32/32\n") {
		t.Fatal("a single node must keep the address in the persistent file")
	}
	a := RenderFRR(m, FRRInput{})
	b := RenderFRR(m, FRRInput{HA: nil})
	if a.Conf != b.Conf {
		t.Fatal("RenderFRR changed")
	}
	if strings.Contains(a.Conf, "ip ospf cost") {
		t.Fatal("a single node renders no OSPF cost on the service interfaces")
	}
	if strings.Contains(RenderFirewall(firewallModel(m), nil, nil), "HA ") {
		t.Fatal("a single node's firewall has no pair-link rules")
	}
}

func firewallModel(m Model) Model {
	m.Firewall = DefaultFirewall()
	return m
}

func TestHARenderNetworkd(t *testing.T) {
	m := haModelA()
	h := &HA{Node: haNodeB(), Active: true, Cost: ha.FloatingCost(2)}
	files := named(RenderHA(m, h))
	for _, f := range []string{"amf", "mme", "scp", "dns"} {
		c := files[FilePrefix+"dummy-"+f+".network"]
		if c == "" || strings.Contains(c, "Address=") {
			t.Errorf("dummy-%s: the persistent file must exist and carry no Address=:\n%s", f, c)
		}
		if !strings.Contains(c, "ConfigureWithoutCarrier=yes") {
			t.Errorf("dummy-%s must stay up without an address", f)
		}
		if files[FilePrefix+"dummy-"+f+".netdev"] == "" {
			t.Errorf("dummy-%s: the netdev must still exist", f)
		}
	}
	// This node's own identity replaces the peer's.
	if c := files[FilePrefix+"dummy-bgp.network"]; !strings.Contains(c, "Address=203.0.113.30/32\n") || strings.Contains(c, "203.0.113.47") {
		t.Errorf("the loopback is node B's, persistently:\n%s", c)
	}
	if c := files[FilePrefix+"ens19.network"]; !strings.Contains(c, "Address=198.51.100.231/24\n") || strings.Contains(c, ".229") {
		t.Errorf("the transit address is node B's:\n%s", c)
	}
	for name, c := range files {
		if strings.Contains(c, "192.0.2.3") && !strings.Contains(name, "eth0") {
			t.Errorf("%s: a floating address is persistent:\n%s", name, c)
		}
	}
	wantNetdev := header + `[NetDev]
Name=ha0
Kind=wireguard
Description=EasyIMS HA pair link (encrypted)

[WireGuard]
PrivateKeyFile=/etc/systemd/network/easyims-ha0.key
ListenPort=51844

[WireGuardPeer]
PublicKey=bnVtYmVyLW9uZS1wdWJsaWMta2V5LWZvci10ZXN0cy0xMjM=
Endpoint=198.51.100.229:51844
AllowedIPs=203.0.113.48/32
PersistentKeepalive=10
`
	if got := files[FilePrefix+"ha0.netdev"]; got != wantNetdev {
		t.Errorf("ha0.netdev:\n%s\nwant:\n%s", got, wantNetdev)
	}
	wantNetwork := header + `[Match]
Name=ha0

[Link]
RequiredForOnline=no

[Network]
Description=EasyIMS HA pair link: heartbeat and database replication only; never announced
DHCP=no
LinkLocalAddressing=no
IPv6AcceptRA=no
Address=203.0.113.31/32

[Route]
Destination=203.0.113.48/32
`
	if got := files[FilePrefix+"ha0.network"]; got != wantNetwork {
		t.Errorf("ha0.network:\n%s\nwant:\n%s", got, wantNetwork)
	}
	// The same on both roles: the persistent files never depend on the role.
	h2 := *h
	h2.Active = false
	if !slices.Equal(RenderHA(m, h), RenderHA(m, &h2)) {
		t.Error("the networkd files depend on the role")
	}
	// What the controller writes under /run.
	ff := h.FloatingFiles(m)
	if got := ff[FilePrefix+"dummy-amf.network"]; !slices.Equal(got, []string{"192.0.2.32/32"}) {
		t.Errorf("floating files: %v", ff)
	}
	if _, ok := ff[FilePrefix+"dummy-bgp.network"]; ok {
		t.Error("the node's loopback is not floating")
	}
	if len(ff) != 4 {
		t.Errorf("want 4 floating files, got %v", ff)
	}
	// The interfaces' persistent files go with them (the activation
	// creates those a node lacks): exactly the floating interfaces', as
	// rendered (no address).
	links := floatingLinks(RenderHA(m, h), ff)
	if len(links) != 8 {
		t.Errorf("want the netdev and network of 4 interfaces, got %d", len(links))
	}
	for name, c := range links {
		if c != files[name] || strings.Contains(name, "bgp") || strings.Contains(name, "ha0") {
			t.Errorf("link file %s:\n%s", name, c)
		}
	}
}

// The node whose model it is gets it back as it was.
func TestHAIdentityIsIdempotentAndOwn(t *testing.T) {
	m := haModelA()
	a := haNodeB()
	a.ID, a.Transit, a.Loopback, a.Link = hanode.A, a.Peer.Transit, a.Peer.Loopback, a.Peer.Link
	h := &HA{Node: a}
	id := h.identity(m)
	if got := named(RenderHA(id, h)); got[FilePrefix+"ens19.network"] != named(Render(m))[FilePrefix+"ens19.network"] {
		t.Error("node A's own model changed")
	}
	if !slices.EqualFunc(h.identity(id).Interfaces, id.Interfaces, func(a, b Interface) bool { return a.Name == b.Name && slices.Equal(a.Addresses, b.Addresses) }) {
		t.Error("identity is not idempotent")
	}
}

func TestHALoopbackIsAddedWhenTheModelHasNone(t *testing.T) {
	m := haModelA()
	m.Interfaces = slices.DeleteFunc(m.Interfaces, func(f Interface) bool { return f.Name == "dummy-bgp" })
	m.Routing.Advertise = slices.DeleteFunc(m.Routing.Advertise, func(a Advertised) bool { return a.Interface == "dummy-bgp" })
	h := &HA{Node: haNodeB()}
	files := named(RenderHA(m, h))
	if c := files[FilePrefix+HALoopbackInterface+".network"]; !strings.Contains(c, "Address=203.0.113.30/32\n") {
		t.Fatalf("no loopback interface:\n%v", files)
	}
	conf := RenderFRR(m, FRRInput{HA: h}).Conf
	if !strings.Contains(conf, "interface "+HALoopbackInterface+"\n ip ospf area 0.0.0.0 203.0.113.30\n ip ospf passive 203.0.113.30\n") {
		t.Fatalf("the loopback is not announced:\n%s", conf)
	}
}

func lines(s string) []string { return strings.Split(strings.TrimSpace(s), "\n") }

// diff returns the lines only in a and only in b.
func diff(a, b string) (onlyA, onlyB []string) {
	la, lb := lines(a), lines(b)
	for _, l := range la {
		if !slices.Contains(lb, l) {
			onlyA = append(onlyA, l)
		}
	}
	for _, l := range lb {
		if !slices.Contains(la, l) {
			onlyB = append(onlyB, l)
		}
	}
	return
}

func TestHARenderFRRActiveVsStandby(t *testing.T) {
	m := haModelA()
	node := haNodeB()
	active := RenderFRR(m, FRRInput{HA: &HA{Node: node, Active: true, Cost: ha.FloatingCost(2)}}).Conf
	standby := RenderFRR(m, FRRInput{HA: &HA{Node: node, Active: false, Cost: ha.FloatingCost(2)}}).Conf // a standby never renders an active cost
	noCost := RenderFRR(m, FRRInput{HA: &HA{Node: node, Active: true}}).Conf

	// Identity: this node's router ID and BGP update source.
	for name, conf := range map[string]string{"active": active, "standby": standby} {
		for _, want := range []string{
			" bgp router-id 198.51.100.231\n", " ospf router-id 198.51.100.231\n",
			" neighbor 203.0.113.100 update-source 203.0.113.30\n", " neighbor 203.0.113.101 update-source 203.0.113.30\n",
			" neighbor 203.0.113.100 remote-as 65010\n", " neighbor 203.0.113.101 remote-as 65010\n",
			// The per-address OSPF stubs of every floating /32 exist on both roles.
			"interface dummy-amf\n",
			" ip ospf area 0.0.0.0 192.0.2.32\n", " ip ospf passive 192.0.2.32\n",
			" ip ospf area 0.0.0.0 192.0.2.39\n",
			// The node's loopback is announced too, with no cost line.
			" ip ospf area 0.0.0.0 203.0.113.30\n",
		} {
			if !strings.Contains(conf, want) {
				t.Errorf("%s frr.conf lacks %q", name, want)
			}
		}
		for _, bad := range []string{"198.51.100.229", "203.0.113.47", "set src 192.0.2.35"} {
			if strings.Contains(conf, bad) {
				t.Errorf("%s frr.conf carries %q (the peer's, or a floating address as source)", name, bad)
			}
		}
		if strings.Contains(conf, "interface dummy-bgp\n ip ospf cost") {
			t.Errorf("%s: the loopback has no cost", name)
		}
	}
	onlyActive, onlyStandby := diff(active, standby)
	wantActive := []string{"  network 203.0.113.128/25", " ip ospf cost 59998"}
	wantStandby := []string{" ip ospf cost 65535"}
	// Four floating interfaces, one cost line each, in the diff once.
	uniq := func(ls []string) []string { slices.Sort(ls); return slices.Compact(ls) }
	if got := uniq(onlyActive); !slices.Equal(got, wantActive) {
		t.Errorf("only in active: %q, want %q", got, wantActive)
	}
	if got := uniq(onlyStandby); !slices.Equal(got, wantStandby) {
		t.Errorf("only in standby: %q, want %q", got, wantStandby)
	}
	if n := strings.Count(active, " ip ospf cost 59998\n"); n != 4 {
		t.Errorf("want 60000 - term on the four floating interfaces, got %d", n)
	}
	if strings.Contains(standby, "\n  network ") {
		t.Error("a standby announces no UE pool")
	}
	if !strings.Contains(standby, "ip prefix-list EASYIMS-EXPORT-V4 seq 5 permit 203.0.113.128/25") {
		t.Error("the export filter exists on both roles")
	}
	if !strings.Contains(noCost, " ip ospf cost 65535\n") || strings.Contains(noCost, "cost 10\n") {
		t.Error("an active node without a recorded cost renders 65535, never a default 10 (the controller corrects it)")
	}
	// The pair link is guarded from learned routes on both roles.
	if !strings.Contains(standby, "permit 203.0.113.31/32 le 32") || !strings.Contains(standby, "permit 203.0.113.48/32 le 32") {
		t.Error("the pair link's /32s are not guarded")
	}
	if strings.Contains(standby, "ospf cost 59998") {
		t.Error("a standby never renders an active cost")
	}
}

// On an HA node FRR never runs OSPF graceful restart, and transit BFD
// needs node.yaml transit_bfd; a single node renders the model as it is.
func TestHARenderFRRNoGracefulRestartBFDGated(t *testing.T) {
	m := haModelA()
	m.Routing.OSPF.GracefulRestart = true
	m.Routing.Transits[0].OSPF.BFD = true
	node := haNodeB()
	conf := RenderFRR(m, FRRInput{HA: &HA{Node: node, Active: true, Cost: ha.FloatingCost(2)}}).Conf
	if strings.Contains(conf, "\n graceful-restart") {
		t.Error("an HA node renders OSPF graceful-restart")
	}
	if strings.Contains(conf, "ip ospf bfd") {
		t.Error("transit BFD rendered without transit_bfd")
	}
	node.TransitBFD = true
	if conf := RenderFRR(m, FRRInput{HA: &HA{Node: node, Active: true, Cost: ha.FloatingCost(2)}}).Conf; !strings.Contains(conf, "interface ens19\n") || !strings.Contains(conf, " ip ospf bfd\n") {
		t.Error("transit_bfd: the transit link runs BFD")
	}
	single := RenderFRR(m, FRRInput{}).Conf
	if !strings.Contains(single, " graceful-restart\n") || !strings.Contains(single, " ip ospf bfd\n") {
		t.Error("a single node renders the model's graceful restart and BFD")
	}
	if !m.Routing.OSPF.GracefulRestart || !m.Routing.Transits[0].OSPF.BFD {
		t.Error("the render changed the caller's model")
	}
}

func TestHAFirewallPairLinkRules(t *testing.T) {
	m := firewallModel(haModelA())
	h := &HA{Node: haNodeB()}
	rs := RenderFirewallHA(m, nil, nil, h)
	for _, want := range []string{
		`ip saddr 198.51.100.229 udp dport 51844 accept comment "HA pair link (WireGuard)"`,
		`iifname "ha0" ip saddr 203.0.113.48 udp dport 7843 accept comment "HA heartbeat"`,
		`ip saddr 192.0.2.229 ip daddr 192.0.2.231 udp dport 7843 accept comment "HA heartbeat (management path)"`,
		`iifname "ha0" ip saddr 203.0.113.48 tcp dport 3306 accept comment "HA MariaDB replication"`,
		`iifname "ha0" ip saddr 203.0.113.48 tcp dport 7845 accept comment "HA file sync"`,
		`iifname "ha0" drop comment "HA pair link: nothing else"`,
	} {
		if !strings.Contains(rs, want) {
			t.Errorf("firewall lacks %s\n%s", want, rs)
		}
	}
	if strings.Contains(rs, "tcp dport 7843") {
		t.Error("the heartbeat is UDP only")
	}
	if strings.Contains(RenderFirewall(m, nil, nil), "ha0") {
		t.Error("a single node's firewall mentions ha0")
	}
}

func TestLoadHA(t *testing.T) {
	dir := t.TempDir()
	oldN, oldA := HANodePath, HAAppliedPath
	t.Cleanup(func() { HANodePath, HAAppliedPath = oldN, oldA })
	HANodePath, HAAppliedPath = filepath.Join(dir, "node.yaml"), filepath.Join(dir, "applied.json")
	if h, err := LoadHA(); h != nil || err != nil {
		t.Fatalf("no node.yaml is a single node: %v %v", h, err)
	}
	yaml := `id: b
hostname: core-b
management: 192.0.2.231
transit: 198.51.100.231
loopback: 203.0.113.30
link: 203.0.113.31
peer:
  id: a
  hostname: core-a
  management: 192.0.2.229
  transit: 198.51.100.229
  loopback: 203.0.113.47
  link: 203.0.113.48
`
	if err := os.WriteFile(HANodePath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadHA(); err == nil || !strings.Contains(err.Error(), "wireguard_public_key") {
		t.Fatalf("a node without the peer's key must not render: %v", err)
	}
	if err := os.WriteFile(HANodePath, []byte(yaml+"  wireguard_public_key: a2V5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := LoadHA()
	if err != nil || h == nil || h.Active || h.Cost != 0 || h.costFor() != ha.CostStandby {
		t.Fatalf("a booted node is a standby: %+v %v", h, err)
	}
	if err := hanode.WriteApplied(HAAppliedPath, hanode.Applied{Active: true, Cost: ha.FloatingCost(7)}); err != nil {
		t.Fatal(err)
	}
	if h, _ := LoadHA(); !h.Active || h.Cost != ha.FloatingCost(7) {
		t.Fatalf("the applied role is read: %+v", h)
	}
	if err := os.WriteFile(HANodePath, []byte("id: c\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if h, err := LoadHA(); err == nil || h != nil {
		t.Fatalf("an invalid node.yaml is an error, never a single node: %v %v", h, err)
	}
}

func TestServiceRendersForTheHost(t *testing.T) {
	s := &Service{}
	m := haModelA()
	got, err := s.render(m)
	if err != nil || !slices.Equal(got, RenderHA(m, nil)) && !slices.Equal(got, Render(m)) {
		t.Fatalf("no HA: %v", err)
	}
	h := &HA{Node: haNodeB()}
	s.haLoad = func() (*HA, error) { return h, nil }
	got, err = s.render(m)
	if err != nil || named(got)[FilePrefix+"ha0.netdev"] == "" {
		t.Fatalf("HA: %v", err)
	}
	if in := (&Service{haLoad: func() (*HA, error) { return h, nil }}).frrInput(t.Context(), m, Admin{}); in.HA != h {
		t.Fatal("deployments render FRR for the node")
	}
}

// Node B renders the model node A saved with its own management address:
// never the peer's (the same address on two hosts).
func TestHAManagementAddressIsTheNodes(t *testing.T) {
	files := named(RenderHA(haModelA(), &HA{Node: haNodeB()}))
	mgmt := files[FilePrefix+"eth0.network"]
	if !strings.Contains(mgmt, "Address=192.0.2.231/24\n") || strings.Contains(mgmt, "192.0.2.229") {
		t.Fatalf("node b's management file:\n%s", mgmt)
	}
	for name, c := range files {
		if err := haNodeB().CheckNetFile(name, c); err != nil {
			t.Errorf("node b's own rendering is refused: %v", err)
		}
	}
}

// The standby renders the replicated model for itself (its identity, no
// floating address, the pair link), never touches FRR, and keeps the change
// only while its management address is still there.
func TestApplyStandby(t *testing.T) {
	h := &HA{Node: haNodeB()}
	m := h.identity(haModelA())
	mgmt := agentapi.NetAddr{CIDR: "192.0.2.231/24", Family: 4, Scope: "global"}
	a := &txAgent{st: agentapi.NetState{Owned: false, Links: []agentapi.NetLink{
		{Name: "eth0", Addresses: []agentapi.NetAddr{mgmt}}, {Name: "ens19"}}}}
	s := &Service{agent: a}
	res, err := s.applyStandby(t.Context(), m, h)
	if err != nil || !res.Changed {
		t.Fatalf("applyStandby: %+v %v", res, err)
	}
	if len(a.applied) != 1 {
		t.Fatalf("%d applies", len(a.applied))
	}
	req := a.applied[0]
	if req.Routing != nil {
		t.Error("the standby rendering touched FRR")
	}
	if !req.Takeover || len(req.Reconfigure) == 0 {
		t.Errorf("a fresh standby takes the network over: takeover %t, reconfigure %v", req.Takeover, req.Reconfigure)
	}
	files := map[string]string{}
	for _, f := range req.Files {
		files[f.Name] = f.Content
		if err := h.Node.CheckNetFile(f.Name, f.Content); err != nil {
			t.Errorf("the agent would refuse %s: %v", f.Name, err)
		}
	}
	if files[FilePrefix+"ha0.netdev"] == "" || !strings.Contains(files[FilePrefix+"ens19.network"], "198.51.100.231/24") {
		t.Errorf("files: %v", slices.Collect(maps.Keys(files)))
	}
	if a.txs[0].Status != "committed" {
		t.Fatalf("not kept: %s", a.txs[0].Status)
	}
	// Again with the files in place: nothing to do.
	a.st.Owned = true
	for _, f := range req.Files {
		a.st.ManagedFiles = append(a.st.ManagedFiles, agentapi.NetFile{Name: f.Name, Content: f.Content})
	}
	if res, err := s.applyStandby(t.Context(), m, h); err != nil || res.Changed || len(a.applied) != 1 {
		t.Fatalf("second run: %+v %v (%d applies)", res, err, len(a.applied))
	}
}

func TestApplyStandbyRollsBackWithoutManagement(t *testing.T) {
	h := &HA{Node: haNodeB()}
	a := &txAgent{st: agentapi.NetState{Owned: true, Links: []agentapi.NetLink{{Name: "eth0"}, {Name: "ens19"}}}}
	s := &Service{agent: a}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.applyStandby(ctx, h.identity(haModelA()), h); err == nil {
		t.Fatal("kept a change that lost the management address")
	}
	if a.txs[0].Status != "rolled_back" {
		t.Fatalf("status %s, want rolled_back", a.txs[0].Status)
	}
}

func TestApplyStandbyRefusesMissingInterfaces(t *testing.T) {
	h := &HA{Node: haNodeB()}
	a := &txAgent{st: agentapi.NetState{Owned: true, Links: []agentapi.NetLink{{Name: "eth0"}}}}
	s := &Service{agent: a}
	if _, err := s.applyStandby(t.Context(), h.identity(haModelA()), h); err == nil || !strings.Contains(err.Error(), "ens19") {
		t.Fatalf("err %v, want the missing interface named", err)
	}
	if len(a.applied) != 0 {
		t.Fatal("applied despite a missing interface")
	}
}

// The firewall render owns only its own table: it never flushes the
// ruleset and never touches the HA controller's egress guard table.
func TestFirewallNeverTouchesTheGuard(t *testing.T) {
	m := firewallModel(haModelA())
	for name, rs := range map[string]string{
		"single": RenderFirewall(m, nil, nil),
		"ha":     RenderFirewallHA(m, nil, nil, &HA{Node: haNodeB()}),
	} {
		if rs == "" {
			t.Fatalf("%s: no ruleset", name)
		}
		for _, l := range strings.Split(rs, "\n") {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "flush ruleset") || strings.Contains(l, "ha-guard") {
				t.Errorf("%s firewall: %q", name, l)
			}
			if (strings.HasPrefix(l, "delete table") || strings.HasPrefix(l, "flush table")) && l != "delete table inet easyims" {
				t.Errorf("%s firewall touches another table: %q", name, l)
			}
		}
	}
}

// The role's FRR files carry the daemons file a deployment would write: a
// standby rendering of an OSPF model turns ospfd on (RoleFiles passes it to
// the controller's FRR apply; a freshly joined node b had ospfd off).
func TestHARoleDaemons(t *testing.T) {
	for name, h := range map[string]*HA{
		"standby": {Node: haNodeB()},
		"active":  {Node: haNodeB(), Active: true, Cost: 59999},
	} {
		d := RenderFRR(haModelA(), FRRInput{HA: h}).Daemons
		if !strings.Contains(d, "\nospfd=yes\n") {
			t.Errorf("%s: daemons without ospfd=yes:\n%s", name, d)
		}
	}
}

// The model is the pair's: its ethernet interfaces carry the NIC MACs of the
// node it was planned on. On node b they pinned node a's MACs, so at its
// first reboot node b's management NIC kept the kernel's name (ens18, no
// address). Node b's files pin its own MACs; an interface it has no NIC for
// gets no pin; a node file without macs (older build) keeps the model's.
func TestHAIdentityPinsThisNodesMACs(t *testing.T) {
	m := haModelA()
	for i := range m.Interfaces {
		switch m.Interfaces[i].Name {
		case "eth0":
			m.Interfaces[i].MAC = "02:00:00:00:0a:01"
		case "ens19":
			m.Interfaces[i].MAC = "02:00:00:00:0a:02"
		}
	}
	n := haNodeB()
	n.MACs = map[string]string{"eth0": "02:00:00:00:0B:01"}
	files := named(RenderHA(m, &HA{Node: n}))
	if c := files[FilePrefix+"eth0.link"]; !strings.Contains(c, "PermanentMACAddress=02:00:00:00:0b:01\n") {
		t.Errorf("eth0.link pins %q, want node b's own MAC", c)
	}
	if c, ok := files[FilePrefix+"ens19.link"]; ok {
		t.Errorf("ens19 (no NIC recorded on node b) pinned:\n%s", c)
	}
	for name, c := range files {
		if strings.Contains(c, "02:00:00:00:0a:01") || strings.Contains(c, "02:00:00:00:0a:02") {
			t.Errorf("%s pins node a's MAC", name)
		}
	}
	if m.Interfaces[0].MAC == "" {
		t.Error("the model itself changed")
	}
	n.MACs = nil
	if c := named(RenderHA(m, &HA{Node: n}))[FilePrefix+"eth0.link"]; !strings.Contains(c, "02:00:00:00:0a:01") {
		t.Errorf("a node file without macs: eth0.link %q", c)
	}
}
