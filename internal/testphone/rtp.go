package testphone

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"sort"
	"sync"
	"time"
)

// The audio of a call to a phone: the line sends the tone in the codec the
// answer chose and measures what comes back (RFC 3550: packets, loss from
// the sequence numbers, interarrival jitter, first packet), and reads the
// phone's own RTCP reports on what it received from the line.

// CallMediaStats is one direction of a call's audio.
type CallMediaStats struct {
	Packets       int64   `json:"packets" doc:"RTP packets sent (to the callee) or received (from the callee)"`
	Bytes         int64   `json:"bytes" doc:"RTP payload bytes"`
	Expected      int64   `json:"expected,omitempty" required:"false" doc:"Packets the sequence numbers say were sent (received direction)"`
	Lost          int64   `json:"lost" doc:"Packets lost: expected minus received, or as the phone reported"`
	LossPercent   float64 `json:"loss_percent" doc:"Lost as a percentage of expected"`
	JitterMS      float64 `json:"jitter_ms" doc:"Interarrival jitter (RFC 3550 6.4.1), ms"`
	FirstPacketMS *int64  `json:"first_packet_ms,omitempty" required:"false" doc:"Milliseconds from the answer to the first packet (negative: early media, before the answer)"`
	MaxGapMS      int64   `json:"max_gap_ms,omitempty" required:"false" doc:"Longest pause between two packets, ms (a phone that stops sending in silence has long ones)"`
	PayloadTypes  []int   `json:"payload_types,omitempty" required:"false" doc:"RTP payload types seen"`
	SpeechFrames  int64   `json:"speech_frames,omitempty" required:"false" doc:"AMR frames with speech"`
	SIDFrames     int64   `json:"sid_frames,omitempty" required:"false" doc:"AMR comfort-noise (SID) frames: the phone's microphone heard silence"`
	CMR           *int    `json:"cmr,omitempty" required:"false" doc:"The last codec mode the phone asked for (AMR CMR), when it asked"`
	SSRCs         int     `json:"ssrcs,omitempty" required:"false" doc:"Distinct RTP sources seen"`
}

// CallFarEnd is what the phone's RTCP reports say about the line's audio.
type CallFarEnd struct {
	Reports      int     `json:"reports" doc:"RTCP receiver reports the phone sent about the line's audio"`
	Received     *int64  `json:"received,omitempty" required:"false" doc:"Packets the phone received, by its last report"`
	Lost         int64   `json:"lost" doc:"Cumulative packets lost, by the phone's last report"`
	FractionLost float64 `json:"fraction_lost_percent" doc:"Loss in the last report interval, percent"`
	JitterMS     float64 `json:"jitter_ms" doc:"Jitter the phone measured, ms"`
	RTTMS        *int64  `json:"rtt_ms,omitempty" required:"false" doc:"Round-trip time from the line's sender reports (RFC 3550 6.4.1)"`
	PhoneSent    *int64  `json:"phone_sent,omitempty" required:"false" doc:"Packets the phone says it sent (its sender report)"`
}

// callMedia is the line's RTP and RTCP sockets for one call.
type callMedia struct {
	rtp, rtcp *net.UDPConn
	ip        string
	Port      int
	opened    time.Time

	mu         sync.Mutex
	remote     *net.UDPAddr
	remoteRTCP *net.UDPAddr
	codec      CallCodec
	src        audioSource
	answeredAt time.Time
	pendingCMR int // the phone's last mode request, 15 for none

	ssrc        uint32
	seq0        uint16
	seq         uint16
	ts          uint32
	sent        int64
	sentBytes   int64
	sendErrs    int
	lastSendErr string

	rx  rxStats
	far farEnd
}

// rxStats follows the received stream (RFC 3550 A.1, A.3, A.8).
type rxStats struct {
	ssrc          uint32
	have          bool
	ssrcs         map[uint32]bool
	baseSeq       uint16
	maxSeq        uint16
	cycles        uint32
	expectedPrior int64 // of earlier sources
	received      int64
	bytes         int64
	firstAt       time.Time
	lastAt        time.Time
	maxGap        time.Duration
	transit       uint32
	haveTransit   bool
	jitter        float64 // timestamp units
	pts           map[int]bool
	speech, sid   int64
	cmr           int
	haveCMR       bool
	// For the line's own receiver reports.
	rrExpected, rrReceived int64
	lsr                    uint32
	lsrAt                  time.Time
	phoneSent              int64
	havePhoneSent          bool
}

