package wire

import (
	"net/netip"
	"sort"
	"time"
)

// Kind is the application protocol of a message.
type Kind uint8

// Kinds.
const (
	KindUnknown Kind = iota
	KindSIP
	KindDiameter
	// KindN5 is an N5 request or answer the P-CSCF reports itself (a HEP
	// log record, see ParseN5); captures never produce it.
	KindN5
)

func (k Kind) String() string {
	switch k {
	case KindSIP:
		return "sip"
	case KindDiameter:
		return "diameter"
	case KindN5:
		return "n5"
	}
	return "unknown"
}

// Piece maps part of a Unit back to the frame that carried it.
type Piece struct {
	Frame int64 // frame sequence number given to Add
	Off   int   // offset in the frame's data
	Len   int
	At    int // offset in the unit
}

// Unit is one application message reassembled from one or more frames.
type Unit struct {
	Kind      Kind
	TS        time.Time // time of the frame that completed it
	Src, Dst  netip.AddrPort
	Transport string // udp | tcp
	Data      []byte
	Pieces    []Piece
	// Partial bytes could not be framed (a capture that started inside a
	// message, a lost segment, garbage): they are hidden, never decoded.
	Partial bool
}

// Classifier tells which protocol a flow carries, from its addresses
// (typically by port). KindUnknown lets the content decide.
type Classifier func(src, dst netip.AddrPort, transport string) Kind

// Assembler turns captured frames into application messages: UDP
// datagrams, reassembled IPv4/IPv6 fragments, and TCP streams framed by the
// SIP (Content-Length) and Diameter (header length) rules. With Mask set it
// also hides secrets in place, in the frames themselves, so that what is
// written to a pcap is the masked copy.
type Assembler struct {
	Classify Classifier
	OnUnit   func(*Unit)
	// OnDone is called once no buffered message refers to a frame any more.
	OnDone func(frame int64)
	Mask   bool
	// Idle is how long an incomplete message or a sequence gap may wait
	// for more data (in capture time).
	Idle time.Duration

	frames  map[int64]*frameRef
	streams map[streamKey]*tcpStream
	frags   map[fragKey]*fragBuf
	now     time.Time
}

type frameRef struct {
	f    *Frame
	refs int
}

// NewAssembler returns an assembler.
func NewAssembler(classify Classifier, mask bool) *Assembler {
	return &Assembler{Classify: classify, Mask: mask, Idle: 2 * time.Second,
		frames: map[int64]*frameRef{}, streams: map[streamKey]*tcpStream{}, frags: map[fragKey]*fragBuf{}}
}

const (
	maxOOO        = 64
	maxStreamBuf  = maxDiameter + 64<<10
	maxResyncScan = 64 << 10
	staleStream   = 60 * time.Second
)

func (a *Assembler) ref(idx int64) { a.frames[idx].refs++ }

func (a *Assembler) unref(idx int64) {
	r := a.frames[idx]
	if r == nil {
		return
	}
	r.refs--
	if r.refs <= 0 {
		delete(a.frames, idx)
		if a.OnDone != nil {
			a.OnDone(idx)
		}
	}
}

func (a *Assembler) classify(src, dst netip.AddrPort, tr string) Kind {
	if a.Classify == nil {
		return KindUnknown
	}
	return a.Classify(src, dst, tr)
}

// Add processes one frame. idx must increase with every call.
func (a *Assembler) Add(idx int64, f *Frame) {
	if f.TS.After(a.now) {
		a.now = f.TS
	}
	a.frames[idx] = &frameRef{f: f, refs: 1}
	defer a.unref(idx)
	p, err := Decode(f)
	if err != nil || p.PayLen <= 0 && p.Proto != ProtoTCP {
		return
	}
	if p.Fragment {
		a.addFragment(idx, f, p)
		return
	}
	switch p.Proto {
	case ProtoUDP:
		a.addUDP(idx, f, p)
	case ProtoTCP:
		a.addTCP(idx, f, p)
	}
}

func allCRLF(b []byte) bool {
	for _, c := range b {
		if c != '\r' && c != '\n' {
			return false
		}
	}
	return true
}

