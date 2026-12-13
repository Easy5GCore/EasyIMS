package chfgw

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
)

const minimalYAML = `
diameter:
  listen: 127.0.0.1:3874
  origin_host: chfgw.ims.mnc001.mcc001.3gppnetwork.org
  origin_realm: ims.mnc001.mcc001.3gppnetwork.org
  allowed_peers: [scscf.ims.mnc001.mcc001.3gppnetwork.org]
chf:
  api_roots: ["http://192.0.2.10:8080"]
nf:
  instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11
http:
  listen: 127.0.0.1:9171
`

func TestConfigDefaults(t *testing.T) {
	c, err := Parse([]byte(minimalYAML))
	if err != nil {
		t.Fatal(err)
	}
	checks := map[string][2]any{
		"watchdog":        {c.Diameter.Watchdog.D(), 30 * time.Second},
		"max_message":     {c.Diameter.MaxMessageSize, 65536},
		"product":         {c.Diameter.ProductName, "EasyIMS CHF gateway"},
		"api_version":     {c.CHF.APIVersion, "v3"},
		"timeout":         {c.CHF.Timeout.D(), 2 * time.Second},
		"budget":          {c.CHF.TotalBudget.D(), 4 * time.Second},
		"requester":       {c.CHF.NRF.RequesterNFType, "SCSCF"},
		"scope":           {c.CHF.OAuth2.Scope, "nchf-convergedcharging"},
		"nf name":         {c.NF.Name, "chfgw.ims.mnc001.mcc001.3gppnetwork.org"},
		"node":            {c.NF.NodeFunctionality, "IMS_Node"},
		"ims node":        {c.NF.IMSNodeFunctionality, "IMS_GWF"},
		"sms node":        {c.NF.SMSNodeFunctionality, "SMSF"},
		"event units":     {c.CHF.EventUnits, "used"},
		"max_idle":        {c.Sessions.MaxIdle.D(), 5 * time.Minute},
		"sessions max":    {c.Sessions.Max, 100000},
		"log level":       {c.Log.Level, "info"},
		"rating group":    {c.CHF.DefaultRatingGroup, uint32(0)},
		"legacy units":    {c.CHF.LegacyUnitNames, false},
		"used service id": {c.CHF.OmitUsedServiceID, false},
		"notify uri":      {c.Notify.URI, ""},
		"oauth token url": {c.CHF.OAuth2.TokenURL, ""},
	}
	for name, v := range checks {
		if v[0] != v[1] {
			t.Errorf("%s = %v, want %v", name, v[0], v[1])
		}
	}
}

func TestConfigDerivedDefaults(t *testing.T) {
	y := minimalYAML + `
notify:
  listen: 192.0.2.5:9172
`
	y = strings.Replace(y, "chf:\n", "chf:\n  nrf: {enabled: true, uri: \"https://nrf.example.org\"}\n  oauth2: {enabled: true}\n", 1)
	c, err := Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	if c.Notify.URI != "http://192.0.2.5:9172" {
		t.Errorf("notify.uri = %q", c.Notify.URI)
	}
	if c.CHF.OAuth2.TokenURL != "https://nrf.example.org/oauth2/token" {
		t.Errorf("oauth2.token_url = %q", c.CHF.OAuth2.TokenURL)
	}
}

