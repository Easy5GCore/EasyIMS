package testphone

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Media is a line's RTP socket and what it received.
type Media struct {
	conn     *net.UDPConn
	ip       string
	Port     int
	Received atomic.Int64
	First    atomic.Int64 // unix nanoseconds of the first packet, 0 before it
	ssrc     uint32
}

// NewMedia opens an RTP socket on the line's source address.
func NewMedia(ip string) (*Media, error) {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(ip)})
	if err != nil {
		return nil, err
	}
	m := &Media{conn: c, ip: ip, Port: c.LocalAddr().(*net.UDPAddr).Port, ssrc: uint32(time.Now().UnixNano())}
	go m.recvLoop()
	return m, nil
}

// Close closes the socket.
func (m *Media) Close() { _ = m.conn.Close() }

func (m *Media) recvLoop() {
	buf := make([]byte, 2048)
	for {
		n, _, err := m.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n >= 12 && buf[0]>>6 == 2 { // RTP version 2
			m.First.CompareAndSwap(0, time.Now().UnixNano())
			m.Received.Add(1)
		}
	}
}

// Send sends n PCMA packets of 20 ms to the address, one every 20 ms.
func (m *Media) Send(ctx context.Context, to *net.UDPAddr, n int) {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	pkt := make([]byte, 12+160)
	pkt[0] = 0x80
	pkt[1] = 8 // PCMA
	binary.BigEndian.PutUint32(pkt[8:], m.ssrc)
	for i := range pkt[12:] {
		pkt[12+i] = 0xd5 // PCMA silence
	}
	for i := 0; i < n; i++ {
		binary.BigEndian.PutUint16(pkt[2:], uint16(i))
		binary.BigEndian.PutUint32(pkt[4:], uint32(i*160))
		if i == 0 {
			pkt[1] |= 0x80 // marker on the first packet
		} else {
			pkt[1] = 8
		}
		_, _ = m.conn.WriteToUDP(pkt, to)
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}

// sdpOffer is the audio-only SDP the lines send.
func sdpOffer(ip string, port int) []byte {
	return []byte(fmt.Sprintf("v=0\r\no=- %d 1 IN IP4 %s\r\ns=-\r\nc=IN IP4 %s\r\nt=0 0\r\nm=audio %d RTP/AVP 8 101\r\na=rtpmap:8 PCMA/8000\r\na=rtpmap:101 telephone-event/8000\r\na=fmtp:101 0-15\r\na=ptime:20\r\na=sendrecv\r\n",
		time.Now().Unix(), ip, ip, port))
}

// sdpAddr reads the audio address from an SDP body.
func sdpAddr(body []byte) (*net.UDPAddr, error) {
	var ip string
	port := 0
	inAudio := false
	for _, l := range strings.Split(string(body), "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "c=IN IP4 "):
			if !inAudio || ip == "" {
				ip = strings.Fields(l)[2]
			}
		case strings.HasPrefix(l, "m=audio "):
			inAudio = true
			f := strings.Fields(l)
			if len(f) >= 2 {
				port, _ = strconv.Atoi(f[1])
			}
		}
	}
	if ip == "" || port == 0 {
		return nil, errors.New("the SDP has no audio address")
	}
	a := net.ParseIP(ip)
	if a == nil {
		return nil, fmt.Errorf("the SDP's audio address %q is not an IP address", ip)
	}
	return &net.UDPAddr{IP: a, Port: port}, nil
}

// Dialog is a call as one line sees it.
type Dialog struct {
	callID    string
	localTag  string
	remoteTag string
	cseq      int
	localURI  string
	remoteURI string
	target    string
	routes    []string
	// Remote is where this line sends its RTP to.
	Remote *net.UDPAddr
	// Established is set when the call was answered and acknowledged.
	Established bool
}

// CallID is the dialog's Call-ID.
func (d *Dialog) CallID() string { return d.callID }

func reverse(in []string) []string {
	out := make([]string, len(in))
	for i, v := range in {
		out[len(in)-1-i] = v
	}
	return out
}

func (u *UA) pubURI() string { return "sip:" + u.MSISDN + "@" + u.Domain }

// CallResult is what the caller learned of the first part of a call.
type CallResult struct {
	Dialog    *Dialog
	Ringing   time.Duration // INVITE to the first 180 or 183
	Answered  time.Duration // INVITE to the 200 OK
	RingingOK bool
	// Invite is the request sent, kept so the caller can CANCEL it.
	Invite *Msg
}

// ErrCall is a call that failed, with the answer that ended it.
type ErrCall struct {
	Status int
	Reason string
	Detail string
}

func (e *ErrCall) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("INVITE answered %d %s", e.Status, e.Reason)
	}
	return e.Detail
}

// Invite calls the number and waits for the answer; it sends the ACK.
func (u *UA) Invite(ctx context.Context, callee string, media *Media, timeout time.Duration) (*CallResult, error) {
	return u.InviteWith(ctx, callee, media, timeout, nil)
}

