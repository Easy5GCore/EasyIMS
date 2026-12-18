package testphone

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

// --- evidence ------------------------------------------------------------

const (
	hiForward = `<sip:+15125550100@ims.test?Reason=SIP%3Bcause%3D302%3Btext%3D%22Moved%20Temporarily%22>;index=1,<sip:+99900000002@ims.test;user=phone;cause=302>;index=1.1;mp=1`
	divHeader = `<sip:+15125550100@ims.test>;reason=unconditional;counter=1`
)

func invite(hdr ...string) *Msg {
	m := &Msg{Method: "INVITE", URI: "sip:+99900000002@ims.test;user=phone"}
	for i := 0; i+1 < len(hdr); i += 2 {
		m.Add(hdr[i], hdr[i+1])
	}
	return m
}

func TestParseDiversionAndHistory(t *testing.T) {
	d := ParseDiversion([]string{divHeader + ", <sip:+1555@ims.test>;reason=no-answer;counter=2"})
	if len(d) != 2 || d[0].URI != "sip:+15125550100@ims.test" || d[0].Reason != "unconditional" || d[0].Counter != "1" || d[1].Reason != "no-answer" {
		t.Fatalf("diversion %+v", d)
	}
	h := ParseHistoryInfo([]string{hiForward})
	if len(h) != 2 {
		t.Fatalf("history %+v", h)
	}
	if h[0].Index != "1" || h[0].Cause != "" || !strings.Contains(h[0].Reason, "cause=302") || h[0].URI != "sip:+15125550100@ims.test" {
		t.Fatalf("first entry %+v", h[0])
	}
	if h[1].Index != "1.1" || h[1].Cause != "302" || !strings.Contains(h[1].URI, "+99900000002") {
		t.Fatalf("second entry %+v", h[1])
	}
}

func TestJudgeDiversion(t *testing.T) {
	subject := "15125550100"
	r181 := &Msg{Status: 181, Reason: "Call Is Being Forwarded"}
	r180 := &Msg{Status: 180, Reason: "Ringing"}
	for _, c := range []struct {
		name     string
		prov     []*Msg
		inv      *Msg
		diverted bool
		saw181   bool
		items    string
	}{
		{"181 only", []*Msg{r181, r180}, nil, true, true, "181"},
		{"history only", []*Msg{r180}, invite("History-Info", hiForward), true, false, "cause 302"},
		{"diversion only", nil, invite("Diversion", divHeader), true, false, "Diversion header names the subscriber"},
		{"diversion of someone else", nil, invite("Diversion", "<sip:+4420711@ims.test>;reason=unconditional;counter=1"), false, false, "no 181"},
		{"plain call", []*Msg{r180}, invite("From", "<sip:+1@ims.test>"), false, false, "no 181"},
		{"nothing", nil, nil, false, false, "no 181"},
	} {
		ev := JudgeDiversion(c.prov, c.inv, subject)
		if ev.Diverted != c.diverted || ev.Saw181 != c.saw181 || !strings.Contains(strings.Join(ev.Items, ";"), c.items) {
			t.Errorf("%s: %+v", c.name, ev)
		}
	}
	ev := JudgeDiversion(nil, invite("History-Info", hiForward), subject)
	if ev.TargetRURI != "sip:+99900000002@ims.test;user=phone" {
		t.Errorf("target RURI %q", ev.TargetRURI)
	}
}

func TestSameNumber(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"sip:+15125550100@ims.test", "15125550100", true},
		{"tel:+15125550100", "+1 512 555 0100", true},
		{"5125550100", "15125550100", true},
		{"123", "123", true},
		{"sip:+15125550100@x", "sip:+15125550111@x", false},
		{"", "1", false},
	} {
		if got := sameNumber(c.a, c.b); got != c.want {
			t.Errorf("sameNumber(%q,%q)=%v", c.a, c.b, got)
		}
	}
}

// --- the read-only view ----------------------------------------------------

func docWith(t *testing.T, edit func(*simservs.Form)) *ServicesDoc {
	t.Helper()
	d := simservs.NewDocument(simservs.DefaultProvision())
	f := simservs.FormOf(d)
	edit(&f)
	nd, err := simservs.ApplyForm(d, f)
	if err != nil {
		t.Fatal(err)
	}
	xcap.Indent(nd)
	xml := string(xcap.MarshalDocument(nd))
	return &ServicesDoc{IMSI: "001010000000001", MSISDN: "15125550100", Exists: true, XML: xml, Version: 3, Form: simservs.FormOf(nd), UpdatedBy: "ut:10.0.0.9"}
}

