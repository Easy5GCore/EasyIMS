package jobs

import (
	"strings"
	"testing"
)

func TestWriteEventText(t *testing.T) {
	code := 255
	var b strings.Builder
	writeEventText(&b, "2026-12-11T10:00:00.000Z", Event{Kind: KindCommand, Level: LevelError, Message: "Validation failed: kamailio",
		Command: "kamailio -c -f /etc/kamailio_pcscf/kamailio_pcscf.cfg", ExitCode: &code, DurationMS: 120,
		Output: "line one\nline two\n", Fields: map[string]string{"issues": "pcscf.cfg:12 error: bad\npcscf.cfg:13 error: worse", "b": "x"},
		SHABefore: "aaa", SHAAfter: "bbb"})
	got := b.String()
	for _, want := range []string{
		"[2026-12-11T10:00:00.000Z] ERROR COMMAND  Validation failed: kamailio\n",
		"    $ kamailio -c -f /etc/kamailio_pcscf/kamailio_pcscf.cfg\n",
		"    (exit 255, 120 ms)\n",
		"    sha256 aaa -> bbb\n",
		"    b: x\n",
		"    issues:\n      pcscf.cfg:12 error: bad\n      pcscf.cfg:13 error: worse\n",
		"    | line one\n    | line two\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Index(got, "    b: x") > strings.Index(got, "    issues:") {
		t.Error("fields are not sorted")
	}
}