func (a *Assembler) addUDP(idx int64, f *Frame, p Packet) {
	payload := f.Data[p.Payload : p.Payload+p.PayLen]
	if allCRLF(payload) {
		return // SIP keepalive
	}
	k := a.classify(p.SrcAddr(), p.DstAddr(), "udp")
	if k != KindSIP && LooksLikeSIP(payload) {
		k = KindSIP
	}
	u := &Unit{Kind: k, TS: f.TS, Src: p.SrcAddr(), Dst: p.DstAddr(), Transport: "udp",
		Data: append([]byte(nil), payload...), Pieces: []Piece{{Frame: idx, Off: p.Payload, Len: p.PayLen}},
		Partial: k != KindSIP || !LooksLikeSIP(payload)}
	a.emitUnit(u)
}

func (a *Assembler) emitUnit(u *Unit) {
	if a.Mask {
		rs := MaskRanges(u.Kind, u.Data, u.Partial)
		if len(rs) > 0 {
			fill := fillFor(u.Kind)
			ApplyRanges(u.Data, rs, fill)
			for _, pc := range u.Pieces {
				fr := a.frames[pc.Frame]
				if fr == nil {
					continue
				}
				for _, r := range rs {
					lo, hi := max(r.Off, pc.At), min(r.Off+r.Len, pc.At+pc.Len)
					if lo >= hi {
						continue
					}
					seg := fr.f.Data[pc.Off+lo-pc.At : pc.Off+hi-pc.At]
					if ApplyRanges(seg, []Range{{0, len(seg)}}, fill) {
						fr.f.Masked = true
					}
				}
			}
		}
	}
	if a.OnUnit != nil {
		a.OnUnit(u)
	}
}

/* ---------- TCP ---------- */

type streamKey struct{ src, dst netip.AddrPort }

type cover struct {
	frame      int64
	off        int   // offset in the frame of stream byte start
	start, end int64 // stream offsets
}

type oooSeg struct {
	seq   uint32
	frame int64
	off   int
	n     int
	ts    time.Time
}

type tcpStream struct {
	key    streamKey
	kind   Kind
	init   bool
	next   uint32 // sequence number of stream offset nextOff()
	base   int64  // stream offset of buf[0]
	buf    []byte
	covers []cover
	ooo    []oooSeg
	resync bool
	last   time.Time
}

func (s *tcpStream) nextOff() int64 { return s.base + int64(len(s.buf)) }

func (a *Assembler) addTCP(idx int64, f *Frame, p Packet) {
	key := streamKey{p.SrcAddr(), p.DstAddr()}
	s := a.streams[key]
	syn, fin, rst := p.Flags&TCPSyn != 0, p.Flags&TCPFin != 0, p.Flags&TCPRst != 0
	if s != nil && syn && s.init && p.Seq+1 != s.next {
		a.closeStream(key, s) // a new connection on the same addresses
		s = nil
	}
	if s == nil {
		if p.PayLen == 0 && !syn {
			return
		}
		s = &tcpStream{key: key, kind: a.classify(key.src, key.dst, "tcp")}
		a.streams[key] = s
	}
	s.last = a.now
	if !s.init {
		s.init = true
		if syn {
			s.next = p.Seq + 1
		} else {
			s.next = p.Seq
			s.resync = true // the capture may have started inside a message
		}
	}
	if p.PayLen > 0 {
		seq := p.Seq
		if syn {
			seq++
		}
		a.segment(s, idx, f, p.Payload, p.PayLen, seq, f.TS)
		a.drainOOO(s)
		a.extract(key, s, f.TS)
	}
	if fin || rst {
		a.closeStream(key, s)
	}
}

func (a *Assembler) blank(f *Frame, kind Kind, off, n int) {
	if !a.Mask || n <= 0 {
		return
	}
	if ApplyRanges(f.Data[off:off+n], []Range{{0, n}}, fillFor(kind)) {
		f.Masked = true
	}
}

