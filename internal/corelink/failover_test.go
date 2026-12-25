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
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// node is one node of a fake HA core: standby answers 503 ha.standby.
type node struct {
	srv     *httptest.Server
	standby atomic.Bool
	calls   atomic.Int32
	pem     string
}

func newNode(t *testing.T, manifest any) *node {
	t.Helper()
	n := &node{}
	n.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n.standby.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"ha.standby","detail":"this node is the standby"}`))
			return
		}
		switch r.URL.Path {
		case "/api/v1/link/manifest":
			_ = json.NewEncoder(w).Encode(manifest)
		case "/api/v1/link/heartbeat":
			w.WriteHeader(http.StatusNoContent)
		case "/api/v1/link/revoked":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"link.token_revoked"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(n.srv.Close)
	n.pem = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: n.srv.Certificate().Raw}))
	return n
}

func (n *node) endpoint(t *testing.T, id string) Endpoint {
	hc, err := PinnedHTTP([]byte(n.pem))
	if err != nil {
		t.Fatal(err)
	}
	return Endpoint{Node: id, Base: n.srv.URL, HTTP: hc}
}

func TestClientFollowsActiveNode(t *testing.T) {
	a, b := newNode(t, map[string]any{"revision": 1}), newNode(t, map[string]any{"revision": 2})
	a.standby.Store(true)
	c := &Client{Token: "eo5g_x", Sleep: func(time.Duration) {}, Endpoints: []Endpoint{a.endpoint(t, "a"), b.endpoint(t, "b")}}
	m, err := c.Manifest(context.Background())
	if err != nil || m.Revision != 2 || c.Answered != "b" {
		t.Fatalf("manifest %+v err %v answered %q", m, err, c.Answered)
	}
	// A POST the standby refused goes to the active node.
	if err := c.Heartbeat(context.Background(), map[string]any{}); err != nil || c.Answered != "b" {
		t.Fatalf("heartbeat %v answered %q", err, c.Answered)
	}
	// An error from the node that answers is not retried elsewhere.
	a.standby.Store(false)
	bCalls := b.calls.Load()
	err = c.do(context.Background(), http.MethodGet, "/link/revoked", nil, nil)
	if Code(err) != "link.token_revoked" || c.Answered != "a" || b.calls.Load() != bCalls {
		t.Errorf("revoked: %v answered %q, b called %d more", err, c.Answered, b.calls.Load()-bCalls)
	}
	// Both standby (a switchover in progress): the standby error.
	a.standby.Store(true)
	b.standby.Store(true)
	if _, err := c.Manifest(context.Background()); !IsStandby(err) {
		t.Errorf("both standby: %v", err)
	}
}

func TestClientSkipsUnreachableAndUntrustedNode(t *testing.T) {
	a, b := newNode(t, map[string]any{"revision": 1}), newNode(t, map[string]any{"revision": 2})
	down := a.endpoint(t, "a")
	a.srv.Close()
	c := &Client{Sleep: func(time.Duration) {}, Endpoints: []Endpoint{down, b.endpoint(t, "b")}}
	if m, err := c.Manifest(context.Background()); err != nil || m.Revision != 2 {
		t.Fatalf("node a down: %+v %v", m, err)
	}
	// A node whose certificate the pinned CA did not sign: the request is
	// never sent there.
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "other CA"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	other, _ := PinnedHTTP(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	c2 := newNode(t, map[string]any{"revision": 3})
	c = &Client{Sleep: func(time.Duration) {}, Endpoints: []Endpoint{{Node: "a", Base: c2.srv.URL, HTTP: other}, b.endpoint(t, "b")}}
	if m, err := c.Manifest(context.Background()); err != nil || m.Revision != 2 || c2.calls.Load() != 0 {
		t.Fatalf("untrusted node a: %+v %v (calls %d)", m, err, c2.calls.Load())
	}
}

func TestLinkNodesAndClientOrder(t *testing.T) {
	a, b := newNode(t, nil), newNode(t, nil)
	nodes, bad := linkNodes([]CoreAPINode{
		{Node: "a", Hostname: "core-a", URL: a.srv.URL, CAPEM: a.pem, Role: "active"},
		{Node: "b", Hostname: "core-b", URL: b.srv.URL + "/", CAPEM: b.pem, Role: "standby"},
		{Node: "c", URL: b.srv.URL, CAPEM: b.pem},
		{Node: "b", URL: b.srv.URL, CAPEM: b.pem},
		{Node: "a", URL: "http://192.0.2.10:8443", CAPEM: a.pem},
		{Node: "a", URL: a.srv.URL, CAPEM: "not a certificate"},
	})
	if len(nodes) != 2 || len(bad) != 4 || nodes[1].Base != b.srv.URL || nodes[0].Pin == "" {
		t.Fatalf("nodes %+v bad %v", nodes, bad)
	}
	s := &Service{}
	l := &Link{Base: a.srv.URL, CAPEM: a.pem, Nodes: nodes}
	c, err := s.newClient(l, "eo5g_x")
	if err != nil || len(c.Endpoints) != 2 || c.Endpoints[0].Node != "a" {
		t.Fatalf("order %+v %v", c.Endpoints, err)
	}
	// The node that answered last goes first.
	l.ActiveNode = "b"
	if c, _ := s.newClient(l, "eo5g_x"); c.Endpoints[0].Node != "b" || c.Base != b.srv.URL {
		t.Errorf("active b: %+v", c.Endpoints)
	}
	s.noteActive("a")
	if c, _ := s.newClient(l, "eo5g_x"); c.Endpoints[0].Node != "a" {
		t.Errorf("noted a: %+v", c.Endpoints)
	}
	// Paired through an address none of the nodes lists: kept, last.
	l.Base = "https://core.example.net:8443"
	if c, _ := s.newClient(l, "eo5g_x"); len(c.Endpoints) != 3 || c.Endpoints[2].Base != l.Base {
		t.Errorf("paired address: %+v", c.Endpoints)
	}
	// A single core: Base only, as before.
	single, _ := s.newClient(&Link{Base: a.srv.URL, CAPEM: a.pem}, "eo5g_x")
	if len(single.Endpoints) != 0 || single.Base != a.srv.URL {
		t.Errorf("single: %+v", single)
	}
}

func TestMergeNodes(t *testing.T) {
	a := LinkNode{Node: "a", Base: "https://192.0.2.10:8443", Role: "active"}
	b := LinkNode{Node: "b", Base: "https://192.0.2.11:8443", Role: "standby"}
	b2 := b
	b2.Role = "active"
	// The newly active node b lists only itself: a is kept, its role cleared.
	got := mergeNodes([]LinkNode{a, b}, []LinkNode{b2})
	if len(got) != 2 || got[0].Node != "a" || got[0].Role != "" || got[1].Role != "active" {
		t.Errorf("partial: %+v", got)
	}
	if got := mergeNodes([]LinkNode{a, b}, nil); got != nil {
		t.Errorf("single core: %+v", got)
	}
}
