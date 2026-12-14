package sms

import (
	"unicode/utf16"
)

// Segmentation of an outgoing text (TS 23.040 9.2.3.24, TS 23.038): GSM
// 7-bit when every character has a GSM form, else UCS-2. One message holds
// 160 septets or 70 UTF-16 units; a longer text goes in concatenated
// parts of 153 septets or 67 units (the 6-byte concatenation header takes
// the rest). An escaped character (euro sign, brackets ...) takes two
// septets and is never split across parts, and neither is a surrogate pair.

// MaxParts is how many concatenated parts one text may take (the
// concatenation header allows 255; operators cap it far lower).
const MaxParts = 10

// Data coding schemes (TS 23.038 4); the flash ones are message class 0.
const (
	dcsGSM7       = 0x00
	dcsUCS2       = 0x08
	dcsGSM7Flash  = 0x10
	dcsUCS2Flash  = 0x18
	septetsSingle = 160
	septetsConcat = 153
	unitsSingle   = 70
	unitsConcat   = 67
)

// TextPlan is how a text goes out.
type TextPlan struct {
	// Encoding is "gsm7" or "ucs2".
	Encoding string `json:"encoding" enum:"gsm7,ucs2"`
	// Parts is the number of messages the text takes.
	Parts int `json:"parts"`
	// Units is the text's length in the encoding: septets (an escaped
	// character counts twice) or UTF-16 units.
	Units int `json:"units"`
	// PerPart is how many units one part holds (160 or 153, 70 or 67).
	PerPart int `json:"per_part"`
	// Remaining is how many units are left in the last part.
	Remaining int `json:"remaining"`
	// Characters is the text's length in characters.
	Characters int `json:"characters"`
}

func analyse(text string) (septets []byte, gsm bool, units []uint16) {
	septets, gsm = GSM7Septets(text)
	if !gsm {
		units = utf16.Encode([]rune(text))
	}
	return
}

// PlanFor says how text would be sent, for the GUI's counter.
func PlanFor(text string) TextPlan {
	septets, gsm, u := analyse(text)
	p := TextPlan{Characters: len([]rune(text)), Encoding: "ucs2"}
	single, concat, n := unitsSingle, unitsConcat, len(u)
	if gsm {
		single, concat, n = septetsSingle, septetsConcat, len(septets)
		p.Encoding = "gsm7"
	}
	p.Units = n
	switch {
	case n == 0:
		p.PerPart, p.Remaining = single, single
	case n <= single:
		p.Parts, p.PerPart, p.Remaining = 1, single, single-n
	default:
		chunks := 0
		last := 0
		if gsm {
			c := chunkSeptets(septets, concat)
			chunks, last = len(c), len(c[len(c)-1])
		} else {
			c := chunkUnits(u, concat)
			chunks, last = len(c), len(c[len(c)-1])
		}
		p.Parts, p.PerPart, p.Remaining = chunks, concat, concat-last
	}
	return p
}

func chunkSeptets(s []byte, n int) [][]byte {
	var out [][]byte
	for len(s) > 0 {
		c := n
		if c > len(s) {
			c = len(s)
		}
		if c < len(s) && s[c-1] == 0x1B { // don't split an escape pair
			c--
		}
		out = append(out, s[:c])
		s = s[c:]
	}
	return out
}

func chunkUnits(u []uint16, n int) [][]uint16 {
	var out [][]uint16
	for len(u) > 0 {
		c := n
		if c > len(u) {
			c = len(u)
		}
		if c < len(u) && utf16.IsSurrogate(rune(u[c-1])) && u[c-1] < 0xDC00 {
			c-- // don't split a surrogate pair
		}
		out = append(out, u[:c])
		u = u[c:]
	}
	return out
}

// packSeptets packs septets after a user data header of len(udh) octets,
// with the fill bits that start the first septet on a septet boundary
// (TS 23.040 9.2.3.24).
func packSeptets(udh, septets []byte) []byte {
	fill := (7 - (len(udh)*8)%7) % 7
	bits := len(udh)*8 + fill + len(septets)*7
	out := make([]byte, (bits+7)/8)
	copy(out, udh)
	pos := len(udh)*8 + fill
	for _, s := range septets {
		i, off := pos/8, pos%8
		out[i] |= s << uint(off)
		if off > 1 && i+1 < len(out) {
			out[i+1] |= s >> uint(8-off)
		}
		pos += 7
	}
	return out
}

// EncodeText chooses the encoding and cuts text into SMPP short_message
// values. A single GSM 7-bit part goes unpacked (data_coding 0, one
// septet per octet, as SMPP peers expect); concatenated GSM 7-bit parts
// carry the header and packed septets; UCS-2 is UTF-16BE. flash asks the
// handset to show the message without storing it (message class 0).
func EncodeText(text string, ref byte, flash bool) (dataCoding byte, parts [][]byte, udhi bool) {
	septets, gsm, u := analyse(text)
	hdr := func(total, seq int) []byte { return []byte{0x05, 0x00, 0x03, ref, byte(total), byte(seq)} }
	if gsm {
		dc := byte(dcsGSM7)
		if flash {
			dc = dcsGSM7Flash
		}
		if len(septets) <= septetsSingle {
			return dc, [][]byte{septets}, false
		}
		chunks := chunkSeptets(septets, septetsConcat)
		for i, c := range chunks {
			parts = append(parts, packSeptets(hdr(len(chunks), i+1), c))
		}
		return dc, parts, true
	}
	dc := byte(dcsUCS2)
	if flash {
		dc = dcsUCS2Flash
	}
	if len(u) <= unitsSingle {
		return dc, [][]byte{UCS2(text)}, false
	}
	chunks := chunkUnits(u, unitsConcat)
	for i, c := range chunks {
		p := hdr(len(chunks), i+1)
		for _, x := range c {
			p = append(p, byte(x>>8), byte(x))
		}
		parts = append(parts, p)
	}
	return dc, parts, true
}

// Encode is EncodeText for a message that is not a flash message.
func Encode(text string, ref byte) (dataCoding byte, parts [][]byte, udhi bool) {
	return EncodeText(text, ref, false)
}
