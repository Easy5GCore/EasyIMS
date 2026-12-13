package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTakeSpool(t *testing.T) {
	spoolSettle = 0
	dir := t.TempDir()
	spool := filepath.Join(dir, "records.jsonl")

	// No spool: nothing to take.
	if r, err := takeSpool(spool, 0, false); err != nil || !r.EOF || r.Data != "" {
		t.Fatalf("empty: %+v %v", r, err)
	}

	// Lines longer than a page come in pages of whole lines.
	line := `{"v":1,"x":"` + strings.Repeat("a", 1000) + `"}` + "\n"
	var all strings.Builder
	for range 1500 {
		all.WriteString(line)
	}
	if err := os.WriteFile(spool, []byte(all.String()), 0o640); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	off := int64(0)
	for {
		r, err := takeSpool(spool, off, false)
		if err != nil {
			t.Fatal(err)
		}
		if !r.EOF && !strings.HasSuffix(r.Data, "\n") {
			t.Fatal("a page ends inside a line")
		}
		got.WriteString(r.Data)
		off = r.Next
		if r.EOF {
			break
		}
	}
	if got.String() != all.String() {
		t.Fatalf("read %d bytes of %d", got.Len(), all.Len())
	}
	// The producer starts a new spool meanwhile; records taken but not
	// acknowledged are handed over again first.
	if err := os.WriteFile(spool, []byte(line), 0o640); err != nil {
		t.Fatal(err)
	}
	if r, _ := takeSpool(spool, 0, false); !strings.HasPrefix(r.Data, line) || r.EOF {
		t.Fatalf("unacknowledged records not handed over again: eof %v", r.EOF)
	}
	if _, err := takeSpool(spool, 0, true); err != nil {
		t.Fatal(err)
	}
	if r, _ := takeSpool(spool, 0, false); r.Data != line || !r.EOF {
		t.Fatalf("the new spool: %q", r.Data)
	}
	if _, err := takeSpool(spool, 0, true); err != nil {
		t.Fatal(err)
	}

	// A link planted in the producer's directory is never followed.
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("do not read\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, spool); err != nil {
		t.Fatal(err)
	}
	if r, err := takeSpool(spool, 0, false); err == nil || (r != nil && r.Data != "") {
		t.Fatalf("followed a link: %+v %v", r, err)
	}
	if _, err := os.Lstat(spool + ".taken"); !os.IsNotExist(err) {
		t.Fatal("the link was kept")
	}
	// A second name of another file is refused too.
	if err := os.Link(secret, spool); err != nil {
		t.Fatal(err)
	}
	if r, err := takeSpool(spool, 0, false); err == nil || (r != nil && r.Data != "") {
		t.Fatalf("read a hard link: %+v %v", r, err)
	}
}
