package wire

import (
	"encoding/binary"
	"errors"
	"net/netip"
)

// IP protocol numbers.
const (
	ProtoTCP = 6
	ProtoUDP = 17
)

// Linux packet types (SLL headers).
const (
	PacketHost     = 0
	PacketOutgoing = 4
)

// TCP flags.
const (
	TCPFin = 0x01
	TCPSyn = 0x02
	TCPRst = 0x04
	TCPPsh = 0x08
	TCPAck = 0x10
)

// Packet is a decoded frame: where its headers and payload are.
type Packet struct {
	PktType  int // SLL packet type, -1 when the link layer has none
	L3       int // offset of the IP header in the frame
	L4       int // offset of the UDP/TCP header (or of the fragment data)
	Payload  int // offset of the transport payload
	PayLen   int // payload length
	IPv6     bool
	Src, Dst netip.Addr
	Proto    uint8
	SrcPort  uint16
	DstPort  uint16
	Seq      uint32 // TCP
	Flags    uint8  // TCP
	// Fragment is set for an IP fragment; L4 headers are only decoded
	// in the first fragment (FragOff 0).
	Fragment  bool
	FragID    uint32
	FragOff   int
	MoreFrags bool
}

// SrcAddr is the source address and port.
func (p Packet) SrcAddr() netip.AddrPort { return netip.AddrPortFrom(p.Src, p.SrcPort) }

// DstAddr is the destination address and port.
func (p Packet) DstAddr() netip.AddrPort { return netip.AddrPortFrom(p.Dst, p.DstPort) }

var errNotIP = errors.New("not an IP packet")

// Decode locates the IP and transport headers of a frame.
func Decode(f *Frame) (Packet, error) {
	d := f.Data
	p := Packet{PktType: -1}
	var etype uint16
	off := 0
	switch f.Link {
	case LinkEthernet:
		if len(d) < 14 {
			return p, errNotIP
		}
		etype = binary.BigEndian.Uint16(d[12:14])
		off = 14
		for (etype == 0x8100 || etype == 0x88a8) && len(d) >= off+4 {
			etype = binary.BigEndian.Uint16(d[off+2 : off+4])
			off += 4
		}
	case LinkLinuxSLL:
		if len(d) < 16 {
			return p, errNotIP
		}
		p.PktType = int(binary.BigEndian.Uint16(d[0:2]))
		etype = binary.BigEndian.Uint16(d[14:16])
		off = 16
	case LinkLinuxSLL2:
		if len(d) < 20 {
			return p, errNotIP
		}
		etype = binary.BigEndian.Uint16(d[0:2])
		p.PktType = int(d[10])
		off = 20
	case LinkRaw, LinkIPv4, LinkIPv6:
		if len(d) < 1 {
			return p, errNotIP
		}
		switch d[0] >> 4 {
		case 4:
			etype = 0x0800
		case 6:
			etype = 0x86dd
		}
	case LinkNull:
		if len(d) < 4 {
			return p, errNotIP
		}
		fam := binary.LittleEndian.Uint32(d[0:4])
		if fam > 0xffff {
			fam = binary.BigEndian.Uint32(d[0:4])
		}
		switch fam {
		case 2:
			etype = 0x0800
		case 24, 28, 30:
			etype = 0x86dd
		}
		off = 4
	default:
		return p, errNotIP
	}
	p.L3 = off
	switch etype {
	case 0x0800:
		return decodeIPv4(d, p)
	case 0x86dd:
		return decodeIPv6(d, p)
	}
	return p, errNotIP
}

func decodeIPv4(d []byte, p Packet) (Packet, error) {
	ip := d[p.L3:]
	if len(ip) < 20 || ip[0]>>4 != 4 {
		return p, errNotIP
	}
	ihl := int(ip[0]&0x0f) * 4
	if ihl < 20 || len(ip) < ihl {
		return p, errNotIP
	}
	total := int(binary.BigEndian.Uint16(ip[2:4]))
	if total == 0 || total > len(ip) { // TSO/GRO super-packets, or truncated
		total = len(ip)
	}
	p.Proto = ip[9]
	p.Src = netip.AddrFrom4([4]byte(ip[12:16]))
	p.Dst = netip.AddrFrom4([4]byte(ip[16:20]))
	frag := binary.BigEndian.Uint16(ip[6:8])
	p.FragOff = int(frag&0x1fff) * 8
	p.MoreFrags = frag&0x2000 != 0
	if p.FragOff != 0 || p.MoreFrags {
		p.Fragment = true
		p.FragID = uint32(binary.BigEndian.Uint16(ip[4:6]))
	}
	p.L4 = p.L3 + ihl
	end := p.L3 + total
	return decodeL4(d, p, end)
}

