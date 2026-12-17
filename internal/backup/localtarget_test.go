package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalTarget(t *testing.T) {
	e := &Engine{Dir: filepath.Join(t.TempDir(), "store")}
	dir := filepath.Join(t.TempDir(), "mnt", "backups")
	data := []byte(strings.Repeat("backup bytes ", 1000))
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])
	name := "easyims-ims1-20261214T020000Z.easyims-backup"

	if err := e.TargetTest(dir); err != nil {
		t.Fatal(err)
	}
	got, err := e.TargetPut(dir, name, int64(len(data)), want, strings.NewReader(string(data)))
	if err != nil || got != want {
		t.Fatalf("put: %v %q", err, got)
	}
	// A wrong size or checksum is refused and leaves nothing behind.
	if _, err := e.TargetPut(dir, "easyims-ims1-20261214T030000Z.easyims-backup", int64(len(data))+1, "", strings.NewReader(string(data))); err == nil {
		t.Fatal("size mismatch accepted")
	}
	if _, err := e.TargetPut(dir, "easyims-ims1-20261214T030000Z.easyims-backup", int64(len(data)), strings.Repeat("0", 64), strings.NewReader(string(data))); err == nil {
		t.Fatal("checksum mismatch accepted")
	}
	list, err := e.TargetList(dir)
	if err != nil || len(list) != 1 || list[0].Name != name || list[0].Size != int64(len(data)) {
		t.Fatalf("list %+v %v", list, err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Fatalf("leftovers: %v", ents)
	}
	f, size, err := e.TargetOpen(dir, name)
	if err != nil || size != int64(len(data)) {
		t.Fatalf("open: %d %v", size, err)
	}
	if b, _ := io.ReadAll(f); string(b) != string(data) {
		t.Fatal("open returned different content")
	}
	f.Close()
	if _, _, err := e.TargetOpen(dir, "easyims-ims1-20261214T040000Z.easyims-backup"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("open missing: %v", err)
	}
	if _, _, err := e.TargetOpen(dir, "../etc/passwd"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("open odd name: %v", err)
	}
	// Only backup file names are written or deleted; system and store
	// directories and odd paths are refused.
	if _, err := e.TargetPut(dir, "../x.easyims-backup", 0, "", strings.NewReader("x")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("odd name: %v", err)
	}
	if err := e.TargetDelete(dir, "passwd"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("delete other file: %v", err)
	}
	for _, bad := range []string{"", "relative/dir", "/etc/easyims", "/usr/local", "/", e.Dir, e.Dir + "/uploads", dir + "/../x", dir + "/"} {
		if err := e.CheckTargetDir(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
	if err := e.TargetDelete(dir, name); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.TargetList(dir); len(list) != 0 {
		t.Fatalf("not deleted: %v", list)
	}
}
