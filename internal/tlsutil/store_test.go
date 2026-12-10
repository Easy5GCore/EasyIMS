package tlsutil

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreIssueAndUpload(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if _, err := EnsureSelfSigned(cert, key, nil); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	if i, _ := s.Info(); i.Source != "self-signed" {
		t.Fatalf("source %q", i.Source)
	}
	info, err := s.Issue([]string{"ims.example"}, []net.IP{net.ParseIP("192.0.2.10")})
	if err != nil {
		t.Fatal(err)
	}
	if info.Source != "internal-ca" || info.ChainLength != 2 || info.DNSNames[0] != "ims.example" || info.IPs[0] != "192.0.2.10" {
		t.Fatalf("%+v", info)
	}
	// The served certificate verifies against the CA.
	caPEM, _, err := s.CA()
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	c, _ := s.GetCertificate(nil)
	leaf, _ := x509.ParseCertificate(c.Certificate[0])
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "ims.example"}); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(filepath.Join(dir, "ca-key.pem")); st.Mode().Perm() != 0o600 {
		t.Fatalf("CA key mode %v", st.Mode())
	}
	// Upload: a mismatched pair is refused; the previous certificate stays.
	other := t.TempDir()
	oc, ok := filepath.Join(other, "c.pem"), filepath.Join(other, "k.pem")
	_, _ = EnsureSelfSigned(oc, ok, nil)
	cb, _ := os.ReadFile(oc)
	kb, _ := os.ReadFile(key)
	if _, err := s.Upload(cb, kb); err == nil {
		t.Fatal("mismatched pair accepted")
	}
	okb, _ := os.ReadFile(ok)
	got, err := s.Upload(cb, okb)
	if err != nil || got.Source != "self-signed" {
		t.Fatal(got, err)
	}
	// The CA certificate with a key that isn't its own is refused.
	if _, err := s.Upload(caPEM, kb); err == nil {
		t.Fatal("CA cert accepted")
	}
	_ = tls.Certificate{}
	_ = pem.Block{}
}
