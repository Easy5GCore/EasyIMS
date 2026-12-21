package corelink

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParsePairingLink(t *testing.T) {
	good := "eo5glink://core.example.net:8443?v=1&code=K7QF-9MZD-2WXC-HT4N-PV8R-6JLA&pin=sha256:3q2-7wQ9uYdM0kW1Z1o1n7b6q6m1e9cX0kq2b3b4d5c&exp=2026-12-17T08:15:00Z"
	p, err := ParsePairingLink("  " + good + "\n")
	if err != nil || p.Host != "core.example.net:8443" || p.Code != "K7QF-9MZD-2WXC-HT4N-PV8R-6JLA" || !strings.HasPrefix(p.Pin, "sha256:") || p.Exp.IsZero() {
		t.Fatalf("%+v %v", p, err)
	}
	for _, bad := range []string{"", "https://core:8443", "eo5glink://core?v=1&pin=sha256:3q2-7wQ9uYdM0kW1Z1o1", "eo5glink://core?v=1&code=A", "eo5glink://core?v=2&code=A&pin=sha256:3q2-7wQ9uYdM0kW1Z1o1n7",
		"eo5glink://core?code=A&pin=sha256:3q2-7wQ9uYdM0kW1Z1o1n7&exp=yesterday"} {
		if _, err := ParsePairingLink(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestIMSDNN(t *testing.T) {
	var m CoreInfo
	if m.IMSDNN() != "ims" {
		t.Error("default")
	}
	_ = json.Unmarshal([]byte(`{"dnns":[{"name":"internet","purpose":""},{"name":"vonr","purpose":"ims"}]}`), &m)
	if m.IMSDNN() != "vonr" {
		t.Errorf("manifest's IMS DNN: %q", m.IMSDNN())
	}
}

func testServer(t *testing.T, h http.HandlerFunc) (*Client, string) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	pemCA := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	hc, err := PinnedHTTP(pemCA)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := Pin(pemCA)
	if err != nil || !strings.HasPrefix(pin, "sha256:") {
		t.Fatal(pin, err)
	}
	if _, err := x509.ParseCertificate(srv.Certificate().Raw); err != nil {
		t.Fatal(err)
	}
	return &Client{Base: srv.URL, Token: "eo5g_secrettoken", HTTP: hc, Sleep: func(time.Duration) {}}, pin
}

func TestClientSendsTokenAndDecodesProblems(t *testing.T) {
	c, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer eo5g_secrettoken" {
			t.Errorf("auth header %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"code":"link.scope_missing","detail":"the link token lacks the scope subscribers.keys","status":403}`))
	})
	_, err := c.Keys(context.Background(), []string{"001010000000001"})
	if Code(err) != "link.scope_missing" {
		t.Fatalf("%v", err)
	}
	if strings.Contains(err.Error(), "eo5g_secrettoken") {
		t.Error("the token is in the error")
	}
	if _, err := c.Keys(context.Background(), nil); err == nil {
		t.Error("an empty keys call is refused before it is sent")
	}
	big := make([]string, 101)
	if _, err := c.Keys(context.Background(), big); err == nil {
		t.Error("more than 100 keys per call must be refused")
	}
}

func TestRetryAfterOn503(t *testing.T) {
	calls := 0
	var slept []time.Duration
	c, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"code":"link.subscribers_unavailable","detail":"MongoDB is down"}`))
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"imsi":"001010000000001","msisdn":["1555"],"dnns":["ims"],"key_type":"opc","digest":"hm1:a"}],"next_cursor":"","total":1}`))
	})
	c.Sleep = func(d time.Duration) { slept = append(slept, d) }
	items, err := c.AllSubscribers(context.Background())
	if err != nil || len(items) != 1 || calls != 3 || len(slept) != 2 || slept[0] != 7*time.Second {
		t.Fatalf("%v %v calls=%d slept=%v", items, err, calls, slept)
	}
	calls = -10 // never recovers within the retries
	if _, err := c.Subscribers(context.Background(), ""); Code(err) != "link.subscribers_unavailable" {
		t.Errorf("gives up after the retries: %v", err)
	}
}

