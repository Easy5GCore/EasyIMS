// Package diameter is a small Diameter codec and peer helper (RFC 6733),
// with the base, credit-control (RFC 4006) and 3GPP charging (TS 32.299)
// AVP codes EasyIMS needs. It encodes and decodes messages and AVPs
// (grouped and vendor-specific included), reads and writes messages over
// a stream with length checks, and runs one peer connection: the
// capabilities exchange (CER/CEA), the device watchdog (DWR/DWA) and the
// disconnect (DPR/DPA), with request/answer matching for application
// messages.
//
// It is deliberately minimal: no dictionary validation, no routing, no
// SCTP, no TLS. The client side (send a CER, read the CEA) works on its own
// over any net.Conn, for capability probes.
package diameter

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"time"
)

// AVP flag bits (RFC 6733 §4.1).
const (
	FlagVendor    uint8 = 0x80 // V: a Vendor-ID field is present
	FlagMandatory uint8 = 0x40 // M: the receiver must understand the AVP
	FlagProtected uint8 = 0x20 // P: end-to-end security (unused, kept as is)
)

// Vendor3GPP is the 3GPP vendor identifier (IANA enterprise 10415).
const Vendor3GPP uint32 = 10415

// AVP is one attribute-value pair. Data holds the raw value without
// padding; grouped AVPs hold their encoded children.
type AVP struct {
	Code     uint32
	Flags    uint8
	VendorID uint32
	Data     []byte
}

// headerLen is the AVP header size: 8 bytes, 12 with a Vendor-ID.
func (a AVP) headerLen() int {
	if a.VendorID != 0 || a.Flags&FlagVendor != 0 {
		return 12
	}
	return 8
}

// Len is the AVP length as written in its header (without padding).
func (a AVP) Len() int { return a.headerLen() + len(a.Data) }

// paddedLen is the length on the wire, padded to 4 bytes.
func (a AVP) paddedLen() int { return (a.Len() + 3) &^ 3 }

// Is reports whether the AVP has this code and vendor (0: base).
func (a AVP) Is(code, vendor uint32) bool { return a.Code == code && a.VendorID == vendor }

// V returns a copy of the AVP marked vendor-specific for vendor.
func (a AVP) V(vendor uint32) AVP {
	a.VendorID = vendor
	if vendor != 0 {
		a.Flags |= FlagVendor
	} else {
		a.Flags &^= FlagVendor
	}
	return a
}

// Optional returns a copy of the AVP with the M bit cleared.
func (a AVP) Optional() AVP {
	a.Flags &^= FlagMandatory
	return a
}

// Name is the AVP's name from the built-in table, or "AVP(code[/vendor])".
func (a AVP) Name() string { return AVPName(a.Code, a.VendorID) }

// appendTo appends the encoded AVP, padded, to b.
func (a AVP) appendTo(b []byte) []byte {
	flags := a.Flags
	if a.VendorID != 0 {
		flags |= FlagVendor
	}
	l := a.Len()
	b = binary.BigEndian.AppendUint32(b, a.Code)
	b = append(b, flags, byte(l>>16), byte(l>>8), byte(l))
	if flags&FlagVendor != 0 {
		b = binary.BigEndian.AppendUint32(b, a.VendorID)
	}
	b = append(b, a.Data...)
	for pad := a.paddedLen() - l; pad > 0; pad-- {
		b = append(b, 0)
	}
	return b
}

// Errors returned when decoding AVPs.
var (
	ErrShortAVP     = errors.New("diameter: AVP header truncated")
	ErrAVPLength    = errors.New("diameter: AVP length out of range")
	ErrAVPValueSize = errors.New("diameter: AVP value has the wrong size")
)

// AVPError says which AVP could not be decoded and why.
type AVPError struct {
	Offset int // byte offset of the AVP within the decoded buffer
	Code   uint32
	Err    error
}

func (e *AVPError) Error() string {
	return fmt.Sprintf("diameter: AVP %d at offset %d: %v", e.Code, e.Offset, e.Err)
}

func (e *AVPError) Unwrap() error { return e.Err }

