package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/logging"
)

// logRedactions remove authentication material that IMS components may log
// (for example ims_auth at DEBUG prints HA1/XRES; SIP Authorization headers
// carry digest responses). Logs streamed to the UI never contain them.
var logRedactions = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(ha1|xres|res|ck|ik|ki|opc|op|k|sqn|autn|auts|rand|password|passwd|secret|token|api[_-]?key)(\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`),
	regexp.MustCompile(`(?i)\b(response|auts|cnonce)(\s*=\s*)("[^"]*"|[^\s,;]+)`),
	regexp.MustCompile(`(?i)\b([0-9a-f]{32,})\b`), // long hex strings: keys, vectors, hashes
}

// RedactLogLine removes secret material from a log line.
func RedactLogLine(s string) string {
	s = logRedactions[0].ReplaceAllString(s, "${1}${2}"+logging.Redacted)
	s = logRedactions[1].ReplaceAllString(s, "${1}${2}"+logging.Redacted)
	s = logRedactions[2].ReplaceAllString(s, logging.Redacted)
	return s
}

type journalJSON struct {
	Realtime string          `json:"__REALTIME_TIMESTAMP"`
	Cursor   string          `json:"__CURSOR"`
	Priority string          `json:"PRIORITY"`
	PID      string          `json:"_PID"`
	Unit     string          `json:"_SYSTEMD_UNIT"`
	Message  json.RawMessage `json:"MESSAGE"`
}

func decodeMessage(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var b []byte
	if json.Unmarshal(raw, &b) == nil {
		return string(b)
	}
	return ""
}

func (s *Server) handleJournal(w http.ResponseWriter, r *http.Request) {
	unit := r.URL.Query().Get("unit")
	if !unitAllowed(unit) {
		writeErr(w, http.StatusForbidden, "forbidden", fmt.Errorf("unit %q is not on the allow-list", unit))
		return
	}
	lines, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	if lines <= 0 || lines > 5000 {
		lines = 200
	}
	args := []string{"-u", unit, "-o", "json", "--no-pager", "-n", strconv.Itoa(lines),
		"--output-fields=MESSAGE,PRIORITY,_PID,_SYSTEMD_UNIT"}
	// Optional time window, as unix seconds (used by call traces).
	for _, p := range []string{"since", "until"} {
		if v := r.URL.Query().Get(p); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n <= 0 {
				writeErr(w, http.StatusBadRequest, "bad_request", fmt.Errorf("%s must be unix seconds", p))
				return
			}
			args = append(args, "--"+p+"=@"+strconv.FormatInt(n, 10))
		}
	}
	follow := r.URL.Query().Get("follow") == "1"
	if follow {
		args = append(args, "-f")
	}
	cmd := exec.CommandContext(r.Context(), "journalctl", args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	if err := cmd.Start(); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	defer func() { _ = cmd.Wait() }()
	w.Header().Set("Content-Type", "application/x-ndjson")
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var j journalJSON
		if json.Unmarshal(sc.Bytes(), &j) != nil {
			continue
		}
		us, _ := strconv.ParseInt(j.Realtime, 10, 64)
		prio, _ := strconv.Atoi(j.Priority)
		e := agentapi.JournalEntry{
			TS:       time.UnixMicro(us).UTC(),
			Unit:     j.Unit,
			Priority: prio,
			PID:      j.PID,
			Message:  RedactLogLine(decodeMessage(j.Message)),
			Cursor:   j.Cursor,
		}
		if e.Unit == "" {
			e.Unit = unit
		}
		if err := enc.Encode(e); err != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
}
