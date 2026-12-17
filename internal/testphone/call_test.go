package testphone

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"net"
	"strings"
	"testing"
	"time"
)

// --- AMR ---------------------------------------------------------------

func TestTonesEmbedded(t *testing.T) {
	for _, wb := range []bool{false, true} {
		for mode := 0; mode < amrModes(wb); mode++ {
			c, err := loadTone(wb, mode)
			if err != nil {
				t.Fatalf("wb=%v mode %d: %v", wb, mode, err)
			}
			if len(c.frames) != 50 {
				t.Fatalf("wb=%v mode %d: %d frames, want one second (50)", wb, mode, len(c.frames))
			}
			want := (amrFrameBits(wb, mode) + 7) / 8
			for i, f := range c.frames {
				if len(f) != want {
					t.Fatalf("wb=%v mode %d frame %d: %d bytes, want %d", wb, mode, i, len(f), want)
				}
			}
		}
	}
	if _, err := loadTone(true, 9); err == nil {
		t.Fatal("a tone for the SID frame type")
	}
	if _, _, _, err := parseAMRStorage([]byte("RIFF")); err == nil {
		t.Fatal("not an AMR file, accepted")
	}
	if _, _, _, err := parseAMRStorage([]byte("#!AMR\n\x3c\x00")); err == nil {
		t.Fatal("a cut frame, accepted")
	}
}

// readBits reads bits from a payload, most significant first.
func readBits(p []byte, from, n int) []byte {
	r := &bitReader{b: p, n: from}
	w := &bitWriter{}
	for i := 0; i < n; i++ {
		v, ok := r.get(1)
		if !ok {
			return nil
		}
		w.put(v, 1)
	}
	return w.b
}

func TestAMRPayload(t *testing.T) {
	// Known first octets (RFC 4867 4.3.1, 4.4.1): CMR 15, F 0, FT, Q 1.
	c, _ := loadTone(false, 7)
	be := amrPayload(false, false, 7, c.frames[0])
	if len(be) != (10+244+7)/8 || be[0] != 0xf3 || be[1]>>6 != 3 {
		t.Fatalf("bandwidth-efficient AMR 12.2: % x", be[:2])
	}
	oa := amrPayload(true, false, 7, c.frames[0])
	if len(oa) != 2+31 || oa[0] != 0xf0 || oa[1] != 0x3c || !bytes.Equal(oa[2:], c.frames[0]) {
		t.Fatalf("octet-aligned AMR 12.2: % x", oa[:2])
	}
	for _, wb := range []bool{false, true} {
		for mode := 0; mode < amrModes(wb); mode++ {
			c, _ := loadTone(wb, mode)
			bits := amrFrameBits(wb, mode)
			for _, octet := range []bool{false, true} {
				p := amrPayload(octet, wb, mode, c.frames[3])
				info, err := parseAMRPayload(p, octet, wb)
				if err != nil || info.CMR != 15 || len(info.FTs) != 1 || info.FTs[0] != mode || info.Errors {
					t.Fatalf("wb=%v mode %d octet=%v: %+v %v", wb, mode, octet, info, err)
				}
				if !octet {
					// The speech bits follow the 10-bit header unchanged.
					got := readBits(p, 10, bits)
					want := readBits(c.frames[3], 0, bits)
					if !bytes.Equal(got, want) || len(p) != (10+bits+7)/8 {
						t.Fatalf("wb=%v mode %d: speech bits moved", wb, mode)
					}
				}
			}
		}
	}
	// Two frames, a SID and a NO_DATA, CMR 2, octet-aligned.
	info, err := parseAMRPayload([]byte{0x20, 0x80 | 9<<3 | 0x04, 15<<3 | 0x04, 1, 2, 3, 4, 5}, true, true)
	if err != nil || info.CMR != 2 || len(info.FTs) != 2 || info.FTs[0] != amrWBSID || info.FTs[1] != amrNoData {
		t.Fatalf("%+v %v", info, err)
	}
	if _, err := parseAMRPayload([]byte{0xf0, 0x80 | 2<<3}, true, true); err == nil {
		t.Fatal("a table of contents without its last entry, accepted")
	}
	if _, err := parseAMRPayload([]byte{0xf0, 12 << 3}, true, true); err == nil {
		t.Fatal("frame type 12, accepted")
	}
}

