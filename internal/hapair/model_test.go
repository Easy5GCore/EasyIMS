package hapair

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/network"
)

func modelNode() hanode.Node {
	a := netip.MustParseAddr
	return Node(
		Identity{ID: hanode.A, Hostname: "ims-a", Management: a("192.0.2.10"), Transit: a("198.51.100.10"), Loopback: a("203.0.113.10"), Link: a("203.0.113.20")},
		Identity{ID: hanode.B, Hostname: "ims-b", Management: a("192.0.2.11"), Transit: a("198.51.100.11"), Loopback: a("203.0.113.11"), Link: a("203.0.113.21")})
}

func l3Model(via ...string) network.Model {
	return network.Model{
		Interfaces: []network.Interface{
			{Name: "dummy-ims", Kind: network.KindDummy, Addresses: []string{"203.0.113.50/32"}},
		},
		Routing: &network.Routing{Advertise: []network.Advertised{
			{Prefix: "203.0.113.50/32", Kind: network.AdvServiceAddress, Interface: "dummy-ims", Via: via},
		}},
	}
}

func TestCheckModelOSPFOnlyIsAccepted(t *testing.T) {
	if err := CheckModel(l3Model(network.ProtoOSPF), modelNode()); err != nil {
		t.Fatal(err)
	}
}

func TestCheckModelRefusesFloatingOverBGP(t *testing.T) {
	err := CheckModel(l3Model(network.ProtoOSPF, network.ProtoBGP), modelNode())
	if err == nil || !strings.Contains(err.Error(), "203.0.113.50/32") || !strings.Contains(err.Error(), "BGP") {
		t.Fatalf("got %v", err)
	}
}

func TestCheckModelRefusesL2(t *testing.T) {
	m := network.Model{Interfaces: []network.Interface{{Name: "eth0", Kind: network.KindEthernet, Addresses: []string{"192.0.2.60/24"}}}}
	err := CheckModel(m, modelNode())
	if err == nil || !strings.Contains(err.Error(), "L2") {
		t.Fatalf("got %v", err)
	}
}

func TestEnvCheckModelHook(t *testing.T) {
	e := &Env{}
	if checked, err := e.CheckModel(context.Background(), modelNode()); checked || err != nil {
		t.Fatalf("no reader: %v %v", checked, err)
	}
	m := l3Model(network.ProtoBGP)
	e.Model = func(context.Context) (*network.Model, error) { return &m, nil }
	if _, err := e.CheckModel(context.Background(), modelNode()); err == nil {
		t.Fatal("BGP-announced floating address accepted")
	}
	e.Model = func(context.Context) (*network.Model, error) { return nil, nil }
	if checked, err := e.CheckModel(context.Background(), modelNode()); checked || err != nil {
		t.Fatalf("no model: %v %v", checked, err)
	}
}
