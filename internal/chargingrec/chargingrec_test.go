package chargingrec

import (
	"bytes"
	"context"
	"encoding/csv"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/db"
)

const gwHost = "chfgw.ims.mnc001.mcc001.3gppnetwork.org"

func TestSpoolAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.jsonl")
	sp := &Spool{Path: path}
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := sp.Append(Line{Src: SourceCHFGW, Kind: KindCall, Session: "s" + string(rune('a'+i%26)), Setup: 1, Result: ResultCharged}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	b, _ := os.ReadFile(path)
	lines, bad := ParseLines(string(b), SourceCHFGW)
	if len(lines) != 50 || bad != 0 {
		t.Fatalf("%d lines, %d bad", len(lines), bad)
	}
	sp.Max = int64(len(b)) + 10
	if err := sp.Append(Line{Src: SourceCHFGW, Kind: KindCall, Session: "x", Setup: 1, Result: ResultCharged}); err != ErrSpoolFull {
		t.Fatalf("a full spool took a line: %v", err)
	}
	if _, bad := ParseLines("{\"v\":1}\nnot json\n{\"v\":1,\"src\":\"scscf\",\"kind\":\"call\",\"session\":\"s\",\"setup\":1,\"result\":\"charged\"}\n", SourceCHFGW); bad != 3 {
		t.Fatalf("bad lines: %d", bad)
	}
}

func TestMerge(t *testing.T) {
	scscf := Line{V: 1, Src: SourceSCSCF, Kind: KindCall, Session: "s1", CallID: "c1", Dir: "orig", Sub: "tel:+15551234567",
		Other: "tel:+15557654321", Setup: 1_700_000_000_000, Answer: 1_700_000_002_000, End: 1_700_000_064_400,
		Requested: 90, Granted: 90, Used: 62, Peer: gwHost, RCInitial: 2001, RCUpdate: 2001, RCFinal: 2001, CCRs: 4,
		Result: ResultCharged}
	gw := Line{V: 1, Src: SourceCHFGW, Kind: KindCall, Session: "s1", CallID: "c1", Dir: "orig", Sub: "tel:+15551234567",
		Setup: 1_700_000_000_010, End: 1_700_000_064_420, Requested: 90, Granted: 90, Used: 62, Peer: gwHost,
		CHF: "http://10.10.50.62:8080", Resource: "ref7", RCInitial: 2001, RCUpdate: 2001, RCFinal: 2001, CCRs: 4,
		Result: ResultCharged}
	r := Merge(map[string]Line{SourceSCSCF: scscf, SourceCHFGW: gw}, ModeOCS, gwHost)
	if r.Mode != ModeCHF || r.CHF != gw.CHF || r.Resource != "ref7" || r.OtherParty != scscf.Other ||
		r.DurationS == nil || *r.DurationS != 62 || r.AnsweredAt == nil || !r.StartedAt.Equal(time.UnixMilli(scscf.Setup)) ||
		strings.Join(r.Sources, ",") != "chfgw,scscf" || r.Units != "seconds" {
		t.Fatalf("merged %+v", r)
	}
	// The gateway's line alone: a session the S-CSCF lost.
	gw.Result, gw.Reason = ResultExpired, "idle"
	if r := Merge(map[string]Line{SourceCHFGW: gw}, "", gwHost); r.Result != ResultExpired || r.Mode != ModeCHF || r.AnsweredAt != nil || r.DurationS != nil {
		t.Fatalf("gateway only %+v", r)
	}
	// OCS mode: the peer is not the gateway.
	scscf.Peer = "ocs.epc.mnc001.mcc001.3gppnetwork.org"
	if r := Merge(map[string]Line{SourceSCSCF: scscf}, ModeCHF, gwHost); r.Mode != ModeOCS {
		t.Fatalf("ocs mode %+v", r)
	}
	// No answer at all: the site's mode.
	scscf.Peer, scscf.Result, scscf.Policy, scscf.RCInitial = "", ResultUncharged, PolicySetupContinue, NoAnswer
	if r := Merge(map[string]Line{SourceSCSCF: scscf}, ModeCHF, gwHost); r.Mode != ModeCHF || r.RCInitial != -1 || r.Policy != PolicySetupContinue {
		t.Fatalf("no answer %+v", r)
	}
	// SMS.
	sms := Line{V: 1, Src: SourceSMSC, Kind: KindSMS, Session: "smsc;1", Dir: "mo", Sub: "tel:+15551234567", Other: "+15557654321",
		Setup: 1_700_000_000_000, End: 1_700_000_000_100, Requested: 1, Granted: 1, Used: 1, Result: ResultCharged, RCInitial: 2001, CCRs: 1}
	if r := Merge(map[string]Line{SourceSMSC: sms}, ModeOCS, gwHost); r.Units != "messages" || r.Kind != KindSMS || r.DurationS != nil {
		t.Fatalf("sms %+v", r)
	}
	if (Line{Session: "a"}).Key() == (Line{CallID: "a"}).Key() {
		t.Fatal("keys collide")
	}
}