func TestPickAMRMode(t *testing.T) {
	for _, c := range []struct {
		wb   bool
		set  []int
		want int
	}{
		{true, nil, 2}, {true, []int{0, 1, 2}, 2}, {true, []int{0, 1}, 1}, {true, []int{8}, 8},
		{false, nil, 7}, {false, []int{0, 2, 4, 7}, 7}, {false, []int{0, 2, 4}, 4},
	} {
		if got := pickAMRMode(c.wb, c.set); got != c.want {
			t.Errorf("pickAMRMode(%v, %v) = %d, want %d", c.wb, c.set, got, c.want)
		}
	}
}

// --- G.711 --------------------------------------------------------------

// The decoders of the ITU reference (Sun g711.c).
func alaw2linear(a byte) int {
	a ^= 0x55
	t := int(a&0x0f) << 4
	seg := int(a&0x70) >> 4
	switch seg {
	case 0:
		t += 8
	case 1:
		t += 0x108
	default:
		t += 0x108
		t <<= seg - 1
	}
	if a&0x80 != 0 {
		return t
	}
	return -t
}

func ulaw2linear(u byte) int {
	u = ^u
	t := (int(u&0x0f) << 3) + 0x84
	t <<= int(u&0x70) >> 4
	if u&0x80 != 0 {
		return 0x84 - t
	}
	return t - 0x84
}

func TestG711(t *testing.T) {
	if linearToALaw(0) != 0xd5 || linearToULaw(0) != 0xff {
		t.Fatalf("silence: A-law %#x, mu-law %#x", linearToALaw(0), linearToULaw(0))
	}
	for x := -32768; x <= 32767; x += 7 {
		a, u := alaw2linear(linearToALaw(int16(x))), ulaw2linear(linearToULaw(int16(x)))
		tol := math.Abs(float64(x))/16 + 16
		if math.Abs(float64(a-x)) > tol || math.Abs(float64(u-x)) > tol+16 {
			t.Fatalf("%d: A-law gives %d, mu-law %d", x, a, u)
		}
	}
	f := g711Tone(false)
	if len(f) != 50 || len(f[0]) != 160 {
		t.Fatal("one second of 20 ms frames")
	}
	// The beep is at 0.10-0.50 s: frame 10 is loud, frame 40 silent.
	peak := func(fr []byte) int {
		m := 0
		for _, b := range fr {
			m = max(m, int(math.Abs(float64(alaw2linear(b)))))
		}
		return m
	}
	if peak(f[12]) < 6000 || peak(f[40]) > 16 {
		t.Fatalf("beep %d, pause %d", peak(f[12]), peak(f[40]))
	}
}

// --- SDP ----------------------------------------------------------------

