package tracing

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/tracing/wire"
	"github.com/paulmataruso/easyims/internal/ws"
)

const (
	sessionSetting  = "trace.session"
	settingsSetting = "trace.settings"
	// Topic is the WebSocket topic for live updates.
	Topic = "trace"
	// dedupeWindow: each hop is reported by the sending and the receiving
	// CSCF, and again by a packet capture. SIP retransmissions start at
	// T1 (500 ms), so identical payloads within this window are copies.
	dedupeWindow = 200 * time.Millisecond
)

// CollectorAddr is where Kamailio siptrace sends HEP (CAPTURE_NODE in the
// CSCF templates). Loopback only: nothing outside the host can reach it.
var CollectorAddr = netip.MustParseAddrPort("127.0.10.80:9060")

// Agent is what the trace needs from easyims-agent.
type Agent interface {
	Siptrace(ctx context.Context, role, state string) (*agentapi.SiptraceResponse, error)
	CaptureStart(ctx context.Context, req agentapi.CaptureStartRequest) (*agentapi.CaptureInfo, error)
	CaptureStop(ctx context.Context, id string) (*agentapi.CaptureInfo, error)
	Captures(ctx context.Context) ([]agentapi.CaptureInfo, error)
	CapturePcap(ctx context.Context, id string, from int) (io.ReadCloser, int, error)
	JournalRange(ctx context.Context, unit string, since, until time.Time, max int) ([]agentapi.JournalEntry, error)
	Host(ctx context.Context) (*agentapi.HostInfo, error)
}

// InputError is a request the service refuses (HTTP 422).
type InputError struct{ Msg string }

func (e InputError) Error() string { return e.Msg }

func bad(format string, a ...any) error { return InputError{fmt.Sprintf(format, a...)} }

// Settings bound the stored trace.
type Settings struct {
	MaxMessages int `json:"max_messages" minimum:"1000" maximum:"2000000" doc:"Oldest messages are deleted beyond this count"`
	MaxAgeHours int `json:"max_age_hours" minimum:"1" maximum:"720" doc:"Messages older than this are deleted"`
}

// DefaultSettings keep about a few days of a lab's signalling.
var DefaultSettings = Settings{MaxMessages: 100000, MaxAgeHours: 72}

// Session is a tracing session: what is collected and until when.
type Session struct {
	Active     bool       `json:"active"`
	Sources    []string   `json:"sources" doc:"siptrace and/or capture"`
	Roles      []string   `json:"roles" doc:"Nodes whose SIP is mirrored: the CSCFs (siptrace) and pstn, the PSTN gateway (HEP)"`
	Interfaces []string   `json:"interfaces" doc:"Interfaces captured on (capture source)"`
	Scope      string     `json:"scope" enum:"all,user,callid,ip"`
	Value      string     `json:"value" doc:"User (number, IMSI, IMPU), Call-ID or IP address for the scope"`
	Started    time.Time  `json:"started"`
	Until      *time.Time `json:"until,omitempty" required:"false" doc:"Absent: until stopped"`
	Stopped    *time.Time `json:"stopped,omitempty" required:"false"`
	StartedBy  string     `json:"started_by"`
	CaptureID  string     `json:"capture_id,omitempty" required:"false"`
}

