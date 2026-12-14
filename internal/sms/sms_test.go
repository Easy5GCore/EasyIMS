package sms

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func field(d *SMSDecoded, key string) string {
	for _, f := range d.Fields {
		if f.Key == key {
			return f.Value
		}
	}
	return ""
}

// An MO RP-DATA with an SMS-SUBMIT "Hello" to +15551234567, status report
// requested, SC address +15550000000.
const moSubmit = "00 05 00 07 91 51 55 00 00 00 f0 12 21 0a 0b 91 51 55 21 43 65 f7 00 00 05 c8 32 9b fd 06"

func TestDecodeMOSubmit(t *testing.T) {
	d := Decode(unhex(t, moSubmit), true)
	if d.Error != "" {
		t.Fatal(d.Error)
	}
	if d.RP != "RP-DATA" || d.Direction != "ms-to-network" || d.TP != "SMS-SUBMIT" {
		t.Fatalf("types: %s %s %s", d.RP, d.Direction, d.TP)
	}
	if d.Text != "Hello" {
		t.Fatalf("text %q", d.Text)
	}
	for k, want := range map[string]string{
		"RP-MR": "5", "RP-OA": "absent", "RP-DA": "+15550000000 (international, E.164)",
		"TP-MR": "10", "TP-DA": "+15551234567 (international, E.164)", "TP-UDL": "5 septets",
	} {
		if got := field(d, k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if !strings.Contains(field(d, "TP-FO"), "TP-SRR") {
		t.Errorf("TP-FO %q lacks TP-SRR", field(d, "TP-FO"))
	}
	if !strings.HasPrefix(field(d, "TP-DCS"), "0x00: GSM 7-bit") {
		t.Errorf("TP-DCS %q", field(d, "TP-DCS"))
	}
}

func TestDecodeHidesText(t *testing.T) {
	d := Decode(unhex(t, moSubmit), false)
	if d.Text != "" || !d.TextHidden {
		t.Fatalf("text not hidden: %q", d.Text)
	}
	if !strings.HasSuffix(d.Hex, "05 ·· ·· ·· ·· ··") {
		t.Fatalf("user data not masked: %s", d.Hex)
	}
	if strings.Contains(d.Hex, "c8 32") {
		t.Fatal("hex shows the text")
	}
	// Everything before the user data stays.
	if !strings.HasPrefix(d.Hex, "00 05 00 07 91") {
		t.Fatalf("hex %s", d.Hex)
	}
}

func TestDecodeErrorAndAck(t *testing.T) {
	d := Decode(unhex(t, "05 07 01 16"), true)
	if d.RP != "RP-ERROR" || d.Direction != "network-to-ms" || field(d, "RP-Cause") != "22: Memory capacity exceeded" {
		t.Fatalf("%+v", d)
	}
	d = Decode(unhex(t, "04 07 01 2a 41 03 00 d3 00"), true)
	if field(d, "RP-Cause") != "42: Congestion" || d.TP != "SMS-DELIVER-REPORT" || !strings.Contains(field(d, "TP-FCS"), "memory capacity exceeded") {
		t.Fatalf("%+v", d)
	}
	d = Decode(unhex(t, "02 07 41 02 00 00"), true)
	if d.RP != "RP-ACK" || d.TP != "SMS-DELIVER-REPORT" || field(d, "TP-PI") != "none present" {
		t.Fatalf("%+v", d)
	}
	d = Decode(unhex(t, "03 07"), true)
	if d.RP != "RP-ACK" || d.Direction != "network-to-ms" || d.TP != "" || d.Error != "" {
		t.Fatalf("%+v", d)
	}
	d = Decode(unhex(t, "06 09"), true)
	if d.RP != "RP-SMMA" {
		t.Fatalf("%+v", d)
	}
	if d := Decode([]byte{0x07, 1}, true); d.Error == "" {
		t.Fatal("MTI 7 accepted")
	}
	if d := Decode([]byte{0x00}, true); d.Error == "" {
		t.Fatal("short body accepted")
	}
	// Truncated RP-DATA: what was read stays, with the error.
	d = Decode(unhex(t, "00 05 00 07 91 51"), true)
	if d.Error == "" || field(d, "RP-MR") != "5" {
		t.Fatalf("%+v", d)
	}
}

func TestDecodeDeliverAndStatusReport(t *testing.T) {
	// MT RP-DATA: SMS-DELIVER from +15551234567, UCS-2 "Hi €".
	tp := "04 0b 91 51 55 21 43 65 f7 00 08 62 21 21 01 43 65 00 08 00 48 00 69 00 20 20 ac"
	body := "01 21 07 91 51 55 00 00 00 f0 00 1b " + tp
	d := Decode(unhex(t, body), true)
	if d.Error != "" || d.TP != "SMS-DELIVER" || d.Text != "Hi €" {
		t.Fatalf("%+v", d)
	}
	if got := field(d, "TP-SCTS"); got != "2026-12-12 10:34:56 UTC+00:00" {
		t.Errorf("SCTS %q", got)
	}
	if !strings.Contains(field(d, "TP-FO"), "TP-MMS") {
		t.Errorf("FO %q", field(d, "TP-FO"))
	}
	// SMS-STATUS-REPORT: TP-ST 0.
	sr := "06 0a 0b 91 51 55 21 43 65 f7 62 21 21 01 43 65 00 62 21 21 01 43 75 00 00"
	d = Decode(unhex(t, "01 22 07 91 51 55 00 00 00 f0 00 19 "+sr), true)
	if d.TP != "SMS-STATUS-REPORT" || field(d, "TP-ST") != "0x00: received by the recipient" || field(d, "TP-MR") == "" {
		t.Fatalf("%+v", d)
	}
}

func TestDecodeConcatGSM7(t *testing.T) {
	// SMS-SUBMIT with a concatenation header (part 2 of 3, reference 42)
	// and "Hi" packed after 1 fill bit.
	sept := []byte{0x48, 0x69}
	ud := append([]byte{0x05, 0x00, 0x03, 0x2a, 0x03, 0x02}, packGSM7(sept, 1)...)
	tp := append([]byte{0x41, 0x01, 0x03, 0x91, 0x21, 0xf3, 0x00, 0x00, byte(7 + len(sept))}, ud...)
	body := append([]byte{0x00, 0x01, 0x00, 0x00, byte(len(tp))}, tp...)
	d := Decode(body, true)
	if d.Error != "" || d.Text != "Hi" || field(d, "UDH-CONCAT") != "reference 42, part 2 of 3" {
		t.Fatalf("%+v", d)
	}
	h := Decode(body, false)
	if !strings.Contains(h.Hex, "05 00 03 2a 03 02 ··") {
		t.Fatalf("the header should stay visible, the text not: %s", h.Hex)
	}
}

// packGSM7 packs septets after fill bits (the test's own packer).
func packGSM7(sept []byte, fill int) []byte {
	total := fill + 7*len(sept)
	out := make([]byte, (total+7)/8)
	for i, s := range sept {
		bit := fill + 7*i
		out[bit/8] |= s << (bit % 8)
		if bit%8 > 1 {
			out[bit/8+1] |= s >> (8 - bit%8)
		}
	}
	return out
}

// The message-waiting indication voicemail sends (ADR-0033), as a phone
// receives it: SMS-DELIVER, TP-DCS 0xC8, UDH element 0x01.
func TestDecodeMWI(t *testing.T) {
	tp := []byte{0x44, 0x04, 0x81, 0x21, 0x43, 0x00, 0xc8, 0x62, 0x21, 0x41, 0x02, 0x65, 0x85, 0x00, 0x06, 0x04, 0x01, 0x02, 0x00, 0x01}
	body := append([]byte{0x01, 0x04, 0x00, 0x00, byte(len(tp))}, tp...)
	d := Decode(body, false)
	if d.Error != "" || field(d, "UDH-MWI") != "voicemail, 1 waiting; discard the message" ||
		field(d, "TP-DCS") != "0xc8: GSM 7-bit, message waiting: voicemail on; discard the message" {
		t.Fatalf("%+v", d)
	}
	for dcs, want := range map[byte]string{0xC0: "voicemail off; discard", 0xD9: "fax on; store", 0xE2: "UCS-2, message waiting: e-mail off; store"} {
		if got := dcsName(dcs); !strings.Contains(got, want) {
			t.Errorf("%#x: %q", dcs, got)
		}
	}
	if got := mwiIndication(0x84, 3); got != "video, 3 waiting; store the message" {
		t.Errorf("video: %q", got)
	}
}

func TestGSM7(t *testing.T) {
	// The classic vector: "hellohello" packs to e8329bfd4697d9ec37.
	if got := DecodeGSM7Septets(UnpackGSM7(unhex(t, "e8329bfd4697d9ec37"), 10, 0)); got != "hellohello" {
		t.Fatalf("%q", got)
	}
	s, ok := GSM7Septets("a@b€[x]_$")
	if !ok || DecodeGSM7Septets(s) != "a@b€[x]_$" {
		t.Fatalf("%x %v", s, ok)
	}
	if !bytes.Equal(s[:3], []byte{0x61, 0x00, 0x62}) {
		t.Fatalf("@ is 0x00 in GSM 7-bit: %x", s)
	}
	if _, ok := GSM7Septets("emoji 😀"); ok {
		t.Fatal("emoji encoded as GSM 7-bit")
	}
	if DecodeUCS2(UCS2("😀 ok")) != "😀 ok" {
		t.Fatal("UCS-2 round trip")
	}
}

func TestEncode(t *testing.T) {
	dc, parts, udhi := Encode("Hello", 1)
	if dc != 0 || udhi || len(parts) != 1 || string(parts[0]) != "Hello" {
		t.Fatalf("%d %v %q", dc, udhi, parts)
	}
	dc, parts, udhi = Encode("Hi 😀", 1)
	if dc != 8 || udhi || len(parts) != 1 || DecodeUCS2(parts[0]) != "Hi 😀" {
		t.Fatalf("%d %v %x", dc, udhi, parts)
	}
	long := strings.Repeat("ü😀", 50) // 150 UTF-16 units
	dc, parts, udhi = Encode(long, 9)
	if dc != 8 || !udhi || len(parts) != 3 {
		t.Fatalf("%d %v %d parts", dc, udhi, len(parts))
	}
	var back strings.Builder
	for i, p := range parts {
		if !bytes.Equal(p[:6], []byte{5, 0, 3, 9, 3, byte(i + 1)}) {
			t.Fatalf("part %d header %x", i, p[:6])
		}
		back.WriteString(DecodeUCS2(p[6:]))
	}
	if back.String() != long {
		t.Fatal("parts don't reassemble (a surrogate pair was split?)")
	}
}

// fakeSMSC is an SMPP server that checks the bind and records submit_sm.
type fakeSMSC struct {
	ln      net.Listener
	submits [][]byte
	status  uint32
}

func newFakeSMSC(t *testing.T) *fakeSMSC {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMSC{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for n := 0; ; n++ {
			hdr := make([]byte, 16)
			if _, err := io.ReadFull(conn, hdr); err != nil {
				return
			}
			body := make([]byte, binary.BigEndian.Uint32(hdr)-16)
			io.ReadFull(conn, body)
			cmd, seq := binary.BigEndian.Uint32(hdr[4:]), binary.BigEndian.Uint32(hdr[12:])
			resp := func(c, st uint32, b []byte) {
				h := make([]byte, 16)
				binary.BigEndian.PutUint32(h, uint32(16+len(b)))
				binary.BigEndian.PutUint32(h[4:], c)
				binary.BigEndian.PutUint32(h[8:], st)
				binary.BigEndian.PutUint32(h[12:], seq)
				conn.Write(append(h, b...))
			}
			switch cmd {
			case cmdBindTransmitter:
				parts := bytes.Split(body, []byte{0})
				st := f.status
				if string(parts[0]) != "easyims" || string(parts[1]) != "pw" {
					st = 0x0E
				}
				// An enquire_link before the answer must be handled.
				h := make([]byte, 16)
				binary.BigEndian.PutUint32(h, 16)
				binary.BigEndian.PutUint32(h[4:], cmdEnquireLink)
				binary.BigEndian.PutUint32(h[12:], 999)
				conn.Write(h)
				resp(cmdBindTransmitterR, st, []byte("smsc\x00"))
			case cmdEnquireLinkResp:
			case cmdSubmitSM:
				f.submits = append(f.submits, body)
				resp(cmdSubmitSMResp, 0, []byte("id"+string(rune('0'+len(f.submits)))+"\x00"))
			case cmdUnbind:
				resp(cmdUnbindResp, 0, nil)
				return
			}
		}
	}()
	return f
}

func TestSendSMPP(t *testing.T) {
	f := newFakeSMSC(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	parts, err := SendSMPP(ctx, f.ln.Addr().String(), "easyims", "pw", Submission{From: "+15550000000", To: "5551234567", Text: "Hello"})
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 1 || parts[0].MessageID != "id1" {
		t.Fatalf("%+v", parts)
	}
	b := f.submits[0]
	// service_type "", TON 1 NPI 1 "15550000000", TON 0 NPI 1 "5551234567".
	want := append([]byte{0, 1, 1}, append([]byte("15550000000\x00"), append([]byte{0, 1}, []byte("5551234567\x00")...)...)...)
	if !bytes.HasPrefix(b, want) {
		t.Fatalf("submit_sm addresses %q", b)
	}
	if !bytes.HasSuffix(b, []byte{0, 0, 5, 'H', 'e', 'l', 'l', 'o'}) {
		t.Fatalf("submit_sm tail %x", b[len(b)-10:])
	}
}

func TestSendSMPPBadPassword(t *testing.T) {
	f := newFakeSMSC(t)
	_, err := SendSMPP(context.Background(), f.ln.Addr().String(), "easyims", "wrong", Submission{From: "1555", To: "+1555", Text: "x"})
	var se *SMPPError
	if err == nil || !strings.Contains(err.Error(), "invalid password") {
		t.Fatalf("%v", err)
	}
	_ = se
	if _, err := SendSMPP(context.Background(), f.ln.Addr().String(), "e", "p", Submission{From: "abc", To: "1", Text: "x"}); err == nil {
		t.Fatal("letters accepted as a number")
	}
}

// A failed SIP delivery shows what the network answered, not "no route".
func TestReasonText(t *testing.T) {
	for in, want := range map[string]string{
		"route_lookup":                     "no route: the recipient has no SMS over IMS registration (not registered, or not a subscriber)",
		"sip_response:408 Request Timeout": "delivery failed: the network answered SIP 408 Request Timeout",
		"sip_timeout":                      "delivery failed: no final SIP response to the MESSAGE (the transaction timed out, as SIP 408)",
		"sip_error: send SIP MESSAGE: x":   "delivery failed: the MESSAGE could not be sent (send SIP MESSAGE: x)",
		"something new":                    "something new",
	} {
		if got := reasonText(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestClient(t *testing.T) {
	var gotPut, gotRetry bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/status":
			io.WriteString(w, `{"version":"55bb8b139ed8-easyims","uptime_sec":12,"message_counts":{"delivered":3,"failed":1,"expired":0}}`)
		case "GET /api/v1/messages/queue":
			io.WriteString(w, `[{"id":"q1","status":"WAIT_TIMER","src_msisdn":"1555","dst_msisdn":"1666","payload":"aGk=","encoding":0,"retry_count":2,"next_retry_at":"2026-12-12T10:00:00Z","submitted_at":"2026-12-12T09:00:00Z","deferred_reason":"sgd_lookup"}]`)
		case "GET /api/v1/registrations":
			io.WriteString(w, `[{"msisdn":"1666","sip_aor":"sip:1666@ims","s_cscf":"127.0.1.2:6060","registered":true,"expiry":"2099-01-01T00:00:00Z"},
				{"msisdn":"1777","registered":true,"expiry":"2001-01-01T00:00:00Z"}]`)
		case "GET /api/v1/messages/m1":
			io.WriteString(w, `{"id":"m1","status":"DELIVERED","payload":"8J+YgCBvaw==","encoding":1,"udh":"BQADKgMC","submitted_at":"2026-12-12T09:00:00Z","delivered_at":"2026-12-12T09:00:01Z","next_retry_at":"2026-12-12T09:00:30Z","origin_iface":"sip3gpp","origin_peer":"127.0.1.2:6060","retry_count":1,"deferred_reason":"sgd_lookup"}`)
		case "GET /api/v1/messages/wap":
			io.WriteString(w, `{"id":"wap","status":"DELIVERED","payload":"AQYEA7CvhIA=","encoding":3,"udh":"CwUEC4Qj8AADqgIB","submitted_at":"2026-12-12T09:00:00Z"}`)
		case "GET /api/v1/messages/gone":
			w.WriteHeader(404)
		case "POST /api/v1/messages/queue/q1/retry":
			gotRetry = true
			w.WriteHeader(204)
		case "DELETE /api/v1/messages/queue/q2":
			w.WriteHeader(409)
		case "GET /api/v1/smpp/server/accounts":
			io.WriteString(w, `[{"id":"a1","system_id":"easyims"}]`)
		case "PUT /api/v1/smpp/server/accounts/a1":
			b, _ := io.ReadAll(r.Body)
			gotPut = strings.Contains(string(b), `"password":"pw"`) && strings.Contains(string(b), `"allowed_ip":"127.0.0.1"`)
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	ctx := context.Background()
	st, err := c.Status(ctx)
	if err != nil || st.Delivered != 3 || st.Waiting != 1 || st.Registered != 1 {
		t.Fatalf("%+v %v", st, err)
	}
	q, _ := c.Queue(ctx, 10)
	if len(q) != 1 || q[0].Text != "" || q[0].NextRetryAt == nil || !strings.HasPrefix(q[0].Reason, "no route") || q[0].Encoding != "gsm7" {
		t.Fatalf("%+v", q)
	}
	m, err := c.Message(ctx, "m1", true)
	if err != nil || m.Text != "😀 ok" || m.Length != 4 || m.Segment != "2 of 3" || m.NextRetryAt != nil || m.Reason != "" || m.Origin != "sip3gpp (127.0.1.2:6060)" {
		t.Fatalf("%+v %v", m, err)
	}
	if w, err := c.Message(ctx, "wap", false); err != nil || w.Port != 2948 || w.Label != "MMS notification" || w.Segment != "1 of 2" || w.Encoding != "binary" {
		t.Fatalf("WAP Push: %+v %v", w, err)
	}
	if m, _ := c.Message(ctx, "m1", false); m.Text != "" {
		t.Fatal("text without a reveal")
	}
	if _, err := c.Message(ctx, "gone", false); err != ErrNotFound {
		t.Fatalf("%v", err)
	}
	if err := c.Retry(ctx, "q1"); err != nil || !gotRetry {
		t.Fatal(err)
	}
	if err := c.Cancel(ctx, "q2"); err != ErrConflict {
		t.Fatalf("%v", err)
	}
	if err := c.EnsureAccount(ctx, "easyims", "pw"); err != nil || !gotPut {
		t.Fatalf("%v %v", err, gotPut)
	}
}