func decodeIPv6(d []byte, p Packet) (Packet, error) {
	ip := d[p.L3:]
	if len(ip) < 40 || ip[0]>>4 != 6 {
		return p, errNotIP
	}
	p.IPv6 = true
	plen := int(binary.BigEndian.Uint16(ip[4:6]))
	end := p.L3 + 40 + plen
	if plen == 0 || end > len(d) {
		end = len(d)
	}
	p.Src = netip.AddrFrom16([16]byte(ip[8:24]))
	p.Dst = netip.AddrFrom16([16]byte(ip[24:40]))
	next := ip[6]
	off := p.L3 + 40
	for i := 0; i < 8; i++ {
		switch next {
		case 0, 43, 60: // hop-by-hop, routing, destination options
			if off+8 > end {
				return p, errNotIP
			}
			n := d[off]
			off += (int(d[off+1]) + 1) * 8
			next = n
			continue
		case 44: // fragment
			if off+8 > end {
				return p, errNotIP
			}
			n := d[off]
			fo := binary.BigEndian.Uint16(d[off+2 : off+4])
			p.FragOff = int(fo>>3) * 8
			p.MoreFrags = fo&1 != 0
			p.Fragment = true
			p.FragID = binary.BigEndian.Uint32(d[off+4 : off+8])
			off += 8
			next = n
			continue
		}
		break
	}
	p.Proto = next
	p.L4 = off
	return decodeL4(d, p, end)
}

func decodeL4(d []byte, p Packet, end int) (Packet, error) {
	if end > len(d) {
		end = len(d)
	}
	if p.L4 > end {
		return p, errNotIP
	}
	if p.Fragment && p.FragOff > 0 {
		// No transport header in this fragment.
		p.Payload, p.PayLen = p.L4, end-p.L4
		return p, nil
	}
	l4 := d[p.L4:end]
	switch p.Proto {
	case ProtoUDP:
		if len(l4) < 8 {
			return p, errNotIP
		}
		p.SrcPort = binary.BigEndian.Uint16(l4[0:2])
		p.DstPort = binary.BigEndian.Uint16(l4[2:4])
		p.Payload = p.L4 + 8
		ulen := int(binary.BigEndian.Uint16(l4[4:6]))
		p.PayLen = len(l4) - 8
		if !p.Fragment && ulen >= 8 && ulen-8 < p.PayLen {
			p.PayLen = ulen - 8
		}
	case ProtoTCP:
		if len(l4) < 20 {
			return p, errNotIP
		}
		p.SrcPort = binary.BigEndian.Uint16(l4[0:2])
		p.DstPort = binary.BigEndian.Uint16(l4[2:4])
		p.Seq = binary.BigEndian.Uint32(l4[4:8])
		p.Flags = l4[13]
		hl := int(l4[12]>>4) * 4
		if hl < 20 || hl > len(l4) {
			return p, errNotIP
		}
		p.Payload = p.L4 + hl
		p.PayLen = len(l4) - hl
	default:
		p.Payload, p.PayLen = p.L4, len(l4)
	}
	return p, nil
}

// checksum is the Internet checksum (RFC 1071) of b added to sum.
func checksum(sum uint32, b []byte) uint32 {
	for len(b) >= 2 {
		sum += uint32(binary.BigEndian.Uint16(b))
		b = b[2:]
	}
	if len(b) == 1 {
		sum += uint32(b[0]) << 8
	}
	return sum
}

func fold(sum uint32) uint16 {
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + sum>>16
	}
	return ^uint16(sum)
}

