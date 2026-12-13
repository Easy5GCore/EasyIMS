package chfgw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/chargingrec"
	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// server is the Diameter Ro side: peers (the S-CSCF, the SMSC) and the
// credit-control requests they send.
type server struct {
	cfg   *Config
	log   *slog.Logger
	m     *metrics
	chf   *chfClient
	store *sessionStore
	id    dia.Identity
	// records is the charging-record spool (state.records); nil: off.
	records *chargingrec.Spool
	// imsi looks an MSISDN up in the HSS (chf.imsi_lookup); nil: off.
	imsi *imsiLookup
	// mo are the CHF's quirks for the answer mapping.
	mo mapOptions

	mu    sync.Mutex
	peers map[string]*dia.Peer // by lower-cased Origin-Host

	omu         sync.Mutex // outcome totals for /v1/status
	granted     uint64
	unreachable uint64
	refused     map[string]uint64
}

func newServer(cfg *Config, log *slog.Logger, m *metrics, chf *chfClient) *server {
	var imsi *imsiLookup
	if cfg.CHF.IMSILookup != "" {
		imsi = newIMSILookup(cfg.CHF.IMSILookup)
	}
	return &server{
		cfg: cfg, log: log, m: m, chf: chf, imsi: imsi, mo: mapOptionsOf(cfg),
		store:   newSessionStore(cfg.Sessions.Max, cfg.Sessions.MaxIdle.D()),
		peers:   map[string]*dia.Peer{},
		refused: map[string]uint64{},
		id: dia.Identity{
			OriginHost:       cfg.Diameter.OriginHost,
			OriginRealm:      cfg.Diameter.OriginRealm,
			ProductName:      cfg.Diameter.ProductName,
			OriginStateID:    uint32(time.Now().Unix()),
			SupportedVendors: []uint32{dia.Vendor3GPP},
			// cdp routes Ro by (application 4, vendor 10415) from the
			// Vendor-Specific-Application-Id and by plain application 4;
			// announcing both serves either lookup.
			AuthAppIDs: []uint32{dia.AppCreditControl},
			VendorApps: []dia.VendorApp{{VendorID: dia.Vendor3GPP, AuthAppID: dia.AppCreditControl}},
		},
	}
}

// accept is the CER check: the Origin-Host must be allowed and the peer
// must offer Diameter Credit-Control.
func (s *server) accept(remote dia.PeerInfo, _ *dia.Message) (uint32, string) {
	allowed := false
	for _, p := range s.cfg.Diameter.AllowedPeers {
		allowed = allowed || dia.EqualIdentity(p, remote.OriginHost)
	}
	if !allowed {
		return dia.ResultUnknownPeer, "peer not in the gateway's allowed list"
	}
	if !remote.Supports(dia.AppCreditControl) {
		return dia.ResultNoCommonApplication, "the gateway serves only Diameter Credit-Control (application 4)"
	}
	return dia.ResultSuccess, ""
}

// serveConn runs one inbound connection: CER/CEA, then the peer until it
// goes away.
func (s *server) serveConn(ctx context.Context, conn net.Conn) {
	opts := dia.PeerOptions{
		Watchdog:       s.cfg.Diameter.Watchdog.D(),
		MaxMessageSize: s.cfg.Diameter.MaxMessageSize,
		Handler:        s,
		Logger:         s.log,
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	p, err := dia.Accept(cctx, conn, s.id, opts, s.accept)
	cancel()
	if err != nil {
		var ce *dia.CapabilitiesError
		if errors.As(err, &ce) {
			s.log.Warn("Diameter peer refused", "addr", conn.RemoteAddr().String(), "origin_host", ce.Peer.OriginHost,
				"result", ce.ResultCode, "reason", ce.ErrorMessage)
		} else {
			s.log.Warn("Diameter capabilities exchange failed", "addr", conn.RemoteAddr().String(), "err", err)
		}
		return
	}
	key := strings.ToLower(p.Remote().OriginHost)
	s.mu.Lock()
	old := s.peers[key]
	s.peers[key] = p
	s.mu.Unlock()
	if old != nil {
		s.log.Info("Diameter peer reconnected; closing its previous connection", "origin_host", p.Remote().OriginHost)
		_ = old.Close()
	}
	s.log.Info("Diameter peer connected", "origin_host", p.Remote().OriginHost, "addr", conn.RemoteAddr().String(),
		"product", p.Remote().ProductName)
	err = p.Run(ctx)
	s.mu.Lock()
	if s.peers[key] == p {
		delete(s.peers, key)
	}
	s.mu.Unlock()
	s.log.Info("Diameter peer disconnected", "origin_host", p.Remote().OriginHost, "err", err)
}

// peer returns the open connection to an Origin-Host.
func (s *server) peer(originHost string) *dia.Peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peers[strings.ToLower(originHost)]
}

