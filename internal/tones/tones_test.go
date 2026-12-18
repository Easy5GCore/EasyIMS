package tones

import (
	"encoding/binary"
	"math"
	"testing"
)

// goertzel returns the power of the frequency hz in the samples.
func goertzel(s []int16, hz float64) float64 {
	k := 2 * math.Cos(2*math.Pi*hz/SampleRate)
	var a, b float64
	for _, x := range s {
		a, b = float64(x)+k*a-b, a
	}
	return a*a + b*b - k*a*b
}

func TestUSRingbackCadenceAndFrequencies(t *testing.T) {
	pcm, err := Samples("us")
	if err != nil {
		t.Fatal(err)
	}
	if len(pcm) < SampleRate*Seconds {
		t.Fatalf("only %d samples, want at least %d", len(pcm), SampleRate*Seconds)
	}
	on := pcm[SampleRate/2 : SampleRate*3/2] // inside the first 2 s burst
	if goertzel(on, 440) < 100*goertzel(on, 700) || goertzel(on, 480) < 100*goertzel(on, 700) {
		t.Error("the burst lacks 440 and 480 Hz")
	}
	for _, x := range pcm[SampleRate*2+100 : SampleRate*6-100] { // the 4 s pause
		if x != 0 {
			t.Fatal("the pause is not silent")
		}
	}
	var peak int16
	for _, x := range pcm {
		if x > peak {
			peak = x
		}
	}
	if peak < 3000 || peak > 16000 {
		t.Errorf("peak %d outside the expected level", peak)
	}
	// The next cycle starts again at 6 s.
	if goertzel(pcm[SampleRate*6+SampleRate/2:SampleRate*7+SampleRate/2], 440) < 1 {
		t.Error("the cadence does not repeat")
	}
}

func TestEveryZoneParsesAndRenders(t *testing.T) {
	if len(Zones()) != 39 {
		t.Errorf("%d zones, the GUI offers 39", len(Zones()))
	}
	for _, z := range Zones() {
		w, err := WAV(z)
		if err != nil {
			t.Errorf("%s: %v", z, err)
			continue
		}
		if string(w[:4]) != "RIFF" || string(w[8:16]) != "WAVEfmt " || string(w[36:40]) != "data" {
			t.Errorf("%s: not a WAV header", z)
		}
		if got := binary.LittleEndian.Uint32(w[40:44]); int(got) != len(w)-44 {
			t.Errorf("%s: data length %d, file has %d", z, got, len(w)-44)
		}
	}
}

func TestUKDoubleBurstAndGermanSingleTone(t *testing.T) {
	uk, _ := Samples("uk")
	if goertzel(uk[SampleRate/10:SampleRate/10+1600], 400) < 1 {
		t.Error("uk: no 400 Hz in the first burst")
	}
	for _, x := range uk[SampleRate*4/10+100 : SampleRate*6/10-100] { // the 200 ms gap
		if x != 0 {
			t.Fatal("uk: the gap is not silent")
		}
	}
	de, _ := Samples("de")
	seg := de[SampleRate/4 : SampleRate*3/4]
	if goertzel(seg, 425) < 100*goertzel(seg, 440) {
		t.Error("de: not 425 Hz")
	}
}

func TestUnknownZoneAndBadDefinitions(t *testing.T) {
	if _, err := WAV("xx"); err == nil {
		t.Error("an unknown zone produced a file")
	}
	for _, d := range []string{"", "440", "440/0", "x/100", "440*0/100", "440+/10"} {
		if _, err := parse(d); err == nil {
			t.Errorf("%q parsed", d)
		}
	}
}

func TestProfiles(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Profiles() {
		if seen[p.ID] {
			t.Errorf("duplicate profile %q", p.ID)
		}
		seen[p.ID] = true
		if !Has(p.Zone) || p.Label == "" || p.Description == "" {
			t.Errorf("profile %+v is incomplete", p)
		}
		if _, err := WAV(p.Zone); err != nil {
			t.Errorf("%s: %v", p.ID, err)
		}
	}
	for _, id := range []string{"us", "uk", "eu", "au", "nz", "jp", "in", "cn", "br", "mx"} {
		if !seen[id] {
			t.Errorf("the list lacks %q", id)
		}
	}
}

func TestDescribe(t *testing.T) {
	for def, want := range map[string]string{
		"440+480/2000,0/4000":                  "440+480 Hz, 2 s on / 4 s off",
		"425/1000,0/4000":                      "425 Hz, 1 s on / 4 s off",
		"400+450/400,0/200,400+450/400,0/2000": "400+450 Hz, 0.4 s on / 0.2 s off / 0.4 s on / 2 s off",
		"400*25/400,0/200,400*25/400,0/2000":   "400 Hz modulated at 25 Hz, 0.4 s on / 0.2 s off / 0.4 s on / 2 s off",
	} {
		if got := Describe(def); got != want {
			t.Errorf("%s: got %q want %q", def, got, want)
		}
	}
}

func TestSampleIsShort(t *testing.T) {
	b, err := SampleWAV("us", 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 8000*2*13 || len(b) < 8000*2*8 {
		t.Fatalf("sample is %d bytes", len(b))
	}
}
