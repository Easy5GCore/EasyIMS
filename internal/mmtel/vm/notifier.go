package vm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/store"
)

// Notifier is the message-waiting notifier (TS 24.606, RFC 3842, RFC
// 6665): the TAS hands it each phone's SUBSCRIBE for the message-summary
// event package (the originating iFC for SUBSCRIBE with that Event), and
// it NOTIFYs the mailbox's counts at once and on every change. It accepts
// a subscription only to the served user's own identities: the served user
// is the P-Served-User the S-CSCF set (the identity the P-CSCF asserted).
// The dialogs are kept in the database, so a restart keeps them.
type Notifier struct {
	conn    *net.UDPConn
	addr    string
	be      Backend
	resolve Resolve
	// Account is the Message-Account in every NOTIFY (the voicemail
	// number's SIP URI); also accepted as a subscription's target.
	Account string
	log     *slog.Logger
	// Count is called for counters: name plus label pairs.
	Count func(name string, labels ...string)

	mu      sync.Mutex
	subs    map[string]*subscription
	answers map[string]cachedAnswer
	txns    map[string]*notifyTxn
	now     func() time.Time
	ctx     context.Context
}

// Backend is what the voicemail side needs from the mmtel database.
type Backend interface {
	Mailbox(ctx context.Context, imsi string) (store.Mailbox, error)
	FindMailbox(ctx context.Context, identity string) (store.Mailbox, error)
	SetCounts(ctx context.Context, imsi string, newMsgs, oldMsgs, urgent int) (store.Mailbox, error)
	SetSMSSent(ctx context.Context, imsi string, n int) error
	SetPIN(ctx context.Context, imsi, hash, actor string) error
	PINResult(ctx context.Context, imsi string, ok bool, lockAfter int, lockFor time.Duration) error
	Mailboxes(ctx context.Context) ([]store.Mailbox, error)
	PutMWISub(ctx context.Context, m store.MWISub) error
	SetMWICSeq(ctx context.Context, id string, cseq int) error
	DeleteMWISub(ctx context.Context, id string) error
	MWISubs(ctx context.Context, imsi string) ([]store.MWISub, error)
	SweepMWISubs(ctx context.Context) (int, error)
}

// Resolve finds the subscriber of an identity (IMPU, tel URI or number).
type Resolve func(ctx context.Context, identity string) (imsi, msisdn string, ok bool, err error)

type subscription struct {
	store.MWISub
	gone bool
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
	subMax     = 86400
	subDefault = 3600
	maxSubs    = 100000
	// MessageSummary is the event package (RFC 3842).
	MessageSummary = "message-summary"
	summaryType    = "application/simple-message-summary"
)

// NewNotifier listens on addr (host:port, UDP).
func NewNotifier(addr string, be Backend, resolve Resolve, log *slog.Logger) (*Notifier, error) {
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
	return &Notifier{conn: conn, addr: conn.LocalAddr().String(), be: be, resolve: resolve, log: log,
		subs: map[string]*subscription{}, answers: map[string]cachedAnswer{}, txns: map[string]*notifyTxn{},
		now: time.Now, ctx: context.Background()}, nil
}

// Addr is the address it listens on.
func (n *Notifier) Addr() string { return n.addr }

func (n *Notifier) contact() string { return "<sip:mwi@" + n.addr + ">" }

func (n *Notifier) count(name string, labels ...string) {
	if n.Count != nil {
		n.Count(name, labels...)
	}
}

// Subscriptions counts the live subscriptions (of one subscriber when imsi
// is set).
func (n *Notifier) Subscriptions(imsi string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	c := 0
	for _, s := range n.subs {
		if !s.gone && (imsi == "" || s.IMSI == imsi) {
			c++
		}
	}
	return c
}

// Load reads the subscriptions kept in the database.
func (n *Notifier) Load(ctx context.Context) error {
	if _, err := n.be.SweepMWISubs(ctx); err != nil {
		return err
	}
	subs, err := n.be.MWISubs(ctx, "")
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, s := range subs {
		n.subs[s.ID] = &subscription{MWISub: s}
	}
	return nil
}

// Serve reads requests until ctx ends.
func (n *Notifier) Serve(ctx context.Context) error {
	n.ctx = ctx
	go func() {
		<-ctx.Done()
		_ = n.conn.Close()
	}()
	go n.housekeeping(ctx)
	buf := make([]byte, 65535)
	for {
		c, from, err := n.conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		m, err := parseSIP(append([]byte(nil), buf[:c]...))
		if err != nil {
			continue
		}
		n.handle(m, from)
	}
}

