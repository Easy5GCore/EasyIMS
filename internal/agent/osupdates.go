package agent

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"time"

	"github.com/paulmataruso/easyims/internal/osupdate"
)

// osUpdates asks needrestart which services run on outdated libraries and
// reads the reboot-required flag. It only reads: -r l makes needrestart list
// and never restart anything, whatever its configuration says.
func osUpdates(ctx context.Context) osupdate.Report {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var r osupdate.Report
	if _, err := exec.LookPath("needrestart"); err != nil {
		r = osupdate.ParseBatch("")
		r.NeedrestartMissing = true
	} else if out, err := run(ctx, "needrestart", "-b", "-r", "l"); err != nil {
		r = osupdate.ParseBatch(out)
		r.Error = err.Error()
	} else {
		r = osupdate.ParseBatch(out)
	}
	_, statErr := os.Stat(osupdate.RebootRequiredPath)
	pkgs, _ := os.ReadFile(osupdate.RebootPackagesPath)
	r.ApplyRebootRequired(statErr == nil, string(pkgs))
	nr, _ := os.ReadFile(osupdate.NeedrestartConfPath)
	ua, _ := os.ReadFile(osupdate.UnattendedConfPath)
	r.CheckPolicy(string(nr), string(ua))
	r.CheckedAt = time.Now().UTC()
	return r
}

func (s *Server) handleOSUpdates(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, osUpdates(r.Context()))
}
