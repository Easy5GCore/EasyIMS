package ims

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/observability"
)

// dlgList is the shape of ims_dialog's dlg2.list: an on-net call (two
// legs, one Call-ID), a call ringing, a call torn down, and an answered
// call whose ACK ims_dialog never matched ("Unknown").
const dlgList = `{"Size":4096,"Dialogs":[
 {"Dialog":{"Call-ID":"a@ue1","State":"Confirmed"}},
 {"Dialog":{"Call-ID":"a@ue1","State":"Confirmed"}},
 {"Dialog":{"Call-ID":"b@ue2","State":"Early"}},
 {"Dialog":{"Call-ID":"b@ue2","State":"Unconfirmed"}},
 {"Dialog":{"Call-ID":"c@ue1","State":"Deleted"}},
 {"Dialog":{"Call-ID":"c@ue1","State":"Deleted"}},
 {"Dialog":{"Call-ID":"d@ue2","State":"Unknown"}},
 {"Dialog":{"Call-ID":"d@ue2","State":"Unknown"}}]}`

func TestCountCalls(t *testing.T) {
	// rtpengine still carries d's media: d is a live call.
	if c := CountCalls(json.RawMessage(dlgList), map[string]bool{"a@ue1": true, "d@ue2": true}); c != (CallCount{Active: 3, Setup: 1}) {
		t.Fatalf("with media: %+v", c)
	}
	// d's media is gone: the dialog outlived its BYE.
	if c := CountCalls(json.RawMessage(dlgList), map[string]bool{"a@ue1": true}); c != (CallCount{Active: 2, Setup: 1}) {
		t.Fatalf("without d's media: %+v", c)
	}
	// rtpengine couldn't be asked: d counts.
	if c := CountCalls(json.RawMessage(dlgList), nil); c != (CallCount{Active: 3, Setup: 1}) {
		t.Fatalf("no rtpengine: %+v", c)
	}
	if c := CountCalls(json.RawMessage(`{"Size":4096,"Dialogs":[]}`), nil); c != (CallCount{}) {
		t.Fatalf("empty: %+v", c)
	}
}

// A dialog list too large for the P-CSCF's RPC datagram: the count comes
// from the dialog statistics, and the Overview says so.
func TestLiveCallsFallsBackToDialogStats(t *testing.T) {
	ag := &fakeOverviewAgent{dlgTooBig: true}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	c, err := liveCalls(ctx, ag, false)
	if err != nil {
		t.Fatal(err)
	}
	if c != (CallCount{Active: 6, Setup: 1, FromStats: true}) {
		t.Fatalf("got %+v", c)
	}
	ag = &fakeOverviewAgent{failRPC: true}
	if _, err := liveCalls(context.Background(), ag, false); err == nil {
		t.Fatal("a P-CSCF that answers nothing must still fail")
	}
}

func TestErrorParts(t *testing.T) {
	s := Defaults()
	s.Rx.Enabled, s.N5.Enabled = true, true
	parts := ErrorParts(s, time.Hour)
	if len(parts) != 3 || parts[0].Label != "SIP" || parts[1].Label != "Diameter" || parts[2].Label != "N5" {
		t.Fatalf("parts: %+v", parts)
	}
	sip := parts[0].Expr
	for _, want := range []string{
		`increase(kamailio_core_rcv_replies_4xx_invite{role="pcscf"}[1h])`,
		`increase(kamailio_core_rcv_replies_6xx_reg{role="pcscf"}[1h])`,
		`increase(kamailio_core_rcv_replies_401{role="pcscf"}[1h])`,
		`increase(kamailio_core_rcv_replies_407{role="pcscf"}[1h])`,
		`increase(kamailio_core_rcv_replies_487{role="pcscf"}[1h])`,
	} {
		if !strings.Contains(sip, want) {
			t.Errorf("SIP lacks %s", want)
		}
	}
	// Challenges and 487s are subtracted, never added.
	if i, j := strings.Index(sip, ") - ("), strings.Index(sip, "replies_401"); i < 0 || j < i {
		t.Errorf("401 isn't subtracted: %s", sip)
	}
	if strings.Contains(sip, "options") {
		t.Errorf("SIP counts OPTIONS: %s", sip)
	}
	if !strings.Contains(parts[1].Expr, "kamailio_ims_qos_failed_media_aars") || !strings.Contains(parts[1].Expr, "kamailio_ims_qos_signalling_lost") || !strings.Contains(parts[1].Expr, `diameter_application_id="16777216"`) {
		t.Errorf("Diameter: %s", parts[1].Expr)
	}
	if !strings.Contains(parts[2].Expr, "kamailio_script_n5_auth_failed") || !strings.Contains(parts[2].Expr, "kamailio_script_n5_signalling_lost") {
		t.Errorf("N5: %s", parts[2].Expr)
	}

	s.Rx.Enabled, s.N5.Enabled = false, false
	parts = ErrorParts(s, 5*time.Minute)
	if len(parts) != 2 || strings.Contains(parts[1].Expr, "ims_qos") || !strings.Contains(parts[0].Expr, "[5m]") {
		t.Fatalf("Rx and N5 off: %+v", parts)
	}
}

