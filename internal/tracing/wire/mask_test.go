package wire

import (
	"bytes"
	"encoding/binary"
	"regexp"
	"strings"
	"testing"
	"time"
)

func the401(t *testing.T) []byte {
	t.Helper()
	_, sip := realMessages(t)
	for _, s := range sip {
		if bytes.HasPrefix(s, []byte("SIP/2.0 401")) {
			return s
		}
	}
	t.Fatal("no 401 in fixture")
	return nil
}

func theMAA(t *testing.T) []byte {
	t.Helper()
	diam, _ := realMessages(t)
	return diam[5]
}

var hex32 = regexp.MustCompile(`(ck|ik)="([^"]*)"`)

func TestMaskSIPKeys(t *testing.T) {
	msg := the401(t)
	orig := hex32.FindAllSubmatch(msg, -1)
	if len(orig) != 2 {
		t.Fatalf("fixture 401 has %d ck/ik params", len(orig))
	}
	masked := MaskSIP(msg)
	if len(masked) != len(msg) {
		t.Fatalf("masking changed the length")
	}
	for _, m := range orig {
		if bytes.Contains(masked, m[2]) {
			t.Errorf("%s value still present", m[1])
		}
	}
	for _, m := range hex32.FindAllSubmatch(masked, -1) {
		if string(m[2]) != strings.Repeat("*", 32) {
			t.Errorf("%s=%q, want 32 stars", m[1], m[2])
		}
	}
	if !bytes.Contains(masked, []byte(`nonce="`)) || !bytes.Contains(masked, []byte("Call-ID: ")) {
		t.Error("masking removed more than the keys")
	}
	// Unquoted and digest parameters, in any case.
	in := "REGISTER sip:ims.example.org SIP/2.0\r\nAuthorization: Digest username=\"u@ims\", Response=abc123,auts=\"AUTS==\" ,nc=00000001\r\nX-Note: quick=1\r\n\r\nck=body-is-not-searched"
	out := string(MaskSIP([]byte(in)))
	if strings.Contains(out, "abc123") || strings.Contains(out, "AUTS==") || !strings.Contains(out, "nc=00000001") || !strings.Contains(out, "quick=1") || !strings.Contains(out, "ck=body-is-not-searched") {
		t.Errorf("masked: %q", out)
	}
}

// TestMaskSIPSMSText checks that the text of an SMS over IMS body is
// masked and its RP and TP headers are kept.
func TestMaskSIPSMSText(t *testing.T) {
	// RP-DATA (MO) with an SMS-SUBMIT "Hello" to +15551234567.
	body := []byte{0x00, 0x05, 0x00, 0x07, 0x91, 0x51, 0x55, 0x00, 0x00, 0x00, 0xf0, 0x12, 0x21, 0x0a, 0x0b, 0x91,
		0x51, 0x55, 0x21, 0x43, 0x65, 0xf7, 0x00, 0x00, 0x05, 0xc8, 0x32, 0x9b, 0xfd, 0x06}
	for _, ct := range []string{"Content-Type: application/vnd.3gpp.sms", "c: application/vnd.3gpp.sms"} {
		hdr := "MESSAGE sip:smsc@ims.example.org SIP/2.0\r\n" + ct + "\r\nContent-Length: 30\r\n\r\n"
		msg := append([]byte(hdr), body...)
		out := MaskSIP(msg)
		if len(out) != len(msg) {
			t.Fatal("masking changed the length")
		}
		got := out[len(hdr):]
		if !bytes.Equal(got[:25], body[:25]) {
			t.Errorf("%s: RP/TP headers changed: % x", ct, got[:25])
		}
		if !bytes.Equal(got[25:], []byte("*****")) {
			t.Errorf("%s: user data not masked: % x", ct, got[25:])
		}
	}
	// Other bodies are not searched.
	other := "MESSAGE sip:a@b SIP/2.0\r\nContent-Type: text/plain\r\n\r\nHello"
	if string(MaskSIP([]byte(other))) != other {
		t.Error("a text/plain body was masked")
	}
}

func TestMaskDiameterVectors(t *testing.T) {
	maa := theMAA(t)
	rs := DiameterMaskRanges(maa)
	var lens []int
	for _, r := range rs {
		lens = append(lens, r.Len)
	}
	if len(rs) != 4 || lens[0] != 32 || lens[1] != 8 || lens[2] != 16 || lens[3] != 16 {
		t.Fatalf("ranges %v", lens)
	}
	masked := MaskDiameter(maa)
	for _, r := range rs {
		if !bytes.Equal(masked[r.Off:r.Off+r.Len], make([]byte, r.Len)) {
			t.Errorf("range %+v not zeroed", r)
		}
		if bytes.Contains(masked, maa[r.Off:r.Off+r.Len]) {
			t.Errorf("secret value of %d bytes still present", r.Len)
		}
	}
	// Everything else is untouched and still decodes.
	diff := 0
	for i := range maa {
		if maa[i] != masked[i] {
			diff++
		}
	}
	if diff > 72 {
		t.Errorf("%d bytes changed, more than the 72 bytes of secrets", diff)
	}
	m, err := ParseDiameter(masked)
	if err != nil || m.Short != "MAA" || len(m.PublicIdentities) != 1 {
		t.Fatalf("masked MAA: %v %+v", err, m)
	}
	// A message that can't be walked is hidden entirely after its header.
	broken := append([]byte{}, maa...)
	binary.BigEndian.PutUint32(broken[20+4:], 0x40fffff0) // first AVP: absurd length
	rs = DiameterMaskRanges(broken)
	if len(rs) != 1 || rs[0].Off != 20 || rs[0].Len != len(maa)-20 {
		t.Errorf("broken message ranges %+v", rs)
	}
}

