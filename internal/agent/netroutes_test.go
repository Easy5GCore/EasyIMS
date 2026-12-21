package agent

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

const ens19Before = `# Managed by EasyIMS.
[Match]
Name=ens19

[Network]
Address=192.0.2.220/25
Gateway=192.0.2.1
Gateway=2001:db8::1

[Route]
Destination=198.51.100.0/26
Gateway=192.0.2.229
Metric=4194304000

[Route]
Destination=198.51.100.64/26
Gateway=192.0.2.229
Metric=4194304000

[Route]
Destination=203.0.113.0/24
Gateway=192.0.2.2
GatewayOnLink=yes
Table=100

[Route]
Destination=2001:db8:5::/48
Gateway=2001:db8::2
`

// The pool fallbacks left the file (they moved into FRR); the rest stays.
const ens19After = `# Managed by EasyIMS.
[Match]
Name=ens19

[Network]
Address=192.0.2.220/25
Gateway=192.0.2.1
Gateway=2001:db8::1

[Route]
Destination=203.0.113.0/24
Gateway=192.0.2.2
GatewayOnLink=yes
Table=100

[Route]
Destination=2001:db8:5::/48
Gateway=2001:db8::2
`

func TestNetworkRoutes(t *testing.T) {
	rs := networkRoutes(ens19Before)
	got := map[string]bool{}
	for _, r := range rs {
		got[r.key()] = true
	}
	for _, want := range []string{
		"ens19 198.51.100.0/26 192.0.2.229 4194304000 254",
		"ens19 198.51.100.64/26 192.0.2.229 4194304000 254",
		"ens19 203.0.113.0/24 192.0.2.2 0 100",
		"ens19 2001:db8:5::/48 2001:db8::2 1024 254",
		"ens19 0.0.0.0/0 192.0.2.1 0 254",
		"ens19 ::/0 2001:db8::1 1024 254",
	} {
		if !got[want] {
			t.Errorf("missing %q in %v", want, got)
		}
	}
	if len(rs) != 6 {
		t.Errorf("%d routes, want 6", len(rs))
	}
	// No single link name: nothing (a wildcard file is not EasyIMS's).
	if rs := networkRoutes("[Match]\nName=en*\n\n[Route]\nDestination=198.51.100.0/24\nGateway=192.0.2.1\n"); len(rs) != 0 {
		t.Errorf("wildcard match: %v", rs)
	}
	// Gateway=_dhcp4 is networkd's own.
	if rs := networkRoutes("[Match]\nName=eth0\n\n[Route]\nGateway=_dhcp4\n"); len(rs) != 0 {
		t.Errorf("_dhcp4: %v", rs)
	}
}

func TestDroppedRoutes(t *testing.T) {
	before := map[string]string{"05-easyims-ens19.network": ens19Before, "05-easyims-ens19.link": "[Match]\nName=ens19\n"}
	after := map[string]string{"05-easyims-ens19.network": ens19After}
	d := droppedRoutes(before, after)
	if len(d) != 2 {
		t.Fatalf("dropped %v, want the two pool fallbacks", d)
	}
	for _, r := range d {
		if r.Gateway != netip.MustParseAddr("192.0.2.229") || r.Metric != 4194304000 {
			t.Errorf("dropped %+v", r)
		}
	}
	// A file removed altogether drops all its routes.
	if d := droppedRoutes(before, map[string]string{}); len(d) != 6 {
		t.Errorf("file removed: %d dropped, want 6", len(d))
	}
	// Nothing changed: nothing dropped.
	if d := droppedRoutes(before, before); len(d) != 0 {
		t.Errorf("no change: %v", d)
	}
}

