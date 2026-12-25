package agent

import (
	"testing"

	"github.com/paulmataruso/easyims/internal/hanet"
)

// A deployment writes the HA target and drop-ins through the agent: every
// one of those paths must be writable, and every managed unit controllable.
func TestHAUnitFilesAreWritable(t *testing.T) {
	for _, f := range hanet.UnitFiles(hanet.ManagedUnits) {
		if !pathAllowed(f.Path) {
			t.Errorf("the agent refuses %s", f.Path)
		}
	}
	for _, u := range hanet.ManagedUnits {
		if !unitAllowed(u) {
			t.Errorf("the agent refuses to control %s", u)
		}
	}
}