type fakeOverviewAgent struct {
	mu      sync.Mutex
	units   map[string]string
	failRPC bool
	// dlgTooBig: dlg2.list gets no reply (the list doesn't fit the
	// jsonrpcs datagram) while other requests work.
	dlgTooBig bool
	ipsec     agentapi.IPsecCounts
	asked     []string
}

func (f *fakeOverviewAgent) note(s string) {
	f.mu.Lock()
	f.asked = append(f.asked, s)
	f.mu.Unlock()
}

func (f *fakeOverviewAgent) Units(_ context.Context, names []string) ([]agentapi.UnitStatus, error) {
	var out []agentapi.UnitStatus
	for _, n := range names {
		st, ok := f.units[n]
		if !ok {
			st = "active"
		}
		out = append(out, agentapi.UnitStatus{Name: n, ActiveState: st})
	}
	return out, nil
}

func (f *fakeOverviewAgent) KamailioRPC(ctx context.Context, role, method string, params ...any) (json.RawMessage, error) {
	f.note(role + " " + method)
	if f.failRPC {
		return nil, errors.New("no reply")
	}
	if f.dlgTooBig && method == "dlg2.list" {
		// Kamailio can't send the reply: the request waits out its time.
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if role == "pcscf" && method == "stats.fetch" && len(params) == 1 && params[0] == "dialog_ng:" {
		return json.RawMessage(`{"dialog_ng.active":"5","dialog_ng.early":"1","dialog_ng.expired":"0","dialog_ng.processed":"259"}`), nil
	}
	switch role + " " + method {
	case "scscf stats.fetch":
		return json.RawMessage(`{"ims_usrloc_scscf.active_contacts":"3","ims_usrloc_scscf.active_impus":"9"}`), nil
	case "pcscf stats.fetch":
		return json.RawMessage(`{"ims_usrloc_pcscf.registered_contacts":"2","ims_usrloc_pcscf.registered_impus":"6","ims_usrloc_pcscf.unregistered_contacts":"4"}`), nil
	case "pcscf dlg2.list":
		return json.RawMessage(dlgList), nil
	}
	return nil, errors.New("unexpected")
}

func (f *fakeOverviewAgent) Rtpengine(_ context.Context, command string) (json.RawMessage, error) {
	f.note("rtpengine " + command)
	if command == "list" {
		return json.RawMessage(`{"calls":["a@ue1"],"result":"ok"}`), nil
	}
	return json.RawMessage(`{"statistics":{"currentstatistics":{"sessionstotal":1,"packetrate":100}}}`), nil
}

func (f *fakeOverviewAgent) IPsec(_ context.Context, req agentapi.IPsecRequest) (*agentapi.IPsecCounts, error) {
	f.note("ipsec " + strings.Join(req.Addresses, ","))
	c := f.ipsec
	return &c, nil
}

type fakeProm struct{ fail bool }

func (p fakeProm) Query(_ context.Context, q string) (float64, error) {
	if p.fail {
		return 0, errors.New("down")
	}
	switch {
	case strings.Contains(q, "rcv_replies"):
		return 2.2, nil
	case strings.Contains(q, "n5_auth_failed"):
		return 0, observability.ErrNoData
	}
	return 3.9, nil
}

func (p fakeProm) QueryRange(_ context.Context, _ string, start, end time.Time, step time.Duration) ([]observability.Point, error) {
	if p.fail {
		return nil, errors.New("down")
	}
	var out []observability.Point
	for t := start; !t.After(end); t = t.Add(step) {
		out = append(out, observability.Point{T: t, V: 1.4})
	}
	return out, nil
}

func TestBuildOverview(t *testing.T) {
	s := Defaults()
	s.Normalize()
	s.PCSCF.IPsec, s.PCSCF.IP = true, "192.0.2.10"
	s.Rx.Enabled, s.N5.Enabled = true, true
	now := time.Unix(1765440000, 0)
	ag := &fakeOverviewAgent{ipsec: agentapi.IPsecCounts{UEs: 2, SAs: 8}}

	o := BuildOverview(context.Background(), s, true, ag, fakeProm{}, now)
	// Registered follows the P-CSCF; the S-CSCF's bindings (one more: a UE
	// the P-CSCF dropped after failed keepalives) are a figure.
	if !o.Registered.Available || o.Registered.Value != 2 || len(o.Registered.Figures) != 2 ||
		o.Registered.Figures[0] != (OverviewFigure{"IMPUs", 6}) || o.Registered.Figures[1] != (OverviewFigure{"at the S-CSCF", 3}) {
		t.Errorf("registered: %+v", o.Registered)
	}
	// a@ue1 answered, b@ue2 setting up; d@ue2 has no media left.
	if !o.Calls.Available || o.Calls.Value != 2 || o.Calls.Figures[0].Value != 1 {
		t.Errorf("calls: %+v", o.Calls)
	}
	if !o.Media.Available || o.Media.Value != 1 || len(o.Media.Trend) != 61 || o.Media.TrendStep != 60 {
		t.Errorf("media: %+v", o.Media)
	}
	if !o.IPsec.Available || o.IPsec.Value != 2 || o.IPsec.Figures[0] != (OverviewFigure{"SAs", 8}) {
		t.Errorf("ipsec: %+v", o.IPsec)
	}
	// Messages: the SIP MESSAGE requests (3.9) and the replies refused (2.2).
	if m := o.Messages; !m.Available || m.Value != 4 || len(m.Figures) != 1 || m.Figures[0] != (OverviewFigure{"refused", 2}) {
		t.Errorf("messages: %+v", m)
	}
	// SIP 2.2 and Diameter 3.9 round to 2 and 4; N5 has no data, which
	// counts as none.
	e := o.SIPErrors
	if !e.Available || e.TrendKind != "count" || len(e.Figures) != 3 || e.Figures[0] != (OverviewFigure{"SIP", 2}) {
		t.Fatalf("errors: %+v", e)
	}
	if e.Value != 6 || e.Figures[1] != (OverviewFigure{"Diameter", 4}) || e.Figures[2] != (OverviewFigure{"N5", 0}) {
		t.Errorf("errors: %d %+v", e.Value, e.Figures)
	}
	// Twelve five-minute buckets tile the hour, rounded like the total.
	if len(e.Trend) != 12 || e.Trend[0].T != now.Add(-55*time.Minute).Unix() || e.Trend[0].V != 1 {
		t.Errorf("error trend: %+v", e.Trend)
	}

	// Monitoring off: live figures stay, the error count and trends go.
	o = BuildOverview(context.Background(), s, true, ag, nil, now)
	if o.Monitoring || o.SIPErrors.Available || o.SIPErrors.Reason != "Monitoring is off" || !o.Registered.Available || o.Registered.TrendNote != "Monitoring is off" {
		t.Errorf("monitoring off: %+v / %+v", o.SIPErrors, o.Registered)
	}

	// Prometheus failing: only the error count is lost.
	o = BuildOverview(context.Background(), s, true, ag, fakeProm{fail: true}, now)
	if o.SIPErrors.Available || o.SIPErrors.Reason != "Prometheus isn't answering" || !o.Media.Available {
		t.Errorf("prometheus failing: %+v", o.SIPErrors)
	}

	// A stopped P-CSCF: its cards say so and it isn't asked.
	ag = &fakeOverviewAgent{units: map[string]string{"kamailio-pcscf.service": "failed", "prometheus.service": "inactive"}}
	o = BuildOverview(context.Background(), s, true, ag, fakeProm{}, now)
	if o.Calls.Available || o.Calls.Reason != "P-CSCF is failed" || o.IPsec.Reason != "P-CSCF is failed" {
		t.Errorf("pcscf down: %+v / %+v", o.Calls, o.IPsec)
	}
	// Registered follows the P-CSCF: with it stopped no UE is reachable.
	if o.Registered.Available || o.Registered.Reason != "P-CSCF is failed" {
		t.Errorf("pcscf down, registered: %+v", o.Registered)
	}
	if o.SIPErrors.Reason != "Prometheus is stopped" || !o.Media.Available {
		t.Errorf("prometheus stopped: %+v", o.SIPErrors)
	}
	for _, a := range ag.asked {
		if strings.HasPrefix(a, "pcscf") || strings.HasPrefix(a, "ipsec") {
			t.Errorf("asked a stopped P-CSCF: %s", a)
		}
	}

	// IPsec off at the P-CSCF.
	s.PCSCF.IPsec = false
	if o := BuildOverview(context.Background(), s, true, &fakeOverviewAgent{}, nil, now); o.IPsec.Available || o.IPsec.Reason != "IPsec is off at the P-CSCF" {
		t.Errorf("ipsec off: %+v", o.IPsec)
	}

	// Not deployed: nothing is asked.
	ag = &fakeOverviewAgent{}
	o = BuildOverview(context.Background(), s, false, ag, fakeProm{}, now)
	if o.Registered.Available || o.Registered.Reason == "" || len(ag.asked) != 0 {
		t.Errorf("not deployed: %+v %v", o.Registered, ag.asked)
	}

	// An agent that can't reach the CSCFs.
	o = BuildOverview(context.Background(), Defaults(), true, &fakeOverviewAgent{failRPC: true}, nil, now)
	if o.Registered.Available || o.Registered.Reason != "P-CSCF isn't answering" || o.Calls.Reason != "P-CSCF isn't answering" {
		t.Errorf("no replies: %+v / %+v", o.Registered, o.Calls)
	}
}

func TestOverviewHistory(t *testing.T) {
	var h overviewHistory
	now := time.Unix(1765440000, 0)
	for i := 70; i >= 1; i-- {
		h.add(&h.calls, now.Add(-time.Duration(i)*time.Minute), int64(i))
	}
	// An hour back from the newest point, which is a minute old.
	if len(h.calls) != 61 || h.calls[0].T != now.Add(-61*time.Minute).Unix() {
		t.Fatalf("kept %d points from %d", len(h.calls), h.calls[0].T)
	}
	o := &IMSOverview{Calls: OverviewCard{Available: true, Value: 5, Trend: []OverviewPoint{}}, IPsec: OverviewCard{Available: true, Value: 1, Trend: []OverviewPoint{}}}
	h.attach(o, now)
	if n := len(o.Calls.Trend); n != 61 || o.Calls.Trend[n-1] != (OverviewPoint{T: now.Unix(), V: 5}) || o.Calls.TrendNote != "" {
		t.Errorf("calls trend: %d points, last %+v", n, o.Calls.Trend[len(o.Calls.Trend)-1])
	}
	// Nothing recorded yet: the value alone, and a note.
	if len(o.IPsec.Trend) != 1 || o.IPsec.TrendNote == "" {
		t.Errorf("ipsec trend: %+v", o.IPsec)
	}
}
