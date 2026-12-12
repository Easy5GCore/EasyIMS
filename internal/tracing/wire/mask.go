package wire

import (
	"bytes"
	"regexp"

	"github.com/paulmataruso/easyims/internal/sms"
)

// Range is a byte range of a message.
type Range struct{ Off, Len int }

// SIPMaskFill replaces hidden SIP characters; Diameter bytes become zero.
const SIPMaskFill = '*'

// sipSecretRe finds digest and AKA parameters that must not be stored:
// ck=/ik= (the cipher and integrity keys the S-CSCF passes to the P-CSCF in
// the 401's WWW-Authenticate), and the digest response, rspauth and auts.
// Group 2 is a quoted value's content, group 3 an unquoted value.
var sipSecretRe = regexp.MustCompile(`(?i)(?:^|[\s,;:])(ck|ik|response|rspauth|auts)\s*=\s*(?:"([^"\r\n]*)|([^\s,;"\r\n]+))`)

// smsBodyRe finds a Content-Type of SMS over IP (TS 24.341): the body is
// RP and TP, and its user data is the message text.
var smsBodyRe = regexp.MustCompile(`(?im)^(?:content-type|c)[ \t]*:[ \t]*application/vnd\.3gpp\.sms\b`)

// SIPMaskRanges returns the ranges of secret values in a SIP message's
// header section, and the text of an SMS body (the body is otherwise not
// searched).
func SIPMaskRanges(b []byte) []Range {
	end := bytes.Index(b, []byte("\r\n\r\n"))
	if end < 0 {
		end = len(b)
	}
	var out []Range
	if body := end + 4; body < len(b) && smsBodyRe.Match(b[:end]) {
		if from, to, ok := sms.UserData(b[body:]); ok {
			out = append(out, Range{Off: body + from, Len: to - from})
		}
	}
	for _, m := range sipSecretRe.FindAllSubmatchIndex(b[:end], -1) {
		switch {
		case m[4] >= 0:
			if m[5] > m[4] {
				out = append(out, Range{Off: m[4], Len: m[5] - m[4]})
			}
		case m[6] >= 0:
			out = append(out, Range{Off: m[6], Len: m[7] - m[6]})
		}
	}
	return out
}

// ApplyRanges overwrites the ranges of b with fill.
func ApplyRanges(b []byte, rs []Range, fill byte) bool {
	changed := false
	for _, r := range rs {
		for i := r.Off; i < r.Off+r.Len && i < len(b); i++ {
			if i >= 0 && b[i] != fill {
				b[i] = fill
				changed = true
			}
		}
	}
	return changed
}

// MaskSIP returns a copy of a SIP message with secret values replaced
// (lengths are kept, so Content-Length and pcap framing stay valid).
func MaskSIP(b []byte) []byte {
	out := append([]byte(nil), b...)
	ApplyRanges(out, SIPMaskRanges(out), SIPMaskFill)
	return out
}

// MaskDiameter returns a copy of a Diameter message with the data of
// secret AVPs zeroed.
func MaskDiameter(b []byte) []byte {
	out := append([]byte(nil), b...)
	ApplyRanges(out, DiameterMaskRanges(out), 0)
	return out
}

// MaskRanges returns what to hide in one message of the given kind. Bytes
// whose framing is unknown (partial) are hidden entirely.
func MaskRanges(k Kind, b []byte, partial bool) []Range {
	if partial {
		return []Range{{Off: 0, Len: len(b)}}
	}
	switch k {
	case KindSIP:
		return SIPMaskRanges(b)
	case KindDiameter:
		return DiameterMaskRanges(b)
	}
	return []Range{{Off: 0, Len: len(b)}}
}

// fillFor is the fill byte for a kind.
func fillFor(k Kind) byte {
	if k == KindSIP {
		return SIPMaskFill
	}
	return 0
}