func (a *Assembler) segment(s *tcpStream, idx int64, f *Frame, off, n int, seq uint32, ts time.Time) {
	rel := int64(int32(seq - s.next))
	if rel > 0 {
		a.ref(idx)
		s.ooo = append(s.ooo, oooSeg{seq: seq, frame: idx, off: off, n: n, ts: ts})
		if len(s.ooo) > maxOOO {
			a.skipGap(s)
		}
		return
	}
	start := s.nextOff() + rel
	end := start + int64(n)
	if start < s.base {
		// Already framed and handed on: a retransmission of old bytes.
		// Masking can't be re-derived here, so the copy is hidden.
		k := min(end, s.base) - start
		a.blank(f, s.kind, off, int(k))
		off += int(k)
		start += k
		if start >= end {
			return
		}
	}
	if end > s.nextOff() {
		from := s.nextOff()
		s.buf = append(s.buf, f.Data[off+int(from-start):off+int(end-start)]...)
		s.next += uint32(end - from)
	}
	a.ref(idx)
	s.covers = append(s.covers, cover{frame: idx, off: off, start: start, end: end})
}

func (a *Assembler) drainOOO(s *tcpStream) {
	for {
		found := -1
		for i, o := range s.ooo {
			if int32(o.seq-s.next) <= 0 {
				found = i
				break
			}
		}
		if found < 0 {
			return
		}
		o := s.ooo[found]
		s.ooo = append(s.ooo[:found], s.ooo[found+1:]...)
		fr := a.frames[o.frame]
		if fr != nil {
			a.segment(s, o.frame, fr.f, o.off, o.n, o.seq, o.ts)
		}
		a.unref(o.frame)
	}
}

// skipGap gives up on missing bytes: what's buffered is hidden, and the
// stream continues at the earliest out-of-order segment, looking for the
// start of the next message.
func (a *Assembler) skipGap(s *tcpStream) {
	if len(s.ooo) == 0 {
		return
	}
	key := s.key
	if len(s.buf) > 0 {
		a.emit(key, s, len(s.buf), true, a.now)
	}
	sort.Slice(s.ooo, func(i, j int) bool { return int32(s.ooo[i].seq-s.ooo[j].seq) < 0 })
	s.next = s.ooo[0].seq
	s.resync = true
	a.drainOOO(s)
	a.extract(key, s, a.now)
}

func (a *Assembler) findStart(k Kind, b []byte, from int) int {
	switch k {
	case KindSIP:
		return FindSIPStart(b, from)
	case KindDiameter:
		return FindDiameterStart(b, from)
	}
	return -1
}

func (a *Assembler) extract(key streamKey, s *tcpStream, ts time.Time) {
	for len(s.buf) > 0 {
		if s.kind == KindUnknown {
			switch {
			case LooksLikeSIP(s.buf):
				s.kind = KindSIP
			case LooksLikeDiameter(s.buf):
				s.kind = KindDiameter
			default:
				if len(s.buf) >= 256 {
					a.emit(key, s, len(s.buf), true, ts)
				}
				return
			}
		}
		if s.resync {
			i := a.findStart(s.kind, s.buf, 0)
			if i < 0 {
				if len(s.buf) > maxResyncScan {
					a.emit(key, s, len(s.buf), true, ts)
				}
				return
			}
			if i > 0 {
				a.emit(key, s, i, true, ts)
			}
			s.resync = false
			continue
		}
		if s.kind == KindSIP {
			n := 0
			for n < len(s.buf) && (s.buf[n] == '\r' || s.buf[n] == '\n') {
				n++
			}
			if n > 0 {
				a.consume(s, n) // keepalives
				continue
			}
		}
		var n int
		var complete bool
		var err error
		if s.kind == KindSIP {
			n, complete, err = SIPFrame(s.buf)
		} else {
			n, complete, err = DiameterFrame(s.buf)
		}
		if err != nil {
			i := a.findStart(s.kind, s.buf, 1)
			if i < 0 {
				if len(s.buf) > maxResyncScan {
					a.emit(key, s, len(s.buf), true, ts)
				} else {
					s.resync = true
				}
				return
			}
			a.emit(key, s, i, true, ts)
			continue
		}
		if !complete {
			if len(s.buf) > maxStreamBuf {
				a.emit(key, s, len(s.buf), true, ts)
				s.resync = true
			}
			return
		}
		a.emit(key, s, n, false, ts)
	}
}

