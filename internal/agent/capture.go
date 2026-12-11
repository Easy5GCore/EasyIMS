package agent

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/tracing/wire"
)

// Packet capture without libpcap: an AF_PACKET datagram socket per
// interface with a classic BPF filter for the requested SIP and Diameter
// ports. Every frame passes through wire.Masker (keys and authentication
// vectors are removed, unframeable stream bytes are blanked) before it is
// written, so no secret ever reaches the disk or the API.

const (
	maxCaptureIfaces = 8
	maxCaptureSec    = 3600
	maxCaptureBytes  = 64 << 20
	maxCaptureRanges = 32
	maxCaptureHosts  = 8
	keepCaptures     = 5
)

// captureDir holds the masked pcap files (root only). A variable for tests.
var captureDir = "/var/lib/easyims-agent/captures"

var (
	ifaceNameRe = regexp.MustCompile(`^[A-Za-z0-9_.:@-]{1,15}$`)
	captureIDRe = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{6}$`)
)

type captureMgr struct {
	log  *slog.Logger
	mu   sync.Mutex
	caps []*capture // oldest first
	once sync.Once
}

type capture struct {
	mu      sync.Mutex
	info    agentapi.CaptureInfo
	path    string
	offsets []int64 // file offset of every record on disk
	size    int64   // bytes on disk
	stop    chan struct{}
	stopped sync.Once
	done    chan struct{}
}

func (c *capture) snapshot() agentapi.CaptureInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	in := c.info
	in.Interfaces = slices.Clone(in.Interfaces)
	in.Ports = slices.Clone(in.Ports)
	in.Hosts = slices.Clone(in.Hosts)
	return in
}

func (c *capture) halt() { c.stopped.Do(func() { close(c.stop) }) }

// init removes captures left by a previous run: their index is gone.
func (m *captureMgr) init() {
	m.once.Do(func() {
		_ = os.MkdirAll(captureDir, 0o700)
		_ = os.Chmod(captureDir, 0o700)
		ents, _ := os.ReadDir(captureDir)
		for _, e := range ents {
			_ = os.Remove(filepath.Join(captureDir, e.Name()))
		}
	})
}

func (m *captureMgr) get(id string) *capture {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.caps {
		if c.info.ID == id {
			return c
		}
	}
	return nil
}

func validateCapture(req *agentapi.CaptureStartRequest) error {
	if len(req.Interfaces) == 0 || len(req.Interfaces) > maxCaptureIfaces {
		return fmt.Errorf("choose 1 to %d interfaces", maxCaptureIfaces)
	}
	seen := map[string]bool{}
	for _, n := range req.Interfaces {
		if !ifaceNameRe.MatchString(n) || seen[n] {
			return fmt.Errorf("interface %q is not valid", n)
		}
		seen[n] = true
		if _, err := net.InterfaceByName(n); err != nil {
			return fmt.Errorf("interface %q: %w", n, err)
		}
	}
	if len(req.Ports) == 0 || len(req.Ports) > maxCaptureRanges {
		return fmt.Errorf("give 1 to %d port ranges", maxCaptureRanges)
	}
	for _, p := range req.Ports {
		if p.From < 1 || p.To > 65535 || p.From > p.To || (p.Kind != "sip" && p.Kind != "diameter") {
			return fmt.Errorf("port range %d-%d (%s) is not valid", p.From, p.To, p.Kind)
		}
	}
	if len(req.Hosts) > maxCaptureHosts {
		return fmt.Errorf("at most %d hosts", maxCaptureHosts)
	}
	for _, h := range req.Hosts {
		if _, err := netip.ParseAddr(h); err != nil {
			return fmt.Errorf("host %q is not an IP address", h)
		}
	}
	if req.DurationSec <= 0 {
		req.DurationSec = 300
	}
	if req.DurationSec > maxCaptureSec {
		return fmt.Errorf("duration is limited to %d s", maxCaptureSec)
	}
	if req.MaxBytes <= 0 || req.MaxBytes > maxCaptureBytes {
		req.MaxBytes = maxCaptureBytes
	}
	if req.MaxBytes < 1<<20 {
		req.MaxBytes = 1 << 20
	}
	return nil
}

func (m *captureMgr) start(req agentapi.CaptureStartRequest) (*agentapi.CaptureInfo, error) {
	m.init()
	if err := validateCapture(&req); err != nil {
		return nil, badReq{err}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.caps {
		if c.snapshot().State == "running" {
			return nil, badReq{errors.New("a capture is already running; stop it first")}
		}
	}
	var hosts []netip.Addr
	for _, h := range req.Hosts {
		hosts = append(hosts, netip.MustParseAddr(h).Unmap())
	}
	var socks []*packetSock
	closeAll := func() {
		for _, s := range socks {
			_ = unix.Close(s.fd)
		}
	}
	for _, name := range req.Interfaces {
		ifi, _ := net.InterfaceByName(name)
		loop := ifi.Flags&net.FlagLoopback != 0
		prog, err := captureFilter(req.Ports, hosts, loop)
		if err != nil {
			closeAll()
			return nil, badReq{err}
		}
		s, err := openPacketSock(ifi.Index, prog)
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("capture on %s: %w", name, err)
		}
		s.name, s.loop = name, loop
		socks = append(socks, s)
	}
	var rnd [3]byte
	_, _ = rand.Read(rnd[:])
	now := time.Now().UTC()
	id := now.Format("20060102-150405") + "-" + hex.EncodeToString(rnd[:])
	path := filepath.Join(captureDir, id+".pcap")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		closeAll()
		return nil, err
	}
	c := &capture{path: path, stop: make(chan struct{}), done: make(chan struct{}), size: wire.PcapHeaderLen}
	c.info = agentapi.CaptureInfo{
		ID: id, State: "running", Interfaces: req.Interfaces, Ports: req.Ports, Hosts: req.Hosts,
		Started: now, Ends: now.Add(time.Duration(req.DurationSec) * time.Second), MaxBytes: req.MaxBytes,
		Bytes: wire.PcapHeaderLen,
	}
	m.caps = append(m.caps, c)
	m.prune()
	go m.run(c, f, socks, classifierFor(req.Ports))
	in := c.snapshot()
	m.log.Info("capture started", "id", id, "interfaces", req.Interfaces, "seconds", req.DurationSec)
	return &in, nil
}

// prune drops the oldest finished captures beyond keepCaptures.
func (m *captureMgr) prune() {
	for len(m.caps) > keepCaptures {
		i := slices.IndexFunc(m.caps, func(c *capture) bool { return c.snapshot().State != "running" })
		if i < 0 {
			return
		}
		_ = os.Remove(m.caps[i].path)
		m.caps = slices.Delete(m.caps, i, i+1)
	}
}

func classifierFor(ports []agentapi.CapturePorts) wire.Classifier {
	in := func(p uint16, kind string) bool {
		for _, r := range ports {
			if r.Kind == kind && int(p) >= r.From && int(p) <= r.To {
				return true
			}
		}
		return false
	}
	return func(src, dst netip.AddrPort, tr string) wire.Kind {
		if tr == "tcp" && (in(src.Port(), "diameter") || in(dst.Port(), "diameter")) {
			return wire.KindDiameter
		}
		if in(src.Port(), "sip") || in(dst.Port(), "sip") {
			return wire.KindSIP
		}
		return wire.KindUnknown
	}
}

func (m *captureMgr) run(c *capture, f *os.File, socks []*packetSock, classify wire.Classifier) {
	defer close(c.done)
	frames := make(chan *wire.Frame, 4096)
	var wg sync.WaitGroup
	for _, s := range socks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.read(c.stop, frames)
		}()
	}
	go func() { wg.Wait(); close(frames) }()

	bw := bufio.NewWriterSize(f, 256<<10)
	var pending []int64 // offsets of records not yet flushed
	written := int64(wire.PcapHeaderLen)
	var failure error
	full := false
	masker := wire.NewMasker(classify, func(fr *wire.Frame) error {
		rec := wire.EncodeRecord(*fr)
		c.mu.Lock()
		limit := c.info.MaxBytes
		c.mu.Unlock()
		if written+int64(len(rec)) > limit {
			full = true
			return nil
		}
		if _, err := bw.Write(rec); err != nil {
			return err
		}
		pending = append(pending, written)
		written += int64(len(rec))
		if fr.Masked {
			c.mu.Lock()
			c.info.Masked++
			c.mu.Unlock()
		}
		return nil
	})
	commit := func() error {
		if err := bw.Flush(); err != nil {
			return err
		}
		c.mu.Lock()
		c.offsets = append(c.offsets, pending...)
		c.size = written
		c.info.Frames = len(c.offsets)
		c.info.Bytes = written
		c.mu.Unlock()
		pending = pending[:0]
		return nil
	}
	if _, err := wire.NewPcapWriter(bw, wire.LinkLinuxSLL); err != nil {
		failure = err
	}
	c.mu.Lock()
	ends := c.info.Ends
	c.mu.Unlock()
	timer := time.NewTimer(time.Until(ends))
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	reason := ""
loop:
	for failure == nil {
		select {
		case fr, ok := <-frames:
			if !ok {
				reason = "capture sockets closed"
				break loop
			}
			failure = masker.Add(fr)
			if full {
				reason = "size limit reached"
				break loop
			}
		case <-tick.C:
			if failure = masker.Tick(time.Now()); failure == nil {
				failure = commit()
			}
		case <-timer.C:
			reason = "duration reached"
			break loop
		case <-c.stop:
			reason = "stopped"
			break loop
		}
	}
	timer.Stop()
	c.halt()
	for fr := range frames { // readers stop within their receive timeout
		if failure == nil && !full {
			failure = masker.Add(fr)
		}
	}
	if failure == nil {
		failure = masker.Close()
	}
	if failure == nil {
		failure = commit()
	}
	_ = f.Close()
	dropped := 0
	for _, s := range socks {
		dropped += s.kernelDrops() + s.drops
		_ = unix.Close(s.fd)
	}
	fin := time.Now().UTC()
	c.mu.Lock()
	c.info.Finished = &fin
	c.info.Dropped = dropped
	if failure != nil {
		c.info.State, c.info.Reason = "failed", failure.Error()
	} else {
		c.info.State, c.info.Reason = "finished", reason
	}
	c.mu.Unlock()
	m.log.Info("capture finished", "id", c.info.ID, "frames", c.info.Frames, "masked", c.info.Masked, "dropped", dropped, "reason", c.info.Reason)
}

// --- AF_PACKET ---------------------------------------------------------

type packetSock struct {
	fd    int
	name  string
	loop  bool
	drops int
}

// netOrder returns v laid out in network byte order in memory, as
// sockaddr_ll's protocol field expects.
func netOrder(v uint16) uint16 {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], v)
	return binary.NativeEndian.Uint16(b[:])
}

func openPacketSock(ifindex int, prog []unix.SockFilter) (*packetSock, error) {
	// Protocol 0: no packets are queued until bind, which happens after the
	// filter is attached, so nothing unfiltered is ever read.
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*packetSock, error) { _ = unix.Close(fd); return nil, err }
	fp := unix.SockFprog{Len: uint16(len(prog)), Filter: &prog[0]}
	if err := unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &fp); err != nil {
		return fail(fmt.Errorf("attach filter: %w", err))
	}
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TIMESTAMPNS, 1); err != nil {
		return fail(err)
	}
	if unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUFFORCE, 8<<20) != nil {
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, 8<<20)
	}
	tv := unix.NsecToTimeval(int64(200 * time.Millisecond))
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv); err != nil {
		return fail(err)
	}
	if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: netOrder(unix.ETH_P_ALL), Ifindex: ifindex}); err != nil {
		return fail(fmt.Errorf("bind: %w", err))
	}
	return &packetSock{fd: fd}, nil
}

func (s *packetSock) kernelDrops() int {
	st, err := unix.GetsockoptTpacketStats(s.fd, unix.SOL_PACKET, unix.PACKET_STATISTICS)
	if err != nil {
		return 0
	}
	return int(st.Drops)
}

// read delivers frames (as Linux cooked-capture records) until stop.
func (s *packetSock) read(stop <-chan struct{}, out chan<- *wire.Frame) {
	buf := make([]byte, wire.MaxFrame)
	oob := make([]byte, 128)
	for {
		select {
		case <-stop:
			return
		default:
		}
		n, oobn, _, from, err := unix.Recvmsg(s.fd, buf, oob, unix.MSG_TRUNC)
		if err != nil {
			if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
				continue
			}
			return
		}
		sa, ok := from.(*unix.SockaddrLinklayer)
		if !ok || (s.loop && sa.Pkttype == unix.PACKET_OUTGOING) {
			continue // loopback traffic is seen once, as received (like libpcap)
		}
		ts := time.Now()
		if msgs, err := unix.ParseSocketControlMessage(oob[:oobn]); err == nil {
			for _, m := range msgs {
				if m.Header.Level == unix.SOL_SOCKET && m.Header.Type == unix.SCM_TIMESTAMPNS && len(m.Data) >= int(unsafe.Sizeof(unix.Timespec{})) {
					t := (*unix.Timespec)(unsafe.Pointer(&m.Data[0]))
					ts = time.Unix(t.Unix())
				}
			}
		}
		caplen := min(n, len(buf))
		data := make([]byte, 16+caplen)
		binary.BigEndian.PutUint16(data[0:2], uint16(sa.Pkttype))
		binary.BigEndian.PutUint16(data[2:4], sa.Hatype)
		binary.BigEndian.PutUint16(data[4:6], uint16(min(sa.Halen, 8)))
		copy(data[6:14], sa.Addr[:])
		binary.NativeEndian.PutUint16(data[14:16], sa.Protocol) // already network order
		copy(data[16:], buf[:caplen])
		select {
		case out <- &wire.Frame{TS: ts.UTC(), Link: wire.LinkLinuxSLL, Data: data, OrigLen: 16 + n}:
		default:
			s.drops++ // the writer is behind
		}
	}
}

// --- BPF ---------------------------------------------------------------

const (
	skfAdOff      = 0xfffff000 // SKF_AD_OFF (-0x1000)
	skfAdProtocol = 0
	skfAdPkttype  = 4
	captureSnap   = wire.MaxFrame
)

// bpfIns is an instruction with symbolic jump targets ("" = next).
type bpfIns struct {
	code   uint16
	k      uint32
	jt, jf string
	label  string
}

type bpfProg struct{ ins []bpfIns }

func (p *bpfProg) op(code uint16, k uint32) { p.ins = append(p.ins, bpfIns{code: code, k: k}) }
func (p *bpfProg) jmp(code uint16, k uint32, jt, jf string) {
	p.ins = append(p.ins, bpfIns{code: code, k: k, jt: jt, jf: jf})
}
func (p *bpfProg) ret(label string, k uint32) {
	p.ins = append(p.ins, bpfIns{code: unix.BPF_RET | unix.BPF_K, k: k, label: label})
}
func (p *bpfProg) mark(label string) {
	// The label applies to the next instruction emitted.
	p.ins = append(p.ins, bpfIns{label: label, code: 0xffff})
}

func (p *bpfProg) assemble() ([]unix.SockFilter, error) {
	labels := map[string]int{}
	var ins []bpfIns
	var pendingLabels []string
	for _, in := range p.ins {
		if in.code == 0xffff {
			pendingLabels = append(pendingLabels, in.label)
			continue
		}
		if in.label != "" {
			pendingLabels = append(pendingLabels, in.label)
		}
		for _, l := range pendingLabels {
			labels[l] = len(ins)
		}
		pendingLabels = nil
		ins = append(ins, in)
	}
	if len(pendingLabels) > 0 || len(ins) > 4096 {
		return nil, errors.New("bpf: bad program")
	}
	out := make([]unix.SockFilter, len(ins))
	for i, in := range ins {
		off := func(l string) (uint8, error) {
			if l == "" {
				return 0, nil
			}
			t, ok := labels[l]
			if !ok || t <= i || t-i-1 > 255 {
				return 0, fmt.Errorf("bpf: jump to %q out of range", l)
			}
			return uint8(t - i - 1), nil
		}
		jt, err := off(in.jt)
		if err != nil {
			return nil, err
		}
		jf, err := off(in.jf)
		if err != nil {
			return nil, err
		}
		out[i] = unix.SockFilter{Code: in.code, Jt: jt, Jf: jf, K: in.k}
	}
	return out, nil
}

// captureFilter accepts IPv4/IPv6 TCP and UDP packets with a source or
// destination port in one of the ranges (and, if hosts are given, from or
// to one of them), plus non-first IP fragments, which carry no ports. On
// loopback, outgoing copies are dropped in the kernel.
func captureFilter(ports []agentapi.CapturePorts, hosts []netip.Addr, loop bool) ([]unix.SockFilter, error) {
	const (
		ldW  = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		ldH  = unix.BPF_LD | unix.BPF_H | unix.BPF_ABS
		ldB  = unix.BPF_LD | unix.BPF_B | unix.BPF_ABS
		ldHX = unix.BPF_LD | unix.BPF_H | unix.BPF_IND
		jeq  = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jge  = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
		jgt  = unix.BPF_JMP | unix.BPF_JGT | unix.BPF_K
		jset = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		ldxM = unix.BPF_LDX | unix.BPF_B | unix.BPF_MSH
		ldxK = unix.BPF_LDX | unix.BPF_W | unix.BPF_IMM
	)
	var p bpfProg
	if loop {
		p.op(ldW, skfAdOff+skfAdPkttype)
		p.jmp(jeq, unix.PACKET_OUTGOING, "", "proto")
		p.ret("", 0)
		p.mark("proto")
	}
	p.op(ldW, skfAdOff+skfAdProtocol)
	p.jmp(jeq, unix.ETH_P_IP, "v4", "")
	p.jmp(jeq, unix.ETH_P_IPV6, "v6", "")
	p.ret("", 0)

	var v4, v6 []netip.Addr
	for _, h := range hosts {
		if h.Is4() {
			v4 = append(v4, h)
		} else {
			v6 = append(v6, h)
		}
	}
	portChecks := func(prefix string, indexed bool, base uint32) {
		for i, side := range []uint32{0, 2} {
			if indexed {
				p.op(ldHX, side)
			} else {
				p.op(ldH, base+side)
			}
			for j, r := range ports {
				skip := fmt.Sprintf("%s-p%d-%d", prefix, i, j)
				p.jmp(jge, uint32(r.From), "", skip)
				p.jmp(jgt, uint32(r.To), skip, prefix+"-ok")
				p.mark(skip)
			}
		}
		p.ret("", 0)
		p.ret(prefix+"-ok", captureSnap)
	}

	// IPv4
	p.mark("v4")
	if len(hosts) > 0 {
		for _, off := range []uint32{12, 16} {
			p.op(ldW, off)
			for _, h := range v4 {
				b := h.As4()
				p.jmp(jeq, binary.BigEndian.Uint32(b[:]), "v4-host", "")
			}
		}
		p.ret("", 0)
		p.mark("v4-host")
	}
	p.op(ldB, 9)
	p.jmp(jeq, unix.IPPROTO_TCP, "v4-l4", "")
	p.jmp(jeq, unix.IPPROTO_UDP, "v4-l4", "drop4")
	p.mark("v4-l4")
	p.op(ldH, 6)
	p.jmp(jset, 0x1fff, "v4-frag", "") // non-first fragment: no ports
	p.op(ldxM, 0)                      // X = IP header length
	portChecks("v4", true, 0)
	p.ret("v4-frag", captureSnap)
	p.ret("drop4", 0)

	// IPv6 (ports only after a TCP/UDP/fragment header directly behind the
	// fixed header; extension headers other than fragments are rare here)
	p.mark("v6")
	if len(hosts) > 0 {
		for _, base := range []uint32{8, 24} {
			for hi, h := range v6 {
				b := h.As16()
				next := fmt.Sprintf("v6-h%d-%d", base, hi)
				for w := uint32(0); w < 4; w++ {
					p.op(ldW, base+4*w)
					jt := ""
					if w == 3 {
						jt = "v6-host"
					}
					p.jmp(jeq, binary.BigEndian.Uint32(b[4*w:]), jt, next)
				}
				p.mark(next)
			}
		}
		p.ret("", 0)
		p.mark("v6-host")
	}
	p.op(ldB, 6)
	p.jmp(jeq, unix.IPPROTO_TCP, "v6-l4", "")
	p.jmp(jeq, unix.IPPROTO_UDP, "v6-l4", "")
	p.jmp(jeq, unix.IPPROTO_FRAGMENT, "v6-frag", "drop6")
	p.mark("v6-l4")
	p.op(ldxK, 40)
	portChecks("v6", true, 0)
	p.ret("v6-frag", captureSnap)
	p.ret("drop6", 0)
	return p.assemble()
}

// --- HTTP ----------------------------------------------------------------

func (s *Server) handleCaptureStart(w http.ResponseWriter, r *http.Request) {
	var req agentapi.CaptureStartRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	in, err := s.captures.start(req)
	if err != nil {
		var be badReq
		if errors.As(err, &be) {
			writeErr(w, http.StatusUnprocessableEntity, "bad_request", err)
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	writeJSON(w, in)
}

func (s *Server) handleCaptureList(w http.ResponseWriter, _ *http.Request) {
	s.captures.init()
	s.captures.mu.Lock()
	out := make([]agentapi.CaptureInfo, 0, len(s.captures.caps))
	for i := len(s.captures.caps) - 1; i >= 0; i-- {
		out = append(out, s.captures.caps[i].snapshot())
	}
	s.captures.mu.Unlock()
	writeJSON(w, out)
}

func (s *Server) captureByID(w http.ResponseWriter, id string) *capture {
	if !captureIDRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "bad_request", errors.New("bad capture id"))
		return nil
	}
	c := s.captures.get(id)
	if c == nil {
		writeErr(w, http.StatusNotFound, "not_found", errors.New("no such capture"))
	}
	return c
}

func (s *Server) handleCaptureStop(w http.ResponseWriter, r *http.Request) {
	var req agentapi.CaptureIDRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	c := s.captureByID(w, req.ID)
	if c == nil {
		return
	}
	c.halt()
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
	}
	writeJSON(w, c.snapshot())
}

func (s *Server) handleCaptureDelete(w http.ResponseWriter, r *http.Request) {
	var req agentapi.CaptureIDRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	c := s.captureByID(w, req.ID)
	if c == nil {
		return
	}
	c.halt()
	<-c.done
	s.captures.mu.Lock()
	s.captures.caps = slices.DeleteFunc(s.captures.caps, func(x *capture) bool { return x == c })
	s.captures.mu.Unlock()
	_ = os.Remove(c.path)
	writeJSON(w, map[string]bool{"deleted": true})
}

// handleCapturePcap streams the (already masked) frames from index "from"
// as a pcap file; X-Capture-Next is the index to continue from.
func (s *Server) handleCapturePcap(w http.ResponseWriter, r *http.Request) {
	c := s.captureByID(w, r.URL.Query().Get("id"))
	if c == nil {
		return
	}
	from, _ := strconv.Atoi(r.URL.Query().Get("from"))
	c.mu.Lock()
	n := len(c.offsets)
	from = max(0, min(from, n))
	start := c.size
	if from < n {
		start = c.offsets[from]
	}
	end := c.size
	state := c.info.State
	c.mu.Unlock()
	f, err := os.Open(c.path)
	if err != nil {
		writeErr(w, http.StatusGone, "gone", err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/vnd.tcpdump.pcap")
	w.Header().Set("X-Capture-Next", strconv.Itoa(n))
	w.Header().Set("X-Capture-State", state)
	hdr := make([]byte, wire.PcapHeaderLen)
	if _, err := io.ReadFull(f, hdr); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	_, _ = w.Write(hdr)
	_, _ = io.Copy(w, io.NewSectionReader(f, start, end-start))
}
