package conf

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

// peer plays the TAS in front of the events listener: it sends requests
// and collects what comes back, answering NOTIFYs with 200.
type peer struct {
	t    *testing.T
	conn *net.UDPConn
	to   *net.UDPAddr
	in   chan *sipMsg
}

func newPeer(t *testing.T, to string) *peer {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	ua, _ := net.ResolveUDPAddr("udp", to)
	p := &peer{t: t, conn: conn, to: ua, in: make(chan *sipMsg, 64)}
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			m, err := parseSIP(append([]byte(nil), buf[:n]...))
			if err != nil {
				continue
			}
			if m.request && m.method == "NOTIFY" {
				_, _ = conn.WriteToUDP(response(m, 200, "OK", "", nil, "", nil), from)
			}
			p.in <- m
		}
	}()
	return p
}

func (p *peer) addr() string { return p.conn.LocalAddr().String() }

func (p *peer) send(format string, a ...any) {
	msg := strings.ReplaceAll(fmt.Sprintf(format, a...), "\n", "\r\n")
	if _, err := p.conn.WriteToUDP([]byte(msg), p.to); err != nil {
		p.t.Fatal(err)
	}
}

// next waits for a message matching match.
func (p *peer) next(what string, match func(*sipMsg) bool) *sipMsg {
	p.t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case m := <-p.in:
			if match(m) {
				return m
			}
		case <-deadline:
			p.t.Fatalf("no %s", what)
			return nil
		}
	}
}

func isResponse(code int, method string) func(*sipMsg) bool {
	return func(m *sipMsg) bool {
		_, meth := m.cseq()
		return !m.request && m.status == code && meth == method
	}
}

func isNotify(event string) func(*sipMsg) bool {
	return func(m *sipMsg) bool {
		return m.request && m.method == "NOTIFY" && strings.HasPrefix(m.get("event"), event)
	}
}

