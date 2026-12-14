package vm

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/store"
)

// memBackend is an in-memory Backend.
type memBackend struct {
	mu    sync.Mutex
	boxes map[string]store.Mailbox
	subs  map[string]store.MWISub
}

func newMem(boxes ...store.Mailbox) *memBackend {
	m := &memBackend{boxes: map[string]store.Mailbox{}, subs: map[string]store.MWISub{}}
	for _, b := range boxes {
		m.boxes[b.IMSI] = b
	}
	return m
}

func (m *memBackend) Mailbox(_ context.Context, imsi string) (store.Mailbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.boxes[imsi]
	if !ok {
		return b, store.ErrNotFound
	}
	return b, nil
}

func (m *memBackend) FindMailbox(ctx context.Context, id string) (store.Mailbox, error) {
	k := store.Key(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, b := range m.boxes {
		if b.IMSI == k || b.MSISDN == k {
			return b, nil
		}
	}
	return store.Mailbox{}, store.ErrNotFound
}

func (m *memBackend) SetCounts(_ context.Context, imsi string, n, o, u int) (store.Mailbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.boxes[imsi]
	if !ok {
		return b, store.ErrNotFound
	}
	prev := b
	b.New, b.Old, b.Urgent = n, o, u
	m.boxes[imsi] = b
	return prev, nil
}

func (m *memBackend) SetSMSSent(_ context.Context, imsi string, n int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.boxes[imsi]
	b.SMSNew = &n
	m.boxes[imsi] = b
	return nil
}

func (m *memBackend) SetPIN(_ context.Context, imsi, h, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.boxes[imsi].WithPINHash(h)
	b.PINFailures, b.LockedUntil = 0, nil
	m.boxes[imsi] = b
	return nil
}

func (m *memBackend) PINResult(_ context.Context, imsi string, ok bool, after int, lockFor time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.boxes[imsi]
	if ok {
		b.PINFailures, b.LockedUntil = 0, nil
	} else {
		if b.PINFailures >= after-1 {
			t := time.Now().Add(lockFor)
			b.LockedUntil = &t
		}
		b.PINFailures++
	}
	m.boxes[imsi] = b
	return nil
}

func (m *memBackend) Mailboxes(context.Context) ([]store.Mailbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []store.Mailbox
	for _, b := range m.boxes {
		out = append(out, b)
	}
	return out, nil
}

func (m *memBackend) PutMWISub(_ context.Context, s store.MWISub) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subs[s.ID] = s
	return nil
}

func (m *memBackend) SetMWICSeq(context.Context, string, int) error { return nil }

func (m *memBackend) DeleteMWISub(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.subs, id)
	return nil
}

func (m *memBackend) MWISubs(context.Context, string) ([]store.MWISub, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []store.MWISub
	for _, s := range m.subs {
		out = append(out, s)
	}
	return out, nil
}

func (m *memBackend) SweepMWISubs(context.Context) (int, error) { return 0, nil }

const (
	imsi   = "001010000000001"
	msisdn = "15125550100"
	dom    = "ims.example.org"
)

func box() store.Mailbox {
	return store.Mailbox{IMSI: imsi, MSISDN: msisdn, Enabled: true, OnBusy: true, OnNoAnswer: true, OnUnreachable: true}
}

func resolver(ctx context.Context, id string) (string, string, bool, error) {
	if store.Key(id) == msisdn {
		return imsi, msisdn, true, nil
	}
	return "", "", false, nil
}

func TestPIN(t *testing.T) {
	h, err := HashPIN("482913")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := VerifyPIN("482913", h); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, _ := VerifyPIN("482914", h); ok {
		t.Fatal("wrong PIN accepted")
	}
	if strings.Contains(h, "482913") {
		t.Fatal("PIN in the hash")
	}
	for pin, bad := range map[string]bool{"4829": false, "123": true, "1234": true, "4321": true, "0000": true,
		"12a4": true, "48291348291348291": true, "9071": false} {
		if got := CheckPIN(pin, 4, 16) != ""; got != bad {
			t.Errorf("%s: refused=%v", pin, got)
		}
	}
	for range 20 {
		p, err := RandomPIN(6)
		if err != nil || CheckPIN(p, 6, 6) != "" {
			t.Fatal(p, err)
		}
	}
}

func TestCheckPINLocksOut(t *testing.T) {
	b := box()
	h, _ := HashPIN("482913")
	be := newMem(b.WithPINHash(h))
	s := NewService(Config{LockAfter: 3}, be, nil, nil, nil, nil)
	ctx := context.Background()
	if err := s.CheckPIN(ctx, msisdn, "482913"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := s.CheckPIN(ctx, msisdn, "000111"); err != ErrNoMailbox {
			t.Fatal(err)
		}
	}
	if err := s.CheckPIN(ctx, msisdn, "482913"); err != ErrLocked {
		t.Fatalf("not locked: %v", err)
	}
	// No PIN, or mailbox off: no entry at all.
	be2 := newMem(box())
	if err := NewService(Config{}, be2, nil, nil, nil, nil).CheckPIN(ctx, msisdn, "482913"); err != ErrNoMailbox {
		t.Fatal(err)
	}
}