func TestOfferAndChooseCodec(t *testing.T) {
	off := callOfferSDP(newSDPSession(), "127.77.0.1", 40000)
	m, err := parseSDPAudio(off)
	if err != nil || m.Addr.String() != "127.77.0.1:40000" || m.RTCP.Port != 40001 || len(m.PTs) != len(callOffer) {
		t.Fatalf("%+v %v", m, err)
	}
	if c, err := chooseCodec(m); err != nil || c.Name != "AMR-WB" || c.OctetAlign || c.Mode != 2 {
		t.Fatalf("own offer: %+v %v", c, err)
	}
	ans := func(media string) *sdpMedia {
		t.Helper()
		m, err := parseSDPAudio([]byte("v=0\r\no=- 1 1 IN IP4 10.0.0.9\r\ns=-\r\nc=IN IP4 10.0.0.9\r\nt=0 0\r\n" + media))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	for _, c := range []struct {
		media, name string
		pt, mode    int
		octet       bool
	}{
		{"m=audio 5000 RTP/AVP 104 105\r\na=rtpmap:104 AMR-WB/16000/1\r\na=fmtp:104 mode-change-capability=2;max-red=0\r\na=rtpmap:105 telephone-event/16000\r\n", "AMR-WB", 104, 2, false},
		{"m=audio 5000 RTP/AVP 102\r\na=rtpmap:102 AMR-WB/16000\r\na=fmtp:102 octet-align=1;mode-set=0,1\r\n", "AMR-WB", 102, 1, true},
		{"m=audio 5000 RTP/AVP 99\r\na=rtpmap:99 AMR/8000/1\r\na=fmtp:99 mode-set=0,2,4,7\r\n", "AMR", 99, 7, false},
		{"m=audio 5000 RTP/AVP 8 101\r\na=rtpmap:101 telephone-event/8000\r\n", "PCMA", 8, 0, false},
		{"m=audio 5000 RTP/AVP 110 104\r\na=rtpmap:110 EVS/16000\r\na=rtpmap:104 AMR-WB/16000/1\r\n", "AMR-WB", 104, 2, false},
	} {
		got, err := chooseCodec(ans(c.media))
		if err != nil || got.Name != c.name || got.PT != c.pt || got.Mode != c.mode || got.OctetAlign != c.octet {
			t.Errorf("%q: %+v %v", c.media, got, err)
		}
	}
	if _, err := chooseCodec(ans("m=audio 5000 RTP/AVP 110\r\na=rtpmap:110 EVS/16000\r\n")); err == nil || !strings.Contains(err.Error(), "EVS") {
		t.Fatalf("EVS only: %v", err)
	}
	if _, err := parseSDPAudio([]byte("v=0\r\nc=IN IP4 10.0.0.9\r\nm=audio 0 RTP/AVP 104\r\n")); err == nil {
		t.Fatal("a declined stream, accepted")
	}
	mx := ans("m=audio 5000 RTP/AVP 104\r\na=rtpmap:104 AMR-WB/16000\r\na=rtcp-mux\r\n")
	if mx.RTCP.Port != 5000 {
		t.Fatal("rtcp-mux: RTCP goes to the RTP port")
	}
	r := ans("m=audio 5000 RTP/AVP 104\r\nc=IN IP4 10.0.0.10\r\na=rtpmap:104 AMR-WB/16000\r\na=rtcp:5007\r\na=sendonly\r\n")
	if r.Addr.String() != "10.0.0.10:5000" || r.RTCP.String() != "10.0.0.10:5007" || r.Direction != "sendonly" {
		t.Fatalf("%+v", r)
	}
	// The phone's re-offer: answered with its first codec, direction mirrored.
	body, c, err := answerSDP(newSDPSession(), "127.77.0.1", 40000, r)
	if err != nil || c.Name != "AMR-WB" || !strings.Contains(string(body), "a=recvonly") || !strings.Contains(string(body), "m=audio 40000 RTP/AVP 104\r\n") {
		t.Fatalf("%s %+v %v", body, c, err)
	}
}

// --- The request ----------------------------------------------------------

func TestNormaliseCall(t *testing.T) {
	set := DefaultSettings
	site := SiteInfo{Domain: "ims.test", EmergencyNumbers: []string{"911", "112"}}
	ok := func(target, wantURI string) {
		t.Helper()
		req, uri, err := normaliseCall(TestPhoneCallRequest{Line: "a", Target: target}, set, site)
		if err != nil || uri != wantURI || req.Line != "A" || req.DurationS != DefaultCallSeconds || req.RingS != DefaultRingSeconds {
			t.Fatalf("%q: %+v %q %v", target, req, uri, err)
		}
	}
	ok("15550001234", "sip:15550001234@ims.test")
	ok("+1 (555) 000-1234", "sip:15550001234@ims.test")
	ok("*86", "sip:*86@ims.test")
	ok("#31#", "sip:%2331%23@ims.test")
	ok("tel:+15550001234", "tel:+15550001234")
	ok("sip:001010000000001@ims.test", "sip:001010000000001@ims.test")
	for _, c := range []TestPhoneCallRequest{
		{Line: "C", Target: "15550001234"},
		{Line: "A", Target: ""},
		{Line: "A", Target: "call me"},
		{Line: "A", Target: "sip:a b@x"},
		{Line: "A", Target: "sip:@ims.test"},
		{Line: "A", Target: "urn:service:sos"},
		{Line: "A", Target: "911"},
		{Line: "A", Target: "+112"},
		{Line: "A", Target: "sip:911@ims.test"},
		{Line: "A", Target: DefaultMSISDNB},
		{Line: "A", Target: "15550001234", DurationS: 4},
		{Line: "A", Target: "15550001234", DurationS: 601},
		{Line: "A", Target: "15550001234", RingS: 121},
	} {
		if _, _, err := normaliseCall(c, set, site); err == nil {
			t.Errorf("%+v accepted", c)
		} else if _, isInput := err.(InputError); !isInput {
			t.Errorf("%+v: %T is not an InputError", c, err)
		}
	}
}

// --- RTP and RTCP -----------------------------------------------------------

func rtpPacket(pt int, seq uint16, ts, ssrc uint32, payload []byte) []byte {
	p := make([]byte, 12, 12+len(payload))
	p[0], p[1] = 0x80, byte(pt)
	binary.BigEndian.PutUint16(p[2:], seq)
	binary.BigEndian.PutUint32(p[4:], ts)
	binary.BigEndian.PutUint32(p[8:], ssrc)
	return append(p, payload...)
}

func newTestMedia(t *testing.T) *callMedia {
	t.Helper()
	m, err := openCallMedia("127.0.0.1")
	if err != nil {
		t.Skip("no loopback UDP:", err)
	}
	t.Cleanup(m.Close)
	if m.Port%2 != 0 {
		t.Fatalf("RTP on odd port %d", m.Port)
	}
	return m
}

func TestReceiveStats(t *testing.T) {
	m := newTestMedia(t)
	codec := CallCodec{Name: "AMR-WB", PT: 104, ClockRate: 16000, Mode: 2, modeChangeFree: true}
	sd := &sdpMedia{Addr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}, RTCP: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 10}}
	if err := m.setRemote(sd, codec); err != nil {
		t.Fatal(err)
	}
	t0 := m.opened
	m.markAnswered(t0)
	clip, _ := loadTone(true, 2)
	// 100 packets in time across a sequence wrap, numbers 20 to 24 lost,
	// then two SID frames with a codec mode request for mode 1.
	seq0 := uint16(65500)
	for i := 0; i < 100; i++ {
		if i >= 20 && i < 25 {
			continue
		}
		at := t0.Add(time.Duration(i) * 20 * time.Millisecond)
		m.onRTP(rtpPacket(104, seq0+uint16(i), 1000+uint32(i)*320, 77, amrPayload(false, true, 2, clip.frames[i%50])), at)
	}
	w := &bitWriter{}
	w.put(1, 4)
	w.put(0, 1)
	w.put(9, 4)
	w.put(1, 1)
	w.put(0, 40)
	sid := w.b
	for i := 100; i < 102; i++ {
		m.onRTP(rtpPacket(104, seq0+uint16(i), 1000+uint32(i)*320, 77, sid), t0.Add(time.Duration(i)*20*time.Millisecond))
	}
	_, in, _, _ := m.stats()
	if in.Packets != 97 || in.Expected != 102 || in.Lost != 5 || in.LossPercent != 4.9 {
		t.Fatalf("counts %+v", in)
	}
	if in.JitterMS != 0 || in.FirstPacketMS == nil || *in.FirstPacketMS != 0 || in.MaxGapMS != 120 {
		t.Fatalf("timing %+v", in)
	}
	if in.SpeechFrames != 95 || in.SIDFrames != 2 || in.CMR == nil || *in.CMR != 1 || len(in.PayloadTypes) != 1 {
		t.Fatalf("frames %+v", in)
	}
	// The mode request is followed (the answer put no limit on changes).
	m.sendPacket(false)
	if c := m.currentCodec(); c.Mode != 1 || c.Bitrate != "8.85 kbit/s" {
		t.Fatalf("CMR not followed: %+v", c)
	}
	// Arrivals 5 ms late every other packet: every transit difference is 5 ms.
	m2 := newTestMedia(t)
	_ = m2.setRemote(sd, codec)
	for i := 0; i < 400; i++ {
		late := time.Duration(i%2) * 5 * time.Millisecond
		m2.onRTP(rtpPacket(104, uint16(i), uint32(i)*320, 5, nil), m2.opened.Add(time.Duration(i)*20*time.Millisecond+late))
	}
	if _, in, _, _ := m2.stats(); in.JitterMS < 4 || in.JitterMS > 5.1 {
		// RFC 3550's estimator converges to the mean |D|, 5 ms here.
		t.Fatalf("jitter %.1f ms", in.JitterMS)
	}
}

