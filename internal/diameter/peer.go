package diameter

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Handler answers application requests that arrive on a peer connection.
// Returning nil answers DIAMETER_COMMAND_UNSUPPORTED.
type Handler interface {
	ServeDiameter(ctx context.Context, p *Peer, req *Message) *Message
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, p *Peer, req *Message) *Message

// ServeDiameter calls f.
func (f HandlerFunc) ServeDiameter(ctx context.Context, p *Peer, req *Message) *Message {
	return f(ctx, p, req)
}

// PeerOptions tune a peer connection.
type PeerOptions struct {
	// Watchdog is Tw (RFC 3539 §3.4.1): after this long without traffic a
	// DWR goes out, and a peer silent for another Tw is dropped. 0: 30 s;
	// negative: no watchdog.
	Watchdog time.Duration
	// MaxMessageSize bounds a received message (0: DefaultMaxMessageSize).
	MaxMessageSize int
	// MaxInFlight bounds concurrent application requests; more are answered
	// DIAMETER_TOO_BUSY (0: 256).
	MaxInFlight int
	// WriteTimeout bounds one message write (0: 10 s).
	WriteTimeout time.Duration
	// Handler serves application requests (nil: all unsupported).
	Handler Handler
	// Logger receives debug and warning lines (nil: discarded).
	Logger *slog.Logger
}

// Errors from a peer connection.
var (
	ErrPeerClosed      = errors.New("diameter: peer connection closed")
	ErrWatchdogTimeout = errors.New("diameter: peer did not answer the watchdog")
)

// Peer is an open Diameter connection after a successful capabilities
// exchange. Run reads from it; Request sends requests and waits for their
// answers; base requests (DWR, DPR) are answered by the peer itself.
type Peer struct {
	conn   net.Conn
	local  Identity
	remote PeerInfo
	opts   PeerOptions
	ids    *IDs
	log    *slog.Logger
	since  time.Time

	wmu sync.Mutex // serialises writes

	mu      sync.Mutex
	pending map[uint32]chan *Message
	done    bool

	closed    chan struct{}
	closeOnce sync.Once
	closeErr  error

	lastRx       atomic.Int64 // unix nanoseconds of the last received message
	lastWatchdog atomic.Int64 // unix nanoseconds of the last DWR or DWA received
	inflight     chan struct{}
}

