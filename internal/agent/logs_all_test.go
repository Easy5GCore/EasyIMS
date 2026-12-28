package agent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func TestAllReadsTheWholeJournal(t *testing.T) {
	q := &logRequest{LogQuery: agentapi.LogQuery{All: true, Units: []string{"sshd.service"}, Firewall: true, MaxPriority: 7, After: "s=1"}}
	got := strings.Join(q.journalArgs(), " ")
	if strings.Contains(got, "_SYSTEMD_UNIT=") || strings.Contains(got, "_TRANSPORT=") || !strings.Contains(got, "--after-cursor=s=1") {
		t.Errorf("all args %q", got)
	}
	r := httptest.NewRequest(http.MethodGet, "/v1/logs?"+agentapi.LogQuery{All: true, MaxPriority: 7}.Values().Encode(), nil)
	if _, err := parseLogRequest(r); err != nil {
		t.Errorf("all with no units: %v", err)
	}
}

func TestToEntryKernelWithAll(t *testing.T) {
	secret := "465b5ce8b199b49faa5f0a2ee238a6bc"
	j := &logJSON{Message: []byte(`"usb 1-1: new device key ` + secret + `"`), Transport: "kernel", Priority: "6", Cursor: "s=1", Realtime: "1796942936917893"}
	if _, ok := toEntry(j, false); ok {
		t.Error("a non-firewall kernel line was kept without all")
	}
	e, ok := toEntry(j, true)
	if !ok || e.Kernel || e.Unit != "" || e.Ident != "kernel" || e.Facility != 0 || strings.Contains(e.Message, secret) {
		t.Errorf("kernel line with all: %+v %v", e, ok)
	}
	fw := &logJSON{Message: []byte(`"` + agentapi.FirewallLogPrefix + `drop: IN=eth0 RES=0x00"`), Transport: "kernel", Priority: "6", Cursor: "s=2"}
	for _, all := range []bool{false, true} {
		e, ok := toEntry(fw, all)
		if !ok || !e.Kernel || !strings.Contains(e.Message, "RES=0x00") {
			t.Errorf("firewall line (all=%v): %+v %v", all, e, ok)
		}
	}
}