func TestRTCPBothWays(t *testing.T) {
	line, phone := newTestMedia(t), newTestMedia(t)
	codec := CallCodec{Name: "AMR-WB", PT: 104, ClockRate: 16000, Mode: 2}
	toPhone := &sdpMedia{Addr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: phone.Port}, RTCP: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: phone.Port + 1}}
	toLine := &sdpMedia{Addr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: line.Port}, RTCP: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: line.Port + 1}}
	if err := line.setRemote(toPhone, codec); err != nil {
		t.Fatal(err)
	}
	if err := phone.setRemote(toLine, codec); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		line.sendPacket(i == 0)
		phone.sendPacket(i == 0)
	}
	waitFor(t, func() bool {
		_, a, _, _ := line.stats()
		_, b, _, _ := phone.stats()
		return a.Packets == 30 && b.Packets == 30
	})
	// The line's sender report reaches the phone; the phone's report on the
	// line's audio comes back with the line's timestamp in it.
	line.sendRTCP(time.Now(), false)
	waitFor(t, func() bool { phone.mu.Lock(); defer phone.mu.Unlock(); return !phone.rx.lsrAt.IsZero() })
	phone.sendRTCP(time.Now(), false)
	waitFor(t, func() bool { _, _, far, _ := line.stats(); return far != nil && far.Reports == 1 })
	out, in, far, _ := line.stats()
	if far.Received == nil || *far.Received != 30 || far.Lost != 0 || far.RTTMS == nil || *far.RTTMS > 1000 || far.PhoneSent == nil || *far.PhoneSent != 30 {
		t.Fatalf("far end %+v", far)
	}
	if out.Packets != 30 || out.Lost != 0 || in.Packets != 30 || in.Lost != 0 {
		t.Fatalf("out %+v in %+v", out, in)
	}
	// What the phone heard is the tone: AMR-WB 12.65 speech frames.
	_, heard, _, _ := phone.stats()
	if heard.SpeechFrames != 30 || heard.SIDFrames != 0 {
		t.Fatalf("the phone heard %+v", heard)
	}
	// A report block for another source is not the line's.
	other := make([]byte, 8+24)
	other[0], other[1] = 0x81, 201
	binary.BigEndian.PutUint16(other[2:], 7)
	binary.BigEndian.PutUint32(other[8:], line.ssrc+1)
	line.onRTCP(other, time.Now())
	if _, _, far, _ := line.stats(); far.Reports != 1 {
		t.Fatal("a report on another source counted")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// --- A whole call -----------------------------------------------------------

// fakePhone answers the INVITE that reaches the fake IMS as a VoLTE phone
// does: 100 Trying, a reliable 183 with the SDP answer, a reliable 180, then
// 200 OK; it waits for each PRACK and the ACK, sends AMR-WB and RTCP back,
// re-offers with an UPDATE, and then does what the scenario says.
type fakePhone struct {
	t     *testing.T
	f     *fakeIMS
	in    chan fakeMsg
	media *callMedia
	tag   string
}

type fakeMsg struct {
	m    *Msg
	from *net.UDPAddr
}

func newFakePhone(t *testing.T, f *fakeIMS) *fakePhone {
	p := &fakePhone{t: t, f: f, in: make(chan fakeMsg, 64), tag: "ph" + token(3)}
	f.mu.Lock()
	f.other = func(m *Msg, from *net.UDPAddr) { p.in <- fakeMsg{m, from} }
	f.mu.Unlock()
	return p
}

// next returns the next request of the method, answering the PRACKs' and
// retransmissions' way (others are ignored).
func (p *fakePhone) next(method string, timeout time.Duration) fakeMsg {
	p.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case x := <-p.in:
			if x.m.Method == method {
				return x
			}
		case <-deadline:
			p.t.Fatalf("no %s", method)
			return fakeMsg{}
		}
	}
}

