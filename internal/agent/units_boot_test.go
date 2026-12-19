package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUnitsHaveNoBootOrderingCycle guards the packaged units against an
// ordering loop with multi-user.target: a unit multi-user.target wants (or
// one ordered before such a unit) must not start after a unit that itself
// runs after multi-user.target. systemd breaks such a loop at boot by
// dropping a start job, which once left easyims-api stopped after a reboot.
func TestUnitsHaveNoBootOrderingCycle(t *testing.T) {
	late := []string{"multi-user.target", "graphical.target", "cloud-final.service", "default.target"}
	files, err := filepath.Glob("../../packaging/systemd/*.service")
	if err != nil || len(files) == 0 {
		t.Fatalf("no packaged units found: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "After=") {
				continue
			}
			for _, u := range strings.Fields(strings.TrimPrefix(line, "After=")) {
				for _, l := range late {
					if u == l {
						t.Errorf("%s: After=%s makes a boot ordering cycle with multi-user.target", filepath.Base(f), u)
					}
				}
			}
		}
	}
}
