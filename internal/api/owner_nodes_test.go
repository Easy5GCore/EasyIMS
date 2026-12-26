package api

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
	"net"
	"os"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"

	"github.com/paulmataruso/easyims/internal/haendpoint"
)

func testCA(t *testing.T, name string) (*x509.Certificate, *ecdsa.PrivateKey, string) {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return c, k, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func testLeaf(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey) *x509.Certificate {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "peer"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("192.0.2.11")}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca, &k.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return c
}

func TestPeerOwnerNode(t *testing.T) {
	ca, caKey, caPEM := testCA(t, "peer CA")
	leaf := testLeaf(t, ca, caKey)
	other, otherKey, _ := testCA(t, "stranger CA")
	strangerLeaf := testLeaf(t, other, otherKey)

	srv, _ := coreRig(t, true)
	rec, err := haendpoint.Sign(testPairKey, haendpoint.Record{Node: "b", Hostname: "ims-b", URL: "https://192.0.2.11:8443", CAPEM: caPEM})
	if err != nil {
		t.Fatal(err)
	}
	srv.ownerPeerFetch = func(_ context.Context, base, node string, key []byte) (haendpoint.Record, error) { return rec, nil }
	chain := []*x509.Certificate{leaf}
	srv.ownerPeerDial = func(_ context.Context, hostport string) ([]*x509.Certificate, error) {
		if hostport != "192.0.2.11:8443" {
			t.Errorf("dialled %s", hostport)
		}
		return chain, nil
	}

	// The active node writes the peer's row from a trusted certificate.
	n, ok := srv.PeerOwnerNode(context.Background())
	if !ok || n.Letter != "b" || n.Name != "ims-b" || n.URL != "https://192.0.2.11:8443" || n.Fingerprint != ownerclaim.Fingerprint(leaf.Raw) {
		t.Fatalf("peer row: %v %+v", ok, n)
	}

	// A certificate the pair does not vouch for is refused.
	chain = []*x509.Certificate{strangerLeaf}
	if n, ok := srv.PeerOwnerNode(context.Background()); ok {
		t.Errorf("took an untrusted certificate: %+v", n)
	}
	chain = []*x509.Certificate{leaf}

	// A record whose MAC is not the pair's is refused too.
	bad := rec
	bad.Hostname = "evil"
	srv.ownerPeerFetch = func(context.Context, string, string, []byte) (haendpoint.Record, error) { return bad, nil }
	if _, ok := srv.PeerOwnerNode(context.Background()); ok {
		t.Error("took a record with a bad MAC")
	}
	srv.ownerPeerFetch = func(context.Context, string, string, []byte) (haendpoint.Record, error) { return rec, nil }

	// The standby writes nothing.
	st := ha.Status{Node: "a", Role: ha.RoleStandby, Term: 4, Updated: time.Now(), Peer: ha.PeerView{Node: "b", Management: "192.0.2.11"}}
	b, _ := json.Marshal(st)
	if err := os.WriteFile(srv.d.HA.StatusPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if n, ok := srv.PeerOwnerNode(context.Background()); ok {
		t.Errorf("the standby gave a row: %+v", n)
	}
}
