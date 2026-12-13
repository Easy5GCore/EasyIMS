package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"os/exec"
	"strconv"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// coredumpMessageID marks systemd-coredump's journal entry for a crash
// (catalog entry "Process dumped core"). EasyIMS's installer makes
// systemd-coredump the host's core handler (packaging/coredump).
const coredumpMessageID = "fc2e22bc6ee647b6b90729ab34a250b1"

type coredumpJSON struct {
	Realtime string          `json:"__REALTIME_TIMESTAMP"`
	Unit     json.RawMessage `json:"COREDUMP_UNIT"`
	Signal   json.RawMessage `json:"COREDUMP_SIGNAL_NAME"`
	Exe      json.RawMessage `json:"COREDUMP_EXE"`
	PID      json.RawMessage `json:"COREDUMP_PID"`
	File     json.RawMessage `json:"COREDUMP_FILENAME"`
}

// handleCrashes lists the crashes of allow-listed units (the services
// EasyIMS runs) in the last days (default 7, at most 90), oldest first.
// Only what identifies the crash: no core contents, no command line.
func (s *Server) handleCrashes(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 90 {
		days = 7
	}
	out, err := exec.CommandContext(r.Context(), "journalctl", "MESSAGE_ID="+coredumpMessageID,
		"--since=-"+strconv.Itoa(days)+"d", "-o", "json", "--no-pager",
		"--output-fields=COREDUMP_UNIT,COREDUMP_SIGNAL_NAME,COREDUMP_EXE,COREDUMP_PID,COREDUMP_FILENAME").Output()
	if err != nil && len(out) == 0 {
		// No journal entry at all is not an error for journalctl, but a
		// failure to run it leaves the list unknown.
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	items, files := parseCrashes(out)
	addCauses(r.Context(), items, files, readCorePrefix)
	writeJSON(w, map[string]any{"items": items})
}

// parseCrashes returns the crashes and each one's core file ("" when it
// was not kept).
func parseCrashes(out []byte) ([]agentapi.Crash, []string) {
	items, files := []agentapi.Crash{}, []string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var j coredumpJSON
		if json.Unmarshal(sc.Bytes(), &j) != nil {
			continue
		}
		unit := decodeMessage(j.Unit)
		if unit == "" || !unitAllowed(unit) {
			continue
		}
		file := decodeMessage(j.File)
		c := agentapi.Crash{Unit: unit, Signal: decodeMessage(j.Signal), Exe: decodeMessage(j.Exe),
			Stored: file != ""}
		c.PID, _ = strconv.Atoi(decodeMessage(j.PID))
		if us, err := strconv.ParseInt(j.Realtime, 10, 64); err == nil {
			c.At = time.UnixMicro(us).UTC()
		}
		items = append(items, c)
		files = append(files, file)
	}
	return items, files
}