// Close stops listening.
func (n *Notifier) Close() error { return n.conn.Close() }

func (n *Notifier) send(b []byte, to *net.UDPAddr) {
	if _, err := n.conn.WriteToUDP(b, to); err != nil {
		n.log.Debug("mwi: send", "to", to, "err", err)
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

func (n *Notifier) handle(m *sipMsg, from *net.UDPAddr) {
	if !m.request {
		n.onResponse(m)
		return
	}
	if m.method == "ACK" {
		return
	}
	key := topBranch(m) + "|" + m.method + "|" + m.get("call-id")
	n.mu.Lock()
	if a, ok := n.answers[key]; ok {
		n.mu.Unlock()
		n.send(a.b, from)
		return
	}
	n.mu.Unlock()
	reply := func(code int, reason, toTag string, extra []sipHeader) {
		b := response(m, code, reason, toTag, extra, "", nil)
		n.mu.Lock()
		n.answers[key] = cachedAnswer{b, n.now()}
		n.mu.Unlock()
		n.send(b, from)
		n.count("easyims_mmtel_mwi_requests_total", "method", m.method, "code", strconv.Itoa(code))
	}
	switch m.method {
	case "SUBSCRIBE":
		n.onSubscribe(m, reply)
	case "OPTIONS":
		reply(200, "OK", "", []sipHeader{{"Allow", "SUBSCRIBE, OPTIONS"}, {"Allow-Events", MessageSummary}})
	case "NOTIFY", "BYE", "CANCEL", "PRACK", "UPDATE", "INFO", "REFER":
		reply(481, "Call/Transaction Does Not Exist", "", nil)
	default:
		reply(405, "Method Not Allowed", "", []sipHeader{{"Allow", "SUBSCRIBE, OPTIONS"}})
	}
}

func newTag() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// firstURI is the URI of the first entry of a list header.
func firstURI(v string) string {
	if l := splitList(v); len(l) > 0 {
		v = l[0]
	}
	return nameAddrURI(v)
}

// ownIdentity says whether a subscription's target is the served user's:
// the same number or IMSI in any form, or the voicemail account.
func (n *Notifier) ownIdentity(target, served, imsi, msisdn string) bool {
	k := store.Key(target)
	if k != "" && (k == store.Key(served) || k == msisdn || k == imsi) {
		return true
	}
	return n.Account != "" && strings.EqualFold(store.Key(n.Account), k) && k != ""
}

func (n *Notifier) onSubscribe(m *sipMsg, reply func(int, string, string, []sipHeader)) {
	name, _, _ := strings.Cut(m.get("event"), ";")
	if !strings.EqualFold(strings.TrimSpace(name), MessageSummary) {
		reply(489, "Bad Event", "", []sipHeader{{"Allow-Events", MessageSummary}})
		return
	}
	exp := subDefault
	if v := strings.TrimSpace(m.get("expires")); v != "" {
		e, err := strconv.Atoi(v)
		if err != nil || e < 0 {
			reply(400, "Bad Expires", "", nil)
			return
		}
		exp = min(e, subMax)
		if exp > 0 && exp < subMin {
			reply(423, "Interval Too Brief", "", []sipHeader{{"Min-Expires", strconv.Itoa(subMin)}})
			return
		}
	}
	hdr := []sipHeader{{"Expires", strconv.Itoa(exp)}, {"Contact", n.contact()}}
	if tag := headerParam(m.get("to"), "tag"); tag != "" {
		id := m.get("call-id") + "|" + tag
		n.mu.Lock()
		s := n.subs[id]
		if s == nil || s.gone {
			n.mu.Unlock()
			reply(481, "Subscription Does Not Exist", "", nil)
			return
		}
		s.Expires = n.now().Add(time.Duration(exp) * time.Second)
		if c := nameAddrURI(m.get("contact")); c != "" {
			s.Target = c
		}
		cp := s.MWISub
		n.mu.Unlock()
		reply(200, "OK", "", hdr)
		if exp > 0 {
			n.persist(cp)
		}
		n.notify(id, exp == 0)
		return
	}
	served := nameAddrURI(m.get("p-served-user"))
	if served == "" {
		served = firstURI(m.get("p-asserted-identity"))
	}
	if served == "" {
		reply(403, "Forbidden", "", nil)
		n.log.Info("mwi: subscription without an asserted identity refused", "target", m.ruri)
		return
	}
	ctx, cancel := context.WithTimeout(n.ctx, 3*time.Second)
	defer cancel()
	imsi, msisdn, ok, err := n.resolve(ctx, served)
	if err != nil {
		reply(500, "Server Internal Error", "", []sipHeader{{"Retry-After", "30"}})
		n.log.Error("mwi: subscriber lookup", "served", served, "err", err)
		return
	}
	if !ok {
		reply(404, "Not Found", "", nil)
		return
	}
	if !n.ownIdentity(m.ruri, served, imsi, msisdn) {
		reply(403, "Forbidden", "", nil)
		n.log.Info("mwi: subscription to another subscriber's mailbox refused", "served", served, "target", m.ruri)
		n.count("easyims_mmtel_mwi_refused_total")
		return
	}
	n.mu.Lock()
	full := len(n.subs) >= maxSubs
	n.mu.Unlock()
	if full {
		reply(503, "Service Unavailable", "", []sipHeader{{"Retry-After", "60"}})
		return
	}
	s := &subscription{MWISub: store.MWISub{IMSI: imsi, CallID: m.get("call-id"), LocalTag: newTag(),
		RemoteTag: headerParam(m.get("from"), "tag"), LocalURI: nameAddrURI(m.get("to")), RemoteURI: nameAddrURI(m.get("from")),
		Target: nameAddrURI(m.get("contact")), Routes: m.all("record-route"), UserAgent: m.get("user-agent"),
		Expires: n.now().Add(time.Duration(exp) * time.Second), Created: n.now()}}
	if s.Target == "" {
		s.Target = s.RemoteURI
	}
	s.ID = s.CallID + "|" + s.LocalTag
	if exp > 0 {
		n.mu.Lock()
		n.subs[s.ID] = s
		n.mu.Unlock()
		n.persist(s.MWISub)
	} else {
		// A fetch (Expires: 0): one NOTIFY, then the subscription ends.
		n.mu.Lock()
		n.subs[s.ID] = s
		n.mu.Unlock()
	}
	reply(200, "OK", s.LocalTag, hdr)
	n.log.Info("mwi: subscription", "imsi", imsi, "subscriber", s.RemoteURI, "expires", exp, "agent", s.UserAgent)
	n.notify(s.ID, exp == 0)
}

func (n *Notifier) persist(s store.MWISub) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := n.be.PutMWISub(ctx, s); err != nil {
		n.log.Warn("mwi: subscription not saved (it ends at a restart)", "imsi", s.IMSI, "err", err)
	}
}

// Changed NOTIFYs every subscription of a subscriber with the mailbox's
// state.
func (n *Notifier) Changed(imsi string) int {
	n.mu.Lock()
	var ids []string
	for id, s := range n.subs {
		if s.IMSI == imsi && !s.gone {
			ids = append(ids, id)
		}
	}
	n.mu.Unlock()
	for _, id := range ids {
		n.notify(id, false)
	}
	return len(ids)
}

// Summary is the message-summary body (RFC 3842 §5.2).
func Summary(account string, mb store.Mailbox) []byte {
	newMsgs := mb.New + mb.Urgent
	var b bytes.Buffer
	if newMsgs > 0 {
		b.WriteString("Messages-Waiting: yes\r\n")
	} else {
		b.WriteString("Messages-Waiting: no\r\n")
	}
	if account != "" {
		fmt.Fprintf(&b, "Message-Account: %s\r\n", account)
	}
	fmt.Fprintf(&b, "Voice-Message: %d/%d (%d/0)\r\n", newMsgs, mb.Old, mb.Urgent)
	return b.Bytes()
}

// notify sends a NOTIFY with the mailbox's current state in a
// subscription's dialog and retransmits it until it is answered (RFC 3261
// timer E on UDP); final ends the subscription.
func (n *Notifier) notify(id string, final bool) {
	n.mu.Lock()
	s := n.subs[id]
	if s == nil || s.gone {
		n.mu.Unlock()
		return
	}
	imsi := s.IMSI
	n.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	mb, err := n.be.Mailbox(ctx, imsi)
	cancel()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		n.log.Warn("mwi: mailbox state unreadable; NOTIFY postponed", "imsi", imsi, "err", err)
		return
	}
	body := Summary(n.Account, mb)

	n.mu.Lock()
	if s.gone {
		n.mu.Unlock()
		return
	}
	s.CSeq++
	cseq := s.CSeq
	state := ""
	if final {
		s.gone = true
		state = "terminated;reason=timeout"
	} else {
		state = "active;expires=" + strconv.Itoa(max(int(s.Expires.Sub(n.now()).Seconds()), 0))
	}
	branch := "z9hG4bK" + newTag() + newTag()[:4]
	txn := &notifyTxn{done: make(chan struct{}), sub: id, final: final}
	n.txns[branch] = txn
	target, routes := s.Target, append([]string(nil), s.Routes...)
	localURI, localTag, remoteURI, remoteTag, callID := s.LocalURI, s.LocalTag, s.RemoteURI, s.RemoteTag, s.CallID
	n.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = n.be.SetMWICSeq(ctx, id, cseq)
	}()

	var b bytes.Buffer
	fmt.Fprintf(&b, "NOTIFY %s SIP/2.0\r\n", target)
	fmt.Fprintf(&b, "Via: SIP/2.0/UDP %s;branch=%s;rport\r\nMax-Forwards: 70\r\n", n.addr, branch)
	for _, r := range routes {
		fmt.Fprintf(&b, "Route: %s\r\n", r)
	}
	fmt.Fprintf(&b, "From: <%s>;tag=%s\r\nTo: <%s>;tag=%s\r\nCall-ID: %s\r\nCSeq: %d NOTIFY\r\n",
		localURI, localTag, remoteURI, remoteTag, callID, cseq)
	fmt.Fprintf(&b, "Contact: %s\r\nEvent: %s\r\nSubscription-State: %s\r\nUser-Agent: EasyIMS voicemail\r\n",
		n.contact(), MessageSummary, state)
	fmt.Fprintf(&b, "Content-Type: %s\r\nContent-Length: %d\r\n\r\n", summaryType, len(body))
	b.Write(body)
	msg := b.Bytes()

	next := target
	if len(routes) > 0 {
		next = routes[0]
	}
	host, port := uriHostPort(next)
	to, err := net.ResolveUDPAddr("udp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		n.log.Warn("mwi: no address for the NOTIFY's next hop", "next", next, "err", err)
		n.endTxn(branch, true)
		return
	}
	n.count("easyims_mmtel_mwi_notifies_total")
	go func() {
		wait := 500 * time.Millisecond
		for i := 0; i < 7; i++ {
			n.send(msg, to)
			select {
			case <-txn.done:
				return
			case <-time.After(wait):
			}
			wait = min(wait*2, 4*time.Second)
		}
		n.log.Info("mwi: NOTIFY not answered; subscription dropped", "imsi", imsi, "subscriber", remoteURI)
		n.count("easyims_mmtel_mwi_dropped_total")
		n.endTxn(branch, true)
	}()
}

