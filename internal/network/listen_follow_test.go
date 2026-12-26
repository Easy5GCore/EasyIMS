package network

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func lfService(ui string) *Service {
	return &Service{services: func(context.Context) Services { return Services{UIListen: ui} }}
}

func mgmtModel(addrs ...string) Model {
	return Model{Interfaces: []Interface{{Name: "mgmt", Kind: KindEthernet, Enabled: true, Addresses: addrs}}}
}

func TestListenFollowPlan(t *testing.T) {
	ctx := context.Background()
	s := lfService("192.0.2.10:8443")
	old := mgmtModel("192.0.2.10/24")
	if lf := s.listenFollow(ctx, old, mgmtModel("192.0.2.20/24")); lf == nil || lf.From != "192.0.2.10:8443" || lf.To != "192.0.2.20:8443" {
		t.Fatalf("a new address: %+v", lf)
	}
	if lf := s.listenFollow(ctx, old, mgmtModel("192.0.2.20/24", "192.0.2.10/24")); lf != nil {
		t.Errorf("the old address stays: %+v", lf)
	}
	if lf := s.listenFollow(ctx, old, Model{Interfaces: []Interface{{Name: "mgmt", Kind: KindEthernet, Enabled: true, DHCP4: true}}}); lf != nil {
		t.Errorf("DHCP cannot be followed: %+v", lf)
	}
	if lf := s.listenFollow(ctx, old, Model{}); lf != nil {
		t.Errorf("the interface is gone: %+v", lf)
	}
	if lf := lfService("127.0.0.1:8443").listenFollow(ctx, old, mgmtModel("192.0.2.20/24")); lf != nil {
		t.Errorf("a loopback listener has nothing to follow: %+v", lf)
	}
	if lf := lfService("").listenFollow(ctx, old, mgmtModel("192.0.2.20/24")); lf != nil {
		t.Errorf("no listener known: %+v", lf)
	}
	// IPv6 follows IPv6 only.
	v6 := lfService("[2001:db8::10]:8443").listenFollow(ctx, mgmtModel("2001:db8::10/64", "192.0.2.10/24"), mgmtModel("192.0.2.99/24", "2001:db8::20/64"))
	if v6 == nil || v6.To != "[2001:db8::20]:8443" {
		t.Errorf("ipv6: %+v", v6)
	}
}

func withLocal(addr string) context.Context {
	h, p, _ := net.SplitHostPort(addr)
	ip := net.ParseIP(h)
	port := 8443
	_ = p
	return context.WithValue(context.Background(), http.LocalAddrContextKey, net.Addr(&net.TCPAddr{IP: ip, Port: port}))
}

// The confirm of a re-addressed node proves the new path: on the old address
// it is refused, on the new one it passes.
func TestConfirmMustComeOnTheNewAddress(t *testing.T) {
	lf := &agentapi.ListenFollow{From: "192.0.2.10:8443", To: "192.0.2.20:8443"}
	now := time.Now()
	if err := checkConfirmAddr(withLocal("192.0.2.10:8443"), lf, now, now); !errors.Is(err, ErrConfirmAddress) {
		t.Fatalf("confirm on the old address: %v", err)
	}
	if err := checkConfirmAddr(withLocal("192.0.2.20:8443"), lf, now, now); err != nil {
		t.Fatalf("confirm on the new address: %v", err)
	}
	if err := checkConfirmAddr(withLocal("192.0.2.77:8443"), lf, now, now); !errors.Is(err, ErrConfirmAddress) {
		t.Fatalf("confirm on a third address: %v", err)
	}
	// A change without a listen move, and an in-process call, are not checked.
	if err := checkConfirmAddr(withLocal("192.0.2.10:8443"), nil, now, now); err != nil {
		t.Fatalf("no move: %v", err)
	}
	if err := checkConfirmAddr(context.Background(), lf, now, now); err != nil {
		t.Fatalf("no connection: %v", err)
	}
}