// respond answers a request as the P-CSCF would relay the phone's answer.
func (p *fakePhone) respond(x fakeMsg, status int, reason string, body []byte, extra ...Header) {
	r := &Msg{Status: status, Reason: reason}
	for _, v := range x.m.GetAll("Via") {
		r.Add("Via", v)
	}
	r.Add("Record-Route", fmt.Sprintf("<sip:%s;lr>", p.f.conn.LocalAddr()))
	r.Add("From", x.m.Get("From"))
	to := x.m.Get("To")
	if Param(to, "tag") == "" && status > 100 {
		to += ";tag=" + p.tag
	}
	r.Add("To", to)
	r.Add("Call-ID", x.m.Get("Call-ID"))
	r.Add("CSeq", x.m.Get("CSeq"))
	if status > 100 && status < 300 {
		r.Add("Contact", "<sip:phone@127.0.0.1:5099;transport=udp>")
	}
	r.Hdr = append(r.Hdr, extra...)
	if body != nil {
		r.Add("Content-Type", "application/sdp")
		r.Body = body
	}
	_, _ = p.f.conn.WriteToUDP(r.Bytes(), x.from)
}

// request sends an in-dialog request from the phone to the line.
func (p *fakePhone) request(inv fakeMsg, method string, cseq int, body []byte) {
	m := &Msg{Method: method, URI: URIOf(inv.m.Get("Contact"))}
	m.Add("Via", fmt.Sprintf("SIP/2.0/UDP %s;branch=z9hG4bK%s", p.f.conn.LocalAddr(), token(4)))
	m.Add("From", fmt.Sprintf("%s;tag=%s", inv.m.Get("To"), p.tag))
	m.Add("To", inv.m.Get("From"))
	m.Add("Call-ID", inv.m.Get("Call-ID"))
	m.Add("CSeq", fmt.Sprintf("%d %s", cseq, method))
	if body != nil {
		m.Add("Content-Type", "application/sdp")
		m.Body = body
	}
	_, _ = p.f.conn.WriteToUDP(m.Bytes(), inv.from)
}

