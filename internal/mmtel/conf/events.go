package conf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Events is the conference's own SIP user agent, on loopback UDP behind
// the TAS: it answers SUBSCRIBE for the conference event package (RFC 4575,
// TS 24.147 §5.3.3) and REFER sent outside the conference call (TS 24.147
// §5.3.1.5.3), and keeps their dialogs to send NOTIFYs.
type Events struct {
	ctl       *Controller
	calls     *Calls
	conn      *net.UDPConn
	addr      string
	focusHost string
	log       *slog.Logger
	// Count is called for counters: name plus label pairs.
	Count func(name string, labels ...string)

	mu      sync.Mutex
	subs    map[string]*subscription // by Call-ID + local tag
	answers map[string]cachedAnswer  // responses, for retransmitted requests
	txns    map[string]*notifyTxn    // NOTIFYs in flight, by branch
	now     func() time.Time
	ctx     context.Context
}

type subscription struct {
	key, room, event, referID   string
	callID, localTag, remoteTag string
	localURI, remoteURI, target string
	routes                      []string
	cseq, version               int
	expires                     time.Time
	gone                        bool
}

type cachedAnswer struct {
	b  []byte
	at time.Time
}

type notifyTxn struct {
	done  chan struct{}
	sub   string
	final bool
}

const (
	subMin     = 60
	subMax     = 3600
	subDefault = 3600
	maxSubs    = 4096
)

// NewEvents listens on addr (host:port, UDP).
func NewEvents(addr, focusHost string, ctl *Controller, calls *Calls, log *slog.Logger) (*Events, error) {
	ua, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp", ua)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	e := &Events{ctl: ctl, calls: calls, conn: conn, addr: conn.LocalAddr().String(), focusHost: focusHost, log: log,
		subs: map[string]*subscription{}, answers: map[string]cachedAnswer{}, txns: map[string]*notifyTxn{}, now: time.Now,
		ctx: context.Background()}
	return e, nil
}

// Addr is the address it listens on.
func (e *Events) Addr() string { return e.addr }

// Subscriptions counts the live conference-event subscriptions.
func (e *Events) Subscriptions() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, s := range e.subs {
		if s.event == "conference" && !s.gone {
			n++
		}
	}
	return n
}

func (e *Events) count(name string, labels ...string) {
	if e.Count != nil {
		e.Count(name, labels...)
	}
}

// Serve reads requests until ctx ends.
func (e *Events) Serve(ctx context.Context) error {
	e.ctx = ctx
	go func() {
		<-ctx.Done()
		_ = e.conn.Close()
	}()
	go e.housekeeping(ctx)
	buf := make([]byte, 65535)
	for {
		n, from, err := e.conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		m, err := parseSIP(append([]byte(nil), buf[:n]...))
		if err != nil {
			continue
		}
		e.handle(m, from)
	}
}

// Close stops listening.
func (e *Events) Close() error { return e.conn.Close() }

func (e *Events) send(b []byte, to *net.UDPAddr) {
	if _, err := e.conn.WriteToUDP(b, to); err != nil {
		e.log.Debug("conference events: send", "to", to, "err", err)
	}
}

func topBranch(m *sipMsg) string {
	v := m.all("via")
	if len(v) == 0 {
		return ""
	}
	_, params, _ := strings.Cut(v[0], ";")
	return headerParam(";"+params, "branch")
}

func (e *Events) handle(m *sipMsg, from *net.UDPAddr) {
	if !m.request {
		e.onResponse(m)
		return
	}
	if m.method == "ACK" {
		return
	}
	key := topBranch(m) + "|" + m.method + "|" + m.get("call-id")
	e.mu.Lock()
	if a, ok := e.answers[key]; ok {
		e.mu.Unlock()
		e.send(a.b, from)
		return
	}
	e.mu.Unlock()
	reply := func(code int, reason, toTag string, extra []sipHeader) {
		b := response(m, code, reason, toTag, extra, "", nil)
		e.mu.Lock()
		e.answers[key] = cachedAnswer{b, e.now()}
		e.mu.Unlock()
		e.send(b, from)
		e.count("easyims_mmtel_conference_events_total", "method", m.method, "code", strconv.Itoa(code))
	}
	switch m.method {
	case "SUBSCRIBE":
		e.onSubscribe(m, reply)
	case "REFER":
		e.onRefer(m, reply)
	case "OPTIONS":
		reply(200, "OK", "", []sipHeader{{"Allow", "SUBSCRIBE, REFER, OPTIONS"}, {"Allow-Events", "conference, refer"}})
	case "NOTIFY", "BYE", "CANCEL", "PRACK", "UPDATE", "INFO":
		reply(481, "Call/Transaction Does Not Exist", "", nil)
	default:
		reply(405, "Method Not Allowed", "", []sipHeader{{"Allow", "SUBSCRIBE, REFER, OPTIONS"}})
	}
}