func (a *Assembler) emit(key streamKey, s *tcpStream, n int, partial bool, ts time.Time) {
	u := &Unit{Kind: s.kind, TS: ts, Src: key.src, Dst: key.dst, Transport: "tcp",
		Data: append([]byte(nil), s.buf[:n]...), Partial: partial}
	lo, hi := s.base, s.base+int64(n)
	for _, c := range s.covers {
		if c.end <= lo || c.start >= hi {
			continue
		}
		from, to := max(c.start, lo), min(c.end, hi)
		u.Pieces = append(u.Pieces, Piece{Frame: c.frame, Off: c.off + int(from-c.start), Len: int(to - from), At: int(from - lo)})
	}
	a.emitUnit(u)
	a.consume(s, n)
}

func (a *Assembler) consume(s *tcpStream, n int) {
	s.base += int64(n)
	if n >= len(s.buf) {
		s.buf = nil
	} else {
		s.buf = s.buf[n:]
	}
	kept := s.covers[:0]
	for _, c := range s.covers {
		if c.end <= s.base {
			a.unref(c.frame)
			continue
		}
		kept = append(kept, c)
	}
	s.covers = kept
}

// closeStream hides whatever is left unframed and forgets the stream.
func (a *Assembler) closeStream(key streamKey, s *tcpStream) {
	if len(s.ooo) > 0 {
		a.skipGap(s)
	}
	if len(s.buf) > 0 {
		a.emit(key, s, len(s.buf), true, a.now)
	}
	for _, o := range s.ooo {
		if fr := a.frames[o.frame]; fr != nil {
			a.blank(fr.f, s.kind, o.off, o.n)
		}
		a.unref(o.frame)
	}
	s.ooo = nil
	for _, c := range s.covers {
		a.unref(c.frame)
	}
	s.covers = nil
	delete(a.streams, key)
}

/* ---------- IP fragments ---------- */

type fragKey struct {
	src, dst netip.Addr
	id       uint32
	proto    uint8
}

type fragPiece struct {
	frame   int64
	off, n  int // the fragment's data (IP payload) in the frame
	fragOff int
}

type fragBuf struct {
	pieces []fragPiece
	first  time.Time
	total  int
}

func (a *Assembler) addFragment(idx int64, f *Frame, p Packet) {
	k := fragKey{p.Src, p.Dst, p.FragID, p.Proto}
	fb := a.frags[k]
	if fb == nil {
		fb = &fragBuf{first: a.now, total: -1}
		a.frags[k] = fb
	}
	a.ref(idx)
	n := p.Payload + p.PayLen - p.L4
	fb.pieces = append(fb.pieces, fragPiece{frame: idx, off: p.L4, n: n, fragOff: p.FragOff})
	if !p.MoreFrags {
		fb.total = p.FragOff + n
	}
	if fb.total < 0 {
		return
	}
	sort.Slice(fb.pieces, func(i, j int) bool { return fb.pieces[i].fragOff < fb.pieces[j].fragOff })
	have := 0
	for _, pc := range fb.pieces {
		if pc.fragOff > have {
			return // a hole: wait
		}
		have = max(have, pc.fragOff+pc.n)
	}
	if have < fb.total {
		return
	}
	data := make([]byte, fb.total)
	for _, pc := range fb.pieces {
		fr := a.frames[pc.frame]
		copy(data[pc.fragOff:], fr.f.Data[pc.off:pc.off+pc.n])
	}
	a.finishFragments(k, fb, data, f.TS)
}

