package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func TestJournalArgs(t *testing.T) {
	q := &logRequest{LogQuery: agentapi.LogQuery{
		Units: []string{"kamailio-pcscf.service", "pyhss-hss.service"}, Firewall: true,
		MaxPriority: 4, Before: "s=1;i=2", Since: time.Unix(100, 5000),
	}}
	got := strings.Join(q.journalArgs(), " ")
	if strings.Contains(got, " -p ") {
		t.Errorf("args %q filter priority in journalctl; stdout services would lose their errors", got)
	}
	for _, want := range []string{
		"--since=@100.000005", "-r --after-cursor=s=1;i=2",
		"_SYSTEMD_UNIT=kamailio-pcscf.service _SYSTEMD_UNIT=pyhss-hss.service + _PID=1 UNIT=kamailio-pcscf.service UNIT=pyhss-hss.service + COREDUMP_UNIT=kamailio-pcscf.service COREDUMP_UNIT=pyhss-hss.service + _TRANSPORT=kernel",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("args %q lack %q", got, want)
		}
	}
	q = &logRequest{LogQuery: agentapi.LogQuery{Units: []string{"named.service"}, MaxPriority: 7, Follow: true, Tail: 50}}
	got = strings.Join(q.journalArgs(), " ")
	if strings.Contains(got, " -p ") || !strings.Contains(got, "-f -n 50") || strings.Contains(got, "kernel") || strings.Contains(got, " + _TRANSPORT") {
		t.Errorf("follow args %q", got)
	}
	q = &logRequest{LogQuery: agentapi.LogQuery{Firewall: true, MaxPriority: 7, From: "s=9"}}
	got = strings.Join(q.journalArgs(), " ")
	if !strings.HasSuffix(got, "--cursor=s=9 _TRANSPORT=kernel") {
		t.Errorf("firewall-only args %q", got)
	}
}

func TestParseLogRequest(t *testing.T) {
	parse := func(q agentapi.LogQuery) (*logRequest, error) {
		r := httptest.NewRequest(http.MethodGet, "/v1/logs?"+q.Values().Encode(), nil)
		return parseLogRequest(r)
	}
	req, err := parse(agentapi.LogQuery{Units: []string{"kamailio-scscf.service", "sshd.service"}, MaxPriority: 7})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(req.Units, []string{"kamailio-scscf.service"}) || !slices.Equal(req.skipped, []string{"sshd.service"}) {
		t.Errorf("units %v skipped %v", req.Units, req.skipped)
	}
	if req.Limit != logDefaultLimit || req.ScanLimit != logDefaultScan || req.TimeLimit != logDefaultTime {
		t.Errorf("defaults not applied: %+v", req.LogQuery)
	}
	if _, err := parse(agentapi.LogQuery{Units: []string{"sshd.service"}, MaxPriority: 7}); !errors.Is(err, errForbidden) {
		t.Errorf("no allowed unit: %v", err)
	}
	bad := []agentapi.LogQuery{
		{Firewall: true, MaxPriority: 9},
		{Firewall: true, MaxPriority: 7, After: "s=1; rm -rf /"},
		{Firewall: true, MaxPriority: 7, After: "s=1", Before: "s=2"},
		{Firewall: true, MaxPriority: 7, Follow: true, Before: "s=2"},
		{Firewall: true, MaxPriority: 7, Match: []string{"(unclosed"}},
		{Firewall: true, MaxPriority: 7, Follow: true, Tail: logMaxTail + 1},
	}
	for _, q := range bad {
		if _, err := parse(q); err == nil {
			t.Errorf("accepted %+v", q)
		}
	}
}

