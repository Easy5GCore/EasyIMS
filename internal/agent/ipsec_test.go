package agent

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// xfrmNoKeys has the shape of `ip xfrm state list nokeys` for one UE with
// four SAs to a P-CSCF on 192.0.2.10 (ports 5100/6100), plus an SA of
// something else on the host. Documentation addresses; no key material.
const xfrmNoKeys = `src 198.51.100.7 dst 192.0.2.10
	proto esp spi 0x00001000 reqid 4096 mode transport
	replay-window 32
	auth-trunc hmac(md5) 96
	enc ecb(cipher_null)
	lastused 2026-12-11 08:11:56
	anti-replay context: seq 0x3, oseq 0x0, bitmap 0x00000007
	sel src 198.51.100.7/32 dst 192.0.2.10/32 sport 44329 dport 5100
src 192.0.2.10 dst 198.51.100.7
	proto esp spi 0x34863afd reqid 881212157 mode transport
	replay-window 32
	auth-trunc hmac(md5) 96
	enc ecb(cipher_null)
	sel src 192.0.2.10/32 dst 198.51.100.7/32 sport 6100 dport 44328
src 192.0.2.10 dst 198.51.100.7
	proto esp spi 0x588ed6b1 reqid 1485756081 mode transport
	sel src 192.0.2.10/32 dst 198.51.100.7/32 sport 5100 dport 44329
src 198.51.100.7 dst 192.0.2.10
	proto esp spi 0x00001001 reqid 4097 mode transport
	sel src 198.51.100.7/32 dst 192.0.2.10/32 sport 44328 dport 6100
src 192.0.2.10 dst 203.0.113.9
	proto esp spi 0x00000077 reqid 1 mode tunnel
	sel src 0.0.0.0/0 dst 0.0.0.0/0
`

var pcscfPorts = []agentapi.PortSpan{{From: 5100, To: 5109}, {From: 6100, To: 6109}}

func TestCountSAs(t *testing.T) {
	local := []netip.Addr{netip.MustParseAddr("192.0.2.10")}
	c := countSAs([]byte(xfrmNoKeys), local, pcscfPorts)
	want := agentapi.IPsecCounts{UEs: 1, SAs: 4, Inbound: 2, Outbound: 2, Total: 5}
	if c != want {
		t.Fatalf("got %+v, want %+v", c, want)
	}

	// A second UE on the P-CSCF's next pair of ports (5101/6101).
	two := xfrmNoKeys + strings.NewReplacer("198.51.100.7", "198.51.100.8", "5100", "5101", "6100", "6101").Replace(xfrmNoKeys[:strings.Index(xfrmNoKeys, "src 192.0.2.10 dst 203.0.113.9")])
	if c := countSAs([]byte(two), local, pcscfPorts); c.UEs != 2 || c.SAs != 8 || c.Total != 9 {
		t.Fatalf("two UEs: got %+v", c)
	}

	// Other ports or another address: not the P-CSCF's.
	if c := countSAs([]byte(xfrmNoKeys), local, []agentapi.PortSpan{{From: 5101, To: 5109}, {From: 6200, To: 6209}}); c.SAs != 0 || c.UEs != 0 || c.Total != 5 {
		t.Fatalf("other ports: got %+v", c)
	}
	if c := countSAs([]byte(xfrmNoKeys), []netip.Addr{netip.MustParseAddr("192.0.2.11")}, pcscfPorts); c.SAs != 0 {
		t.Fatalf("other address: got %+v", c)
	}
	if c := countSAs(nil, local, pcscfPorts); c != (agentapi.IPsecCounts{}) {
		t.Fatalf("empty table: got %+v", c)
	}
}

func TestIPsecFilter(t *testing.T) {
	for _, req := range []agentapi.IPsecRequest{
		{},
		{Addresses: []string{"192.0.2.10"}},
		{Addresses: []string{"not-an-ip"}, Ports: pcscfPorts},
		{Addresses: []string{"192.0.2.10"}, Ports: []agentapi.PortSpan{{From: 0, To: 5}}},
		{Addresses: []string{"192.0.2.10"}, Ports: []agentapi.PortSpan{{From: 65530, To: 70000}}},
		{Addresses: []string{"192.0.2.10"}, Ports: []agentapi.PortSpan{{From: 6109, To: 6100}}},
	} {
		if _, _, err := ipsecFilter(req); err == nil {
			t.Errorf("%+v: accepted", req)
		}
	}
	local, ports, err := ipsecFilter(agentapi.IPsecRequest{Addresses: []string{"::ffff:192.0.2.10"}, Ports: pcscfPorts})
	if err != nil || local[0] != netip.MustParseAddr("192.0.2.10") || len(ports) != 2 {
		t.Fatalf("got %v %v %v", local, ports, err)
	}
}
