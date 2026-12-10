package agent

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/tracing/wire"
)

// runBPF interprets the subset of classic BPF captureFilter emits, with the
// packet starting at its IP header (as on an AF_PACKET SOCK_DGRAM socket).
func runBPF(t *testing.T, prog []unix.SockFilter, pkt []byte, proto uint16, pkttype uint32) uint32 {
	t.Helper()
	var a, x uint32
	load := func(off uint32, size int) (uint32, bool) {
		switch off {
		case skfAdOff + skfAdProtocol:
			return uint32(proto), true
		case skfAdOff + skfAdPkttype:
			return pkttype, true
		}
		if int(off)+size > len(pkt) {
			return 0, false
		}
		switch size {
		case 4:
			return binary.BigEndian.Uint32(pkt[off:]), true
		case 2:
			return uint32(binary.BigEndian.Uint16(pkt[off:])), true
		}
		return uint32(pkt[off]), true
	}
	for pc := 0; pc < len(prog); pc++ {
		in := prog[pc]
		var ok bool
		switch in.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			a, ok = load(in.K, 4)
		case unix.BPF_LD | unix.BPF_H | unix.BPF_ABS:
			a, ok = load(in.K, 2)
		case unix.BPF_LD | unix.BPF_B | unix.BPF_ABS:
			a, ok = load(in.K, 1)
		case unix.BPF_LD | unix.BPF_H | unix.BPF_IND:
			a, ok = load(x+in.K, 2)
		case unix.BPF_LDX | unix.BPF_B | unix.BPF_MSH:
			var v uint32
			v, ok = load(in.K, 1)
			x = 4 * (v & 0xf)
		case unix.BPF_LDX | unix.BPF_W | unix.BPF_IMM:
			x, ok = in.K, true
		case unix.BPF_RET | unix.BPF_K:
			return in.K
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K,
			unix.BPF_JMP | unix.BPF_JGT | unix.BPF_K, unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K:
			var c bool
			switch in.Code &^ (unix.BPF_JMP | unix.BPF_K) {
			case unix.BPF_JEQ:
				c = a == in.K
			case unix.BPF_JGE:
				c = a >= in.K
			case unix.BPF_JGT:
				c = a > in.K
			case unix.BPF_JSET:
				c = a&in.K != 0
			}
			if c {
				pc += int(in.Jt)
			} else {
				pc += int(in.Jf)
			}
			ok = true
		default:
			t.Fatalf("unexpected instruction %#x", in.Code)
		}
		if !ok {
			return 0 // the kernel drops packets on out-of-bounds loads
		}
	}
	t.Fatal("program fell off the end")
	return 0
}

func pkt(src, dst string, proto uint8) []byte {
	return wire.BuildPacket(netip.MustParseAddrPort(src), netip.MustParseAddrPort(dst), proto, 1, []byte("x"))
}

