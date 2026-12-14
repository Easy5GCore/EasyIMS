package backupfmt

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestIdentityRoundTrip(t *testing.T) {
	identity, recipient, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(recipient, "age1") || !IsIdentity(identity) || strings.Contains(recipient, "SECRET") {
		t.Fatalf("recipient %q identity ok=%v", recipient, IsIdentity(identity))
	}
	rec, err := ParseRecipients("# a comment\n" + recipient + "  # trailing\n")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	w, err := NewWriterTo(&buf, rec, Manifest{Kind: KindSubscribers, Created: time.Now(), Hostname: "ims1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.AddBytes("b.json", []byte("{}"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// The identity opens it, as a whole file with its comments.
	m, files, err := ReadAll(bytes.NewReader(buf.Bytes()), identity, 1<<20)
	if err != nil || m.Kind != KindSubscribers || string(files["b.json"]) != "{}" {
		t.Fatalf("open with identity: %v", err)
	}
	if v, err := Verify(bytes.NewReader(buf.Bytes()), identity); err != nil || v.Files != 1 {
		t.Fatalf("verify: %v %+v", err, v)
	}
	// Another identity, and a passphrase, don't.
	other, _, _ := GenerateIdentity()
	if _, err := Open(bytes.NewReader(buf.Bytes()), other); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("other identity: %v", err)
	}
	if _, err := Open(bytes.NewReader(buf.Bytes()), "a passphrase of enough length"); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("passphrase on a key backup: %v", err)
	}
	// A passphrase backup doesn't open with an identity either.
	pb := build(t, "a passphrase of enough length", map[string]string{"b.json": "{}"})
	if _, err := Open(bytes.NewReader(pb), identity); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("identity on a passphrase backup: %v", err)
	}
}

func TestSecretChecks(t *testing.T) {
	identity, recipient, _ := GenerateIdentity()
	if CheckSecret(identity) != nil || CheckSecret("a passphrase of enough length") != nil {
		t.Fatal("valid secrets refused")
	}
	if CheckSecret("short") == nil || CheckSecret("AGE-SECRET-KEY-1NOTAKEY") == nil {
		t.Fatal("invalid secrets accepted")
	}
	got, err := RecipientsOf(identity)
	if err != nil || got != recipient {
		t.Fatalf("RecipientsOf = %q, %v (want %q)", got, err, recipient)
	}
	if _, err := ParseRecipients("not-a-key"); err == nil {
		t.Fatal("bad recipient accepted")
	}
	if _, err := ParseRecipients("  \n# only a comment"); err == nil {
		t.Fatal("empty recipient list accepted")
	}
	if _, err := RecipientsForSecret(identity); err != nil {
		t.Fatal(err)
	}
	if _, err := NewWriterTo(&bytes.Buffer{}, nil, Manifest{Kind: KindFull}); err == nil {
		t.Fatal("writer without recipients")
	}
}
