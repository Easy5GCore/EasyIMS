package chfgw

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/chargingrec"
	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// readRecords returns the spool's lines.
func readRecords(t *testing.T, dir string) []chargingrec.Line {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "records.jsonl"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []chargingrec.Line
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l chargingrec.Line
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("spool line %q: %v", sc.Text(), err)
		}
		if err := l.Validate(); err != nil {
			t.Fatalf("spool line %q: %v", sc.Text(), err)
		}
		out = append(out, l)
	}
	return out
}

func sessionFiles(t *testing.T, dir string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, "sessions", "*.json"))
	return m
}

// stopGateway ends a test gateway as a restart would (SIGTERM).
func stopGateway(t *testing.T, tg *testGateway) {
	t.Helper()
	tg.cancel()
	select {
	case err := <-tg.done:
		tg.done <- err // for the test's cleanup
	case <-time.After(5 * time.Second):
		t.Fatal("gateway did not stop")
	}
}

// A restart in the middle of a charged call: the session is saved before
// each answer, read back at start, and the next CCR-Update and the
// CCR-Termination reach the same CHF resource with the next sequence
// numbers. A retransmission of the last request before the restart gets
// the same answer, not a second charge. The call's record carries the
// whole session.
func TestRestartCarriesSessionsOn(t *testing.T) {
	dir := t.TempDir()
	withState := func(c *Config) { c.State.Dir, c.State.Records = dir, true }
	first := startGateway(t, withState)
	chfURL := first.g.cfg.CHF.APIRoots[0]
	sc, err := dial(t, first.g.DiameterAddr(), testSCSCF)
	if err != nil {
		t.Fatal(err)
	}
	sid := testSCSCF + ";1700000000;77"
	callExtra := []dia.AVP{dia.Group(dia.CodeServiceInformation,
		dia.Group(dia.CodeIMSInformation,
			dia.UTF8String(dia.CodeUserSessionID, "call-77@ue").V(dia.Vendor3GPP),
			dia.Enumerated(dia.CodeRoleOfNode, 0).V(dia.Vendor3GPP),
			dia.UTF8String(dia.CodeCalledPartyAddress, "tel:+15557654321").V(dia.Vendor3GPP)).V(dia.Vendor3GPP)).V(dia.Vendor3GPP)}
	cca := sc.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCInitial, num: 0, rsuTime: u32p(30), si: u32p(1000), noIMS: true, extra: callExtra}))
	if cca.ResultCode != dia.ResultSuccess {
		t.Fatalf("CCA-I %+v", cca)
	}
	upd := func(num, used uint32) *dia.Message {
		return imsCCR(ccrSpec{session: sid, typ: dia.CCUpdate, num: num, rsuTime: u32p(30), usuTime: u32p(used), si: u32p(1000)})
	}
	if cca = sc.send(t, upd(1, 25)); cca.ResultCode != dia.ResultSuccess {
		t.Fatalf("CCA-U %+v", cca)
	}
	if n := len(sessionFiles(t, dir)); n != 1 {
		t.Fatalf("%d session files", n)
	}
	ref := strings.TrimSuffix(strings.TrimPrefix(first.chf.last().Path, "/nchf-convergedcharging/v3/chargingdata/"), "/update")
	stopGateway(t, first)
	if n := len(sessionFiles(t, dir)); n != 1 {
		t.Fatalf("the session file went at shutdown (%d)", n)
	}

	// The same CHF answers the second gateway.
	second := startGateway(t, func(c *Config) { withState(c); c.CHF.APIRoots = []string{chfURL} })
	if second.g.restored != 1 || second.g.srv.store.count() != 1 {
		t.Fatalf("restored %d, open %d", second.g.restored, second.g.srv.store.count())
	}
	sc2, err := dial(t, second.g.DiameterAddr(), testSCSCF)
	if err != nil {
		t.Fatal(err)
	}
	updates := first.chf.count("/update")
	// The S-CSCF retransmits the update whose answer the restart lost.
	dup := upd(1, 25)
	dup.Flags |= dia.FlagRetransmitted
	if c := sc2.send(t, dup); c.ResultCode != dia.ResultSuccess || c.MSCC[0].CCTime != 30 || first.chf.count("/update") != updates {
		t.Fatalf("retransmission after restart: %+v, updates %d", c, first.chf.count("/update"))
	}
	// The next update goes to the same resource, sequence number 3.
	if cca = sc2.send(t, upd(2, 30)); cca.ResultCode != dia.ResultSuccess {
		t.Fatalf("CCA-U after restart %+v", cca)
	}
	last := first.chf.last()
	if last.Path != "/nchf-convergedcharging/v3/chargingdata/"+ref+"/update" || last.Body["invocationSequenceNumber"] != 3.0 {
		t.Fatalf("update after restart: %s seq %v", last.Path, last.Body["invocationSequenceNumber"])
	}
	cca = sc2.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCTermination, num: 3, usuTime: u32p(7), termCause: u32p(1)}))
	if cca.ResultCode != dia.ResultSuccess || !strings.HasSuffix(first.chf.last().Path, ref+"/release") {
		t.Fatalf("CCA-T %+v (%s)", cca, first.chf.last().Path)
	}
	if n := len(sessionFiles(t, dir)); n != 0 {
		t.Fatalf("%d session files after the release", n)
	}

	recs := readRecords(t, dir)
	if len(recs) != 1 {
		t.Fatalf("records %+v", recs)
	}
	r := recs[0]
	if r.Src != chargingrec.SourceCHFGW || r.Kind != chargingrec.KindCall || r.Session != sid || r.CallID != "call-77@ue" ||
		r.Dir != "orig" || r.Sub != "tel:+"+testMSISDN || r.Other != "tel:+15557654321" || r.Requested != 90 ||
		r.Granted != 90 || r.Used != 62 || r.RCInitial != 2001 || r.RCUpdate != 2001 || r.RCFinal != 2001 || r.CCRs != 4 ||
		r.Result != chargingrec.ResultCharged || r.CHF != chfURL || r.Resource != ref || r.Peer != second.g.cfg.Diameter.OriginHost ||
		r.Setup == 0 || r.End < r.Setup {
		t.Fatalf("record %+v", r)
	}
}