func TestSetPINFromPhone(t *testing.T) {
	be := newMem(box())
	s := NewService(Config{PINMin: 4, PINMax: 8}, be, nil, nil, nil, nil)
	if err := s.SetPIN(context.Background(), msisdn, "1111", "phone"); err == nil {
		t.Fatal("weak PIN accepted")
	}
	if err := s.SetPIN(context.Background(), msisdn, "5820", "phone"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckPIN(context.Background(), msisdn, "5820"); err != nil {
		t.Fatal(err)
	}
}

func TestRealtime(t *testing.T) {
	off := box()
	off.IMSI, off.MSISDN, off.Enabled = "001010000000002", "15125550101", false
	be := newMem(box(), off)
	s := NewService(Config{Context: "easyims"}, be, nil, nil, nil, nil)
	ctx := context.Background()
	got, err := s.Realtime(ctx, "single", url.Values{"mailbox": {msisdn}, "context": {"easyims"}})
	if err != nil || got != "uniqueid=001010000000001&context=easyims&mailbox=15125550100&password=&fullname=15125550100" {
		t.Fatalf("%q %v", got, err)
	}
	for _, f := range []url.Values{{"mailbox": {"15125550101"}}, {"mailbox": {msisdn}, "context": {"other"}}, {"mailbox": {"%"}}} {
		if got, _ := s.Realtime(ctx, "single", f); got != "" {
			t.Fatalf("%v: %q", f, got)
		}
	}
	if got, _ := s.Realtime(ctx, "multi", url.Values{"mailbox LIKE": {"%"}}); strings.Count(got, "mailbox=") != 1 {
		t.Fatalf("multi %q", got)
	}
	if got, _ := s.Realtime(ctx, "require", nil); got != "0" {
		t.Fatal(got)
	}
}

func TestSummary(t *testing.T) {
	b := box()
	b.New, b.Old, b.Urgent = 2, 5, 1
	if got := string(Summary("sip:1234@"+dom, b)); got != "Messages-Waiting: yes\r\nMessage-Account: sip:1234@"+dom+"\r\nVoice-Message: 3/5 (1/0)\r\n" {
		t.Fatalf("%q", got)
	}
	b.New, b.Urgent = 0, 0
	if got := string(Summary("", b)); got != "Messages-Waiting: no\r\nVoice-Message: 0/5 (0/0)\r\n" {
		t.Fatalf("%q", got)
	}
}

func TestSMSIndicationOnChangeOnly(t *testing.T) {
	be := newMem(box())
	var mu sync.Mutex
	var sent []int
	done := make(chan struct{}, 10)
	s := NewService(Config{SMS: true, Pilot: "1234"}, be, nil, func(_ context.Context, to string, n int) error {
		mu.Lock()
		sent = append(sent, n)
		mu.Unlock()
		done <- struct{}{}
		return nil
	}, nil, nil)
	ctx := context.Background()
	wait := func() {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("no SMS")
		}
	}
	if err := s.Counts(ctx, msisdn, 1, 0, 0, "asterisk"); err != nil {
		t.Fatal(err)
	}
	wait()
	time.Sleep(50 * time.Millisecond)
	// Same count again: nothing.
	_ = s.Counts(ctx, msisdn, 1, 0, 0, "asterisk")
	// Heard: cleared.
	_ = s.Counts(ctx, msisdn, 0, 1, 0, "asterisk")
	wait()
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 2 || sent[0] != 1 || sent[1] != 0 {
		t.Fatalf("%v", sent)
	}
}

// tas is the UDP peer standing in for kamailio-tas.
type tas struct {
	conn *net.UDPConn
	t    *testing.T
}

func newTAS(t *testing.T) *tas {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &tas{c, t}
}

func (p *tas) port() string { return strings.Split(p.conn.LocalAddr().String(), ":")[1] }

func (p *tas) send(to string, msg string) {
	a, _ := net.ResolveUDPAddr("udp", to)
	if _, err := p.conn.WriteToUDP([]byte(msg), a); err != nil {
		p.t.Fatal(err)
	}
}

func (p *tas) read() *sipMsg {
	p.t.Helper()
	buf := make([]byte, 65535)
	_ = p.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, _, err := p.conn.ReadFromUDP(buf)
	if err != nil {
		p.t.Fatal(err)
	}
	m, err := parseSIP(buf[:n])
	if err != nil {
		p.t.Fatal(err)
	}
	return m
}

var branchN atomic.Int32

