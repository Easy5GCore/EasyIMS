// Package tones holds the ringback tone sets of Asterisk's indications.conf
// and renders one as a WAV file for rtpengine to play to a caller.
package tones

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Ring is the "ring" definition of each country in Asterisk's stock
// indications.conf, copied as written there: "f1+f2/on_ms,0/off_ms,..." where
// "+" mixes frequencies and "f*m" is a frequency amplitude-modulated at m Hz.
var Ring = map[string]string{
	"at": "420/1000,0/5000",
	"au": "413+438/400,0/200,413+438/400,0/2000",
	"be": "425/1000,0/3000",
	"bg": "425/1000,0/4000",
	"br": "425/1000,0/4000",
	"ch": "425/1000,0/4000",
	"cl": "400/1000,0/3000",
	"cn": "450/1000,0/4000",
	"cz": "425/1000,0/4000",
	"de": "425/1000,0/4000",
	"dk": "425/1000,0/4000",
	"ee": "425/1000,0/4000",
	"es": "425/1500,0/3000",
	"fi": "425/1000,0/4000",
	"fr": "440/1500,0/3500",
	"gr": "425/1000,0/4000",
	"hu": "425/1250,0/3750",
	"il": "414/1000,0/3000",
	"in": "400*25/400,0/200,400*25/400,0/2000",
	"it": "425/1000,0/4000",
	"jp": "400+15/1000,0/2000",
	"lt": "425/1000,0/4000",
	"mx": "425/1000,0/4000",
	"my": "425/400,0/200,425/400,0/2000",
	"nl": "425/1000,0/4000",
	"no": "425/1000,0/4000",
	"nz": "400+450/400,0/200,400+450/400,0/2000",
	"ph": "425+480/1000,0/4000",
	"pl": "425/1000,0/4000",
	"pt": "425/1000,0/5000",
	"ru": "425/1000,0/4000",
	"se": "425/1000,0/5000",
	"sg": "425*24/400,0/200,425*24/400,0/2000",
	"th": "420/1000,0/5000",
	"tw": "440+480/1000,0/2000",
	"uk": "400+450/400,0/200,400+450/400,0/2000",
	"us": "440+480/2000,0/4000",
	"ve": "425/1000,0/4000",
	"za": "400*33/400,0/200,400*33/400,0/2000",
}

// Zones lists the supported tone zones, sorted.
func Zones() []string {
	out := make([]string, 0, len(Ring))
	for z := range Ring {
		out = append(out, z)
	}
	sort.Strings(out)
	return out
}

// Has reports whether the zone has a ringback definition.
func Has(zone string) bool {
	_, ok := Ring[zone]
	return ok
}

const (
	// SampleRate is the WAV's rate; the tones are far below 4 kHz and
	// rtpengine resamples to what the call uses.
	SampleRate = 8000
	// Seconds is how long the file plays: more than a call rings (the
	// network gives up on an unanswered INVITE well before), so no repeat
	// is needed. The S-CSCF stops it when the call is answered or ends.
	Seconds = 180
	// amplitude is each tone's peak (of 32767) before mixing; a ringback
	// is played at a moderate level.
	amplitude = 0.25
)

type segment struct {
	freqs []float64 // Hz; a 0 entry list is silence
	mods  []float64 // amplitude modulation per frequency, 0 for none
	ms    int
}

// parse reads a cadence such as "440+480/2000,0/4000".
func parse(def string) ([]segment, error) {
	var segs []segment
	for _, part := range strings.Split(def, ",") {
		f, d, ok := strings.Cut(strings.TrimSpace(part), "/")
		if !ok {
			return nil, fmt.Errorf("tone element %q has no /duration", part)
		}
		ms, err := strconv.Atoi(d)
		if err != nil || ms <= 0 {
			return nil, fmt.Errorf("tone element %q: bad duration", part)
		}
		sg := segment{ms: ms}
		for _, c := range strings.Split(f, "+") {
			fs, ms, hasMod := strings.Cut(c, "*")
			hz, err := strconv.ParseFloat(fs, 64)
			if err != nil || hz < 0 {
				return nil, fmt.Errorf("tone element %q: bad frequency", part)
			}
			m := 0.0
			if hasMod {
				if m, err = strconv.ParseFloat(ms, 64); err != nil || m <= 0 {
					return nil, fmt.Errorf("tone element %q: bad modulation", part)
				}
			}
			if hz > 0 {
				sg.freqs = append(sg.freqs, hz)
				sg.mods = append(sg.mods, m)
			}
		}
		segs = append(segs, sg)
	}
	if len(segs) == 0 {
		return nil, fmt.Errorf("empty tone definition")
	}
	return segs, nil
}

// Samples returns the 16-bit mono PCM of the zone's ringback, repeating the
// cadence for Seconds seconds (a whole number of cycles).
func Samples(zone string) ([]int16, error) {
	def, ok := Ring[zone]
	if !ok {
		return nil, fmt.Errorf("no ringback tone is defined for zone %q", zone)
	}
	segs, err := parse(def)
	if err != nil {
		return nil, err
	}
	cycleMs := 0
	for _, s := range segs {
		cycleMs += s.ms
	}
	cycles := (Seconds*1000 + cycleMs - 1) / cycleMs
	var out []int16
	t := 0 // samples since the start, so the phase runs on across segments
	for c := 0; c < cycles; c++ {
		for _, s := range segs {
			n := SampleRate * s.ms / 1000
			for i := 0; i < n; i++ {
				var v float64
				for k, hz := range s.freqs {
					x := math.Sin(2 * math.Pi * hz * float64(t+i) / SampleRate)
					if m := s.mods[k]; m > 0 {
						x *= 0.5 * (1 + math.Sin(2*math.Pi*m*float64(t+i)/SampleRate))
					}
					v += x
				}
				if len(s.freqs) > 0 {
					v = v / float64(len(s.freqs)) * amplitude
					// Short ramps keep the cadence from clicking.
					const ramp = SampleRate / 200
					if i < ramp {
						v *= float64(i) / ramp
					} else if n-i <= ramp {
						v *= float64(n-i) / ramp
					}
				}
				out = append(out, int16(math.Round(v*32767)))
			}
			t += n
		}
	}
	return out, nil
}

// WAV returns the zone's ringback as a PCM WAV file (8 kHz, 16-bit, mono).
func WAV(zone string) ([]byte, error) {
	pcm, err := Samples(zone)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	dataLen := uint32(len(pcm) * 2)
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, 36+dataLen)
	b.WriteString("WAVEfmt ")
	_ = binary.Write(&b, binary.LittleEndian, uint32(16))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&b, binary.LittleEndian, uint16(1)) // mono
	_ = binary.Write(&b, binary.LittleEndian, uint32(SampleRate))
	_ = binary.Write(&b, binary.LittleEndian, uint32(SampleRate*2))
	_ = binary.Write(&b, binary.LittleEndian, uint16(2))
	_ = binary.Write(&b, binary.LittleEndian, uint16(16))
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, dataLen)
	_ = binary.Write(&b, binary.LittleEndian, pcm)
	return b.Bytes(), nil
}
