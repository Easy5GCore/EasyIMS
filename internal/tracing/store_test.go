package tracing

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/tracing/wire"
)

// fakeAgent answers the journal with one line naming each dialog key it
// is told about; nothing else is used by these tests.
type fakeAgent struct{ line string }

func (fakeAgent) Siptrace(context.Context, string, string) (*agentapi.SiptraceResponse, error) {
	return &agentapi.SiptraceResponse{}, nil
}
func (fakeAgent) CaptureStart(context.Context, agentapi.CaptureStartRequest) (*agentapi.CaptureInfo, error) {
	return &agentapi.CaptureInfo{}, nil
}
func (fakeAgent) CaptureStop(context.Context, string) (*agentapi.CaptureInfo, error) {
	return &agentapi.CaptureInfo{}, nil
}
func (fakeAgent) Captures(context.Context) ([]agentapi.CaptureInfo, error) { return nil, nil }
func (fakeAgent) CapturePcap(context.Context, string, int) (io.ReadCloser, int, error) {
	return nil, 0, io.EOF
}
func (f fakeAgent) JournalRange(_ context.Context, unit string, since, _ time.Time, _ int) ([]agentapi.JournalEntry, error) {
	return []agentapi.JournalEntry{{TS: since.Add(time.Second), Unit: unit, Priority: 4, Message: f.line}}, nil
}
func (fakeAgent) Host(context.Context) (*agentapi.HostInfo, error) { return &agentapi.HostInfo{}, nil }

