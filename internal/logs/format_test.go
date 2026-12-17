package logs

import (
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
