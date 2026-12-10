package wire

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"net/netip"
	"testing"
	"time"
)

// Kamailio's siptrace sent HEPv1 copies (its default hep_version) to the
// capture node while the fixtures were taken: each must decode to the
// exact SIP message that went on the wire next to it.
func TestParseHEPv1FromCapture(t *testing.T) {
	frames := readFixture(t, "icscf_register_cx.pcap")
	var sipPayloads [][]byte
	var heps []*HEP
	for i := range frames {
		p, err := Decode(&frames[i])
		if err != nil || p.Proto != ProtoUDP {
			continue
		}
		pl := frames[i].Data[p.Payload : p.Payload+p.PayLen]
		switch p.DstPort {
		case 9061, 9062:
			h, err := ParseHEP(pl)
			if err != nil {
				t.Fatalf("frame %d: %v", i, err)
			}
			heps = append(heps, h)
		default:
			sipPayloads = append(sipPayloads, pl)
		}
	}
	if len(heps) < 8 {
		t.Fatalf("only %d HEP packets", len(heps))
	}
	for _, h := range heps {
		if h.Version != 1 || h.Family != 2 || h.IPProto != ProtoUDP || !h.TS.IsZero() {
			t.Errorf("header %+v", h)
		}
		found := false
		for _, s := range sipPayloads {
			if bytes.Equal(s, h.Payload) {
				found = true
			}
		}
		if !found {
			t.Errorf("HEP payload from %s to %s matches no captured SIP message", h.Src, h.Dst)
		}
	}
	first := heps[0]
	if first.Src != netip.MustParseAddrPort("127.0.1.1:4060") || first.Dst.Addr() != netip.MustParseAddr("127.0.0.1") {
		t.Errorf("first HEP %s → %s", first.Src, first.Dst)
	}
}

// A HEPv3 packet laid out by hand from the HEP3 specification, so the
// parser is checked against the format and not just against EncodeHEP3.
func TestParseHEPv3Spec(t *testing.T) {
	payload := []byte("OPTIONS sip:pcscf.ims.example.org SIP/2.0\r\nCall-ID: abc\r\nContent-Length: 0\r\n\r\n")
	var b bytes.Buffer
	b.WriteString("HEP3")
	b.Write([]byte{0, 0}) // total length, set below
	chunk := func(vendor, typ uint16, v []byte) {
		var h [6]byte
		binary.BigEndian.PutUint16(h[0:2], vendor)
		binary.BigEndian.PutUint16(h[2:4], typ)
		binary.BigEndian.PutUint16(h[4:6], uint16(6+len(v)))
		b.Write(h[:])
		b.Write(v)
	}
	chunk(0, 0x0001, []byte{2})               // IPv4
	chunk(0, 0x0002, []byte{6})               // TCP
	chunk(0, 0x0003, []byte{10, 45, 0, 7})    // src
	chunk(0, 0x0004, []byte{203, 0, 113, 20}) // dst
	chunk(0, 0x0007, []byte{0x13, 0xc4})      // 5060
	chunk(0, 0x0008, []byte{0x17, 0x70})      // 6000
	chunk(0, 0x0009, []byte{0x65, 0x53, 0xf1, 0x00})
	chunk(0, 0x000a, []byte{0, 0x07, 0xa1, 0x20}) // 500000 µs
	chunk(0, 0x000b, []byte{1})                   // SIP
	chunk(0, 0x000c, []byte{0, 0, 0, 101})        // capture id
	chunk(0x1234, 0x0099, []byte("vendor chunk, ignored"))
	chunk(0, 0x000f, payload)
	raw := b.Bytes()
	binary.BigEndian.PutUint16(raw[4:6], uint16(len(raw)))

	h, err := ParseHEP(raw)
	if err != nil {
		t.Fatal(err)
	}
	if h.Version != 3 || h.IPProto != 6 || h.CaptureID != 101 || h.ProtoType != HEPProtoSIP {
		t.Errorf("header %+v", h)
	}
	if h.Src != netip.MustParseAddrPort("10.45.0.7:5060") || h.Dst != netip.MustParseAddrPort("203.0.113.20:6000") {
		t.Errorf("addresses %s → %s", h.Src, h.Dst)
	}
	if want := time.Unix(0x6553f100, 500000*1000).UTC(); !h.TS.Equal(want) {
		t.Errorf("time %s, want %s", h.TS, want)
	}
	if !bytes.Equal(h.Payload, payload) {
		t.Errorf("payload %q", h.Payload)
	}

	// Round trip through the encoder, IPv6 and a compressed payload.
	h2 := &HEP{IPProto: 17, Src: netip.MustParseAddrPort("[2001:db8::1]:5060"), Dst: netip.MustParseAddrPort("[2001:db8::2]:5062"),
		TS: time.Unix(1700000000, 123456000).UTC(), ProtoType: 1, CaptureID: 103, Payload: payload}
	got, err := ParseHEP(EncodeHEP3(h2))
	if err != nil {
		t.Fatal(err)
	}
	if got.Src != h2.Src || got.Dst != h2.Dst || !got.TS.Equal(h2.TS) || got.CaptureID != 103 || !bytes.Equal(got.Payload, payload) {
		t.Errorf("round trip %+v", got)
	}
	var z bytes.Buffer
	zw := gzip.NewWriter(&z)
	_, _ = zw.Write(payload)
	_ = zw.Close()
	comp := EncodeHEP3(&HEP{IPProto: 17, Src: h.Src, Dst: h.Dst, TS: h.TS, ProtoType: 1, Payload: []byte{}})
	comp = comp[:len(comp)-6] // drop the empty payload chunk
	var ch [6]byte
	binary.BigEndian.PutUint16(ch[2:4], 0x0010)
	binary.BigEndian.PutUint16(ch[4:6], uint16(6+z.Len()))
	comp = append(append(comp, ch[:]...), z.Bytes()...)
	binary.BigEndian.PutUint16(comp[4:6], uint16(len(comp)))
	if got, err := ParseHEP(comp); err != nil || !bytes.Equal(got.Payload, payload) {
		t.Errorf("compressed payload: %v %q", err, got.Payload)
	}
}

func TestParseHEPErrors(t *testing.T) {
	good := EncodeHEP3(&HEP{IPProto: 17, Src: netip.MustParseAddrPort("127.0.0.1:1"), Dst: netip.MustParseAddrPort("127.0.0.1:2"), ProtoType: 1, Payload: []byte("x")})
	for name, b := range map[string][]byte{
		"empty":       {},
		"not hep":     []byte("SIP/2.0 200 OK\r\n"),
		"truncated":   append([]byte(nil), good[:len(good)-3]...),
		"bad chunk":   append(append([]byte{}, good[:6]...), 0, 0, 0, 1, 0, 2),
		"no payload":  append([]byte(nil), good[:len(good)-7]...),
		"short hepv1": {1, 16, 2, 17, 0},
	} {
		if name == "no payload" {
			binary.BigEndian.PutUint16(b[4:6], uint16(len(b)))
		}
		if name == "bad chunk" {
			binary.BigEndian.PutUint16(b[4:6], uint16(len(b)))
		}
		if _, err := ParseHEP(b); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
