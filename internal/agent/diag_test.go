package agent

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func route(t *testing.T, get, match, def string) *agentapi.DiagRoute {
	t.Helper()
	rt := &agentapi.DiagRoute{Address: "10.100.0.5"}
	parseRoute(rt, json.RawMessage(get), json.RawMessage(match), json.RawMessage(def))
	return rt
}

const defRoute = `[{"dst":"default","gateway":"192.0.2.1","dev":"eth0","protocol":"static","metric":100}]`

func TestRouteSources(t *testing.T) {
	// The incident: no route to the peer's /32, so the default route on
	// the management interface carries it.
	rt := route(t, `[{"dst":"10.100.0.5","gateway":"192.0.2.1","dev":"eth0"}]`,
		`[{"dst":"default","gateway":"192.0.2.1","dev":"eth0","protocol":"static","metric":100}]`, defRoute)
	if rt.Source != "default" || !rt.Default || !rt.ViaMgmt || rt.MgmtInterface != "eth0" {
		t.Fatalf("default route: %+v", rt)
	}
	// Learned over OSPF on a transit interface.
	rt = route(t, `[{"dst":"10.100.0.5","gateway":"10.9.0.1","dev":"vlan253"}]`,
		`[{"dst":"default","gateway":"192.0.2.1","dev":"eth0","protocol":"static","metric":100},{"dst":"10.100.0.5","gateway":"10.9.0.1","dev":"vlan253","protocol":"ospf","metric":20}]`, defRoute)
	if rt.Source != "ospf" || rt.Default || rt.ViaMgmt || rt.Interface != "vlan253" || rt.Gateway != "10.9.0.1" {
		t.Fatalf("ospf route: %+v", rt)
	}
	// Connected, even on the management interface, is not flagged.
	rt = route(t, `[{"dst":"192.0.2.9","dev":"eth0","prefsrc":"192.0.2.2"}]`,
		`[{"dst":"192.0.2.0/24","dev":"eth0","protocol":"kernel","scope":"link"},{"dst":"default","gateway":"192.0.2.1","dev":"eth0","metric":100}]`, defRoute)
	if rt.Source != "connected" || rt.ViaMgmt {
		t.Fatalf("connected route: %+v", rt)
	}
	// The longest prefix wins, BGP.
	rt = route(t, `[{"dst":"10.100.0.5","gateway":"10.9.0.1","dev":"vlan253"}]`,
		`[{"dst":"10.0.0.0/8","gateway":"10.9.0.1","dev":"vlan253","protocol":"static"},{"dst":"10.100.0.0/24","gateway":"10.9.0.1","dev":"vlan253","protocol":"bgp"}]`, defRoute)
	if rt.Source != "bgp" || rt.Prefix != "10.100.0.0/24" {
		t.Fatalf("bgp route: %+v", rt)
	}
}

func TestDiagCause(t *testing.T) {
	tg := agentapi.DiagTarget{ID: "x", Host: "pcrf.epc.example.net", Port: 3868, Proto: "tcp"}
	def := &agentapi.DiagRoute{Address: "10.100.0.5", Interface: "eth0", Gateway: "192.0.2.1", Source: "default", Default: true, ViaMgmt: true, MgmtInterface: "eth0"}
	lvl, c := diagCause(agentapi.DiagResult{Route: def, Connect: &agentapi.DiagConnect{Proto: "tcp", Port: 3868, Result: "timeout"}}, tg)
	if lvl != "err" || !strings.Contains(c, "default route") || !strings.Contains(c, "management") || !strings.Contains(c, "OSPF") {
		t.Fatalf("%s %s", lvl, c)
	}
	ospf := &agentapi.DiagRoute{Address: "10.100.0.5", Interface: "vlan253", Gateway: "10.9.0.1", Source: "ospf"}
	_, c = diagCause(agentapi.DiagResult{Route: ospf, Connect: &agentapi.DiagConnect{Proto: "tcp", Port: 3868, Result: "refused"}}, tg)
	if !strings.Contains(c, "nothing listens") {
		t.Fatal(c)
	}
	_, c = diagCause(agentapi.DiagResult{Route: ospf, Connect: &agentapi.DiagConnect{Proto: "tcp", Port: 3868, Result: "timeout"}}, tg)
	if !strings.Contains(c, "No answer") || !strings.Contains(c, "firewall") {
		t.Fatal(c)
	}
	lvl, c = diagCause(agentapi.DiagResult{Route: ospf, Connect: &agentapi.DiagConnect{Proto: "tcp", Port: 3868, Result: "ok"}}, tg)
	if lvl != "warn" || !strings.Contains(c, "transport is fine") {
		t.Fatal(c)
	}
	_, c = diagCause(agentapi.DiagResult{Resolve: agentapi.DiagResolve{Source: "dns 10.0.0.2", Error: "no such name (NXDOMAIN or no address record)"}}, tg)
	if !strings.Contains(c, "does not resolve") || !strings.Contains(c, "dns 10.0.0.2") {
		t.Fatal(c)
	}
	_, c = diagCause(agentapi.DiagResult{Route: &agentapi.DiagRoute{Address: "10.100.0.5", Error: "Network is unreachable"}}, tg)
	if !strings.HasPrefix(c, "No route to") {
		t.Fatal(c)
	}
}

func TestConnectTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	c := connectTest(context.Background(), "tcp", "127.0.0.1", port)
	if c.Result != "ok" {
		t.Fatalf("%+v", c)
	}
	ln.Close()
	c = connectTest(context.Background(), "tcp", "127.0.0.1", port)
	if c.Result != "refused" {
		t.Fatalf("%+v", c)
	}
}

func TestResolveLiteral(t *testing.T) {
	r := resolveHost(context.Background(), "10.1.2.3")
	if r.Source != "address" || len(r.Addresses) != 1 || r.Addresses[0] != "10.1.2.3" {
		t.Fatalf("%+v", r)
	}
	if r := resolveHost(context.Background(), "localhost"); r.Error == "" && r.Source != "/etc/hosts" {
		t.Fatalf("localhost should come from the hosts file: %+v", r)
	}
}

func TestTargetValidation(t *testing.T) {
	ok := agentapi.DiagTarget{ID: "a", Host: "pcrf.epc.example.net", Port: 3868, Proto: "tcp"}
	if err := validDiagTarget(ok); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []agentapi.DiagTarget{
		{ID: "", Host: "a", Port: 1, Proto: "tcp"},
		{ID: "a", Host: "a;rm", Port: 1, Proto: "tcp"},
		{ID: "a", Host: "a", Port: 0, Proto: "tcp"},
		{ID: "a", Host: "a", Port: 1, Proto: "udp"},
	} {
		if validDiagTarget(bad) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if validDiagTarget(agentapi.DiagTarget{ID: "a", Host: "10.0.0.1", Proto: "none"}) != nil {
		t.Error("a route-only target needs no port")
	}
}

func TestRateLimit(t *testing.T) {
	c := &diagCache{tokens: diagBurst}
	now := time.Now()
	n := 0
	for c.take(now) {
		n++
	}
	if n != diagBurst {
		t.Fatalf("burst %d", n)
	}
	if !c.take(now.Add(diagRefill + time.Millisecond)) {
		t.Fatal("no refill")
	}
}

func TestParsePing(t *testing.T) {
	ok := parsePing("3 packets transmitted, 3 received, 0% packet loss, time 400ms", "vlan253", 9000, 9000)
	if ok.Result != "ok" {
		t.Fatalf("%+v", ok)
	}
	big := parsePing("ping: local error: message too long, mtu=1500\nping: local error: message too long, mtu=1500\n3 packets transmitted, 0 received, +3 errors, 100% packet loss", "vlan253", 1500, 9000)
	if big.Result != "too_big" || big.SeenMTU != 1500 {
		t.Fatalf("%+v", big)
	}
	none := parsePing("3 packets transmitted, 0 received, 100% packet loss, time 2040ms", "vlan253", 9000, 9000)
	if none.Result != "no_answer" {
		t.Fatalf("%+v", none)
	}
	if parsePing("ping: connect: Network is unreachable", "x", 1500, 1500).Result != "error" {
		t.Fatal("error case")
	}
}
