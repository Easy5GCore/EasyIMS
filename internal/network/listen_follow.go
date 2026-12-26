package network

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Listen-follow (EasyManager api-coverage-audit 2.3). When a change moves the
// address the web UI and API listen on, the agent rewrites http.listen in the
// same transaction and the API listens on the old and the new address until
// the confirm, which must arrive on the NEW one: it proves the new path works.

// listenFollow returns the move of the UI's listen address that the change
// from old to m implies, or nil when the address stays (or cannot be followed:
// the interface is gone, on DHCP, or has no address of the same family).
func (s *Service) listenFollow(ctx context.Context, old, m Model) *agentapi.ListenFollow {
	ui := s.services(ctx).UIListen
	host, port, err := net.SplitHostPort(ui)
	if err != nil {
		return nil
	}
	cur, err := netip.ParseAddr(host)
	if err != nil || cur.IsLoopback() || cur.IsUnspecified() {
		return nil
	}
	var oi *Interface
	for i := range old.Interfaces {
		for _, c := range old.Interfaces[i].Addresses {
			if p, err := netip.ParsePrefix(c); err == nil && p.Addr() == cur {
				oi = &old.Interfaces[i]
			}
		}
	}
	if oi == nil {
		return nil
	}
	ni := m.Find(oi.Name)
	if ni == nil || !ni.Enabled || ni.DHCP4 && cur.Is4() || (ni.DHCP6 || ni.AcceptRA) && cur.Is6() {
		return nil
	}
	var next netip.Addr
	for _, c := range ni.Addresses {
		p, err := netip.ParsePrefix(c)
		if err != nil || p.Addr().Is4() != cur.Is4() {
			continue
		}
		if p.Addr() == cur {
			return nil // the address stays
		}
		if !next.IsValid() {
			next = p.Addr()
		}
	}
	if !next.IsValid() {
		return nil
	}
	return &agentapi.ListenFollow{From: ui, To: net.JoinHostPort(next.String(), port)}
}

// ErrConfirmAddress is the confirm of a re-addressed node that came in on the
// wrong address.
var ErrConfirmAddress = errors.New("the confirm must arrive on the new management address")

// checkConfirmAddr applies oscfg's window to a confirm: with a listen move
// pending, the connection must have reached the node on the new address.
// A caller with no connection (an in-process call) is not checked.
func checkConfirmAddr(ctx context.Context, lf *agentapi.ListenFollow, created, now time.Time) error {
	la, ok := ctx.Value(http.LocalAddrContextKey).(net.Addr)
	if lf == nil || !ok {
		return nil
	}
	local := addrOf(la)
	if !local.IsValid() {
		return nil
	}
	from, to := hostAddr(lf.From), hostAddr(lf.To)
	if !from.IsValid() || !to.IsValid() {
		return nil
	}
	oldM := oscfg.Management{Interface: "mgmt", Addresses: []string{netip.PrefixFrom(from, from.BitLen()).String()}}
	newM := oscfg.Management{Interface: "mgmt", Addresses: []string{netip.PrefixFrom(to, to.BitLen()).String()}}
	c, err := oscfg.PlanChange(oldM, newM)
	if err != nil {
		return nil
	}
	if err := oscfg.OpenWindow(c, created, 0).Confirm(local, now); err != nil {
		if errors.Is(err, oscfg.ErrWrongAddress) {
			return fmt.Errorf("%w (%s): confirm on https://%s", ErrConfirmAddress, local, lf.To)
		}
		return nil // the window's own timing is the agent's deadline, which it checks
	}
	return nil
}

func addrOf(a net.Addr) netip.Addr {
	if ta, ok := a.(*net.TCPAddr); ok {
		ip, _ := netip.AddrFromSlice(ta.IP)
		return ip.Unmap()
	}
	host, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return netip.Addr{}
	}
	ip, _ := netip.ParseAddr(host)
	return ip.Unmap()
}

func hostAddr(hostport string) netip.Addr {
	h, _, err := net.SplitHostPort(hostport)
	if err != nil {
		return netip.Addr{}
	}
	a, _ := netip.ParseAddr(h)
	return a.Unmap()
}
