package testphone

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/milenage"
)

var (
	testK   = bytes16(1)
	testOPc = bytes16(77)
)

func bytes16(seed byte) []byte {
	b := make([]byte, 16)
	for i := range b {
		b[i] = seed*3 + byte(i)*7
	}
	return b
}

// challenge builds the nonce the HSS and S-CSCF would send.
func challenge(t *testing.T, rand [16]byte, sqn uint64, amf [2]byte) (nonce string, res [8]byte) {
	t.Helper()
	m, err := milenage.New(testK, testOPc)
	if err != nil {
		t.Fatal(err)
	}
	s := intToSQN(sqn)
	macA, _ := m.F1(rand, s, amf)
	r, _, _, ak, _ := m.F2345(rand)
	autn := make([]byte, 16)
	for i := range s {
		autn[i] = s[i] ^ ak[i]
	}
	copy(autn[6:], amf[:])
	copy(autn[8:], macA[:])
	return base64.StdEncoding.EncodeToString(append(rand[:], autn...)), r
}

func TestAnswerAKA(t *testing.T) {
	cred := Credentials{K: testK, OPc: testOPc}
	var rand [16]byte
	copy(rand[:], bytes16(9))
	nonce, res := challenge(t, rand, 42, [2]byte{0x80, 0x00})
	www := fmt.Sprintf(`Digest realm="ims.example", nonce="%s", algorithm=AKAv1-MD5, qop="auth", opaque="xyz"`, nonce)
	ch, err := Answer(cred, www, "001010000000001@ims.example", "REGISTER", "sip:ims.example", 10, "c0ffee")
	if err != nil || ch.Resync != "" || ch.SQN != 42 {
		t.Fatalf("%+v %v", ch, err)
	}
	// The response is the RFC 3310 digest with RES as the password.
	ha1 := md5hex("001010000000001@ims.example:ims.example:" + string(res[:]))
	ha2 := md5hex("REGISTER:sip:ims.example")
	want := md5hex(ha1 + ":" + nonce + ":00000001:c0ffee:auth:" + ha2)
	if !strings.Contains(ch.Authorization, `response="`+want+`"`) || !strings.Contains(ch.Authorization, "algorithm=AKAv1-MD5") ||
		!strings.Contains(ch.Authorization, `opaque="xyz"`) || !strings.Contains(ch.Authorization, "qop=auth") {
		t.Fatalf("authorization %q", ch.Authorization)
	}
}

func TestAnswerRejectsWrongNetwork(t *testing.T) {
	var rand [16]byte
	nonce, _ := challenge(t, rand, 5, [2]byte{0x80, 0})
	other := Credentials{K: bytes16(2), OPc: testOPc}
	_, err := Answer(other, `Digest realm="r", nonce="`+nonce+`", algorithm=AKAv1-MD5`, "u@r", "REGISTER", "sip:r", 0, "c")
	if err != ErrNetworkAuth {
		t.Fatalf("a challenge made with another key was taken: %v", err)
	}
	if _, err := Answer(Credentials{K: testK, OPc: testOPc}, `Digest realm="r", nonce="`+nonce+`", algorithm=MD5`, "u@r", "REGISTER", "sip:r", 0, "c"); err == nil {
		t.Fatal("plain MD5 accepted")
	}
	if _, err := Answer(Credentials{K: testK, OPc: testOPc}, `Digest realm="r", nonce="AAAA"`, "u@r", "REGISTER", "sip:r", 0, "c"); err == nil {
		t.Fatal("short nonce accepted")
	}
}

// A sequence number the line already used is a synchronisation failure: the
// answer is an AUTS the HSS can verify (TS 33.102 6.3.3).
func TestAnswerResync(t *testing.T) {
	cred := Credentials{K: testK, OPc: testOPc}
	var rand [16]byte
	copy(rand[:], bytes16(4))
	nonce, _ := challenge(t, rand, 7, [2]byte{0x80, 0})
	ch, err := Answer(cred, `Digest realm="r", nonce="`+nonce+`", algorithm=AKAv1-MD5`, "u@r", "REGISTER", "sip:r", 100, "c")
	if err != nil || ch.Resync == "" || ch.Authorization != "" {
		t.Fatalf("%+v %v", ch, err)
	}
	auts, err := base64.StdEncoding.DecodeString(ch.Resync)
	if err != nil || len(auts) != 14 {
		t.Fatalf("auts %x %v", auts, err)
	}
	m, _ := milenage.New(testK, testOPc)
	_, _, _, _, akStar := m.F2345(rand)
	var ms [6]byte
	for i := range ms {
		ms[i] = auts[i] ^ akStar[i]
	}
	if sqnToInt(ms) != 100 {
		t.Fatalf("AUTS carries SQN_MS %d, want 100", sqnToInt(ms))
	}
	_, macS := m.F1(rand, ms, [2]byte{})
	if !bytes.Equal(macS[:], auts[6:]) {
		t.Fatal("MAC-S of the AUTS does not verify")
	}
	hdr := ResyncAuthorization(`Digest realm="r", nonce="`+nonce+`", algorithm=AKAv1-MD5`, "u@r", "sip:r", ch.Resync)
	if !strings.Contains(hdr, `auts="`+ch.Resync+`"`) || !strings.Contains(hdr, `response=""`) {
		t.Fatalf("resync header %q", hdr)
	}
}

