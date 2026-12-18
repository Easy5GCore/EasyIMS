package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteRingback(t *testing.T) {
	p := filepath.Join(t.TempDir(), "share", "ringback.wav")
	r, err := writeRingback(p, "us")
	if err != nil || !r.Changed || r.Bytes < 1000000 {
		t.Fatalf("first write: %+v %v", r, err)
	}
	st, err := os.Stat(p)
	if err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("file: %v %v", st, err)
	}
	if r, err = writeRingback(p, "us"); err != nil || r.Changed {
		t.Fatalf("same zone again must not rewrite: %+v %v", r, err)
	}
	if r, err = writeRingback(p, "de"); err != nil || !r.Changed {
		t.Fatalf("another zone must replace: %+v %v", r, err)
	}
	if _, err = writeRingback(p, "zz"); err == nil {
		t.Fatal("unknown zone accepted")
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".ringback-*"))
	if len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestParseNoEncoder(t *testing.T) {
	out := "                PCMA: fully supported\n                 EVS: not supported\n                 AMR: supported for decoding only\n              AMR-WB: supported for decoding only\n     telephone-event: fully supported\n"
	if got := strings.Join(parseNoEncoder(out), ","); got != "EVS,AMR,AMR-WB" {
		t.Errorf("got %q", got)
	}
	if got := parseNoEncoder("AMR: fully supported\nAMR-WB: fully supported\n"); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}