func (p *fakePhone) expectResponse(callID, method string, status int) *Msg {
	p.t.Helper()
	_ = callID
	deadline := time.After(3 * time.Second)
	for {
		select {
		case x := <-p.in:
			if n, meth := x.m.CSeq(); x.m.Method == "" && meth == method && n > 0 && x.m.Status == status {
				return x.m
			}
		case <-deadline:
			p.t.Fatalf("no %d to the %s", status, method)
			return nil
		}
	}
}

func callConfig(f *fakeIMS, d time.Duration) CallConfig {
	return CallConfig{Domain: "ims.test", Proxy: f.conn.LocalAddr().(*net.UDPAddr), LineName: "A",
		Line:       Line{IMSI: "001010000000001", MSISDN: "99900000001", Cred: Credentials{K: testK, OPc: testOPc}, SQN: 0, SrcIP: "127.0.0.1"},
		RequestURI: "sip:15550001234@ims.test", Target: "15550001234", Duration: d, Ring: 3 * time.Second, Register: 3 * time.Second}
}

func stepOf(r *Result, name string) TestPhoneStep {
	for _, s := range r.Steps {
		if s.Name == name {
			return s
		}
	}
	return TestPhoneStep{}
}

func TestCallToPhone(t *testing.T) {
	f := newFakeIMS(t, 100)
	ph := newFakePhone(t, f)
	phoneMedia := newTestMedia(t)
	ph.media = phoneMedia
	lc := newLiveCall("c1", "alice", TestPhoneCallRequest{Line: "A", Target: "15550001234", DurationS: 2, RingS: 3}, "99900000001", "sip:15550001234@ims.test", nil)
	done := make(chan *Result, 1)
	go func() { done <- runCall(context.Background(), callConfig(f, 1500*time.Millisecond), lc) }()

	inv := ph.next("INVITE", 5*time.Second)
	if inv.m.URI != "sip:15550001234@ims.test" || !hasOption(inv.m.Get("Supported"), "100rel") || inv.m.Get("P-Preferred-Service") == "" {
		t.Fatalf("INVITE %q supported %q", inv.m.URI, inv.m.Get("Supported"))
	}
	offer, err := parseSDPAudio(inv.m.Body)
	if err != nil || offer.RTPMap[offer.PTs[0]] != "AMR-WB/16000" {
		t.Fatalf("offer %+v %v", offer, err)
	}
	ph.respond(inv, 100, "Trying", nil)
	answer, codec, err := answerSDP(newSDPSession(), "127.0.0.1", phoneMedia.Port, offer)
	if err != nil {
		t.Fatal(err)
	}
	_ = phoneMedia.setRemote(offer, codec)
	ph.respond(inv, 183, "Session Progress", answer, Header{"Require", "100rel"}, Header{"RSeq", "1"})
	pr := ph.next("PRACK", 3*time.Second)
	if pr.m.Get("RAck") != "1 1 INVITE" || Param(pr.m.Get("To"), "tag") != ph.tag || pr.m.URI != "sip:phone@127.0.0.1:5099;transport=udp" || len(pr.m.GetAll("Route")) != 1 {
		t.Fatalf("PRACK %q to %q route %v", pr.m.Get("RAck"), pr.m.URI, pr.m.GetAll("Route"))
	}
	ph.respond(pr, 200, "OK", nil)
	// A retransmitted 183 is not acknowledged again.
	ph.respond(inv, 183, "Session Progress", answer, Header{"Require", "100rel"}, Header{"RSeq", "1"})
	ph.respond(inv, 180, "Ringing", nil, Header{"Require", "100rel"}, Header{"RSeq", "2"})
	pr2 := ph.next("PRACK", 3*time.Second)
	if pr2.m.Get("RAck") != "2 1 INVITE" {
		t.Fatalf("second PRACK %q", pr2.m.Get("RAck"))
	}
	ph.respond(pr2, 200, "OK", nil)
	ph.respond(inv, 200, "OK", answer, Header{"P-Asserted-Identity", "<sip:15550001234@ims.test>"}, Header{"User-Agent", "FakePhone/1"})
	ack := ph.next("ACK", 3*time.Second)
	if n, _ := ack.m.CSeq(); n != 1 || Param(ack.m.Get("To"), "tag") != ph.tag {
		t.Fatalf("ACK %q", ack.m.Get("CSeq"))
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go phoneMedia.sendLoop(ctx)
	// The phone re-offers mid-call (as for a codec change).
	time.Sleep(300 * time.Millisecond)
	ph.request(inv, "UPDATE", 1, answer)
	up := ph.expectResponse(inv.m.Get("Call-ID"), "UPDATE", 200)
	if !strings.Contains(string(up.Body), "AMR-WB/16000") {
		t.Fatalf("UPDATE answer %q", up.Body)
	}
	bye := ph.next("BYE", 5*time.Second)
	stop()
	ph.respond(bye, 200, "OK", nil)

	res := <-done
	for _, s := range res.Steps {
		if s.Status != StatusOK {
			t.Errorf("step %s: %s %s", s.Name, s.Status, s.Detail)
		}
	}
	c := lc.snapshot()
	if c.Codec == nil || c.Codec.Name != "AMR-WB" || c.Codec.Mode != 2 || c.ProgressMS == nil || c.RingingMS == nil || c.AnswerMS == nil {
		t.Fatalf("call %+v", c)
	}
	if c.AnsweredBy == nil || c.AnsweredBy.Identity != "sip:15550001234@ims.test" || c.AnsweredBy.UserAgent != "FakePhone/1" || c.AnsweredBy.Diverted {
		t.Fatalf("answered by %+v", c.AnsweredBy)
	}
	if c.HangupBy != HangupTimer || c.FromCallee.Packets < 40 || c.ToCallee.Packets < 40 || c.FarEnd == nil || c.FarEnd.Reports == 0 {
		t.Fatalf("hang-up %q from %+v to %+v far %+v", c.HangupBy, c.FromCallee, c.ToCallee, c.FarEnd)
	}
	_, heard, _, _ := phoneMedia.stats()
	if heard.SpeechFrames < 40 {
		t.Fatalf("the phone heard %+v", heard)
	}
	if !strings.Contains(stepOf(res, StepMediaToCallee).Detail, "the phone received") {
		t.Fatalf("tone step %q", stepOf(res, StepMediaToCallee).Detail)
	}
	if len(c.Trace) == 0 || len(c.Events) == 0 {
		t.Fatal("no trace or events")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(strings.Join(f.log, ","), "registered 0") {
		t.Fatalf("the line did not de-register: %v", f.log)
	}
	// Identities hidden for a reader without subscribers.read.
	c.HideIdentities()
	if c.Target != "" || c.AnsweredBy != nil || c.Trace != nil || !c.TargetHidden {
		t.Fatalf("%+v", c)
	}
}

func TestCallBusyNoAnswerAndHangups(t *testing.T) {
	t.Run("busy", func(t *testing.T) {
		f := newFakeIMS(t, 100)
		ph := newFakePhone(t, f)
		lc := newLiveCall("c2", "alice", TestPhoneCallRequest{Line: "A", Target: "15550001234"}, "99900000001", "sip:15550001234@ims.test", nil)
		done := make(chan *Result, 1)
		go func() { done <- runCall(context.Background(), callConfig(f, time.Second), lc) }()
		inv := ph.next("INVITE", 5*time.Second)
		ph.respond(inv, 100, "Trying", nil)
		ph.respond(inv, 486, "Busy Here", nil, Header{"Reason", `Q.850;cause=17;text="User busy"`})
		ack := ph.next("ACK", 3*time.Second)
		// The ACK of a failure is hop-by-hop: the INVITE's branch.
		if ack.m.Get("Via") != inv.m.Get("Via") || Param(ack.m.Get("To"), "tag") != ph.tag {
			t.Fatalf("ACK via %q, INVITE via %q", ack.m.Get("Via"), inv.m.Get("Via"))
		}
		res := <-done
		if res.FailedStep != StepCallSetup || !strings.Contains(res.Error, "486 Busy Here") || !strings.Contains(res.Error, "User busy") {
			t.Fatalf("%s: %s", res.FailedStep, res.Error)
		}
		if c := lc.snapshot(); c.SIPStatus != 486 || c.Reason == "" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("no answer", func(t *testing.T) {
		f := newFakeIMS(t, 100)
		ph := newFakePhone(t, f)
		lc := newLiveCall("c3", "alice", TestPhoneCallRequest{Line: "A", Target: "15550001234"}, "99900000001", "sip:15550001234@ims.test", nil)
		cfg := callConfig(f, time.Second)
		cfg.Ring = 700 * time.Millisecond
		done := make(chan *Result, 1)
		go func() { done <- runCall(context.Background(), cfg, lc) }()
		inv := ph.next("INVITE", 5*time.Second)
		ph.respond(inv, 180, "Ringing", nil)
		cancel := ph.next("CANCEL", 3*time.Second)
		if cancel.m.Get("Via") != inv.m.Get("Via") || cancel.m.Get("CSeq") != "1 CANCEL" {
			t.Fatalf("CANCEL via %q cseq %q", cancel.m.Get("Via"), cancel.m.Get("CSeq"))
		}
		ph.respond(cancel, 200, "OK", nil)
		ph.respond(inv, 487, "Request Terminated", nil)
		ph.next("ACK", 3*time.Second)
		res := <-done
		if res.FailedStep != StepCallAnswer || !strings.Contains(res.Error, "no answer within") || stepOf(res, StepCallSetup).Status != StatusOK {
			t.Fatalf("%s: %s", res.FailedStep, res.Error)
		}
	})
	t.Run("callee hangs up", func(t *testing.T) {
		f := newFakeIMS(t, 100)
		ph := newFakePhone(t, f)
		pm := newTestMedia(t)
		lc := newLiveCall("c4", "alice", TestPhoneCallRequest{Line: "A", Target: "15550001234"}, "99900000001", "sip:15550001234@ims.test", nil)
		done := make(chan *Result, 1)
		go func() { done <- runCall(context.Background(), callConfig(f, 10*time.Second), lc) }()
		inv := ph.next("INVITE", 5*time.Second)
		offer, _ := parseSDPAudio(inv.m.Body)
		// A phone that answers PCMA, unreliably, without a 180.
		offer.PTs = []int{8}
		answer, codec, _ := answerSDP(newSDPSession(), "127.0.0.1", pm.Port, offer)
		_ = pm.setRemote(offer, codec)
		ph.respond(inv, 200, "OK", answer)
		ph.next("ACK", 3*time.Second)
		ctx, stop := context.WithCancel(context.Background())
		go pm.sendLoop(ctx)
		time.Sleep(600 * time.Millisecond)
		stop()
		// Someone else calls the test line meanwhile: refused, the call goes on.
		other := &Msg{Method: "INVITE", URI: URIOf(inv.m.Get("Contact"))}
		other.Add("Via", fmt.Sprintf("SIP/2.0/UDP %s;branch=z9hG4bK%s", f.conn.LocalAddr(), token(4)))
		other.Add("From", "<sip:15550009999@ims.test>;tag=x1")
		other.Add("To", inv.m.Get("From"))
		other.Add("Call-ID", "other-"+token(4))
		other.Add("CSeq", "1 INVITE")
		other.Add("Content-Type", "application/sdp")
		other.Body = answer
		_, _ = f.conn.WriteToUDP(other.Bytes(), inv.from)
		if r := ph.expectResponse("", "INVITE", 486); r.Get("Call-ID") == inv.m.Get("Call-ID") {
			t.Fatal("the call's own INVITE answered")
		}
		ph.request(inv, "BYE", 2, nil)
		ph.expectResponse(inv.m.Get("Call-ID"), "BYE", 200)
		res := <-done
		c := lc.snapshot()
		if res.FailedStep != "" || c.HangupBy != HangupCallee || c.Codec.Name != "PCMA" || !strings.Contains(stepOf(res, StepCallSetup).Detail, "without ringing") {
			t.Fatalf("%s %s %+v", res.FailedStep, res.Error, c)
		}
		if !strings.Contains(stepOf(res, StepMediaToCallee).Detail, "no RTCP report") && c.FarEnd == nil {
			t.Fatalf("tone detail %q", stepOf(res, StepMediaToCallee).Detail)
		}
	})
	t.Run("user hangs up", func(t *testing.T) {
		f := newFakeIMS(t, 100)
		ph := newFakePhone(t, f)
		pm := newTestMedia(t)
		lc := newLiveCall("c5", "alice", TestPhoneCallRequest{Line: "A", Target: "15550001234"}, "99900000001", "sip:15550001234@ims.test", nil)
		done := make(chan *Result, 1)
		go func() { done <- runCall(context.Background(), callConfig(f, 30*time.Second), lc) }()
		inv := ph.next("INVITE", 5*time.Second)
		offer, _ := parseSDPAudio(inv.m.Body)
		answer, codec, _ := answerSDP(newSDPSession(), "127.0.0.1", pm.Port, offer)
		_ = pm.setRemote(offer, codec)
		ph.respond(inv, 200, "OK", answer)
		ph.next("ACK", 3*time.Second)
		lc.hangup <- "bob"
		bye := ph.next("BYE", 3*time.Second)
		ph.respond(bye, 200, "OK", nil)
		res := <-done
		c := lc.snapshot()
		if c.HangupBy != HangupUser || c.HangupUser != "bob" || !strings.Contains(stepOf(res, StepHangup).Detail, "by bob") {
			t.Fatalf("%+v %+v", c, stepOf(res, StepHangup))
		}
		// No audio came from this phone.
		if res.FailedStep != StepMediaFromCallee || !strings.Contains(res.Error, "no audio arrived") {
			t.Fatalf("%s: %s", res.FailedStep, res.Error)
		}
	})
}
