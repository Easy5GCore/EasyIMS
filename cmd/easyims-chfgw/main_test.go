package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goodConfig = `
diameter:
  listen: 127.0.0.1:3874
  origin_host: chfgw.ims.mnc001.mcc001.3gppnetwork.org
  origin_realm: ims.mnc001.mcc001.3gppnetwork.org
  allowed_peers: [scscf.ims.mnc001.mcc001.3gppnetwork.org]
chf:
  api_roots: ["http://192.0.2.10:8080"]
  oauth2: {enabled: true, token_url: "http://192.0.2.11/oauth2/token", client_id: chfgw, client_secret: do-not-print-me}
nf:
  instance_id: 6f1c1a52-58b5-4bd5-9c39-0d6a3d0d2a11
http:
  listen: 127.0.0.1:9171
`

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "chfgw.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheck(t *testing.T) {
	var out, errs bytes.Buffer
	if code := run([]string{"-config", writeConfig(t, goodConfig), "-check"}, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	if strings.TrimSpace(out.String()) != "configuration OK" {
		t.Fatalf("stdout %q", out.String())
	}
}

func TestCheckRejects(t *testing.T) {
	var out, errs bytes.Buffer
	bad := strings.Replace(goodConfig, "127.0.0.1:3874", "0.0.0.0:3874", 1)
	if code := run([]string{"-config", writeConfig(t, bad), "-check"}, &out, &errs); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(errs.String(), "diameter.listen") {
		t.Fatalf("stderr %q", errs.String())
	}
	if strings.Contains(out.String()+errs.String(), "do-not-print-me") {
		t.Fatal("the client secret was printed")
	}
	if code := run([]string{"-config", filepath.Join(t.TempDir(), "missing.yaml")}, &out, &errs); code != 2 {
		t.Fatalf("missing file: exit %d", code)
	}
	if code := run([]string{"-bogus"}, &out, &errs); code != 2 {
		t.Fatalf("unknown flag: exit %d", code)
	}
}

func TestVersion(t *testing.T) {
	var out, errs bytes.Buffer
	if code := run([]string{"-version"}, &out, &errs); code != 0 || out.Len() == 0 {
		t.Fatalf("exit %d, output %q", code, out.String())
	}
}