func TestCaptureFilter(t *testing.T) {
	ports := []agentapi.CapturePorts{{From: 5060, To: 5060, Kind: "sip"}, {From: 3868, To: 3870, Kind: "diameter"}, {From: 6060, To: 6060, Kind: "sip"}}
	plain, err := captureFilter(ports, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	loop, err := captureFilter(ports, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	hosted, err := captureFilter(ports, []netip.Addr{netip.MustParseAddr("192.0.2.145"), netip.MustParseAddr("2001:db8::7")}, false)
	if err != nil {
		t.Fatal(err)
	}
	frag := pkt("192.0.2.1:9", "192.0.2.2:9", wire.ProtoUDP)
	binary.BigEndian.PutUint16(frag[6:8], 0x0010) // offset 128, not the first fragment
	optHdr := pkt("192.0.2.1:40000", "192.0.2.2:5060", wire.ProtoUDP)
	cases := []struct {
		name          string
		p             []byte
		plain, hosted bool
	}{
		{"udp to 5060", pkt("192.0.2.145:40000", "203.0.113.20:5060", wire.ProtoUDP), true, true},
		{"udp from 5060", pkt("203.0.113.20:5060", "192.0.2.145:40000", wire.ProtoUDP), true, true},
		{"tcp to 3869", pkt("127.0.0.1:41000", "127.0.1.3:3869", wire.ProtoTCP), true, false},
		{"tcp to 3871", pkt("127.0.0.1:41000", "127.0.1.3:3871", wire.ProtoTCP), false, false},
		{"udp 53", pkt("192.0.2.145:40000", "192.0.2.53:53", wire.ProtoUDP), false, false},
		{"udp 6060 other host", pkt("127.0.1.1:4060", "127.0.1.2:6060", wire.ProtoUDP), true, false},
		{"v6 udp 5060", pkt("[2001:db8::7]:5060", "[2001:db8::1]:40000", wire.ProtoUDP), true, true},
		{"v6 tcp 3868 other host", pkt("[2001:db8::8]:3868", "[2001:db8::1]:40000", wire.ProtoTCP), true, false},
		{"v6 udp 53", pkt("[2001:db8::7]:53", "[2001:db8::1]:53", wire.ProtoUDP), false, false},
		{"non-first fragment", frag, true, false},
		{"ipv4 with options", append(append([]byte{}, optHdr[:20]...), append([]byte{1, 1, 1, 1}, optHdr[20:]...)...), true, false},
	}
	cases[len(cases)-1].p[0] = 0x46
	for _, c := range cases {
		proto := uint16(unix.ETH_P_IP)
		if c.p[0]>>4 == 6 {
			proto = unix.ETH_P_IPV6
		}
		if got := runBPF(t, plain, c.p, proto, unix.PACKET_HOST) != 0; got != c.plain {
			t.Errorf("%s: accepted=%v, want %v", c.name, got, c.plain)
		}
		if got := runBPF(t, hosted, c.p, proto, unix.PACKET_HOST) != 0; got != c.hosted {
			t.Errorf("%s with hosts: accepted=%v, want %v", c.name, got, c.hosted)
		}
	}
	sip := cases[0].p
	if runBPF(t, loop, sip, unix.ETH_P_IP, unix.PACKET_OUTGOING) != 0 || runBPF(t, loop, sip, unix.ETH_P_IP, unix.PACKET_HOST) == 0 {
		t.Error("loopback filter should keep received and drop outgoing copies")
	}
	if runBPF(t, plain, sip, unix.ETH_P_ARP, unix.PACKET_HOST) != 0 {
		t.Error("non-IP accepted")
	}
	// The largest allowed filter still assembles (jump offsets fit).
	var many []agentapi.CapturePorts
	for i := range maxCaptureRanges {
		many = append(many, agentapi.CapturePorts{From: 5000 + 10*i, To: 5005 + 10*i, Kind: "sip"})
	}
	var hosts []netip.Addr
	for i := range maxCaptureHosts {
		hosts = append(hosts, netip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8, 15: byte(i)}))
	}
	if _, err := captureFilter(many, hosts, true); err != nil {
		t.Fatal(err)
	}
}

