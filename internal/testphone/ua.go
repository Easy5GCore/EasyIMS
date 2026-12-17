package testphone

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Recorder keeps the messages of a run, as the phone saw them, for the run's
// trace. Digest responses and AUTS values are masked.
type Recorder struct {
	mu     sync.Mutex
	start  time.Time
	events []TraceMessage
}

// TraceMessage is one message sent or received.
type TraceMessage struct {
	AtMS    int64  `json:"at_ms" doc:"Milliseconds since the run started"`
	Line    string `json:"line" doc:"Test line, A or B"`
	Dir     string `json:"dir" enum:"send,recv" doc:"Sent to or received from the P-CSCF"`
	Summary string `json:"summary" doc:"The start line"`
	Text    string `json:"text" doc:"The whole message (secrets masked)"`
}

var maskRe = regexp.MustCompile(`(?i)(response|auts|cnonce)="[^"]*"`)

// NewRecorder starts a recorder.
func NewRecorder() *Recorder { return &Recorder{start: time.Now()} }

func (r *Recorder) add(line, dir string, raw []byte) {
	if r == nil {
		return
	}
	text := maskRe.ReplaceAllString(string(raw), `$1="<masked>"`)
	sum, _, _ := strings.Cut(text, "\r\n")
	if strings.Contains(strings.ToLower(text), "application/vnd.3gpp.sms") {
		// An SMS body is binary: show the headers only.
		text, _, _ = strings.Cut(text, "\r\n\r\n")
		text += "\r\n\r\n(RP-DATA body not shown)"
	}
	r.mu.Lock()
	r.events = append(r.events, TraceMessage{AtMS: time.Since(r.start).Milliseconds(), Line: line, Dir: dir, Summary: sum, Text: strings.ReplaceAll(text, "\r\n", "\n")})
	r.mu.Unlock()
}

// Events returns the recorded messages.
func (r *Recorder) Events() []TraceMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]TraceMessage{}, r.events...)
}

func token(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// UA is one test line: a SIP user agent that sits where a phone would,
// talking to the P-CSCF from its own source address.
type UA struct {
	Name   string
	IMSI   string
	MSISDN string
	Domain string
	Cred   Credentials
	// SQN is the highest sequence number the line has accepted; the caller
	// stores it between runs.
	SQN uint64

	rec   *Recorder
	conn  *net.UDPConn
	tcp   net.Listener // large requests arrive over TCP (the P-CSCF's udp_mtu_try_proto)
	proxy *net.UDPAddr
	ip    string
	port  int

	mu      sync.Mutex
	waiters map[string]chan *Msg
	inbox   chan *Msg
	// inCall: a call to a phone is up, and handles the phone's UPDATEs
	// (an SDP offer needs an answer) itself.
	inCall atomic.Bool

	regCallID    string
	regCSeq      int
	regTag       string
	instance     string
	serviceRoute []string
	assoc        []string
}

// NewUA opens the line's SIP socket on its source address.
func NewUA(name, imsi, msisdn, domain string, cred Credentials, sqn uint64, srcIP string, proxy *net.UDPAddr, rec *Recorder) (*UA, error) {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(srcIP), Port: 0})
	if err != nil {
		return nil, fmt.Errorf("line %s cannot use source address %s: %w", name, srcIP, err)
	}
	u := &UA{Name: name, IMSI: imsi, MSISDN: msisdn, Domain: domain, Cred: cred, SQN: sqn, rec: rec, conn: c, proxy: proxy,
		ip: srcIP, port: c.LocalAddr().(*net.UDPAddr).Port, waiters: map[string]chan *Msg{}, inbox: make(chan *Msg, 32),
		instance: "urn:uuid:" + token(4) + "-" + token(2) + "-" + token(2) + "-" + token(2) + "-" + token(6)}
	// The P-CSCF sends a request too large for UDP over TCP to the contact's
	// port, as it does to a phone; listen there too (best effort).
	if l, err := net.Listen("tcp", net.JoinHostPort(srcIP, strconv.Itoa(u.port))); err == nil {
		u.tcp = l
		go u.acceptLoop()
	}
	go u.readLoop()
	return u, nil
}

// Close closes the socket.
func (u *UA) Close() {
	_ = u.conn.Close()
	if u.tcp != nil {
		_ = u.tcp.Close()
	}
}

func (u *UA) acceptLoop() {
	for {
		c, err := u.tcp.Accept()
		if err != nil {
			return
		}
		go u.tcpRead(c)
	}
}