func (e *Events) confURI(room string) string { return "sip:" + room + "@" + e.focusHost }

// newSub makes the dialog of an initial SUBSCRIBE or REFER.
func (e *Events) newSub(m *sipMsg, room, event string) *subscription {
	s := &subscription{room: room, event: event, callID: m.get("call-id"), localTag: newID("")[:16],
		remoteTag: headerParam(m.get("from"), "tag"), localURI: nameAddrURI(m.get("to")), remoteURI: nameAddrURI(m.get("from")),
		target: nameAddrURI(m.get("contact")), routes: m.all("record-route")}
	if s.target == "" {
		s.target = s.remoteURI
	}
	s.key = s.callID + "|" + s.localTag
	return s
}

func (e *Events) find(m *sipMsg) *subscription {
	tag := headerParam(m.get("to"), "tag")
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.subs[m.get("call-id")+"|"+tag]
	if s == nil || s.gone {
		return nil
	}
	return s
}

func eventName(v string) (string, string) {
	name, params, _ := strings.Cut(v, ";")
	return strings.ToLower(strings.TrimSpace(name)), headerParam(";"+params, "id")
}

func (e *Events) onSubscribe(m *sipMsg, reply func(int, string, string, []sipHeader)) {
	ev, _ := eventName(m.get("event"))
	if ev != "conference" {
		reply(489, "Bad Event", "", []sipHeader{{"Allow-Events", "conference"}})
		return
	}
	exp := subDefault
	if v := strings.TrimSpace(m.get("expires")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			reply(400, "Bad Expires", "", nil)
			return
		}
		exp = min(n, subMax)
		if exp > 0 && exp < subMin {
			exp = subMin
		}
	}
	contact := []sipHeader{{"Expires", strconv.Itoa(exp)}}
	if headerParam(m.get("to"), "tag") != "" {
		s := e.find(m)
		if s == nil || s.event != "conference" {
			reply(481, "Subscription Does Not Exist", "", nil)
			return
		}
		reply(200, "OK", "", append(contact, sipHeader{"Contact", "<" + e.confURI(s.room) + ">"}))
		e.mu.Lock()
		s.expires = e.now().Add(time.Duration(exp) * time.Second)
		e.mu.Unlock()
		e.notifyConference(s, exp == 0)
		return
	}
	room := uriUser(m.ruri)
	if !e.ctl.Exists(room) {
		reply(404, "Conference Not Found", "", nil)
		return
	}
	e.mu.Lock()
	full := len(e.subs) >= maxSubs
	e.mu.Unlock()
	if full {
		reply(503, "Service Unavailable", "", []sipHeader{{"Retry-After", "60"}})
		return
	}
	s := e.newSub(m, room, "conference")
	s.expires = e.now().Add(time.Duration(exp) * time.Second)
	e.mu.Lock()
	e.subs[s.key] = s
	e.mu.Unlock()
	reply(200, "OK", s.localTag, append(contact, sipHeader{"Contact", "<" + e.confURI(room) + ">"}))
	e.log.Info("conference: subscription", "conference", room, "subscriber", s.remoteURI, "expires", exp)
	e.notifyConference(s, exp == 0)
}

// RoomChanged sends every subscriber of the conference its new state, or
// ends their subscriptions when it is over.
func (e *Events) RoomChanged(room string) {
	e.mu.Lock()
	var subs []*subscription
	for _, s := range e.subs {
		if s.room == room && s.event == "conference" && !s.gone {
			subs = append(subs, s)
		}
	}
	e.mu.Unlock()
	for _, s := range subs {
		e.notifyConference(s, false)
	}
}