// allPeers lists the open connections.
func (s *server) allPeers() []*dia.Peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*dia.Peer, 0, len(s.peers))
	for _, p := range s.peers {
		out = append(out, p)
	}
	return out
}

// ServeDiameter answers application requests (base requests are handled by
// the peer).
func (s *server) ServeDiameter(ctx context.Context, p *dia.Peer, req *dia.Message) *dia.Message {
	if req.AppID != dia.AppCreditControl {
		return p.Answer(req, dia.ResultApplicationUnsupported)
	}
	if req.Code != dia.CmdCreditControl {
		return p.Answer(req, dia.ResultCommandUnsupported, dia.Unsigned32(dia.CodeAuthApplicationID, dia.AppCreditControl))
	}
	return s.creditControl(ctx, p, req)
}

// exchange is what the per-request log line and counters need.
type exchange struct {
	cr    *creditRequest
	sub   subscriber
	res   *chfResult
	ans   answer
	start time.Time
	local bool // answered without asking a CHF
	// resource is the charging data resource an event charged as a short
	// session (chf.event_as_session) opened, for its record.
	resource string
}

func (s *server) creditControl(ctx context.Context, p *dia.Peer, req *dia.Message) *dia.Message {
	x := exchange{start: time.Now()}
	cr, err := parseCCR(req)
	x.cr = cr
	if err != nil {
		var ce *ccrError
		if !errors.As(err, &ce) {
			ce = &ccrError{Code: dia.ResultUnableToComply, Reason: err.Error()}
		}
		x.ans = answer{ResultCode: ce.Code, Reason: ce.Reason}
		x.local = true
		s.record(x)
		a := s.cca(p, req, cr, x.ans)
		a.AVPs = append(a.AVPs, dia.Group(dia.CodeFailedAVP, ce.AVP), dia.UTF8String(dia.CodeErrorMessage, ce.Reason))
		return a
	}
	if cr.OriginHost == "" {
		cr.OriginHost = p.Remote().OriginHost
	}

	key := replayKey(cr.SessionID, cr.RequestNumber)
	budget, cancel := context.WithTimeout(ctx, s.cfg.CHF.TotalBudget.D())
	defer cancel()
	if prev, dup := s.store.beginReplay(key, budget.Done()); dup {
		if prev == nil {
			prev = &answer{ResultCode: dia.ResultUnableToDeliver, Reason: "duplicate of a request still in progress"}
		}
		s.log.Info("ccr retransmission answered from cache", "session", cr.SessionID,
			"type", requestTypeName(cr.RequestType), "number", cr.RequestNumber, "result", prev.ResultCode)
		return s.cca(p, req, cr, *prev)
	}

	switch cr.RequestType {
	case dia.CCEvent:
		x = s.event(budget, x)
	case dia.CCInitial:
		x = s.initial(budget, x)
	default:
		x = s.update(budget, x)
	}
	// Answers that depend on reaching a CHF are not replayed: a
	// retransmission gets another try.
	if x.ans.ResultCode == dia.ResultUnableToDeliver || x.ans.ResultCode == dia.ResultTooBusy {
		s.store.finishReplay(key, nil, time.Now())
	} else {
		a := x.ans
		s.store.finishReplay(key, &a, time.Now())
	}
	s.record(x)
	return s.cca(p, req, cr, x.ans)
}

