package ims

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/configengine"
)

func testSite() Site {
	s := Defaults()
	s.PCSCF.IP = "192.0.2.10"
	s.Rx.PeerIP = "192.0.2.20"
	return s
}

func TestRenderRoundTrip(t *testing.T) {
	files, err := Render(testSite())
	if err != nil {
		t.Fatal(err)
	}
	dump := os.Getenv("EASYIMS_RENDER_DUMP")
	for _, f := range files {
		if strings.Contains(f.Content, "[[") && strings.HasSuffix(f.Path, ".cfg") && !strings.Contains(f.Path, "route/") && strings.Contains(f.Content, "[[.") {
			t.Errorf("%s: unrendered template action", f.Path)
		}
		masked, found := configengine.Mask(f.Component, f.Path, f.Content)
		if masked != f.Content || len(found) != 0 {
			t.Errorf("%s: rendered content does not survive masking unchanged (found %v)", f.Path, found)
		}
		if dump != "" {
			p := filepath.Join(dump, f.Path)
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, []byte(f.Content), 0o644)
		}
	}
}

func TestValidate(t *testing.T) {
	s := testSite()
	s.PCSCF.IP = "0.0.0.0"
	s.Normalize()
	if err := s.Validate(); err == nil {
		t.Fatal("wildcard address accepted")
	}
	s = Defaults()
	s.Normalize()
	if err := s.Validate(); err == nil {
		t.Fatal("missing P-CSCF address accepted")
	}
}

func TestSpliceHosts(t *testing.T) {
	block := HostsBlock(testSite())
	in := "127.0.0.1 localhost\n"
	once := SpliceHosts(in, block)
	twice := SpliceHosts(once, block)
	if once != twice {
		t.Fatalf("splice is not idempotent:\n%s\n---\n%s", once, twice)
	}
	if !strings.HasPrefix(once, in) {
		t.Fatal("existing entries changed")
	}
}
