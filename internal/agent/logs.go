package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Limits of GET /v1/logs.
const (
	logMaxUnits     = 64
	logMaxPatterns  = 8
	logMaxPattern   = 1024
	logMaxLimit     = 1_000_000
	logDefaultLimit = 1000
	logMaxTail      = 10_000
	logDefaultScan  = 2_000_000
	logMaxScan      = 50_000_000
	logDefaultTime  = 30 * time.Second
	logMaxTime      = 15 * time.Minute
	logMaxLine      = 4 << 20
)

// cursorRe is the shape of a journald cursor ("s=…;i=…;b=…;m=…;t=…;x=…").
var cursorRe = regexp.MustCompile(`^[a-z]=[0-9a-f]+(;[a-z]=[0-9a-f]+)*$`)

type logJSON struct {
	Realtime  string `json:"__REALTIME_TIMESTAMP"`
	Cursor    string `json:"__CURSOR"`
	Priority  string `json:"PRIORITY"`
	Facility  string `json:"SYSLOG_FACILITY"`
	Ident     string `json:"SYSLOG_IDENTIFIER"`
	Comm      string `json:"_COMM"`
	PID       string `json:"_PID"`
	Unit      string `json:"_SYSTEMD_UNIT"`
	UnitField string `json:"UNIT"`
	// CoredumpUnit is the crashed unit of systemd-coredump's crash record.
	CoredumpUnit string          `json:"COREDUMP_UNIT"`
	Transport    string          `json:"_TRANSPORT"`
	Message      json.RawMessage `json:"MESSAGE"`
}

// logRequest is a validated LogQuery.
type logRequest struct {
	agentapi.LogQuery
	patterns []*regexp.Regexp
	skipped  []string
}

func parseLogRequest(r *http.Request) (*logRequest, error) {
	q, err := agentapi.ParseLogQuery(r.URL.Query())
	if err != nil {
		return nil, err
	}
	req := &logRequest{LogQuery: q}
	if len(q.Units) > logMaxUnits {
		return nil, fmt.Errorf("at most %d units", logMaxUnits)
	}
	var units []string
	for _, u := range q.Units {
		if unitAllowed(u) {
			units = append(units, u)
		} else {
			req.skipped = append(req.skipped, u)
		}
	}
	req.Units = units
	// All reads the whole journal: the unit allow-list does not apply.
	if len(units) == 0 && !q.Firewall && !q.All {
		return nil, fmt.Errorf("%w: no allow-listed unit requested", errForbidden)
	}
	if q.MaxPriority < 0 || q.MaxPriority > 7 {
		return nil, errors.New("prio must be 0-7")
	}
	modes := 0
	for _, c := range []string{q.After, q.Before, q.From} {
		if c == "" {
			continue
		}
		modes++
		if len(c) > 512 || !cursorRe.MatchString(c) {
			return nil, errors.New("malformed cursor")
		}
	}
	if q.Follow && (q.Before != "" || q.From != "" || q.Reverse) {
		return nil, errors.New("follow can only be combined with after")
	}
	if modes > 1 || (q.Reverse && (q.After != "" || q.From != "")) {
		return nil, errors.New("use one of after, before, from and reverse")
	}
	if q.Tail < 0 || q.Tail > logMaxTail {
		return nil, fmt.Errorf("tail must be 0-%d", logMaxTail)
	}
	switch {
	case q.Limit <= 0:
		req.Limit = logDefaultLimit
	case q.Limit > logMaxLimit:
		req.Limit = logMaxLimit
	}
	switch {
	case q.ScanLimit <= 0:
		req.ScanLimit = logDefaultScan
	case q.ScanLimit > logMaxScan:
		req.ScanLimit = logMaxScan
	}
	switch {
	case q.TimeLimit <= 0:
		req.TimeLimit = logDefaultTime
	case q.TimeLimit > logMaxTime:
		req.TimeLimit = logMaxTime
	}
	if len(q.Match) > logMaxPatterns {
		return nil, fmt.Errorf("at most %d patterns", logMaxPatterns)
	}
	for _, m := range q.Match {
		if len(m) > logMaxPattern {
			return nil, errors.New("pattern too long")
		}
		re, err := regexp.Compile(m)
		if err != nil {
			return nil, fmt.Errorf("bad pattern: %w", err)
		}
		req.patterns = append(req.patterns, re)
	}
	return req, nil
}