// InviteWith is Invite that also hands every provisional response (180,
// 181, 183...) to onProv, in order.
func (u *UA) InviteWith(ctx context.Context, callee string, media *Media, timeout time.Duration, onProv func(*Msg)) (*CallResult, error) {
	toURI := "sip:" + callee + "@" + u.Domain
	d := &Dialog{callID: token(8) + "@" + u.ip, localTag: token(4), cseq: 1, localURI: u.pubURI(), remoteURI: toURI}
	m := u.request("INVITE", toURI)
	for _, r := range u.serviceRoute {
		m.Add("Route", r)
	}
	m.Add("From", fmt.Sprintf("<%s>;tag=%s", d.localURI, d.localTag))
	m.Add("To", fmt.Sprintf("<%s>", toURI))
	m.Add("Call-ID", d.callID)
	m.Add("CSeq", "1 INVITE")
	m.Add("Contact", fmt.Sprintf(`<sip:%s@%s:%d;transport=udp>;+g.3gpp.icsi-ref="urn%%3Aurn-7%%3A3gpp-service.ims.icsi.mmtel";audio`, u.MSISDN, u.ip, u.port))
	m.Add("Accept", "application/sdp")
	m.Add("Accept-Contact", `*;+g.3gpp.icsi-ref="urn%3Aurn-7%3A3gpp-service.ims.icsi.mmtel"`)
	m.Add("P-Preferred-Service", "urn:urn-7:3gpp-service.ims.icsi.mmtel")
	m.Add("P-Preferred-Identity", "<"+d.localURI+">")
	m.Add("P-Access-Network-Info", PANI)
	m.Add("Allow", "ACK,BYE,CANCEL,INFO,INVITE,MESSAGE,NOTIFY,OPTIONS,PRACK,REFER,UPDATE")
	m.Add("User-Agent", "EasyIMS-TestPhone/1")
	m.Add("Content-Type", "application/sdp")
	m.Body = sdpOffer(u.ip, media.Port)

	start := time.Now()
	res := &CallResult{Dialog: d, Invite: m}
	resp, err := u.transact(ctx, m, timeout, func(p *Msg) {
		if onProv != nil {
			onProv(p)
		}
		if (p.Status == 180 || p.Status == 183) && !res.RingingOK {
			res.RingingOK, res.Ringing = true, time.Since(start)
		}
	})
	if err != nil {
		if errors.Is(err, errNoAnswer) {
			return res, &ErrCall{Detail: "INVITE: no answer from the P-CSCF"}
		}
		return res, &ErrCall{Detail: "INVITE: " + err.Error() + " (the callee did not answer)"}
	}
	if resp.Status != 200 {
		// A failure response needs its ACK (RFC 3261 17.1.1.3).
		u.ackNon2xx(m, resp)
		return res, &ErrCall{Status: resp.Status, Reason: resp.Reason}
	}
	res.Answered = time.Since(start)
	d.remoteTag = Param(resp.Get("To"), "tag")
	d.routes = reverse(resp.GetAll("Record-Route"))
	d.target = URIOf(resp.Get("Contact"))
	if d.target == "" {
		d.target = toURI
	}
	remote, err := sdpAddr(resp.Body)
	if err != nil {
		u.sendDialogRequest(d, "ACK", 1, nil)
		return res, &ErrCall{Detail: "the 200 OK's SDP: " + err.Error()}
	}
	d.Remote = remote
	u.sendDialogRequest(d, "ACK", 1, nil)
	d.Established = true
	return res, nil
}

func (u *UA) ackNon2xx(inv, resp *Msg) {
	a := u.request("ACK", inv.URI)
	for _, r := range inv.GetAll("Route") {
		a.Add("Route", r)
	}
	a.Add("From", inv.Get("From"))
	a.Add("To", resp.Get("To"))
	a.Add("Call-ID", inv.Get("Call-ID"))
	a.Add("CSeq", "1 ACK")
	u.send(a)
}

// sendDialogRequest sends an in-dialog request that needs no answer (ACK).
func (u *UA) sendDialogRequest(d *Dialog, method string, cseq int, _ *Msg) {
	u.send(u.sendDialogRequestPrepared(d, method, cseq))
}

// Bye ends an established call and waits for the 200 OK.
func (u *UA) Bye(ctx context.Context, d *Dialog, timeout time.Duration) error {
	d.cseq++
	m := u.sendDialogRequestPrepared(d, "BYE", d.cseq)
	resp, err := u.transact(ctx, m, timeout, nil)
	if err != nil {
		return fmt.Errorf("BYE: %w", err)
	}
	if resp.Status/100 != 2 {
		return fmt.Errorf("BYE answered %d %s", resp.Status, resp.Reason)
	}
	d.Established = false
	return nil
}

