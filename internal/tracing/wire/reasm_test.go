package wire

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func tcpFrame(src, dst string, seq uint32, flags uint8, payload []byte, at time.Duration) *Frame {
	b := BuildPacket(netip.MustParseAddrPort(src), netip.MustParseAddrPort(dst), ProtoTCP, seq, payload)
	if flags != 0 {
		b[20+13] = flags
	}
	return &Frame{TS: t0.Add(at), Link: LinkRaw, Data: b}
}

// realMessages returns decoded fixture messages by kind, in capture order.
func realMessages(t *testing.T) (diam, sip [][]byte) {
	t.Helper()
	for _, u := range fixtureUnits(t, "icscf_register_cx.pcap") {
		if u.Partial {
			continue
		}
		switch u.Kind {
		case KindDiameter:
			if m, _ := ParseDiameter(u.Data); m != nil && m.Command != 280 {
				diam = append(diam, u.Data)
			}
		case KindSIP:
			sip = append(sip, u.Data)
		}
	}
	return diam, sip
}

type collector struct {
	units []*Unit
	done  map[int64]bool
}

func newCollector(a *Assembler) *collector {
	c := &collector{done: map[int64]bool{}}
	a.OnUnit = func(u *Unit) { c.units = append(c.units, u) }
	a.OnDone = func(i int64) { c.done[i] = true }
	return c
}

func (c *collector) complete() [][]byte {
	var out [][]byte
	for _, u := range c.units {
		if !u.Partial {
			out = append(out, u.Data)
		}
	}
	return out
}

func TestTCPReassemblyOutOfOrderAndRetransmit(t *testing.T) {
	diam, _ := realMessages(t)
	stream := bytes.Join(diam, nil) // UAR UAA UAR UAA MAR MAA back to back
	const isn = 0xfffffff0          // sequence numbers wrap inside the stream
	cuts := []int{0, 100, 107, 400, 401, 900, len(stream)}
	seg := func(i int) (uint32, []byte) { return isn + 1 + uint32(cuts[i]), stream[cuts[i]:cuts[i+1]] }
	a := NewAssembler(testClassifier, false)
	c := newCollector(a)
	idx := int64(0)
	add := func(f *Frame) { a.Add(idx, f); idx++ }
	add(tcpFrame("127.0.0.1:40000", "127.0.1.3:3868", isn, TCPSyn, nil, 0))
	for _, i := range []int{0, 2, 1, 1, 4, 3, 5, 3} { // reordered, with two retransmissions
		s, p := seg(i)
		add(tcpFrame("127.0.0.1:40000", "127.0.1.3:3868", s, TCPAck|TCPPsh, p, time.Duration(idx)*time.Millisecond))
	}
	got := c.complete()
	if len(got) != len(diam) {
		t.Fatalf("%d messages, want %d", len(got), len(diam))
	}
	for i := range diam {
		if !bytes.Equal(got[i], diam[i]) {
			t.Errorf("message %d differs", i)
		}
	}
	for _, u := range c.units {
		if u.Partial {
			t.Errorf("unexpected partial unit of %d bytes", len(u.Data))
		}
		total := 0
		for _, p := range u.Pieces {
			total += p.Len
		}
		if total < len(u.Data) {
			t.Errorf("pieces cover %d of %d bytes", total, len(u.Data))
		}
	}
	a.Flush()
	for i := int64(0); i < idx; i++ {
		if !c.done[i] {
			t.Errorf("frame %d never released", i)
		}
	}
}

func TestTCPReassemblySIPFraming(t *testing.T) {
	_, sip := realMessages(t)
	inv := sipUnits(t, fixtureUnits(t, "pcscf_register_invite.pcap"))
	var invite []byte
	for _, u := range fixtureUnits(t, "pcscf_register_invite.pcap") {
		if u.Kind == KindSIP && bytes.HasPrefix(u.Data, []byte("INVITE ")) {
			invite = u.Data
		}
	}
	if invite == nil || len(inv) == 0 {
		t.Fatal("no INVITE in fixture")
	}
	// keepalive, two messages in one segment, then an INVITE whose SDP body
	// is split across two segments.
	first := append(append(append([]byte("\r\n\r\n"), sip[0]...), sip[1]...), invite[:len(invite)-40]...)
	second := invite[len(invite)-40:]
	a := NewAssembler(testClassifier, false)
	c := newCollector(a)
	a.Add(0, tcpFrame("192.0.2.145:50000", "203.0.113.20:5060", 1000, TCPAck|TCPPsh, first, 0))
	if n := len(c.complete()); n != 2 {
		t.Fatalf("after the first segment: %d messages, want 2 (the INVITE is incomplete)", n)
	}
	a.Add(1, tcpFrame("192.0.2.145:50000", "203.0.113.20:5060", 1000+uint32(len(first)), TCPAck|TCPPsh, second, time.Millisecond))
	got := c.complete()
	if len(got) != 3 || !bytes.Equal(got[0], sip[0]) || !bytes.Equal(got[1], sip[1]) || !bytes.Equal(got[2], invite) {
		t.Fatalf("got %d messages", len(got))
	}
	last := c.units[len(c.units)-1]
	if len(last.Pieces) != 2 || last.Pieces[1].Frame != 1 || last.Pieces[1].Len != 40 {
		t.Errorf("INVITE pieces %+v", last.Pieces)
	}
}