// cca builds the Credit-Control-Answer (RFC 4006 §3.2).
func (s *server) cca(p *dia.Peer, req *dia.Message, cr *creditRequest, a answer) *dia.Message {
	m := p.Answer(req, a.ResultCode, dia.Unsigned32(dia.CodeAuthApplicationID, dia.AppCreditControl))
	if cr != nil && cr.RequestType != 0 {
		m.AVPs = append(m.AVPs,
			dia.Enumerated(dia.CodeCCRequestType, int32(cr.RequestType)),
			dia.Unsigned32(dia.CodeCCRequestNumber, cr.RequestNumber))
	}
	m.AVPs = append(m.AVPs, a.MSCC...)
	if a.CCFH != nil {
		if cr != nil && cr.RequestType == dia.CCEvent {
			// Direct-Debiting-Failure-Handling: TERMINATE_OR_BUFFER (0) or
			// CONTINUE (1).
			v := uint32(0)
			if *a.CCFH == 1 {
				v = 1
			}
			m.AVPs = append(m.AVPs, dia.Enumerated(dia.CodeDirectDebitingFailureHandling, int32(v)))
		} else {
			m.AVPs = append(m.AVPs, dia.Enumerated(dia.CodeCreditControlFailureHandling, int32(*a.CCFH)))
		}
	}
	if a.ResultCode >= 3000 && a.ResultCode < 4000 && a.Reason != "" {
		m.AVPs = append(m.AVPs, dia.UTF8String(dia.CodeErrorMessage, a.Reason))
	}
	return m
}

// event charges an Immediate Event Charging request (an SMS): one Create
// with oneTimeEvent (TS 32.290 §5.2.2.3, TS 32.274 §6.5.3).
func (s *server) event(ctx context.Context, x exchange) exchange {
	cr := x.cr
	if cr.RequestedAction != nil && *cr.RequestedAction != dia.ActionDirectDebiting {
		x.ans = answer{ResultCode: dia.ResultUnableToComply, Reason: "only DIRECT_DEBITING events are supported"}
		x.local = true
		return x
	}
	sub, bad := s.chargedSubscriber(ctx, cr)
	x.sub = sub
	if bad != nil {
		x.ans = *bad
		x.local = bad.ResultCode == dia.ResultUserUnknown
		s.recordEvent(cr, x, time.Now())
		return x
	}
	if s.cfg.CHF.EventAsSession {
		x = s.eventAsSession(ctx, x)
		s.recordEvent(cr, x, time.Now())
		return x
	}
	one := uint32(0)
	body := buildChargingRequest(s.cfg, cr, sub, requestOptions{Seq: 1, LocalSeq: &one, Now: time.Now()})
	res := s.chf.create(ctx, mustJSON(body))
	x.res = &res
	// An event leaves no resource to close (TS 32.290 §5.2.2.3); a
	// Location in the answer, if any, is ignored.
	x.ans = mapResultWith(cr, res, s.mo)
	s.recordEvent(cr, x, time.Now())
	return x
}

// eventAsSession charges an event as a short session (chf.event_as_session):
// a Create asking for its units (and with chf.grant_by_update an Update),
// then a Release reporting them used. The event is charged when the
// Release is accepted.
func (s *server) eventAsSession(ctx context.Context, x exchange) exchange {
	cr := x.cr
	ask := *cr
	ask.RequestType = dia.CCInitial
	ask.MSCC = nil
	use := *cr
	use.RequestType = dia.CCTermination
	use.MSCC = nil
	for _, m := range cr.MSCC {
		u := m.RSU
		if len(m.USU) > 0 {
			u = &m.USU[0]
		}
		if u == nil || u.empty() {
			continue
		}
		a, b := m, m
		a.RSU, a.USU = withExtra(*u, s.cfg.CHF.EventExtraUnits), nil
		b.RSU, b.USU = nil, []units{*u}
		ask.MSCC = append(ask.MSCC, a)
		use.MSCC = append(use.MSCC, b)
	}
	tmp := &session{id: cr.SessionID, sub: x.sub, seq: 1}
	body := buildChargingRequest(s.cfg, &ask, x.sub, requestOptions{Seq: 1, LocalSeq: &tmp.localSeq, Now: time.Now()})
	res := s.chf.create(ctx, mustJSON(body))
	x.res = &res
	grant, grantRes := s.grant(ctx, &ask, res, tmp)
	if grantRes != nil {
		x.res = grantRes
	}
	tmp.apiRoot, tmp.rootSource, tmp.resourceURI = res.APIRoot, rootSource(s.chf, res.APIRoot), res.Location
	x.resource = res.Location
	if grant.ResultCode != dia.ResultSuccess || res.Location == "" {
		if grant.ResultCode == dia.ResultSuccess {
			grant = answer{ResultCode: dia.ResultUnableToComply, Reason: fmt.Sprintf("CHF answered %d without a Location", res.Status)}
		}
		if res.Location != "" {
			go s.releaseOrphan(res, cr, x.sub, tmp.seq+1)
		}
		x.ans = grant
		return x
	}
	tmp.seq++
	body = buildChargingRequest(s.cfg, &use, x.sub, requestOptions{Seq: tmp.seq, LocalSeq: &tmp.localSeq, Now: time.Now()})
	rel := s.chf.session(ctx, "release", tmp, mustJSON(body))
	x.res = &rel
	if a := mapResultWith(&use, rel, s.mo); a.ResultCode != dia.ResultSuccess {
		// Not debited: the charging system is as good as unreachable.
		x.ans = a
		return x
	}
	// The answer is an event's: the units debited, not those reserved.
	mscc, _, _ := msccFromInformation(cr, nil, s.mo)
	x.ans = answer{ResultCode: dia.ResultSuccess, MSCC: mscc, CCFH: grant.CCFH}
	return x
}

