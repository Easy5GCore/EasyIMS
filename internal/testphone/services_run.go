package testphone

// The supplementary-services test: read and keep the subscriber's settings,
// set forward-all (CFU) to a test line, call the subscriber from the other
// test line, look for the evidence of the diversion, check the call reached
// the test line that is the target, and put the settings back whatever
// happened.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
)

// Steps of the services test (the register, hang-up and de-register steps are
// the self-test's).
const (
	StepSSRead     = "ss_read"
	StepSSSet      = "ss_set"
	StepSSStored   = "ss_stored"
	StepSSCall     = "ss_call"
	StepSSEvidence = "ss_evidence"
	StepSSTarget   = "ss_target"
	StepSSRestore  = "ss_restore"
)

func init() {
	StepLabels[StepSSRead] = "Read and keep the current settings"
	StepLabels[StepSSSet] = "Set forward-all (CFU) to test line B"
	StepLabels[StepSSStored] = "Setting stored (read back)"
	StepLabels[StepSSCall] = "Call the subscriber from line A"
	StepLabels[StepSSEvidence] = "Evidence of the diversion"
	StepLabels[StepSSTarget] = "Call reached the forward target (line B)"
	StepLabels[StepSSRestore] = "Restore the original settings"
}

// ssStepOrder is the order the steps of a services test are shown in.
var ssStepOrder = []string{StepSSRead, StepProvision, StepSSSet, StepSSStored, StepRegisterA, StepRegisterB,
	StepSSCall, StepSSEvidence, StepSSTarget, StepHangup, StepDeregister, StepSSRestore}

// Limits of the ring time of the test call.
const (
	ssRingMin     = 3
	ssRingMax     = 30
	ssRingDefault = 10
)

const ssSnapshotName = "testphone.services_pending"

// ssSnapshot is the subscriber's settings as they were before the test. It is
// kept in the database while the test changes them, so a restart in between
// still puts them back.
type ssSnapshot struct {
	IMSI     string    `json:"imsi"`
	Exists   bool      `json:"exists"`
	XML      string    `json:"xml"`
	AfterXML string    `json:"after_xml"`
	At       time.Time `json:"at"`
}

// ServicesTestRequest asks for a services test.
type ServicesTestRequest struct {
	IMSI  string `json:"imsi" pattern:"^[0-9]{15}$" doc:"The subscriber whose forwarding is tested. Its settings are changed for about 15 seconds and restored; the test lines cannot be chosen"`
	RingS int    `json:"ring_s,omitempty" required:"false" minimum:"3" maximum:"30" default:"10" doc:"Seconds the test call may ring before the test gives up and cancels it. If forwarding does not work, the subscriber's phone rings for this long"`
}

// ServicesTestState is the services test in progress, or the last one.
type ServicesTestState struct {
	ID         string          `json:"id"`
	Active     bool            `json:"active" doc:"The test is running"`
	By         string          `json:"by" doc:"The user who started it"`
	IMSI       string          `json:"imsi"`
	MSISDN     string          `json:"msisdn" doc:"The subscriber's number"`
	StartedAt  time.Time       `json:"started_at"`
	EndedAt    *time.Time      `json:"ended_at,omitempty" required:"false"`
	Current    string          `json:"current" doc:"The step in progress, in words"`
	Steps      []TestPhoneStep `json:"steps" doc:"Every step with its result so far; steps not reached yet are skipped"`
	OK         bool            `json:"ok" doc:"Every step passed, including restoring the settings"`
	FailedStep string          `json:"failed_step,omitempty" required:"false"`
	Error      string          `json:"error,omitempty" required:"false" doc:"What went wrong, in words"`
	Restored   bool            `json:"restored" doc:"The subscriber's original settings are back (or were never changed)"`
	Cancelled  bool            `json:"cancelled" doc:"The test was cancelled"`
	Evidence   *Evidence       `json:"evidence,omitempty" required:"false" doc:"What the SIP messages showed about the forward"`
	RunID      uint64          `json:"run_id,omitempty" required:"false" doc:"The run in the history, with the SIP messages"`
}

