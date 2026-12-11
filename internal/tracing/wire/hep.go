package wire

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"time"
)

// HEP is one HEP (Homer Encapsulation Protocol) packet: a captured message
// plus where and when it was seen. Kamailio's siptrace module sends HEPv3
// when hep_version is 3; versions 1 and 2 (its default is 1) are decoded too.
type HEP struct {
	Version       int
	Family        uint8 // 2 (IPv4) or 10 (IPv6)
	IPProto       uint8 // 17 UDP, 6 TCP (also TLS/WS), 132 SCTP
	Src, Dst      netip.AddrPort
	TS            time.Time // zero for HEPv1, which carries no time
	CaptureID     uint32
	ProtoType     uint8 // 1 = SIP
	AuthKey       string
	CorrelationID string
	NodeName      string
	Payload       []byte
}

// HEPv3 chunk types (vendor 0).
const (
	hepFamily      = 0x0001
	hepIPProto     = 0x0002
	hepSrcIP4      = 0x0003
	hepDstIP4      = 0x0004
	hepSrcIP6      = 0x0005
	hepDstIP6      = 0x0006
	hepSrcPort     = 0x0007
	hepDstPort     = 0x0008
	hepTSSec       = 0x0009
	hepTSUsec      = 0x000a
	hepProtoType   = 0x000b
	hepCaptureID   = 0x000c
	hepAuthKey     = 0x000e
	hepPayload     = 0x000f
	hepCompressed  = 0x0010
	hepCorrelation = 0x0011
	hepNodeName    = 0x0013
)

// HEPProtoSIP is the HEP protocol type of SIP payloads.
const HEPProtoSIP = 1

const maxHEPPayload = 1 << 20

// ParseHEP decodes a HEP datagram.
func ParseHEP(b []byte) (*HEP, error) {
	if len(b) >= 4 && string(b[:4]) == "HEP3" {
		return parseHEP3(b)
	}
	if len(b) >= 1 && (b[0] == 1 || b[0] == 2) {
		return parseHEP12(b)
	}
	return nil, errors.New("hep: not a HEP packet")
}

func parseHEP3(b []byte) (*HEP, error) {
	if len(b) < 6 {
		return nil, errors.New("hep3: short header")
	}
	total := int(binary.BigEndian.Uint16(b[4:6]))
	if total < 6 || total > len(b) {
		return nil, fmt.Errorf("hep3: length %d doesn't match the datagram (%d bytes)", total, len(b))
	}
	h := &HEP{Version: 3, ProtoType: HEPProtoSIP}
	var src4, dst4, src6, dst6 netip.Addr
	var sport, dport uint16
	var sec, usec uint32
	haveTS := false
	for off := 6; off < total; {
		if off+6 > total {
			return nil, errors.New("hep3: truncated chunk header")
		}
		vendor := binary.BigEndian.Uint16(b[off : off+2])
		typ := binary.BigEndian.Uint16(b[off+2 : off+4])
		clen := int(binary.BigEndian.Uint16(b[off+4 : off+6]))
		if clen < 6 || off+clen > total {
			return nil, fmt.Errorf("hep3: chunk %d has a bad length %d", typ, clen)
		}
		v := b[off+6 : off+clen]
		off += clen
		if vendor != 0 {
			continue
		}
		switch typ {
		case hepFamily:
			if len(v) >= 1 {
				h.Family = v[0]
			}
		case hepIPProto:
			if len(v) >= 1 {
				h.IPProto = v[0]
			}
		case hepSrcIP4:
			if len(v) == 4 {
				src4 = netip.AddrFrom4([4]byte(v))
			}
		case hepDstIP4:
			if len(v) == 4 {
				dst4 = netip.AddrFrom4([4]byte(v))
			}
		case hepSrcIP6:
			if len(v) == 16 {
				src6 = netip.AddrFrom16([16]byte(v))
			}
		case hepDstIP6:
			if len(v) == 16 {
				dst6 = netip.AddrFrom16([16]byte(v))
			}
		case hepSrcPort:
			if len(v) == 2 {
				sport = binary.BigEndian.Uint16(v)
			}
		case hepDstPort:
			if len(v) == 2 {
				dport = binary.BigEndian.Uint16(v)
			}
		case hepTSSec:
			if len(v) == 4 {
				sec, haveTS = binary.BigEndian.Uint32(v), true
			}
		case hepTSUsec:
			if len(v) == 4 {
				usec = binary.BigEndian.Uint32(v)
			}
		case hepProtoType:
			if len(v) >= 1 {
				h.ProtoType = v[0]
			}
		case hepCaptureID:
			switch len(v) {
			case 4:
				h.CaptureID = binary.BigEndian.Uint32(v)
			case 2:
				h.CaptureID = uint32(binary.BigEndian.Uint16(v))
			}
		case hepAuthKey:
			h.AuthKey = string(v)
		case hepPayload:
			h.Payload = append([]byte(nil), v...)
		case hepCompressed:
			zr, err := gzip.NewReader(bytes.NewReader(v))
			if err != nil {
				return nil, fmt.Errorf("hep3: compressed payload: %w", err)
			}
			p, err := io.ReadAll(io.LimitReader(zr, maxHEPPayload))
			if err != nil {
				return nil, fmt.Errorf("hep3: compressed payload: %w", err)
			}
			h.Payload = p
		case hepCorrelation:
			h.CorrelationID = string(v)
		case hepNodeName:
			h.NodeName = string(v)
		}
	}
	if src6.IsValid() || h.Family == 10 {
		h.Src, h.Dst = netip.AddrPortFrom(src6, sport), netip.AddrPortFrom(dst6, dport)
	} else {
		h.Src, h.Dst = netip.AddrPortFrom(src4, sport), netip.AddrPortFrom(dst4, dport)
	}
	if haveTS {
		h.TS = time.Unix(int64(sec), int64(usec)*1000).UTC()
	}
	if h.Payload == nil {
		return nil, errors.New("hep3: no payload chunk")
	}
	return h, nil
}

