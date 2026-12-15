package agent

import "testing"

func TestParseSockLine(t *testing.T) {
	tcp := "   0: 0100007F:13C4 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 12345 1 0000000000000000 100 0 0 10 0"
	ino, si, ok := parseSockLine(tcp, "tcp")
	if !ok || ino != 12345 || si.addr != "127.0.0.1" || si.port != 5060 || si.proto != "tcp" {
		t.Fatalf("tcp: %v %+v %v", ino, si, ok)
	}
	est := "   1: 0100007F:13C4 0100007F:9999 01 00000000:00000000 00:00000000 00000000     0        0 777 1 0"
	if _, _, ok := parseSockLine(est, "tcp"); ok {
		t.Fatal("established socket listed")
	}
	udp6 := "   2: 00000000000000000000000001000000:13C4 00000000000000000000000000000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 4242 2 0"
	ino, si, ok = parseSockLine(udp6, "udp")
	if !ok || ino != 4242 || si.addr != "::1" || si.port != 5060 {
		t.Fatalf("udp6: %v %+v %v", ino, si, ok)
	}
}
