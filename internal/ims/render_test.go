package ims

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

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
	// IPv6 CSCF addresses are refused, not rendered half-working.
	for _, set := range []func(*Site){
		func(s *Site) { s.PCSCF.IP = "2001:db8::10" },
		func(s *Site) { s.PCSCF.CoreIP = "2001:db8::11" },
		func(s *Site) { s.SCSCF.IP = "::1" },
	} {
		s = testSite()
		set(&s)
		s.Normalize()
		err := s.Validate()
		if err == nil || !strings.Contains(err.Error(), "IPv6, which EasyIMS doesn't support yet") {
			t.Fatalf("IPv6 CSCF address: %v", err)
		}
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

func TestZoneSerial(t *testing.T) {
	s := testSite()
	s.Normalize()
	z := renderZone(s, s.Domain)
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	first := withSerial(z, "", now)
	if !strings.Contains(first, "2026121001 ; serial") {
		t.Fatalf("first serial:\n%s", first)
	}
	if again := withSerial(z, first, now); again != first {
		t.Fatal("serial changed without a content change")
	}
	s.SCSCF.Port = 6070
	bumped := withSerial(renderZone(s, s.Domain), first, now)
	if !strings.Contains(bumped, "2026121002 ; serial") {
		t.Fatalf("serial not bumped:\n%s", bumped)
	}
}

func TestHostsModes(t *testing.T) {
	s := testSite()
	if b := HostsBlock(s); b != "" {
		t.Fatalf("bind mode with all names in zones should need no hosts entries, got:\n%s", b)
	}
	s.Rx.PeerFQDN = "pcrf.localdomain"
	if b := HostsBlock(s); !strings.Contains(b, "pcrf.localdomain") || strings.Contains(b, "pcscf.") {
		t.Fatalf("bind mode should list only out-of-zone names, got:\n%s", b)
	}
	s.DNS.Mode = "hosts"
	if b := HostsBlock(s); !strings.Contains(b, "hss.") {
		t.Fatalf("hosts mode should list every name, got:\n%s", b)
	}
	in := "127.0.0.1 localhost\n"
	with := SpliceHosts(in, HostsBlock(s))
	if got := SpliceHosts(with, ""); got != in {
		t.Fatalf("removing the block left:\n%q", got)
	}
}

// The P-CSCF's TCP source address (tcp_source_ipv4 or tcp_source_ipv6) and
// its listen lines follow the P-CSCF address's family: the IPv6 one was
// left out of the configuration. The site's validation still refuses an
// IPv6 P-CSCF (its IPsec listener and Rx/N5 are IPv4 only), so this renders
// the templates without it.
func TestPCSCFTCPSourceFollowsFamily(t *testing.T) {
	for _, tc := range []struct{ ip, source, other, host string }{
		{"192.0.2.10", "tcp_source_ipv4=192.0.2.10\n", "tcp_source_ipv6", "192.0.2.10"},
		{"2001:db8::10", "tcp_source_ipv6=2001:db8::10\n", "tcp_source_ipv4", "[2001:db8::10]"},
	} {
		s := testSite()
		s.PCSCF.IP = tc.ip
		s.Normalize()
		files, err := renderMappings(layout(), s)
		if err != nil {
			t.Fatal(err)
		}
		var cfg string
		for _, f := range files {
			if strings.HasSuffix(f.Path, "kamailio_pcscf/pcscf.cfg") {
				cfg = f.Content
			}
		}
		if cfg == "" {
			t.Fatal("no pcscf.cfg")
		}
		if !strings.Contains(cfg, tc.source) || strings.Contains(cfg, tc.other) {
			t.Errorf("%s: want %q and no %s:\n%s", tc.ip, tc.source, tc.other, cfg)
		}
		for _, proto := range []string{"udp", "tcp"} {
			if want := "listen=" + proto + ":" + tc.host + ":" + strconv.Itoa(s.PCSCF.Port) + "\n"; !strings.Contains(cfg, want) {
				t.Errorf("%s: no %q", tc.ip, want)
			}
		}
	}
	// And Render (with validation) still refuses the IPv6 P-CSCF.
	s := testSite()
	s.PCSCF.IP = "2001:db8::10"
	if _, err := Render(s); err == nil || !strings.Contains(err.Error(), "IPv6") {
		t.Errorf("IPv6 P-CSCF rendered through validation: %v", err)
	}
}