// withExtra is u asking for n more of its unit (chf.event_extra_units).
func withExtra(u units, n uint32) *units {
	if n == 0 {
		return &u
	}
	switch {
	case u.Service != nil:
		v := *u.Service + uint64(n)
		u.Service = &v
	case u.Time != nil:
		v := *u.Time + n
		u.Time = &v
	case u.Total != nil:
		v := *u.Total + uint64(n)
		u.Total = &v
	}
	return &u
}

// grant maps a Create's answer for cr; with chf.grant_by_update, a Create
// that granted nothing is followed at once by an Update asking for the same
// units (on the resource it opened, sess.seq counting), whose grant is the
// answer. The Update's result is returned too when one was sent.
func (s *server) grant(ctx context.Context, cr *creditRequest, res chfResult, sess *session) (answer, *chfResult) {
	if !s.cfg.CHF.GrantByUpdate || res.Location == "" || res.Status >= 300 || !grantsNothing(res) {
		return mapResultWith(cr, res, s.mo), nil
	}
	sess.apiRoot, sess.rootSource, sess.resourceURI = res.APIRoot, rootSource(s.chf, res.APIRoot), res.Location
	sess.seq++
	body := buildChargingRequest(s.cfg, cr, sess.sub, requestOptions{Seq: sess.seq, LocalSeq: &sess.localSeq,
		Now: time.Now(), ZeroUsage: true})
	upd := s.chf.session(ctx, "update", sess, mustJSON(body))
	return mapResultWith(cr, upd, s.mo), &upd
}

// grantsNothing: a successful answer without a grant for any rating group.
func grantsNothing(res chfResult) bool {
	var body ChargingDataResponse
	if len(res.Body) > 0 && json.Unmarshal(res.Body, &body) != nil {
		return false
	}
	for _, m := range body.MultipleUnitInformation {
		if !m.GrantedUnit.empty() {
			return false
		}
	}
	return true
}

// recordEvent writes an event's record: an SMS charged (debited) or not.
func (s *server) recordEvent(cr *creditRequest, x exchange, now time.Time) {
	if s.records == nil {
		return
	}
	u := startUsage(cr, now)
	u.RCInitial = rc(x.ans.ResultCode)
	if x.ans.ResultCode == dia.ResultSuccess {
		u.Granted = grantedOf(x.ans.MSCC)
		if u.Granted == 0 {
			u.Granted = u.Requested
		}
		u.Used = u.Requested // DIRECT_DEBITING: the units asked for are debited
	} else {
		u.Used = 0
	}
	l := u.line(s, &session{id: cr.SessionID, resourceURI: x.resource}, now, setupResult(x.ans.ResultCode), reasonOf(x.ans), 0)
	if x.res != nil {
		l.CHF = x.res.APIRoot
	}
	s.writeRecord(l)
}

