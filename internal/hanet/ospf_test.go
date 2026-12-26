package hanet

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/network"
)

// The router sample is FRR 10.5.1's real output (`show ip ospf database
// router json`) from a core node, with the addresses replaced by
// documentation ranges: the node's transit address is 198.51.100.229, its
// floating addresses 192.0.2.30-47, the DR 203.0.113.201 and the BDR
// 198.51.100.2.
func sample(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRoutingFromVtysh(t *testing.T) {
	h, n := newHost(t)
	n.node.Transit = netip.MustParseAddr("198.51.100.229")
	n.node.Peer.Transit = netip.MustParseAddr("198.51.100.2")
	h.out["vtysh -c show ip ospf database router json"] = sample(t, "ospf-database-router.json")
	h.out["vtysh -c show ip ospf database network json"] = sample(t, "ospf-database-network.json")
	h.out["vtysh -c show ip ospf interface json"] = `{"interfaces":{"ens19":{"ipAddress":"198.51.100.229","drId":"203.0.113.201"}}}`
	n.src = srcFunc(func(r network.HA) network.RoleFiles {
		if r.Active {
			t.Error("the floating set is read for an active view")
		}
		return network.RoleFiles{Floating: map[string][]string{"x.network": {"192.0.2.32/32", "192.0.2.30/32"}}}
	})
	h.extra["dummy-x"] = []netip.Prefix{netip.MustParsePrefix("192.0.2.32/32"), netip.MustParsePrefix("203.0.113.30/32")}
	r, err := n.Routing(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.LSDB.Routers) != 6 || len(r.LSDB.Networks) != 2 || r.DR != netip.MustParseAddr("203.0.113.201") {
		t.Fatalf("routing %d/%d DR %s", len(r.LSDB.Routers), len(r.LSDB.Networks), r.DR)
	}
	if !slices.Equal(r.Floating, []netip.Addr{netip.MustParseAddr("192.0.2.30"), netip.MustParseAddr("192.0.2.32")}) {
		t.Fatalf("floating %v", r.Floating)
	}
	if !slices.Equal(r.Local, []netip.Addr{netip.MustParseAddr("192.0.2.32")}) {
		t.Fatalf("local floating addresses %v", r.Local)
	}
	// ospfd down: an unknown reading.
	delete(h.out, "vtysh -c show ip ospf database network json")
	failing := &answers{h: h, fail: "vtysh -c show ip ospf database network json"}
	n.run = failing
	if _, err := n.Routing(t.Context()); err == nil {
		t.Fatal("a failed vtysh read must be an unknown reading")
	}
}

// answers is the host, except that one command fails.
type answers struct {
	h    *host
	fail string
}

func (a *answers) Run(ctx context.Context, name string, args ...string) (string, error) {
	if name+" "+strings.Join(args, " ") == a.fail {
		return "", errors.New("vtysh: ospfd is not running")
	}
	return a.h.Run(ctx, name, args...)
}
