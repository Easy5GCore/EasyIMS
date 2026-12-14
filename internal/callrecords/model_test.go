package callrecords

import (
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

const t0 = 1_800_000_000

func inv(id int64, at int64, code string) agentapi.AccountingRow {
	return agentapi.AccountingRow{ID: id, Method: "INVITE", CallID: "c1", SIPCode: code, Time: at,
		SrcUser: "15550000001", DstUser: "+15550000002", StartTS: "1800000000"}
}

func derive(t *testing.T, l Lines) CallRecord {
	t.Helper()
	r, ok := Derive("c1", l, Options{Now: time.Unix(t0+60, 0)})
	if !ok {
		t.Fatal("no record")
	}
	return r
}

func TestAnsweredCall(t *testing.T) {
	a := inv(1, t0+3, "200")
	a.PaniA = "3GPP-E-UTRAN-FDD; utran-cell-id-3gpp=00101000100010001"
	a.PaniB = "3GPP-NR-FDD; utran-cell-id-3gpp=1"
	a.VideoO, a.VideoA = "1", "1"
	second := inv(2, t0+4, "200") // the terminating pass
	bye := agentapi.AccountingRow{ID: 3, Method: "BYE", SIPCode: "200", Time: t0 + 63, SrcUser: "15550000002"}
	r := derive(t, Lines{Acc: []agentapi.AccountingRow{a, second, bye}})
	if r.Result != ResultAnswered || r.SIPCode != 200 {
		t.Fatalf("result %q %d", r.Result, r.SIPCode)
	}
	if r.From != "15550000001" || r.To != "15550000002" {
		t.Fatalf("parties %q %q", r.From, r.To)
	}
	if r.DurationS == nil || *r.DurationS != 60 || r.SetupMS == nil || *r.SetupMS != 3000 {
		t.Fatalf("times %v %v", r.DurationS, r.SetupMS)
	}
	if r.AccessFrom != "lte" || r.AccessTo != "nr" || !r.Video || r.State != StateFinal {
		t.Fatalf("%+v", r)
	}
	if r.StartedAt.Unix() != t0 || r.AnsweredAt.Unix() != t0+3 || r.EndedAt.Unix() != t0+63 {
		t.Fatalf("stamps %v %v %v", r.StartedAt, r.AnsweredAt, r.EndedAt)
	}
}

func TestOpenCallBecomesFinal(t *testing.T) {
	l := Lines{Acc: []agentapi.AccountingRow{inv(1, t0+3, "200")}}
	r, _ := Derive("c1", l, Options{Now: time.Unix(t0+60, 0)})
	if r.State != StateOpen || r.DurationS != nil || r.EndedAt != nil {
		t.Fatalf("%+v", r)
	}
	r, _ = Derive("c1", l, Options{Now: time.Unix(t0+7*3600, 0)})
	if r.State != StateFinal || r.DurationS != nil {
		t.Fatalf("%+v", r)
	}
}

func TestResults(t *testing.T) {
	for code, want := range map[string]string{"486": ResultBusy, "600": ResultBusy, "603": ResultDeclined, "487": ResultCancelled,
		"408": ResultNoAnswer, "480": ResultUnreachable, "404": ResultFailed, "500": ResultFailed, "503": ResultFailed} {
		m := inv(5, t0+8, code)
		m.SIPReason = "x"
		r := derive(t, Lines{Missed: []agentapi.AccountingRow{m}})
		if r.Result != want || r.AnsweredAt != nil || r.DurationS != nil || r.EndedAt == nil || r.State != StateFinal {
			t.Errorf("%s: %+v", code, r)
		}
	}
}

// A CANCEL leaves a 487 among the 408 rows of the torn-down branches.
func TestCancelBeatsTornDownBranches(t *testing.T) {
	rows := []agentapi.AccountingRow{inv(1, t0+3, "408"), inv(2, t0+3, "487"), inv(3, t0+3, "408")}
	r := derive(t, Lines{Missed: rows})
	if r.Result != ResultCancelled || r.SIPCode != 487 {
		t.Fatalf("%+v", r)
	}
}

func TestLastFailureWins(t *testing.T) {
	// The HSS's 604 that sent a call to the PSTN is followed by the carrier's answer.
	first := inv(1, t0+1, "604")
	second := inv(2, t0+6, "486")
	r := derive(t, Lines{Missed: []agentapi.AccountingRow{first, second}})
	if r.Result != ResultBusy {
		t.Fatalf("%+v", r)
	}
	ok := inv(3, t0+9, "200")
	r = derive(t, Lines{Acc: []agentapi.AccountingRow{ok}, Missed: []agentapi.AccountingRow{first}})
	if r.Result != ResultAnswered {
		t.Fatalf("%+v", r)
	}
}

func TestByeAloneIsNoCall(t *testing.T) {
	if _, ok := Derive("c1", Lines{Acc: []agentapi.AccountingRow{{ID: 1, Method: "BYE", SIPCode: "200", Time: t0}}}, Options{}); ok {
		t.Fatal("a record from a BYE")
	}
}

func TestDirections(t *testing.T) {
	out := inv(1, t0+3, "200")
	out.Dir = "gw_out"
	out.DstUser = "+15125550100"
	if r := derive(t, Lines{Acc: []agentapi.AccountingRow{out}}); r.Direction != DirPSTNOut || r.To != "15125550100" {
		t.Fatalf("%+v", r)
	}
	out.DstUser = "*999"
	if r := derive(t, Lines{Acc: []agentapi.AccountingRow{out}}); r.Direction != DirService {
		t.Fatalf("%+v", r)
	}
	in := inv(1, t0+3, "200")
	in.Dir = "gw_in"
	if r := derive(t, Lines{Acc: []agentapi.AccountingRow{in}}); r.Direction != DirPSTNIn {
		t.Fatalf("%+v", r)
	}
	if r := derive(t, Lines{Acc: []agentapi.AccountingRow{inv(1, t0+3, "200")}}); r.Direction != DirOnNet {
		t.Fatalf("%+v", r)
	}
	// The HSS's 604 sends a call to the gateway from a failure route: the
	// accounting has no direction, the gateway's CDR names the call.
	lost := inv(1, t0+3, "200")
	if r := derive(t, Lines{Acc: []agentapi.AccountingRow{lost}, CDR: []GatewayCDR{{Carrier: "acme", UniqueID: "u1", Start: float64(t0 + 3)}}}); r.Direction != DirPSTNOut || r.Carrier != "acme" {
		t.Fatalf("%+v", r)
	}
	// A PBX link is a gateway call whose CDR carrier is "pbx:<id>".
	for dir, want := range map[string]string{"gw_out": DirPBXOut, "gw_in": DirPBXIn} {
		pbx := inv(1, t0+3, "200")
		pbx.Dir = dir
		cdr := GatewayCDR{Carrier: "pbx:site2", UniqueID: "u1", Start: float64(t0 + 3)}
		if r := derive(t, Lines{Acc: []agentapi.AccountingRow{pbx}, CDR: []GatewayCDR{cdr}}); r.Direction != want || r.Carrier != "site2" {
			t.Fatalf("%s: %+v", dir, r)
		}
	}
}

func TestForwardedAndVoicemail(t *testing.T) {
	a := inv(1, t0+3, "200")
	a.Hist = "<sip:+15550000002@ims.example>;index=1,<sip:15550000003@ims.example>;index=1.1"
	r := derive(t, Lines{Acc: []agentapi.AccountingRow{a}})
	if r.ForwardedTo != "15550000003" || r.Voicemail {
		t.Fatalf("%+v", r)
	}
	a.Hist = "<sip:+15550000002@ims.example>;index=1,<sip:15550000002@vm.ims.example>;index=1.1"
	if r := derive(t, Lines{Acc: []agentapi.AccountingRow{a}}); !r.Voicemail {
		t.Fatalf("%+v", r)
	}
	// One entry, or a diversion back to the same party: not forwarded.
	a.Hist = "<sip:+15550000002@ims.example>;index=1"
	if r := derive(t, Lines{Acc: []agentapi.AccountingRow{a}}); r.ForwardedTo != "" {
		t.Fatalf("%+v", r)
	}
}

func TestVideoNeedsAnswer(t *testing.T) {
	a := inv(1, t0+3, "200")
	a.VideoO = "1"
	if r := derive(t, Lines{Acc: []agentapi.AccountingRow{a}}); r.Video {
		t.Fatal("video offered but declined")
	}
	m := inv(2, t0+3, "486")
	m.VideoO = "1"
	if r := derive(t, Lines{Missed: []agentapi.AccountingRow{m}}); !r.Video {
		t.Fatal("a refused video call is a video call")
	}
}

func TestCarrierFromCDRAndSynthetic(t *testing.T) {
	a := inv(1, t0+3, "200")
	a.Dir = "gw_out"
	l := Lines{Acc: []agentapi.AccountingRow{a}, CDR: []GatewayCDR{{UniqueID: "u", Carrier: "trunk1"}}}
	r, _ := Derive("c1", l, Options{Now: time.Unix(t0+60, 0), Synthetic: func(n string) bool { return n == "15550000001" }})
	if r.Carrier != "trunk1" || !r.Synthetic {
		t.Fatalf("%+v", r)
	}
}

func TestMergeIsIdempotent(t *testing.T) {
	a := Lines{Acc: []agentapi.AccountingRow{inv(1, t0, "200")}, CDR: []GatewayCDR{{UniqueID: "u"}}}
	b := mergeLines(mergeLines(a, a), a)
	if len(b.Acc) != 1 || len(b.CDR) != 1 {
		t.Fatalf("%+v", b)
	}
}

func TestParseGatewayCDR(t *testing.T) {
	rows, bad := ParseGatewayCDR("1800000000.5,1800000002.1,1800000062.9,60,ANSWERED,\"+1555\",\"5125550100\",trunk1,\"abc@host\",1800000000.7\n" +
		"1800000100.0,,1800000101.0,0,NO ANSWER,a,b,,,u2\nbroken\n")
	if bad != 1 || len(rows) != 2 {
		t.Fatalf("%d bad, %+v", bad, rows)
	}
	if rows[0].Carrier != "trunk1" || rows[0].IMSCallID != "abc@host" || rows[0].BillSec != 60 || rows[0].Answer == 0 || rows[1].Answer != 0 {
		t.Fatalf("%+v", rows)
	}
}

func TestSameNumber(t *testing.T) {
	if !sameNumber("+15125550100", "5125550100") || sameNumber("5125550100", "5125550101") || sameNumber("123", "456") {
		t.Fatal("sameNumber")
	}
}

func TestCSVDefusesFormulas(t *testing.T) {
	r := CallRecord{ID: 4, CallID: "=cmd|x", StartedAt: time.Unix(t0, 0), From: "+abc", To: "-5", Result: "answered", Direction: "onnet", State: "final"}
	row := CSVRow(r)
	if !strings.HasPrefix(row[1], "'=") || !strings.HasPrefix(row[7], "'+") || row[8] != "-5" {
		t.Fatalf("%q", row)
	}
	if len(row) != len(CSVHeader) {
		t.Fatal("header and row differ")
	}
}

func TestFilterWhere(t *testing.T) {
	where, args := Filter{Number: "+155_5", Result: "busy", Access: "nr"}.where("r.")
	if !strings.Contains(where, "r.result = ?") || !strings.Contains(where, "FIND_IN_SET") || !strings.Contains(where, "synthetic = FALSE") {
		t.Fatal(where)
	}
	if args[0] != `%155\_5%` {
		t.Fatalf("%q", args[0])
	}
	if w, _ := (Filter{WithSynthetic: true}).where(""); w != "" {
		t.Fatal(w)
	}
}
