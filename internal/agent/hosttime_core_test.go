package agent

import (
	"strings"
	"testing"
)

func TestCoreSourcesText(t *testing.T) {
	txt, err := coreSourcesText([]string{"198.51.100.49", " 2001:db8::1 "})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"server 198.51.100.49 iburst prefer\n", "server 2001:db8::1 iburst prefer\n"} {
		if !strings.Contains(txt, want) {
			t.Errorf("missing %q in\n%s", want, txt)
		}
	}
	// Every line chrony reads must pass the sources check the Time page uses.
	if err := checkLines(txt, sourceLineRe, "source"); err != nil {
		t.Error(err)
	}
	none, err := coreSourcesText(nil)
	if err != nil || strings.Contains(none, "server ") || !strings.HasPrefix(none, "#") {
		t.Errorf("no servers: %q %v", none, err)
	}
	for _, bad := range [][]string{{"pool.ntp.org"}, {"10.0.0.1; rm"}, {"fe80::1%eth0"}, {"1.1.1.1", "1.1.1.2", "1.1.1.3", "1.1.1.4", "1.1.1.5"}} {
		if _, err := coreSourcesText(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}
