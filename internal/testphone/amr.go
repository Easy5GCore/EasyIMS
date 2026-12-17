package testphone

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
)

// The test tone the lines play to a phone, encoded offline in every AMR and
// AMR-WB mode (tones/gen_tones.py says how): a 1 kHz beep of 0.4 s once a
// second. A real phone on VoLTE, VoNR or VoWiFi speaks AMR or AMR-WB (TS
// 26.114); EasyIMS has no AMR encoder of its own, so it sends these frames
// as they are, packed for RTP (RFC 4867).
//
//go:embed tones/*.amr tones/*.awb
var toneFS embed.FS

// Speech bits per frame type: AMR (TS 26.101 table 1a, FT 0-7 and SID 8)
// and AMR-WB (TS 26.201 table 1a, FT 0-8 and SID 9).
var (
	amrNBBits = []int{95, 103, 118, 134, 148, 159, 204, 244, 39}
	amrWBBits = []int{132, 177, 253, 285, 317, 365, 397, 461, 477, 40}
)

// AMR frame types beyond the speech modes.
const (
	amrNoData = 15
	amrNBSID  = 8
	amrWBSID  = 9
)

// amrBitrates are the speech modes' bit rates, for the GUI.
var (
	amrNBRates = []string{"4.75", "5.15", "5.90", "6.70", "7.40", "7.95", "10.2", "12.2"}
	amrWBRates = []string{"6.60", "8.85", "12.65", "14.25", "15.85", "18.25", "19.85", "23.05", "23.85"}
)

// amrModes is the number of speech modes.
func amrModes(wb bool) int {
	if wb {
		return 9
	}
	return 8
}

// amrFrameBits is the number of speech bits of a frame type, 0 for NO_DATA,
// -1 for a type that is not defined.
func amrFrameBits(wb bool, ft int) int {
	tab := amrNBBits
	if wb {
		tab = amrWBBits
	}
	switch {
	case ft == amrNoData:
		return 0
	case ft >= 0 && ft < len(tab):
		return tab[ft]
	}
	return -1
}

// amrClip is one mode's frames of the tone: speech bits, octet-aligned
// (padded), without the storage-format header byte.
type amrClip struct {
	wb     bool
	mode   int
	frames [][]byte
}

// parseAMRStorage reads an AMR or AMR-WB storage-format file (RFC 4867
// section 5, single channel).
func parseAMRStorage(b []byte) (wb bool, frames [][]byte, fts []int, err error) {
	switch {
	case bytes.HasPrefix(b, []byte("#!AMR-WB\n")):
		wb, b = true, b[len("#!AMR-WB\n"):]
	case bytes.HasPrefix(b, []byte("#!AMR\n")):
		b = b[len("#!AMR\n"):]
	default:
		return false, nil, nil, errors.New("not an AMR storage file")
	}
	for len(b) > 0 {
		ft := int(b[0]>>3) & 0x0f
		bits := amrFrameBits(wb, ft)
		if bits < 0 {
			return wb, nil, nil, fmt.Errorf("frame type %d is not defined", ft)
		}
		n := (bits + 7) / 8
		if len(b) < 1+n {
			return wb, nil, nil, errors.New("the last frame is cut short")
		}
		frames = append(frames, b[1:1+n])
		fts = append(fts, ft)
		b = b[1+n:]
	}
	return wb, frames, fts, nil
}

// loadTone returns the tone in one mode.
func loadTone(wb bool, mode int) (*amrClip, error) {
	name := fmt.Sprintf("tones/tone_nb_m%d.amr", mode)
	if wb {
		name = fmt.Sprintf("tones/tone_wb_m%d.awb", mode)
	}
	raw, err := toneFS.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("no tone for mode %d: %w", mode, err)
	}
	isWB, frames, fts, err := parseAMRStorage(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if isWB != wb || len(frames) == 0 {
		return nil, fmt.Errorf("%s: not the expected codec", name)
	}
	for _, ft := range fts {
		if ft != mode {
			return nil, fmt.Errorf("%s: a frame of type %d", name, ft)
		}
	}
	return &amrClip{wb: wb, mode: mode, frames: frames}, nil
}

// bitWriter appends bits most significant first.
type bitWriter struct {
	b []byte
	n int // bits written
}