// A saved session idle beyond its limit is released on its CHF at start
// and recorded as released; a damaged file is removed.
func TestRestartReleasesOrphans(t *testing.T) {
	dir := t.TempDir()
	sd, err := newStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := newFakeCHF()
	srv := newSBIServer(f)
	t.Cleanup(srv.Close)
	f.set(func(f *fakeCHF) { f.anyRef = true })
	old := &session{id: "scscf;1;old", peer: testSCSCF, sub: subscriber{ID: "msisdn-" + testMSISDN}, token: "t1",
		apiRoot: srv.URL, rootSource: "static", resourceURI: srv.URL + "/nchf-convergedcharging/v3/chargingdata/refX",
		seq: 4, window: 60, usage: usage{Kind: chargingrec.KindCall, Context: testContext, Setup: 1, Dir: "orig", Used: 50, CCRs: 3, RCInitial: 2001}}
	old.touch(time.Now().Add(-time.Hour))
	if err := sd.save(old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sessions", "junk.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	tg := startGateway(t, func(c *Config) {
		c.State.Dir, c.State.Records = dir, true
		c.CHF.APIRoots = []string{srv.URL}
	})
	if tg.g.restored != 0 || tg.g.srv.store.count() != 0 {
		t.Fatalf("an orphan was restored")
	}
	deadline := time.Now().Add(3 * time.Second)
	for f.count("/refX/release") == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if f.count("/refX/release") != 1 {
		t.Fatal("the orphan was not released")
	}
	for _, r := range f.all() {
		if strings.HasSuffix(r.Path, "/refX/release") {
			if seq := r.Body["invocationSequenceNumber"]; seq != 5.0 || path(r.Body, "triggers", 0, "triggerType") != "FINAL" {
				t.Fatalf("release %v", r.Body)
			}
		}
	}
	for time.Now().Before(deadline) && len(readRecords(t, dir)) == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	recs := readRecords(t, dir)
	if len(recs) != 1 || recs[0].Result != chargingrec.ResultReleased || recs[0].Session != "scscf;1;old" ||
		recs[0].Used != 50 || recs[0].RCFinal != 2001 || recs[0].Resource != "refX" {
		t.Fatalf("records %+v", recs)
	}
	if n := len(sessionFiles(t, dir)); n != 0 {
		t.Fatalf("%d session files left", n)
	}
}

// Records for refused and unreachable setups and for SMS events.
func TestRecordsOfSetupsAndEvents(t *testing.T) {
	dir := t.TempDir()
	tg := startGateway(t, func(c *Config) { c.State.Dir, c.State.Records = dir, true })
	tg.chf.set(func(f *fakeCHF) { f.refuse["msisdn-15550000001"] = "QUOTA_LIMIT_REACHED" })
	sc, err := dial(t, tg.g.DiameterAddr(), testSCSCF)
	if err != nil {
		t.Fatal(err)
	}
	sc.send(t, imsCCR(ccrSpec{session: "s;refused", typ: dia.CCInitial, rsuTime: u32p(30), subType: dia.SubscriptionE164, subData: "15550000001"}))
	smsc, err := dial(t, tg.g.DiameterAddr(), testSMSC)
	if err != nil {
		t.Fatal(err)
	}
	smsc.send(t, smsCCR("smsc;1;9", 0, testMSISDN, 1))
	tg.chf.set(func(f *fakeCHF) { f.status = 503 })
	sc.send(t, imsCCR(ccrSpec{session: "s;down", typ: dia.CCInitial, rsuTime: u32p(30)}))

	recs := readRecords(t, dir)
	if len(recs) != 3 {
		t.Fatalf("records %+v", recs)
	}
	if r := recs[0]; r.Session != "s;refused" || r.Result != chargingrec.ResultRefused || r.RCInitial != 4012 || r.Sub != "tel:+15550000001" || r.Reason == "" {
		t.Fatalf("refused %+v", r)
	}
	if r := recs[1]; r.Kind != chargingrec.KindSMS || r.Dir != "mo" || r.Result != chargingrec.ResultCharged || r.Requested != 1 ||
		r.Granted != 1 || r.Used != 1 || r.RCInitial != 2001 || r.CHF == "" {
		t.Fatalf("sms %+v", r)
	}
	if r := recs[2]; r.Result != chargingrec.ResultUnreachable || r.RCInitial != int(dia.ResultTooBusy) {
		t.Fatalf("unreachable %+v", r)
	}
}

func TestStateConfig(t *testing.T) {
	c := testConfig()
	c.State.Records = true
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "state.records needs state.dir") {
		t.Fatalf("records without dir: %v", err)
	}
	c.State.Dir = "relative/dir"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "state.dir must be an absolute path") {
		t.Fatalf("relative dir: %v", err)
	}
	c.State.Dir = "/var/lib/easyims-chfgw"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

