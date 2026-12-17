package agent

import (
	"net"
	"net/netip"
	"slices"
	"testing"

	"github.com/vishvananda/netlink"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func TestNeighInUse(t *testing.T) {
	mac := net.HardwareAddr{0x02, 0, 0, 0, 0, 1}
	table := []netlink.Neigh{
		{IP: net.ParseIP("10.100.0.2"), State: netlink.NUD_REACHABLE, HardwareAddr: mac},
		{IP: net.ParseIP("10.100.0.3"), State: netlink.NUD_FAILED},
		{IP: net.ParseIP("10.100.0.4"), State: netlink.NUD_INCOMPLETE},
		{IP: net.ParseIP("10.100.0.5"), State: netlink.NUD_STALE, HardwareAddr: mac},
		{IP: net.ParseIP("10.100.0.9"), State: netlink.NUD_REACHABLE, HardwareAddr: mac}, // not asked about
	}
	want := map[netip.Addr]bool{}
	for _, a := range []string{"10.100.0.2", "10.100.0.3", "10.100.0.4", "10.100.0.5"} {
		want[netip.MustParseAddr(a)] = true
	}
	if got := neighInUse(table, want); !slices.Equal(got, []string{"10.100.0.2", "10.100.0.5"}) {
		t.Errorf("in use = %v", got)
	}
}

func TestCheckProbe(t *testing.T) {
	sub := []netip.Prefix{netip.MustParsePrefix("10.100.0.0/24")}
	ok := agentapi.NetProbeRequest{Interface: "eth1", Addresses: []string{"10.100.0.7"}}
	if _, err := checkProbe(ok, sub); err != nil {
		t.Errorf("valid probe refused: %v", err)
	}
	for name, req := range map[string]agentapi.NetProbeRequest{
		"empty":   {Interface: "eth1"},
		"outside": {Interface: "eth1", Addresses: []string{"192.0.2.1"}},
		"v6":      {Interface: "eth1", Addresses: []string{"2001:db8::1"}},
		"junk":    {Interface: "eth1", Addresses: []string{"nope"}},
	} {
		if _, err := checkProbe(req, sub); err == nil {
			t.Errorf("%s probe accepted", name)
		}
	}
	many := agentapi.NetProbeRequest{Interface: "eth1"}
	for i := 0; i <= agentapi.MaxProbeAddresses; i++ {
		many.Addresses = append(many.Addresses, "10.100.0.7")
	}
	if _, err := checkProbe(many, sub); err == nil {
		t.Error("an oversized probe was accepted")
	}
}