// TestStoreAndQuery runs against a MariaDB named by EASYIMS_TEST_DB
// (user:password@host:port/database): migrations, storing the capture
// fixtures, the call list, ladder, analysis, pcap export and pruning.
func TestStoreAndQuery(t *testing.T) {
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
	s := New(d, nil, fakeAgent{line: "cxdx_uar: User 001010000009999@ims.mnc001.mcc001.3gppnetwork.org unknown"}, nil, slog.New(slog.DiscardHandler))
	s.topo, s.topoAt = newTopology(fixtureSite()), time.Now().Add(time.Hour)
	if err := s.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	<-s.in // the cache-flush request
	for _, fx := range []string{"icscf_register_cx.pcap", "pcscf_register_invite.pcap"} {
		if err := s.store(ctx, fixtureRows(t, fx)); err != nil {
			t.Fatal(err)
		}
	}

	failed, err := s.Dialogs(ctx, ListQuery{Status: "failed", Kind: "registration"})
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) != 1 || failed[0].FinalStatus != 403 || !strings.Contains(failed[0].From, "001010000009999") {
		t.Fatalf("failed registrations: %+v", failed)
	}
	byNumber, err := s.Dialogs(ctx, ListQuery{Q: "+15550000005"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byNumber) != 1 || byNumber[0].Kind != "call" || byNumber[0].FinalStatus != 403 {
		t.Fatalf("search by number: %+v", byNumber)
	}
	stalled, err := s.Dialogs(ctx, ListQuery{Status: "incomplete"})
	if err != nil {
		t.Fatal(err)
	}
	regs := 0
	for _, st := range stalled {
		if st.Kind != "registration" || st.State == "challenged" {
			continue
		}
		regs++
		a, err := s.Analysis(ctx, st.ID)
		if err != nil {
			t.Fatal(err)
		}
		if a.Verdict != "incomplete" || a.FailedAt != RolePCSCF || !strings.Contains(a.Headline, "P-CSCF received the REGISTER and answered 100 Trying") {
			t.Errorf("stalled REGISTER: %s %s %q", a.Verdict, a.FailedAt, a.Headline)
		}
	}
	if regs != 2 {
		t.Errorf("the P-CSCF's stalled REGISTERs are not listed as incomplete: %d", regs)
	}

	f, err := s.Flow(ctx, failed[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, p := range f.Participants {
		labels = append(labels, p.Label)
	}
	related := 0
	for _, m := range f.Messages {
		if m.Related {
			related++
			if f.Participants[m.From].Label != "I-CSCF" && f.Participants[m.From].Label != "HSS" {
				t.Errorf("related %s drawn from %s", m.Label, f.Participants[m.From].Label)
			}
		}
	}
	if related != 2 || !strings.Contains(strings.Join(labels, ","), "I-CSCF,HSS") {
		t.Errorf("ladder columns %v, %d related Diameter messages", labels, related)
	}

	a, err := s.Analysis(ctx, failed[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Verdict != "failed" || a.FailedAt != "I-CSCF" || !strings.Contains(a.Headline, "403") ||
		!strings.Contains(strings.Join(a.Details, " "), "DIAMETER_ERROR_USER_UNKNOWN") || len(a.Logs) == 0 || !a.Logs[0].Match {
		t.Errorf("analysis %+v", a)
	}
	t.Logf("verdict: %s — %s", a.Headline, strings.Join(a.Details, " | "))

	// The MAA decodes with its vectors hidden.
	maa, err := s.Dialogs(ctx, ListQuery{Method: "MAR"})
	if err != nil || len(maa) != 1 {
		t.Fatalf("MAR sessions: %v %d", err, len(maa))
	}
	mf, err := s.Flow(ctx, maa[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	md, err := s.Message(ctx, mf.Messages[len(mf.Messages)-1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !md.Masked || md.SrcRole != RoleHSS || md.DstRole != RoleSCSCF || !strings.Contains(md.Raw, "Integrity-Key") {
		t.Errorf("MAA detail: masked=%v %s→%s", md.Masked, md.SrcRole, md.DstRole)
	}

	var buf bytes.Buffer
	if err := s.DialogPcap(ctx, failed[0].ID, &buf); err != nil {
		t.Fatal(err)
	}
	r, err := wire.NewPcapReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	frames := 0
	for {
		if _, err := r.Next(); err != nil {
			break
		}
		frames++
	}
	if frames != len(f.Messages) {
		t.Errorf("pcap has %d frames, ladder %d messages", frames, len(f.Messages))
	}

	// Retention: age out two messages, then everything of the oldest dialog.
	if _, err := d.ExecContext(ctx, `UPDATE trace_messages SET ts = ts - INTERVAL 40 DAY WHERE dialog_id = ?`, failed[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSettings(ctx, Settings{MaxMessages: 100000, MaxAgeHours: 720}); err != nil {
		t.Fatal(err)
	}
	s.prune(ctx)
	if _, err := s.Dialog(ctx, failed[0].ID); err != ErrNotFound {
		t.Errorf("aged-out dialog still present: %v", err)
	}
	if err := s.Clear(ctx); err != nil {
		t.Fatal(err)
	}

	// The HEP collector: every SIP message of the I-CSCF fixture arrives
	// twice (from the sending and the receiving CSCF, as with trace_mode 1).
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := s.setSession(ctx, Session{Active: true, Scope: "all", Sources: []string{"siptrace"}}); err != nil {
		t.Fatal(err)
	}
	go s.collect(cctx)
	go s.ingest(cctx)
	time.Sleep(200 * time.Millisecond)
	conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(CollectorAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	sent := 0
	for _, r := range fixtureRows(t, "icscf_register_cx.pcap") {
		if r.Proto != "sip" {
			continue
		}
		for _, id := range []uint32{102, 103} {
			h := &wire.HEP{IPProto: 17, Src: r.Src, Dst: r.Dst, TS: r.TS, ProtoType: wire.HEPProtoSIP, CaptureID: id, Payload: r.Payload}
			if _, err := conn.Write(wire.EncodeHEP3(h)); err != nil {
				t.Fatal(err)
			}
		}
		sent++
	}
	var n int
	for range 50 {
		time.Sleep(100 * time.Millisecond)
		_ = d.QueryRowContext(ctx, `SELECT COUNT(*) FROM trace_messages WHERE source = 'siptrace' AND node <> ''`).Scan(&n)
		if n >= sent {
			break
		}
	}
	if n != sent || s.duplicates.Load() < int64(sent) {
		t.Errorf("collector stored %d of %d messages, %d duplicates", n, sent, s.duplicates.Load())
	}
	cancel()
	if err := s.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.setSession(ctx, Session{})
}