// fakeJournalctl puts a journalctl on PATH that prints the given JSON
// records (like `journalctl -o json`) and records its arguments.
func fakeJournalctl(t *testing.T, records []map[string]any) string {
	t.Helper()
	dir := t.TempDir()
	var sb strings.Builder
	for _, r := range records {
		b, _ := json.Marshal(r)
		sb.Write(b)
		sb.WriteByte('\n')
	}
	data := filepath.Join(dir, "records.json")
	if err := os.WriteFile(data, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	argsFile := filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\ncat " + data + "\n"
	if err := os.WriteFile(filepath.Join(dir, "journalctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argsFile
}

func rec(i int, unit, transport, msg string) map[string]any {
	r := map[string]any{
		"__CURSOR":             "s=ab;i=" + string(rune('a'+i)),
		"__REALTIME_TIMESTAMP": "1796942936917893",
		"PRIORITY":             "6",
		"MESSAGE":              msg,
		"_TRANSPORT":           transport,
		"SYSLOG_IDENTIFIER":    "kamailio",
	}
	if unit != "" {
		r["_SYSTEMD_UNIT"] = unit
	}
	return r
}

func TestHandleLogsStream(t *testing.T) {
	fakeJournalctl(t, []map[string]any{
		rec(0, "kamailio-pcscf.service", "stdout", "REGISTER from 10.45.0.2"),
		rec(1, "", "kernel", "audit: something unrelated"),
		rec(2, "", "kernel", "easyims-drop: IN=eth0 SRC=192.0.2.1 RES=0x00 SYN"),
		rec(3, "pyhss-hss.service", "stdout", "Input K:  465B5CE8B199B49FAA5F0A2EE238A6BC"),
		{"__CURSOR": "s=ab;i=x", "__REALTIME_TIMESTAMP": "1796942936917893", "PRIORITY": "6", "_PID": "1",
			"_SYSTEMD_UNIT": "init.scope", "UNIT": "kamailio-pcscf.service", "MESSAGE": "Started kamailio-pcscf.service."},
	})
	s := New(slog.New(slog.DiscardHandler), nil)
	run := func(q agentapi.LogQuery) ([]agentapi.LogEntry, *agentapi.LogEnd) {
		t.Helper()
		rr := httptest.NewRecorder()
		s.handleLogs(rr, httptest.NewRequest(http.MethodGet, "/v1/logs?"+q.Values().Encode(), nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
		}
		var out []agentapi.LogEntry
		end, err := agentapi.ReadLogStream(context.Background(), rr.Body, func(e agentapi.LogEntry) error {
			out = append(out, e)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out, end
	}

	all := agentapi.LogQuery{Units: []string{"kamailio-pcscf.service", "pyhss-hss.service"}, Firewall: true, MaxPriority: 7}
	got, end := run(all)
	if len(got) != 4 || end.Scanned != 5 || end.Matched != 4 || !end.Done || end.Cursor != "s=ab;i=x" {
		t.Fatalf("got %d entries, end %+v", len(got), end)
	}
	if !got[1].Kernel || got[1].Unit != "" || got[1].Facility != 0 || got[1].Message != "easyims-drop: IN=eth0 SRC=192.0.2.1 RES=0x00 SYN" {
		t.Errorf("kernel entry %+v", got[1])
	}
	if strings.Contains(got[2].Message, "465B5CE8") {
		t.Errorf("secret not redacted: %q", got[2].Message)
	}
	if got[3].Unit != "kamailio-pcscf.service" {
		t.Errorf("PID 1 message attributed to %q", got[3].Unit)
	}

	// Limit stops early; the trailer cursor continues from the last entry examined.
	lim := all
	lim.Limit = 2
	got, end = run(lim)
	if len(got) != 2 || end.Done || end.Cursor != "s=ab;i=c" {
		t.Errorf("limit: %d entries, end %+v", len(got), end)
	}

	// Patterns see the redacted message only: a search for the key finds nothing.
	probe := all
	probe.Match = []string{"465B5CE8"}
	if got, _ = run(probe); len(got) != 0 {
		t.Errorf("search matched a redacted secret: %+v", got)
	}
	probe.Match = []string{"(?i)input k", "redacted"}
	if got, _ = run(probe); len(got) != 1 {
		t.Errorf("search on redacted text: %+v", got)
	}

	// Count only.
	cnt := all
	cnt.CountOnly = true
	got, end = run(cnt)
	if len(got) != 0 || end.Matched != 4 {
		t.Errorf("count: %d entries, end %+v", len(got), end)
	}
}
