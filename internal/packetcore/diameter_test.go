package packetcore

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/ims"
)

// fakePeer answers one CER with the given result code.
func fakePeer(t *testing.T, result uint32) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		defer ln.Close()
		hdr := make([]byte, 20)
		if _, err := io.ReadFull(c, hdr); err != nil {
			return
		}
		l := int(hdr[1])<<16 | int(hdr[2])<<8 | int(hdr[3])
		body := make([]byte, l-20)
		_, _ = io.ReadFull(c, body)
		var host string
		for _, a := range parseAVPs(body) {
			if a.code == avpOriginHost {
				host = string(a.data)
			}
		}
		if host != "pcscf.ims.example" {
			return
		}
		cea := message(cmdCER, false, []avp{
			{code: avpResultCode, data: u32(result)},
			{code: avpOriginHost, data: []byte("pcrf.localdomain")},
			{code: avpOriginRealm, data: []byte("localdomain")},
		})
		_, _ = c.Write(cea)
		_, _ = io.ReadFull(c, hdr) // DPR when accepted
	}()
	return ln.Addr().String()
}

func TestProbeCER(t *testing.T) {
	r := ProbeCER(context.Background(), "", fakePeer(t, resultOK), "pcscf.ims.example", "ims.example")
	if r.Outcome != "accepted" || r.PeerHost != "pcrf.localdomain" {
		t.Fatalf("%+v", r)
	}
	r = ProbeCER(context.Background(), "", fakePeer(t, unknownPeer), "pcscf.ims.example", "ims.example")
	if r.Outcome != "unknown_peer" || r.ResultCode != 3010 {
		t.Fatalf("%+v", r)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	if r := ProbeCER(context.Background(), "", addr, "pcscf.ims.example", "ims.example"); r.Outcome != "refused" {
		t.Fatalf("%+v", r)
	}
}

func TestAVPRoundTrip(t *testing.T) {
	b := encodeAVP(avp{code: 266, vendor: 10415, data: u32(7)})
	a := parseAVPs(b)
	if len(a) != 1 || a[0].vendor != 10415 || binary.BigEndian.Uint32(a[0].data) != 7 {
		t.Fatalf("%+v", a)
	}
}

func TestDiscoverPCF(t *testing.T) {
	srv := &http.Server{Protocols: new(http.Protocols), Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || r.URL.Query().Get("target-nf-type") != "PCF" {
			w.WriteHeader(400)
			return
		}
		if r.UserAgent() != "AF" {
			// What Open5GS's SCP does without an NF type in User-Agent.
			w.WriteHeader(500)
			return
		}
		if r.Header.Get("3gpp-Sbi-Discovery-target-nf-type") != "NRF" || r.Header.Get("3gpp-Sbi-Discovery-service-names") != "nnrf-disc" {
			// Open5GS's SCP keeps a request without discovery headers for
			// itself: 400 "Invalid API name".
			w.WriteHeader(400)
			return
		}
		_, _ = w.Write([]byte(`{"validityPeriod":3600,"nfInstances":[{"nfInstanceId":"x","nfType":"PCF"}]}`))
	})}
	srv.Protocols.SetUnencryptedHTTP2(true)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	n, err := discoverPCF(context.Background(), "http://"+ln.Addr().String())
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestRouteCheck(t *testing.T) {
	routes := []agentapi.NetRoute{
		{Destination: "0.0.0.0/0", Gateway: "198.51.100.1", Interface: "eth0", Table: 254},
		{Destination: "10.46.0.0/16", Gateway: "198.51.100.168", Interface: "eth0", Table: 254},
	}
	if c := routeCheck("10.46.0.0/16", routes); c.Result != "pass" {
		t.Fatalf("%+v", c)
	}
	if c := routeCheck("10.45.0.0/16", routes); c.Result != "warn" {
		t.Fatalf("%+v", c)
	}
	if c := routeCheck("10.45.0.0/16", routes[1:]); c.Result != "fail" {
		t.Fatalf("%+v", c)
	}
}