// ServicesTestStatus is the test with whether a restore is outstanding.
type ServicesTestStatus struct {
	Test           *ServicesTestState `json:"test,omitempty" required:"false" doc:"The test in progress, or the last one since easyims-api started; absent when there has been none"`
	PendingRestore bool               `json:"pending_restore" doc:"A subscriber's settings were changed by a test that did not finish restoring them; press Restore settings, or the next start does it"`
	PendingIMSI    string             `json:"pending_imsi,omitempty" required:"false"`
}

type liveSS struct {
	mu     sync.Mutex
	st     ServicesTestState
	cancel context.CancelFunc
	notify func()
}

func (l *liveSS) snapshot() ServicesTestState {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.st
	c.Steps = append([]TestPhoneStep{}, l.st.Steps...)
	return c
}

func (l *liveSS) update(fn func(*ServicesTestState)) {
	l.mu.Lock()
	fn(&l.st)
	l.mu.Unlock()
	if l.notify != nil {
		l.notify()
	}
}

// ssOutcome is a finished services test.
type ssOutcome struct {
	Result   *Result
	Evidence *Evidence
	Restored bool
}

// ssDeps is what the orchestration needs, so its order of work can be tested
// without a network.
type ssDeps struct {
	access ServicesAccess
	actor  string
	// targetNumber is test line B's number: the forward target.
	targetNumber string
	// saveSnap keeps (or, with nil, drops) the copy of the original settings.
	saveSnap func(ctx context.Context, sn *ssSnapshot) error
	// provision makes sure the test lines exist and returns the function
	// that places the call between them.
	provision func(ctx context.Context) (func(ctx context.Context, subject string, ring time.Duration) (*Result, *Evidence), error)
	// probe sends the XCAP GET (informational).
	probe func(ctx context.Context, d *ServicesDoc) UtProbe
	// progress is told after every step.
	progress func(steps []TestPhoneStep, current string)
}

type ssSteps struct {
	order []string
	by    map[string]*TestPhoneStep
}

func newSSSteps() *ssSteps {
	s := &ssSteps{order: ssStepOrder, by: map[string]*TestPhoneStep{}}
	for _, n := range ssStepOrder {
		s.by[n] = &TestPhoneStep{Name: n, Label: StepLabels[n], Status: StatusSkipped}
	}
	return s
}

func (s *ssSteps) list() []TestPhoneStep {
	out := make([]TestPhoneStep, 0, len(s.order))
	for _, n := range s.order {
		out = append(out, *s.by[n])
	}
	return out
}

