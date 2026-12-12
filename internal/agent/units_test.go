package agent

import (
	"slices"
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

func TestReplacedModules(t *testing.T) {
	none := func(string) bool { return false }
	// A CSCF started before build-pcscf-modules.sh replaced the modules
	// (moved to .old and removed), plus files that don't count.
	maps := `55d0c0a00000-55d0c0a40000 r--p 00000000 08:01 1311 /usr/sbin/kamailio
7f10a0000000-7f10a0010000 r--p 00000000 08:01 2001 /usr/lib/easyims/kamailio/.old/modules/ims_usrloc_scscf.so (deleted)
7f10a0010000-7f10a0050000 r-xp 00010000 08:01 2001 /usr/lib/easyims/kamailio/.old/modules/ims_usrloc_scscf.so (deleted)
7f10a0100000-7f10a0110000 r--p 00000000 08:01 2002 /usr/lib/easyims/kamailio/.old/modules/cdp.so (deleted)
7f10a0200000-7f10a0210000 r--p 00000000 08:01 3001 /usr/lib/easyims/kamailio/modules/auth.so
7f10a0300000-7f10a0310000 r--p 00000000 08:01 4001 /usr/lib/x86_64-linux-gnu/libssl.so.3 (deleted)
7f10a0400000-7f10a0410000 rw-s 00000000 00:01 5001 /dev/zero (deleted)
`
	if got := replacedModules(maps, none); !slices.Equal(got, []string{"cdp.so", "ims_usrloc_scscf.so"}) {
		t.Fatalf("replaced %v", got)
	}
	if got := replacedModules("55d0c0a00000-55d0c0a40000 r--p 00000000 08:01 1311 /usr/sbin/kamailio\n", none); got != nil {
		t.Fatalf("nothing replaced: %v", got)
	}

	// EasyIMS builds ims_dialog now: a CSCF that loads EasyIMS's modules
	// still runs Ubuntu's copy; the TAS, which loads none of EasyIMS's
	// modules (its mpath does not search them), does not count.
	owned := func(n string) bool { return n == "ims_dialog.so" || n == "auth.so" }
	cscf := `7f10a0200000-7f10a0210000 r--p 00000000 08:01 3001 /usr/lib/easyims/kamailio/modules/auth.so
7f10a0500000-7f10a0510000 r--p 00000000 08:01 6001 /usr/lib/x86_64-linux-gnu/kamailio/modules/ims_dialog.so
7f10a0510000-7f10a0520000 r-xp 00010000 08:01 6001 /usr/lib/x86_64-linux-gnu/kamailio/modules/ims_dialog.so
7f10a0600000-7f10a0610000 r--p 00000000 08:01 6002 /usr/lib/x86_64-linux-gnu/kamailio/modules/tm.so
`
	if got := replacedModules(cscf, owned); !slices.Equal(got, []string{"ims_dialog.so"}) {
		t.Fatalf("shadowed %v", got)
	}
	tas := `7f10a0500000-7f10a0510000 r--p 00000000 08:01 6001 /usr/lib/x86_64-linux-gnu/kamailio/modules/auth.so
7f10a0600000-7f10a0610000 r--p 00000000 08:01 6002 /usr/lib/x86_64-linux-gnu/kamailio/modules/tm.so
`
	if got := replacedModules(tas, owned); got != nil {
		t.Fatalf("TAS: %v", got)
	}
}