// DecodeAVPs parses a sequence of padded AVPs, as found in a message body
// or a grouped AVP's value. The returned AVPs alias b.
func DecodeAVPs(b []byte) ([]AVP, error) {
	var out []AVP
	off := 0
	for off < len(b) {
		if len(b)-off < 8 {
			return out, &AVPError{Offset: off, Err: ErrShortAVP}
		}
		code := binary.BigEndian.Uint32(b[off:])
		flags := b[off+4]
		l := int(b[off+5])<<16 | int(b[off+6])<<8 | int(b[off+7])
		hdr := 8
		var vendor uint32
		if flags&FlagVendor != 0 {
			hdr = 12
			if len(b)-off < 12 {
				return out, &AVPError{Offset: off, Code: code, Err: ErrShortAVP}
			}
			vendor = binary.BigEndian.Uint32(b[off+8:])
		}
		if l < hdr || l > len(b)-off {
			return out, &AVPError{Offset: off, Code: code, Err: ErrAVPLength}
		}
		out = append(out, AVP{Code: code, Flags: flags, VendorID: vendor, Data: b[off+hdr : off+l]})
		next := off + ((l + 3) &^ 3)
		if next > len(b) {
			// The last AVP's padding may only be missing when nothing follows
			// (lenient towards peers that omit trailing padding in groups).
			next = len(b)
		}
		off = next
	}
	return out, nil
}

// EncodeAVPs encodes AVPs back to back, each padded.
func EncodeAVPs(avps []AVP) []byte {
	n := 0
	for _, a := range avps {
		n += a.paddedLen()
	}
	b := make([]byte, 0, n)
	for _, a := range avps {
		b = a.appendTo(b)
	}
	return b
}

// Constructors. All set the M bit; use .Optional() to clear it and
// .V(vendor) to make the AVP vendor-specific.

// Unsigned32 builds an Unsigned32 (or Enumerated) AVP.
func Unsigned32(code, v uint32) AVP {
	return AVP{Code: code, Flags: FlagMandatory, Data: binary.BigEndian.AppendUint32(nil, v)}
}

// Enumerated builds an Enumerated AVP (encoded as Integer32).
func Enumerated(code uint32, v int32) AVP { return Integer32(code, v) }

// Integer32 builds an Integer32 AVP.
func Integer32(code uint32, v int32) AVP { return Unsigned32(code, uint32(v)) }

// Unsigned64 builds an Unsigned64 AVP.
func Unsigned64(code uint32, v uint64) AVP {
	return AVP{Code: code, Flags: FlagMandatory, Data: binary.BigEndian.AppendUint64(nil, v)}
}

// Integer64 builds an Integer64 AVP.
func Integer64(code uint32, v int64) AVP { return Unsigned64(code, uint64(v)) }

// UTF8String builds a UTF8String (or DiameterIdentity, DiameterURI) AVP.
func UTF8String(code uint32, s string) AVP {
	return AVP{Code: code, Flags: FlagMandatory, Data: []byte(s)}
}

// OctetString builds an OctetString AVP (the bytes are copied).
func OctetString(code uint32, b []byte) AVP {
	return AVP{Code: code, Flags: FlagMandatory, Data: append([]byte(nil), b...)}
}

// Address families used by the Address type (IANA address family numbers).
const (
	AddressIPv4 uint16 = 1
	AddressIPv6 uint16 = 2
	AddressE164 uint16 = 8
)

// Address builds an Address AVP for an IPv4 or IPv6 address.
func Address(code uint32, ip netip.Addr) AVP {
	ip = ip.Unmap()
	var b []byte
	if ip.Is4() {
		b = binary.BigEndian.AppendUint16(b, AddressIPv4)
		a := ip.As4()
		b = append(b, a[:]...)
	} else {
		b = binary.BigEndian.AppendUint16(b, AddressIPv6)
		a := ip.As16()
		b = append(b, a[:]...)
	}
	return AVP{Code: code, Flags: FlagMandatory, Data: b}
}

// AddressE164Value builds an Address AVP holding an E.164 number (family 8).
func AddressE164Value(code uint32, digits string) AVP {
	b := binary.BigEndian.AppendUint16(nil, AddressE164)
	return AVP{Code: code, Flags: FlagMandatory, Data: append(b, digits...)}
}