// ssOrchestrate runs the test. The original settings are restored on every
// way out: a failure at any step, a cancelled context or a panic.
func ssOrchestrate(ctx context.Context, d ssDeps, imsi string, ring time.Duration) (out *ssOutcome) {
	res := &Result{StartedAt: time.Now().UTC(), SQN: map[string]uint64{}, Steps: []TestPhoneStep{}}
	out = &ssOutcome{Result: res}
	steps := newSSSteps()
	report := func(cur string) {
		if d.progress != nil {
			d.progress(steps.list(), cur)
		}
	}
	mark := func(name, status, detail string, took time.Duration) {
		st := steps.by[name]
		st.Status, st.Detail, st.DurationMS = status, detail, took.Milliseconds()
	}
	fail := func(name string, err error, took time.Duration) {
		mark(name, StatusFailed, err.Error(), took)
		if res.FailedStep == "" {
			res.FailedStep, res.Error = name, StepLabels[name]+": "+err.Error()
		}
	}
	var snap *ssSnapshot

	defer func() {
		if r := recover(); r != nil {
			fail(StepSSRestore, fmt.Errorf("the test stopped unexpectedly: %v", r), 0)
		}
		if snap != nil {
			t0 := time.Now()
			report(StepLabels[StepSSRestore])
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			note, err := ssRestore(rctx, d.access, snap, d.actor)
			cancel()
			if err != nil {
				fail(StepSSRestore, err, time.Since(t0))
			} else {
				mark(StepSSRestore, StatusOK, note, time.Since(t0))
				out.Restored = true
				if err := d.saveSnap(context.WithoutCancel(ctx), nil); err != nil {
					mark(StepSSRestore, StatusOK, note+" (the kept copy could not be removed: "+err.Error()+")", time.Since(t0))
				}
			}
		} else {
			out.Restored = true
			mark(StepSSRestore, StatusSkipped, "Nothing was changed.", 0)
		}
		res.FinishedAt = time.Now().UTC()
		res.OK = res.FailedStep == ""
		res.Steps = steps.list()
		report("")
	}()

	// 1: read and keep the settings.
	t0 := time.Now()
	report(StepLabels[StepSSRead])
	cur, err := d.access.Get(ctx, imsi)
	if err != nil {
		fail(StepSSRead, err, time.Since(t0))
		return out
	}
	sn := &ssSnapshot{IMSI: imsi, Exists: cur.Exists, XML: cur.XML, At: time.Now().UTC()}
	if err := d.saveSnap(ctx, sn); err != nil {
		fail(StepSSRead, fmt.Errorf("a copy of the settings could not be kept, so nothing was changed: %w", err), time.Since(t0))
		return out
	}
	snap = sn
	mark(StepSSRead, StatusOK, fmt.Sprintf("version %d (%s); %s", cur.Version, existsText(cur.Exists), describeForwards(cur.Form)), time.Since(t0))
	if err := ctx.Err(); err != nil {
		fail(StepSSRead, errors.New("cancelled"), time.Since(t0))
		return out
	}

	// 2: the test lines.
	t0 = time.Now()
	report(StepLabels[StepProvision])
	call, err := d.provision(ctx)
	if err != nil {
		fail(StepProvision, err, time.Since(t0))
		return out
	}
	mark(StepProvision, StatusOK, "", time.Since(t0))

	// 3: set CFU to line B.
	t0 = time.Now()
	report(StepLabels[StepSSSet])
	form := cur.Form
	hasCDIV := false
	for _, p := range form.Provisioned {
		hasCDIV = hasCDIV || p == simservs.CDIV
	}
	if !hasCDIV {
		form.Provisioned = append(append([]string{}, form.Provisioned...), simservs.CDIV)
	}
	target := "+" + strings.TrimPrefix(d.targetNumber, "+")
	form.CDIVActive = true
	form.CFU = simservs.Forward{Active: true, Target: target}
	expect := cur.Version
	if !cur.Exists {
		expect = 0
	}
	after, err := d.access.PutForm(ctx, imsi, form, expect, d.actor)
	if err != nil {
		fail(StepSSSet, err, time.Since(t0))
		return out
	}
	snap.AfterXML = after.XML
	if err := d.saveSnap(ctx, snap); err != nil {
		fail(StepSSSet, fmt.Errorf("the settings were changed but the kept copy could not be updated: %w", err), time.Since(t0))
		return out
	}
	mark(StepSSSet, StatusOK, fmt.Sprintf("saved as version %d (written to the same store the Ut server serves; a phone's XCAP PUT lands there too)", after.Version), time.Since(t0))

	// 4: read it back, and ask the Ut server as a phone would.
	t0 = time.Now()
	report(StepLabels[StepSSStored])
	back, err := d.access.Get(ctx, imsi)
	if err != nil {
		fail(StepSSStored, err, time.Since(t0))
		return out
	}
	if !back.Form.CDIVActive || !back.Form.CFU.Active || !sameNumber(back.Form.CFU.Target, target) {
		fail(StepSSStored, fmt.Errorf("the stored settings do not hold the forward: CFU is %s to %q, the forwarding service is %s",
			onOff(back.Form.CFU.Active), back.Form.CFU.Target, onOff(back.Form.CDIVActive)), time.Since(t0))
		return out
	}
	detail := fmt.Sprintf("CFU on to %s, forwarding service on, version %d", back.Form.CFU.Target, back.Version)
	if d.probe != nil {
		if p := d.probe(ctx, back); p.Checked {
			detail += "; XCAP GET: " + p.Note
		} else if p.Note != "" {
			detail += "; " + p.Note
		}
	}
	mark(StepSSStored, StatusOK, detail, time.Since(t0))
	if err := ctx.Err(); err != nil {
		fail(StepSSStored, errors.New("cancelled"), time.Since(t0))
		return out
	}

	// 5: the call, through the network.
	report(StepLabels[StepSSCall])
	cres, ev := call(ctx, cur.MSISDN, ring)
	for _, st := range cres.Steps {
		if _, ok := steps.by[st.Name]; ok {
			*steps.by[st.Name] = st
		}
	}
	res.Trace, res.SQN, out.Evidence = cres.Trace, cres.SQN, ev
	if cres.FailedStep != "" && res.FailedStep == "" {
		res.FailedStep, res.Error = cres.FailedStep, cres.Error
	}
	if err := ctx.Err(); err != nil && res.FailedStep == "" {
		res.FailedStep, res.Error = StepSSCall, StepLabels[StepSSCall]+": cancelled"
	}
	return out
}