func TestParseMsg(t *testing.T) {
	raw := "SIP/2.0 401 Unauthorized\r\nv: SIP/2.0/UDP a;branch=z9\r\nVia: SIP/2.0/UDP b;branch=z8, SIP/2.0/UDP c\r\nf: <sip:a@b>;tag=1\r\nCSeq: 2 REGISTER\r\nWWW-Authenticate: Digest realm=\"r\",\r\n  nonce=\"n\"\r\nl: 3\r\n\r\nabcdef"
	m, err := ParseMsg([]byte(raw))
	if err != nil || m.Status != 401 || len(m.GetAll("Via")) != 3 || Param(m.Get("From"), "tag") != "1" || string(m.Body) != "abc" {
		t.Fatalf("%+v %v", m, err)
	}
	if n, meth := m.CSeq(); n != 2 || meth != "REGISTER" {
		t.Fatal("CSeq")
	}
	if p := authParams(m.Get("WWW-Authenticate")); p["realm"] != "r" || p["nonce"] != "n" {
		t.Fatalf("%v", p)
	}
	if URIOf(`"x" <sip:a@b;lr>;q=1`) != "sip:a@b;lr" {
		t.Fatal("URIOf")
	}
	if _, err := ParseMsg([]byte("garbage")); err == nil {
		t.Fatal("garbage parsed")
	}
	req := (&Msg{Method: "BYE", URI: "sip:x", Hdr: []Header{{"Call-ID", "1"}}}).Bytes()
	if !strings.HasPrefix(string(req), "BYE sip:x SIP/2.0\r\n") || !strings.HasSuffix(string(req), "Content-Length: 0\r\n\r\n") {
		t.Fatalf("%q", req)
	}
}

func TestRecorderMasksSecrets(t *testing.T) {
	r := NewRecorder()
	r.add("A", "send", []byte("REGISTER sip:x SIP/2.0\r\nAuthorization: Digest username=\"u\", response=\"abcdef0123\", auts=\"QUJD\", cnonce=\"9f\"\r\n\r\n"))
	e := r.Events()[0]
	if strings.Contains(e.Text, "abcdef0123") || strings.Contains(e.Text, "QUJD") || strings.Contains(e.Text, "9f\"") || !strings.Contains(e.Text, "username") {
		t.Fatalf("%q", e.Text)
	}
}

func TestSMSEncoding(t *testing.T) {
	// The septet packing of "hello" (TS 23.038 6.2.1): e8 32 9b fd 06.
	udl, packed, err := gsm7("hello")
	if err != nil || udl != 5 || !bytes.Equal(packed, []byte{0xe8, 0x32, 0x9b, 0xfd, 0x06}) {
		t.Fatalf("%d %x %v", udl, packed, err)
	}
	if _, _, err := gsm7("a@b"); err == nil {
		t.Fatal("character outside the set accepted")
	}
	p, err := smsSubmit(0x11, "15550009902", "hello")
	if err != nil || !bytes.Equal(p[:4], []byte{0x01, 0x11, 0x0b, 0x91}) || !bytes.Equal(p[4:10], []byte{0x51, 0x55, 0x00, 0x90, 0x09, 0xf2}) {
		t.Fatalf("%x %v", p, err)
	}
	rp := rpData(0x11, "15550000000", p)
	if !bytes.Equal(rp[:10], []byte{0x00, 0x11, 0x00, 0x07, 0x91, 0x51, 0x55, 0x00, 0x00, 0x00}) || int(rp[11]) != len(p) {
		t.Fatalf("%x", rp)
	}
}

// fakeIMS is a P-CSCF, S-CSCF and HSS in one: it challenges a REGISTER with
// AKA, optionally with a sequence number the phone has to resync, accepts
// the answer, and registers or de-registers the contact.
type fakeIMS struct {
	conn  *net.UDPConn
	mu    sync.Mutex
	sqn   uint64 // the HSS's
	rand  [16]byte
	state map[string]string
	log   []string
	// other gets every message that is not a REGISTER (a call's).
	other func(m *Msg, from *net.UDPAddr)
}

func newFakeIMS(t *testing.T, sqn uint64) *fakeIMS {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Skip("no loopback UDP:", err)
	}
	f := &fakeIMS{conn: c, sqn: sqn, state: map[string]string{}}
	t.Cleanup(func() { _ = c.Close() })
	go f.serve(t)
	return f
}