// NewPeer wraps conn, on which the capabilities exchange already succeeded.
func NewPeer(conn net.Conn, local Identity, remote PeerInfo, opts PeerOptions) *Peer {
	if opts.Watchdog == 0 {
		opts.Watchdog = 30 * time.Second
	}
	if opts.MaxMessageSize <= 0 {
		opts.MaxMessageSize = DefaultMaxMessageSize
	}
	if opts.MaxInFlight <= 0 {
		opts.MaxInFlight = 256
	}
	if opts.WriteTimeout <= 0 {
		opts.WriteTimeout = 10 * time.Second
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	p := &Peer{
		conn: conn, local: local, remote: remote, opts: opts, ids: NewIDs(),
		log: log.With("peer", remote.OriginHost), since: time.Now(),
		pending: map[uint32]chan *Message{}, closed: make(chan struct{}),
		inflight: make(chan struct{}, opts.MaxInFlight),
	}
	p.lastRx.Store(time.Now().UnixNano())
	return p
}

// Accept runs the server side of the capabilities exchange on conn and
// returns the open peer. On refusal the CEA has been sent and conn is
// closed.
func Accept(ctx context.Context, conn net.Conn, local Identity, opts PeerOptions, check AcceptFunc) (*Peer, error) {
	info, err := AcceptCapabilities(ctx, conn, local, opts.MaxMessageSize, check)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return NewPeer(conn, local, info, opts), nil
}

// Connect runs the client side of the capabilities exchange on conn and
// returns the open peer. On failure conn is closed.
func Connect(ctx context.Context, conn net.Conn, local Identity, opts PeerOptions) (*Peer, error) {
	_, info, err := ExchangeCapabilities(ctx, conn, local, opts.MaxMessageSize)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return NewPeer(conn, local, info, opts), nil
}

// Remote is what the other side announced.
func (p *Peer) Remote() PeerInfo { return p.remote }

// Local is this side's identity.
func (p *Peer) Local() Identity { return p.local }

// RemoteAddr is the transport address of the other side.
func (p *Peer) RemoteAddr() net.Addr { return p.conn.RemoteAddr() }

// ConnectedSince is when the connection opened.
func (p *Peer) ConnectedSince() time.Time { return p.since }

// LastWatchdog is when the last DWR or DWA arrived (zero: none yet).
func (p *Peer) LastWatchdog() time.Time {
	if n := p.lastWatchdog.Load(); n != 0 {
		return time.Unix(0, n)
	}
	return time.Time{}
}

// Done is closed when the connection has closed.
func (p *Peer) Done() <-chan struct{} { return p.closed }

// Err is why the connection closed (nil while open or after a clean
// disconnect).
func (p *Peer) Err() error {
	select {
	case <-p.closed:
		return p.closeErr
	default:
		return nil
	}
}

// Close drops the connection without a DPR.
func (p *Peer) Close() error {
	p.closeWith(nil)
	return nil
}

func (p *Peer) closeWith(err error) {
	p.closeOnce.Do(func() {
		p.closeErr = err
		p.mu.Lock()
		p.done = true
		p.mu.Unlock()
		_ = p.conn.Close()
		close(p.closed)
	})
}

// Run serves the connection until it closes or ctx ends: it answers DWR
// and DPR, matches answers to Request calls, hands application requests
// to the handler and runs the watchdog. A clean disconnect returns nil.
func (p *Peer) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-ctx.Done():
			p.closeWith(ctx.Err())
		case <-p.closed:
		}
	}()
	if p.opts.Watchdog > 0 {
		go p.watchdog(ctx)
	}
	for {
		m, err := ReadMessage(p.conn, p.opts.MaxMessageSize)
		if err != nil {
			var ae *AVPError
			if errors.As(err, &ae) && m != nil {
				p.touch()
				p.log.Warn("diameter: undecodable AVP", "cmd", m.Name(), "err", err)
				if m.IsRequest() {
					_ = p.write(p.Answer(m, ResultInvalidAVPLength))
				}
				continue
			}
			select {
			case <-p.closed:
				return p.closeErr
			default:
			}
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			p.closeWith(err)
			return err
		}
		p.touch()
		if !m.IsRequest() {
			p.deliver(m)
			continue
		}
		if m.AppID == AppBase {
			switch m.Code {
			case CmdDeviceWatchdog:
				p.lastWatchdog.Store(time.Now().UnixNano())
				a := p.Answer(m, ResultSuccess)
				if p.local.OriginStateID != 0 {
					a.AVPs = append(a.AVPs, Unsigned32(CodeOriginStateID, p.local.OriginStateID))
				}
				_ = p.write(a)
				continue
			case CmdDisconnectPeer:
				_ = p.write(p.Answer(m, ResultSuccess))
				p.log.Info("diameter: peer disconnected", "cause", disconnectCause(m))
				p.closeWith(nil)
				return nil
			case CmdCapabilitiesExchange:
				_ = p.write(p.Answer(m, ResultUnableToComply))
				continue
			}
		}
		select {
		case p.inflight <- struct{}{}:
			go p.serve(ctx, m)
		default:
			_ = p.write(p.Answer(m, ResultTooBusy))
		}
	}
}

func disconnectCause(m *Message) uint32 {
	if a, ok := m.Find(CodeDisconnectCause, 0); ok {
		v, _ := a.Unsigned32()
		return v
	}
	return 0
}

func (p *Peer) serve(ctx context.Context, req *Message) {
	defer func() { <-p.inflight }()
	var ans *Message
	if p.opts.Handler != nil {
		ans = p.opts.Handler.ServeDiameter(ctx, p, req)
	}
	if ans == nil {
		ans = p.Answer(req, ResultCommandUnsupported)
	}
	if err := p.write(ans); err != nil {
		p.log.Warn("diameter: answer not sent", "cmd", ans.Name(), "err", err)
	}
}

func (p *Peer) touch() { p.lastRx.Store(time.Now().UnixNano()) }

func (p *Peer) deliver(m *Message) {
	if m.Code == CmdDeviceWatchdog {
		p.lastWatchdog.Store(time.Now().UnixNano())
	}
	p.mu.Lock()
	ch := p.pending[m.HopByHop]
	delete(p.pending, m.HopByHop)
	p.mu.Unlock()
	if ch == nil {
		p.log.Debug("diameter: answer without a pending request", "cmd", m.Name(), "hbh", m.HopByHop)
		return
	}
	ch <- m
}