// A session that goes idle beyond its limit is released on its CHF,
// recorded as expired, and its file removed.
func TestExpiryReleasesOnCHF(t *testing.T) {
	dir := t.TempDir()
	tg := startGateway(t, func(c *Config) { c.State.Dir, c.State.Records = dir, true })
	sc, err := dial(t, tg.g.DiameterAddr(), testSCSCF)
	if err != nil {
		t.Fatal(err)
	}
	if c := sc.send(t, imsCCR(ccrSpec{session: "s;idle", typ: dia.CCInitial, rsuTime: u32p(30)})); c.ResultCode != dia.ResultSuccess {
		t.Fatalf("CCA-I %+v", c)
	}
	tg.g.expire(context.Background(), time.Now().Add(time.Hour))
	deadline := time.Now().Add(3 * time.Second)
	for len(readRecords(t, dir)) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if tg.chf.count("/release") != 1 {
		t.Fatal("the idle session was not released on the CHF")
	}
	recs := readRecords(t, dir)
	if len(recs) != 1 || recs[0].Result != chargingrec.ResultExpired || recs[0].RCFinal != 2001 || recs[0].Granted != 30 {
		t.Fatalf("records %+v", recs)
	}
	if n := len(sessionFiles(t, dir)); n != 0 {
		t.Fatalf("%d session files left", n)
	}
}
