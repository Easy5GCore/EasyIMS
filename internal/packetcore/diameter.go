package packetcore

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// A minimal Diameter client for one capabilities exchange (RFC 6733 §5.3):
// enough to learn whether a peer accepts our identity, without keeping a
// connection or sending application messages.

const (
	cmdCER = 257
	cmdDPR = 282

	avpHostIPAddress    = 257
	avpAuthAppID        = 258
	avpVendorSpecificID = 260
	avpOriginHost       = 264
	avpVendorID         = 266
	avpResultCode       = 268
	avpProductName      = 269
	avpSupportedVendor  = 265
	avpOriginRealm      = 296
	avpErrorMessage     = 281
	avpDisconnectCause  = 273

	flagMandatory = 0x40
	flagRequest   = 0x80

	appRx       = 16777236
	vendor3GPP  = 10415
	resultOK    = 2001
	unknownPeer = 3010
)

type avp struct {
	code   uint32
	vendor uint32
	data   []byte
}

func encodeAVP(a avp) []byte {
	hdr := 8
	if a.vendor != 0 {
		hdr = 12
	}
	length := hdr + len(a.data)
	b := make([]byte, (length+3)&^3)
	binary.BigEndian.PutUint32(b[0:4], a.code)
	flags := byte(flagMandatory)
	if a.vendor != 0 {
		flags |= 0x80
	}
	binary.BigEndian.PutUint32(b[4:8], uint32(length))
	b[4] = flags
	if a.vendor != 0 {
		binary.BigEndian.PutUint32(b[8:12], a.vendor)
	}
	copy(b[hdr:], a.data)
	return b
}

func u32(v uint32) []byte { b := make([]byte, 4); binary.BigEndian.PutUint32(b, v); return b }

func address(ip net.IP) []byte {
	if v4 := ip.To4(); v4 != nil {
		return append([]byte{0, 1}, v4...)
	}
	return append([]byte{0, 2}, ip.To16()...)
}

func message(cmd uint32, request bool, avps []avp) []byte {
	var body bytes.Buffer
	for _, a := range avps {
		body.Write(encodeAVP(a))
	}
	b := make([]byte, 20, 20+body.Len())
	b[0] = 1
	l := uint32(20 + body.Len())
	b[1], b[2], b[3] = byte(l>>16), byte(l>>8), byte(l)
	if request {
		b[4] = flagRequest
	}
	b[5], b[6], b[7] = byte(cmd>>16), byte(cmd>>8), byte(cmd)
	var ids [8]byte
	_, _ = rand.Read(ids[:])
	copy(b[12:20], ids[:])
	return append(b, body.Bytes()...)
}

// parseAVPs returns the top-level AVPs of a message body.
func parseAVPs(p []byte) []avp {
	var out []avp
	for len(p) >= 8 {
		code := binary.BigEndian.Uint32(p[0:4])
		flags := p[4]
		l := int(p[5])<<16 | int(p[6])<<8 | int(p[7])
		if l < 8 || l > len(p) {
			break
		}
		hdr := 8
		var vendor uint32
		if flags&0x80 != 0 {
			if l < 12 {
				break
			}
			vendor = binary.BigEndian.Uint32(p[8:12])
			hdr = 12
		}
		out = append(out, avp{code: code, vendor: vendor, data: p[hdr:l]})
		p = p[min((l+3)&^3, len(p)):]
	}
	return out
}

// ProbeResult is the outcome of a capabilities exchange.
type ProbeResult struct {
	Outcome    string `json:"outcome" enum:"accepted,unknown_peer,rejected,refused,timeout,error"`
	ResultCode uint32 `json:"result_code,omitempty" required:"false"`
	PeerHost   string `json:"peer_host,omitempty" required:"false"`
	PeerRealm  string `json:"peer_realm,omitempty" required:"false"`
	Message    string `json:"message"`
}

