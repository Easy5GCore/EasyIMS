package agent

import "testing"

func TestLevelFromText(t *testing.T) {
	for msg, want := range map[string]int{
		" 5(4556) DEBUG: ims_auth [authorize.c:337]: reg_await_timer()":           7,
		"97(4800) ERROR: {1 1 OPTIONS 123 <null>} cdp [receiver.c:1056]: x":       3,
		"[12/10/2026 22:16:28] [ERROR] Deleted 127.0.0.1-36384 from hss":          3,
		"[12/10/2026 22:11:13] [INFO] Product Name: pyHSS":                        6,
		"0(4500) WARNING: <core> [core/socket_info.c:1234]: fix_hostname(): oops": 4,
	} {
		if got, ok := levelFromText(msg); !ok || got != want {
			t.Errorf("%q: got %d %v, want %d", msg, got, ok, want)
		}
	}
	if _, ok := levelFromText("plain line ERROR: not at start"); ok {
		t.Error("matched a level marker mid-line")
	}
	j := &logJSON{Message: []byte(`[27,91,48,59,51,57,59,52,57,109,32,53,40,52,41,32,69,82,82,79,82,58,32,120]`), Transport: "stdout", Priority: "6", Unit: "kamailio-scscf.service"}
	e, ok := toEntry(j)
	if !ok || e.Message != " 5(4) ERROR: x" || e.Priority != 3 {
		t.Errorf("toEntry: %+v", e)
	}
}