var onEnv = ims.MMTelEnv{Domain: "ims.test", Enabled: true, CDIV: true, Notify181: true, UtBase: "http://127.0.0.1:80"}

func TestForwardingView(t *testing.T) {
	// The iPhone case: the number is stored but the service is off.
	d := docWith(t, func(f *simservs.Form) {
		f.CDIVActive = false
		f.CFU = simservs.Forward{Active: true, Target: "+15125550111"}
	})
	v := BuildForwardingView(d, onEnv)
	if v.InForce || v.ServiceOn || !v.NetworkOn {
		t.Fatalf("%+v", v)
	}
	if !strings.Contains(v.Verdict, "switched off in this subscriber's document") || !strings.Contains(v.Rows[0].Note, "switched off") {
		t.Fatalf("verdict %q / %q", v.Verdict, v.Rows[0].Note)
	}
	// In force.
	d = docWith(t, func(f *simservs.Form) {
		f.CDIVActive = true
		f.CFU = simservs.Forward{Active: true, Target: "+15125550111"}
		f.CFNR = simservs.Forward{Active: true, Target: "+15125550112"}
		f.NoReplyTimer = 25
	})
	v = BuildForwardingView(d, onEnv)
	if !v.InForce || !v.Rows[0].InForce || v.Rows[0].Service != "CFU" || !strings.Contains(v.Rows[2].Note, "25 s") || !strings.HasPrefix(v.Verdict, "Forwarding is in force: CFU to +15125550111, CFNRy") {
		t.Fatalf("%+v", v)
	}
	// A rule with a number but off.
	d = docWith(t, func(f *simservs.Form) {
		f.CDIVActive = true
		f.CFB = simservs.Forward{Active: false, Target: "+15125550113"}
	})
	v = BuildForwardingView(d, onEnv)
	if v.InForce || !strings.Contains(v.Verdict, "switched off") || !strings.Contains(v.Rows[1].Note, "number is stored") {
		t.Fatalf("%+v", v)
	}
	// Nothing set, no document, network off.
	v = BuildForwardingView(docWith(t, func(f *simservs.Form) { f.CDIVActive = true }), onEnv)
	if v.InForce || !strings.Contains(v.Verdict, "No forwarding is set") {
		t.Fatalf("%q", v.Verdict)
	}
	nd := &ServicesDoc{IMSI: "1", Form: simservs.Form{}}
	if v = BuildForwardingView(nd, onEnv); !strings.Contains(v.Verdict, "no services document yet") {
		t.Fatalf("%q", v.Verdict)
	}
	off := onEnv
	off.CDIV = false
	d = docWith(t, func(f *simservs.Form) {
		f.CDIVActive = true
		f.CFU = simservs.Forward{Active: true, Target: "+15125550111"}
	})
	if v = BuildForwardingView(d, off); v.InForce || !strings.Contains(v.Verdict, "whole network") {
		t.Fatalf("%q", v.Verdict)
	}
	off.Enabled = false
	if v = BuildForwardingView(d, off); v.InForce || !strings.Contains(v.Verdict, "MMTel is off") {
		t.Fatalf("%q", v.Verdict)
	}
}

type doer func(*http.Request) (*http.Response, error)

func (f doer) Do(r *http.Request) (*http.Response, error) { return f(r) }

