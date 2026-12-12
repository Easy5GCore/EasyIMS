package wire

import (
	"strings"
	"testing"
)

// n5Req and n5Ans are records as kamailio_pcscf.cfg's N5_TRACE_REQ and
// N5_TRACE_RSP write them.
const n5Req = "POST http://scp.5gc.mnc001.mcc001.3gppnetwork.org:7777/npcf-policyauthorization/v1/app-sessions HTTP/2\r\n" +
	"Content-Type: application/json\r\n3gpp-sbi-discovery-target-nf-type: PCF\r\naccept: application/json\r\n" +
	"3gpp-sbi-sender-timestamp: Sat, 12 Dec 2026 10:00:00.123 GMT\r\nx-easyims-n5: registration\r\n\r\n" +
	`{"ascReqData": {"afAppId": "IMS Services", "ueIpv4": "10.45.0.2"}}`

const n5Ans = "HTTP/2 201\r\nx-easyims-n5: registration\r\n" +
	"x-easyims-request: POST http://scp.5gc.mnc001.mcc001.3gppnetwork.org:7777/npcf-policyauthorization/v1/app-sessions\r\n" +
	"location: http://pcf:7777/npcf-policyauthorization/v1/app-sessions/3\r\n\r\n" +
	`{"ascReqData": {"ueIpv4": "10.45.0.2"}}`

func TestParseN5(t *testing.T) {
	m, err := ParseN5([]byte(n5Req))
	if err != nil {
		t.Fatal(err)
	}
	if !m.Request || m.Method != "POST" || m.Path != "/npcf-policyauthorization/v1/app-sessions" ||
		m.Host != "scp.5gc.mnc001.mcc001.3gppnetwork.org:7777" || m.Use != "registration" {
		t.Errorf("request %+v", m)
	}
	if m.Header("content-type") != "application/json" || !strings.HasPrefix(string(m.Body), `{"ascReqData"`) {
		t.Errorf("headers or body: %q %q", m.Header("content-type"), m.Body)
	}

	a, err := ParseN5([]byte(n5Ans))
	if err != nil {
		t.Fatal(err)
	}
	if a.Request || a.Status != 201 || a.Method != "POST" || a.Path != "/npcf-policyauthorization/v1/app-sessions" ||
		a.Header("Location") != "http://pcf:7777/npcf-policyauthorization/v1/app-sessions/3" {
		t.Errorf("answer %+v", a)
	}

	// A curl failure: no HTTP answer, no body.
	f, err := ParseN5([]byte("HTTP/2 7\r\nx-easyims-n5: call\r\nx-easyims-request: POST http://192.0.2.9:7777/npcf-policyauthorization/v1/app-sessions/4/delete\r\n\r\n"))
	if err != nil || f.Status != 7 || f.Host != "192.0.2.9:7777" || len(f.Body) != 0 {
		t.Errorf("curl failure %+v %v", f, err)
	}

	for _, bad := range []string{
		"[cfg:12] a log line from the script",
		"HTTP/2 201\r\n\r\n{}",                          // no x-easyims-n5
		"POST http://x/ HTTP/1.1\r\nx-easyims-n5: call", // not ours
		"HTTP/2 abc\r\nx-easyims-n5: call\r\n\r\n",
		"post http://x/ HTTP/2\r\nx-easyims-n5: call\r\n\r\n",
	} {
		if _, err := ParseN5([]byte(bad)); err == nil {
			t.Errorf("parsed %q", bad)
		}
	}
}

func TestN5Operation(t *testing.T) {
	for _, c := range []struct{ method, path, want string }{
		{"POST", "/npcf-policyauthorization/v1/app-sessions", "Create"},
		{"PATCH", "/npcf-policyauthorization/v1/app-sessions/3", "Update"},
		{"POST", "/npcf-policyauthorization/v1/app-sessions/3/delete", "Delete"},
		{"PUT", "/npcf-policyauthorization/v1/app-sessions/3/events-subscription", "Subscribe"},
		{"GET", "/npcf-policyauthorization/v1/app-sessions/3", "Get"},
		{"POST", "/nnrf-nfm/v1/nf-instances", "POST"},
	} {
		if got := N5Operation(c.method, c.path); got != c.want {
			t.Errorf("%s %s = %s, want %s", c.method, c.path, got, c.want)
		}
	}
	if N5ShortPath("/npcf-policyauthorization/v1/app-sessions/3/delete") != "app-sessions/3/delete" {
		t.Error("short path")
	}
	if N5StatusText(403) != "Forbidden" || !strings.Contains(N5StatusText(7), "cannot connect") || N5StatusText(99) != "no answer" {
		t.Error("status text")
	}
}

func TestMaskN5(t *testing.T) {
	rec := strings.Replace(n5Req, "accept: application/json\r\n", "Authorization: Bearer eyJsecret\r\n", 1)
	out := string(MaskN5([]byte(rec)))
	if strings.Contains(out, "eyJsecret") || !strings.Contains(out, "Authorization: ****") {
		t.Errorf("not masked: %q", out)
	}
	if string(MaskN5([]byte(n5Req))) != n5Req {
		t.Error("a record without credentials changed")
	}
}

func TestParseN5Notification(t *testing.T) {
	m, err := ParseN5([]byte("POST http://203.0.113.20:7777/terminate HTTP/2\r\ncontent-type: application/json\r\n" +
		"x-easyims-n5: call\r\nx-easyims-from: 192.0.2.41\r\n\r\n{}"))
	if err != nil {
		t.Fatal(err)
	}
	if !m.Request || m.From != "192.0.2.41" || m.Path != "/terminate" || N5Operation(m.Method, m.Path) != "Terminate" {
		t.Errorf("notification %+v", m)
	}
	if N5Operation("POST", "/notify") != "Notify" || N5ShortPath("/terminate") != "terminate" ||
		N5ShortPath("/n5/reg/31302e36322e302e323434/terminate") != "terminate" ||
		N5Operation("POST", "/n5/mo/6162/notify") != "Notify" {
		t.Error("notify operation or path")
	}
	own, _ := ParseN5([]byte(n5Req))
	if own.From != "" {
		t.Error("the P-CSCF's own request has a From")
	}
}
