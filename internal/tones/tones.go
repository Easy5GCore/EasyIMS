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
func Samples(zone string) ([]int16, error) { return samples(zone, Seconds) }

// samples is Samples for a given length in seconds.
func samples(zone string, seconds int) ([]int16, error) {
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
	cycles := (seconds*1000 + cycleMs - 1) / cycleMs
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
func WAV(zone string) ([]byte, error) { return wav(zone, Seconds) }

// SampleWAV is a short WAV of the zone's ringback, for listening to it: at
// least the given number of seconds, rounded up to whole cadence cycles.
func SampleWAV(zone string, seconds int) ([]byte, error) { return wav(zone, seconds) }

func wav(zone string, seconds int) ([]byte, error) {
	pcm, err := samples(zone, seconds)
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

// Profile is one ringback tone the admin can pick: a label for the list and
// the tone set (a key of Ring) it plays. Several countries share one tone
// set (the European 425 Hz one), so the list holds one entry for each set
// people look for, not one for each country.
type Profile struct {
	ID    string `json:"id" doc:"The value of the ringback tone setting"`
	Label string `json:"label" doc:"Name in the list"`
	// Zone is the key of Ring the profile plays.
	Zone        string `json:"zone" doc:"The tone zone whose definition it plays"`
	Description string `json:"description" doc:"The cadence, such as 440+480 Hz, 2 s on / 4 s off"`
}

// profileDefs are the profiles in list order: the big markets first.
var profileDefs = []struct{ id, label, zone string }{
	{"us", "United States / Canada", "us"},
	{"uk", "United Kingdom", "uk"},
	{"eu", "Europe (CEPT 425 Hz)", "de"},
	{"au", "Australia", "au"},
	{"nz", "New Zealand", "nz"},
	{"jp", "Japan", "jp"},
	{"in", "India", "in"},
	{"cn", "China", "cn"},
	{"br", "Brazil", "br"},
	{"mx", "Mexico", "mx"},
	{"fr", "France", "fr"},
	{"es", "Spain", "es"},
	{"at", "Austria", "at"},
	{"be", "Belgium", "be"},
	{"hu", "Hungary", "hu"},
	{"pt", "Portugal", "pt"},
	{"se", "Sweden", "se"},
	{"cl", "Chile", "cl"},
	{"il", "Israel", "il"},
	{"za", "South Africa", "za"},
	{"sg", "Singapore", "sg"},
	{"my", "Malaysia", "my"},
	{"th", "Thailand", "th"},
	{"tw", "Taiwan", "tw"},
	{"ph", "Philippines", "ph"},
}

// Profiles returns the ringback tones to pick from, in list order.
func Profiles() []Profile {
	out := make([]Profile, 0, len(profileDefs))
	for _, d := range profileDefs {
		out = append(out, Profile{ID: d.id, Label: d.label, Zone: d.zone, Description: Describe(Ring[d.zone])})
	}
	return out
}

// ProfileZone returns the tone zone of a profile id.
func ProfileZone(id string) (string, bool) {
	for _, d := range profileDefs {
		if d.id == id {
			return d.zone, true
		}
	}
	return "", false
}

// ProfileIDs lists the profile ids.
func ProfileIDs() []string {
	out := make([]string, 0, len(profileDefs))
	for _, d := range profileDefs {
		out = append(out, d.id)
	}
	return out
}

// Describe says a cadence in words: "440+480 Hz, 2 s on / 4 s off". A
// definition that does not parse comes back as it is.
func Describe(def string) string {
	segs, err := parse(def)
	if err != nil {
		return def
	}
	secs := func(ms int) string { return strconv.FormatFloat(float64(ms)/1000, 'f', -1, 64) + " s" }
	var tone, cad []string
	for _, sg := range segs {
		if len(sg.freqs) == 0 {
			cad = append(cad, secs(sg.ms)+" off")
			continue
		}
		var fs []string
		for k, hz := range sg.freqs {
			f := strconv.FormatFloat(hz, 'f', -1, 64)
			if sg.mods[k] > 0 {
				f += " Hz modulated at " + strconv.FormatFloat(sg.mods[k], 'f', -1, 64) + " Hz"
			}
			fs = append(fs, f)
		}
		name := strings.Join(fs, "+")
		if len(tone) == 0 || tone[len(tone)-1] != name {
			tone = append(tone, name)
		}
		cad = append(cad, secs(sg.ms)+" on")
	}
	hz := " Hz"
	if strings.Contains(strings.Join(tone, ""), "Hz") {
		hz = ""
	}
	// Collapse a doubled cadence ("0.4 on / 0.2 off / 0.4 on / 2 off") as written.
	return strings.Join(tone, ", ") + hz + ", " + strings.Join(cad, " / ")
}
