package backupfmt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func init() { testWorkFactor = 10 }

func pass(t *testing.T) string {
	t.Helper()
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func build(t *testing.T, p string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := NewWriter(&buf, p, Manifest{Kind: KindSubscribers, Created: time.Now(), Hostname: "ims1", Counts: map[string]int{"subscribers": 2}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.AddDir("dir", FileMeta{Mode: 0o750, ModTime: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"dir/a.txt", "b.json"} {
		if c, ok := files[n]; ok {
			if err := w.AddBytes(n, []byte(c), 0o640); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRoundTrip(t *testing.T) {
	p := pass(t)
	b := build(t, p, map[string]string{"dir/a.txt": "hello", "b.json": `{"x":1}`})
	m, files, err := ReadAll(bytes.NewReader(b), p, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if m.Kind != KindSubscribers || m.Format != Format || m.FormatVersion != Version || m.Counts["subscribers"] != 2 {
		t.Fatalf("manifest %+v", m)
	}
	if string(files["dir/a.txt"]) != "hello" || string(files["b.json"]) != `{"x":1}` {
		t.Fatalf("files %v", files)
	}

	v, err := Verify(bytes.NewReader(b), p)
	if err != nil {
		t.Fatal(err)
	}
	if v.Files != 2 || v.Dirs != 1 || v.Bytes != 12 { // the manifest is read by Open and SHA256SUMS checked, not counted
		t.Fatalf("verified %+v", v)
	}
	r, err := Open(bytes.NewReader(b), p)
	if err != nil {
		t.Fatal(err)
	}
	modes := map[string]int64{}
	for {
		e, err := r.Next()
		if err != nil {
			break
		}
		_, _ = io.Copy(io.Discard, e.Body)
		modes[e.Header.Name] = e.Header.Mode
	}
	if modes["dir/a.txt"] != 0o640 {
		t.Fatalf("modes %v", modes)
	}
}

func TestWrongPassphraseAndNotBackup(t *testing.T) {
	p := pass(t)
	b := build(t, p, map[string]string{"b.json": "{}"})
	if _, err := Open(bytes.NewReader(b), p+"x"); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	if _, err := Open(strings.NewReader("hello world, not age"), p); !errors.Is(err, ErrNotBackup) {
		t.Fatalf("not a backup: %v", err)
	}
	// Truncated: authenticated encryption reports damage, never wrong data.
	if _, _, err := ReadAll(bytes.NewReader(b[:len(b)-40]), p, 1<<20); err == nil {
		t.Fatal("truncated backup accepted")
	}
}

func TestPassphraseRules(t *testing.T) {
	if CheckPassphrase("short") == nil || CheckPassphrase(" leading-space-pass") == nil {
		t.Fatal("weak passphrases accepted")
	}
	if err := CheckPassphrase("correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewWriter(io.Discard, "short", Manifest{Kind: KindFull}); err == nil {
		t.Fatal("writer accepted a short passphrase")
	}
}

// raw writes an archive by hand, for formats the writer refuses to make.
func raw(t *testing.T, p string, entries [][2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	r, _ := age.NewScryptRecipient(p)
	r.SetWorkFactor(10)
	enc, err := age.Encrypt(&buf, r)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(enc)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: e[0], Size: int64(len(e[1])), Mode: 0o600})
		_, _ = tw.Write([]byte(e[1]))
	}
	_ = tw.Close()
	_ = gz.Close()
	_ = enc.Close()
	return buf.Bytes()
}

func TestNewerFormatRefused(t *testing.T) {
	p := pass(t)
	m, _ := json.Marshal(Manifest{Format: Format, FormatVersion: Version + 1, Kind: KindFull})
	b := raw(t, p, [][2]string{{ManifestName, string(m)}})
	if _, err := Open(bytes.NewReader(b), p); !errors.Is(err, ErrNewerFormat) {
		t.Fatalf("newer format: %v", err)
	}
}

func TestChecksumsEnforced(t *testing.T) {
	p := pass(t)
	m, _ := json.Marshal(Manifest{Format: Format, FormatVersion: Version, Kind: KindSubscribers})
	// A file whose checksum is wrong.
	bad := raw(t, p, [][2]string{{ManifestName, string(m)}, {"a", "hello"},
		{SumsName, strings.Repeat("0", 64) + "  " + ManifestName + "\n" + strings.Repeat("0", 64) + "  a\n"}})
	if _, _, err := ReadAll(bytes.NewReader(bad), p, 1<<20); !errors.Is(err, ErrChecksum) {
		t.Fatalf("bad checksum: %v", err)
	}
	// No SHA256SUMS at all.
	none := raw(t, p, [][2]string{{ManifestName, string(m)}, {"a", "hello"}})
	if _, _, err := ReadAll(bytes.NewReader(none), p, 1<<20); !errors.Is(err, ErrChecksum) {
		t.Fatalf("missing sums: %v", err)
	}
	// Manifest not first.
	late := raw(t, p, [][2]string{{"a", "hello"}, {ManifestName, string(m)}})
	if _, err := Open(bytes.NewReader(late), p); !errors.Is(err, ErrNotBackup) {
		t.Fatalf("manifest not first: %v", err)
	}
	// Path traversal.
	trav := raw(t, p, [][2]string{{ManifestName, string(m)}, {"../evil", "x"}})
	if _, err := Verify(bytes.NewReader(trav), p); err == nil {
		t.Fatal("path traversal accepted")
	}
}

func TestNames(t *testing.T) {
	ts := time.Date(2026, 12, 14, 5, 6, 7, 0, time.UTC)
	n := FileName(KindFull, "ims dev_1", ts)
	if n != "easyims-ims-dev-1-20261214T050607Z.easyims-backup" || !ValidName(n) || KindOfName(n) != KindFull {
		t.Fatalf("name %q", n)
	}
	s := FileName(KindSubscribers, "ims1", ts)
	if !ValidName(s) || KindOfName(s) != KindSubscribers {
		t.Fatalf("name %q", s)
	}
	if !ValidName("easyims-ims1-20261214T050607Z-pre-restore.easyims-backup") {
		t.Fatal("labelled name refused")
	}
	for _, bad := range []string{"../x.easyims-backup", "easyims-a-b.easyims-backup", "easyims-ims1-20261214T050607Z.tar"} {
		if ValidName(bad) {
			t.Fatalf("%q accepted", bad)
		}
	}
}