// endTxn finishes a NOTIFY transaction; failed (or a final NOTIFY) ends
// its subscription.
func (n *Notifier) endTxn(branch string, failed bool) {
	n.mu.Lock()
	t := n.txns[branch]
	if t == nil {
		n.mu.Unlock()
		return
	}
	delete(n.txns, branch)
	select {
	case <-t.done:
	default:
		close(t.done)
	}
	drop := ""
	if s := n.subs[t.sub]; s != nil && (failed || t.final) {
		s.gone = true
		delete(n.subs, t.sub)
		drop = t.sub
	}
	n.mu.Unlock()
	if drop != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = n.be.DeleteMWISub(ctx, drop)
	}
}

func (n *Notifier) onResponse(m *sipMsg) {
	if m.status < 200 {
		return
	}
	if _, method := m.cseq(); method != "NOTIFY" {
		return
	}
	n.endTxn(topBranch(m), m.status >= 300)
}

// housekeeping ends expired subscriptions and forgets old answers.
func (n *Notifier) housekeeping(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := n.now()
		var expired []string
		n.mu.Lock()
		for k, a := range n.answers {
			if now.Sub(a.at) > 32*time.Second {
				delete(n.answers, k)
			}
		}
		for id, s := range n.subs {
			if !s.gone && now.After(s.Expires) {
				expired = append(expired, id)
			}
		}
		n.mu.Unlock()
		for _, id := range expired {
			n.notify(id, true)
		}
	}
}
