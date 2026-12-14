package sms

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestSendMWI(t *testing.T) {
	for _, tc := range []struct {
		count int
		dcs   byte
		udh   []byte
	}{
		{3, 0xC8, []byte{4, 1, 2, 0, 3}},
		{0, 0xC0, []byte{4, 1, 2, 0, 0}},
		{400, 0xC8, []byte{4, 1, 2, 0, 255}},
	} {
		f := newFakeSMSC(t)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		p, err := SendMWI(ctx, f.ln.Addr().String(), "easyims", "pw", MWI{From: "1234", To: "15125550100", Count: tc.count})
		cancel()
		if err != nil || p.MessageID != "id1" {
			t.Fatalf("%d: %v %+v", tc.count, err, p)
		}
		b := f.submits[0]
		want := append([]byte{0, 0, 1}, append([]byte("1234\x00"), append([]byte{0, 1}, []byte("15125550100\x00")...)...)...)
		if !bytes.HasPrefix(b, want) {
			t.Fatalf("addresses %q", b)
		}
		rest := b[len(want):]
		// esm_class, protocol_id, priority, two empty times, registered
		// delivery, replace flag, data_coding, default msg id, length, UDH.
		tail := append([]byte{0x40, 0, 0, 0, 0, 0, 1, tc.dcs, 0, byte(len(tc.udh))}, tc.udh...)
		if !bytes.Equal(rest, tail) {
			t.Fatalf("%d: tail %x, want %x", tc.count, rest, tail)
		}
	}
}

func TestSendMWIBadNumbers(t *testing.T) {
	if _, err := SendMWI(context.Background(), "127.0.0.1:1", "e", "p", MWI{From: "abc", To: "1"}); err == nil {
		t.Fatal("bad sender accepted")
	}
}