func (a *Assembler) finishFragments(k fragKey, fb *fragBuf, data []byte, ts time.Time) {
	defer func() {
		for _, pc := range fb.pieces {
			a.unref(pc.frame)
		}
		delete(a.frags, k)
	}()
	hdr := 20
	if k.proto == ProtoUDP {
		hdr = 8
	}
	if data == nil || len(data) < hdr {
		a.hideFragments(fb, hdr)
		return
	}
	var u *Unit
	if k.proto == ProtoUDP {
		src := netip.AddrPortFrom(k.src, uint16(data[0])<<8|uint16(data[1]))
		dst := netip.AddrPortFrom(k.dst, uint16(data[2])<<8|uint16(data[3]))
		payload := data[8:]
		kind := a.classify(src, dst, "udp")
		if LooksLikeSIP(payload) {
			kind = KindSIP
		}
		u = &Unit{Kind: kind, TS: ts, Src: src, Dst: dst, Transport: "udp", Data: append([]byte(nil), payload...),
			Partial: kind != KindSIP || !LooksLikeSIP(payload)}
		for _, pc := range fb.pieces {
			skip := max(0, 8-pc.fragOff)
			if skip >= pc.n {
				continue
			}
			u.Pieces = append(u.Pieces, Piece{Frame: pc.frame, Off: pc.off + skip, Len: pc.n - skip, At: pc.fragOff + skip - 8})
		}
		a.emitUnit(u)
		return
	}
	a.hideFragments(fb, hdr)
}

// hideFragments hides fragment data that can't be decoded (everything but
// the transport header of the first fragment).
func (a *Assembler) hideFragments(fb *fragBuf, hdr int) {
	for _, pc := range fb.pieces {
		fr := a.frames[pc.frame]
		if fr == nil {
			continue
		}
		skip := max(0, hdr-pc.fragOff)
		if skip < pc.n {
			a.blank(fr.f, KindUnknown, pc.off+skip, pc.n-skip)
		}
	}
}

/* ---------- time ---------- */

// Expire gives up on incomplete messages, gaps and fragments idle for
// longer than Idle at capture time now.
func (a *Assembler) Expire(now time.Time) {
	if now.After(a.now) {
		a.now = now
	}
	for k, s := range a.streams {
		if now.Sub(s.last) < a.Idle {
			continue
		}
		if len(s.ooo) > 0 {
			a.skipGap(s)
		}
		if len(s.buf) > 0 {
			a.emit(k, s, len(s.buf), true, now)
			s.resync = true
		}
		if now.Sub(s.last) > staleStream && len(s.covers) == 0 && len(s.ooo) == 0 {
			delete(a.streams, k)
		}
	}
	for k, fb := range a.frags {
		if now.Sub(fb.first) >= a.Idle {
			a.finishFragments(k, fb, nil, now)
		}
	}
}

// Flush ends every stream and fragment set (the end of a capture).
func (a *Assembler) Flush() {
	for k, s := range a.streams {
		a.closeStream(k, s)
	}
	for k, fb := range a.frags {
		a.finishFragments(k, fb, nil, a.now)
	}
}

// Masker hides secrets in captured frames and passes them on in capture
// order once nothing more can change them.
type Masker struct {
	asm     *Assembler
	pending map[int64]*Frame
	done    map[int64]bool
	seq     int64
	next    int64
	out     func(*Frame) error
}

// NewMasker returns a masker that writes masked frames to out.
func NewMasker(classify Classifier, out func(*Frame) error) *Masker {
	m := &Masker{pending: map[int64]*Frame{}, done: map[int64]bool{}, out: out}
	m.asm = NewAssembler(classify, true)
	m.asm.OnDone = func(idx int64) { m.done[idx] = true }
	return m
}

// Add masks one frame (possibly later, once its message is complete).
func (m *Masker) Add(f *Frame) error {
	idx := m.seq
	m.seq++
	m.pending[idx] = f
	m.asm.Add(idx, f)
	m.asm.Expire(f.TS)
	return m.drain()
}

// Tick releases frames held for messages that will not complete.
func (m *Masker) Tick(now time.Time) error {
	m.asm.Expire(now)
	return m.drain()
}

// Close releases everything still held.
func (m *Masker) Close() error {
	m.asm.Flush()
	return m.drain()
}

// Held is the number of frames waiting for their message to complete.
func (m *Masker) Held() int { return len(m.pending) }

func (m *Masker) drain() error {
	for m.done[m.next] {
		f := m.pending[m.next]
		delete(m.pending, m.next)
		delete(m.done, m.next)
		m.next++
		if f.Masked {
			FixChecksums(f)
		}
		if err := m.out(f); err != nil {
			return err
		}
	}
	return nil
}