// reasonOf is the record's reason for an answer other than success.
func reasonOf(a answer) string {
	if a.ResultCode == dia.ResultSuccess {
		return ""
	}
	return a.Reason
}

// initial opens a session with Create (TS 32.290 §5.2.2.2.1).
func (s *server) initial(ctx context.Context, x exchange) exchange {
	cr := x.cr
	sub, bad := s.chargedSubscriber(ctx, cr)
	x.sub = sub
	if bad != nil {
		x.ans = *bad
		x.local = bad.ResultCode == dia.ResultUserUnknown
		return x
	}
	sess, err := s.store.create(cr.SessionID, cr.OriginHost, time.Now())
	if err != nil {
		code := dia.ResultUnableToComply
		if err == errTooMany {
			code = dia.ResultTooBusy
		}
		x.ans = answer{ResultCode: code, Reason: err.Error()}
		x.local = true
		return x
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	sess.sub = sub
	sess.seq = 1
	sess.usage = startUsage(cr, x.start)
	notify := ""
	if s.cfg.Notify.URI != "" {
		notify = strings.TrimRight(s.cfg.Notify.URI, "/") + "/nchf-notify/" + sess.token
	}
	body := buildChargingRequest(s.cfg, cr, sub, requestOptions{Seq: 1, LocalSeq: &sess.localSeq, NotifyURI: notify, Now: time.Now()})
	res := s.chf.create(ctx, mustJSON(body))
	x.res = &res
	var upd *chfResult
	x.ans, upd = s.grant(ctx, cr, res, sess)
	if upd != nil {
		x.res = upd
	}
	if x.ans.ResultCode == dia.ResultSuccess && res.Location == "" {
		x.ans = answer{ResultCode: dia.ResultUnableToComply, Reason: fmt.Sprintf("CHF answered %d without a Location", res.Status)}
	}
	sess.usage.RCInitial = rc(x.ans.ResultCode)
	if x.ans.ResultCode != dia.ResultSuccess {
		s.store.remove(sess)
		sess.apiRoot = res.APIRoot
		s.writeRecord(sess.usage.line(s, sess, time.Now(), setupResult(x.ans.ResultCode), reasonOf(x.ans), 0))
		if res.Location != "" {
			// The CHF opened a resource but the call is refused: the S-CSCF
			// will not send a CCR-Termination, so release it here.
			go s.releaseOrphan(res, cr, sub, sess.seq+1)
		}
		return x
	}
	sess.apiRoot, sess.rootSource = res.APIRoot, rootSource(s.chf, res.APIRoot)
	sess.resourceURI, sess.failover = res.Location, x.ans.Failover
	sess.window = windowOf(x.ans.MSCC)
	sess.usage.Granted = grantedOf(x.ans.MSCC)
	sess.touch(time.Now())
	s.keep(sess, cr, x.ans)
	return x
}

// keep remembers the answer to a session's request and saves the session
// (state.dir) before the answer goes out. The caller holds sess.mu.
func (s *server) keep(sess *session, cr *creditRequest, a answer) {
	sess.lastNumber, sess.lastAnswer = cr.RequestNumber, &a
	if err := s.store.save(sess); err != nil {
		s.m.inc("easyims_chfgw_state_errors_total")
		s.log.Warn("charging session not saved: a restart now would lose it", "session", sess.id, "err", err)
	}
}

// update reports usage and asks for more (Update), or closes the session
// (Release) (TS 32.290 §5.2.2.2.2, §5.2.2.2.3).
func (s *server) update(ctx context.Context, x exchange) exchange {
	cr := x.cr
	sess := s.store.get(cr.SessionID)
	if sess == nil {
		x.ans = answer{ResultCode: dia.ResultUnknownSessionID, Reason: "no open charging session"}
		x.local = true
		return x
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	x.sub = sess.sub
	if sess.closed {
		x.ans = answer{ResultCode: dia.ResultUnknownSessionID, Reason: "charging session already closed"}
		x.local = true
		return x
	}
	op := "update"
	if cr.RequestType == dia.CCTermination {
		op = "release"
	}
	sess.seq++
	reauth := sess.reauth.Swap(false)
	body := buildChargingRequest(s.cfg, cr, sess.sub, requestOptions{Seq: sess.seq, LocalSeq: &sess.localSeq,
		Reauth: reauth, Now: time.Now()})
	res := s.chf.session(ctx, op, sess, mustJSON(body))
	x.res = &res
	x.ans = mapResultWith(cr, res, s.mo)
	now := time.Now()
	sess.touch(now)
	switch {
	case op == "release":
		if x.ans.ResultCode == dia.ResultUnableToDeliver || x.ans.ResultCode == dia.ResultTooBusy {
			s.log.Warn("CHF unreachable for Release; dropping the session (the CHF's own supervision ends it)",
				"session", sess.id, "chf", sess.apiRoot)
		}
		s.store.remove(sess)
		sess.usage.CCRs++
		sess.usage.Used += usedOf(cr)
		s.writeRecord(sess.usage.line(s, sess, now, sess.usage.closingResult(), reasonOf(x.ans), rc(x.ans.ResultCode)))
	case x.ans.ResultCode == dia.ResultUnknownSessionID:
		s.store.remove(sess)
		sess.usage.noteUpdate(cr, x.ans)
		s.writeRecord(sess.usage.line(s, sess, now, sess.usage.closingResult(), "the CHF no longer has the session: "+x.ans.Reason, 0))
	case x.ans.ResultCode == dia.ResultSuccess:
		sess.window = windowOf(x.ans.MSCC)
		sess.usage.noteUpdate(cr, x.ans)
		s.keep(sess, cr, x.ans)
	default:
		if reauth && (x.ans.ResultCode == dia.ResultUnableToDeliver || x.ans.ResultCode == dia.ResultTooBusy) {
			sess.reauth.Store(true) // still owed
		}
		sess.usage.noteUpdate(cr, x.ans)
		s.keep(sess, cr, x.ans)
	}
	return x
}

// releaseIdle releases a session the gateway gives up on (idle beyond its
// limit, or found so at start) on its CHF, and records it. Its used units
// are unknown: the Release reports none.
func (s *server) releaseIdle(ctx context.Context, sess *session, result string) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	now := time.Now()
	sess.seq++
	body := &ChargingDataRequest{
		SubscriberIdentifier:     sess.sub.ID,
		NFConsumerIdentification: consumerIdentification(s.cfg, sess.usage.Context),
		InvocationTimeStamp:      dateTime(now),
		InvocationSequenceNumber: sess.seq,
		ServiceSpecificationInfo: sess.usage.Context,
		Triggers:                 []Trigger{{TriggerType: "FINAL", TriggerCategory: "IMMEDIATE_REPORT"}},
	}
	rctx, cancel := context.WithTimeout(ctx, s.cfg.CHF.TotalBudget.D())
	defer cancel()
	res := s.chf.session(rctx, "release", sess, mustJSON(body))
	a := mapResultWith(&creditRequest{RequestType: dia.CCTermination}, res, s.mo)
	s.store.remove(sess)
	why := "no request from the S-CSCF for longer than the session's idle limit"
	if result == chargingrec.ResultReleased {
		why = "found idle beyond its limit when the gateway started"
	}
	s.log.Info("released an idle charging session on its CHF", "session", sess.id, "chf", sess.apiRoot,
		"http", res.Status, "result", a.ResultCode, "why", why)
	s.writeRecord(sess.usage.line(s, sess, now, result, why, rc(a.ResultCode)))
}

// releaseOrphan releases a resource no Diameter session will close. The
// subscriber goes with it: free5GC's CHF finds the session by it.
func (s *server) releaseOrphan(res chfResult, cr *creditRequest, sub subscriber, seq uint32) {
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.CHF.TotalBudget.D())
	defer cancel()
	body := &ChargingDataRequest{
		SubscriberIdentifier:     sub.ID,
		NFConsumerIdentification: consumerIdentification(s.cfg, cr.ServiceContextID),
		InvocationTimeStamp:      dateTime(time.Now()),
		InvocationSequenceNumber: seq,
		ServiceSpecificationInfo: cr.ServiceContextID,
		Triggers:                 []Trigger{{TriggerType: "FINAL", TriggerCategory: "IMMEDIATE_REPORT"}},
	}
	tmp := &session{apiRoot: res.APIRoot, rootSource: rootSource(s.chf, res.APIRoot), resourceURI: res.Location}
	r := s.chf.session(ctx, "release", tmp, mustJSON(body))
	s.log.Info("released unused charging resource", "session", cr.SessionID, "chf", res.APIRoot, "http", r.Status)
}

