package testphone

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Step names, in the order a run takes them. They are stored with the
// results, so they never change.
const (
	StepRegisterA  = "register_a"
	StepRegisterB  = "register_b"
	StepCallSetup  = "call_setup"
	StepCallAnswer = "call_answer"
	StepMediaAtoB  = "media_a_to_b"
	StepMediaBtoA  = "media_b_to_a"
	StepHangup     = "hangup"
	StepSMS        = "sms"
	StepDeregister = "deregister"
)

// StepLabels are the words the GUI and the alerts use for each step.
var StepLabels = map[string]string{
	StepRegisterA:  "Register line A",
	StepRegisterB:  "Register line B",
	StepCallSetup:  "Call set-up (ringing)",
	StepCallAnswer: "Call answered",
	StepMediaAtoB:  "Audio from A to B",
	StepMediaBtoA:  "Audio from B to A",
	StepHangup:     "Hang up",
	StepSMS:        "SMS from A to B",
	StepDeregister: "De-register",
}

// Step statuses.
const (
	StatusOK      = "ok"
	StatusFailed  = "failed"
	StatusSkipped = "skipped"
)

// TestPhoneStep is one step of a run.
type TestPhoneStep struct {
	Name       string `json:"name" doc:"register_a, register_b, call_setup, call_answer, media_a_to_b, media_b_to_a, hangup, sms or deregister"`
	Label      string `json:"label"`
	Status     string `json:"status" enum:"ok,failed,skipped"`
	DurationMS int64  `json:"duration_ms" doc:"How long the step took"`
	Detail     string `json:"detail,omitempty" required:"false" doc:"Why the step failed, or what it measured"`
	CallID     string `json:"call_id,omitempty" required:"false" doc:"The SIP Call-ID, to find the dialog in the SIP trace"`
}

// Line is the configuration of one test line for a run.
type Line struct {
	IMSI, MSISDN string
	Cred         Credentials
	SQN          uint64
	SrcIP        string
}

// RunConfig is everything a run needs.
type RunConfig struct {
	Domain string
	Proxy  *net.UDPAddr
	A, B   Line
	// SMS adds the SMS step, through the SMSC at SMSC (a number).
	SMS  bool
	SMSC string
	// MediaPackets is how many 20 ms packets each side sends (default 50),
	// MinPackets how many must arrive (default 10).
	MediaPackets, MinPackets int
	// Register and Call are the time limits (defaults 10 s and 20 s).
	Register, Call time.Duration
}

// Result is a finished run.
type Result struct {
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt time.Time       `json:"finished_at"`
	OK         bool            `json:"ok"`
	FailedStep string          `json:"failed_step,omitempty" required:"false"`
	Error      string          `json:"error,omitempty" required:"false" doc:"What went wrong, in words"`
	Steps      []TestPhoneStep `json:"steps"`
	Trace      []TraceMessage  `json:"-"`
	// SQN are the sequence numbers the lines accepted (to keep for the next run).
	SQN map[string]uint64 `json:"-"`
}

func stepNames(sms bool) []string {
	s := []string{StepRegisterA, StepRegisterB, StepCallSetup, StepCallAnswer, StepMediaAtoB, StepMediaBtoA, StepHangup}
	if sms {
		s = append(s, StepSMS)
	}
	return append(s, StepDeregister)
}

type runner struct {
	res   *Result
	idx   map[string]int
	start map[string]time.Time
}

func (r *runner) begin(name string) { r.start[name] = time.Now() }

func (r *runner) end(name string, err error, detail, callID string) bool {
	s := &r.res.Steps[r.idx[name]]
	s.DurationMS = time.Since(r.start[name]).Milliseconds()
	s.CallID = callID
	if err != nil {
		s.Status, s.Detail = StatusFailed, err.Error()
		if r.res.FailedStep == "" {
			r.res.FailedStep, r.res.Error = name, StepLabels[name]+": "+err.Error()
		}
		return false
	}
	s.Status, s.Detail = StatusOK, detail
	return true
}