// ProbeCER connects to addr from local (when set), sends a CER for the Rx
// application as originHost/originRealm, reads the CEA and disconnects
// cleanly with a DPR when it was accepted.
func ProbeCER(ctx context.Context, local, addr, originHost, originRealm string) ProbeResult {
	d := net.Dialer{Timeout: 4 * time.Second}
	var lip net.IP
	if local != "" {
		lip = net.ParseIP(local)
		d.LocalAddr = &net.TCPAddr{IP: lip}
	}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		var ne net.Error
		switch {
		case errors.As(err, &ne) && ne.Timeout():
			return ProbeResult{Outcome: "timeout", Message: "no answer from " + addr + " (filtered, or nothing listening there)"}
		default:
			return ProbeResult{Outcome: "refused", Message: err.Error()}
		}
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if lip == nil {
		lip = conn.LocalAddr().(*net.TCPAddr).IP
	}
	cer := message(cmdCER, true, []avp{
		{code: avpOriginHost, data: []byte(originHost)},
		{code: avpOriginRealm, data: []byte(originRealm)},
		{code: avpHostIPAddress, data: address(lip)},
		{code: avpVendorID, data: u32(vendor3GPP)},
		{code: avpProductName, data: []byte("EasyIMS probe")},
		{code: avpSupportedVendor, data: u32(vendor3GPP)},
		{code: avpAuthAppID, data: u32(appRx)},
		{code: avpVendorSpecificID, data: append(encodeAVP(avp{code: avpVendorID, data: u32(vendor3GPP)}), encodeAVP(avp{code: avpAuthAppID, data: u32(appRx)})...)},
	})
	if _, err := conn.Write(cer); err != nil {
		return ProbeResult{Outcome: "error", Message: err.Error()}
	}
	hdr := make([]byte, 20)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return ProbeResult{Outcome: "timeout", Message: "connected, but no answer to the CER"}
		}
		return ProbeResult{Outcome: "rejected", Message: "the peer closed the connection without answering the CER"}
	}
	l := int(hdr[1])<<16 | int(hdr[2])<<8 | int(hdr[3])
	cmd := uint32(hdr[5])<<16 | uint32(hdr[6])<<8 | uint32(hdr[7])
	if hdr[0] != 1 || l < 20 || l > 1<<20 || cmd != cmdCER || hdr[4]&flagRequest != 0 {
		return ProbeResult{Outcome: "error", Message: "the answer is not a Diameter CEA"}
	}
	body := make([]byte, l-20)
	if _, err := io.ReadFull(conn, body); err != nil {
		return ProbeResult{Outcome: "error", Message: "truncated CEA"}
	}
	r := ProbeResult{}
	var errMsg string
	for _, a := range parseAVPs(body) {
		switch a.code {
		case avpResultCode:
			if len(a.data) == 4 {
				r.ResultCode = binary.BigEndian.Uint32(a.data)
			}
		case avpOriginHost:
			r.PeerHost = string(a.data)
		case avpOriginRealm:
			r.PeerRealm = string(a.data)
		case avpErrorMessage:
			errMsg = string(a.data)
		}
	}
	switch r.ResultCode {
	case resultOK:
		r.Outcome = "accepted"
		r.Message = fmt.Sprintf("%s accepts %s", orUnknown(r.PeerHost), originHost)
		dpr := message(cmdDPR, true, []avp{
			{code: avpOriginHost, data: []byte(originHost)},
			{code: avpOriginRealm, data: []byte(originRealm)},
			{code: avpDisconnectCause, data: u32(0)}, // REBOOTING: don't treat this as a failure
		})
		_, _ = conn.Write(dpr)
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		_, _ = io.ReadFull(conn, hdr)
	case unknownPeer:
		r.Outcome = "unknown_peer"
		r.Message = fmt.Sprintf("%s doesn't know %s (DIAMETER_UNKNOWN_PEER)", orUnknown(r.PeerHost), originHost)
	default:
		r.Outcome = "rejected"
		r.Message = fmt.Sprintf("CEA result code %d", r.ResultCode)
		if errMsg != "" {
			r.Message += ": " + errMsg
		}
	}
	return r
}

func orUnknown(s string) string {
	if s == "" {
		return "the peer"
	}
	return s
}
