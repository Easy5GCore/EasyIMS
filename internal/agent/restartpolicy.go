package agent

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// Restart and start-limit policy of every service EasyIMS runs (ADR-0043).
// The rendered units of the CSCFs, pyHSS and the add-on services carry
// Restart=on-failure already, but nothing set a start limit and the
// packages' own units (MariaDB, Redis, BIND, rtpengine, Asterisk, the
// monitoring stack) differ. One drop-in per unit, written by the agent,
// gives them all the same rules, whichever way a unit file got there:
//
//   - Restart=on-failure: a crash, a kill or a timeout restarts it; a clean
//     exit or an operator's stop does not.
//   - RestartSec: the wait between restarts (longer for the P-CSCF).
//   - StartLimitBurst starts in StartLimitIntervalSec: past it systemd stops
//     trying and the unit stays "failed"; the watchdog then takes over with
//     its own, slower and bounded attempts (watchdog.go).

var systemdDirs = []string{"/etc/systemd/system", "/usr/lib/systemd/system", "/lib/systemd/system"}

const restartDropIn = "10-easyims-restart.conf"

// restartSettings are a unit's values.
type restartSettings struct{ restartSec, burst, interval int }

func restartFor(unit string) restartSettings {
	if unit == "kamailio-pcscf.service" {
		return restartSettings{restartSec: 10, burst: 3, interval: 600}
	}
	return restartSettings{restartSec: 5, burst: 5, interval: 600}
}

// restartDropInText is the drop-in's content for a unit.
func restartDropInText(unit string) string {
	r := restartFor(unit)
	return fmt.Sprintf("# Written by EasyIMS: the restart and start-limit rules of every service it runs.\n"+
		"# Past %d starts in %d seconds systemd gives up; the EasyIMS watchdog takes over.\n"+
		"[Unit]\nStartLimitIntervalSec=%d\nStartLimitBurst=%d\n\n[Service]\nRestart=on-failure\nRestartSec=%d\n",
		r.burst, r.interval, r.interval, r.burst, r.restartSec)
}

// unitInstalled reports whether a unit file exists under dirs.
func unitInstalled(unit string, dirs []string) bool {
	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(d, unit)); err == nil {
			return true
		}
	}
	return false
}

// ensureRestartPolicy writes the drop-in of every installed unit and returns
// the units it changed. It does not reload systemd or restart anything: the
// rules apply to a running unit at the next daemon-reload and restart, and
// to a stopped one when it starts.
func ensureRestartPolicy(log *slog.Logger, units []string, dirs []string, etc string) (changed []string) {
	for _, u := range units {
		if !unitInstalled(u, dirs) {
			continue
		}
		p := filepath.Join(etc, u+".d", restartDropIn)
		want := restartDropInText(u)
		if b, err := os.ReadFile(p); err == nil && string(b) == want {
			continue
		}
		if err := atomicWrite(p, []byte(want), 0o644); err != nil {
			log.Warn("agent: restart policy not written", "unit", u, "err", err)
			continue
		}
		changed = append(changed, u)
	}
	return changed
}

// applyRestartPolicy is ensureRestartPolicy on this host, followed by one
// daemon-reload when something changed.
func applyRestartPolicy(ctx context.Context, log *slog.Logger) {
	changed := ensureRestartPolicy(log, watchedUnits(), systemdDirs, "/etc/systemd/system")
	if len(changed) == 0 {
		return
	}
	log.Info("agent: restart policy written", "units", strings.Join(changed, " "))
	if _, err := run(ctx, "systemctl", "daemon-reload"); err != nil {
		log.Warn("agent: daemon-reload after the restart policy failed", "err", err)
	}
}
