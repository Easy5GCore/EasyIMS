package agent

import "testing"

func TestParseCrashes(t *testing.T) {
	out := []byte(`{"__REALTIME_TIMESTAMP":"1797120000000000","COREDUMP_UNIT":"kamailio-scscf.service","COREDUMP_SIGNAL_NAME":"SIGSEGV","COREDUMP_EXE":"/usr/sbin/kamailio","COREDUMP_PID":"4242","COREDUMP_FILENAME":"/var/lib/systemd/coredump/core.kamailio.zst"}
{"__REALTIME_TIMESTAMP":"1797120001000000","COREDUMP_UNIT":"user@1000.service","COREDUMP_SIGNAL_NAME":"SIGSEGV"}
{"__REALTIME_TIMESTAMP":"1797120002000000","COREDUMP_UNIT":"pyhss-diameter.service","COREDUMP_SIGNAL_NAME":"SIGABRT","COREDUMP_PID":"77"}
not json
`)
	got, files := parseCrashes(out)
	if len(got) != 2 || len(files) != 2 || files[0] != "/var/lib/systemd/coredump/core.kamailio.zst" || files[1] != "" {
		t.Fatalf("crashes: %+v", got)
	}
	if c := got[0]; c.Unit != "kamailio-scscf.service" || c.Signal != "SIGSEGV" || c.PID != 4242 || !c.Stored || c.At.Unix() != 1797120000 {
		t.Fatalf("first: %+v", c)
	}
	if c := got[1]; c.Unit != "pyhss-diameter.service" || c.Stored {
		t.Fatalf("second: %+v", c)
	}
}
