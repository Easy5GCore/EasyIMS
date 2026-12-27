package backup

import (
	"regexp"
	"strings"
	"testing"
)

func TestSecretPlaceholder(t *testing.T) {
	a, b := newMasker([]byte("key-one")), newMasker([]byte("key-two"))
	re := regexp.MustCompile(`^«secret [0-9a-f]{8}»$`)
	if x := a.secret("hunter2"); !re.MatchString(x) || x != a.secret("hunter2") || x == a.secret("hunter3") || x == b.secret("hunter2") {
		t.Fatalf("placeholder %q", x)
	}
	if a.secret("") != "" {
		t.Fatal("an empty value is not masked")
	}
}

func TestSecretName(t *testing.T) {
	for _, n := range []string{"ki", "KI", "k", "opc", "op", "amf", "password", "password_hash", "ha1", "ha1b", "secret", "client_secret", "token", "token_hash", "api_key", "psk", "private_key", "tls_private", "ciphertext", "totp_secret_enc", "pin1", "puk2", "adm1", "key", "auth_key", "hash", "provisioning_key"} {
		if !secretName(n) {
			t.Errorf("%s should be secret", n)
		}
	}
	for _, n := range []string{"id", "name", "imsi", "msisdn", "username", "public_key", "key_id", "sha256", "path", "content", "monkey", "sqn", "created_at"} {
		if secretName(n) {
			t.Errorf("%s should not be secret", n)
		}
	}
}

func TestMaskText(t *testing.T) {
	m := newMasker([]byte("k"))
	in := strings.Join([]string{
		"[trunk]", "type=auth", "password=PW-ONE", "secret = \"PW-TWO\"", "username=u",
		`modparam("auth_db", "db_url", "mysql://kam:PW-THREE@127.0.0.1/db")`,
		`#!define DB_URL "mysql://u:PW-FOUR@h/db"`,
		"key-string PW-FIVE", "  authentication-key PW-SIX", "psk: PW-SEVEN",
		"# password=COMMENTED-OUT", "token: «secret:name»", "listen=udp:192.0.2.1:5060", "enabled: true",
		"url: https://user:PW-EIGHT@example.net/x",
	}, "\n")
	out := m.maskText(in)
	for _, s := range []string{"PW-ONE", "PW-TWO", "PW-THREE", "PW-FOUR", "PW-FIVE", "PW-SIX", "PW-SEVEN", "PW-EIGHT", "COMMENTED-OUT"} {
		if strings.Contains(out, s) {
			t.Errorf("%s leaked:\n%s", s, out)
		}
	}
	for _, s := range []string{"type=auth", "username=u", "listen=udp:192.0.2.1:5060", "enabled: true", "token: «secret:name»", "[trunk]"} {
		if !strings.Contains(out, s) {
			t.Errorf("%q was changed:\n%s", s, out)
		}
	}
	if m.maskText("plain text only") != "plain text only" {
		t.Fatal("changed plain text")
	}
	// Equal secrets give equal placeholders; a different one differs.
	x, y := m.maskText("password=aaa"), m.maskText("password=aaa")
	z := m.maskText("password=bbb")
	if x != y || x == z {
		t.Fatalf("%s %s %s", x, y, z)
	}
}

func TestMaskJSON(t *testing.T) {
	m := newMasker([]byte("k"))
	out, ok := m.maskJSON(`{"z":1,"host":"h","trunks":[{"password":"PW","nested":{"api_key":"K1","ok":"x"}}],"url":"mysql://u:PW2@h/d"}`)
	if !ok || strings.Contains(out, `"PW"`) || strings.Contains(out, "K1") || strings.Contains(out, "PW2") || !strings.Contains(out, `"host":"h"`) || !strings.Contains(out, `"ok":"x"`) {
		t.Fatalf("%s", out)
	}
	if strings.Index(out, `"host"`) > strings.Index(out, `"z"`) {
		t.Fatalf("keys are not sorted: %s", out)
	}
	if _, ok := m.maskJSON("not json"); ok {
		t.Fatal("not json")
	}
}

func TestMaskPEMCutOff(t *testing.T) {
	m := newMasker([]byte("k"))
	out, priv := m.maskPEM("before\n-----BEGIN PRIVATE KEY-----\nAAAABBBBCCCC\n")
	if !priv || strings.Contains(out, "AAAA") || !strings.Contains(out, "before") {
		t.Fatalf("%q", out)
	}
}
