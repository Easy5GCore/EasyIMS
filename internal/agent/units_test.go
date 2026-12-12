package agent

import (
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func TestUnitActionNoOp(t *testing.T) {
	running := agentapi.UnitStatus{LoadState: "loaded", ActiveState: "active", SubState: "running", MainPID: 100, UnitFileState: "enabled"}
	restarted := running
	restarted.MainPID = 200
	stopped := agentapi.UnitStatus{LoadState: "loaded", ActiveState: "inactive", SubState: "dead", UnitFileState: "disabled"}
	failed := agentapi.UnitStatus{LoadState: "loaded", ActiveState: "failed", SubState: "failed", UnitFileState: "enabled"}
	missing := agentapi.UnitStatus{LoadState: "not-found", ActiveState: "inactive"}
	cases := []struct {
		name          string
		action        string
		before, after agentapi.UnitStatus
		want          bool
	}{
		{"start of a running unit", "start", running, running, true},
		{"start of a stopped unit", "start", stopped, running, false},
		{"start of a failed unit", "start", failed, running, false},
		{"start that replaced the process", "start", running, restarted, false},
		{"stop of a running unit", "stop", running, stopped, false},
		{"stop of a stopped unit", "stop", stopped, stopped, true},
		{"stop of a failed unit", "stop", failed, failed, true},
		{"restart always changes", "restart", running, running, false},
		{"reload always changes", "reload", running, running, false},
		{"daemon-reload always counts", "daemon-reload", running, running, false},
		{"enable of an enabled unit", "enable", running, running, true},
		{"enable of a disabled unit", "enable", stopped, running, false},
		{"disable of a disabled unit", "disable", stopped, stopped, true},
		{"disable of an enabled unit", "disable", running, stopped, false},
		{"unknown unit", "stop", missing, missing, false},
	}
	for _, c := range cases {
		if got := unitActionNoOp(c.action, c.before, c.after); got != c.want {
			t.Errorf("%s: no-op = %v, want %v", c.name, got, c.want)
		}
	}
}
