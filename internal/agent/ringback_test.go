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
	if got := strings.Join(parseNoEncoder(out), ","); got != "AMR,AMR-WB" {
		t.Errorf("got %q", got)
	}
	if got := parseNoEncoder("AMR: fully supported\nAMR-WB: fully supported\n"); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestRtpengineStaleLib(t *testing.T) {
	old := "7f00-7f01 r-xp 0 08:01 5 /usr/lib/x86_64-linux-gnu/libavcodec.so.62.1 (deleted)\n"
	cur := "7f00-7f01 r-xp 0 08:01 5 /usr/lib/x86_64-linux-gnu/libavcodec.so.62.1\n7f02-7f03 r-xp 0 08:01 6 /usr/lib/x86_64-linux-gnu/libfoo.so (deleted)\n"
	if !rtpengineStaleLib(old) || rtpengineStaleLib(cur) || rtpengineStaleLib("") {
		t.Error("stale detection wrong")
	}
}

// The installer must give rtpengine the AMR encoders (libavcodec-extra), or
// the ringback cannot be played into AMR and AMR-WB calls.
func TestInstallerPackagesAMREncoders(t *testing.T) {
	b, err := os.ReadFile("../../packaging/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "\n\tlibavcodec-extra\n") {
		t.Error("packaging/install.sh does not install libavcodec-extra")
	}
}