func TestCSVRow(t *testing.T) {
	d := int64(5)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	row := CSVRow(ChargingRecord{ID: 3, Kind: KindCall, StartedAt: now, DurationS: &d, Subscriber: "=cmd()", OtherParty: "+15557654321",
		Reason: "-x", RCInitial: -1, Sources: []string{"chfgw", "scscf"}})
	if len(row) != len(CSVHeader) {
		t.Fatalf("%d cells, %d headers", len(row), len(CSVHeader))
	}
	if row[4] != "'=cmd()" || row[5] != "+15557654321" || row[16] != "-1" || row[23] != "'-x" || row[6] != "2026-12-13T10:00:00.000Z" || row[26] != "chfgw scscf" {
		t.Fatalf("row %q", row)
	}
}

// fakeAgent serves spools from memory, as easyims-agent does.
type fakeAgent struct {
	mu     sync.Mutex
	spools map[string]string
	taken  map[string]string
}

func (f *fakeAgent) ChargingRecords(_ context.Context, req agentapi.ChargingRecordsRequest) (*agentapi.ChargingRecordsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.Ack {
		delete(f.taken, req.Source)
		return &agentapi.ChargingRecordsResponse{EOF: true}, nil
	}
	if _, ok := f.taken[req.Source]; !ok && req.Offset == 0 {
		if s, ok := f.spools[req.Source]; ok {
			f.taken[req.Source] = s
			delete(f.spools, req.Source)
		}
	}
	data := f.taken[req.Source]
	if int(req.Offset) >= len(data) {
		return &agentapi.ChargingRecordsResponse{Next: req.Offset, EOF: true}, nil
	}
	// Pages of one line, to exercise paging.
	rest := data[req.Offset:]
	i := strings.IndexByte(rest, '\n') + 1
	return &agentapi.ChargingRecordsResponse{Data: rest[:i], Next: req.Offset + int64(i), EOF: int(req.Offset)+i >= len(data)}, nil
}