func (e *Events) notifyConference(s *subscription, final bool) {
	info, ok := e.ctl.Info(s.room)
	state := ""
	switch {
	case !ok:
		state, final = "terminated;reason=noresource", true
	case final:
		state = "terminated;reason=timeout"
	default:
		left := int(s.expires.Sub(e.now()).Seconds())
		state = "active;expires=" + strconv.Itoa(max(left, 0))
	}
	e.mu.Lock()
	s.version++
	v := s.version
	e.mu.Unlock()
	e.notify(s, "conference", state, ConfInfoType, conferenceInfo(info, v, e.focusHost), final)
}

// onRefer: an out-of-dialog REFER to the conference URI. Refer-To with
// method=BYE removes that participant; otherwise the focus dials it,
// taking over the call named in a Replaces header.
func (e *Events) onRefer(m *sipMsg, reply func(int, string, string, []sipHeader)) {
	room := uriUser(m.ruri)
	if s := e.find(m); s != nil {
		room = s.room
	} else if headerParam(m.get("to"), "tag") != "" {
		reply(481, "Call/Transaction Does Not Exist", "", nil)
		return
	}
	if !e.ctl.Exists(room) {
		reply(404, "Conference Not Found", "", nil)
		return
	}
	referTo := m.get("refer-to")
	if referTo == "" {
		reply(400, "Missing Refer-To", "", nil)
		return
	}
	target, method, replaces := parseReferTo(referTo)
	if target == "" {
		reply(400, "Bad Refer-To", "", nil)
		return
	}
	me := firstURI(m.get("p-asserted-identity"))
	if me == "" {
		me = nameAddrURI(m.get("from"))
	}
	noSub := strings.EqualFold(strings.TrimSpace(m.get("refer-sub")), "false")
	s := e.newSub(m, room, "refer")
	n, _ := m.cseq()
	s.referID = strconv.Itoa(n)
	s.expires = e.now().Add(2 * time.Minute)
	extra := []sipHeader{{"Contact", "<" + e.confURI(room) + ">"}}
	if noSub {
		extra = append(extra, sipHeader{"Refer-Sub", "false"})
	} else {
		e.mu.Lock()
		e.subs[s.key] = s
		e.mu.Unlock()
	}
	reply(202, "Accepted", s.localTag, extra)
	finish := func(code int) {
		if noSub {
			return
		}
		e.notifyRefer(s, code)
	}
	if !noSub {
		e.notifyRefer(s, 100)
	}
	go func() {
		ctx := e.ctx
		if method == "BYE" {
			if e.ctl.Remove(ctx, room, target) {
				finish(200)
			} else {
				finish(404)
			}
			return
		}
		callID, _, _ := strings.Cut(replaces, ";")
		peer := e.calls.Peer(callID, me)
		if peer == "" {
			peer = target
		}
		if err := e.ctl.Invite(ctx, room, "", me, peer, replaces, finish); err != nil {
			code := 403
			if errors.Is(err, ErrFull) {
				code = 486
			} else if errors.Is(err, ErrBadTarget) {
				code = 400
			}
			e.log.Info("conference: invitation refused", "conference", room, "target", peer, "err", err)
			finish(code)
		}
	}()
}

// parseReferTo splits a Refer-To value: the target URI without headers,
// the method parameter (INVITE by default) and the Replaces header.
func parseReferTo(v string) (target, method, replaces string) {
	u := nameAddrURI(v)
	method = "INVITE"
	base, headers, _ := strings.Cut(u, "?")
	parts := strings.Split(base, ";")
	target = parts[0]
	for _, p := range parts[1:] {
		k, val, _ := strings.Cut(p, "=")
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "method":
			method = strings.ToUpper(strings.TrimSpace(val))
		case "user":
			if strings.EqualFold(val, "phone") {
				target += ";user=phone"
			}
		}
	}
	for _, h := range strings.Split(headers, "&") {
		k, val, _ := strings.Cut(h, "=")
		if strings.EqualFold(k, "replaces") {
			if d, err := url.QueryUnescape(val); err == nil {
				replaces = d
			} else {
				replaces = val
			}
		}
	}
	return target, method, replaces
}

func (e *Events) notifyRefer(s *subscription, code int) {
	state := "active;expires=60"
	final := code >= 200
	if final {
		state = "terminated;reason=noresource"
	}
	frag := fmt.Sprintf("SIP/2.0 %d %s\r\n", code, reasonOf(code))
	ev := "refer"
	if s.referID != "" {
		ev += ";id=" + s.referID
	}
	e.notify(s, ev, state, "message/sipfrag;version=2.0", []byte(frag), final)
}