// watchdog sends a DWR after Tw of silence and drops a peer that stays
// silent for another Tw (RFC 3539 §3.4, simplified: any message counts as
// a sign of life).
func (p *Peer) watchdog(ctx context.Context) {
	tw := p.opts.Watchdog
	jitter := func() time.Duration {
		// RFC 3539 jitters Tw by up to ±2 s.
		j := 2 * time.Second
		if tw < 4*j {
			j = tw / 4
		}
		return time.Duration(rand.Int64N(int64(2*j)+1)) - j
	}
	var dwrSent int64
	t := time.NewTimer(tw + jitter())
	defer t.Stop()
	for {
		select {
		case <-p.closed:
			return
		case <-ctx.Done():
			return
		case <-t.C:
		}
		last := p.lastRx.Load()
		if dwrSent != 0 {
			if last < dwrSent {
				p.log.Warn("diameter: watchdog timeout, dropping the connection")
				p.closeWith(ErrWatchdogTimeout)
				return
			}
			dwrSent = 0
		}
		idle := time.Since(time.Unix(0, last))
		if idle < tw {
			t.Reset(tw - idle + jitter())
			continue
		}
		dwrSent = time.Now().UnixNano()
		go func() {
			rctx, cancel := context.WithTimeout(ctx, tw)
			defer cancel()
			req := p.NewRequest(CmdDeviceWatchdog, AppBase, false, "")
			if p.local.OriginStateID != 0 {
				req.AVPs = append(req.AVPs, Unsigned32(CodeOriginStateID, p.local.OriginStateID))
			}
			if _, err := p.Request(rctx, req); err != nil {
				p.log.Debug("diameter: DWR failed", "err", err)
			}
		}()
		t.Reset(tw)
	}
}

// write sends one message with the write timeout.
func (p *Peer) write(m *Message) error {
	b, err := m.Encode()
	if err != nil {
		return err
	}
	p.wmu.Lock()
	defer p.wmu.Unlock()
	select {
	case <-p.closed:
		return ErrPeerClosed
	default:
	}
	_ = p.conn.SetWriteDeadline(time.Now().Add(p.opts.WriteTimeout))
	_, err = p.conn.Write(b)
	_ = p.conn.SetWriteDeadline(time.Time{})
	if err != nil {
		p.closeWith(err)
	}
	return err
}

// Send writes a message (typically an answer built with Answer) without
// waiting for anything.
func (p *Peer) Send(m *Message) error { return p.write(m) }

// NewRequest builds a request carrying this side's Origin-Host and
// Origin-Realm, with sessionID (when not empty) as the first AVP.
func (p *Peer) NewRequest(code, appID uint32, proxiable bool, sessionID string, avps ...AVP) *Message {
	m := NewRequest(code, appID, proxiable)
	if sessionID != "" {
		m.AVPs = append(m.AVPs, UTF8String(CodeSessionID, sessionID))
	}
	m.AVPs = append(m.AVPs,
		UTF8String(CodeOriginHost, p.local.OriginHost),
		UTF8String(CodeOriginRealm, p.local.OriginRealm))
	m.AVPs = append(m.AVPs, avps...)
	return m
}

// Answer builds the answer to req with resultCode, this side's
// Origin-Host and Origin-Realm, then avps.
func (p *Peer) Answer(req *Message, resultCode uint32, avps ...AVP) *Message {
	a := NewAnswer(req, resultCode)
	a.AVPs = append(a.AVPs,
		UTF8String(CodeOriginHost, p.local.OriginHost),
		UTF8String(CodeOriginRealm, p.local.OriginRealm))
	a.AVPs = append(a.AVPs, avps...)
	return a
}

// Request sends req (identifiers are assigned when zero) and waits for its
// answer, the context's end, or the connection's end.
func (p *Peer) Request(ctx context.Context, req *Message) (*Message, error) {
	if req.HopByHop == 0 {
		req.HopByHop = p.ids.HopByHop()
	}
	if req.EndToEnd == 0 {
		req.EndToEnd = p.ids.EndToEnd()
	}
	ch := make(chan *Message, 1)
	p.mu.Lock()
	if p.done {
		p.mu.Unlock()
		return nil, ErrPeerClosed
	}
	p.pending[req.HopByHop] = ch
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.pending, req.HopByHop)
		p.mu.Unlock()
	}()
	if err := p.write(req); err != nil {
		return nil, err
	}
	select {
	case a := <-ch:
		return a, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.closed:
		return nil, ErrPeerClosed
	}
}

// Disconnect sends a DPR with cause, waits for the DPA (or the context),
// and closes the connection.
func (p *Peer) Disconnect(ctx context.Context, cause uint32) error {
	req := p.NewRequest(CmdDisconnectPeer, AppBase, false, "", Unsigned32(CodeDisconnectCause, cause))
	_, err := p.Request(ctx, req)
	p.closeWith(nil)
	if errors.Is(err, ErrPeerClosed) {
		return nil
	}
	return err
}