// TestStoreAndList runs against a MariaDB named by EASYIMS_TEST_DB
// (user:password@host:port/database).
func TestStoreAndList(t *testing.T) {
	spec := os.Getenv("EASYIMS_TEST_DB")
	if spec == "" {
		t.Skip("EASYIMS_TEST_DB not set")
	}
	cred, rest, _ := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(cred, ":")
	addr, name, _ := strings.Cut(rest, "/")
	ctx := context.Background()
	d, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	_, _ = d.ExecContext(ctx, `DELETE FROM app_settings WHERE name = ?`, settingName)
	ag := &fakeAgent{spools: map[string]string{}, taken: map[string]string{}}
	s := New(d, ag, func(context.Context) (string, string) { return ModeCHF, gwHost }, slog.New(slog.DiscardHandler))
	if err := s.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	ms := now.UnixMilli()
	var scscf, gw, smsc bytes.Buffer
	for _, x := range []struct {
		buf *bytes.Buffer
		l   Line
	}{
		{&scscf, Line{Src: SourceSCSCF, Kind: KindCall, Session: "s1", CallID: "c1", Dir: "orig", Sub: "tel:+15551234567", Other: "tel:+15557654321",
			Setup: ms - 70_000, Answer: ms - 68_000, End: ms - 6_000, Requested: 90, Granted: 90, Used: 62, Peer: gwHost, RCInitial: 2001, RCFinal: 2001, CCRs: 3, Result: ResultCharged}},
		{&gw, Line{Src: SourceCHFGW, Kind: KindCall, Session: "s1", CallID: "c1", Dir: "orig", Setup: ms - 70_000, End: ms - 6_000,
			CHF: "http://10.10.50.63:8000", Resource: "ref1", RCInitial: 2001, RCFinal: 2001, CCRs: 3, Result: ResultCharged}},
		{&scscf, Line{Src: SourceSCSCF, Kind: KindCall, Session: "s2", CallID: "c2", Dir: "term", Sub: "tel:+15557654321", Other: "tel:+15551234567",
			Setup: ms - 50_000, End: ms - 50_000, Peer: "ocs.example", RCInitial: 4012, CCRs: 1, Result: ResultRefused, Reason: "credit limit reached"}},
		{&smsc, Line{Src: SourceSMSC, Kind: KindSMS, Session: "smsc;9", CallID: "m9", Dir: "mo", Sub: "tel:+15551234567", Other: "+15557654321",
			Setup: ms - 1_000, End: ms - 900, Requested: 1, Granted: 1, Used: 1, Peer: gwHost, RCInitial: 2001, CCRs: 1, Result: ResultCharged}},
	} {
		b, err := jsonLine(x.l)
		if err != nil {
			t.Fatal(err)
		}
		x.buf.Write(b)
	}
	ag.spools[SourceSCSCF] = scscf.String() + "garbage\n"
	ag.spools[SourceCHFGW] = gw.String()
	ag.spools[SourceSMSC] = smsc.String()
	s.Collect(ctx)
	if st := s.Status(); st.Stored != 4 || st.Bad != 1 || len(st.Errors) != 0 || st.LastRun == nil {
		t.Fatalf("status %+v", st)
	}
	if len(ag.taken) != 0 {
		t.Fatal("spools not acknowledged")
	}
	// The same lines again (an acknowledgement lost) change nothing.
	ag.spools[SourceCHFGW] = gw.String()
	s.Collect(ctx)

	p, err := s.List(ctx, Filter{}, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 3 || len(p.Records) != 3 {
		t.Fatalf("page %+v", p)
	}
	sms, refused, call := p.Records[0], p.Records[1], p.Records[2]
	if sms.Kind != KindSMS || sms.Mode != ModeCHF || sms.Units != "messages" {
		t.Fatalf("sms %+v", sms)
	}
	if refused.Mode != ModeOCS || refused.Result != ResultRefused || refused.RCInitial != 4012 || refused.Reason == "" {
		t.Fatalf("refused %+v", refused)
	}
	if call.Mode != ModeCHF || call.Resource != "ref1" || call.Used != 62 || call.DurationS == nil || *call.DurationS != 62 ||
		strings.Join(call.Sources, ",") != "chfgw,scscf" || call.AnsweredAt == nil || !call.StartedAt.Equal(time.UnixMilli(ms-70_000)) {
		t.Fatalf("call %+v", call)
	}
	for _, c := range []struct {
		f    Filter
		want int64
	}{
		{Filter{Subscriber: "7654321"}, 3},
		{Filter{Subscriber: "1234567", Kind: KindCall}, 2},
		{Filter{Mode: ModeOCS}, 1},
		{Filter{Result: ResultCharged}, 2},
		{Filter{From: now.Add(-55 * time.Second)}, 2},
		{Filter{To: now.Add(-55 * time.Second)}, 1},
		{Filter{Subscriber: "50%_"}, 0},
	} {
		p, err := s.List(ctx, c.f, 0, 10)
		if err != nil || p.Total != c.want {
			t.Errorf("filter %+v: %v %v", c.f, p.Total, err)
		}
	}
	if p, _ := s.List(ctx, Filter{}, 2, 2); len(p.Records) != 1 || p.Records[0].ID != call.ID {
		t.Fatal("paging")
	}
	var out bytes.Buffer
	n, err := s.ExportCSV(ctx, Filter{Kind: KindCall}, 100, &out)
	if err != nil || n != 2 {
		t.Fatalf("export %d %v", n, err)
	}
	rows, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(rows) != 3 || rows[0][0] != "id" || rows[2][22] != "ref1" {
		t.Fatalf("csv %q %v", rows, err)
	}

	// Retention.
	if err := s.SaveSettings(ctx, ChargingRecordSettings{RetentionDays: 0, MaxRecords: 1000}); err == nil {
		t.Fatal("0 days accepted")
	}
	old := Line{V: 1, Src: SourceSCSCF, Kind: KindCall, Session: "old", Setup: ms - 3*24*3600*1000, Result: ResultCharged}
	if err := s.Store(ctx, []Line{old}, ModeOCS, gwHost); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`,
		settingName, `{"retention_days":2,"max_records":1000}`); err != nil {
		t.Fatal(err)
	}
	if n := s.Prune(ctx); n != 1 {
		t.Fatalf("pruned %d", n)
	}
	if st, _ := s.Settings(ctx); st.RetentionDays != 2 {
		t.Fatalf("settings %+v", st)
	}
}

func jsonLine(l Line) ([]byte, error) {
	dir, _ := os.MkdirTemp("", "chrec")
	defer os.RemoveAll(dir)
	sp := &Spool{Path: filepath.Join(dir, "l")}
	if err := sp.Append(l); err != nil {
		return nil, err
	}
	return os.ReadFile(sp.Path)
}
