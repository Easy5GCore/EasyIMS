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
	e, ok := toEntry(j, false)
	if !ok || e.Message != " 5(4) ERROR: x" || e.Priority != 3 {
		t.Errorf("toEntry: %+v", e)
	}
	// systemd-coredump's crash record belongs to the unit that crashed.
	j = &logJSON{Message: []byte(`"Process 4242 (kamailio) of user 104 dumped core."`), Transport: "journal", Priority: "2",
		Unit: "systemd-coredump@0-2519-651960_649211-0.service", CoredumpUnit: "kamailio-icscf.service"}
	if e, ok := toEntry(j, false); !ok || e.Unit != "kamailio-icscf.service" {
		t.Errorf("crash record: %+v", e)
	}
}

func TestRedactKeepsPrefixCallID(t *testing.T) {
	in := `1(25113) ERROR: {1 1 REGISTER 9b13ed2d712342858b2dc27e91b4249b@easyims-test REGISTER} ims_qos: x`
	if got := RedactLogLine(in); got != in {
		t.Errorf("Call-ID in the log prefix was masked: %q", got)
	}
	key := `K is 465b5ce8b199b49faa5f0a2ee238a6bc here`
	if got := RedactLogLine(key); got == key {
		t.Error("a bare 32-hex key was not masked")
	}
}
