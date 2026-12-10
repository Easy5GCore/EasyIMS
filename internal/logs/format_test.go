package logs

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func testLine(i int, msg string) Line {
	return Line{
		LogEntry: agentapi.LogEntry{
			TS:     time.Date(2026, 12, 10, 22, 48, 50, 123456000, time.UTC).Add(time.Duration(i) * time.Second),
			Cursor: "s=aa;i=" + string(rune('a'+i)), Unit: "kamailio-pcscf.service", Priority: 4, Facility: 3,
			Ident: "kamailio", PID: "1234", Message: msg,
		},
		Function: "pcscf",
	}
}

func TestSyslogLine(t *testing.T) {
	got := SyslogLine("ims 01", testLine(0, "first\nsecond"))
	want := "<28>1 2026-12-10T22:48:50.123456Z ims_01 kamailio 1234 pcscf - first\\nsecond\n"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	k := Line{LogEntry: agentapi.LogEntry{TS: time.Unix(0, 0), Kernel: true, Priority: 6, Facility: 0, Message: "easyims-drop: IN=eth0"}, Function: "firewall"}
	if got := SyslogLine("h", k); !strings.HasPrefix(got, "<6>1 1970-01-01T00:00:00.000000Z h - - firewall - easyims-drop") {
		t.Errorf("kernel line %q", got)
	}
	none := Line{LogEntry: agentapi.LogEntry{TS: time.Unix(0, 0), Priority: 3, Facility: -1, Message: "x"}}
	if got := SyslogLine("h", none); !strings.HasPrefix(got, "<27>1 ") {
		t.Errorf("no facility: %q", got)
	}
}

func TestEncodeBatch(t *testing.T) {
	lines := []Line{testLine(0, `quote " and «redacted»`), testLine(1, "second")}
	data, err := EncodeBatch(lines, FormatJSONL, "ims01", true)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := io.ReadAll(zr)
	rows := strings.Split(strings.TrimSpace(string(plain)), "\n")
	if len(rows) != 2 {
		t.Fatalf("%d rows: %s", len(rows), plain)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(rows[0]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["host"] != "ims01" || rec["function"] != "pcscf" || rec["severity"] != "warning" || rec["message"] != `quote " and «redacted»` ||
		rec["ts"] != "2026-12-10T22:48:50.123456Z" || rec["cursor"] != "s=aa;i=a" || rec["unit"] != "kamailio-pcscf.service" {
		t.Errorf("record %v", rec)
	}
	text, _ := EncodeBatch(lines, FormatSyslog, "ims01", false)
	if strings.Count(string(text), "\n") != 2 || !strings.HasPrefix(string(text), "<28>1 ") {
		t.Errorf("syslog batch %q", text)
	}
	if _, err := EncodeBatch(lines, "xml", "h", false); err == nil {
		t.Error("unknown format accepted")
	}
}

func TestBatchFileName(t *testing.T) {
	a := BatchFileName("ims 01/x", testLine(0, "m"), FormatJSONL, true)
	if !strings.HasPrefix(a, "ims_01_x_20261210T224850.123456Z_") || !strings.HasSuffix(a, ".jsonl.gz") {
		t.Errorf("name %q", a)
	}
	// Same first entry, same name, whatever follows it.
	if b := BatchFileName("ims 01/x", testLine(0, "other"), FormatJSONL, true); b != a {
		t.Errorf("not deterministic: %q %q", a, b)
	}
	if c := BatchFileName("ims 01/x", testLine(1, "m"), FormatJSONL, true); c == a {
		t.Error("different entries, same name")
	}
	if n := BatchFileName("h", testLine(0, "m"), FormatSyslog, false); !strings.HasSuffix(n, ".log") {
		t.Errorf("syslog name %q", n)
	}
}