func rootSource(c *chfClient, uri string) string {
	for _, r := range c.apiRoots() {
		if r.URI == uri {
			return r.Source
		}
	}
	return "static"
}

// record writes the exchange's log line and counters.
func (s *server) record(x exchange) {
	typ := "unknown"
	sessionID := ""
	if x.cr != nil {
		typ = requestTypeName(x.cr.RequestType)
		sessionID = x.cr.SessionID
	}
	code := x.ans.ResultCode
	unreachable := x.res != nil && (code == dia.ResultUnableToDeliver || code == dia.ResultTooBusy)
	s.m.inc("easyims_chfgw_ccr_total", "request_type", typ, "result_code", fmt.Sprint(code))
	s.omu.Lock()
	switch {
	case code == dia.ResultSuccess:
		s.granted++
	case unreachable:
		s.unreachable++
	default:
		s.refused[fmt.Sprint(code)]++
	}
	s.omu.Unlock()
	attrs := []any{"session", sessionID, "type", typ}
	if x.sub.ID != "" {
		attrs = append(attrs, "subscriber", x.sub.masked())
	}
	if x.res != nil {
		attrs = append(attrs, "chf", x.res.APIRoot, "http", x.res.Status)
		if x.res.Failovers > 0 {
			attrs = append(attrs, "failovers", x.res.Failovers)
		}
		if unreachable {
			s.m.inc("easyims_chfgw_unreachable_total", "request_type", typ)
		}
	}
	attrs = append(attrs, "result", code, "latency_ms", time.Since(x.start).Milliseconds())
	if x.ans.Reason != "" && code != dia.ResultSuccess {
		attrs = append(attrs, "reason", x.ans.Reason)
	}
	level := slog.LevelInfo
	if x.res != nil && (code == dia.ResultUnableToDeliver || code == dia.ResultTooBusy) {
		level = slog.LevelWarn
	}
	s.log.Log(context.Background(), level, "ccr", attrs...)
}