func resp(code int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestProbeUt(t *testing.T) {
	d := docWith(t, func(f *simservs.Form) {
		f.CFU = simservs.Forward{Active: true, Target: "+15125550111"}
	})
	var got *http.Request
	p := ProbeUt(context.Background(), doer(func(r *http.Request) (*http.Response, error) { got = r; return resp(200, d.XML) }), onEnv, d)
	if !p.Checked || p.Status != 200 || !p.Matches {
		t.Fatalf("%+v", p)
	}
	if got.URL.Path != "/org.etsi.ngn.simservs/users/sip:+15125550100@ims.test/simservs.xml" && !strings.Contains(got.URL.EscapedPath(), "simservs.xml") {
		t.Fatalf("url %s", got.URL)
	}
	if got.Header.Get("X-3GPP-Intended-Identity") != "sip:+15125550100@ims.test" {
		t.Fatalf("headers %v", got.Header)
	}
	other := docWith(t, func(f *simservs.Form) {})
	if p = ProbeUt(context.Background(), doer(func(*http.Request) (*http.Response, error) { return resp(200, other.XML) }), onEnv, d); p.Matches || !strings.Contains(p.Note, "differ") {
		t.Fatalf("%+v", p)
	}
	if p = ProbeUt(context.Background(), doer(func(*http.Request) (*http.Response, error) { return resp(403, "") }), onEnv, d); p.Status != 403 || p.Matches || !strings.Contains(p.Note, "refused this host") {
		t.Fatalf("%+v", p)
	}
	if p = ProbeUt(context.Background(), doer(func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") }), onEnv, d); p.Status != 0 || !strings.Contains(p.Note, "did not answer") {
		t.Fatalf("%+v", p)
	}
	noUt := onEnv
	noUt.UtBase = ""
	if p = ProbeUt(context.Background(), nil, noUt, d); p.Checked || !strings.Contains(p.Note, "Ut (XCAP) is off") {
		t.Fatalf("%+v", p)
	}
}

// --- the orchestration ------------------------------------------------------

// fakeAccess is an in-memory document store that behaves like the admin
// service: versions go up on every change, a stale expect is refused.
type fakeAccess struct {
	exists   bool
	xml      string
	version  int
	by       string
	putForms int
	putXMLs  int
	deletes  int
	failSet  error
	failXML  error
	// onGet runs on every Get (to simulate a phone changing the settings).
	onGet func(a *fakeAccess)
}

func newFake(t *testing.T, exists bool, edit func(*simservs.Form)) *fakeAccess {
	d := docWith(t, edit)
	a := &fakeAccess{exists: exists, version: 4, by: "gui:admin"}
	if exists {
		a.xml = d.XML
	} else {
		a.xml = d.XML // the defaults a missing document shows
	}
	return a
}

func (a *fakeAccess) doc() *ServicesDoc {
	e, _ := simservs.ParseDocument([]byte(a.xml))
	v := a.version
	if !a.exists {
		v = 0
	}
	return &ServicesDoc{IMSI: "001010000000001", MSISDN: "15125550100", Exists: a.exists, XML: a.xml, Version: v, Form: simservs.FormOf(e), UpdatedBy: a.by}
}
func (a *fakeAccess) Get(context.Context, string) (*ServicesDoc, error) {
	if a.onGet != nil {
		a.onGet(a)
	}
	return a.doc(), nil
}
func (a *fakeAccess) PutForm(_ context.Context, _ string, f simservs.Form, expect int, actor string) (*ServicesDoc, error) {
	a.putForms++
	if a.failSet != nil {
		return nil, a.failSet
	}
	if a.exists && expect != a.version {
		return nil, errors.New("conflict")
	}
	e, _ := simservs.ParseDocument([]byte(a.xml))
	nd, err := simservs.ApplyForm(e, f)
	if err != nil {
		return nil, err
	}
	xcap.Indent(nd)
	a.xml, a.exists, a.version, a.by = string(xcap.MarshalDocument(nd)), true, a.version+1, "gui:"+actor
	return a.doc(), nil
}
func (a *fakeAccess) PutXML(_ context.Context, _, xml string, expect int, actor string) (*ServicesDoc, error) {
	a.putXMLs++
	if a.failXML != nil {
		return nil, a.failXML
	}
	if a.exists && expect != a.version {
		return nil, errors.New("conflict")
	}
	a.xml, a.exists, a.version, a.by = xml, true, a.version+1, "gui:"+actor
	return a.doc(), nil
}
func (a *fakeAccess) Delete(context.Context, string) error {
	a.deletes++
	a.exists = false
	return nil
}
func (a *fakeAccess) History(context.Context, string, int) ([]ServicesChange, error) { return nil, nil }
func (a *fakeAccess) Env(context.Context) (ims.MMTelEnv, error)                      { return onEnv, nil }

type snapStore struct {
	cur   *ssSnapshot
	saves int
	fail  error
}

func (s *snapStore) save(_ context.Context, sn *ssSnapshot) error {
	if s.fail != nil {
		return s.fail
	}
	s.saves++
	if sn == nil {
		s.cur = nil
	} else {
		c := *sn
		s.cur = &c
	}
	return nil
}

func okSteps() []TestPhoneStep {
	var out []TestPhoneStep
	for _, n := range ssCallSteps {
		out = append(out, TestPhoneStep{Name: n, Label: StepLabels[n], Status: StatusOK})
	}
	return out
}

func depsFor(a *fakeAccess, ss *snapStore, call func(context.Context, string, time.Duration) (*Result, *Evidence)) ssDeps {
	return ssDeps{access: a, actor: "test phone (admin)", targetNumber: "99900000002", saveSnap: ss.save,
		provision: func(context.Context) (func(context.Context, string, time.Duration) (*Result, *Evidence), error) {
			return call, nil
		}}
}

func passingCall(seen *string) func(context.Context, string, time.Duration) (*Result, *Evidence) {
	return func(_ context.Context, subject string, _ time.Duration) (*Result, *Evidence) {
		*seen = subject
		return &Result{Steps: okSteps(), SQN: map[string]uint64{"A": 7}}, &Evidence{Diverted: true, Saw181: true}
	}
}

func stepStatus(o *ssOutcome, name string) string {
	for _, s := range o.Result.Steps {
		if s.Name == name {
			return s.Status
		}
	}
	return "missing"
}

func TestOrchestrateRestoresAfterSuccess(t *testing.T) {
	a := newFake(t, true, func(f *simservs.Form) { f.CFB = simservs.Forward{Active: true, Target: "+15125550199"} })
	orig := a.xml
	ss := &snapStore{}
	var seen string
	var during string
	call := func(ctx context.Context, subject string, r time.Duration) (*Result, *Evidence) {
		during = a.xml // the forward is in place while the call is made
		return passingCall(&seen)(ctx, subject, r)
	}
	o := ssOrchestrate(context.Background(), depsFor(a, ss, call), "001010000000001", 5*time.Second)
	if !o.Result.OK || o.Result.FailedStep != "" || !o.Restored {
		t.Fatalf("%+v", o.Result)
	}
	if seen != "15125550100" {
		t.Fatalf("called %q", seen)
	}
	if during == orig || !strings.Contains(during, "+99900000002") {
		t.Fatalf("the forward was not set during the call:\n%s", during)
	}
	if a.xml != orig {
		t.Fatalf("settings not restored:\n%s", a.xml)
	}
	if ss.cur != nil {
		t.Fatal("the kept copy was not dropped after the restore")
	}
	for _, n := range []string{StepSSRead, StepSSSet, StepSSStored, StepSSRestore, StepRegisterA, StepSSEvidence} {
		if s := stepStatus(o, n); s != StatusOK {
			t.Errorf("%s: %s", n, s)
		}
	}
	// The kept CFB survives: only CFU was touched while the test ran.
	if !strings.Contains(a.xml, "+15125550199") {
		t.Fatal("the original CFB is gone")
	}
}

func TestOrchestrateRestoresAfterCallFailure(t *testing.T) {
	a := newFake(t, true, func(f *simservs.Form) {})
	orig := a.xml
	ss := &snapStore{}
	call := func(context.Context, string, time.Duration) (*Result, *Evidence) {
		r := &Result{Steps: okSteps(), SQN: map[string]uint64{}, FailedStep: StepSSEvidence, Error: "Evidence of the diversion: the call was not forwarded"}
		r.Steps[3].Status, r.Steps[3].Detail = StatusFailed, "the call was not forwarded"
		return r, &Evidence{}
	}
	o := ssOrchestrate(context.Background(), depsFor(a, ss, call), "001010000000001", time.Second)
	if o.Result.OK || o.Result.FailedStep != StepSSEvidence || !o.Restored {
		t.Fatalf("%+v", o.Result)
	}
	if a.xml != orig || ss.cur != nil {
		t.Fatalf("not restored: %v", a.xml == orig)
	}
	if stepStatus(o, StepSSRestore) != StatusOK {
		t.Fatalf("restore step %s", stepStatus(o, StepSSRestore))
	}
}

func TestOrchestrateRestoresOnPanicAndCancel(t *testing.T) {
	// A panic in the call.
	a := newFake(t, true, func(f *simservs.Form) {})
	orig := a.xml
	ss := &snapStore{}
	o := ssOrchestrate(context.Background(), depsFor(a, ss, func(context.Context, string, time.Duration) (*Result, *Evidence) { panic("boom") }), "001010000000001", time.Second)
	if o.Result.OK || a.xml != orig || ss.cur != nil {
		t.Fatalf("panic: %+v xml restored=%v", o.Result, a.xml == orig)
	}
	// A cancelled context: the restore still runs.
	a = newFake(t, true, func(f *simservs.Form) {})
	orig = a.xml
	ss = &snapStore{}
	ctx, cancel := context.WithCancel(context.Background())
	call := func(ctx context.Context, _ string, _ time.Duration) (*Result, *Evidence) {
		cancel()
		return &Result{Steps: okSteps(), SQN: map[string]uint64{}}, &Evidence{Diverted: true}
	}
	o = ssOrchestrate(ctx, depsFor(a, ss, call), "001010000000001", time.Second)
	if o.Result.OK || a.xml != orig || ss.cur != nil || !o.Restored {
		t.Fatalf("cancel: %+v restored=%v", o.Result, a.xml == orig)
	}
	// Cancelled before it starts: nothing may be changed.
	a = newFake(t, true, func(f *simservs.Form) {})
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	o = ssOrchestrate(ctx, depsFor(a, &snapStore{}, passingCall(new(string))), "001010000000001", time.Second)
	if o.Result.OK || a.putForms != 0 {
		t.Fatalf("cancelled start changed the settings: %d", a.putForms)
	}
}

func TestOrchestrateSetFailureAndKeepFailure(t *testing.T) {
	a := newFake(t, true, func(f *simservs.Form) {})
	orig := a.xml
	a.failSet = errors.New("the forward target is an emergency number")
	ss := &snapStore{}
	o := ssOrchestrate(context.Background(), depsFor(a, ss, passingCall(new(string))), "001010000000001", time.Second)
	if o.Result.FailedStep != StepSSSet || !strings.Contains(o.Result.Error, "emergency") || a.xml != orig || ss.cur != nil {
		t.Fatalf("%+v", o.Result)
	}
	if stepStatus(o, StepSSCall) != StatusSkipped {
		t.Fatal("the call was placed after the set failed")
	}
	// The copy cannot be kept: nothing is changed.
	a = newFake(t, true, func(f *simservs.Form) {})
	ss = &snapStore{fail: errors.New("database down")}
	o = ssOrchestrate(context.Background(), depsFor(a, ss, passingCall(new(string))), "001010000000001", time.Second)
	if o.Result.FailedStep != StepSSRead || a.putForms != 0 || !strings.Contains(o.Result.Error, "nothing was changed") {
		t.Fatalf("%+v", o.Result)
	}
}

func TestOrchestrateNoDocumentIsRemoved(t *testing.T) {
	a := newFake(t, false, func(f *simservs.Form) {})
	ss := &snapStore{}
	o := ssOrchestrate(context.Background(), depsFor(a, ss, passingCall(new(string))), "001010000000001", time.Second)
	if !o.Result.OK || a.deletes != 1 || a.exists || a.putXMLs != 0 {
		t.Fatalf("%+v deletes=%d exists=%v", o.Result, a.deletes, a.exists)
	}
}

func TestOrchestrateDoesNotOverwriteAPhonesChange(t *testing.T) {
	a := newFake(t, true, func(f *simservs.Form) {})
	ss := &snapStore{}
	phone := docWith(t, func(f *simservs.Form) {
		f.CDIVActive = true
		f.CFU = simservs.Forward{Active: true, Target: "+15125550177"}
	})
	call := func(context.Context, string, time.Duration) (*Result, *Evidence) {
		// The subscriber's phone saves a different forward during the test.
		a.xml, a.version, a.by = phone.XML, a.version+1, "ut:10.0.0.9"
		return &Result{Steps: okSteps(), SQN: map[string]uint64{}}, &Evidence{Diverted: true}
	}
	o := ssOrchestrate(context.Background(), depsFor(a, ss, call), "001010000000001", time.Second)
	if o.Result.OK || o.Result.FailedStep != StepSSRestore || !strings.Contains(o.Result.Error, "ut:10.0.0.9") || a.putXMLs != 0 {
		t.Fatalf("%+v", o.Result)
	}
	if ss.cur == nil {
		t.Fatal("the kept copy was dropped although the restore did not happen")
	}
	if o.Restored {
		t.Fatal("reported restored")
	}
}

func TestOrchestrateRestoreFailureKeepsCopy(t *testing.T) {
	a := newFake(t, true, func(f *simservs.Form) {})
	ss := &snapStore{}
	a.failXML = errors.New("database down")
	o := ssOrchestrate(context.Background(), depsFor(a, ss, passingCall(new(string))), "001010000000001", time.Second)
	if o.Result.OK || o.Result.FailedStep != StepSSRestore || ss.cur == nil {
		t.Fatalf("%+v", o.Result)
	}
	// The next attempt (RecoverServices does this at start) succeeds.
	a.failXML = nil
	if _, err := ssRestore(context.Background(), a, ss.cur, "recover"); err != nil {
		t.Fatal(err)
	}
	if a.xml != ss.cur.XML {
		t.Fatal("the recovery did not restore the settings")
	}
}

func TestStepOrderCoversEveryStep(t *testing.T) {
	seen := map[string]bool{}
	for _, n := range ssStepOrder {
		if StepLabels[n] == "" {
			t.Errorf("step %s has no label", n)
		}
		seen[n] = true
	}
	for _, n := range ssCallSteps {
		if !seen[n] {
			t.Errorf("call step %s is not in the order", n)
		}
	}
}