type farEnd struct {
	reports  int
	highest  uint32
	cumLost  int32
	fraction uint8
	jitter   uint32
	rtt      time.Duration
	haveRTT  bool
}

// randU32 is a random 32-bit value (SSRC, first timestamp).
func randU32() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint32(b[:])
}

// openCallMedia opens an RTP socket on an even port and RTCP on the next
// one, on the line's source address (RFC 3550 11).
func openCallMedia(ip string) (*callMedia, error) {
	var lastErr error
	for i := 0; i < 64; i++ {
		c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(ip)})
		if err != nil {
			return nil, err
		}
		port := c.LocalAddr().(*net.UDPAddr).Port
		if port%2 != 0 || port >= 65535 {
			_ = c.Close()
			continue
		}
		r, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(ip), Port: port + 1})
		if err != nil {
			lastErr = err
			_ = c.Close()
			continue
		}
		seq := uint16(randU32())
		m := &callMedia{rtp: c, rtcp: r, ip: ip, Port: port, opened: time.Now(), ssrc: randU32(), seq0: seq, seq: seq, ts: randU32(), pendingCMR: 15,
			rx: rxStats{ssrcs: map[uint32]bool{}, pts: map[int]bool{}}}
		go m.readRTP()
		go m.readRTCP()
		return m, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no free even port")
	}
	return nil, fmt.Errorf("no RTP/RTCP port pair on %s: %w", ip, lastErr)
}

func (m *callMedia) Close() {
	_ = m.rtp.Close()
	_ = m.rtcp.Close()
}