func TestPagingFollowsCursor(t *testing.T) {
	var cursors []string
	c, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		cur := r.URL.Query().Get("cursor")
		cursors = append(cursors, cur)
		if r.URL.Query().Get("limit") != "500" {
			t.Errorf("limit %q", r.URL.Query().Get("limit"))
		}
		switch cur {
		case "":
			_, _ = w.Write([]byte(`{"items":[{"imsi":"1"}],"next_cursor":"p2","total":2}`))
		default:
			_, _ = w.Write([]byte(`{"items":[{"imsi":"2"}],"next_cursor":"","total":2}`))
		}
	})
	items, err := c.AllSubscribers(context.Background())
	if err != nil || len(items) != 2 || strings.Join(cursors, ",") != ",p2" {
		t.Fatalf("%v %v %v", items, err, cursors)
	}
}

func TestPinnedClientRejectsOtherCertificates(t *testing.T) {
	// A CA that did not sign the server's certificate.
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "other CA"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	hc, err := PinnedHTTP(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("{}")) }))
	defer srv.Close()
	c := &Client{Base: srv.URL, HTTP: hc}
	if _, err := c.Manifest(context.Background()); err == nil {
		t.Error("a server whose certificate is not the pinned CA's was trusted")
	}
}

func TestKeyWipe(t *testing.T) {
	r := &KeysResult{Items: []KeyItem{{IMSI: "1", K: "aa", OPc: "bb", OP: "cc"}}}
	r.Wipe()
	if r.Items[0].K != "" || r.Items[0].OPc != "" || r.Items[0].OP != "" || r.Items[0].IMSI != "1" {
		t.Errorf("%+v", r.Items[0])
	}
}

func TestRefreshFeedsPoolRouting(t *testing.T) {
	c, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"revision":9,"mode":"l2","ue_routing":{"announces_bgp":false,"next_hop":"10.0.0.5","pools":["10.45.0.0/24"]},"dnns":[]}`))
	})
	var got Routing
	calls := 0
	s := &Service{Routing: func(_ context.Context, r Routing) error { calls++; got = r; return nil }}
	if _, err := s.Refresh(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || got.Mode != "l2" || got.NextHop != "10.0.0.5" || got.AnnouncesBGP || len(got.Pools) != 1 || got.Revision != 9 {
		t.Errorf("%d %+v", calls, got)
	}
	// A sink failure does not fail the refresh.
	s.Routing = func(context.Context, Routing) error { return errors.New("bad pool") }
	if _, err := s.Refresh(context.Background(), c); err != nil {
		t.Error(err)
	}
}

// The core's BGP speakers: bgp.nodes from a newer core (an HA pair), one per
// peering address from an older one; the floating UPF flag is read.
func TestManifestBGPSpeakers(t *testing.T) {
	var m CoreInfo
	newer := `{"mode":"l3","ue_routing":{"announces_bgp":true,"next_hop":"203.0.113.33","pools":["198.51.100.0/26"],"next_hop_floating":true},
	  "bgp":{"local_asn":65030,"peering_addresses":["203.0.113.47","203.0.113.130"],
	   "nodes":[{"node":"a","hostname":"core-a","address":"203.0.113.47","asn":65030,"role":"active"},
	            {"node":"b","hostname":"core-b","address":"203.0.113.130","asn":65030,"role":"standby"}]}}`
	if err := json.Unmarshal([]byte(newer), &m); err != nil {
		t.Fatal(err)
	}
	sp := m.BGP.Speakers()
	if !m.UERouting.NextHopFloating || len(sp) != 2 || sp[1].Node != "b" || sp[1].Address != "203.0.113.130" || sp[1].Role != "standby" {
		t.Errorf("newer core: floating %v, speakers %+v", m.UERouting.NextHopFloating, sp)
	}
	var o CoreInfo
	older := `{"mode":"l3","ue_routing":{"announces_bgp":true,"next_hop":"203.0.113.33","pools":[]},
	  "bgp":{"local_asn":65030,"peering_addresses":["203.0.113.47"]}}`
	if err := json.Unmarshal([]byte(older), &o); err != nil {
		t.Fatal(err)
	}
	sp = o.BGP.Speakers()
	if o.UERouting.NextHopFloating || len(sp) != 1 || sp[0].Address != "203.0.113.47" || sp[0].ASN != 65030 || sp[0].Node != "" {
		t.Errorf("older core: %+v", sp)
	}
	var none CoreInfo
	if err := json.Unmarshal([]byte(`{"mode":"l2","ue_routing":{"announces_bgp":false,"next_hop":"192.0.2.5","pools":[]}}`), &none); err != nil || len(none.BGP.Speakers()) != 0 {
		t.Errorf("no bgp: %v %+v", err, none.BGP.Speakers())
	}
}