func subscribe(p *tas, ruri, psu, toTag string, expires int) string {
	to := "<" + ruri + ">"
	if toTag != "" {
		to += ";tag=" + toTag
	}
	return "SUBSCRIBE " + ruri + " SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP 127.0.0.1:" + p.port() + ";branch=z9hG4bK" + strconv.Itoa(int(branchN.Add(1))) + "\r\n" +
		"Record-Route: <sip:127.0.0.1:" + p.port() + ";lr>\r\n" +
		"From: <sip:+" + msisdn + "@" + dom + ">;tag=ue1\r\nTo: " + to + "\r\nCall-ID: mwi-1\r\nCSeq: 1 SUBSCRIBE\r\n" +
		"Contact: <sip:ue@10.45.0.2:5060>\r\nEvent: message-summary\r\nExpires: " + strconv.Itoa(expires) + "\r\n" +
		"P-Served-User: <" + psu + ">;sescase=orig;regstate=reg\r\nContent-Length: 0\r\n\r\n"
}

func ok200(m *sipMsg) string {
	return "SIP/2.0 200 OK\r\nVia: " + m.get("via") + "\r\nFrom: " + m.get("from") + "\r\nTo: " + m.get("to") +
		"\r\nCall-ID: " + m.get("call-id") + "\r\nCSeq: " + m.get("cseq") + "\r\nContent-Length: 0\r\n\r\n"
}

func TestNotifierSubscribeNotifyAndRefuse(t *testing.T) {
	b := box()
	b.New = 2
	be := newMem(b)
	n, err := NewNotifier("127.0.0.1:0", be, resolver, nil)
	if err != nil {
		t.Fatal(err)
	}
	n.Account = "sip:1234@" + dom
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = n.Serve(ctx) }()
	p := newTAS(t)
	me := "sip:+" + msisdn + "@" + dom

	// Someone else's mailbox: 403.
	p.send(n.Addr(), subscribe(p, "sip:+15125550999@"+dom, me, "", 3600))
	if r := p.read(); r.status != 403 {
		t.Fatalf("got %d", r.status)
	}
	// Own identity: 200 and a NOTIFY through the record-route (the TAS).
	p.send(n.Addr(), subscribe(p, me, me, "", 3600))
	r := p.read()
	tag := headerParam(r.get("to"), "tag")
	if r.status != 200 || tag == "" || r.get("expires") != "3600" || r.get("record-route") != "<sip:127.0.0.1:"+p.port()+";lr>" {
		t.Fatalf("%d %q %q", r.status, r.get("to"), r.get("record-route"))
	}
	nt := p.read()
	if !nt.request || nt.method != "NOTIFY" || nt.ruri != "sip:ue@10.45.0.2:5060" || nt.get("event") != "message-summary" ||
		!strings.HasPrefix(nt.get("subscription-state"), "active") || !strings.Contains(string(nt.body), "Voice-Message: 2/0 (0/0)") ||
		!strings.Contains(nt.get("route"), "127.0.0.1:"+p.port()) {
		t.Fatalf("NOTIFY %+v %q", nt, nt.body)
	}
	p.send(n.Addr(), ok200(nt))
	if n.Subscriptions(imsi) != 1 || len(be.subs) != 1 {
		t.Fatalf("subscriptions %d stored %d", n.Subscriptions(imsi), len(be.subs))
	}
	// A deposit: NOTIFY with the new count.
	_, _ = be.SetCounts(ctx, imsi, 3, 0, 0)
	if c := n.Changed(imsi); c != 1 {
		t.Fatal(c)
	}
	nt = p.read()
	if !strings.Contains(string(nt.body), "Messages-Waiting: yes") || !strings.Contains(string(nt.body), "3/0") {
		t.Fatalf("%q", nt.body)
	}
	p.send(n.Addr(), ok200(nt))
	// Unsubscribe: 200, a final NOTIFY, and the subscription is gone.
	p.send(n.Addr(), strings.Replace(subscribe(p, me, me, tag, 0), "CSeq: 1", "CSeq: 2", 1))
	if r := p.read(); r.status != 200 {
		t.Fatalf("%d", r.status)
	}
	nt = p.read()
	if !strings.HasPrefix(nt.get("subscription-state"), "terminated") {
		t.Fatalf("%q", nt.get("subscription-state"))
	}
	p.send(n.Addr(), ok200(nt))
	deadline := time.Now().Add(2 * time.Second)
	for n.Subscriptions(imsi) != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n.Subscriptions(imsi) != 0 {
		t.Fatal("still subscribed")
	}
	// Another event package: 489.
	p.send(n.Addr(), strings.Replace(subscribe(p, me, me, "", 3600), "Event: message-summary", "Event: presence", 1))
	if r := p.read(); r.status != 489 {
		t.Fatalf("%d", r.status)
	}
}