func (f *fakeIMS) serve(t *testing.T) {
	buf := make([]byte, 65535)
	m0, _ := milenage.New(testK, testOPc)
	for {
		n, from, err := f.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		m, err := ParseMsg(buf[:n])
		if err != nil {
			continue
		}
		if m.Method != "REGISTER" {
			f.mu.Lock()
			other := f.other
			f.mu.Unlock()
			if other != nil {
				other(m, from)
			}
			continue
		}
		reply := func(status int, reason string, extra ...Header) {
			r := &Msg{Status: status, Reason: reason, Hdr: []Header{{"Via", m.Get("Via")}, {"From", m.Get("From")}, {"To", m.Get("To") + ";tag=s"}, {"Call-ID", m.Get("Call-ID")}, {"CSeq", m.Get("CSeq")}}}
			r.Hdr = append(r.Hdr, extra...)
			_, _ = f.conn.WriteToUDP(r.Bytes(), from)
		}
		f.mu.Lock()
		ap := authParams(m.Get("Authorization"))
		switch {
		case ap["auts"] != "":
			auts, _ := base64.StdEncoding.DecodeString(ap["auts"])
			_, _, _, _, akStar := m0.F2345(f.rand)
			var ms [6]byte
			for i := range ms {
				ms[i] = auts[i] ^ akStar[i]
			}
			_, macS := m0.F1(f.rand, ms, [2]byte{})
			if bytes.Equal(macS[:], auts[6:]) {
				f.sqn = sqnToInt(ms) + 32
				f.log = append(f.log, "resync")
			}
			fallthrough
		case ap["response"] == "":
			f.rand[0]++
			nonce, _ := challenge(t, f.rand, f.sqn, [2]byte{0x80, 0})
			f.sqn += 32
			reply(401, "Unauthorized", Header{"WWW-Authenticate", fmt.Sprintf(`Digest realm="ims.test", nonce="%s", algorithm=AKAv1-MD5, qop="auth"`, nonce)})
		default:
			nonce := ap["nonce"]
			raw, _ := base64.StdEncoding.DecodeString(nonce)
			var rnd [16]byte
			copy(rnd[:], raw)
			res, _, _, _, _ := m0.F2345(rnd)
			ha1 := md5hex(ap["username"] + ":" + ap["realm"] + ":" + string(res[:]))
			want := md5hex(ha1 + ":" + nonce + ":" + ap["nc"] + ":" + ap["cnonce"] + ":auth:" + md5hex("REGISTER:"+ap["uri"]))
			if want != ap["response"] {
				reply(403, "Forbidden")
			} else {
				f.log = append(f.log, "registered "+m.Get("Expires"))
				reply(200, "OK", Header{"Service-Route", "<sip:orig@scscf.test;lr>"}, Header{"P-Associated-URI", "<sip:+15550001@ims.test>, <tel:+15550001>"})
			}
		}
		f.mu.Unlock()
	}
}

func TestRegisterAndResync(t *testing.T) {
	// The phone last accepted 500; the HSS is behind at 100, so the first
	// challenge forces a resynchronisation.
	f := newFakeIMS(t, 100)
	ua, err := NewUA("A", "001010000000001", "15550001", "ims.test", Credentials{K: testK, OPc: testOPc}, 500, "127.0.0.1", f.conn.LocalAddr().(*net.UDPAddr), NewRecorder())
	if err != nil {
		t.Fatal(err)
	}
	defer ua.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := ua.Register(ctx, 3600, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if len(ua.serviceRoute) != 1 || len(ua.assoc) != 2 {
		t.Fatalf("route %v assoc %v", ua.serviceRoute, ua.assoc)
	}
	if ua.SQN <= 500 {
		t.Fatalf("the phone's SQN stayed at %d after the resync", ua.SQN)
	}
	if err := ua.Register(ctx, 0, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Join(f.log, ",") != "resync,registered 3600,registered 0" {
		t.Fatalf("log %v", f.log)
	}
}

func TestBareNumber(t *testing.T) {
	for in, want := range map[string]string{
		"sip:+99900000001@ims.example;user=phone": "99900000001",
		"tel:+99900000002":                        "99900000002",
		"sip:001019999999901@ims.example":         "001019999999901",
		"99900000001":                             "99900000001",
		"":                                        "",
	} {
		if got := bareNumber(in); got != want {
			t.Errorf("bareNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRegisterRefused(t *testing.T) {
	// A phone with another key: the AUTN does not verify.
	f := newFakeIMS(t, 100)
	ua, _ := NewUA("A", "001010000000001", "15550001", "ims.test", Credentials{K: bytes16(5), OPc: testOPc}, 0, "127.0.0.1", f.conn.LocalAddr().(*net.UDPAddr), NewRecorder())
	defer ua.Close()
	err := ua.Register(context.Background(), 3600, 2*time.Second)
	if err == nil || !strings.Contains(err.Error(), "AUTN") {
		t.Fatalf("%v", err)
	}
	// Nobody answers.
	dead, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	addr := dead.LocalAddr().(*net.UDPAddr)
	_ = dead.Close()
	ua2, _ := NewUA("B", "001010000000002", "15550002", "ims.test", Credentials{K: testK, OPc: testOPc}, 0, "127.0.0.1", addr, NewRecorder())
	defer ua2.Close()
	if err := ua2.Register(context.Background(), 3600, time.Second); err == nil || !strings.Contains(err.Error(), "P-CSCF") {
		t.Fatalf("%v", err)
	}
}
