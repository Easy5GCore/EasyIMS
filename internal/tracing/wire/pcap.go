// Package wire decodes and masks IMS signalling on the wire: classic pcap
// files, link/IP/UDP/TCP headers, TCP reassembly, HEP (the siptrace
// encapsulation), SIP and Diameter. It has no dependencies outside the
// standard library so both the root agent (which masks captures before they
// are stored) and the API (which decodes them) can use it.
package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

// Link types (https://www.tcpdump.org/linktypes.html).
const (
	LinkNull      = 0
	LinkEthernet  = 1
	LinkRaw       = 101
	LinkLinuxSLL  = 113
	LinkIPv4      = 228
	LinkIPv6      = 229
	LinkLinuxSLL2 = 276
)

// MaxFrame bounds a single captured frame (GSO/GRO super-packets included).
const MaxFrame = 1 << 18

// Frame is one captured link-layer frame.
type Frame struct {
	TS      time.Time
	Link    uint32
	Data    []byte
	OrigLen int
	// Masked is set when masking changed the frame's payload.
	Masked bool
}

const (
	pcapMagicMicro = 0xa1b2c3d4
	pcapMagicNano  = 0xa1b23c4d
)

// PcapReader reads a classic (non-ng) pcap stream.
type PcapReader struct {
	r       io.Reader
	order   binary.ByteOrder
	nano    bool
	Link    uint32
	Snaplen uint32
	hdr     [16]byte
}

// NewPcapReader reads the global header.
func NewPcapReader(r io.Reader) (*PcapReader, error) {
	var gh [24]byte
	if _, err := io.ReadFull(r, gh[:]); err != nil {
		return nil, fmt.Errorf("pcap: short global header: %w", err)
	}
	p := &PcapReader{r: r}
	switch {
	case binary.LittleEndian.Uint32(gh[0:4]) == pcapMagicMicro:
		p.order = binary.LittleEndian
	case binary.LittleEndian.Uint32(gh[0:4]) == pcapMagicNano:
		p.order, p.nano = binary.LittleEndian, true
	case binary.BigEndian.Uint32(gh[0:4]) == pcapMagicMicro:
		p.order = binary.BigEndian
	case binary.BigEndian.Uint32(gh[0:4]) == pcapMagicNano:
		p.order, p.nano = binary.BigEndian, true
	default:
		return nil, errors.New("pcap: not a pcap file (pcapng is not supported)")
	}
	p.Snaplen = p.order.Uint32(gh[16:20])
	p.Link = p.order.Uint32(gh[20:24]) & 0x0fffffff
	return p, nil
}

// Next returns the next frame, or io.EOF.
func (p *PcapReader) Next() (Frame, error) {
	if _, err := io.ReadFull(p.r, p.hdr[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return Frame{}, io.EOF
		}
		return Frame{}, err
	}
	sec := p.order.Uint32(p.hdr[0:4])
	frac := p.order.Uint32(p.hdr[4:8])
	capLen := p.order.Uint32(p.hdr[8:12])
	origLen := p.order.Uint32(p.hdr[12:16])
	if capLen > MaxFrame {
		return Frame{}, fmt.Errorf("pcap: record of %d bytes is too large", capLen)
	}
	data := make([]byte, capLen)
	if _, err := io.ReadFull(p.r, data); err != nil {
		return Frame{}, io.EOF
	}
	ns := int64(frac) * 1000
	if p.nano {
		ns = int64(frac)
	}
	return Frame{TS: time.Unix(int64(sec), ns).UTC(), Link: p.Link, Data: data, OrigLen: int(origLen)}, nil
}

// PcapWriter writes a classic pcap stream with nanosecond timestamps.
type PcapWriter struct {
	w    io.Writer
	link uint32
}

// NewPcapWriter writes the global header.
func NewPcapWriter(w io.Writer, link uint32) (*PcapWriter, error) {
	var gh [24]byte
	binary.LittleEndian.PutUint32(gh[0:4], pcapMagicNano)
	binary.LittleEndian.PutUint16(gh[4:6], 2)
	binary.LittleEndian.PutUint16(gh[6:8], 4)
	binary.LittleEndian.PutUint32(gh[16:20], MaxFrame)
	binary.LittleEndian.PutUint32(gh[20:24], link)
	if _, err := w.Write(gh[:]); err != nil {
		return nil, err
	}
	return &PcapWriter{w: w, link: link}, nil
}

// PcapHeaderLen is the size of the global header.
const PcapHeaderLen = 24

// EncodeRecord returns one pcap record (header and data).
func EncodeRecord(f Frame) []byte {
	b := make([]byte, 16+len(f.Data))
	ts := f.TS
	binary.LittleEndian.PutUint32(b[0:4], uint32(ts.Unix()))
	binary.LittleEndian.PutUint32(b[4:8], uint32(ts.Nanosecond()))
	binary.LittleEndian.PutUint32(b[8:12], uint32(len(f.Data)))
	orig := f.OrigLen
	if orig < len(f.Data) {
		orig = len(f.Data)
	}
	binary.LittleEndian.PutUint32(b[12:16], uint32(orig))
	copy(b[16:], f.Data)
	return b
}

// Write appends one frame.
func (p *PcapWriter) Write(f Frame) error {
	_, err := p.w.Write(EncodeRecord(f))
	return err
}