func TestEventsSubscribeAndRefer(t *testing.T) {
	c, f, _ := newTestController(t, Config{})
	start(c, "a", "+15550001", "conf-e", "create")
	f.take()
	ev, err := NewEvents("127.0.0.1:0", "conf."+dom, c, c.calls, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = ev.Serve(ctx) }()
	c.Changed = ev.RoomChanged
	p := newPeer(t, ev.Addr())
	rr := "<sip:" + p.addr() + ";lr>"

	sub := func(cid, room, event, expires, toTag string, cseq int) {
		to := "<sip:" + room + "@conf." + dom + ">"
		if toTag != "" {
			to += ";tag=" + toTag
		}
		p.send(`SUBSCRIBE sip:%s@conf.%s SIP/2.0
Via: SIP/2.0/UDP %s;branch=z9hG4bK%s%d
Record-Route: %s
From: <sip:+15550001@%s>;tag=ft
To: %s
Call-ID: %s
CSeq: %d SUBSCRIBE
Contact: <sip:a@%s>
Event: %s
Expires: %s
Content-Length: 0

`, room, dom, p.addr(), cid, cseq, rr, dom, to, cid, cseq, p.addr(), event, expires)
	}

	// Wrong package, unknown conference.
	sub("s0", "conf-e", "presence", "600", "", 1)
	p.next("489", isResponse(489, "SUBSCRIBE"))
	sub("s1", "conf-nope", "conference", "600", "", 1)
	p.next("404", isResponse(404, "SUBSCRIBE"))

	// A subscription: 200, then a full-state NOTIFY.
	sub("s2", "conf-e", "conference", "10", "", 1)
	ok := p.next("200", isResponse(200, "SUBSCRIBE"))
	if ok.get("expires") != "60" || !strings.Contains(ok.get("contact"), "conf-e@conf."+dom) {
		t.Errorf("200: expires %q contact %q", ok.get("expires"), ok.get("contact"))
	}
	tag := headerParam(ok.get("to"), "tag")
	n := p.next("NOTIFY", isNotify("conference"))
	if !strings.HasPrefix(n.get("subscription-state"), "active;expires=") || n.get("content-type") != ConfInfoType ||
		!strings.Contains(string(n.body), "sip:+15550001@"+dom) || n.ruri != "sip:a@"+p.addr() || n.get("route") != rr {
		t.Errorf("NOTIFY %s %+v\n%s", n.ruri, n.headers, n.body)
	}
	if ev.Subscriptions() != 1 {
		t.Errorf("%d subscriptions", ev.Subscriptions())
	}

	// A retransmitted SUBSCRIBE gets the same answer, not a second dialog.
	sub("s2", "conf-e", "conference", "10", "", 1)
	if again := p.next("200 again", isResponse(200, "SUBSCRIBE")); headerParam(again.get("to"), "tag") != tag {
		t.Error("retransmission made a new dialog")
	}

	// Someone joins: every subscriber hears.
	start(c, "b", "+15550002", "conf-e", "")
	n = p.next("NOTIFY after a join", isNotify("conference"))
	if !strings.Contains(string(n.body), "sip:+15550002@"+dom) {
		t.Errorf("join NOTIFY:\n%s", n.body)
	}

	// An out-of-dialog REFER asks for C: 202, sipfrag NOTIFYs, a call.
	p.send(`REFER sip:conf-e@conf.%s SIP/2.0
Via: SIP/2.0/UDP %s;branch=z9hG4bKr1
Record-Route: %s
From: <sip:+15550001@%s>;tag=rf
To: <sip:conf-e@conf.%s>
Call-ID: r1
CSeq: 7 REFER
Contact: <sip:a@%s>
P-Asserted-Identity: <sip:+15550001@%s>
Refer-To: <sip:+15550003@%s;user=phone>
Content-Length: 0

`, dom, p.addr(), rr, dom, dom, p.addr(), dom, dom)
	p.next("202", isResponse(202, "REFER"))
	n = p.next("sipfrag 100", isNotify("refer;id=7"))
	if strings.TrimSpace(string(n.body)) != "SIP/2.0 100 Trying" {
		t.Errorf("first sipfrag %q", n.body)
	}
	var leg string
	deadline := time.Now().Add(2 * time.Second)
	for leg == "" && time.Now().Before(deadline) {
		for _, r := range f.take() {
			if strings.HasPrefix(r, "POST /channels/conf-leg-") {
				leg = strings.Fields(r)[1][len("/channels/"):]
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if leg == "" {
		t.Fatal("no call to C")
	}
	start(c, leg, "", "conf-e", "participant")
	n = p.next("sipfrag 200", func(m *sipMsg) bool {
		return isNotify("refer;id=7")(m) && strings.Contains(string(m.body), "200 OK")
	})
	if !strings.HasPrefix(n.get("subscription-state"), "terminated") {
		t.Errorf("final sipfrag state %q", n.get("subscription-state"))
	}

	// REFER with method=BYE removes; Refer-Sub: false gets no NOTIFYs.
	p.send(`REFER sip:conf-e@conf.%s SIP/2.0
Via: SIP/2.0/UDP %s;branch=z9hG4bKr2
From: <sip:+15550001@%s>;tag=rf2
To: <sip:conf-e@conf.%s>
Call-ID: r2
CSeq: 1 REFER
Contact: <sip:a@%s>
Refer-Sub: false
Refer-To: <sip:+15550003@%s;method=BYE>
Content-Length: 0

`, dom, p.addr(), dom, dom, p.addr(), dom)
	if r := p.next("202", isResponse(202, "REFER")); r.get("refer-sub") != "false" {
		t.Error("no Refer-Sub: false in the 202")
	}
	deadline = time.Now().Add(2 * time.Second)
	removed := false
	for !removed && time.Now().Before(deadline) {
		removed = has(f.take(), "DELETE /channels/"+leg+" reason=normal")
		time.Sleep(10 * time.Millisecond)
	}
	if !removed {
		t.Error("C not hung up")
	}

	// Unsubscribe: 200 and a terminating NOTIFY.
	sub("s2", "conf-e", "conference", "0", tag, 2)
	p.next("200 unsubscribe", isResponse(200, "SUBSCRIBE"))
	n = p.next("final NOTIFY", func(m *sipMsg) bool {
		return isNotify("conference")(m) && strings.HasPrefix(m.get("subscription-state"), "terminated")
	})
	time.Sleep(50 * time.Millisecond)
	if ev.Subscriptions() != 0 {
		t.Errorf("%d subscriptions after unsubscribing", ev.Subscriptions())
	}
	// In-dialog SUBSCRIBE for a dialog that is gone.
	sub("s2", "conf-e", "conference", "600", tag, 3)
	p.next("481", isResponse(481, "SUBSCRIBE"))

	// Other methods.
	p.send("OPTIONS sip:conf-e@conf.%s SIP/2.0\nVia: SIP/2.0/UDP %s;branch=z9hG4bKo\nFrom: <sip:x@d>;tag=o\nTo: <sip:conf-e@conf.%s>\nCall-ID: o\nCSeq: 1 OPTIONS\nContent-Length: 0\n\n", dom, p.addr(), dom)
	p.next("200 OPTIONS", isResponse(200, "OPTIONS"))
	p.send("MESSAGE sip:conf-e@conf.%s SIP/2.0\nVia: SIP/2.0/UDP %s;branch=z9hG4bKm\nFrom: <sip:x@d>;tag=o\nTo: <sip:conf-e@conf.%s>\nCall-ID: m\nCSeq: 1 MESSAGE\nContent-Length: 0\n\n", dom, p.addr(), dom)
	p.next("405", isResponse(405, "MESSAGE"))
}

func TestEventsConferenceEndsSubscription(t *testing.T) {
	c, f, _ := newTestController(t, Config{})
	start(c, "a", "+15550001", "conf-x", "create")
	start(c, "b", "+15550002", "conf-x", "")
	f.take()
	ev, err := NewEvents("127.0.0.1:0", "conf."+dom, c, c.calls, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = ev.Serve(ctx) }()
	c.Changed = ev.RoomChanged
	p := newPeer(t, ev.Addr())
	p.send("SUBSCRIBE sip:conf-x@conf.%s SIP/2.0\nVia: SIP/2.0/UDP %s;branch=z9hG4bKs\nFrom: <sip:+15550002@%s>;tag=f\nTo: <sip:conf-x@conf.%s>\nCall-ID: s\nCSeq: 1 SUBSCRIBE\nContact: <sip:b@%s>\nEvent: conference\nContent-Length: 0\n\n",
		dom, p.addr(), dom, dom, p.addr())
	p.next("200", isResponse(200, "SUBSCRIBE"))
	p.next("NOTIFY", isNotify("conference"))
	gone(c, "a", 16)
	n := p.next("final NOTIFY", func(m *sipMsg) bool {
		return isNotify("conference")(m) && m.get("subscription-state") == "terminated;reason=noresource"
	})
	if !strings.Contains(string(n.body), "<active>false</active>") {
		t.Errorf("final body:\n%s", n.body)
	}
}
