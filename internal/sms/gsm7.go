// Package sms is EasyIMS's side of SMS over IMS (ADR-0027): the codecs
// for SMS on the wire (TS 24.011 RP, TS 23.040 TPDU, TS 23.038 GSM 7-bit),
// a client for the built-in SMSC's API and an SMPP ESME for test messages.
package sms

import (
	"strings"
	"unicode/utf16"
)

// gsm7Basic is the GSM 7-bit default alphabet (TS 23.038 6.2.1).
var gsm7Basic = [128]rune{
	'@', '£', '$', '¥', 'è', 'é', 'ù', 'ì', 'ò', 'Ç', '\n', 'Ø', 'ø', '\r', 'Å', 'å',
	'Δ', '_', 'Φ', 'Γ', 'Λ', 'Ω', 'Π', 'Ψ', 'Σ', 'Θ', 'Ξ', 0x1B, 'Æ', 'æ', 'ß', 'É',
	' ', '!', '"', '#', '¤', '%', '&', '\'', '(', ')', '*', '+', ',', '-', '.', '/',
	'0', '1', '2', '3', '4', '5', '6', '7', '8', '9', ':', ';', '<', '=', '>', '?',
	'¡', 'A', 'B', 'C', 'D', 'E', 'F', 'G', 'H', 'I', 'J', 'K', 'L', 'M', 'N', 'O',
	'P', 'Q', 'R', 'S', 'T', 'U', 'V', 'W', 'X', 'Y', 'Z', 'Ä', 'Ö', 'Ñ', 'Ü', '§',
	'¿', 'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'i', 'j', 'k', 'l', 'm', 'n', 'o',
	'p', 'q', 'r', 's', 't', 'u', 'v', 'w', 'x', 'y', 'z', 'ä', 'ö', 'ñ', 'ü', 'à',
}

// gsm7Ext is the extension table reached through the escape 0x1B
// (TS 23.038 6.2.1.1).
var gsm7Ext = map[byte]rune{
	0x0A: '\f', 0x14: '^', 0x28: '{', 0x29: '}', 0x2F: '\\',
	0x3C: '[', 0x3D: '~', 0x3E: ']', 0x40: '|', 0x65: '€',
}

var (
	gsm7Rev    = map[rune]byte{}
	gsm7ExtRev = map[rune]byte{}
)

func init() {
	for i, r := range gsm7Basic {
		if r != 0x1B {
			gsm7Rev[r] = byte(i)
		}
	}
	for b, r := range gsm7Ext {
		gsm7ExtRev[r] = b
	}
}

// GSM7Septets returns text as GSM 7-bit septets, one per byte (unpacked,
// as SMPP carries data_coding 0), and false when a character has no GSM
// 7-bit form (the text then needs UCS-2).
func GSM7Septets(text string) ([]byte, bool) {
	out := make([]byte, 0, len(text))
	for _, r := range text {
		if b, ok := gsm7Rev[r]; ok {
			out = append(out, b)
			continue
		}
		if b, ok := gsm7ExtRev[r]; ok {
			out = append(out, 0x1B, b)
			continue
		}
		return nil, false
	}
	return out, true
}

// DecodeGSM7Septets maps unpacked septets to text.
func DecodeGSM7Septets(septets []byte) string {
	var b strings.Builder
	for i := 0; i < len(septets); i++ {
		c := septets[i] & 0x7F
		if c == 0x1B && i+1 < len(septets) {
			i++
			if r, ok := gsm7Ext[septets[i]&0x7F]; ok {
				b.WriteRune(r)
			} else {
				b.WriteRune(' ')
			}
			continue
		}
		b.WriteRune(gsm7Basic[c])
	}
	return b.String()
}

// UnpackGSM7 unpacks n septets from packed 7-bit data that starts after
// fill padding bits (TS 23.040 9.2.3.24: the bits that align the first
// septet after a user data header).
func UnpackGSM7(packed []byte, n, fill int) []byte {
	out := make([]byte, 0, n)
	for i := 0; i < n; i++ {
		bit := fill + i*7
		idx, off := bit/8, bit%8
		if idx >= len(packed) {
			break
		}
		v := uint16(packed[idx]) >> off
		if off > 1 && idx+1 < len(packed) {
			v |= uint16(packed[idx+1]) << (8 - off)
		}
		out = append(out, byte(v&0x7F))
	}
	return out
}

// UCS2 encodes text as UTF-16BE (TS 23.038 data coding UCS2; characters
// outside the BMP become surrogate pairs, as handsets send them).
func UCS2(text string) []byte {
	u := utf16.Encode([]rune(text))
	out := make([]byte, 0, 2*len(u))
	for _, c := range u {
		out = append(out, byte(c>>8), byte(c))
	}
	return out
}

// DecodeUCS2 decodes UTF-16BE.
func DecodeUCS2(b []byte) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
	}
	return string(utf16.Decode(u))
}