// tcpRead reads SIP messages from a stream, framed by Content-Length.
func (u *UA) tcpRead(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	for {
		_ = c.SetReadDeadline(time.Now().Add(60 * time.Second))
		var head []byte
		clen := 0
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			if t := strings.TrimRight(string(line), "\r\n"); t == "" {
				if len(head) == 0 {
					continue // keep-alive CRLF
				}
				head = append(head, line...)
				break
			} else if k, v, ok := strings.Cut(t, ":"); ok {
				if kk := strings.ToLower(strings.TrimSpace(k)); kk == "content-length" || kk == "l" {
					clen, _ = strconv.Atoi(strings.TrimSpace(v))
				}
			}
			head = append(head, line...)
		}
		body := make([]byte, clen)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		u.handle(append(head, body...))
	}
}

// Addr is the line's SIP address, host:port.
func (u *UA) Addr() string { return fmt.Sprintf("%s:%d", u.ip, u.port) }

func (u *UA) impi() string { return u.IMSI + "@" + u.Domain }
func (u *UA) impu() string { return "sip:" + u.IMSI + "@" + u.Domain }

func (u *UA) readLoop() {
	buf := make([]byte, 65535)
	for {
		n, _, err := u.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		u.handle(append([]byte{}, buf[:n]...))
	}
}

// handle dispatches one received message.
func (u *UA) handle(raw []byte) {
	m, err := ParseMsg(raw)
	if err != nil {
		return
	}
	u.rec.add(u.Name, "recv", raw)
	if m.Method == "" {
		n, meth := m.CSeq()
		u.mu.Lock()
		ch := u.waiters[waiterKey(m.Get("Call-ID"), n, meth)]
		u.mu.Unlock()
		if ch != nil {
			select {
			case ch <- m:
			default:
			}
		}
		return
	}
	switch {
	case m.Method == "INVITE" || m.Method == "ACK" || m.Method == "BYE" || m.Method == "CANCEL" || m.Method == "MESSAGE",
		m.Method == "UPDATE" && u.inCall.Load():
		select {
		case u.inbox <- m:
		default:
		}
	default: // NOTIFY, OPTIONS, UPDATE, INFO: politely accepted
		u.reply(m, 200, "OK", "", nil)
	}
}

// waiterKey names a client transaction: responses are matched on the
// Call-ID and the CSeq, number and method.
func waiterKey(callID string, cseq int, method string) string {
	return callID + "|" + strconv.Itoa(cseq) + "|" + method
}

func (u *UA) send(m *Msg) {
	b := m.Bytes()
	u.rec.add(u.Name, "send", b)
	_, _ = u.conn.WriteToUDP(b, u.proxy)
}

func (u *UA) via() string {
	return fmt.Sprintf("SIP/2.0/UDP %s:%d;branch=z9hG4bK%s;rport", u.ip, u.port, token(6))
}

func (u *UA) contactBase() string {
	return fmt.Sprintf("sip:%s@%s:%d;transport=udp", u.IMSI, u.ip, u.port)
}

// PANI is the P-Access-Network-Info the lines send: the access of a phone on
// LTE, which is what most phones are (ADR-0037).
const PANI = "3GPP-E-UTRAN-FDD;utran-cell-id-3gpp=0010100000000001"

func (u *UA) request(method, uri string) *Msg {
	m := &Msg{Method: method, URI: uri}
	m.Add("Via", u.via())
	m.Add("Max-Forwards", "70")
	return m
}