func TestCoreDNS(t *testing.T) {
	s := ims.Defaults()
	s.PCSCF.IP = "198.51.100.220"
	s.Rx.Enabled, s.Rx.PeerFQDN, s.Rx.PeerIP = true, "pcrf.epc.mnc001.mcc001.3gppnetwork.org", "198.51.100.168"
	s.Normalize()
	d := coreDNS(s)
	if len(d.Servers) != 0 || d.Delegation != "" || len(d.Notes) == 0 {
		t.Errorf("no serve address: servers %v delegation %q", d.Servers, d.Delegation)
	}
	s.DNS.ServeIPs = []string{"198.51.100.220"}
	d = coreDNS(s)
	if d.Parent != "mnc001.mcc001.3gppnetwork.org" || !strings.Contains(d.Delegation, "ims          IN NS  ns.ims.mnc001.mcc001.3gppnetwork.org.") ||
		!strings.Contains(d.Delegation, "ns.ims       IN A    198.51.100.220") {
		t.Errorf("delegation:\n%s", d.Delegation)
	}
	if !strings.Contains(d.Delegation, "add  forwarders { };  to the statement of mnc001.mcc001.3gppnetwork.org") {
		t.Errorf("delegation lacks the BIND forwarders hint:\n%s", d.Delegation)
	}
	// Every SRV in the copy list must be one EasyIMS's own zone publishes,
	// and point at a name the core can reach.
	served := map[string]bool{}
	for _, r := range ims.ZoneRecords(s, s.Domain) {
		served[r.Owner+"."+s.Domain+" "+r.Type] = true
	}
	srv := 0
	for _, r := range d.Records {
		if r.Type == "SRV" {
			srv++
			if !served[r.Name+" SRV"] {
				t.Errorf("copy list has an SRV EasyIMS doesn't publish: %+v", r)
			}
		}
	}
	if srv == 0 || !strings.Contains(d.RecordsZone, "_sip._udp.pcscf.ims.mnc001.mcc001.3gppnetwork.org. IN SRV   0 0 5060 pcscf.ims.mnc001.mcc001.3gppnetwork.org.") {
		t.Errorf("records zone:\n%s", d.RecordsZone)
	}
	if strings.Contains(d.RecordsZone, "_diameter._tcp.pcscf") {
		t.Errorf("records zone still lists the unpublished Diameter SRV:\n%s", d.RecordsZone)
	}
	if len(d.Forward) != 3 || !strings.Contains(d.Forward[0].Text, "forwarders { 198.51.100.220; };") {
		t.Errorf("forward: %+v", d.Forward)
	}
	for _, r := range d.Records {
		if strings.HasPrefix(r.Value, "127.") || strings.HasPrefix(r.Name, "icscf.") || strings.HasPrefix(r.Name, "hss.") {
			t.Errorf("internal name published: %+v", r)
		}
	}
	if len(d.CoreNames) != 1 || d.CoreNames[0].Value != "198.51.100.168" {
		t.Errorf("core names: %+v", d.CoreNames)
	}
}

func TestCoreDNSUtPubZone(t *testing.T) {
	s := ims.Defaults()
	s.PCSCF.IP = "192.0.2.10"
	s.DNS.ServeIPs = []string{"192.0.2.10"}
	s.MMTel.Enabled, s.MMTel.Ut.Enabled = true, true
	s.Normalize()
	d := coreDNS(s)
	if len(d.Zones) != 2 || d.Zones[1] != "ims.mnc001.mcc001.pub.3gppnetwork.org" || d.Parents[1] != "mnc001.mcc001.pub.3gppnetwork.org" {
		t.Fatalf("zones %v parents %v", d.Zones, d.Parents)
	}
	if !strings.Contains(d.Delegation, "; In zone mnc001.mcc001.pub.3gppnetwork.org: hand ims.mnc001.mcc001.pub.3gppnetwork.org to EasyIMS.") {
		t.Errorf("no pub delegation:\n%s", d.Delegation)
	}
	if !strings.Contains(d.Forward[0].Text, `zone "ims.mnc001.mcc001.pub.3gppnetwork.org"`) ||
		!strings.Contains(d.Forward[1].Text, "server=/ims.mnc001.mcc001.pub.3gppnetwork.org/192.0.2.10") ||
		!strings.Contains(d.Forward[2].Text, `name: "ims.mnc001.mcc001.pub.3gppnetwork.org"`) {
		t.Errorf("forward snippets miss the pub zone: %+v", d.Forward)
	}
}