// Run runs the checks once: both lines register, A calls B, B answers, audio
// flows both ways through the media proxy, A hangs up, optionally A sends B an
// SMS, and both lines de-register. It always cleans up.
func Run(ctx context.Context, cfg RunConfig) *Result {
	if cfg.MediaPackets <= 0 {
		cfg.MediaPackets = 50
	}
	if cfg.MinPackets <= 0 {
		cfg.MinPackets = 10
	}
	if cfg.Register <= 0 {
		cfg.Register = 10 * time.Second
	}
	if cfg.Call <= 0 {
		cfg.Call = 20 * time.Second
	}
	rec := NewRecorder()
	res := &Result{StartedAt: time.Now().UTC(), SQN: map[string]uint64{}}
	rn := &runner{res: res, idx: map[string]int{}, start: map[string]time.Time{}}
	for i, n := range stepNames(cfg.SMS) {
		res.Steps = append(res.Steps, TestPhoneStep{Name: n, Label: StepLabels[n], Status: StatusSkipped})
		rn.idx[n] = i
	}
	defer func() {
		res.FinishedAt = time.Now().UTC()
		res.OK = res.FailedStep == ""
		res.Trace = rec.Events()
	}()

	a, err := NewUA("A", cfg.A.IMSI, cfg.A.MSISDN, cfg.Domain, cfg.A.Cred, cfg.A.SQN, cfg.A.SrcIP, cfg.Proxy, rec)
	if err != nil {
		rn.begin(StepRegisterA)
		rn.end(StepRegisterA, err, "", "")
		return res
	}
	defer a.Close()
	b, err := NewUA("B", cfg.B.IMSI, cfg.B.MSISDN, cfg.Domain, cfg.B.Cred, cfg.B.SQN, cfg.B.SrcIP, cfg.Proxy, rec)
	if err != nil {
		rn.begin(StepRegisterA)
		rn.end(StepRegisterA, err, "", "")
		return res
	}
	defer b.Close()
	defer func() { res.SQN["A"], res.SQN["B"] = a.SQN, b.SQN }()
	ma, err := NewMedia(cfg.A.SrcIP)
	if err != nil {
		rn.begin(StepRegisterA)
		rn.end(StepRegisterA, err, "", "")
		return res
	}
	defer ma.Close()
	mb, err := NewMedia(cfg.B.SrcIP)
	if err != nil {
		rn.begin(StepRegisterA)
		rn.end(StepRegisterA, err, "", "")
		return res
	}
	defer mb.Close()

	registered := map[*UA]bool{}
	var dialogA *Dialog
	// Cleanup runs on every exit: end a call left up, de-register what
	// registered (the de-register step itself does it on a clean run).
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if dialogA != nil && dialogA.Established {
			_ = a.Bye(cctx, dialogA, 5*time.Second)
		}
		for _, u := range []*UA{a, b} {
			if registered[u] {
				_ = u.Register(cctx, 0, 5*time.Second)
			}
		}
	}()

	// 1-2: registrations.
	for _, s := range []struct {
		step string
		u    *UA
	}{{StepRegisterA, a}, {StepRegisterB, b}} {
		rn.begin(s.step)
		err := s.u.Register(ctx, 3600, cfg.Register)
		if err == nil {
			registered[s.u] = true
		}
		detail := ""
		if err == nil {
			detail = fmt.Sprintf("%d public identities", len(s.u.assoc))
		}
		if !rn.end(s.step, err, detail, s.u.regCallID) {
			return res
		}
	}
	time.Sleep(300 * time.Millisecond) // let the registration reach the S-CSCF's location store

	// 3-4: the call.
	rn.begin(StepCallSetup)
	type answered struct {
		d   *Dialog
		err error
	}
	ansCh := make(chan answered, 1)
	callCtx, cancelCall := context.WithTimeout(ctx, cfg.Call+5*time.Second)
	defer cancelCall()
	go func() {
		d, err := b.AnswerCall(callCtx, mb, cfg.Call)
		ansCh <- answered{d, err}
	}()
	cr, err := a.Invite(ctx, b.MSISDN, ma, cfg.Call)
	if cr != nil {
		dialogA = cr.Dialog
	}
	callID := ""
	if cr != nil && cr.Dialog != nil {
		callID = cr.Dialog.callID
	}
	if err != nil && (cr == nil || !cr.RingingOK) {
		// The callee may have an explanation the caller lacks.
		cancelCall()
		select {
		case an := <-ansCh:
			if an.err != nil && !errors.Is(an.err, context.Canceled) {
				err = fmt.Errorf("%w; the callee: %s", err, an.err.Error())
			}
		case <-time.After(200 * time.Millisecond):
		}
		rn.end(StepCallSetup, err, "", callID)
		return res
	}
	rn.end(StepCallSetup, nil, fmt.Sprintf("ringing after %d ms", cr.Ringing.Milliseconds()), callID)
	rn.begin(StepCallAnswer)
	rn.start[StepCallAnswer] = time.Now().Add(-cr.Answered)
	if err != nil {
		rn.end(StepCallAnswer, err, "", callID)
		return res
	}
	var dialogB *Dialog
	select {
	case an := <-ansCh:
		if an.err != nil {
			rn.end(StepCallAnswer, an.err, "", callID)
			return res
		}
		dialogB = an.d
	case <-time.After(5 * time.Second):
		rn.end(StepCallAnswer, errors.New("the call was answered but the callee never got the ACK"), "", callID)
		return res
	}
	rn.end(StepCallAnswer, nil, "", callID)

	// 5-6: audio both ways.
	mstart := time.Now()
	mctx, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); ma.Send(mctx, dialogA.Remote, cfg.MediaPackets) }()
	go func() { defer wg.Done(); mb.Send(mctx, dialogB.Remote, cfg.MediaPackets) }()
	wg.Wait()
	time.Sleep(200 * time.Millisecond) // the last packets are in flight
	stop()
	check := func(step string, m *Media, from string) bool {
		rn.start[step] = mstart
		n := m.Received.Load()
		if n < int64(cfg.MinPackets) {
			return rn.end(step, fmt.Errorf("%d of %d packets arrived (at least %d needed): the media proxy (rtpengine) is not relaying %s", n, cfg.MediaPackets, cfg.MinPackets, from), "", callID)
		}
		first := time.Duration(m.First.Load() - mstart.UnixNano())
		return rn.end(step, nil, fmt.Sprintf("%d of %d packets, first after %d ms", n, cfg.MediaPackets, max(first.Milliseconds(), 0)), callID)
	}
	rn.begin(StepMediaAtoB)
	okAB := check(StepMediaAtoB, mb, "audio from A to B")
	rn.begin(StepMediaBtoA)
	okBA := check(StepMediaBtoA, ma, "audio from B to A")
	if !okAB || !okBA {
		return res // the cleanup hangs up
	}

	// 7: hang up.
	rn.begin(StepHangup)
	byeErr := make(chan error, 1)
	go func() { byeErr <- b.WaitBye(ctx, dialogB, cfg.Call) }()
	err = a.Bye(ctx, dialogA, cfg.Call)
	if err == nil {
		err = <-byeErr
	}
	if !rn.end(StepHangup, err, "", callID) {
		return res
	}

	// 8: SMS.
	if cfg.SMS {
		rn.begin(StepSMS)
		id, err := smsStep(ctx, a, b, cfg.SMSC, cfg.Call)
		if !rn.end(StepSMS, err, "", id) {
			return res
		}
	}

	// 9: de-register.
	rn.begin(StepDeregister)
	var derr error
	for _, u := range []*UA{a, b} {
		if err := u.Register(ctx, 0, cfg.Register); err != nil {
			derr = fmt.Errorf("line %s: %w", u.Name, err)
			break
		}
		delete(registered, u)
	}
	rn.end(StepDeregister, derr, "", "")
	return res
}