func TestConfigInvalid(t *testing.T) {
	cases := []struct {
		name, from, to, want string
	}{
		{"diameter not loopback", "listen: 127.0.0.1:3874", "listen: 0.0.0.0:3874", "diameter.listen"},
		{"diameter no port", "listen: 127.0.0.1:3874", "listen: 127.0.0.1:0", "diameter.listen"},
		{"origin host", "origin_host: chfgw.ims.mnc001.mcc001.3gppnetwork.org", `origin_host: "chf gw"`, "diameter.origin_host must be"},
		{"no peers", "allowed_peers: [scscf.ims.mnc001.mcc001.3gppnetwork.org]", "allowed_peers: []", "allowed_peers"},
		{"three roots", `api_roots: ["http://192.0.2.10:8080"]`, `api_roots: ["http://a:1","http://b:1","http://c:1"]`, "at most two"},
		{"no roots", `api_roots: ["http://192.0.2.10:8080"]`, `api_roots: []`, "chf.api_roots is required"},
		{"bad scheme", `api_roots: ["http://192.0.2.10:8080"]`, `api_roots: ["ftp://192.0.2.10"]`, "not an http"},
		{"userinfo", `api_roots: ["http://192.0.2.10:8080"]`, `api_roots: ["http://u:p@192.0.2.10"]`, "credentials"},
		{"query", `api_roots: ["http://192.0.2.10:8080"]`, `api_roots: ["http://192.0.2.10/?a=b"]`, "query"},
		{"h2 on http", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  protocol: h2", "h2 is HTTP/2 over TLS"},
		{"h2c on https", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"https://192.0.2.10\"]\n  protocol: h2c", "h2c is cleartext"},
		{"protocol", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  protocol: spdy", "chf.protocol must be"},
		{"api version", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  api_version: \"3\"", "api_version"},
		{"budget below timeout", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  timeout: 3s\n  total_budget: 2s", "total_budget"},
		{"timeout too small", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  timeout: 10ms", "chf.timeout"},
		{"bad duration", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  timeout: soon", `"soon" is not a duration`},
		{"missing ca", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  tls: {ca_file: /nonexistent/ca.pem}", "chf.tls"},
		{"cert without key", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  tls: {cert_file: /x.pem}", "go together"},
		{"oauth without url", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  oauth2: {enabled: true}", "token_url is required"},
		{"secret without id", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  oauth2: {client_secret: s3cret}", "needs chf.oauth2.client_id"},
		{"nrf without uri", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  nrf: {enabled: true}", "chf.nrf.uri"},
		{"event units", `api_roots: ["http://192.0.2.10:8080"]`, "api_roots: [\"http://192.0.2.10:8080\"]\n  event_units: both", "chf.event_units"},
		{"node functionality", "instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11", "instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11\n  node_functionality: IMS_NODE", "nf.node_functionality"},
		{"sms node functionality", "instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11", "instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11\n  sms_node_functionality: SMS", "nf.sms_node_functionality"},
		{"uuid", "instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11", "instance_id: chfgw-1", "nf.instance_id"},
		{"ipv4", "instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11", "instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11\n  ipv4_address: 2001:db8::1", "nf.ipv4_address"},
		{"plmn half", "instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11", "instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11\n  plmn: {mcc: \"001\"}", "both mcc and mnc"},
		{"plmn digits", "instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11", "instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11\n  plmn: {mcc: \"01\", mnc: \"01\"}", "mcc must be 3 digits"},
		{"http not loopback", "listen: 127.0.0.1:9171", "listen: 192.0.2.1:9171", "http.listen"},
		{"notify wildcard", "http:\n", "notify: {listen: \"0.0.0.0:9172\"}\nhttp:\n", "notify.listen"},
		{"notify uri alone", "http:\n", "notify: {uri: \"http://x\"}\nhttp:\n", "notify.listen is empty"},
		{"log level", "http:\n", "log: {level: verbose}\nhttp:\n", "log.level"},
		{"unknown key", "http:\n", "bogus: 1\nhttp:\n", "bogus"},
		{"max idle", "http:\n", "sessions: {max_idle: 5s}\nhttp:\n", "sessions.max_idle"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			y := strings.Replace(minimalYAML, tc.from, tc.to, 1)
			if y == minimalYAML {
				t.Fatalf("replacement %q not found", tc.from)
			}
			_, err := Parse([]byte(y))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one mentioning %q", err, tc.want)
			}
		})
	}
}

func TestConfigReportsEveryProblem(t *testing.T) {
	_, err := Parse([]byte("diameter: {}\nhttp: {}\n"))
	if err == nil {
		t.Fatal("empty config accepted")
	}
	for _, want := range []string{"diameter.listen", "origin_host", "origin_realm", "allowed_peers", "api_roots", "instance_id", "http.listen"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s:\n%v", want, err)
		}
	}
}

func TestDurationYAML(t *testing.T) {
	c, err := Parse([]byte(strings.Replace(minimalYAML, "http:\n", "sessions: {max_idle: 90s}\nhttp:\n", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if c.Sessions.MaxIdle.D() != 90*time.Second {
		t.Fatalf("max_idle = %s", c.Sessions.MaxIdle.D())
	}
	out, err := yaml.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "max_idle: 1m30s") || !strings.Contains(string(out), "total_budget: 4s") {
		t.Fatalf("durations not written as strings:\n%s", out)
	}
	back, err := Parse(out)
	if err != nil {
		t.Fatalf("round trip: %v\n%s", err, out)
	}
	if back.Sessions.MaxIdle != c.Sessions.MaxIdle || back.CHF.TotalBudget != c.CHF.TotalBudget {
		t.Fatal("durations changed in the round trip")
	}
}

func TestTLSConfigCAFile(t *testing.T) {
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	writeTestCA(t, ca)
	cfg, err := TLS{CAFile: ca, ServerName: "chf.example.org"}.config()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RootCAs == nil || cfg.ServerName != "chf.example.org" {
		t.Fatal("CA pool or server name not set")
	}
	empty := filepath.Join(dir, "empty.pem")
	if err := os.WriteFile(empty, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (TLS{CAFile: empty}).config(); err == nil {
		t.Fatal("a file with no certificate was accepted")
	}
	sys, err := TLS{}.config()
	if err != nil || sys.RootCAs != nil {
		t.Fatal("without ca_file the system roots should be used")
	}
}

func writeTestCA(t *testing.T, path string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestConfigErrorsDoNotEchoSecrets(t *testing.T) {
	for name, tail := range map[string]string{
		"unknown key":  "\n    scopee: typo",
		"wrong type":   "\n    enabled: [1]",
		"syntax error": "\n    scope: [unclosed",
		"bad duration": "\n  timeout: soon",
	} {
		t.Run(name, func(t *testing.T) {
			y := strings.Replace(minimalYAML, `api_roots: ["http://192.0.2.10:8080"]`,
				"api_roots: [\"http://192.0.2.10:8080\"]\n  oauth2:\n    client_id: chfgw\n    client_secret: do-not-print-me"+tail, 1)
			_, err := Parse([]byte(y))
			if err == nil {
				t.Fatal("bad configuration accepted")
			}
			if strings.Contains(err.Error(), "do-not-print-me") {
				t.Fatalf("error echoes the secret:\n%v", err)
			}
		})
	}
}