func pseudoHeader(p Packet, l4len int) uint32 {
	var sum uint32
	if p.IPv6 {
		s, t := p.Src.As16(), p.Dst.As16()
		sum = checksum(sum, s[:])
		sum = checksum(sum, t[:])
		sum += uint32(l4len>>16) + uint32(l4len&0xffff)
		sum += uint32(p.Proto)
	} else {
		s, t := p.Src.As4(), p.Dst.As4()
		sum = checksum(sum, s[:])
		sum = checksum(sum, t[:])
		sum += uint32(l4len)
		sum += uint32(p.Proto)
	}
	return sum
}

// FixChecksums recomputes the transport checksum after the payload was
// changed. For a fragmented IPv4 UDP datagram the checksum is cleared
// (allowed for IPv4); other fragments are left as they are.
func FixChecksums(f *Frame) {
	p, err := Decode(f)
	if err != nil {
		return
	}
	d := f.Data
	if p.Fragment {
		if p.FragOff == 0 && p.Proto == ProtoUDP && !p.IPv6 && p.L4+8 <= len(d) {
			d[p.L4+6], d[p.L4+7] = 0, 0
		}
		return
	}
	end := p.Payload + p.PayLen
	if end > len(d) || p.L4 >= end {
		return
	}
	l4 := d[p.L4:end]
	switch p.Proto {
	case ProtoUDP:
		l4[6], l4[7] = 0, 0
		c := fold(checksum(pseudoHeader(p, len(l4)), l4))
		if c == 0 {
			c = 0xffff
		}
		binary.BigEndian.PutUint16(l4[6:8], c)
	case ProtoTCP:
		l4[16], l4[17] = 0, 0
		binary.BigEndian.PutUint16(l4[16:18], fold(checksum(pseudoHeader(p, len(l4)), l4)))
	}
}

// FixIPv4Header recomputes an IPv4 header checksum (after rewriting addresses).
func FixIPv4Header(f *Frame) {
	p, err := Decode(f)
	if err != nil || p.IPv6 {
		return
	}
	ip := f.Data[p.L3:]
	ihl := int(ip[0]&0x0f) * 4
	ip[10], ip[11] = 0, 0
	binary.BigEndian.PutUint16(ip[10:12], fold(checksum(0, ip[:ihl])))
}

// BuildPacket synthesizes a LinkRaw frame (IPv4 or IPv6, UDP or TCP) that
// carries payload from src to dst. It is used to export messages that were
// received as HEP, which carries no packet headers. TCP segments get the
// given sequence number and PSH|ACK.
func BuildPacket(src, dst netip.AddrPort, proto uint8, seq uint32, payload []byte) []byte {
	l4len := 8
	if proto == ProtoTCP {
		l4len = 20
	}
	v6 := src.Addr().Is6() && !src.Addr().Is4In6() || dst.Addr().Is6() && !dst.Addr().Is4In6()
	iplen := 20
	if v6 {
		iplen = 40
	}
	b := make([]byte, iplen+l4len+len(payload))
	if v6 {
		b[0] = 0x60
		binary.BigEndian.PutUint16(b[4:6], uint16(l4len+len(payload)))
		b[6] = proto
		b[7] = 64
		s, d := src.Addr().As16(), dst.Addr().As16()
		copy(b[8:24], s[:])
		copy(b[24:40], d[:])
	} else {
		b[0] = 0x45
		binary.BigEndian.PutUint16(b[2:4], uint16(len(b)))
		b[6] = 0x40 // don't fragment
		b[8] = 64
		b[9] = proto
		s, d := src.Addr().Unmap().As4(), dst.Addr().Unmap().As4()
		copy(b[12:16], s[:])
		copy(b[16:20], d[:])
		binary.BigEndian.PutUint16(b[10:12], fold(checksum(0, b[:20])))
	}
	l4 := b[iplen:]
	binary.BigEndian.PutUint16(l4[0:2], src.Port())
	binary.BigEndian.PutUint16(l4[2:4], dst.Port())
	if proto == ProtoTCP {
		binary.BigEndian.PutUint32(l4[4:8], seq)
		binary.BigEndian.PutUint32(l4[8:12], 1)
		l4[12] = 5 << 4
		l4[13] = TCPPsh | TCPAck
		binary.BigEndian.PutUint16(l4[14:16], 65535)
	} else {
		binary.BigEndian.PutUint16(l4[4:6], uint16(8+len(payload)))
	}
	copy(l4[l4len:], payload)
	f := Frame{Link: LinkRaw, Data: b}
	FixChecksums(&f)
	return b
}