// A real capture on the loopback interface (needs root): a SIP challenge
// over UDP and a Diameter MAA over TCP carry keys; the stored pcap must hold
// the messages with the keys removed.
func TestCaptureLoopback(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root for AF_PACKET")
	}
	lo := ""
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagLoopback != 0 {
			lo = i.Name
		}
	}
	if lo == "" {
		t.Skip("no loopback interface")
	}
	captureDir = t.TempDir()
	s := New(slog.New(slog.DiscardHandler), nil)

	// Free ports for the test traffic.
	ul, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer ul.Close()
	tl, _ := net.Listen("tcp4", "127.0.0.1:0")
	defer tl.Close()
	sipPort := ul.LocalAddr().(*net.UDPAddr).Port
	diaPort := tl.Addr().(*net.TCPAddr).Port

	info, err := s.captures.start(agentapi.CaptureStartRequest{
		Interfaces: []string{lo}, DurationSec: 30,
		Ports: []agentapi.CapturePorts{{From: sipPort, To: sipPort, Kind: "sip"}, {From: diaPort, To: diaPort, Kind: "diameter"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ck := "0123456789abcdef0123456789abcdef"
	sipMsg := "SIP/2.0 401 Unauthorized\r\nVia: SIP/2.0/UDP 127.0.0.1:5060;branch=z9hG4bK1\r\nCall-ID: cap-test@127.0.0.1\r\nCSeq: 1 REGISTER\r\n" +
		"WWW-Authenticate: Digest realm=\"ims.example.org\", nonce=\"abc\", algorithm=AKAv1-MD5, ck=\"" + ck + "\", ik=\"" + ck + "\"\r\nContent-Length: 0\r\n\r\n"
	uc, _ := net.DialUDP("udp4", nil, ul.LocalAddr().(*net.UDPAddr))
	_, _ = uc.Write([]byte(sipMsg))
	uc.Close()
	// A Diameter MAA with an Integrity-Key, sent in two TCP writes.
	key := bytes.Repeat([]byte{0xA5}, 16)
	maa := diameterMAA(key)
	go func() {
		c, err := tl.Accept()
		if err == nil {
			_, _ = io.Copy(io.Discard, c)
			c.Close()
		}
	}()
	tc, err := net.Dial("tcp4", tl.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tc.Write(maa[:len(maa)-10])
	time.Sleep(50 * time.Millisecond)
	_, _ = tc.Write(maa[len(maa)-10:])
	time.Sleep(50 * time.Millisecond)
	tc.Close()
	time.Sleep(300 * time.Millisecond)

	rec := httptest.NewRecorder()
	s.handleCaptureStop(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"id":"`+info.ID+`"}`)))
	var fin agentapi.CaptureInfo
	_ = json.Unmarshal(rec.Body.Bytes(), &fin)
	if fin.State != "finished" || fin.Frames < 4 || fin.Masked < 2 {
		t.Fatalf("capture %+v", fin)
	}
	rec = httptest.NewRecorder()
	s.handleCapturePcap(rec, httptest.NewRequest(http.MethodGet, "/?id="+info.ID+"&from=0", nil))
	if rec.Header().Get("X-Capture-Next") == "" {
		t.Fatalf("pcap: %d %s", rec.Code, rec.Body.String())
	}
	data := rec.Body.Bytes()
	if bytes.Contains(data, []byte(ck)) || bytes.Contains(data, key) {
		t.Fatal("a key reached the capture file")
	}
	r, err := wire.NewPcapReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var units []*wire.Unit
	a := wire.NewAssembler(classifierFor(info.Ports), false)
	a.OnUnit = func(u *wire.Unit) { units = append(units, u) }
	for i := int64(0); ; i++ {
		f, err := r.Next()
		if err != nil {
			break
		}
		a.Add(i, &f)
	}
	a.Flush()
	var gotSIP, gotDia bool
	for _, u := range units {
		switch u.Kind {
		case wire.KindSIP:
			m, err := wire.ParseSIP(u.Data)
			gotSIP = err == nil && m.CallID() == "cap-test@127.0.0.1" && strings.Contains(m.Header("WWW-Authenticate"), `ck="********************************"`)
		case wire.KindDiameter:
			m, err := wire.ParseDiameter(u.Data)
			gotDia = err == nil && m.Short == "MAA"
		}
	}
	if !gotSIP || !gotDia {
		t.Errorf("decoded SIP=%v Diameter=%v from %d units", gotSIP, gotDia, len(units))
	}
}

// diameterMAA builds a minimal Cx MAA with one SIP-Auth-Data-Item holding
// an Integrity-Key.
func diameterMAA(ik []byte) []byte {
	avp := func(code uint32, vendor uint32, data []byte) []byte {
		flags := byte(0x40)
		hl := 8
		if vendor != 0 {
			flags |= 0x80
			hl = 12
		}
		b := make([]byte, hl+len(data))
		binary.BigEndian.PutUint32(b[0:4], code)
		b[4] = flags
		l := hl + len(data)
		b[5], b[6], b[7] = byte(l>>16), byte(l>>8), byte(l)
		if vendor != 0 {
			binary.BigEndian.PutUint32(b[8:12], vendor)
		}
		copy(b[hl:], data)
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
		return b
	}
	body := avp(263, 0, []byte("hss.example;1;2"))
	body = append(body, avp(268, 0, []byte{0, 0, 0x07, 0xd1})...)
	body = append(body, avp(612, 10415, avp(626, 10415, ik))...)
	m := make([]byte, 20, 20+len(body))
	m[0] = 1
	l := 20 + len(body)
	m[1], m[2], m[3] = byte(l>>16), byte(l>>8), byte(l)
	m[4] = 0x40
	m[5], m[6], m[7] = 0, 0x01, 0x2f // 303 MAR/MAA
	binary.BigEndian.PutUint32(m[8:12], 16777216)
	return append(m, body...)
}