// RoleStatus is siptrace's state on one CSCF.
type RoleStatus struct {
	Role    string `json:"role"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
	Error   string `json:"error,omitempty" required:"false"`
}

// CollectorStatus describes the HEP collector.
type CollectorStatus struct {
	Address    string `json:"address"`
	Listening  bool   `json:"listening"`
	Error      string `json:"error,omitempty" required:"false"`
	Received   int64  `json:"received" doc:"HEP packets received"`
	Invalid    int64  `json:"invalid" doc:"Packets that were not HEP, or neither SIP nor an N5 record of the P-CSCF"`
	Ignored    int64  `json:"ignored" doc:"Received while no session was active, or outside its scope"`
	Duplicates int64  `json:"duplicates" doc:"Copies of a message already stored (reported by both ends or by the capture)"`
	Dropped    int64  `json:"dropped" doc:"Lost because the database could not keep up"`
	Stored     int64  `json:"stored"`
}

type rawMsg struct {
	ts        time.Time
	source    string
	node      string
	kind      wire.Kind
	transport string
	src, dst  netip.AddrPort
	data      []byte
	corr      string // HEP correlation id (N5 records: the SIP Call-ID)
}

// Service runs the collector, the capture reader and the store.
type Service struct {
	db      *sql.DB
	ims     *ims.Provisioner
	agent   Agent
	hub     *ws.Hub
	log     *slog.Logger
	findSub SubscriberFinder // names UEs on the ladder; may be nil

	in chan rawMsg

	received, invalid, ignored, duplicates, dropped, stored atomic.Int64

	mu         sync.Mutex
	sess       Session
	roles      map[string]RoleStatus
	listening  bool
	listenErr  string
	topo       *topology
	topoAt     time.Time
	capID      string
	capNext    int
	capAsm     *wire.Assembler
	capPorts   []agentapi.CapturePorts
	lastNotify time.Time

	// ingest goroutine only
	dialogs map[string]*dialogRow
	seen    map[[16]byte]time.Time
	matched map[string]time.Time

	// ueAcc is what each UE address said last of its access (access.go).
	ueAcc ueAccessMemory
}

// New returns the service; Run starts it.
func New(db *sql.DB, prov *ims.Provisioner, agent Agent, hub *ws.Hub, log *slog.Logger) *Service {
	return &Service{db: db, ims: prov, agent: agent, hub: hub, log: log,
		in: make(chan rawMsg, 20000), roles: map[string]RoleStatus{},
		dialogs: map[string]*dialogRow{}, seen: map[[16]byte]time.Time{}, matched: map[string]time.Time{}}
}

// --- settings and session ------------------------------------------------

func (s *Service) loadSetting(ctx context.Context, name string, v any) (bool, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, v)
}

func (s *Service) saveSetting(ctx context.Context, name string, v any) error {
	b, _ := json.Marshal(v)
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, name, string(b))
	return err
}

// Settings returns the retention settings.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	st := DefaultSettings
	_, err := s.loadSetting(ctx, settingsSetting, &st)
	return st, err
}

// SaveSettings validates and stores the retention settings.
func (s *Service) SaveSettings(ctx context.Context, st Settings) error {
	if err := st.Validate(); err != nil {
		return err
	}
	return s.saveSetting(ctx, settingsSetting, st)
}

// Validate checks the retention limits.
func (st Settings) Validate() error {
	if st.MaxMessages < 1000 || st.MaxMessages > 2000000 {
		return bad("max_messages must be between 1,000 and 2,000,000")
	}
	if st.MaxAgeHours < 1 || st.MaxAgeHours > 720 {
		return bad("max_age_hours must be between 1 and 720")
	}
	return nil
}

func (s *Service) session() Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sess
}

func (s *Service) setSession(ctx context.Context, sess Session) error {
	s.mu.Lock()
	s.sess = sess
	s.mu.Unlock()
	return s.saveSetting(ctx, sessionSetting, sess)
}

func (s *Service) topology(ctx context.Context) (*topology, ims.Site, error) {
	st, err := s.ims.Load(ctx)
	if err != nil {
		return nil, ims.Site{}, err
	}
	t := newTopology(st.Site)
	s.mu.Lock()
	s.topo, s.topoAt = t, time.Now()
	s.mu.Unlock()
	return t, st.Site, nil
}

// cachedTopology avoids a database read per query.
func (s *Service) cachedTopology(ctx context.Context) *topology {
	s.mu.Lock()
	t, at := s.topo, s.topoAt
	s.mu.Unlock()
	if t != nil && time.Since(at) < 30*time.Second {
		return t
	}
	if t2, _, err := s.topology(ctx); err == nil {
		return t2
	}
	if t == nil {
		return newTopology(ims.Site{})
	}
	return t
}

// StartRequest starts a session.
type StartRequest struct {
	Sources     []string `json:"sources" doc:"siptrace (Kamailio mirrors every SIP message it handles) and/or capture (packets on the chosen interfaces, also decodes Diameter)"`
	Roles       []string `json:"roles,omitempty" required:"false" doc:"Nodes to trace: pcscf, icscf, scscf, pstn (the PSTN gateway) and tas (the MMTel TAS), the last two when they are on. Default: all"`
	Interfaces  []string `json:"interfaces,omitempty" required:"false" doc:"Interfaces to capture on"`
	Scope       string   `json:"scope,omitempty" required:"false" enum:"all,user,callid,ip"`
	Value       string   `json:"value,omitempty" required:"false" maxLength:"255"`
	DurationMin int      `json:"duration_min" minimum:"0" maximum:"1440" doc:"0: until stopped (siptrace only; captures are limited to 60 minutes each and are restarted while the session lasts)"`
}

var allRoles = []string{"pcscf", "icscf", "scscf", "pstn", "tas"}

// roleTAS is the built-in MMTel TAS (kamailio-tas); it is traced like a
// CSCF while it is on.
const roleTAS = "tas"

// rolePSTN is the PSTN gateway: Asterisk mirrors over HEP all the time (it
// has no runtime switch), so the collector, not the agent, turns it on and
// off.
const rolePSTN = "pstn"

// Start begins a session (replacing a running one).
func (s *Service) Start(ctx context.Context, req StartRequest, by string) (*Status, error) {
	if len(req.Sources) == 0 {
		return nil, bad("choose at least one source")
	}
	for _, src := range req.Sources {
		if src != "siptrace" && src != "capture" {
			return nil, bad("unknown source %q", src)
		}
	}
	if req.Scope == "" {
		req.Scope = "all"
	}
	req.Value = strings.TrimSpace(req.Value)
	switch req.Scope {
	case "all":
		req.Value = ""
	case "ip":
		if _, err := netip.ParseAddr(req.Value); err != nil {
			return nil, bad("the IP scope needs an IP address")
		}
	default:
		if req.Value == "" {
			return nil, bad("give a value for the scope")
		}
	}
	if len(req.Roles) == 0 {
		req.Roles = allRoles
	}
	for _, r := range req.Roles {
		if !slices.Contains(allRoles, r) {
			return nil, bad("unknown role %q", r)
		}
	}
	if s.session().Active {
		s.stop(ctx, false)
	}
	now := time.Now().UTC()
	sess := Session{Active: true, Sources: req.Sources, Scope: req.Scope, Value: req.Value, Started: now, StartedBy: by}
	if req.DurationMin > 0 {
		u := now.Add(time.Duration(req.DurationMin) * time.Minute)
		sess.Until = &u
	} else if slices.Contains(req.Sources, "capture") && !slices.Contains(req.Sources, "siptrace") {
		u := now.Add(time.Hour)
		sess.Until = &u
	}
	if slices.Contains(req.Sources, "siptrace") {
		sess.Roles = req.Roles
	}
	if slices.Contains(req.Sources, "capture") {
		if len(req.Interfaces) == 0 {
			return nil, bad("choose the interfaces to capture on")
		}
		sess.Interfaces = req.Interfaces
		id, err := s.startCapture(ctx, sess)
		if err != nil {
			return nil, err
		}
		sess.CaptureID = id
	}
	s.mu.Lock()
	clear(s.matched)
	s.mu.Unlock()
	if err := s.setSession(ctx, sess); err != nil {
		return nil, err
	}
	s.reconcileRoles(ctx, sess)
	return s.Status(ctx)
}

func (s *Service) startCapture(ctx context.Context, sess Session) (string, error) {
	t, _, err := s.topology(ctx)
	if err != nil {
		return "", err
	}
	ports := t.ports()
	if len(ports) == 0 {
		return "", bad("the IMS site has no ports to capture; complete the IMS setup first")
	}
	dur := time.Hour
	if sess.Until != nil {
		dur = min(dur, time.Until(*sess.Until))
	}
	req := agentapi.CaptureStartRequest{Interfaces: sess.Interfaces, Ports: ports, DurationSec: max(1, int(dur.Seconds()))}
	if sess.Scope == "ip" {
		req.Hosts = []string{sess.Value}
	}
	info, err := s.agent.CaptureStart(ctx, req)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.capID, s.capNext, s.capPorts = info.ID, 0, ports
	s.capAsm = wire.NewAssembler(t.classify, false)
	s.capAsm.OnUnit = s.captureUnit
	s.mu.Unlock()
	return info.ID, nil
}

// captureUnit queues a message reassembled from the capture.
func (s *Service) captureUnit(u *wire.Unit) {
	if u.Partial || (u.Kind != wire.KindSIP && u.Kind != wire.KindDiameter) {
		return
	}
	s.enqueue(rawMsg{ts: u.TS, source: "capture", kind: u.Kind, transport: u.Transport, src: u.Src, dst: u.Dst, data: u.Data})
}

// Stop ends the session; collected messages are kept.
func (s *Service) Stop(ctx context.Context) (*Status, error) {
	s.stop(ctx, true)
	return s.Status(ctx)
}

func (s *Service) stop(ctx context.Context, save bool) {
	sess := s.session()
	for _, r := range allRoles {
		if r == rolePSTN {
			s.setRole(r, &agentapi.SiptraceResponse{Role: r}, nil)
			continue
		}
		if t := s.cachedTopology(ctx); r == roleTAS && (t == nil || !t.tas) {
			s.setRole(r, &agentapi.SiptraceResponse{Role: r}, nil)
			continue
		}
		res, err := s.agent.Siptrace(ctx, r, "off")
		s.setRole(r, res, err)
	}
	if sess.CaptureID != "" {
		_, _ = s.agent.CaptureStop(ctx, sess.CaptureID)
	}
	if !sess.Active {
		return
	}
	now := time.Now().UTC()
	sess.Active, sess.Stopped = false, &now
	if save {
		if err := s.setSession(ctx, sess); err != nil {
			s.log.Warn("trace: saving session", "err", err)
		}
	} else {
		s.mu.Lock()
		s.sess = sess
		s.mu.Unlock()
	}
	s.notify(true)
}

func (s *Service) setRole(role string, res *agentapi.SiptraceResponse, err error) {
	st := RoleStatus{Role: role, Label: nodeRoles[role]}
	if err != nil {
		st.Error = err.Error()
	} else {
		st.Enabled = res.Enabled
	}
	s.mu.Lock()
	s.roles[role] = st
	s.mu.Unlock()
}

// reconcileRoles makes siptrace match the session (Kamailio restarts with
// trace_on 0, so this also re-enables tracing after a restart).
func (s *Service) reconcileRoles(ctx context.Context, sess Session) {
	for _, r := range allRoles {
		want := sess.Active && slices.Contains(sess.Roles, r)
		if r == rolePSTN {
			var err error
			if t := s.cachedTopology(ctx); want && (t == nil || !t.pstn) {
				err, want = errors.New("the PSTN gateway is off"), false
			}
			s.setRole(r, &agentapi.SiptraceResponse{Role: r, Enabled: want}, err)
			continue
		}
		if r == roleTAS {
			if t := s.cachedTopology(ctx); t == nil || !t.tas {
				var err error
				if want {
					err = errors.New("the MMTel TAS is off")
				}
				s.setRole(r, &agentapi.SiptraceResponse{Role: r}, err)
				continue
			}
		}
		res, err := s.agent.Siptrace(ctx, r, "check")
		if err == nil && res.Enabled != want {
			state := "off"
			if want {
				state = "on"
			}
			res, err = s.agent.Siptrace(ctx, r, state)
		}
		s.setRole(r, res, err)
	}
}

func (s *Service) reconcile(ctx context.Context) {
	sess := s.session()
	if sess.Active && sess.Until != nil && time.Now().After(*sess.Until) {
		s.log.Info("trace session expired")
		s.stop(ctx, true)
		return
	}
	s.reconcileRoles(ctx, sess)
	if !sess.Active || !slices.Contains(sess.Sources, "capture") {
		return
	}
	s.mu.Lock()
	reading := s.capID != ""
	s.mu.Unlock()
	if reading {
		return
	}
	// The last capture ended (duration or size limit): chain another one
	// while the session lasts, unless it stopped for another reason.
	caps, err := s.agent.Captures(ctx)
	if err != nil {
		return
	}
	for _, c := range caps {
		if c.ID == sess.CaptureID && c.State == "finished" && c.Reason == "duration reached" {
			if id, err := s.startCapture(ctx, sess); err == nil {
				sess.CaptureID = id
				_ = s.setSession(ctx, sess)
			} else {
				s.log.Warn("trace: restarting capture", "err", err)
			}
		}
	}
}

// --- background ------------------------------------------------------------

// Run starts the collector, the ingest loop and housekeeping until ctx ends.
func (s *Service) Run(ctx context.Context) {
	var sess Session
	if ok, err := s.loadSetting(ctx, sessionSetting, &sess); err == nil && ok {
		s.mu.Lock()
		s.sess = sess
		s.mu.Unlock()
		if sess.Active && sess.CaptureID != "" {
			// The reassembly state is gone; resume after what was stored.
			if t, _, err := s.topology(ctx); err == nil {
				s.mu.Lock()
				s.capID = sess.CaptureID
				s.capAsm = wire.NewAssembler(t.classify, false)
				s.capAsm.OnUnit = s.captureUnit
				s.capNext = 1 << 30 // skip ahead: the agent clamps to its frame count
				s.mu.Unlock()
			}
		}
	}
	go s.collect(ctx)
	go s.ingest(ctx)
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		n := 0
		for {
			if n%20 == 0 {
				s.reconcile(ctx)
			}
			if n%60 == 5 {
				s.prune(ctx)
			}
			s.pollCapture(ctx)
			n++
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

func (s *Service) enqueue(m rawMsg) {
	select {
	case s.in <- m:
	default:
		s.dropped.Add(1)
	}
}

// collect receives HEP from siptrace.
func (s *Service) collect(ctx context.Context) {
	for ctx.Err() == nil {
		conn, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(CollectorAddr))
		if err != nil {
			s.mu.Lock()
			s.listening, s.listenErr = false, err.Error()
			s.mu.Unlock()
			s.log.Warn("trace: HEP collector cannot listen", "addr", CollectorAddr, "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
			}
			continue
		}
		s.mu.Lock()
		s.listening, s.listenErr = true, ""
		s.mu.Unlock()
		go func() { <-ctx.Done(); conn.Close() }()
		_ = conn.SetReadBuffer(4 << 20)
		buf := make([]byte, 65536)
		var local localAddrs
		for {
			n, from, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				continue
			}
			// The socket is on loopback, so only this host reaches it; a CSCF
			// that listens on one address only (the P-CSCF) sends from it.
			if !local.has(from.Addr()) {
				s.invalid.Add(1)
				continue
			}
			s.received.Add(1)
			h, err := wire.ParseHEP(buf[:n])
			if err == nil && h.Version == 3 && h.ProtoType == wire.HEPProtoLog {
				s.collectLog(ctx, h)
				continue
			}
			if err != nil || (h.Version == 3 && h.ProtoType != wire.HEPProtoSIP && h.ProtoType != 0) {
				s.invalid.Add(1)
				continue
			}
			sess := s.session()
			node := captureIDs[h.CaptureID]
			if !sess.Active || node == rolePSTN && !slices.Contains(sess.Roles, rolePSTN) {
				s.ignored.Add(1)
				continue
			}
			ts := h.TS
			if ts.IsZero() {
				ts = time.Now()
			}
			tr := "udp"
			switch h.IPProto {
			case 6:
				tr = "tcp"
			case 132:
				tr = "sctp"
			}
			src, dst := h.Src, h.Dst
			if node == rolePSTN {
				src, dst = s.cachedTopology(ctx).fixPSTN(src, dst)
			}
			s.enqueue(rawMsg{ts: ts.UTC(), source: "siptrace", node: node, kind: wire.KindSIP,
				transport: tr, src: src, dst: dst, data: append([]byte(nil), h.Payload...)})
		}
	}
}

// collectLog takes a HEP log record (siptrace hlog()). The P-CSCF reports
// its N5 requests and answers that way; anything else is not traced. The
// record's addresses are the P-CSCF's SIP socket and the collector's: the
// arrow is drawn between the P-CSCF's N5 end (its address with the N5
// listener's port) and the SCP from the site instead, the PCF's column
// (answers and the PCF's notifications are turned round in prepare).
func (s *Service) collectLog(ctx context.Context, h *wire.HEP) {
	node := captureIDs[h.CaptureID]
	if node != "pcscf" || !wire.IsN5(h.Payload) {
		s.invalid.Add(1)
		return
	}
	if sess := s.session(); !sess.Active || !slices.Contains(sess.Roles, node) {
		s.ignored.Add(1)
		return
	}
	ts := h.TS
	if ts.IsZero() {
		ts = time.Now()
	}
	t := s.cachedTopology(ctx)
	src := h.Src
	switch {
	case t != nil && t.pcscfN5.IsValid():
		src = t.pcscfN5
	case t != nil && t.pcscf.IsValid():
		src = t.pcscf
	}
	var host string
	if m, err := wire.ParseN5(h.Payload); err == nil {
		host = m.Host
		if m.From != "" {
			host = m.From // a notification's URL is the P-CSCF's own
		}
	}
	s.enqueue(rawMsg{ts: ts.UTC(), source: "siptrace", node: node, kind: wire.KindN5, transport: "http2",
		src: src, dst: t.n5Peer(host), data: append([]byte(nil), h.Payload...), corr: h.CorrelationID})
}

// pollCapture reads what the agent captured since the last poll.
func (s *Service) pollCapture(ctx context.Context) {
	s.mu.Lock()
	id, from, asm := s.capID, s.capNext, s.capAsm
	s.mu.Unlock()
	if id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	body, next, err := s.agent.CapturePcap(ctx, id, from)
	if err != nil {
		if agentapi.IsCode(err, "not_found") || agentapi.IsCode(err, "gone") {
			s.mu.Lock()
			s.capID, s.capAsm = "", nil
			s.mu.Unlock()
		}
		return
	}
	defer body.Close()
	r, err := wire.NewPcapReader(body)
	if err != nil {
		return
	}
	from = min(from, next) // after a restart the agent skipped to its end
	idx := int64(from)
	for {
		f, err := r.Next()
		if err != nil {
			break
		}
		asm.Add(idx, &f)
		idx++
	}
	asm.Expire(time.Now())
	s.mu.Lock()
	s.capNext = next
	s.mu.Unlock()
	if next != from {
		return
	}
	// Nothing new: is the capture over?
	caps, err := s.agent.Captures(ctx)
	if err != nil {
		return
	}
	for _, c := range caps {
		if c.ID == id && c.State != "running" {
			asm.Flush()
			s.mu.Lock()
			s.capID, s.capAsm = "", nil
			s.mu.Unlock()
		}
	}
}

// --- ingest ----------------------------------------------------------------

func (s *Service) ingest(ctx context.Context) {
	// Messages wait (in s.in) until the UEs' access is read, so the first
	// calls after a start find what their UEs registered with.
	s.startAccess(ctx)
	var batch []*msgRow
	flush := time.NewTicker(250 * time.Millisecond)
	defer flush.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-s.in:
			if r := s.prepare(m); r != nil {
				batch = append(batch, r)
			}
			if len(batch) < 500 {
				continue
			}
		case <-flush.C:
		}
		if len(batch) == 0 {
			continue
		}
		if err := s.store(ctx, batch); err != nil {
			s.log.Warn("trace: storing messages", "err", err, "count", len(batch))
			s.dropped.Add(int64(len(batch)))
			clear(s.dialogs)
		} else {
			s.stored.Add(int64(len(batch)))
			s.notify(false)
		}
		batch = batch[:0]
	}
}

// prepare masks, decodes, de-duplicates and scopes one message.
func (s *Service) prepare(m rawMsg) *msgRow {
	if m.source == "flush" {
		clear(s.dialogs)
		return nil
	}
	now := m.ts
	for k, t := range s.seen {
		if now.Sub(t) > time.Second || t.Sub(now) > time.Second {
			delete(s.seen, k)
		}
	}
	var r *msgRow
	switch m.kind {
	case wire.KindSIP:
		data := wire.MaskSIP(m.data)
		row, _, err := decodeSIP(data)
		if err != nil {
			s.invalid.Add(1)
			return nil
		}
		row.Payload = data
		r = row
	case wire.KindDiameter:
		data := wire.MaskDiameter(m.data)
		row, _, ok, err := decodeDiameter(data)
		if err != nil {
			s.invalid.Add(1)
			return nil
		}
		if !ok {
			return nil
		}
		row.Payload = data
		r = row
	case wire.KindN5:
		data := wire.MaskN5(m.data)
		row, nm, err := decodeN5(data, m.corr)
		if err != nil {
			s.invalid.Add(1)
			return nil
		}
		row.Payload = data
		r = row
		// Collected as P-CSCF -> PCF: turned round for the PCF's answers
		// and for its notifications (but not the P-CSCF's answers to them).
		if row.IsRequest == (nm.From != "") {
			m.src, m.dst = m.dst, m.src
		}
	default:
		return nil
	}
	sum := sha256.Sum256(r.Payload)
	if r.Proto == "n5" {
		// An N5 record does not name its call: two calls' identical
		// answers are not copies.
		sum = sha256.Sum256(append([]byte(r.CallID+"\x00"), r.Payload...))
	}
	var key [16]byte
	copy(key[:], sum[:])
	if t, ok := s.seen[key]; ok && m.ts.Sub(t).Abs() < dedupeWindow {
		s.duplicates.Add(1)
		return nil
	}
	s.seen[key] = m.ts
	r.TS, r.Source, r.Node, r.Transport = m.ts, m.source, m.node, m.transport
	r.Src = netip.AddrPortFrom(m.src.Addr().Unmap(), m.src.Port())
	r.Dst = netip.AddrPortFrom(m.dst.Addr().Unmap(), m.dst.Port())
	if r.dkey == "" {
		s.invalid.Add(1)
		return nil
	}
	if !s.inScope(r) {
		s.ignored.Add(1)
		return nil
	}
	return r
}

func (s *Service) inScope(r *msgRow) bool {
	sess := s.session()
	if sess.Scope == "" || sess.Scope == "all" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.matched[r.dkey]; ok {
		s.matched[r.dkey] = r.TS
		return true
	}
	hit := false
	switch sess.Scope {
	case "callid":
		hit = r.CallID == sess.Value
	case "user":
		u := userPart(sess.Value)
		for _, i := range r.Idents {
			if i == u || (len(u) >= 5 && strings.Contains(i, u)) {
				hit = true
			}
		}
	case "ip":
		a, _ := netip.ParseAddr(sess.Value)
		a = a.Unmap()
		hit = r.Src.Addr() == a || r.Dst.Addr() == a || r.UEIP == a.String()
	}
	if hit {
		if len(s.matched) > 10000 {
			for k, t := range s.matched {
				if r.TS.Sub(t) > time.Hour {
					delete(s.matched, k)
				}
			}
		}
		s.matched[r.dkey] = r.TS
	}
	return hit
}

func (s *Service) store(ctx context.Context, batch []*msgRow) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	t := s.cachedTopology(ctx)
	for _, m := range batch {
		d, err := s.dialogFor(ctx, tx, m.dkey, t)
		if err != nil {
			return err
		}
		d.apply(m)
		d.applyAccess(m, t, s.ueAcc.at)
		s.noteUE(m, t)
		res, err := tx.ExecContext(ctx, `INSERT INTO trace_dialogs
			(dkey, kind, method, first_ts, last_ts, from_uri, to_uri, src_addr, dst_addr, state, final_status, final_reason, msg_count, failed, search,
			 access_mo, access_mt, video)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE id = LAST_INSERT_ID(id), kind = VALUES(kind), method = VALUES(method),
			first_ts = VALUES(first_ts), last_ts = VALUES(last_ts), from_uri = VALUES(from_uri), to_uri = VALUES(to_uri),
			src_addr = VALUES(src_addr), dst_addr = VALUES(dst_addr), state = VALUES(state), final_status = VALUES(final_status),
			final_reason = VALUES(final_reason), msg_count = VALUES(msg_count), failed = VALUES(failed), search = VALUES(search),
			access_mo = VALUES(access_mo), access_mt = VALUES(access_mt), video = VALUES(video)`,
			d.DKey, d.Kind, d.Method, d.FirstTS, d.LastTS, d.From, d.To, d.SrcAddr, d.DstAddr, d.State, d.FinalStatus,
			d.FinalReason, d.MsgCount, d.Failed, d.Search, d.AccessMO, d.AccessMT, d.VideoMask)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		d.ID = uint64(id)
		_, err = tx.ExecContext(ctx, `INSERT INTO trace_messages
			(dialog_id, ts, source, node, proto, transport, src_ip, src_port, dst_ip, dst_port, call_id, session_id,
			 method, status, is_request, cseq, summary, identities, ue_ip, payload)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.ID, m.TS, m.Source, m.Node, m.Proto, m.Transport, m.Src.Addr().String(), m.Src.Port(), m.Dst.Addr().String(), m.Dst.Port(),
			m.CallID, m.SessionID, clip(m.Method, 32), m.Status, m.IsRequest, m.CSeq, m.Summary, identString(m.Idents), m.UEIP, m.Payload)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// identString stores identities space-delimited, for LIKE '% x %' matches.
