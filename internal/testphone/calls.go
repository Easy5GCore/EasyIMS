package testphone

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"
)

// ErrNoCall means no call in progress has the id.
var ErrNoCall = errors.New("no call in progress has this id")

// SetNotify sets the function told of every change of a call to a phone
// (easyims-api publishes it on the "testphone" websocket topic).
func (s *Service) SetNotify(fn func()) {
	s.mu.Lock()
	s.notify = fn
	s.mu.Unlock()
}

func (s *Service) notifyFn() func() {
	return func() {
		s.mu.Lock()
		fn := s.notify
		s.mu.Unlock()
		if fn != nil {
			fn()
		}
	}
}

func (s *Service) callActiveLocked() bool { return s.call != nil && s.call.isActive() }

// CallActive reports whether a test line is calling a phone.
func (s *Service) CallActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.callActiveLocked()
}

// CurrentCall returns the call in progress, or the last one since
// easyims-api started; nil when there has been none.
func (s *Service) CurrentCall() *TestPhoneCall {
	s.mu.Lock()
	lc := s.call
	s.mu.Unlock()
	if lc == nil {
		return nil
	}
	c := lc.snapshot()
	return &c
}

// HangUp ends the call (or cancels it while it rings).
func (s *Service) HangUp(id, by string) error {
	s.mu.Lock()
	lc := s.call
	s.mu.Unlock()
	if lc == nil || !lc.isActive() || lc.snapshot().ID != id {
		return ErrNoCall
	}
	select {
	case lc.hangup <- by:
	default: // already asked
	}
	lc.event("info", "Hang up pressed by %s", by)
	return nil
}

// callStepNames are the steps of a call to a phone, from the provisioning.
func callStepNames(line string) []string {
	reg := StepRegisterA
	if line == "B" {
		reg = StepRegisterB
	}
	return []string{StepProvision, reg, StepCallSetup, StepCallAnswer, StepMediaToCallee, StepMediaFromCallee, StepHangup, StepDeregister}
}

// PlaceCall checks the request and starts the call in the background; the
// call's progress is read with CurrentCall.
func (s *Service) PlaceCall(ctx context.Context, by string, req TestPhoneCallRequest) (*TestPhoneCall, error) {
	set, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	site, err := s.site(ctx)
	if err != nil {
		return nil, err
	}
	if !site.Deployed {
		return nil, InputError{"the IMS is not deployed yet"}
	}
	req, ruri, err := normaliseCall(req, set, site)
	if err != nil {
		return nil, err
	}
	from := set.MSISDNA
	if req.Line == "B" {
		from = set.MSISDNB
	}
	s.mu.Lock()
	if s.running || s.callActiveLocked() {
		s.mu.Unlock()
		return nil, ErrBusy
	}
	id, err := randHex(8)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	lc := newLiveCall(id, by, req, from, ruri, s.notifyFn())
	s.call = lc
	s.mu.Unlock()
	lc.event("info", "Call placed by %s from line %s (%s)", by, req.Line, from)
	go s.executeCall(lc, req, ruri, set, site)
	c := lc.snapshot()
	return &c, nil
}

