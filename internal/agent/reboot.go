package agent

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/osupdate"
)

// rebootUnit is the transient systemd unit that carries the reboot. Its name
// is how a second request finds the first one still pending.
const rebootUnit = "easyims-reboot"

// rebootDelaySeconds is the time the API has to answer and audit before the
// host goes down; it is also the --on-active value below.
const rebootDelaySeconds = 5

// rebootCommand is the one command the agent runs to reboot the host: a
// transient timer that runs systemctl reboot five seconds from now, so the
// HTTP answer and the audit write complete first.
func rebootCommand() (string, []string) {
	return "systemd-run", []string{
		"--unit=" + rebootUnit,
		"--description=EasyIMS operator reboot",
		"--on-active=5s",
		"/usr/bin/systemctl", "reboot",
	}
}

// rebootRunner runs allow-listed commands; tests replace it.
type rebootRunner func(ctx context.Context, name string, args ...string) (string, error)

// scheduleReboot schedules the reboot unless one is already pending. pending
// reports whether the transient timer is active.
func scheduleReboot(ctx context.Context, runCmd rebootRunner) (scheduled bool, err error) {
	if out, _ := runCmd(ctx, "systemctl", "is-active", rebootUnit+".timer"); strings.TrimSpace(out) == "active" {
		return false, nil
	}
	name, args := rebootCommand()
	if !commandAllowed(name, args) {
		return false, os.ErrPermission
	}
	if out, err := runCmd(ctx, name, args...); err != nil {
		// A second request racing the first: the unit exists, so the
		// reboot is already pending.
		if strings.Contains(out, "already exists") || strings.Contains(out, "already loaded") {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *Server) handleReboot(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	_, statErr := os.Stat(osupdate.RebootRequiredPath)
	scheduled, err := scheduleReboot(ctx, run)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "reboot_failed", err)
		return
	}
	writeJSON(w, agentapi.RebootResponse{Scheduled: scheduled, InSeconds: rebootDelaySeconds, RebootRequired: statErr == nil})
}
