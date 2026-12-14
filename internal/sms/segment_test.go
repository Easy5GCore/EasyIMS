package sms

import (
	"strings"
	"testing"
)

func TestPlanFor(t *testing.T) {
	for _, c := range []struct {
		name, text string
		enc        string
		parts, per int
		units, rem int
	}{
		{"empty", "", "gsm7", 0, 160, 0, 160},
		{"one", "Hello", "gsm7", 1, 160, 5, 155},
		{"160", strings.Repeat("a", 160), "gsm7", 1, 160, 160, 0},
		{"161", strings.Repeat("a", 161), "gsm7", 2, 153, 161, 145},
		{"306", strings.Repeat("a", 306), "gsm7", 2, 153, 306, 0},
		{"307", strings.Repeat("a", 307), "gsm7", 3, 153, 307, 152},
		{"euro counts two", strings.Repeat("€", 81), "gsm7", 2, 153, 162, 143},
		{"ucs2 one", "ä€😀", "ucs2", 1, 70, 4, 66},
		{"ucs2 70", strings.Repeat("ж", 70), "ucs2", 1, 70, 70, 0},
		{"ucs2 71", strings.Repeat("ж", 71), "ucs2", 2, 67, 71, 63},
	} {
		p := PlanFor(c.text)
		if p.Encoding != c.enc || p.Parts != c.parts || p.PerPart != c.per || p.Units != c.units || p.Remaining != c.rem {
			t.Errorf("%s: %+v", c.name, p)
		}
	}
}

// An escaped character is never split between two parts.
func TestEncodeGSM7NeverSplitsAnEscape(t *testing.T) {
	text := strings.Repeat("a", 152) + "€" + strings.Repeat("b", 20)
	dc, parts, udhi := Encode(text, 7)
	if dc != 0 || !udhi || len(parts) != 2 {
		t.Fatalf("%d %v %d", dc, udhi, len(parts))
	}
	var back []byte
	for i, p := range parts {
		if p[0] != 5 || p[1] != 0 || p[2] != 3 || p[3] != 7 || p[4] != 2 || p[5] != byte(i+1) {
			t.Fatalf("part %d header %x", i, p[:6])
		}
		back = append(back, unpackAfterUDH(p, 6)...)
	}
	if got := DecodeGSM7Septets(back); got != text {
		t.Fatalf("parts don't reassemble: %q", got)
	}
	first := unpackAfterUDH(parts[0], 6)
	if len(first) != 152 || first[len(first)-1] == 0x1B {
		t.Fatalf("first part has %d septets, ends %x", len(first), first[len(first)-1])
	}
}

// unpackAfterUDH returns the septets of a packed part, dropping padding.
func unpackAfterUDH(p []byte, udhLen int) []byte {
	fill := (7 - (udhLen*8)%7) % 7
	n := (len(p)*8 - udhLen*8 - fill) / 7
	out := UnpackGSM7(p, n, udhLen*8+fill)
	// The octet padding can read as a trailing "@"; the tests' text has none.
	for len(out) > 0 && out[len(out)-1] == 0 {
		out = out[:len(out)-1]
	}
	return out
}

func TestEncodeFlashAndLimit(t *testing.T) {
	if dc, _, _ := EncodeText("hi", 1, true); dc != 0x10 {
		t.Fatalf("flash GSM 7-bit dcs %#x", dc)
	}
	if dc, _, _ := EncodeText("ж", 1, true); dc != 0x18 {
		t.Fatalf("flash UCS-2 dcs %#x", dc)
	}
	if p := PlanFor(strings.Repeat("a", 153*10)); p.Parts != MaxParts {
		t.Fatalf("%+v", p)
	}
	if p := PlanFor(strings.Repeat("a", 153*10+1)); p.Parts != MaxParts+1 {
		t.Fatalf("%+v", p)
	}
}
