package daemon

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"testing"
)

func TestEnsureCertificate(t *testing.T) {
	dir := t.TempDir()
	cp, kp := dir+"/c/ut-cert.pem", dir+"/c/ut-key.pem"
	made, err := EnsureCertificate(cp, kp, []string{"xcap.ims.example.org"}, []string{"10.0.0.5:443"})
	if err != nil || !made {
		t.Fatalf("made=%v err=%v", made, err)
	}
	c, err := tls.LoadX509KeyPair(cp, kp)
	if err != nil {
		t.Fatal(err)
	}
	x, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if x.DNSNames[0] != "xcap.ims.example.org" || !x.IPAddresses[0].Equal(net.ParseIP("10.0.0.5")) {
		t.Fatalf("names %v %v", x.DNSNames, x.IPAddresses)
	}
	if made, _ := EnsureCertificate(cp, kp, nil, nil); made {
		t.Fatal("an existing certificate was replaced")
	}
}
