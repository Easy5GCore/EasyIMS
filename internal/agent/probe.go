package agent

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"syscall"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// probeWait is how long the kernel gets to resolve the probed addresses.
const probeWait = 1200 * time.Millisecond

// neighLive are the neighbour states that mean a machine answered ARP.
const neighLive = netlink.NUD_REACHABLE | netlink.NUD_STALE | netlink.NUD_DELAY | netlink.NUD_PROBE | netlink.NUD_PERMANENT

// neighInUse picks, from a neighbour table, the wanted addresses that have a
// live entry with a hardware address.
func neighInUse(table []netlink.Neigh, want map[netip.Addr]bool) []string {
	out := []string{}
	for _, n := range table {
		a, ok := netip.AddrFromSlice(n.IP)
		if !ok {
			continue
		}
		a = a.Unmap()
		if want[a] && n.State&neighLive != 0 && len(n.HardwareAddr) > 0 {
			out = append(out, a.String())
		}
	}
	sort.Strings(out)
	return out
}

// checkProbe validates a probe request: a known interface and at most
// MaxProbeAddresses IPv4 addresses, each inside one of the interface's
// subnets (the probe never leaves the segment).
func checkProbe(req agentapi.NetProbeRequest, ifaceSubnets []netip.Prefix) (map[netip.Addr]bool, error) {
	if len(req.Addresses) == 0 || len(req.Addresses) > agentapi.MaxProbeAddresses {
		return nil, badReq{errors.New("probe between 1 and 64 addresses")}
	}
	want := map[netip.Addr]bool{}
	for _, s := range req.Addresses {
		a, err := netip.ParseAddr(s)
		if err != nil || !a.Is4() {
			return nil, badReq{errors.New(s + " is not an IPv4 address")}
		}
		in := false
		for _, p := range ifaceSubnets {
			in = in || p.Contains(a)
		}
		if !in {
			return nil, badReq{errors.New(s + " is not in a subnet of " + req.Interface)}
		}
		want[a] = true
	}
	return want, nil
}

func (s *Server) handleNetProbe(w http.ResponseWriter, r *http.Request) {
	var req agentapi.NetProbeRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	link, err := netlink.LinkByName(req.Interface)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "net_probe", badReq{errors.New("no such interface: " + req.Interface)})
		return
	}
	var subnets []netip.Prefix
	if addrs, err := netlink.AddrList(link, netlink.FAMILY_V4); err == nil {
		for _, a := range addrs {
			if p, ok := netip.AddrFromSlice(a.IP); ok {
				ones, _ := a.Mask.Size()
				subnets = append(subnets, netip.PrefixFrom(p.Unmap(), ones).Masked())
			}
		}
	}
	want, err := checkProbe(req, subnets)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "net_probe", err)
		return
	}
	nudge(r.Context(), req.Interface, want)
	table, err := netlink.NeighList(link.Attrs().Index, netlink.FAMILY_V4)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "net_probe", err)
		return
	}
	writeJSON(w, agentapi.NetProbeResponse{InUse: neighInUse(table, want)})
}

// nudge makes the kernel ARP for every address: it sends one byte of UDP to
// the discard port, bound to the interface so it can't take another route.
func nudge(ctx context.Context, iface string, addrs map[netip.Addr]bool) {
	d := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) { serr = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, iface) }); err != nil {
			return err
		}
		return serr
	}}
	for a := range addrs {
		if conn, err := d.DialContext(ctx, "udp4", net.JoinHostPort(a.String(), "9")); err == nil {
			_, _ = conn.Write([]byte{0})
			_ = conn.Close()
		}
	}
	select {
	case <-ctx.Done():
	case <-time.After(probeWait):
	}
}
