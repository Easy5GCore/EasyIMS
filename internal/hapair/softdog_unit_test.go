package hapair

import (
	"os"
	"strings"
	"testing"
)

// After a reboot the softdog was never loaded on the throwaway pair: Ubuntu's
// kernel package blacklists softdog and systemd-modules-load honours the
// blacklist, so SoftdogLoadFile loads nothing and the controller reported the
// softdog "unavailable" (no reboot of a hung node). The controller's unit
// loads it with an explicit modprobe (which ignores the blacklist), outside
// its sandbox (ProtectKernelModules), on every start.
func TestControllerUnitLoadsSoftdog(t *testing.T) {
	b, err := os.ReadFile("../../packaging/systemd/easyims-ha.service")
	if err != nil {
		t.Fatal(err)
	}
	pre, start := -1, -1
	for i, l := range strings.Split(string(b), "\n") {
		switch strings.TrimSpace(l) {
		case "ExecStartPre=-+/usr/sbin/modprobe softdog":
			pre = i
		case "ExecStart=/usr/bin/easyims-agent ha":
			start = i
		}
	}
	if pre < 0 || start < 0 || pre > start {
		t.Fatalf("the controller unit does not load the softdog before it starts (ExecStartPre line %d, ExecStart line %d)", pre, start)
	}
}