func reasonOf(code int) string {
	switch code {
	case 100:
		return "Trying"
	case 200:
		return "OK"
	case 400:
		return "Bad Request"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 408:
		return "Request Timeout"
	case 480:
		return "Temporarily Unavailable"
	case 486:
		return "Busy Here"
	case 603:
		return "Decline"
	}
	return "Error"
}

// notify sends a NOTIFY in the subscription's dialog and retransmits it
// until it is answered (RFC 3261 timer E on UDP).
func (e *Events) notify(s *subscription, event, state, ctype string, body []byte, final bool) {
	e.mu.Lock()
	if s.gone {
		e.mu.Unlock()
		return
	}
	s.cseq++
	cseq := s.cseq
	if final {
		s.gone = true
	}
	branch := "z9hG4bK" + newID("")[:20]
	txn := &notifyTxn{done: make(chan struct{}), sub: s.key, final: final}
	e.txns[branch] = txn
	e.mu.Unlock()

	var b bytes.Buffer
	fmt.Fprintf(&b, "NOTIFY %s SIP/2.0\r\n", s.target)
	fmt.Fprintf(&b, "Via: SIP/2.0/UDP %s;branch=%s;rport\r\nMax-Forwards: 70\r\n", e.addr, branch)
	for _, r := range s.routes {
		fmt.Fprintf(&b, "Route: %s\r\n", r)
	}
	fmt.Fprintf(&b, "From: <%s>;tag=%s\r\nTo: <%s>;tag=%s\r\nCall-ID: %s\r\nCSeq: %d NOTIFY\r\n",
		s.localURI, s.localTag, s.remoteURI, s.remoteTag, s.callID, cseq)
	fmt.Fprintf(&b, "Contact: <%s>\r\nEvent: %s\r\nSubscription-State: %s\r\nUser-Agent: EasyIMS conference events\r\n",
		e.confURI(s.room), event, state)
	fmt.Fprintf(&b, "Content-Type: %s\r\nContent-Length: %d\r\n\r\n", ctype, len(body))
	b.Write(body)
	msg := b.Bytes()

	next := s.target
	if len(s.routes) > 0 {
		next = s.routes[0]
	}
	host, port := uriHostPort(next)
	to, err := net.ResolveUDPAddr("udp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		e.log.Warn("conference events: no address for the NOTIFY's next hop", "next", next, "err", err)
		e.endTxn(branch, true)
		return
	}
	e.count("easyims_mmtel_conference_notifies_total", "event", strings.SplitN(event, ";", 2)[0])
	go func() {
		wait := 500 * time.Millisecond
		for i := 0; i < 7; i++ {
			e.send(msg, to)
			select {
			case <-txn.done:
				return
			case <-time.After(wait):
			}
			wait = min(wait*2, 4*time.Second)
		}
		e.log.Info("conference events: NOTIFY not answered; subscription dropped", "subscriber", s.remoteURI)
		e.endTxn(branch, true)
	}()
}

// endTxn finishes a NOTIFY transaction; failed drops its subscription.
func (e *Events) endTxn(branch string, failed bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.txns[branch]
	if t == nil {
		return
	}
	delete(e.txns, branch)
	select {
	case <-t.done:
	default:
		close(t.done)
	}
	if s := e.subs[t.sub]; s != nil && (failed || t.final) {
		s.gone = true
		delete(e.subs, t.sub)
	}
}

func (e *Events) onResponse(m *sipMsg) {
	if m.status < 200 {
		return
	}
	_, method := m.cseq()
	if method != "NOTIFY" {
		return
	}
	e.endTxn(topBranch(m), m.status >= 300)
}

// housekeeping ends expired subscriptions and forgets old answers.
func (e *Events) housekeeping(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := e.now()
		var expired []*subscription
		e.mu.Lock()
		for k, a := range e.answers {
			if now.Sub(a.at) > 32*time.Second {
				delete(e.answers, k)
			}
		}
		for _, s := range e.subs {
			if !s.gone && now.After(s.expires) {
				expired = append(expired, s)
			}
		}
		e.mu.Unlock()
		for _, s := range expired {
			if s.event == "conference" {
				e.notifyConference(s, true)
			} else {
				e.notifyRefer(s, 408)
			}
		}
	}
}
