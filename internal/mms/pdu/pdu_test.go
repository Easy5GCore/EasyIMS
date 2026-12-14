package pdu

import (
	"bytes"
	"testing"
	"time"
)

func TestSendReqRoundTrip(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 1, 2, 3}
	b := EncodeSendReq(SendReq{TransactionID: "T1", To: []string{"+15551230002", "+15551230003"}, Cc: []string{"5551230004"},
		Subject: "Grüße", DeliveryReport: true, Parts: []Part{
			{ContentType: "text/plain; charset=utf-8", Location: "text.txt", ContentID: "<t>", Data: []byte("hello ✓")},
			{ContentType: "image/png", Location: "dot.png", Data: png},
		}})
	p, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if p.Type != TypeSendReq || p.TransactionID != "T1" || p.Version != "1.2" || !p.FromInsert || p.From != "" {
		t.Fatalf("headers: %+v", p)
	}
	if got := p.Recipients(); len(got) != 3 || got[0] != "+15551230002/TYPE=PLMN" || got[2] != "5551230004/TYPE=PLMN" {
		t.Fatalf("recipients %q", got)
	}
	if p.Subject != "Grüße" || !p.DeliveryReport {
		t.Fatalf("subject %q dr %v", p.Subject, p.DeliveryReport)
	}
	if p.ContentType != "application/vnd.wap.multipart.mixed" || len(p.Parts) != 2 {
		t.Fatalf("body %q %d", p.ContentType, len(p.Parts))
	}
	if p.Parts[0].ContentType != "text/plain; charset=utf-8; name=text.txt" || string(p.Parts[0].Data) != "hello ✓" ||
		p.Parts[0].Location != "text.txt" || p.Parts[0].ContentID != "<t>" {
		t.Fatalf("part 0 %+v", p.Parts[0])
	}
	if p.Parts[1].ContentType != "image/png; name=dot.png" || !bytes.Equal(p.Parts[1].Data, png) {
		t.Fatalf("part 1 %+v", p.Parts[1])
	}
	// PNG is the well-known token 0x20 (0xA0), never wbxml (0xA9).
	if !bytes.Contains(b, []byte{0xA0, 0x85}) {
		t.Fatal("PNG is not encoded as token 0xA0")
	}
}

func TestSendReqWithSender(t *testing.T) {
	p, err := Decode(EncodeSendReq(SendReq{TransactionID: "x", From: "+15551230001", To: []string{"+15551230002"}, Related: true,
		Parts: []Part{{ContentType: "application/smil", ContentID: "<smil>", Data: []byte("<smil/>")}}}))
	if err != nil {
		t.Fatal(err)
	}
	if p.From != "+15551230001/TYPE=PLMN" || p.FromInsert || Number(p.From) != "+15551230001" {
		t.Fatalf("from %q insert %v", p.From, p.FromInsert)
	}
	if p.ContentType != "application/vnd.wap.multipart.related; type=application/smil; start=<smil>" {
		t.Fatalf("content type %q", p.ContentType)
	}
}

func TestSendConf(t *testing.T) {
	p, err := Decode(EncodeSendConf("T9", StatusPermanentAddressUnresolved, "unknown sender"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Type != TypeSendConf || p.TransactionID != "T9" || p.ResponseStatus != 0xE3 || p.ResponseText != "unknown sender" {
		t.Fatalf("%+v", p)
	}
	if StatusName(p.ResponseStatus) != "Error-permanent-sending-address-unresolved" || TypeName(p.Type) != "m-send-conf" {
		t.Fatal(StatusName(p.ResponseStatus))
	}
}

// A WAP Push carrying an m-notification-ind, as an MMSC sends it (WSP
// push, application/vnd.wap.mms-message, X-Wap-Application-Id 4).
func TestWAPPushNotification(t *testing.T) {
	var n writer
	n.header(fMessageType, TypeNotificationInd)
	n.headerText(fTransactionID, "abc")
	n.header(fMMSVersion, version12)
	n.b.WriteByte(0x80 | fFrom)
	from := encodedString(Address("+15551230001"))
	n.valueLength(len(from) + 1)
	n.b.WriteByte(0x80)
	n.b.Write(from)
	n.header(fMessageClass, 0x80)
	n.b.Write([]byte{0x80 | fMessageSize, 0x02, 0x10, 0x00})
	n.b.Write([]byte{0x80 | fExpiry, 0x04, 0x81, 0x02, 0x02, 0x58})
	n.headerText(fContentLocation, "http://10.0.0.1:8002/mms/retrieve?id=u-1")
	push := append([]byte{0x01, 0x06, 0x03, 0xBE, 0xAF, 0x84}, n.b.Bytes()...)
	w, err := DecodeWAPPush(push)
	if err != nil {
		t.Fatal(err)
	}
	if w.ContentType != "application/vnd.wap.mms-message" || w.AppID != 4 {
		t.Fatalf("%+v", w)
	}
	p, err := Decode(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	if p.Type != TypeNotificationInd || p.From != "+15551230001/TYPE=PLMN" || p.MessageSize != 4096 ||
		p.Expiry != 600*time.Second || p.ContentLocation != "http://10.0.0.1:8002/mms/retrieve?id=u-1" || p.MessageClass != "Personal" {
		t.Fatalf("%+v", p)
	}
}

func TestDecodeSkipsUnknownAndApplicationHeaders(t *testing.T) {
	b := []byte{0x8C, 0x80, 0x98, 'a', 0, 0x8D, 0x92}
	b = append(b, []byte("X-Extra\x00value\x00")...)
	b = append(b, 0xA5, 0x02, 0x01, 0x02) // an unknown header with a value-length
	b = append(b, 0x97, '1', '2', 0)
	p, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.To) != 1 || p.To[0] != "12" {
		t.Fatalf("%+v", p)
	}
}

func TestDecodeTruncated(t *testing.T) {
	b := EncodeSendReq(SendReq{TransactionID: "T1", To: []string{"+1555"}, Parts: []Part{{ContentType: "text/plain", Data: []byte("x")}}})
	for i := 1; i < len(b); i++ {
		_, _ = Decode(b[:i]) // must not panic
		_, _ = DecodeWAPPush(b[:i])
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(EncodeSendReq(SendReq{TransactionID: "T1", To: []string{"+1555"}, Parts: []Part{{ContentType: "text/plain", Data: []byte("x")}}}))
	f.Add(EncodeSendConf("T", 0x80, "ok"))
	f.Fuzz(func(_ *testing.T, b []byte) {
		_, _ = Decode(b)
		_, _ = DecodeWAPPush(b)
	})
}