// executeCall runs the call and stores it in the history.
func (s *Service) executeCall(lc *liveCall, req TestPhoneCallRequest, ruri string, set TestPhoneSettings, site SiteInfo) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(req.RingS+req.DurationS)*time.Second+2*time.Minute)
	defer cancel()
	start := lc.start
	finish := func(res *Result, steps []TestPhoneStep) {
		lc.refreshMedia()
		lc.update(func(c *TestPhoneCall) {
			now := time.Now().UTC()
			c.Active, c.State, c.EndedAt = false, CallEnded, &now
			c.OK, c.FailedStep, c.Error, c.Steps = res.FailedStep == "", res.FailedStep, res.Error, steps
		})
		final := lc.snapshot()
		run, err := s.storeRun(context.WithoutCancel(ctx), runRecord{by: final.By, kind: KindCall, target: req.Target, res: res, steps: steps, trace: res.Trace, call: &final})
		if err != nil {
			s.log.Error("test phone call could not be recorded", "err", err)
		} else {
			lc.update(func(c *TestPhoneCall) { c.RunID = run.ID })
		}
		s.log.Info("test phone call", "line", req.Line, "ok", res.FailedStep == "", "failed_step", res.FailedStep, "sip_status", final.SIPStatus, "hangup_by", final.HangupBy)
	}
	fail := func(err error, took time.Duration) {
		lc.event("error", "%s: %v", StepLabels[StepProvision], err)
		r := &Result{StartedAt: start.UTC(), FinishedAt: time.Now().UTC(), FailedStep: StepProvision, Error: StepLabels[StepProvision] + ": " + err.Error(), Trace: lc.rec.Events()}
		steps := []TestPhoneStep{{Name: StepProvision, Label: StepLabels[StepProvision], Status: StatusFailed, DurationMS: took.Milliseconds(), Detail: err.Error()}}
		for _, n := range callStepNames(req.Line)[1:] {
			steps = append(steps, TestPhoneStep{Name: n, Label: StepLabels[n], Status: StatusSkipped})
		}
		finish(r, steps)
	}
	t0 := time.Now()
	st, ca, cb, err := s.provision(ctx, set, site)
	if err != nil {
		fail(err, time.Since(t0))
		return
	}
	provTook := time.Since(t0)
	proxy, err := net.ResolveUDPAddr("udp", site.ProxyAddr)
	if err != nil {
		fail(fmt.Errorf("the P-CSCF address %q: %w", site.ProxyAddr, err), provTook)
		return
	}
	line := Line{IMSI: st.A.IMSI, MSISDN: set.MSISDNA, Cred: ca, SQN: st.A.SQN, SrcIP: set.SourceA}
	if req.Line == "B" {
		line = Line{IMSI: st.B.IMSI, MSISDN: set.MSISDNB, Cred: cb, SQN: st.B.SQN, SrcIP: set.SourceB}
	}
	prov := TestPhoneStep{Name: StepProvision, Label: StepLabels[StepProvision], Status: StatusOK, DurationMS: provTook.Milliseconds()}
	lc.mu.Lock()
	lc.pre = []TestPhoneStep{prov}
	lc.mu.Unlock()
	cfg := CallConfig{Domain: site.Domain, Proxy: proxy, LineName: req.Line, Line: line, RequestURI: ruri, Target: req.Target,
		Duration: time.Duration(req.DurationS) * time.Second, Ring: time.Duration(req.RingS) * time.Second}
	res := runCall(ctx, cfg, lc)
	if v, ok := res.SQN[req.Line]; ok {
		if req.Line == "B" && v > st.B.SQN {
			st.B.SQN = v
		} else if req.Line == "A" && v > st.A.SQN {
			st.A.SQN = v
		}
	}
	if err := s.saveJSON(context.WithoutCancel(ctx), stateName, st); err != nil {
		s.log.Warn("test phone state not saved", "err", err)
	}
	finish(res, append([]TestPhoneStep{prov}, res.Steps...))
}

// HideIdentities removes who was called and who answered, and the SIP
// messages (they name both, and the phone's IMEI), for a user without
// subscribers.read.
func (c *TestPhoneCall) HideIdentities() {
	c.Target, c.RequestURI, c.AnsweredBy, c.Trace, c.TargetHidden = "", "", nil, nil, true
}

// HideIdentities removes who a call went to.
func (r *TestPhoneRun) HideIdentities() {
	if r.Kind == KindCall || r.Kind == KindServices {
		r.Target, r.Hidden = "", true
	}
	if r.Kind == KindServices {
		// The steps' details name the subscriber and the forward target.
		steps := make([]TestPhoneStep, len(r.Steps))
		copy(steps, r.Steps)
		for i := range steps {
			steps[i].Detail = ""
		}
		r.Steps, r.Error = steps, ""
	}
}

// HideIdentities removes who a call went to, who answered and the call's
// SIP messages.
func (d *TestPhoneRunDetail) HideIdentities() {
	if d.Kind == KindSelfTest {
		return
	}
	d.TestPhoneRun.HideIdentities()
	d.Trace, d.TraceHidden = []TraceMessage{}, true
	if d.Call != nil {
		d.Call.HideIdentities()
	}
}