// sendDialogRequestPrepared builds an in-dialog request without sending it.
func (u *UA) sendDialogRequestPrepared(d *Dialog, method string, cseq int) *Msg {
	m := u.request(method, d.target)
	for _, r := range d.routes {
		m.Add("Route", r)
	}
	m.Add("From", fmt.Sprintf("<%s>;tag=%s", d.localURI, d.localTag))
	m.Add("To", fmt.Sprintf("<%s>;tag=%s", d.remoteURI, d.remoteTag))
	m.Add("Call-ID", d.callID)
	m.Add("CSeq", fmt.Sprintf("%d %s", cseq, method))
	m.Add("User-Agent", "EasyIMS-TestPhone/1")
	return m
}

// Answer waits for an INVITE, rings, answers it with the line's media and
// waits for the ACK. It returns the dialog the callee holds.
func (u *UA) AnswerCall(ctx context.Context, media *Media, timeout time.Duration) (*Dialog, error) {
	return u.AnswerCallWith(ctx, media, timeout, nil)
}

// AnswerCallWith is AnswerCall that hands the INVITE it received to onInvite
// before it answers.
func (u *UA) AnswerCallWith(ctx context.Context, media *Media, timeout time.Duration, onInvite func(*Msg)) (*Dialog, error) {
	deadline := time.After(timeout)
	var inv *Msg
	for inv == nil {
		select {
		case m := <-u.inbox:
			if m.Method == "INVITE" {
				inv = m
			} else if m.Method == "CANCEL" {
				u.reply(m, 200, "OK", "", nil)
			}
		case <-deadline:
			return nil, errors.New("no INVITE arrived at the callee: the S-CSCF did not deliver the call to the registered contact")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if onInvite != nil {
		onInvite(inv)
	}
	tag := token(4)
	d := &Dialog{callID: inv.Get("Call-ID"), localTag: tag, remoteTag: Param(inv.Get("From"), "tag"), cseq: 0,
		localURI: URIOf(inv.Get("To")), remoteURI: URIOf(inv.Get("From")), target: URIOf(inv.Get("Contact")), routes: inv.GetAll("Record-Route")}
	if remote, err := sdpAddr(inv.Body); err == nil {
		d.Remote = remote
	} else {
		u.reply(inv, 488, "Not Acceptable Here", tag, nil)
		return nil, errors.New("the INVITE's SDP: " + err.Error())
	}
	u.reply(inv, 180, "Ringing", tag, func(r *Msg) { r.Add("Contact", "<"+u.contactBase()+">") })
	time.Sleep(100 * time.Millisecond)
	u.reply(inv, 200, "OK", tag, func(r *Msg) {
		r.Add("Contact", "<"+u.contactBase()+">")
		r.Add("Content-Type", "application/sdp")
		r.Add("Allow", "ACK,BYE,CANCEL,INFO,INVITE,MESSAGE,NOTIFY,OPTIONS,PRACK,REFER,UPDATE")
		r.Body = sdpOffer(u.ip, media.Port)
	})
	// Wait for the ACK, repeating the 200 OK on the UDP timers.
	retr := time.NewTicker(500 * time.Millisecond)
	defer retr.Stop()
	for {
		select {
		case m := <-u.inbox:
			if m.Method == "ACK" && m.Get("Call-ID") == d.callID {
				d.Established = true
				return d, nil
			}
		case <-retr.C:
			u.reply(inv, 200, "OK", tag, func(r *Msg) {
				r.Add("Contact", "<"+u.contactBase()+">")
				r.Add("Content-Type", "application/sdp")
				r.Body = sdpOffer(u.ip, media.Port)
			})
		case <-deadline:
			return nil, errors.New("the callee answered but never got the ACK")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// WaitBye waits for the far end's BYE and answers it.
func (u *UA) WaitBye(ctx context.Context, d *Dialog, timeout time.Duration) error {
	deadline := time.After(timeout)
	for {
		select {
		case m := <-u.inbox:
			if m.Method == "BYE" && m.Get("Call-ID") == d.callID {
				u.reply(m, 200, "OK", "", nil)
				d.Established = false
				return nil
			}
		case <-deadline:
			return errors.New("the callee never got the BYE")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Cancel sends a CANCEL for an INVITE that has no final answer yet (RFC 3261
// 9.1: same Via, Route, Request-URI, From, To and CSeq number) and waits for
// its 200 OK.
func (u *UA) Cancel(ctx context.Context, inv *Msg, timeout time.Duration) error {
	if inv == nil {
		return nil
	}
	c := &Msg{Method: "CANCEL", URI: inv.URI}
	c.Add("Via", inv.Get("Via"))
	c.Add("Max-Forwards", "70")
	for _, r := range inv.GetAll("Route") {
		c.Add("Route", r)
	}
	c.Add("From", inv.Get("From"))
	c.Add("To", inv.Get("To"))
	c.Add("Call-ID", inv.Get("Call-ID"))
	c.Add("CSeq", "1 CANCEL")
	c.Add("User-Agent", "EasyIMS-TestPhone/1")
	_, err := u.transact(ctx, c, timeout, nil)
	return err
}