func existsText(b bool) string {
	if b {
		return "saved"
	}
	return "no document yet"
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// describeForwards says which forwarding rules a form holds, for the log of
// the step that keeps them.
func describeForwards(f simservs.Form) string {
	var on []string
	for _, r := range []struct {
		n string
		f simservs.Forward
	}{{"CFU", f.CFU}, {"CFB", f.CFB}, {"CFNRy", f.CFNR}, {"CFNRc", f.CFNRc}, {"CFNL", f.CFNL}} {
		if r.f.Active {
			on = append(on, r.n+" on to "+r.f.Target)
		}
	}
	if len(on) == 0 {
		return "no forwarding was on"
	}
	return strings.Join(on, ", ")
}

// ssRestore puts the subscriber's settings back as the snapshot has them. It
// never overwrites a change that someone else made during the test: then it
// fails and says so, and the original stays in the run.
func ssRestore(ctx context.Context, a ServicesAccess, sn *ssSnapshot, actor string) (string, error) {
	cur, err := a.Get(ctx, sn.IMSI)
	if err != nil {
		return "", fmt.Errorf("the settings could not be read to restore them: %w", err)
	}
	changedMeanwhile := sn.AfterXML != "" && cur.Exists && cur.XML != sn.AfterXML && cur.XML != sn.XML
	if sn.Exists {
		if cur.Exists && cur.XML == sn.XML {
			return "The settings were already as before (version " + itoa(cur.Version) + ").", nil
		}
		if changedMeanwhile {
			return "", fmt.Errorf("the settings were changed by %s while the test ran, so they were left as they are; the original document is in the saved copy (version %d now)", orNone(cur.UpdatedBy), cur.Version)
		}
		expect := cur.Version
		if !cur.Exists {
			expect = 0
		}
		if _, err := a.PutXML(ctx, sn.IMSI, sn.XML, expect, actor); err != nil {
			return "", fmt.Errorf("the original settings could not be put back: %w", err)
		}
		chk, err := a.Get(ctx, sn.IMSI)
		if err != nil || chk.XML != sn.XML {
			return "", errors.New("the original settings were written but reading them back shows something else")
		}
		return "The original settings are back (version " + itoa(chk.Version) + ").", nil
	}
	if !cur.Exists {
		return "The subscriber had no settings document and still has none.", nil
	}
	if changedMeanwhile {
		return "", fmt.Errorf("the settings were changed by %s while the test ran, so they were left as they are", orNone(cur.UpdatedBy))
	}
	if err := a.Delete(ctx, sn.IMSI); err != nil {
		return "", fmt.Errorf("the settings document the test made could not be removed: %w", err)
	}
	return "The subscriber had no settings document; the one the test made was removed.", nil
}

// ---- the SIP part -------------------------------------------------------

type ssCallInput struct {
	Domain   string
	Proxy    *net.UDPAddr
	A, B     Line
	Subject  string // the number line A calls
	Ring     time.Duration
	Register time.Duration
}

var ssCallSteps = []string{StepRegisterA, StepRegisterB, StepSSCall, StepSSEvidence, StepSSTarget, StepHangup, StepDeregister}

// ssSIPCall registers both lines, calls the subject from A and reports what
// the lines saw. Line B waits for the forwarded call.
func ssSIPCall(ctx context.Context, in ssCallInput) (*Result, *Evidence) {
	if in.Register <= 0 {
		in.Register = 10 * time.Second
	}
	rec := NewRecorder()
	res := &Result{StartedAt: time.Now().UTC(), SQN: map[string]uint64{}}
	rn := &runner{res: res, idx: map[string]int{}, start: map[string]time.Time{}}
	for i, n := range ssCallSteps {
		res.Steps = append(res.Steps, TestPhoneStep{Name: n, Label: StepLabels[n], Status: StatusSkipped})
		rn.idx[n] = i
	}
	ev := &Evidence{Diversions: []DiversionEntry{}, History: []HistoryEntry{}, Items: []string{}}
	defer func() {
		res.FinishedAt = time.Now().UTC()
		res.OK = res.FailedStep == ""
		res.Trace = rec.Events()
	}()
	early := func(err error) (*Result, *Evidence) {
		rn.begin(StepRegisterA)
		rn.end(StepRegisterA, err, "", "")
		return res, ev
	}
	a, err := NewUA("A", in.A.IMSI, in.A.MSISDN, in.Domain, in.A.Cred, in.A.SQN, in.A.SrcIP, in.Proxy, rec)
	if err != nil {
		return early(err)
	}
	defer a.Close()
	b, err := NewUA("B", in.B.IMSI, in.B.MSISDN, in.Domain, in.B.Cred, in.B.SQN, in.B.SrcIP, in.Proxy, rec)
	if err != nil {
		return early(err)
	}
	defer b.Close()
	defer func() { res.SQN["A"], res.SQN["B"] = a.SQN, b.SQN }()
	ma, err := NewMedia(in.A.SrcIP)
	if err != nil {
		return early(err)
	}
	defer ma.Close()
	mb, err := NewMedia(in.B.SrcIP)
	if err != nil {
		return early(err)
	}
	defer mb.Close()

	registered := map[*UA]bool{}
	var dialogA *Dialog
	var inviteA *Msg
	answered := false
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if dialogA != nil && dialogA.Established {
			_ = a.Bye(cctx, dialogA, 5*time.Second)
		} else if inviteA != nil && !answered {
			_ = a.Cancel(cctx, inviteA, 5*time.Second)
		}
		for _, u := range []*UA{a, b} {
			if registered[u] {
				_ = u.Register(cctx, 0, 5*time.Second)
			}
		}
	}()

	for _, s := range []struct {
		step string
		u    *UA
	}{{StepRegisterA, a}, {StepRegisterB, b}} {
		rn.begin(s.step)
		err := s.u.Register(ctx, 3600, in.Register)
		if err == nil {
			registered[s.u] = true
		}
		detail := ""
		if err == nil {
			detail = fmt.Sprintf("%d public identities", len(s.u.assoc))
		}
		if !rn.end(s.step, err, detail, s.u.regCallID) {
			return res, ev
		}
	}
	select {
	case <-time.After(300 * time.Millisecond): // let the registrations reach the S-CSCF's location store
	case <-ctx.Done():
		return res, ev
	}

	// The call: B waits for the forwarded INVITE, A calls the subject.
	type got struct {
		d   *Dialog
		err error
	}
	var invMu sync.Mutex
	var targetInv *Msg
	ansCh := make(chan got, 1)
	callCtx, cancelCall := context.WithTimeout(ctx, in.Ring+15*time.Second)
	defer cancelCall()
	go func() {
		d, err := b.AnswerCallWith(callCtx, mb, in.Ring+3*time.Second, func(m *Msg) {
			invMu.Lock()
			targetInv = m
			invMu.Unlock()
		})
		ansCh <- got{d, err}
	}()
	var prov []*Msg
	rn.begin(StepSSCall)
	cr, err := a.InviteWith(ctx, in.Subject, ma, in.Ring, func(m *Msg) { prov = append(prov, m) })
	callID := ""
	if cr != nil {
		inviteA = cr.Invite
		if cr.Dialog != nil {
			callID = cr.Dialog.callID
			dialogA = cr.Dialog
		}
	}
	var final *ErrCall
	if err != nil {
		errors.As(err, &final)
	}
	gotFinalFailure := final != nil && final.Status != 0
	if err == nil {
		answered = true
	}
	if gotFinalFailure {
		answered = true // the transaction is over: no CANCEL
	}
	// Collect what B saw.
	var dialogB *Dialog
	var errB error
	switch {
	case err == nil:
		select {
		case g := <-ansCh:
			dialogB, errB = g.d, g.err
		case <-time.After(5 * time.Second):
			errB = errors.New("the call was answered but the forward target never got the ACK")
		}
	default:
		// No answer in time or a failure: cancel the still-ringing call, then
		// let B stop waiting.
		if !gotFinalFailure && inviteA != nil {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
			_ = a.Cancel(cctx, inviteA, 6*time.Second)
			cancel()
			answered = true
		}
		select {
		case g := <-ansCh:
			dialogB, errB = g.d, g.err
		case <-time.After(1500 * time.Millisecond):
			cancelCall()
			select {
			case g := <-ansCh:
				dialogB, errB = g.d, g.err
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	invMu.Lock()
	tInv := targetInv
	invMu.Unlock()
	*ev = JudgeDiversion(prov, tInv, in.Subject)

	// ss_call: the network took the call.
	var codes []string
	for _, p := range prov {
		codes = append(codes, fmt.Sprintf("%d", p.Status))
	}
	switch {
	case err == nil:
		codes = append(codes, "200")
	case final != nil && final.Status != 0:
		codes = append(codes, fmt.Sprintf("%d", final.Status))
	}
	seq := strings.Join(codes, ", ")
	switch {
	case ctx.Err() != nil:
		rn.end(StepSSCall, errors.New("cancelled"), "", callID)
	case gotFinalFailure:
		h := failureHint(final.Status)
		if h != "" {
			h = ": " + h
		}
		rn.end(StepSSCall, fmt.Errorf("INVITE answered %d %s%s (responses seen: %s)", final.Status, final.Reason, h, seq), "", callID)
	case len(prov) == 0 && err != nil:
		rn.end(StepSSCall, err, "", callID)
	default:
		d := "responses seen: " + seq
		if err != nil {
			d += "; nobody answered within the ring time, so the call was cancelled"
		}
		rn.end(StepSSCall, nil, d, callID)
	}

	// ss_evidence.
	rn.begin(StepSSEvidence)
	if ev.Diverted {
		rn.end(StepSSEvidence, nil, strings.Join(ev.Items, "; "), callID)
	} else {
		rn.end(StepSSEvidence, errors.New("the call was not forwarded: "+strings.Join(ev.Items, "; ")+"; the subscriber's own phone was called"), "", callID)
	}

	// ss_target.
	rn.begin(StepSSTarget)
	switch {
	case dialogB != nil && dialogB.Established:
		d := "line B received the call"
		if ev.TargetRURI != "" {
			d += " (Request-URI " + ev.TargetRURI + ")"
		}
		rn.end(StepSSTarget, nil, d+" and answered it", callID)
	case tInv != nil:
		why := "line B received the INVITE but the call did not complete"
		if errB != nil {
			why += ": " + errB.Error()
		}
		rn.end(StepSSTarget, errors.New(why), "", callID)
	default:
		rn.end(StepSSTarget, errors.New("line B received no call: the forward did not reach the target"), "", callID)
	}

	// hangup.
	if dialogA != nil && dialogA.Established && dialogB != nil && dialogB.Established {
		rn.begin(StepHangup)
		byeErr := make(chan error, 1)
		go func() { byeErr <- b.WaitBye(ctx, dialogB, 10*time.Second) }()
		err := a.Bye(ctx, dialogA, 10*time.Second)
		if err == nil {
			err = <-byeErr
		}
		rn.end(StepHangup, err, "", callID)
	}

	// de-register.
	rn.begin(StepDeregister)
	var derr error
	for _, u := range []*UA{a, b} {
		if err := u.Register(context.WithoutCancel(ctx), 0, in.Register); err != nil {
			derr = fmt.Errorf("line %s: %w", u.Name, err)
			break
		}
		delete(registered, u)
	}
	rn.end(StepDeregister, derr, "", "")
	return res, ev
}