func checksumOK(t *testing.T, f *Frame) bool {
	t.Helper()
	p, err := Decode(f)
	if err != nil {
		return false
	}
	l4 := f.Data[p.L4 : p.Payload+p.PayLen]
	return fold(checksum(pseudoHeader(p, len(l4)), l4)) == 0
}

func runMasker(t *testing.T, frames []*Frame) []*Frame {
	t.Helper()
	var out []*Frame
	m := NewMasker(testClassifier, func(f *Frame) error { out = append(out, f); return nil })
	for _, f := range frames {
		if err := m.Add(f); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if m.Held() != 0 {
		t.Errorf("%d frames still held", m.Held())
	}
	return out
}

// The whole capture through the masker: no key or vector survives in any
// frame, including siptrace's HEP copies, and the frame order is kept.
func TestMaskerOnCapture(t *testing.T) {
	maa := theMAA(t)
	var secrets [][]byte
	for _, r := range DiameterMaskRanges(maa) {
		secrets = append(secrets, append([]byte(nil), maa[r.Off:r.Off+r.Len]...))
	}
	for _, m := range hex32.FindAllSubmatch(the401(t), -1) {
		secrets = append(secrets, append([]byte(nil), m[2]...))
	}
	frames := readFixture(t, "icscf_register_cx.pcap")
	in := make([]*Frame, len(frames))
	present := 0
	for i := range frames {
		in[i] = &frames[i]
		for _, s := range secrets {
			if bytes.Contains(frames[i].Data, s) {
				present++
			}
		}
	}
	if present < 6 {
		t.Fatalf("fixture should carry the secrets in several frames, found %d", present)
	}
	ts := make([]time.Time, len(in))
	for i, f := range in {
		ts[i] = f.TS
	}
	out := runMasker(t, in)
	if len(out) != len(in) {
		t.Fatalf("%d frames out, %d in", len(out), len(in))
	}
	masked := 0
	for i, f := range out {
		if !f.TS.Equal(ts[i]) {
			t.Fatalf("frame %d out of order", i)
		}
		for _, s := range secrets {
			if bytes.Contains(f.Data, s) {
				t.Errorf("frame %d still carries a secret", i)
			}
		}
		if f.Masked {
			masked++
			if !checksumOK(t, f) {
				t.Errorf("frame %d: bad checksum after masking", i)
			}
		}
	}
	if masked < 6 {
		t.Errorf("only %d frames masked", masked)
	}
}

// A key split across two TCP segments is hidden in both.
func TestMaskerAcrossSegments(t *testing.T) {
	maa := theMAA(t)
	rs := DiameterMaskRanges(maa)
	ck := rs[2] // Confidentiality-Key
	cut := ck.Off + ck.Len/2
	f1 := tcpFrame("127.0.1.3:3868", "127.0.0.1:36386", 100, TCPAck|TCPPsh, maa[:cut], 0)
	f2 := tcpFrame("127.0.1.3:3868", "127.0.0.1:36386", 100+uint32(cut), TCPAck|TCPPsh, maa[cut:], time.Millisecond)
	out := runMasker(t, []*Frame{f1, f2})
	if len(out) != 2 || !out[0].Masked || !out[1].Masked {
		t.Fatalf("both segments should be masked")
	}
	joined := append(append([]byte{}, out[0].Data[40:]...), out[1].Data[40:]...)
	if !bytes.Equal(joined[ck.Off:ck.Off+ck.Len], make([]byte, ck.Len)) {
		t.Error("the key is not zeroed across the boundary")
	}
	if bytes.Contains(joined, maa[ck.Off:ck.Off+ck.Len/2]) || bytes.Contains(joined, maa[cut:ck.Off+ck.Len]) {
		t.Error("half of the key survived")
	}
	for i, f := range out {
		if !checksumOK(t, f) {
			t.Errorf("segment %d: bad checksum", i)
		}
	}
	// A retransmission of already-forwarded bytes is hidden too.
	f3 := tcpFrame("127.0.1.3:3868", "127.0.0.1:36386", 100+uint32(cut), TCPAck|TCPPsh, maa[cut:], 300*time.Millisecond)
	out = runMasker(t, []*Frame{f1, f2, f3})
	if bytes.Contains(out[2].Data, maa[cut:ck.Off+ck.Len]) {
		t.Error("retransmitted segment carries the key")
	}
}
