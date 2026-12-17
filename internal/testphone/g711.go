package testphone

import "math"

// G.711 (ITU-T G.711) for phones and clients that answer with PCMA or PCMU
// (some Wi-Fi calling and SIP clients): the same beep as the AMR tone, made
// here at 8 kHz.

// toneSample is the tone at time t (seconds into its one-second loop): a
// 1 kHz beep from 0.10 s to 0.50 s at -12 dBFS with 10 ms fades.
func toneSample(t float64) float64 {
	const on0, on1, fade = 0.10, 0.50, 0.01
	if t < on0 || t >= on1 {
		return 0
	}
	g := math.Min(1, math.Min((t-on0)/fade, (on1-t)/fade))
	return 0.25 * 32767 * g * math.Sin(2*math.Pi*1000*t)
}

// linearToALaw encodes one 16-bit sample (G.711 A-law, even bits inverted).
func linearToALaw(s int16) byte {
	v := int(s) >> 3 // 13-bit
	mask := byte(0xd5)
	if v < 0 {
		mask = 0x55
		v = -v - 1
	}
	seg := 0
	for end := 0x1f; seg < 8 && v > end; end = end<<1 | 1 {
		seg++
	}
	if seg >= 8 {
		return 0x7f ^ mask
	}
	var a byte
	if seg < 2 {
		a = byte(v >> 1 & 0x0f)
	} else {
		a = byte(v >> uint(seg) & 0x0f)
	}
	return (byte(seg)<<4 | a) ^ mask
}

// linearToULaw encodes one 16-bit sample (G.711 mu-law).
func linearToULaw(s int16) byte {
	const bias, clip = 0x84, 32635
	v := int(s)
	sign := byte(0)
	if v < 0 {
		v, sign = -v, 0x80
	}
	if v > clip {
		v = clip
	}
	v += bias
	exp := 7
	for m := 0x4000; v&m == 0 && exp > 0; m >>= 1 {
		exp--
	}
	mant := v >> uint(exp+3) & 0x0f
	return ^(sign | byte(exp)<<4 | byte(mant))
}

// g711Tone is one second of the tone as 50 frames of 20 ms.
func g711Tone(ulaw bool) [][]byte {
	frames := make([][]byte, 50)
	for f := range frames {
		b := make([]byte, 160)
		for i := range b {
			s := int16(math.Round(toneSample(float64(f*160+i) / 8000)))
			if ulaw {
				b[i] = linearToULaw(s)
			} else {
				b[i] = linearToALaw(s)
			}
		}
		frames[f] = b
	}
	return frames
}