// ntpOffset is the offset between the NTP era-0 epoch (1900) and Unix time.
const ntpOffset = 2208988800

// Time builds a Time AVP (seconds since 1900, RFC 6733 §4.3.1, with the
// RFC 4330 rollover so times after February 2036 still encode).
func Time(code uint32, t time.Time) AVP {
	v := uint32(uint64(t.Unix()+ntpOffset) & 0xffffffff)
	return AVP{Code: code, Flags: FlagMandatory, Data: binary.BigEndian.AppendUint32(nil, v)}
}

// Group builds a Grouped AVP from its children.
func Group(code uint32, children ...AVP) AVP {
	return AVP{Code: code, Flags: FlagMandatory, Data: EncodeAVPs(children)}
}

// Getters.

// Unsigned32 reads an Unsigned32 or Enumerated value.
func (a AVP) Unsigned32() (uint32, error) {
	if len(a.Data) != 4 {
		return 0, ErrAVPValueSize
	}
	return binary.BigEndian.Uint32(a.Data), nil
}

// Integer32 reads an Integer32 value.
func (a AVP) Integer32() (int32, error) {
	v, err := a.Unsigned32()
	return int32(v), err
}

// Unsigned64 reads an Unsigned64 value. A 4-byte value is accepted too,
// for peers that send counters as Unsigned32.
func (a AVP) Unsigned64() (uint64, error) {
	switch len(a.Data) {
	case 8:
		return binary.BigEndian.Uint64(a.Data), nil
	case 4:
		return uint64(binary.BigEndian.Uint32(a.Data)), nil
	}
	return 0, ErrAVPValueSize
}

// Integer64 reads an Integer64 value.
func (a AVP) Integer64() (int64, error) {
	v, err := a.Unsigned64()
	return int64(v), err
}

// String returns the value as a string (UTF8String, DiameterIdentity, ...).
func (a AVP) String() string { return string(a.Data) }

// Address reads an IPv4 or IPv6 Address value.
func (a AVP) Address() (netip.Addr, error) {
	if len(a.Data) < 2 {
		return netip.Addr{}, ErrAVPValueSize
	}
	fam := binary.BigEndian.Uint16(a.Data)
	switch {
	case fam == AddressIPv4 && len(a.Data) == 6:
		return netip.AddrFrom4([4]byte(a.Data[2:6])), nil
	case fam == AddressIPv6 && len(a.Data) == 18:
		return netip.AddrFrom16([16]byte(a.Data[2:18])), nil
	}
	return netip.Addr{}, fmt.Errorf("diameter: address family %d with %d bytes: %w", fam, len(a.Data)-2, ErrAVPValueSize)
}

// AddressString renders any Address value: an IP address, or the digits of
// an E.164 (family 8) address. Unknown families come back as hex.
func (a AVP) AddressString() string {
	if ip, err := a.Address(); err == nil {
		return ip.String()
	}
	if len(a.Data) >= 2 && binary.BigEndian.Uint16(a.Data) == AddressE164 {
		return string(a.Data[2:])
	}
	return fmt.Sprintf("%x", a.Data)
}

// Time reads a Time value.
func (a AVP) Time() (time.Time, error) {
	v, err := a.Unsigned32()
	if err != nil {
		return time.Time{}, err
	}
	secs := int64(v) - ntpOffset
	if v&0x80000000 == 0 {
		// RFC 4330 §3: with the top bit clear the time is in era 1
		// (from 2036-02-07T06:28:16Z).
		secs += 1 << 32
	}
	return time.Unix(secs, 0).UTC(), nil
}

// Grouped decodes a Grouped AVP's children.
func (a AVP) Grouped() ([]AVP, error) { return DecodeAVPs(a.Data) }

// Find returns the first AVP with this code and vendor in avps.
func Find(avps []AVP, code, vendor uint32) (AVP, bool) {
	for _, a := range avps {
		if a.Is(code, vendor) {
			return a, true
		}
	}
	return AVP{}, false
}

// FindAll returns every AVP with this code and vendor in avps.
func FindAll(avps []AVP, code, vendor uint32) []AVP {
	var out []AVP
	for _, a := range avps {
		if a.Is(code, vendor) {
			out = append(out, a)
		}
	}
	return out
}