// journalArgs builds the journalctl command line. Matches select
// (_SYSTEMD_UNIT=a OR …) OR (_PID=1 AND UNIT=a OR …) OR (COREDUMP_UNIT=a
// OR …: systemd-coredump's record of a crash, with its backtrace) OR
// _TRANSPORT=kernel;
// The priority is filtered after parsing, not with -p: Kamailio and pyHSS
// log to stdout, which journald records as info whatever the line's level.
func (q *logRequest) journalArgs() []string {
	args := []string{"-o", "json", "--no-pager", "-q",
		"--output-fields=MESSAGE,PRIORITY,SYSLOG_FACILITY,SYSLOG_IDENTIFIER,_COMM,_PID,_SYSTEMD_UNIT,UNIT,COREDUMP_UNIT,_TRANSPORT"}
	ts := func(t time.Time) string {
		us := t.UnixMicro()
		return fmt.Sprintf("@%d.%06d", us/1_000_000, us%1_000_000)
	}
	if !q.Since.IsZero() {
		args = append(args, "--since="+ts(q.Since))
	}
	if !q.Until.IsZero() {
		args = append(args, "--until="+ts(q.Until))
	}
	switch {
	case q.Follow:
		args = append(args, "-f")
		if q.After != "" {
			args = append(args, "--after-cursor="+q.After)
		} else {
			args = append(args, "-n", strconv.Itoa(q.Tail))
		}
	case q.Before != "":
		args = append(args, "-r", "--after-cursor="+q.Before)
	case q.After != "":
		args = append(args, "--after-cursor="+q.After)
	case q.From != "":
		args = append(args, "--cursor="+q.From)
	case q.Reverse:
		args = append(args, "-r")
	}
	if q.All {
		// No match groups: journalctl returns every entry, kernel included.
		return args
	}
	var groups [][]string
	if len(q.Units) > 0 {
		var g1, g2, g3 []string
		for _, u := range q.Units {
			g1 = append(g1, "_SYSTEMD_UNIT="+u)
			g2 = append(g2, "UNIT="+u)
			g3 = append(g3, "COREDUMP_UNIT="+u)
		}
		groups = append(groups, g1, append([]string{"_PID=1"}, g2...), g3)
	}
	if q.Firewall {
		groups = append(groups, []string{"_TRANSPORT=kernel"})
	}
	for i, g := range groups {
		if i > 0 {
			args = append(args, "+")
		}
		args = append(args, g...)
	}
	return args
}

// toEntry converts a journal record; ok is false when the record must not
// be returned (a kernel message that isn't EasyIMS's).
var (
	ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	// Kamailio: "5(4556) ERROR: module ..."; pyHSS: "[12/10/2026 22:11:13] [ERROR] ...".
	kamLevelRe = regexp.MustCompile(`^\s*\d+\(\d+\) (DEBUG|INFO|NOTICE|WARNING|ERROR|CRITICAL|ALERT|BUG):`)
	pyLevelRe  = regexp.MustCompile(`^\[[^\]]{8,32}\] \[(DEBUG|INFO|WARNING|ERROR|CRITICAL)\]`)
	levelPrio  = map[string]int{"DEBUG": 7, "INFO": 6, "NOTICE": 5, "WARNING": 4, "ERROR": 3, "CRITICAL": 2, "ALERT": 1, "BUG": 2}
)

// levelFromText reads the syslog priority from a Kamailio or pyHSS level marker.
func levelFromText(msg string) (int, bool) {
	for _, re := range []*regexp.Regexp{kamLevelRe, pyLevelRe} {
		if m := re.FindStringSubmatch(msg); m != nil {
			return levelPrio[m[1]], true
		}
	}
	return 0, false
}