// setRemote points the audio at the address and codec the answer gave.
func (m *callMedia) setRemote(sd *sdpMedia, c CallCodec) error {
	src, err := newAudioSource(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.remote, m.remoteRTCP, m.codec, m.src = sd.Addr, sd.RTCP, c, src
	return nil
}

func (m *callMedia) currentCodec() CallCodec {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.codec
}

func (m *callMedia) markAnswered(t time.Time) {
	m.mu.Lock()
	m.answeredAt = t
	m.mu.Unlock()
}

func (m *callMedia) readRTP() {
	buf := make([]byte, 2048)
	for {
		n, _, err := m.rtp.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n >= 2 && buf[1] >= 192 && buf[1] <= 223 { // RTCP on the RTP port (RFC 5761 4)
			m.onRTCP(buf[:n], time.Now())
			continue
		}
		m.onRTP(buf[:n], time.Now())
	}
}

func (m *callMedia) readRTCP() {
	buf := make([]byte, 2048)
	for {
		n, _, err := m.rtcp.ReadFromUDP(buf)
		if err != nil {
			return
		}
		m.onRTCP(buf[:n], time.Now())
	}
}

// onRTP counts one received packet.
func (m *callMedia) onRTP(p []byte, now time.Time) {
	if len(p) < 12 || p[0]>>6 != 2 {
		return
	}
	cc := int(p[0] & 0x0f)
	hlen := 12 + 4*cc
	if p[0]&0x10 != 0 { // header extension
		if len(p) < hlen+4 {
			return
		}
		hlen += 4 + 4*int(binary.BigEndian.Uint16(p[hlen+2:]))
	}
	if len(p) < hlen {
		return
	}
	end := len(p)
	if p[0]&0x20 != 0 && end > hlen { // padding
		end -= int(p[end-1])
		if end < hlen {
			return
		}
	}
	pt := int(p[1] & 0x7f)
	seq := binary.BigEndian.Uint16(p[2:])
	ts := binary.BigEndian.Uint32(p[4:])
	ssrc := binary.BigEndian.Uint32(p[8:])
	payload := p[hlen:end]

	m.mu.Lock()
	defer m.mu.Unlock()
	r := &m.rx
	if !r.have || ssrc != r.ssrc {
		if r.have {
			r.expectedPrior += r.expectedCurrent()
		}
		r.have, r.ssrc, r.baseSeq, r.maxSeq, r.cycles, r.haveTransit = true, ssrc, seq, seq, 0, false
		r.ssrcs[ssrc] = true
	} else if d := seq - r.maxSeq; d != 0 && d < 0x8000 {
		if seq < r.maxSeq {
			r.cycles += 1 << 16
		}
		r.maxSeq = seq
	}
	r.received++
	r.bytes += int64(len(payload))
	if r.firstAt.IsZero() {
		r.firstAt = now
	} else if g := now.Sub(r.lastAt); g > r.maxGap {
		r.maxGap = g
	}
	r.lastAt = now
	r.pts[pt] = true
	c := m.codec
	if c.Name == "" || pt == c.PT {
		clock := c.ClockRate
		if clock == 0 {
			clock = 8000
		}
		arrival := uint32(now.Sub(m.opened).Nanoseconds() * int64(clock) / int64(time.Second))
		transit := arrival - ts
		if r.haveTransit {
			d := float64(int32(transit - r.transit))
			r.jitter += (math.Abs(d) - r.jitter) / 16
		}
		r.transit, r.haveTransit = transit, true
	}
	if c.isAMR() && pt == c.PT {
		if info, err := parseAMRPayload(payload, c.OctetAlign, c.wb()); err == nil {
			for _, ft := range info.FTs {
				switch {
				case ft < amrModes(c.wb()):
					r.speech++
				case (c.wb() && ft == amrWBSID) || (!c.wb() && ft == amrNBSID):
					r.sid++
				}
			}
			if info.CMR != 15 {
				r.cmr, r.haveCMR = info.CMR, true
			}
			if info.CMR < amrModes(c.wb()) && info.CMR != m.pendingCMR && c.modeChangeFree {
				m.pendingCMR = info.CMR
			}
		}
	}
}

func (r *rxStats) expectedCurrent() int64 {
	if !r.have {
		return 0
	}
	return int64(r.cycles) + int64(r.maxSeq) - int64(r.baseSeq) + 1
}

func (r *rxStats) expected() int64 { return r.expectedPrior + r.expectedCurrent() }

// ntpNow is the time as a 64-bit NTP timestamp.
func ntpNow(t time.Time) uint64 {
	const epoch = 2208988800 // 1900 to 1970
	sec := uint64(t.Unix()) + epoch
	frac := uint64(t.Nanosecond()) << 32 / uint64(time.Second)
	return sec<<32 | frac
}

// onRTCP reads a compound RTCP packet: the phone's sender report (its own
// counts, and the timestamp the line echoes back) and its report blocks on
// the line's audio.
func (m *callMedia) onRTCP(p []byte, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for len(p) >= 8 {
		if p[0]>>6 != 2 {
			return
		}
		count := int(p[0] & 0x1f)
		pt := p[1]
		words := int(binary.BigEndian.Uint16(p[2:]))
		size := (words + 1) * 4
		if size > len(p) {
			return
		}
		pkt := p[:size]
		p = p[size:]
		blocks := -1
		switch pt {
		case 200: // SR
			if len(pkt) < 28 {
				continue
			}
			ntp := binary.BigEndian.Uint64(pkt[8:])
			m.rx.lsr, m.rx.lsrAt = uint32(ntp>>16), now
			m.rx.phoneSent, m.rx.havePhoneSent = int64(binary.BigEndian.Uint32(pkt[20:])), true
			blocks = 28
		case 201: // RR
			blocks = 8
		}
		if blocks < 0 {
			continue
		}
		for i := 0; i < count && blocks+24 <= len(pkt); i++ {
			b := pkt[blocks : blocks+24]
			blocks += 24
			if binary.BigEndian.Uint32(b) != m.ssrc {
				continue
			}
			f := &m.far
			f.reports++
			f.fraction = b[4]
			cum := int32(binary.BigEndian.Uint32(b[4:]) & 0x00ffffff)
			if cum&0x00800000 != 0 {
				cum -= 1 << 24
			}
			f.cumLost = cum
			f.highest = binary.BigEndian.Uint32(b[8:])
			f.jitter = binary.BigEndian.Uint32(b[12:])
			lsr, dlsr := binary.BigEndian.Uint32(b[16:]), binary.BigEndian.Uint32(b[20:])
			if lsr != 0 {
				a := uint32(ntpNow(now) >> 16)
				if rtt := int64(int32(a - lsr - dlsr)); rtt >= 0 {
					f.rtt, f.haveRTT = time.Duration(rtt*int64(time.Second)/65536), true
				}
			}
		}
	}
}

// audioSource yields one RTP payload per 20 ms.
type audioSource interface {
	next(mode int) []byte
	samples() uint32 // timestamp step per packet
}

type amrSource struct {
	wb, oa bool
	clips  map[int]*amrClip
	i      int
}

func (s *amrSource) next(mode int) []byte {
	c := s.clips[mode]
	if c == nil {
		return nil
	}
	f := c.frames[s.i%len(c.frames)]
	s.i++
	return amrPayload(s.oa, s.wb, mode, f)
}

func (s *amrSource) samples() uint32 {
	if s.wb {
		return 320
	}
	return 160
}

type g711Source struct {
	frames [][]byte
	i      int
}

func (s *g711Source) next(int) []byte {
	f := s.frames[s.i%len(s.frames)]
	s.i++
	return f
}

func (s *g711Source) samples() uint32 { return 160 }

func newAudioSource(c CallCodec) (audioSource, error) {
	switch c.Name {
	case "AMR-WB", "AMR":
		s := &amrSource{wb: c.wb(), oa: c.OctetAlign, clips: map[int]*amrClip{}}
		for mode := 0; mode < amrModes(c.wb()); mode++ {
			clip, err := loadTone(c.wb(), mode)
			if err != nil {
				return nil, err
			}
			s.clips[mode] = clip
		}
		return s, nil
	case "PCMA":
		return &g711Source{frames: g711Tone(false)}, nil
	case "PCMU":
		return &g711Source{frames: g711Tone(true)}, nil
	}
	return nil, fmt.Errorf("the test line cannot send %s", c.Name)
}

// sendLoop sends the tone every 20 ms, and a sender report every 5 s,
// until ctx ends.
func (m *callMedia) sendLoop(ctx context.Context) {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	nextSR := time.Now().Add(time.Second)
	first := true
	for {
		m.sendPacket(first)
		first = false
		if now := time.Now(); now.After(nextSR) {
			m.sendRTCP(now, false)
			nextSR = now.Add(5 * time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *callMedia) sendPacket(marker bool) {
	m.mu.Lock()
	if m.src == nil || m.remote == nil {
		m.mu.Unlock()
		return
	}
	c := m.codec
	mode := c.Mode
	if c.isAMR() && m.pendingCMR != 15 && m.pendingCMR != c.Mode && allowedMode(c, m.pendingCMR) {
		m.codec.Mode, m.codec.Bitrate = m.pendingCMR, amrBitrate(c.wb(), m.pendingCMR)
		mode = m.pendingCMR
	}
	payload := m.src.next(mode)
	pkt := make([]byte, 12, 12+len(payload))
	pkt[0] = 0x80
	pkt[1] = byte(c.PT & 0x7f)
	if marker {
		pkt[1] |= 0x80
	}
	binary.BigEndian.PutUint16(pkt[2:], m.seq)
	binary.BigEndian.PutUint32(pkt[4:], m.ts)
	binary.BigEndian.PutUint32(pkt[8:], m.ssrc)
	pkt = append(pkt, payload...)
	m.seq++
	m.ts += m.src.samples()
	to := m.remote
	m.mu.Unlock()
	_, err := m.rtp.WriteToUDP(pkt, to)
	m.mu.Lock()
	if err != nil {
		m.sendErrs++
		m.lastSendErr = err.Error()
	} else {
		m.sent++
		m.sentBytes += int64(len(payload))
	}
	m.mu.Unlock()
}

func allowedMode(c CallCodec, mode int) bool {
	if mode < 0 || mode >= amrModes(c.wb()) {
		return false
	}
	if len(c.ModeSet) == 0 {
		return true
	}
	for _, x := range c.ModeSet {
		if x == mode {
			return true
		}
	}
	return false
}

// sendRTCP sends a sender report with a report block on the phone's audio,
// and the line's CNAME (RFC 3550 6.4.1, 6.5); bye adds a BYE.
func (m *callMedia) sendRTCP(now time.Time, bye bool) {
	m.mu.Lock()
	if m.remoteRTCP == nil {
		m.mu.Unlock()
		return
	}
	var b []byte
	r := &m.rx
	rc := 0
	var block []byte
	if r.have {
		rc = 1
		exp := r.expected()
		ei, ri := exp-r.rrExpected, r.received-r.rrReceived
		r.rrExpected, r.rrReceived = exp, r.received
		frac := uint32(0)
		if ei > 0 && ei-ri > 0 {
			frac = uint32((ei - ri) << 8 / ei)
		}
		lost := exp - r.received
		if lost < 0 {
			lost = 0
		}
		if lost > 0x7fffff {
			lost = 0x7fffff
		}
		block = make([]byte, 24)
		binary.BigEndian.PutUint32(block, r.ssrc)
		binary.BigEndian.PutUint32(block[4:], frac<<24|uint32(lost))
		binary.BigEndian.PutUint32(block[8:], r.cycles+uint32(r.maxSeq))
		binary.BigEndian.PutUint32(block[12:], uint32(r.jitter))
		if !r.lsrAt.IsZero() {
			binary.BigEndian.PutUint32(block[16:], r.lsr)
			binary.BigEndian.PutUint32(block[20:], uint32(now.Sub(r.lsrAt).Seconds()*65536))
		}
	}
	sr := make([]byte, 28)
	sr[0] = 0x80 | byte(rc)
	sr[1] = 200
	binary.BigEndian.PutUint16(sr[2:], uint16((28+len(block))/4-1))
	binary.BigEndian.PutUint32(sr[4:], m.ssrc)
	binary.BigEndian.PutUint64(sr[8:], ntpNow(now))
	binary.BigEndian.PutUint32(sr[16:], m.ts)
	binary.BigEndian.PutUint32(sr[20:], uint32(m.sent))
	binary.BigEndian.PutUint32(sr[24:], uint32(m.sentBytes))
	b = append(append(b, sr...), block...)
	// SDES with the CNAME.
	cname := []byte("testphone@" + m.ip)
	item := append([]byte{1, byte(len(cname))}, cname...)
	chunk := append(binary.BigEndian.AppendUint32(nil, m.ssrc), item...)
	chunk = append(chunk, 0) // END
	for len(chunk)%4 != 0 {
		chunk = append(chunk, 0)
	}
	sdes := []byte{0x81, 202, 0, 0}
	binary.BigEndian.PutUint16(sdes[2:], uint16((4+len(chunk))/4-1))
	b = append(append(b, sdes...), chunk...)
	if bye {
		bb := []byte{0x81, 203, 0, 1, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(bb[4:], m.ssrc)
		b = append(b, bb...)
	}
	to := m.remoteRTCP
	conn := m.rtcp
	if to.Port == m.remote.Port && to.IP.Equal(m.remote.IP) {
		conn = m.rtp // rtcp-mux
	}
	m.mu.Unlock()
	_, _ = conn.WriteToUDP(b, to)
}

// stats returns both directions as they stand.
func (m *callMedia) stats() (out CallMediaStats, in CallMediaStats, far *CallFarEnd, sendErr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out = CallMediaStats{Packets: m.sent, Bytes: m.sentBytes}
	r := &m.rx
	in = CallMediaStats{Packets: r.received, Bytes: r.bytes, SpeechFrames: r.speech, SIDFrames: r.sid, SSRCs: len(r.ssrcs)}
	if r.have {
		in.Expected = r.expected()
		in.Lost = max(in.Expected-r.received, 0)
		if in.Expected > 0 {
			in.LossPercent = round1(float64(in.Lost) * 100 / float64(in.Expected))
		}
		clock := m.codec.ClockRate
		if clock == 0 {
			clock = 8000
		}
		in.JitterMS = round1(r.jitter * 1000 / float64(clock))
		in.MaxGapMS = r.maxGap.Milliseconds()
		ref := m.answeredAt
		if ref.IsZero() {
			ref = m.opened
		}
		ms := r.firstAt.Sub(ref).Milliseconds()
		in.FirstPacketMS = &ms
	}
	for pt := range r.pts {
		in.PayloadTypes = append(in.PayloadTypes, pt)
	}
	sort.Ints(in.PayloadTypes)
	if r.haveCMR {
		c := r.cmr
		in.CMR = &c
	}
	if m.far.reports > 0 {
		f := m.far
		fe := &CallFarEnd{Reports: f.reports, Lost: int64(f.cumLost), FractionLost: round1(float64(f.fraction) * 100 / 256)}
		clock := m.codec.ClockRate
		if clock == 0 {
			clock = 8000
		}
		fe.JitterMS = round1(float64(f.jitter) * 1000 / float64(clock))
		// The phone's extended highest sequence number counts from the
		// line's first one.
		exp := int64(f.highest) - int64(m.seq0) + 1
		if exp > 0 && exp <= m.sent+1 {
			got := exp - int64(f.cumLost)
			fe.Received = &got
		}
		if f.haveRTT {
			v := f.rtt.Milliseconds()
			fe.RTTMS = &v
		}
		far = fe
	}
	if r.havePhoneSent {
		if far == nil {
			far = &CallFarEnd{}
		}
		v := r.phoneSent
		far.PhoneSent = &v
	}
	out.Lost = 0
	if far != nil && far.Reports > 0 {
		out.Lost = max(far.Lost, 0)
		if far.Received != nil && *far.Received+out.Lost > 0 {
			out.LossPercent = round1(float64(out.Lost) * 100 / float64(*far.Received+out.Lost))
		}
		out.JitterMS = far.JitterMS
	}
	if m.sendErrs > 0 {
		sendErr = fmt.Sprintf("%d packets could not be sent: %s", m.sendErrs, m.lastSendErr)
	}
	return out, in, far, sendErr
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
