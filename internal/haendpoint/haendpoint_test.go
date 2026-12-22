package haendpoint

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// testCA is a CA and a server certificate it issued for 127.0.0.1.
type testCA struct {
	pem  string
	cert tls.Certificate
}

func newCA(t *testing.T, name string) testCA {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTpl, caTpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: name + "-leaf"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTpl, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return testCA{pem: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})),
		cert: tls.Certificate{Certificate: [][]byte{leafDER, caDER}, PrivateKey: leafKey}}
}

var pairKey = []byte("0123456789abcdef0123456789abcdef")

func TestSignVerify(t *testing.T) {
	ca := newCA(t, "node b")
	key := DeriveKey(pairKey)
	r, err := Sign(key, Record{Node: "b", Hostname: "core-b", URL: "https://192.0.2.11:8443", CAPEM: ca.pem})
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(key, r); err != nil {
		t.Fatalf("verify: %v", err)
	}
	other := newCA(t, "intruder")
	for name, mut := range map[string]func(*Record){
		"node":     func(r *Record) { r.Node = "a" },
		"hostname": func(r *Record) { r.Hostname = "core-x" },
		"url":      func(r *Record) { r.URL = "https://198.51.100.9:8443" },
		"ca":       func(r *Record) { r.CAPEM = other.pem },
		"mac":      func(r *Record) { r.MAC = r.MAC[:10] },
	} {
		x := r
		mut(&x)
		if err := Verify(key, x); err == nil {
			t.Errorf("%s changed: verified", name)
		}
	}
	if err := Verify(DeriveKey([]byte("another pair key, 32 bytes long!")), r); !errors.Is(err, ErrMAC) {
		t.Errorf("other pair key: %v", err)
	}
	for _, bad := range []Record{
		{Node: "c", URL: "https://192.0.2.11:8443", CAPEM: ca.pem},
		{Node: "b", URL: "http://192.0.2.11:8443", CAPEM: ca.pem},
		{Node: "b", URL: "https://192.0.2.11", CAPEM: ca.pem},
		{Node: "b", URL: "https://192.0.2.11:8443/x", CAPEM: ca.pem},
		{Node: "b", URL: "https://192.0.2.11:8443", CAPEM: "not pem"},
	} {
		if _, err := Sign(key, bad); err == nil {
			t.Errorf("signed %+v", bad)
		}
	}
}

func serve(t *testing.T, ca testCA, body func() any) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != Path {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(body())
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{ca.cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestFetch(t *testing.T) {
	ca := newCA(t, "node b")
	key := DeriveKey(pairKey)
	rec, _ := Sign(key, Record{Node: "b", URL: "https://192.0.2.11:8443", CAPEM: ca.pem})
	base := serve(t, ca, func() any { return rec })
	got, err := Fetch(context.Background(), base, "b", key)
	if err != nil || got.URL != rec.URL || got.CAPEM != ca.pem {
		t.Fatalf("fetch: %+v %v", got, err)
	}
	if _, err := Fetch(context.Background(), base, "a", key); err == nil {
		t.Error("wrong node accepted")
	}
	if _, err := Fetch(context.Background(), base, "b", DeriveKey([]byte("another pair key, 32 bytes long!"))); !errors.Is(err, ErrMAC) {
		t.Errorf("other key: %v", err)
	}
	// A server whose certificate is not from the CA it states (a correct
	// MAC replayed by someone else) is refused.
	other := newCA(t, "intruder")
	replay := serve(t, other, func() any { return rec })
	if _, err := Fetch(context.Background(), replay, "b", key); err == nil {
		t.Error("record served under another CA accepted")
	}
}

func TestTracker(t *testing.T) {
	ca := newCA(t, "node b")
	key := DeriveKey(pairKey)
	rec, _ := Sign(key, Record{Node: "b", URL: "https://192.0.2.11:8443", CAPEM: ca.pem})
	keyCalls := 0
	var next error
	tr := &Tracker{
		Key:  func(context.Context) ([]byte, error) { keyCalls++; return key, nil },
		Peer: func(context.Context) (string, string, bool) { return "https://192.0.2.11:8443", "b", true },
		Fetch: func(_ context.Context, base, node string, k []byte) (Record, error) {
			if next != nil {
				return Record{}, next
			}
			return rec, nil
		},
	}
	if _, ok := tr.PeerRecord(); ok {
		t.Fatal("record before a poll")
	}
	if err := tr.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r, ok := tr.PeerRecord(); !ok || r.URL != rec.URL {
		t.Fatalf("record %+v %v", r, ok)
	}
	// The peer is down: the last good record stays (its CA and address
	// don't change with that).
	next = errors.New("connection refused")
	_ = tr.Poll(context.Background())
	if _, ok := tr.PeerRecord(); !ok {
		t.Error("record dropped on a failed poll")
	}
	if keyCalls != 1 {
		t.Errorf("key read %d times, want 1 (cached)", keyCalls)
	}
	// A MAC that no longer checks: the key is read again next time.
	next = ErrMAC
	_ = tr.Poll(context.Background())
	next = nil
	_ = tr.Poll(context.Background())
	if keyCalls != 2 {
		t.Errorf("key read %d times after a MAC failure, want 2", keyCalls)
	}
	// No longer paired: nothing is kept.
	tr.Peer = func(context.Context) (string, string, bool) { return "", "", false }
	_ = tr.Poll(context.Background())
	if _, ok := tr.PeerRecord(); ok {
		t.Error("record kept after leaving the pair")
	}
}

func TestReportSignVerifyFetch(t *testing.T) {
	key := DeriveKey(pairKey)
	type rep struct {
		Node string `json:"node"`
		N    int    `json:"n"`
	}
	s, err := SignReport(key, rep{Node: "b", N: 3})
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyReport(key, s); err != nil {
		t.Fatalf("verify: %v", err)
	}
	bad := s
	bad.Report = []byte(`{"node":"b","n":4}`)
	if err := VerifyReport(key, bad); !errors.Is(err, ErrMAC) {
		t.Errorf("a changed report verified: %v", err)
	}
	other := DeriveKey([]byte("another pair key, another pair!!"))
	if err := VerifyReport(other, s); !errors.Is(err, ErrMAC) {
		t.Errorf("another key verified: %v", err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != ReportPath {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(s)
	}))
	defer srv.Close()
	var got rep
	if err := FetchReport(context.Background(), srv.URL, key, &got); err != nil || got.N != 3 || got.Node != "b" {
		t.Fatalf("fetch: %+v %v", got, err)
	}
	if err := FetchReport(context.Background(), srv.URL, other, &got); !errors.Is(err, ErrMAC) {
		t.Errorf("fetch with another key: %v", err)
	}
}