func toEntry(j *logJSON, all bool) (agentapi.LogEntry, bool) {
	msg := decodeMessage(j.Message)
	e := agentapi.LogEntry{Cursor: j.Cursor, PID: j.PID, Ident: j.Ident, Facility: -1}
	if j.Transport == "kernel" {
		fw := strings.HasPrefix(msg, agentapi.FirewallLogPrefix)
		if !fw && !all {
			return e, false
		}
		// With all set, any other kernel message is an ordinary entry
		// (not Kernel, so it is redacted and belongs to no function).
		e.Kernel = fw
		if e.Ident == "" {
			e.Ident = "kernel"
		}
	} else {
		e.Unit = j.Unit
		if j.UnitField != "" && (e.Unit == "" || e.Unit == "init.scope") {
			e.Unit = j.UnitField
		}
		// A crash record is logged by systemd-coredump@…: it belongs to
		// the unit that crashed.
		if j.CoredumpUnit != "" {
			e.Unit = j.CoredumpUnit
		}
	}
	if e.Ident == "" {
		e.Ident = j.Comm
	}
	us, _ := strconv.ParseInt(j.Realtime, 10, 64)
	e.TS = time.UnixMicro(us).UTC()
	e.Priority = 6
	if p, err := strconv.Atoi(j.Priority); err == nil && p >= 0 && p <= 7 {
		e.Priority = p
	}
	// Kamailio colours its stdout; the viewer colours by priority instead.
	msg = ansiRe.ReplaceAllString(msg, "")
	// Services logging to stdout (Kamailio, pyHSS) all arrive at the
	// journal as info; their own level marker says what the line really is.
	if j.Transport == "stdout" || j.Transport == "stderr" {
		if p, ok := levelFromText(msg); ok {
			e.Priority = p
		}
	}
	if f, err := strconv.Atoi(j.Facility); err == nil && f >= 0 && f <= 23 {
		e.Facility = f
	} else if j.Transport == "kernel" {
		e.Facility = 0
	}
	if e.Kernel {
		// Netfilter log lines of EasyIMS's own rules hold packet header
		// fields only (no payload); redacting would mangle fields such as
		// the TCP "RES=0x00" bits.
		e.Message = msg
	} else {
		e.Message = RedactLogLine(msg)
	}
	return e, true
}

// readLine reads one line; longer lines are cut at max and the rest is skipped.
func readLine(br *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(buf)+len(chunk) <= max {
			buf = append(buf, chunk...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buf, err
	}
}

// handleLogs streams journal entries of allow-listed units (and EasyIMS
// firewall kernel messages) as NDJSON: {"e":{…}} per entry and, for
// non-follow reads, a final {"end":{…}}. Messages are redacted and the
// text patterns are applied to the redacted message, so a search can't be
// used to probe for secret values.
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	q, err := parseLogRequest(r)
	if err != nil {
		code, name := statusFor(err)
		if code == http.StatusInternalServerError {
			code, name = http.StatusBadRequest, "invalid"
		}
		writeErr(w, code, name, err)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, "journalctl", q.journalArgs()...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	var stderr strings.Builder
	cmd.Stderr = &limitedWriter{w: &stderr, n: 4096}
	if err := cmd.Start(); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	defer func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	if len(q.skipped) > 0 {
		s.log.Warn("logs: units not on the allow-list skipped", "units", q.skipped)
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	flusher, _ := w.(http.Flusher)
	bw := bufio.NewWriterSize(w, 64*1024)
	enc := json.NewEncoder(bw)
	flush := func() bool {
		if bw.Flush() != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	end := agentapi.LogEnd{SkippedUnits: q.skipped}
	deadline := time.Now().Add(q.TimeLimit)
	br := bufio.NewReaderSize(out, 256*1024)
	for {
		line, rerr := readLine(br, logMaxLine)
		if len(line) > 0 {
			var j logJSON
			if json.Unmarshal(line, &j) == nil && j.Cursor != "" {
				end.Scanned++
				end.Cursor = j.Cursor
				if e, ok := toEntry(&j, q.All); ok && e.Priority <= q.MaxPriority && matchAll(q.patterns, e.Message) {
					end.Matched++
					if !q.CountOnly {
						if enc.Encode(agentapi.LogStreamItem{E: &e}) != nil {
							return
						}
						// Follow streams are flushed per entry (when
						// journalctl has nothing more buffered).
						if q.Follow && br.Buffered() == 0 && !flush() {
							return
						}
					}
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) && !q.Follow {
				end.Done = true
				if werr := cmd.Wait(); werr != nil {
					end.Done = false
					end.Error = strings.TrimSpace("journalctl: " + werr.Error() + ": " + stderr.String())
				}
			}
			break
		}
		if q.Follow {
			continue
		}
		if end.Matched >= q.Limit {
			break
		}
		if end.Scanned >= q.ScanLimit || (end.Scanned%512 == 0 && time.Now().After(deadline)) {
			end.Truncated = true
			break
		}
	}
	if q.Follow {
		flush()
		return
	}
	if r.Context().Err() != nil {
		return
	}
	_ = enc.Encode(agentapi.LogStreamItem{End: &end})
	flush()
}

func matchAll(res []*regexp.Regexp, s string) bool {
	for _, re := range res {
		if !re.MatchString(s) {
			return false
		}
	}
	return true
}

// limitedWriter keeps the first n bytes written to it.
type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		_, _ = l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}