// parseHEP12 decodes the older fixed-layout HEP: an 8-byte header
// (version, header length, family, protocol, ports), the addresses, and
// for version 2 a timestamp and capture id in host (little-endian) order.
func parseHEP12(b []byte) (*HEP, error) {
	if len(b) < 8 {
		return nil, errors.New("hep: short header")
	}
	h := &HEP{Version: int(b[0]), Family: b[2], IPProto: b[3], ProtoType: HEPProtoSIP}
	sport := binary.BigEndian.Uint16(b[4:6])
	dport := binary.BigEndian.Uint16(b[6:8])
	off := 8
	switch h.Family {
	case 2:
		if len(b) < off+8 {
			return nil, errors.New("hep: short IPv4 header")
		}
		h.Src = netip.AddrPortFrom(netip.AddrFrom4([4]byte(b[off:off+4])), sport)
		h.Dst = netip.AddrPortFrom(netip.AddrFrom4([4]byte(b[off+4:off+8])), dport)
		off += 8
	case 10:
		if len(b) < off+32 {
			return nil, errors.New("hep: short IPv6 header")
		}
		h.Src = netip.AddrPortFrom(netip.AddrFrom16([16]byte(b[off:off+16])), sport)
		h.Dst = netip.AddrPortFrom(netip.AddrFrom16([16]byte(b[off+16:off+32])), dport)
		off += 32
	default:
		return nil, fmt.Errorf("hep: unknown address family %d", h.Family)
	}
	if h.Version == 2 {
		// struct hep_timehdr { uint32 tv_sec; uint32 tv_usec; uint16 captid; } (+2 padding)
		if len(b) < off+10 {
			return nil, errors.New("hep2: short time header")
		}
		sec := binary.LittleEndian.Uint32(b[off : off+4])
		usec := binary.LittleEndian.Uint32(b[off+4 : off+8])
		h.CaptureID = uint32(binary.LittleEndian.Uint16(b[off+8 : off+10]))
		h.TS = time.Unix(int64(sec), int64(usec)*1000).UTC()
		off += 10
		if len(b) >= off+2 && b[off] == 0 && b[off+1] == 0 {
			off += 2
		}
	}
	if off > len(b) {
		return nil, errors.New("hep: no payload")
	}
	h.Payload = append([]byte(nil), b[off:]...)
	return h, nil
}

// EncodeHEP3 builds a HEPv3 packet. It is the inverse of ParseHEP and is
// used for forwarding and tests.
func EncodeHEP3(h *HEP) []byte {
	var buf bytes.Buffer
	buf.WriteString("HEP3")
	buf.Write([]byte{0, 0})
	chunk := func(typ uint16, v []byte) {
		var hd [6]byte
		binary.BigEndian.PutUint16(hd[2:4], typ)
		binary.BigEndian.PutUint16(hd[4:6], uint16(6+len(v)))
		buf.Write(hd[:])
		buf.Write(v)
	}
	u16 := func(v uint16) []byte { b := make([]byte, 2); binary.BigEndian.PutUint16(b, v); return b }
	u32 := func(v uint32) []byte { b := make([]byte, 4); binary.BigEndian.PutUint32(b, v); return b }
	if h.Src.Addr().Is4() {
		chunk(hepFamily, []byte{2})
	} else {
		chunk(hepFamily, []byte{10})
	}
	chunk(hepIPProto, []byte{h.IPProto})
	if h.Src.Addr().Is4() {
		s, d := h.Src.Addr().As4(), h.Dst.Addr().As4()
		chunk(hepSrcIP4, s[:])
		chunk(hepDstIP4, d[:])
	} else {
		s, d := h.Src.Addr().As16(), h.Dst.Addr().As16()
		chunk(hepSrcIP6, s[:])
		chunk(hepDstIP6, d[:])
	}
	chunk(hepSrcPort, u16(h.Src.Port()))
	chunk(hepDstPort, u16(h.Dst.Port()))
	chunk(hepTSSec, u32(uint32(h.TS.Unix())))
	chunk(hepTSUsec, u32(uint32(h.TS.Nanosecond()/1000)))
	chunk(hepProtoType, []byte{h.ProtoType})
	chunk(hepCaptureID, u32(h.CaptureID))
	if h.AuthKey != "" {
		chunk(hepAuthKey, []byte(h.AuthKey))
	}
	if h.CorrelationID != "" {
		chunk(hepCorrelation, []byte(h.CorrelationID))
	}
	chunk(hepPayload, h.Payload)
	out := buf.Bytes()
	binary.BigEndian.PutUint16(out[4:6], uint16(len(out)))
	return out
}