func TestStaleRoute(t *testing.T) {
	r := fileRoute{Link: "ens19", Destination: netip.MustParsePrefix("198.51.100.0/26"),
		Gateway: netip.MustParseAddr("192.0.2.229"), Metric: 4194304000, Table: unix.RT_TABLE_MAIN}
	_, dst, _ := net.ParseCIDR("198.51.100.0/26")
	k := netlink.Route{LinkIndex: 3, Dst: dst, Gw: net.ParseIP("192.0.2.229"), Priority: 4194304000,
		Table: unix.RT_TABLE_MAIN, Protocol: unix.RTPROT_STATIC, Type: unix.RTN_UNICAST}
	if !staleRoute(k, r, 3) {
		t.Fatal("networkd's own route not matched")
	}
	for name, mut := range map[string]func(*netlink.Route){
		"bgp":            func(k *netlink.Route) { k.Protocol = unix.RTPROT_BGP },
		"zebra static":   func(k *netlink.Route) { k.Protocol = 196 },
		"by hand (boot)": func(k *netlink.Route) { k.Protocol = unix.RTPROT_BOOT },
		"other link":     func(k *netlink.Route) { k.LinkIndex = 4 },
		"other metric":   func(k *netlink.Route) { k.Priority = 20 },
		"other gateway":  func(k *netlink.Route) { k.Gw = net.ParseIP("192.0.2.230") },
		"other table":    func(k *netlink.Route) { k.Table = 100 },
		"blackhole":      func(k *netlink.Route) { k.Type = unix.RTN_BLACKHOLE },
		"other prefix": func(k *netlink.Route) {
			_, d, _ := net.ParseCIDR("198.51.100.0/25")
			k.Dst = d
		},
	} {
		kk := k
		mut(&kk)
		if staleRoute(kk, r, 3) {
			t.Errorf("%s: matched", name)
		}
	}
	// A default route: the kernel reports no destination.
	def := fileRoute{Link: "ens19", Destination: netip.MustParsePrefix("0.0.0.0/0"),
		Gateway: netip.MustParseAddr("192.0.2.1"), Table: unix.RT_TABLE_MAIN}
	kd := netlink.Route{LinkIndex: 3, Gw: net.ParseIP("192.0.2.1"), Table: unix.RT_TABLE_MAIN,
		Protocol: unix.RTPROT_STATIC, Type: unix.RTN_UNICAST}
	if !staleRoute(kd, def, 3) {
		t.Error("default route not matched")
	}
}

// TestRemoveStaleRoutesLive runs against the kernel: root, and only with
// EASYIMS_LIVE_ROUTES=1 (it adds and removes a dummy link, easyimstest0).
func TestRemoveStaleRoutesLive(t *testing.T) {
	if os.Getenv("EASYIMS_LIVE_ROUTES") != "1" || os.Geteuid() != 0 {
		t.Skip("set EASYIMS_LIVE_ROUTES=1 and run as root")
	}
	la := netlink.NewLinkAttrs()
	la.Name = "easyimstest0"
	if err := netlink.LinkAdd(&netlink.Dummy{LinkAttrs: la}); err != nil {
		t.Fatal(err)
	}
	l, _ := netlink.LinkByName(la.Name)
	t.Cleanup(func() { _ = netlink.LinkDel(l) })
	_ = netlink.LinkSetUp(l)
	addr, _ := netlink.ParseAddr("192.0.2.1/24")
	if err := netlink.AddrAdd(l, addr); err != nil {
		t.Fatal(err)
	}
	add := func(dst string, proto netlink.RouteProtocol, metric int) {
		_, d, _ := net.ParseCIDR(dst)
		if err := netlink.RouteAdd(&netlink.Route{LinkIndex: l.Attrs().Index, Dst: d, Gw: net.ParseIP("192.0.2.2"),
			Priority: metric, Protocol: proto, Table: unix.RT_TABLE_MAIN}); err != nil {
			t.Fatal(err)
		}
	}
	add("198.51.100.0/26", unix.RTPROT_STATIC, 4194304000) // networkd's, left behind
	add("198.51.100.0/26", unix.RTPROT_BGP, 20)            // FRR's
	add("198.51.100.64/26", unix.RTPROT_BOOT, 4194304000)  // by hand
	before := map[string]string{"05-easyims-easyimstest0.network": "[Match]\nName=easyimstest0\n\n[Route]\nDestination=198.51.100.0/26\nGateway=192.0.2.2\nMetric=4194304000\n\n[Route]\nDestination=198.51.100.64/26\nGateway=192.0.2.2\nMetric=4194304000\n"}
	removed, errs := removeStaleRoutes(droppedRoutes(before, map[string]string{}))
	if len(errs) > 0 || len(removed) != 1 {
		t.Fatalf("removed %v errs %v", removed, errs)
	}
	ks, _ := netlink.RouteList(l, netlink.FAMILY_V4)
	var left []string
	for _, k := range ks {
		if k.Dst != nil && k.Gw != nil {
			left = append(left, fmt.Sprintf("%s proto %d metric %d", k.Dst, k.Protocol, k.Priority))
		}
	}
	if len(left) != 2 {
		t.Errorf("left %v, want FRR's and the hand-made route", left)
	}
}

// A floating fallback losing to the learned route is not an error.
func TestFRRErrorLinesFloatingStatic(t *testing.T) {
	out := "[NZTXV-H7AQ5] route_notify_owner: Route 198.51.100.0/26 over-ridden by better route for table: 254\n" +
		"[XXXXX-XXXXX] bgp: neighbor 192.0.2.1 something failed\n"
	got := frrErrorLines(out)
	if len(got) != 1 || !strings.Contains(got[0], "something failed") {
		t.Errorf("lines %q", got)
	}
}