// transact sends a request and waits for its final response, calling prov for
// each provisional one. The request is repeated on the UDP timers until
// something answers.
func (u *UA) transact(ctx context.Context, m *Msg, timeout time.Duration, prov func(*Msg)) (*Msg, error) {
	callID := m.Get("Call-ID")
	n, meth := m.CSeq()
	key := waiterKey(callID, n, meth)
	ch := make(chan *Msg, 16)
	u.mu.Lock()
	u.waiters[key] = ch
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		delete(u.waiters, key)
		u.mu.Unlock()
	}()
	u.send(m)
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	retr, interval, got := time.NewTimer(500*time.Millisecond), 500*time.Millisecond, false
	defer retr.Stop()
	wantCSeq, _ := m.CSeq()
	for {
		select {
		case r := <-ch:
			if n, _ := r.CSeq(); n != wantCSeq {
				continue
			}
			got = true
			if r.Status >= 200 {
				return r, nil
			}
			if prov != nil {
				prov(r)
			}
		case <-retr.C:
			if !got {
				u.send(m)
				interval = min(interval*2, 4*time.Second)
				retr.Reset(interval)
			}
		case <-deadline.C:
			if got {
				return nil, errTimeoutAfterProvisional
			}
			return nil, errNoAnswer
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

var (
	errNoAnswer                = errors.New("no answer from the P-CSCF")
	errTimeoutAfterProvisional = errors.New("no final answer after a provisional one")
)

// reply sends a response to a request received.
func (u *UA) reply(req *Msg, status int, reason, toTag string, extra func(*Msg)) {
	r := &Msg{Status: status, Reason: reason}
	for _, v := range req.GetAll("Via") {
		r.Add("Via", v)
	}
	for _, v := range req.GetAll("Record-Route") {
		r.Add("Record-Route", v)
	}
	r.Add("From", req.Get("From"))
	to := req.Get("To")
	if toTag != "" && Param(to, "tag") == "" {
		to += ";tag=" + toTag
	}
	r.Add("To", to)
	r.Add("Call-ID", req.Get("Call-ID"))
	r.Add("CSeq", req.Get("CSeq"))
	if extra != nil {
		extra(r)
	}
	u.send(r)
}

// ErrRegister is a registration that failed, with the S-CSCF's or P-CSCF's
// answer.
type ErrRegister struct {
	Status int
	Reason string
	Detail string
}

func (e *ErrRegister) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("REGISTER answered %d %s", e.Status, e.Reason)
	}
	return e.Detail
}

// Register registers the line (expires > 0) or removes the registration
// (expires 0), answering the AKA challenge like a SIM.
func (u *UA) Register(ctx context.Context, expires int, timeout time.Duration) error {
	if u.regCallID == "" {
		u.regCallID = token(8) + "@" + u.ip
		u.regTag = token(4)
		u.regCSeq = 0
	}
	build := func(auth string) *Msg {
		u.regCSeq++
		uri := "sip:" + u.Domain
		m := u.request("REGISTER", uri)
		m.Add("From", fmt.Sprintf("<%s>;tag=%s", u.impu(), u.regTag))
		m.Add("To", fmt.Sprintf("<%s>", u.impu()))
		m.Add("Call-ID", u.regCallID)
		m.Add("CSeq", fmt.Sprintf("%d REGISTER", u.regCSeq))
		m.Add("Contact", fmt.Sprintf(`<%s>;expires=%d;+g.3gpp.icsi-ref="urn%%3Aurn-7%%3A3gpp-service.ims.icsi.mmtel";+g.3gpp.smsip;+sip.instance="<%s>"`, u.contactBase(), expires, u.instance))
		m.Add("Supported", "path, gruu")
		m.Add("Authorization", auth)
		m.Add("Allow", "INVITE, ACK, BYE, CANCEL, UPDATE, PRACK, NOTIFY, MESSAGE, REFER, OPTIONS")
		m.Add("User-Agent", "EasyIMS-TestPhone/1")
		m.Add("Expires", fmt.Sprint(expires))
		m.Add("P-Access-Network-Info", PANI)
		return m
	}
	uri := "sip:" + u.Domain
	auth := fmt.Sprintf(`Digest username="%s", realm="%s", uri="%s", nonce="", response=""`, u.impi(), u.Domain, uri)
	for attempt := 0; attempt < 4; attempt++ {
		resp, err := u.transact(ctx, build(auth), timeout, nil)
		if err != nil {
			return &ErrRegister{Detail: "REGISTER: " + err.Error() + " (is the P-CSCF running and reachable from the test phone's source address?)"}
		}
		switch {
		case resp.Status == 200:
			u.serviceRoute = resp.GetAll("Service-Route")
			u.assoc = nil
			for _, v := range resp.GetAll("P-Associated-URI") {
				u.assoc = append(u.assoc, splitList(v)...)
			}
			return nil
		case resp.Status == 401 && attempt < 3:
			www := resp.Get("WWW-Authenticate")
			if www == "" {
				return &ErrRegister{Status: 401, Reason: resp.Reason, Detail: "401 without a challenge"}
			}
			ch, err := Answer(u.Cred, www, u.impi(), "REGISTER", uri, u.SQN, token(8))
			if err != nil {
				return &ErrRegister{Detail: "AKA challenge: " + err.Error()}
			}
			if ch.Resync != "" {
				auth = ResyncAuthorization(www, u.impi(), uri, ch.Resync)
				continue
			}
			u.SQN = ch.SQN
			auth = ch.Authorization
		default:
			return &ErrRegister{Status: resp.Status, Reason: resp.Reason}
		}
	}
	return &ErrRegister{Detail: "the S-CSCF kept challenging after three answers"}
}