func (w *bitWriter) put(v uint32, bits int) {
	for i := bits - 1; i >= 0; i-- {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		if v>>uint(i)&1 == 1 {
			w.b[len(w.b)-1] |= 0x80 >> uint(w.n%8)
		}
		w.n++
	}
}

// putBits copies the first bits of src (most significant first).
func (w *bitWriter) putBits(src []byte, bits int) {
	for i := 0; i < bits; i++ {
		w.put(uint32(src[i/8]>>(7-uint(i%8))&1), 1)
	}
}

// amrPayload packs one frame into an RTP payload (RFC 4867 4.3 and 4.4):
// CMR 15 (no request), one table-of-contents entry, the speech bits.
func amrPayload(octetAligned, wb bool, ft int, speech []byte) []byte {
	bits := amrFrameBits(wb, ft)
	if bits < 0 {
		bits = 0
	}
	if octetAligned {
		out := make([]byte, 0, 2+len(speech))
		out = append(out, 0xf0, byte(ft&0x0f)<<3|0x04)
		return append(out, speech[:(bits+7)/8]...)
	}
	w := &bitWriter{}
	w.put(15, 4)            // CMR
	w.put(0, 1)             // F: last frame
	w.put(uint32(ft), 4)    // FT
	w.put(1, 1)             // Q: good
	w.putBits(speech, bits) // padded to the octet with zeros
	return w.b
}

// amrPayloadInfo is what the test phone reads from a received AMR payload.
type amrPayloadInfo struct {
	CMR    int   // 15: no request
	FTs    []int // frame types of the frames in the packet
	Errors bool  // a Q bit was 0 (a damaged frame)
}

// bitReader reads bits most significant first.
type bitReader struct {
	b []byte
	n int
}

func (r *bitReader) get(bits int) (uint32, bool) {
	if r.n+bits > len(r.b)*8 {
		return 0, false
	}
	var v uint32
	for i := 0; i < bits; i++ {
		v = v<<1 | uint32(r.b[r.n/8]>>(7-uint(r.n%8))&1)
		r.n++
	}
	return v, true
}

// parseAMRPayload reads the codec mode request and the table of contents of
// an RTP payload (RFC 4867 4.3 and 4.4, no interleaving).
func parseAMRPayload(p []byte, octetAligned, wb bool) (amrPayloadInfo, error) {
	var info amrPayloadInfo
	if len(p) == 0 {
		return info, errors.New("empty payload")
	}
	if octetAligned {
		info.CMR = int(p[0] >> 4)
		for i := 1; ; i++ {
			if i >= len(p) || len(info.FTs) > 16 {
				return info, errors.New("the table of contents is cut short")
			}
			ft := int(p[i]>>3) & 0x0f
			info.FTs = append(info.FTs, ft)
			if p[i]&0x04 == 0 {
				info.Errors = true
			}
			if amrFrameBits(wb, ft) < 0 {
				return info, fmt.Errorf("frame type %d is not defined", ft)
			}
			if p[i]&0x80 == 0 {
				return info, nil
			}
		}
	}
	r := &bitReader{b: p}
	cmr, _ := r.get(4)
	info.CMR = int(cmr)
	for len(info.FTs) <= 16 {
		f, ok1 := r.get(1)
		ft, ok2 := r.get(4)
		q, ok3 := r.get(1)
		if !ok1 || !ok2 || !ok3 {
			return info, errors.New("the table of contents is cut short")
		}
		info.FTs = append(info.FTs, int(ft))
		if q == 0 {
			info.Errors = true
		}
		if amrFrameBits(wb, int(ft)) < 0 {
			return info, fmt.Errorf("frame type %d is not defined", ft)
		}
		if f == 0 {
			return info, nil
		}
	}
	return info, errors.New("too many frames in one packet")
}

// pickAMRMode is the mode the line sends in: 12.65 kbit/s for AMR-WB and
// 12.2 for AMR (in every common mode set), else the highest the answer's
// mode-set allows.
func pickAMRMode(wb bool, modeSet []int) int {
	pref := 7
	if wb {
		pref = 2
	}
	if len(modeSet) == 0 {
		return pref
	}
	best := -1
	for _, m := range modeSet {
		if m == pref {
			return pref
		}
		if m < amrModes(wb) && m > best {
			best = m
		}
	}
	if best < 0 {
		return pref
	}
	return best
}