func TestTCPReassemblyMidStreamAndGap(t *testing.T) {
	diam, _ := realMessages(t)
	uar, mar, maa := diam[2], diam[4], diam[5]
	a := NewAssembler(testClassifier, false)
	c := newCollector(a)
	// The capture starts 50 bytes into a UAR: those bytes can't be framed.
	s1 := append(append([]byte{}, uar[50:]...), mar...)
	seq := uint32(5000)
	a.Add(0, tcpFrame("127.0.0.1:40001", "127.0.1.3:3868", seq, TCPAck|TCPPsh, s1, 0))
	seq += uint32(len(s1))
	if len(c.units) != 2 || !c.units[0].Partial || len(c.units[0].Data) != len(uar)-50 || !bytes.Equal(c.units[1].Data, mar) {
		t.Fatalf("mid-stream start: %d units", len(c.units))
	}
	// Then a segment is lost: half a MAA never arrives.
	lostLen := uint32(len(maa) / 2)
	tail := append(append([]byte{}, maa[lostLen:]...), uar...)
	a.Add(1, tcpFrame("127.0.0.1:40001", "127.0.1.3:3868", seq+lostLen, TCPAck|TCPPsh, tail, 10*time.Millisecond))
	if len(c.units) != 2 {
		t.Fatalf("data after a gap was delivered before the gap timed out")
	}
	a.Expire(t0.Add(3 * time.Second))
	if len(c.units) != 4 {
		t.Fatalf("after the gap timed out: %d units, want 4", len(c.units))
	}
	if !c.units[2].Partial || len(c.units[2].Data) != len(maa)-int(lostLen) {
		t.Errorf("the MAA tail should be one partial unit, got %d bytes partial=%v", len(c.units[2].Data), c.units[2].Partial)
	}
	if !bytes.Equal(c.units[3].Data, uar) || c.units[3].Partial {
		t.Errorf("the stream should resynchronise on the next UAR")
	}
}

func fragment(src, dst netip.Addr, id uint16, ipPayload []byte, size int, ts time.Time) []*Frame {
	var out []*Frame
	for off := 0; off < len(ipPayload); off += size {
		end := min(off+size, len(ipPayload))
		b := make([]byte, 20+end-off)
		b[0] = 0x45
		binary.BigEndian.PutUint16(b[2:4], uint16(len(b)))
		binary.BigEndian.PutUint16(b[4:6], id)
		fo := uint16(off / 8)
		if end < len(ipPayload) {
			fo |= 0x2000
		}
		binary.BigEndian.PutUint16(b[6:8], fo)
		b[8], b[9] = 64, ProtoUDP
		s, d := src.As4(), dst.As4()
		copy(b[12:16], s[:])
		copy(b[16:20], d[:])
		copy(b[20:], ipPayload[off:end])
		out = append(out, &Frame{TS: ts, Link: LinkRaw, Data: b})
	}
	return out
}

func TestIPv4FragmentReassembly(t *testing.T) {
	var invite []byte
	for _, u := range fixtureUnits(t, "pcscf_register_invite.pcap") {
		if u.Kind == KindSIP && bytes.HasPrefix(u.Data, []byte("INVITE ")) {
			invite = u.Data
		}
	}
	udp := BuildPacket(netip.MustParseAddrPort("192.0.2.145:5060"), netip.MustParseAddrPort("203.0.113.20:5060"), ProtoUDP, 0, invite)[20:]
	frags := fragment(netip.MustParseAddr("192.0.2.145"), netip.MustParseAddr("203.0.113.20"), 77, udp, 296, t0)
	if len(frags) != 3 {
		t.Fatalf("%d fragments", len(frags))
	}
	a := NewAssembler(testClassifier, false)
	c := newCollector(a)
	for i, j := range []int{2, 0, 1} {
		a.Add(int64(i), frags[j])
	}
	got := c.complete()
	if len(got) != 1 || !bytes.Equal(got[0], invite) {
		t.Fatalf("reassembled %d messages", len(got))
	}
	if u := c.units[0]; u.Src.Port() != 5060 || len(u.Pieces) != 3 {
		t.Errorf("unit %s pieces %d", u.Src, len(u.Pieces))
	}
	for i := int64(0); i < 3; i++ {
		if !c.done[i] {
			t.Errorf("fragment %d not released", i)
		}
	}
}
