package testphone

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A call from a test line to a real phone (Test phone page, "Call a
// phone"): the line registers, calls the number or identity the user gave
// through the P-CSCF like a phone on LTE, acknowledges reliable provisional
// responses (PRACK, RFC 3262) as VoLTE phones ask, plays the test tone in the
// codec the phone answered with, measures the audio both ways, hangs up after
// the time set or when the user presses Hang up, and de-registers. The run is
// stored in the test phone history like a scheduled one.

// Steps of a call to a phone (the register, call, hang-up and de-register
// steps are the scheduled run's).
const (
	StepMediaToCallee   = "media_to_callee"
	StepMediaFromCallee = "media_from_callee"
)

func init() {
	StepLabels[StepMediaToCallee] = "Tone to the callee"
	StepLabels[StepMediaFromCallee] = "Audio from the callee"
}

// Kinds of run in the history.
const (
	KindSelfTest = "self_test"
	KindCall     = "call"
	KindServices = "services"
)

// Call states, in order.
const (
	CallStarting    = "starting"
	CallRegistering = "registering"
	CallCalling     = "calling"
	CallRinging     = "ringing"
	CallAnswered    = "answered"
	CallEnding      = "ending"
	CallEnded       = "ended"
)

// Who ended a call.
const (
	HangupTimer  = "timer"
	HangupUser   = "user"
	HangupCallee = "callee"
	HangupError  = "error"
)

// Limits of a call.
const (
	DefaultCallSeconds = 20
	DefaultRingSeconds = 45
	MaxCallSeconds     = 600
	MaxRingSeconds     = 120
)

// TestPhoneCallRequest is what the Call a phone form sends.
type TestPhoneCallRequest struct {
	Line      string `json:"line" enum:"A,B" doc:"The test line that calls"`
	Target    string `json:"target" minLength:"1" maxLength:"256" doc:"Who to call: a number (digits, * and #, an optional leading +), or a sip:, sips: or tel: URI such as a subscriber's IMPU"`
	DurationS int    `json:"duration_s,omitempty" required:"false" minimum:"0" maximum:"600" doc:"Seconds the call stays up after the answer before the test line hangs up (5 to 600; 0 means 20)"`
	RingS     int    `json:"ring_s,omitempty" required:"false" minimum:"0" maximum:"120" doc:"Seconds to wait for the answer before the test line cancels (5 to 120; 0 means 45)"`
}

// TestPhoneCallEvent is one line of a call's progress.
type TestPhoneCallEvent struct {
	AtMS int64  `json:"at_ms" doc:"Milliseconds since the call was placed"`
	Kind string `json:"kind" enum:"info,send,recv,ok,error" doc:"info; send or recv (a SIP message); ok; error"`
	Text string `json:"text"`
}

// CallAnsweredBy is what the 200 OK says about who answered.
type CallAnsweredBy struct {
	Identity  string `json:"identity" doc:"P-Asserted-Identity of the answer, else its To"`
	Contact   string `json:"contact,omitempty" required:"false" doc:"The answering device's Contact"`
	UserAgent string `json:"user_agent,omitempty" required:"false" doc:"The answering device's User-Agent or Server"`
	Diverted  bool   `json:"diverted" doc:"The answer carries History-Info or Diversion: the call was forwarded (for example to voicemail)"`
}

// TestPhoneCall is a call to a phone, live or just ended.
type TestPhoneCall struct {
	ID           string               `json:"id"`
	RunID        uint64               `json:"run_id,omitempty" required:"false" doc:"The run in the history, once the call has ended and been stored"`
	Active       bool                 `json:"active" doc:"The call is still in progress"`
	State        string               `json:"state" enum:"starting,registering,calling,ringing,answered,ending,ended"`
	By           string               `json:"by" doc:"The user who placed the call"`
	Line         string               `json:"line" enum:"A,B"`
	From         string               `json:"from" doc:"The calling test line's number"`
	Target       string               `json:"target" doc:"Who was called, as given"`
	RequestURI   string               `json:"request_uri" doc:"The INVITE's Request-URI"`
	TargetHidden bool                 `json:"target_hidden,omitempty" required:"false" doc:"Who was called and who answered are hidden: they need subscribers.read"`
	DurationS    int                  `json:"duration_s"`
	RingS        int                  `json:"ring_s"`
	StartedAt    time.Time            `json:"started_at"`
	AnsweredAt   *time.Time           `json:"answered_at,omitempty" required:"false"`
	EndedAt      *time.Time           `json:"ended_at,omitempty" required:"false"`
	ProgressMS   *int64               `json:"progress_ms,omitempty" required:"false" doc:"INVITE to the first 183 Session Progress"`
	RingingMS    *int64               `json:"ringing_ms,omitempty" required:"false" doc:"INVITE to the first 180 Ringing"`
	AnswerMS     *int64               `json:"answer_ms,omitempty" required:"false" doc:"INVITE to the 200 OK"`
	TalkMS       int64                `json:"talk_ms" doc:"How long the call has been (was) up"`
	SIPStatus    int                  `json:"sip_status,omitempty" required:"false" doc:"The INVITE's final response"`
	SIPReason    string               `json:"sip_reason,omitempty" required:"false"`
	Reason       string               `json:"reason,omitempty" required:"false" doc:"The Reason or Warning header of a failure response"`
	AnsweredBy   *CallAnsweredBy      `json:"answered_by,omitempty" required:"false"`
	Codec        *CallCodec           `json:"codec,omitempty" required:"false"`
	ToCallee     CallMediaStats       `json:"to_callee" doc:"The tone the test line sent; loss and jitter as the phone reported them over RTCP"`
	FromCallee   CallMediaStats       `json:"from_callee" doc:"The audio the test line received from the phone"`
	FarEnd       *CallFarEnd          `json:"far_end,omitempty" required:"false" doc:"The phone's RTCP reports, when it sent any"`
	HangupBy     string               `json:"hangup_by,omitempty" required:"false" enum:"timer,user,callee,error" doc:"Who ended the call"`
	HangupUser   string               `json:"hangup_user,omitempty" required:"false" doc:"The user who pressed Hang up"`
	OK           bool                 `json:"ok"`
	FailedStep   string               `json:"failed_step,omitempty" required:"false"`
	Error        string               `json:"error,omitempty" required:"false"`
	Steps        []TestPhoneStep      `json:"steps"`
	Events       []TestPhoneCallEvent `json:"events"`
	Trace        []TraceMessage       `json:"trace,omitempty" required:"false" doc:"The SIP messages so far (live view only)"`
}

var (
	callNumberStrip = strings.NewReplacer(" ", "", "-", "", ".", "", "(", "", ")", "")
	errNotNumber    = errors.New("not a number")
)

// callNumber reads a dialled number: digits, * and #, an optional leading +.
func callNumber(s string) (string, error) {
	n := strings.TrimPrefix(callNumberStrip.Replace(s), "+")
	if len(n) < 2 || len(n) > 32 {
		return "", errNotNumber
	}
	for _, r := range n {
		if (r < '0' || r > '9') && r != '*' && r != '#' {
			return "", errNotNumber
		}
	}
	return n, nil
}

// requestURI turns what the user gave into the INVITE's Request-URI: a
// number as sip:<digits>@<domain>, the form the scheduled run uses and the
// S-CSCF normalises; a SIP or tel URI as given.
func requestURI(target, domain string) (uri string, number string, err error) {
	t := strings.TrimSpace(target)
	low := strings.ToLower(t)
	if strings.HasPrefix(low, "sip:") || strings.HasPrefix(low, "sips:") || strings.HasPrefix(low, "tel:") {
		if len(t) > 256 || strings.ContainsAny(t, " \t\r\n<>\"") {
			return "", "", InputError{"the URI has spaces or characters a SIP URI cannot have"}
		}
		user := t[strings.Index(t, ":")+1:]
		if user == "" || strings.HasPrefix(user, "@") {
			return "", "", InputError{"the URI has no user part"}
		}
		return t, bareNumber(t), nil
	}
	if strings.HasPrefix(low, "urn:") {
		return "", "", InputError{"the test phone calls numbers and SIP or tel URIs only"}
	}
	n, err := callNumber(t)
	if err != nil {
		return "", "", InputError{"give a number (digits, * or #, an optional leading +) or a sip: or tel: URI"}
	}
	return "sip:" + strings.ReplaceAll(n, "#", "%23") + "@" + domain, n, nil
}

// normaliseCall checks the request against the settings and the site.
func normaliseCall(req TestPhoneCallRequest, set TestPhoneSettings, site SiteInfo) (TestPhoneCallRequest, string, error) {
	bad := func(f string, a ...any) error { return InputError{fmt.Sprintf(f, a...)} }
	req.Line = strings.ToUpper(strings.TrimSpace(req.Line))
	if req.Line != "A" && req.Line != "B" {
		return req, "", bad("the calling line is A or B")
	}
	if req.DurationS == 0 {
		req.DurationS = DefaultCallSeconds
	}
	if req.RingS == 0 {
		req.RingS = DefaultRingSeconds
	}
	if req.DurationS < 5 || req.DurationS > MaxCallSeconds {
		return req, "", bad("the call lasts 5 to %d seconds", MaxCallSeconds)
	}
	if req.RingS < 5 || req.RingS > MaxRingSeconds {
		return req, "", bad("the test line waits 5 to %d seconds for the answer", MaxRingSeconds)
	}
	req.Target = strings.TrimSpace(req.Target)
	uri, num, err := requestURI(req.Target, site.Domain)
	if err != nil {
		return req, "", err
	}
	if num != "" && (num == set.MSISDNA || num == set.MSISDNB) {
		return req, "", bad("%s is a test line: call a real phone (the scheduled run tests the lines with each other)", num)
	}
	for _, e := range site.EmergencyNumbers {
		if num != "" && num == strings.TrimPrefix(e, "+") {
			return req, "", bad("%s is an emergency number: the test phone never calls one", num)
		}
	}
	if strings.Contains(strings.ToLower(uri), "urn:service:sos") {
		return req, "", bad("the test phone never places emergency calls")
	}
	return req, uri, nil
}

// CallConfig is everything a call needs.
type CallConfig struct {
	Domain     string
	Proxy      *net.UDPAddr
	LineName   string
	Line       Line
	RequestURI string
	Target     string
	Duration   time.Duration
	Ring       time.Duration
	Register   time.Duration // default 10 s
}

// liveCall is the call in progress, as the API shows it.
type liveCall struct {
	mu     sync.Mutex
	c      TestPhoneCall
	start  time.Time
	rec    *Recorder
	media  *callMedia
	hangup chan string     // the user who pressed Hang up
	pre    []TestPhoneStep // steps before runCall's (the provisioning)
	notify func()
}

func newLiveCall(id, by string, req TestPhoneCallRequest, from, ruri string, notify func()) *liveCall {
	now := time.Now()
	if notify == nil {
		notify = func() {}
	}
	return &liveCall{start: now, rec: NewRecorder(), hangup: make(chan string, 1), notify: notify,
		c: TestPhoneCall{ID: id, Active: true, State: CallStarting, By: by, Line: req.Line, From: from, Target: req.Target, RequestURI: ruri,
			DurationS: req.DurationS, RingS: req.RingS, StartedAt: now.UTC(), Steps: []TestPhoneStep{}, Events: []TestPhoneCallEvent{}}}
}

func (l *liveCall) event(kind, f string, a ...any) {
	l.mu.Lock()
	l.c.Events = append(l.c.Events, TestPhoneCallEvent{AtMS: time.Since(l.start).Milliseconds(), Kind: kind, Text: fmt.Sprintf(f, a...)})
	l.mu.Unlock()
	l.notify()
}

func (l *liveCall) update(fn func(c *TestPhoneCall)) {
	l.mu.Lock()
	fn(&l.c)
	l.mu.Unlock()
	l.notify()
}

func (l *liveCall) setMedia(m *callMedia) {
	l.mu.Lock()
	l.media = m
	l.mu.Unlock()
}

// refreshMedia copies the media counters into the call.
func (l *liveCall) refreshMedia() {
	l.mu.Lock()
	m := l.media
	l.mu.Unlock()
	if m == nil {
		return
	}
	out, in, far, _ := m.stats()
	l.mu.Lock()
	l.c.ToCallee, l.c.FromCallee, l.c.FarEnd = out, in, far
	if l.c.AnsweredAt != nil && l.c.EndedAt == nil {
		l.c.TalkMS = time.Since(*l.c.AnsweredAt).Milliseconds()
	}
	l.mu.Unlock()
}

// snapshot is the call as it stands, with the SIP messages so far.
func (l *liveCall) snapshot() TestPhoneCall {
	if l.isActive() {
		l.refreshMedia()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.c
	c.Events = append([]TestPhoneCallEvent{}, l.c.Events...)
	c.Steps = append([]TestPhoneStep{}, l.c.Steps...)
	c.Trace = l.rec.Events()
	return c
}

func (l *liveCall) isActive() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.c.Active
}

func msPtr(d time.Duration) *int64 {
	v := d.Milliseconds()
	return &v
}

// hasOption reports whether an option-tag list (Require, Supported) has tag.
func hasOption(list, tag string) bool {
	for _, t := range strings.Split(list, ",") {
		if strings.EqualFold(strings.TrimSpace(t), tag) {
			return true
		}
	}
	return false
}

func hasSDP(m *Msg) bool {
	return len(m.Body) > 0 && strings.Contains(strings.ToLower(m.Get("Content-Type")), "application/sdp")
}

// outCall is the test line's side of a call to a phone.
type outCall struct {
	u       *UA
	media   *callMedia
	lc      *liveCall
	cfg     CallConfig
	sess    *sdpSession
	contact string
	inv     *Msg
	d       *Dialog
	invCh   chan *Msg // responses to the INVITE, for the whole call (a lost ACK brings the 200 OK again)
	unwatch func()
	ack     *Msg
	sentAt  time.Time
	rseq    map[string]uint32 // the last RSeq acknowledged, per To tag (early dialog)
	answer  bool              // an SDP answer arrived (reliable 18x or 200 OK)
	codec   CallCodec
	pracks  sync.WaitGroup
}

// watch receives the responses to one request (by Call-ID and CSeq) until
// the returned function is called.
func (u *UA) watch(callID string, cseq int, method string) (chan *Msg, func()) {
	key := waiterKey(callID, cseq, method)
	ch := make(chan *Msg, 32)
	u.mu.Lock()
	u.waiters[key] = ch
	u.mu.Unlock()
	return ch, func() {
		u.mu.Lock()
		if u.waiters[key] == ch {
			delete(u.waiters, key)
		}
		u.mu.Unlock()
	}
}

// buildInvite is the INVITE a VoLTE phone on LTE would send: the MMTel
// service, the offer with AMR-WB and AMR first, 100rel supported.
func (oc *outCall) buildInvite() *Msg {
	u := oc.u
	toURI := oc.cfg.RequestURI
	oc.d = &Dialog{callID: token(8) + "@" + u.ip, localTag: token(4), cseq: 1, localURI: u.pubURI(), remoteURI: toURI}
	oc.contact = fmt.Sprintf(`<sip:%s@%s:%d;transport=udp>;+g.3gpp.icsi-ref="urn%%3Aurn-7%%3A3gpp-service.ims.icsi.mmtel";audio`, u.MSISDN, u.ip, u.port)
	m := u.request("INVITE", toURI)
	for _, r := range u.serviceRoute {
		m.Add("Route", r)
	}
	m.Add("From", fmt.Sprintf("<%s>;tag=%s", oc.d.localURI, oc.d.localTag))
	m.Add("To", fmt.Sprintf("<%s>", toURI))
	m.Add("Call-ID", oc.d.callID)
	m.Add("CSeq", "1 INVITE")
	m.Add("Contact", oc.contact)
	m.Add("Accept", "application/sdp")
	m.Add("Accept-Contact", `*;+g.3gpp.icsi-ref="urn%3Aurn-7%3A3gpp-service.ims.icsi.mmtel"`)
	m.Add("P-Preferred-Service", "urn:urn-7:3gpp-service.ims.icsi.mmtel")
	m.Add("P-Preferred-Identity", "<"+oc.d.localURI+">")
	m.Add("P-Access-Network-Info", PANI)
	m.Add("Allow", "ACK,BYE,CANCEL,INFO,INVITE,MESSAGE,NOTIFY,OPTIONS,PRACK,REFER,UPDATE")
	m.Add("Supported", "100rel")
	m.Add("User-Agent", "EasyIMS-TestPhone/1")
	m.Add("Content-Type", "application/sdp")
	m.Body = callOfferSDP(oc.sess, u.ip, oc.media.Port)
	return m
}

// cancel sends a CANCEL for the INVITE (RFC 3261 9.1): its Via, Route,
// Request-URI, From, To and CSeq number.
func (oc *outCall) cancel(ctx context.Context) {
	inv := oc.inv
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
	oc.lc.event("send", "CANCEL")
	go func() {
		resp, err := oc.u.transact(ctx, c, 8*time.Second, nil)
		switch {
		case err != nil:
			oc.lc.event("error", "CANCEL: %v", err)
		default:
			oc.lc.event("recv", "%d %s (CANCEL)", resp.Status, resp.Reason)
		}
	}()
}

// ackFailure acknowledges a failure response to the INVITE: same Via
// (branch), Route and Request-URI as the INVITE, the response's To (RFC
// 3261 17.1.1.3), so the proxy's transaction stops retransmitting it.
func (oc *outCall) ackFailure(r *Msg) {
	inv := oc.inv
	a := &Msg{Method: "ACK", URI: inv.URI}
	a.Add("Via", inv.Get("Via"))
	a.Add("Max-Forwards", "70")
	for _, rr := range inv.GetAll("Route") {
		a.Add("Route", rr)
	}
	a.Add("From", inv.Get("From"))
	a.Add("To", r.Get("To"))
	a.Add("Call-ID", inv.Get("Call-ID"))
	a.Add("CSeq", "1 ACK")
	oc.u.send(a)
}

// prack acknowledges a reliable provisional response (RFC 3262 7.2), in
// the early dialog the response made.
func (oc *outCall) prack(ctx context.Context, r *Msg, rseq uint32) {
	u := oc.u
	oc.d.cseq++
	target := URIOf(r.Get("Contact"))
	if target == "" {
		target = oc.cfg.RequestURI
	}
	p := u.request("PRACK", target)
	for _, rr := range reverse(r.GetAll("Record-Route")) {
		p.Add("Route", rr)
	}
	p.Add("From", fmt.Sprintf("<%s>;tag=%s", oc.d.localURI, oc.d.localTag))
	p.Add("To", r.Get("To"))
	p.Add("Call-ID", oc.d.callID)
	p.Add("CSeq", fmt.Sprintf("%d PRACK", oc.d.cseq))
	p.Add("RAck", fmt.Sprintf("%d 1 INVITE", rseq))
	p.Add("User-Agent", "EasyIMS-TestPhone/1")
	oc.lc.event("send", "PRACK for the reliable %d (RSeq %d)", r.Status, rseq)
	oc.pracks.Add(1)
	go func() {
		defer oc.pracks.Done()
		resp, err := u.transact(ctx, p, 10*time.Second, nil)
		switch {
		case err != nil:
			oc.lc.event("error", "PRACK: %v", err)
		case resp.Status/100 == 2:
			oc.lc.event("recv", "%d %s (PRACK)", resp.Status, resp.Reason)
		default:
			oc.lc.event("error", "PRACK answered %d %s", resp.Status, resp.Reason)
		}
	}()
}

// takeAnswer reads the phone's SDP answer and points the audio at it.
func (oc *outCall) takeAnswer(body []byte) error {
	sd, err := parseSDPAudio(body)
	if err != nil {
		return err
	}
	c, err := chooseCodec(sd)
	if err != nil {
		return err
	}
	if err := oc.media.setRemote(sd, c); err != nil {
		return err
	}
	if !oc.answer || c.Name != oc.codec.Name || c.PT != oc.codec.PT {
		desc := c.Name
		if c.isAMR() {
			pack := "bandwidth-efficient"
			if c.OctetAlign {
				pack = "octet-aligned"
			}
			desc = fmt.Sprintf("%s %s, %s", c.Name, c.Bitrate, pack)
		}
		oc.lc.event("info", "Codec: %s (payload type %d); the phone's audio goes to the media proxy at %s", desc, c.PT, sd.Addr)
	}
	oc.answer, oc.codec = true, c
	cc := c
	oc.lc.update(func(x *TestPhoneCall) { x.Codec = &cc })
	return nil
}

// provisional handles a 1xx to the INVITE.
func (oc *outCall) provisional(ctx context.Context, r *Msg) {
	since := time.Since(oc.sentAt)
	rel := hasOption(r.Get("Require"), "100rel") && r.Get("RSeq") != ""
	text := fmt.Sprintf("%d %s", r.Status, r.Reason)
	if hasSDP(r) {
		text += ", with SDP"
	}
	if rel {
		text += ", reliable"
	}
	oc.lc.event("recv", "%s", text)
	switch {
	case r.Status == 183:
		oc.lc.update(func(c *TestPhoneCall) {
			if c.ProgressMS == nil {
				c.ProgressMS = msPtr(since)
			}
			c.State = CallRinging
		})
	case r.Status == 180:
		oc.lc.update(func(c *TestPhoneCall) {
			if c.RingingMS == nil {
				c.RingingMS = msPtr(since)
			}
			c.State = CallRinging
		})
	}
	if hasSDP(r) && rel {
		// A reliable 18x carries the answer to the INVITE's offer (RFC 3262 5).
		if err := oc.takeAnswer(r.Body); err != nil {
			oc.lc.event("error", "The %d's SDP: %v", r.Status, err)
		}
	} else if hasSDP(r) && !oc.answer {
		// An unreliable 18x's SDP is a preview of the answer (early media).
		if err := oc.takeAnswer(r.Body); err != nil {
			oc.lc.event("error", "The %d's SDP: %v", r.Status, err)
		}
	}
	if rel {
		n, err := strconv.ParseUint(strings.TrimSpace(r.Get("RSeq")), 10, 32)
		tag := Param(r.Get("To"), "tag")
		if err == nil && tag != "" && uint32(n) > oc.rseq[tag] {
			oc.rseq[tag] = uint32(n)
			oc.prack(ctx, r, uint32(n))
		}
	}
}

// inviteResult is how the INVITE ended.
type inviteResult struct {
	final     *Msg
	cancelled string // why the line sent CANCEL, if it did
	err       error  // no final response
}

// invite sends the INVITE and follows it to its final response, sending
// CANCEL when the ring time runs out or the user hangs up first.
func (oc *outCall) invite(ctx context.Context) inviteResult {
	u := oc.u
	oc.inv = oc.buildInvite()
	oc.invCh, oc.unwatch = u.watch(oc.d.callID, 1, "INVITE")
	oc.sentAt = time.Now()
	u.send(oc.inv)
	oc.lc.event("send", "INVITE (offer: AMR-WB, AMR, PCMA, PCMU)")
	oc.lc.update(func(c *TestPhoneCall) { c.State = CallCalling })

	retr, interval := time.NewTimer(500*time.Millisecond), 500*time.Millisecond
	defer retr.Stop()
	timerB := time.NewTimer(32 * time.Second)
	defer timerB.Stop()
	ring := time.NewTimer(oc.cfg.Ring)
	defer ring.Stop()
	var cancelWait <-chan time.Time
	got, cancelSent := false, false
	why := ""
	wantCancel := func(reason string) {
		if why != "" {
			return
		}
		why = reason
		if got && !cancelSent {
			oc.cancel(ctx)
			cancelSent = true
			cancelWait = time.After(32 * time.Second)
		}
	}
	for {
		select {
		case r := <-oc.invCh:
			if !got {
				got = true
				timerB.Stop()
				if why != "" && !cancelSent {
					// A CANCEL waits for the first provisional response (RFC 3261 9.1).
					oc.cancel(ctx)
					cancelSent = true
					cancelWait = time.After(32 * time.Second)
				}
			}
			if r.Status < 200 {
				oc.provisional(ctx, r)
				continue
			}
			return inviteResult{final: r, cancelled: why}
		case <-retr.C:
			if !got {
				u.send(oc.inv)
				interval = min(interval*2, 4*time.Second)
				retr.Reset(interval)
			}
		case <-timerB.C:
			if !got {
				return inviteResult{err: errNoAnswer, cancelled: why}
			}
		case <-ring.C:
			wantCancel(fmt.Sprintf("no answer within %d s", int(oc.cfg.Ring.Seconds())))
		case who := <-oc.lc.hangup:
			wantCancel("cancelled by " + who + " before the answer")
			oc.lc.update(func(c *TestPhoneCall) { c.HangupBy, c.HangupUser = HangupUser, who })
		case m := <-u.inbox:
			oc.inCall(m) // an UPDATE in the early dialog
		case <-cancelWait:
			return inviteResult{err: errors.New("the INVITE did not end after the CANCEL"), cancelled: why}
		case <-ctx.Done():
			if got && !cancelSent {
				oc.cancel(context.WithoutCancel(ctx))
			}
			return inviteResult{err: ctx.Err(), cancelled: why}
		}
	}
}

// answeredBy reads who answered from the 200 OK.
func answeredBy(r *Msg) *CallAnsweredBy {
	a := &CallAnsweredBy{Identity: URIOf(r.Get("P-Asserted-Identity")), Contact: URIOf(r.Get("Contact")), UserAgent: r.Get("User-Agent")}
	if a.Identity == "" {
		a.Identity = URIOf(r.Get("To"))
	}
	if a.UserAgent == "" {
		a.UserAgent = r.Get("Server")
	}
	a.Diverted = r.Get("History-Info") != "" || r.Get("Diversion") != ""
	return a
}

// failureReason is the Reason or Warning of a failure response.
func failureReason(r *Msg) string {
	if v := r.Get("Reason"); v != "" {
		return v
	}
	return r.Get("Warning")
}

// inCall answers what the phone sends during the call; it returns true when
// the phone hung up.
func (oc *outCall) inCall(m *Msg) bool {
	u := oc.u
	ours := m.Get("Call-ID") == oc.d.callID
	switch {
	case m.Method == "INVITE" && !ours:
		// Someone calls the test line while it is registered for this call:
		// it takes no calls.
		u.reply(m, 486, "Busy Here", "", nil)
		oc.lc.event("info", "An incoming call to the test line was refused (486)")
		return false
	case (m.Method == "BYE" || m.Method == "UPDATE") && !ours:
		u.reply(m, 481, "Call/Transaction Does Not Exist", "", nil)
		return false
	}
	switch m.Method {
	case "BYE":
		u.reply(m, 200, "OK", "", nil)
		oc.lc.event("recv", "BYE from the callee")
		return true
	case "UPDATE", "INVITE":
		oc.lc.event("recv", "%s from the callee", m.Method)
		if !hasSDP(m) {
			u.reply(m, 200, "OK", "", func(r *Msg) {
				r.Add("Contact", oc.contact)
				if m.Method == "INVITE" {
					r.Add("Content-Type", "application/sdp")
					r.Body = callOfferSDP(oc.sess, u.ip, oc.media.Port)
				}
			})
			return false
		}
		offer, err := parseSDPAudio(m.Body)
		var body []byte
		var c CallCodec
		if err == nil {
			body, c, err = answerSDP(oc.sess, u.ip, oc.media.Port, offer)
		}
		if err != nil {
			u.reply(m, 488, "Not Acceptable Here", "", nil)
			oc.lc.event("error", "488 to the %s: %v", m.Method, err)
			return false
		}
		if err := oc.media.setRemote(offer, c); err != nil {
			u.reply(m, 488, "Not Acceptable Here", "", nil)
			oc.lc.event("error", "488 to the %s: %v", m.Method, err)
			return false
		}
		u.reply(m, 200, "OK", "", func(r *Msg) {
			r.Add("Contact", oc.contact)
			r.Add("Content-Type", "application/sdp")
			r.Body = body
		})
		oc.codec = c
		cc := c
		oc.lc.update(func(x *TestPhoneCall) { x.Codec = &cc })
		oc.lc.event("send", "200 OK with the SDP answer (%s, direction %s)", c.Name, offer.Direction)
	case "CANCEL", "MESSAGE":
		u.reply(m, 200, "OK", "", nil)
	}
	return false
}

// RunCall places one call and always cleans up: hang up a call left up and
// de-register the line.
func runCall(ctx context.Context, cfg CallConfig, lc *liveCall) *Result {
	if cfg.Register <= 0 {
		cfg.Register = 10 * time.Second
	}
	regStep := StepRegisterA
	if cfg.LineName == "B" {
		regStep = StepRegisterB
	}
	names := []string{regStep, StepCallSetup, StepCallAnswer, StepMediaToCallee, StepMediaFromCallee, StepHangup, StepDeregister}
	res := &Result{StartedAt: lc.start.UTC(), SQN: map[string]uint64{}}
	rn := &runner{res: res, idx: map[string]int{}, start: map[string]time.Time{}}
	for i, n := range names {
		res.Steps = append(res.Steps, TestPhoneStep{Name: n, Label: StepLabels[n], Status: StatusSkipped})
		rn.idx[n] = i
	}
	publish := func() {
		lc.update(func(c *TestPhoneCall) { c.Steps = append(append([]TestPhoneStep{}, lc.pre...), res.Steps...) })
	}
	end := func(step string, err error, detail, callID string) bool {
		ok := rn.end(step, err, detail, callID)
		if !ok {
			lc.event("error", "%s: %v", StepLabels[step], err)
		}
		publish()
		return ok
	}
	defer func() {
		res.FinishedAt = time.Now().UTC()
		res.OK = res.FailedStep == ""
		res.Trace = lc.rec.Events()
	}()
	fail := func(err error) *Result {
		rn.begin(regStep)
		end(regStep, err, "", "")
		return res
	}

	u, err := NewUA(cfg.LineName, cfg.Line.IMSI, cfg.Line.MSISDN, cfg.Domain, cfg.Line.Cred, cfg.Line.SQN, cfg.Line.SrcIP, cfg.Proxy, lc.rec)
	if err != nil {
		return fail(err)
	}
	defer u.Close()
	defer func() { res.SQN[cfg.LineName] = u.SQN }()
	media, err := openCallMedia(cfg.Line.SrcIP)
	if err != nil {
		return fail(err)
	}
	defer media.Close()
	lc.setMedia(media)

	registered := false
	oc := &outCall{u: u, media: media, lc: lc, cfg: cfg, sess: newSDPSession(), rseq: map[string]uint32{}}
	defer func() {
		if oc.unwatch != nil {
			oc.unwatch()
		}
	}()
	established := false
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if established {
			_ = u.Bye(cctx, oc.d, 5*time.Second)
		}
		oc.pracks.Wait()
		if registered {
			_ = u.Register(cctx, 0, 5*time.Second)
		}
	}()

	// Register.
	lc.update(func(c *TestPhoneCall) { c.State = CallRegistering })
	lc.event("info", "Registering line %s with the P-CSCF (IMS-AKA)", cfg.LineName)
	rn.begin(regStep)
	err = u.Register(ctx, 3600, cfg.Register)
	registered = err == nil
	detail := ""
	if err == nil {
		detail = fmt.Sprintf("%d public identities", len(u.assoc))
		lc.event("ok", "Line %s registered", cfg.LineName)
	}
	if !end(regStep, err, detail, u.regCallID) {
		return res
	}
	time.Sleep(300 * time.Millisecond) // let the registration reach the S-CSCF's location store
	u.inCall.Store(true)

	// Call set-up and answer.
	rn.begin(StepCallSetup)
	ir := oc.invite(ctx)
	callID := oc.d.callID
	c := lc.snapshot()
	rang := c.ProgressMS != nil || c.RingingMS != nil
	ringDetail := func() string {
		var p []string
		if c.ProgressMS != nil {
			p = append(p, fmt.Sprintf("183 after %d ms", *c.ProgressMS))
		}
		if c.RingingMS != nil {
			p = append(p, fmt.Sprintf("180 after %d ms", *c.RingingMS))
		}
		return strings.Join(p, ", ")
	}
	if ir.err != nil || ir.final.Status/100 != 2 {
		var why error
		switch {
		case ir.err != nil && errors.Is(ir.err, errNoAnswer):
			why = errors.New("INVITE: no answer from the P-CSCF")
		case ir.err != nil:
			why = fmt.Errorf("INVITE: %v", ir.err)
		default:
			r := ir.final
			oc.ackFailure(r)
			reason := failureReason(r)
			lc.update(func(x *TestPhoneCall) { x.SIPStatus, x.SIPReason, x.Reason = r.Status, r.Reason, reason })
			lc.event("recv", "%d %s", r.Status, r.Reason)
			msg := fmt.Sprintf("INVITE answered %d %s", r.Status, r.Reason)
			if reason != "" {
				msg += " (" + reason + ")"
			}
			if ir.cancelled != "" {
				msg = ir.cancelled + "; " + msg
			} else if hint := failureHint(r.Status); hint != "" {
				msg += ": " + hint
			}
			why = errors.New(msg)
		}
		if !rang {
			end(StepCallSetup, why, "", callID)
			return res
		}
		end(StepCallSetup, nil, ringDetail(), callID)
		rn.start[StepCallAnswer] = oc.sentAt
		end(StepCallAnswer, why, "", callID)
		return res
	}
	r := ir.final
	answered := time.Now()
	answeredUTC := answered.UTC()
	oc.d.remoteTag = Param(r.Get("To"), "tag")
	oc.d.routes = reverse(r.GetAll("Record-Route"))
	oc.d.target = URIOf(r.Get("Contact"))
	if oc.d.target == "" {
		oc.d.target = cfg.RequestURI
	}
	oc.ack = u.sendDialogRequestPrepared(oc.d, "ACK", 1)
	var sdpErr error
	if hasSDP(r) {
		sdpErr = oc.takeAnswer(r.Body)
	} else if !oc.answer {
		sdpErr = errors.New("neither the 200 OK nor a reliable provisional response had an SDP answer")
	}
	u.send(oc.ack)
	established = true
	who := answeredBy(r)
	lc.event("recv", "%d %s: answered", r.Status, r.Reason)
	lc.event("send", "ACK")
	lc.update(func(x *TestPhoneCall) {
		x.State, x.AnsweredAt, x.AnswerMS, x.AnsweredBy = CallAnswered, &answeredUTC, msPtr(answered.Sub(oc.sentAt)), who
		x.SIPStatus, x.SIPReason = r.Status, r.Reason
	})
	if rang {
		end(StepCallSetup, nil, ringDetail(), callID)
	} else {
		end(StepCallSetup, nil, "answered without ringing", callID)
	}
	rn.start[StepCallAnswer] = oc.sentAt
	if sdpErr != nil {
		end(StepCallAnswer, fmt.Errorf("the call was answered but the audio cannot start: %v", sdpErr), "", callID)
		return res
	}
	if ir.cancelled != "" {
		// The 200 OK crossed the CANCEL: the cleanup hangs up at once.
		end(StepCallAnswer, fmt.Errorf("answered just as the test line cancelled (%s); hung up at once", ir.cancelled), "", callID)
		return res
	}
	// Who answered is in the call's AnsweredBy, not here: a step's detail
	// is shown to every reader of the history.
	ansDetail := fmt.Sprintf("after %.1f s", answered.Sub(oc.sentAt).Seconds())
	if who.Diverted {
		ansDetail += ", forwarded"
	}
	ansDetail += "; " + oc.codec.Name
	if oc.codec.isAMR() {
		ansDetail += " " + oc.codec.Bitrate
	}
	end(StepCallAnswer, nil, ansDetail, callID)

	// The tone out, the phone's audio in, until the time is up, the user
	// hangs up or the callee does.
	media.markAnswered(answered)
	mctx, stopMedia := context.WithCancel(ctx)
	sendDone := make(chan struct{})
	go func() { defer close(sendDone); media.sendLoop(mctx) }()
	lc.event("info", "Playing the test tone to the callee for up to %d s", int(cfg.Duration.Seconds()))
	rn.begin(StepMediaToCallee)
	rn.begin(StepMediaFromCallee)
	timer := time.NewTimer(cfg.Duration)
	defer timer.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	hangupBy, hangupUser := "", ""
talk:
	for {
		select {
		case resp := <-oc.invCh:
			if resp.Status/100 == 2 {
				u.send(oc.ack) // the 200 OK again: the ACK was lost
			}
		case m := <-u.inbox:
			if oc.inCall(m) {
				hangupBy = HangupCallee
				established = false
				break talk
			}
		case who := <-lc.hangup:
			hangupBy, hangupUser = HangupUser, who
			break talk
		case <-timer.C:
			hangupBy = HangupTimer
			break talk
		case <-tick.C:
			lc.refreshMedia()
			lc.notify()
		case <-ctx.Done():
			hangupBy = HangupError
			break talk
		}
	}
	talked := time.Since(answered)
	stopMedia()
	<-sendDone
	media.sendRTCP(time.Now(), true)
	time.Sleep(200 * time.Millisecond) // the last packets are in flight
	lc.refreshMedia()
	lc.update(func(x *TestPhoneCall) {
		x.State, x.HangupBy, x.TalkMS = CallEnding, hangupBy, talked.Milliseconds()
		if hangupUser != "" {
			x.HangupUser = hangupUser
		}
	})

	out, in, far, sendErr := media.stats()
	// Tone to the callee.
	rn.start[StepMediaToCallee] = answered
	var toErr error
	toDetail := fmt.Sprintf("%d packets of the tone", out.Packets)
	switch {
	case out.Packets == 0 && sendErr != "":
		toErr = errors.New(sendErr)
	case out.Packets == 0:
		toErr = errors.New("no packet was sent")
	case far != nil && far.Reports > 0 && far.Received != nil && *far.Received == 0:
		toErr = fmt.Errorf("the phone reports it received none of the %d packets: the media proxy (rtpengine) is not relaying towards the phone", out.Packets)
	case far != nil && far.Reports > 0:
		if far.Received != nil {
			toDetail += fmt.Sprintf("; the phone received %d", *far.Received)
		}
		toDetail += fmt.Sprintf(", lost %d, jitter %.1f ms", far.Lost, far.JitterMS)
		if far.RTTMS != nil {
			toDetail += fmt.Sprintf(", round trip %d ms", *far.RTTMS)
		}
		toDetail += fmt.Sprintf(" (%d RTCP reports)", far.Reports)
	default:
		toDetail += "; the phone sent no RTCP report, so what it received is not known (listen on the phone)"
	}
	if toErr == nil && sendErr != "" {
		toDetail += "; " + sendErr
	}
	end(StepMediaToCallee, toErr, toDetail, callID)
	// Audio from the callee.
	rn.start[StepMediaFromCallee] = answered
	var fromErr error
	fromDetail := ""
	if in.Packets == 0 {
		fromErr = fmt.Errorf("no audio arrived from the callee in %.0f s: the media proxy (rtpengine) is not relaying from the phone, or the phone sends nothing (muted, on hold, or its dedicated bearer never came up)", talked.Seconds())
	} else {
		fromDetail = fmt.Sprintf("%d packets, %d lost (%.1f%%), jitter %.1f ms", in.Packets, in.Lost, in.LossPercent, in.JitterMS)
		if in.FirstPacketMS != nil {
			if *in.FirstPacketMS < 0 {
				fromDetail += ", the first before the answer (early media)"
			} else {
				fromDetail += fmt.Sprintf(", the first %d ms after the answer", *in.FirstPacketMS)
			}
		}
		if in.SpeechFrames+in.SIDFrames > 0 {
			fromDetail += fmt.Sprintf("; %d speech and %d silence (SID) frames", in.SpeechFrames, in.SIDFrames)
		}
	}
	end(StepMediaFromCallee, fromErr, fromDetail, callID)

	// Hang up.
	rn.begin(StepHangup)
	rn.start[StepHangup] = time.Now()
	var hErr error
	hDetail := ""
	switch hangupBy {
	case HangupCallee:
		hDetail = fmt.Sprintf("the callee hung up after %.0f s", talked.Seconds())
	default:
		lc.event("send", "BYE")
		hErr = u.Bye(ctx, oc.d, 10*time.Second)
		if hErr == nil {
			established = false
			lc.event("recv", "200 OK (BYE)")
		}
		switch hangupBy {
		case HangupUser:
			hDetail = fmt.Sprintf("by %s after %.0f s", hangupUser, talked.Seconds())
		case HangupTimer:
			hDetail = fmt.Sprintf("after %.0f s, as set", talked.Seconds())
		default:
			hDetail = fmt.Sprintf("after %.0f s: the call was stopped", talked.Seconds())
		}
	}
	end(StepHangup, hErr, hDetail, callID)

	// De-register.
	u.inCall.Store(false)
	rn.begin(StepDeregister)
	derr := u.Register(ctx, 0, cfg.Register)
	if derr == nil {
		registered = false
		lc.event("ok", "Line %s de-registered", cfg.LineName)
	}
	end(StepDeregister, derr, "", "")
	return res
}

// failureHint says what a failure response to a call usually means.
func failureHint(code int) string {
	switch code {
	case 403:
		return "the network refused the call (barring, charging, or the line may not call this number)"
	case 404:
		return "no subscriber and no route has this number"
	case 408:
		return "the callee did not answer in time (no phone reached)"
	case 480:
		return "the callee is not registered (phone off, no IMS registration) or not reachable"
	case 486, 600:
		return "the callee is busy"
	case 487:
		return "the call was cancelled"
	case 488, 606:
		return "the callee accepts none of the offered codecs (AMR-WB, AMR, PCMA, PCMU)"
	case 500, 503, 504:
		return "a network element failed: look at the SIP trace"
	case 603:
		return "the callee rejected the call"
	}
	return ""
}