func identString(ids []string) string {
	s := " " + strings.Join(ids, " ") + " "
	return clip(s, 1024)
}

func (s *Service) dialogFor(ctx context.Context, tx *sql.Tx, key string, t *topology) (*dialogRow, error) {
	if d, ok := s.dialogs[key]; ok {
		return d, nil
	}
	if len(s.dialogs) > 5000 {
		cut := time.Now().Add(-5 * time.Minute)
		for k, d := range s.dialogs {
			if d.LastTS.Before(cut) {
				delete(s.dialogs, k)
			}
		}
		if len(s.dialogs) > 5000 {
			clear(s.dialogs)
		}
	}
	d := &dialogRow{DKey: key}
	var mo, mt sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT id, kind, method, first_ts, last_ts, from_uri, to_uri, src_addr, dst_addr, state,
		final_status, final_reason, msg_count, failed, search, access_mo, access_mt, video FROM trace_dialogs WHERE dkey = ?`, key).Scan(
		&d.ID, &d.Kind, &d.Method, &d.FirstTS, &d.LastTS, &d.From, &d.To, &d.SrcAddr, &d.DstAddr, &d.State,
		&d.FinalStatus, &d.FinalReason, &d.MsgCount, &d.Failed, &d.Search, &mo, &mt, &d.VideoMask)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		d.acc, d.accessKnown = newDialogAccess(), true
	case err != nil:
		return nil, err
	default:
		// Stored before: its SIP so far tells the sides apart again.
		d.AccessMO, d.AccessMT, d.accessKnown = mo.String, mt.String, mo.Valid
		if d.acc, err = s.replayAccess(ctx, tx, d.ID, d.info(), t); err != nil {
			return nil, err
		}
	}
	s.dialogs[key] = d
	return d, nil
}

// notify tells subscribed pages that the trace changed (at most once a second).
func (s *Service) notify(force bool) {
	if s.hub == nil {
		return
	}
	s.mu.Lock()
	if !force && time.Since(s.lastNotify) < time.Second {
		s.mu.Unlock()
		return
	}
	s.lastNotify = time.Now()
	s.mu.Unlock()
	s.hub.Publish(ws.Event{Topic: Topic, Type: "update", TS: time.Now().UTC()})
}

// prune enforces the retention settings.
func (s *Service) prune(ctx context.Context) {
	st, err := s.Settings(ctx)
	if err != nil {
		return
	}
	deleted := int64(0)
	del := func(q string, args ...any) {
		for range 200 {
			res, err := s.db.ExecContext(ctx, q, args...)
			if err != nil {
				s.log.Warn("trace: pruning", "err", err)
				return
			}
			n, _ := res.RowsAffected()
			deleted += n
			if n < 5000 {
				return
			}
		}
	}
	cut := time.Now().UTC().Add(-time.Duration(st.MaxAgeHours) * time.Hour)
	del(`DELETE FROM trace_messages WHERE ts < ? ORDER BY id LIMIT 5000`, cut)
	var edge uint64
	err = s.db.QueryRowContext(ctx, `SELECT id FROM trace_messages ORDER BY id DESC LIMIT 1 OFFSET ?`, st.MaxMessages).Scan(&edge)
	if err == nil {
		del(`DELETE FROM trace_messages WHERE id <= ? ORDER BY id LIMIT 5000`, edge)
	}
	if deleted > 0 {
		del(`DELETE FROM trace_dialogs WHERE NOT EXISTS (SELECT 1 FROM trace_messages m WHERE m.dialog_id = trace_dialogs.id) LIMIT 5000`)
		s.flushDialogCache()
		s.notify(true)
	}
}

// flushDialogCache is called after rows were deleted behind the cache.
func (s *Service) flushDialogCache() {
	// The cache belongs to the ingest goroutine: ask it to drop the cache.
	s.enqueue(rawMsg{kind: wire.KindUnknown, source: "flush"})
}

// Clear deletes every stored message and dialog, and what the trace
// knew of each UE's access.
func (s *Service) Clear(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM trace_messages`); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM trace_dialogs`); err != nil {
		return err
	}
	s.ueAcc.reset()
	s.flushDialogCache()
	s.notify(true)
	return nil
}

// localAddrs tells whether an address belongs to this host: binding a UDP
// socket to it works only if it does. That needs no netlink, which the
// service's sandbox (RestrictAddressFamilies) does not allow. An unknown
// address is checked again after a few seconds.
type localAddrs struct {
	seen map[netip.Addr]localSeen
	bind func(netip.Addr) bool
}

type localSeen struct {
	local bool
	at    time.Time
}

func (l *localAddrs) has(a netip.Addr) bool {
	a = a.Unmap()
	if a.IsLoopback() {
		return true
	}
	if v, ok := l.seen[a]; ok && (v.local || time.Since(v.at) < 5*time.Second) {
		return v.local
	}
	bind := l.bind
	if bind == nil {
		bind = canBind
	}
	if l.seen == nil || len(l.seen) > 256 {
		l.seen = map[netip.Addr]localSeen{}
	}
	v := localSeen{local: bind(a), at: time.Now()}
	l.seen[a] = v
	return v.local
}

func canBind(a netip.Addr) bool {
	c, err := net.ListenPacket("udp", netip.AddrPortFrom(a, 0).String())
	if err != nil {
		return false
	}
	c.Close()
	return true
}