// outcomes are the answer totals for /v1/status.
func (s *server) outcomes() (granted, unreachable uint64, refused map[string]uint64) {
	s.omu.Lock()
	defer s.omu.Unlock()
	refused = make(map[string]uint64, len(s.refused))
	for k, v := range s.refused {
		refused[k] = v
	}
	return s.granted, s.unreachable, refused
}

// sendToPeer sends a RAR or ASR for a session to the S-CSCF that opened it
// and returns the answer's Result-Code.
func (s *server) sendToPeer(ctx context.Context, sess *session, code uint32, extra ...dia.AVP) (uint32, error) {
	p := s.peer(sess.peer)
	if p == nil {
		return 0, fmt.Errorf("Diameter peer %s is not connected", sess.peer)
	}
	avps := []dia.AVP{
		dia.UTF8String(dia.CodeDestinationRealm, p.Remote().OriginRealm),
		dia.UTF8String(dia.CodeDestinationHost, p.Remote().OriginHost),
		dia.Unsigned32(dia.CodeAuthApplicationID, dia.AppCreditControl),
	}
	req := p.NewRequest(code, dia.AppCreditControl, true, sess.id, append(avps, extra...)...)
	ans, err := p.Request(ctx, req)
	if err != nil {
		return 0, err
	}
	rc, ok := ans.ResultCode()
	if !ok {
		return 0, errors.New("answer without Result-Code")
	}
	return rc, nil
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // the request types always marshal
	}
	return b
}

// shutdown says goodbye to every peer (DPR, cause REBOOTING).
func (s *server) shutdown(ctx context.Context) {
	var wg sync.WaitGroup
	for _, p := range s.allPeers() {
		wg.Add(1)
		go func(p *dia.Peer) {
			defer wg.Done()
			_ = p.Disconnect(ctx, dia.DisconnectRebooting)
		}(p)
	}
	wg.Wait()
}
