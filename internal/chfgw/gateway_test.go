package chfgw

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type testGateway struct {
	g      *Gateway
	chf    *fakeCHF
	logs   *syncBuffer
	cancel context.CancelFunc
	done   chan error
}

func startGateway(t *testing.T, mutate func(*Config)) *testGateway {
	t.Helper()
	f := newFakeCHF()
	chfSrv := newSBIServer(f)
	t.Cleanup(chfSrv.Close)
	cfg := testConfig()
	cfg.Diameter.Listen = "127.0.0.1:0"
	cfg.HTTP.Listen = "127.0.0.1:0"
	cfg.Notify.Listen = "127.0.0.1:0"
	cfg.Diameter.AllowedPeers = []string{testSCSCF, strings.ToUpper(testSMSC)}
	cfg.CHF.APIRoots = []string{chfSrv.URL}
	cfg.CHF.Timeout = Duration(500 * time.Millisecond)
	cfg.CHF.TotalBudget = Duration(time.Second)
	if mutate != nil {
		mutate(cfg)
	}
	logs := &syncBuffer{}
	g, err := New(cfg, slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Listen(); err != nil {
		t.Fatal(err)
	}
	cfg.Notify.URI = "http://" + g.NotifyAddr().String()
	ctx, cancel := context.WithCancel(context.Background())
	tg := &testGateway{g: g, chf: f, logs: logs, cancel: cancel, done: make(chan error, 1)}
	go func() { tg.done <- g.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-tg.done:
		case <-time.After(5 * time.Second):
			t.Error("gateway did not stop")
		}
	})
	return tg
}

// diaClient is a Diameter peer like the S-CSCF's cdp: it sends CCRs and
// answers RAR/ASR.
type diaClient struct {
	p        *dia.Peer
	received chan *dia.Message
	answer   uint32
}

func dial(t *testing.T, addr net.Addr, originHost string) (*diaClient, error) {
	t.Helper()
	conn, err := net.Dial("tcp", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	c := &diaClient{received: make(chan *dia.Message, 8), answer: dia.ResultSuccess}
	id := dia.Identity{
		OriginHost: originHost, OriginRealm: testRealm, ProductName: "test peer",
		SupportedVendors: []uint32{dia.Vendor3GPP},
		VendorApps:       []dia.VendorApp{{VendorID: dia.Vendor3GPP, AuthAppID: dia.AppCreditControl}},
	}
	handler := dia.HandlerFunc(func(ctx context.Context, p *dia.Peer, req *dia.Message) *dia.Message {
		c.received <- req
		return p.Answer(req, c.answer, dia.Unsigned32(dia.CodeAuthApplicationID, dia.AppCreditControl))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	p, err := dia.Connect(ctx, conn, id, dia.PeerOptions{Handler: handler, Watchdog: -1})
	if err != nil {
		return nil, err
	}
	c.p = p
	go func() { _ = p.Run(context.Background()) }()
	t.Cleanup(func() { _ = p.Close() })
	return c, nil
}

func (c *diaClient) send(t *testing.T, m *dia.Message) roCCA {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	a, err := c.p.Request(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	return readCCA(t, a)
}

func getJSON(t *testing.T, url string) (int, map[string]any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &m)
	return resp.StatusCode, m
}

func notify(t *testing.T, uri, typ string) int {
	t.Helper()
	resp, err := http.Post(uri, "application/json", strings.NewReader(`{"notificationType":"`+typ+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestGatewayEndToEnd(t *testing.T) {
	tg := startGateway(t, nil)
	addr := tg.g.DiameterAddr()

	// An unknown peer is refused with DIAMETER_UNKNOWN_PEER.
	_, err := dial(t, addr, "rogue.example.org")
	var ce *dia.CapabilitiesError
	if !errors.As(err, &ce) || ce.ResultCode != dia.ResultUnknownPeer {
		t.Fatalf("rogue peer: %v", err)
	}

	sc, err := dial(t, addr, testSCSCF)
	if err != nil {
		t.Fatal(err)
	}
	r := sc.p.Remote()
	if r.OriginHost != tg.g.cfg.Diameter.OriginHost || !r.Supports(dia.AppCreditControl) ||
		len(r.VendorApps) != 1 || r.VendorApps[0] != (dia.VendorApp{VendorID: dia.Vendor3GPP, AuthAppID: dia.AppCreditControl}) ||
		len(r.SupportedVendors) != 1 || len(r.HostIPAddresses) != 1 || r.HostIPAddresses[0].String() != "127.0.0.1" {
		t.Fatalf("CEA capabilities: %+v", r)
	}

	// CCR-Initial: Create, CC-Time granted.
	sid := testSCSCF + ";1700000000;1"
	ccrI := imsCCR(ccrSpec{session: sid, typ: dia.CCInitial, num: 0, rsuTime: u32p(30), si: u32p(1000)})
	cca := sc.send(t, ccrI)
	if cca.ResultCode != dia.ResultSuccess || cca.ReqType != dia.CCInitial || cca.ReqNum != 0 || len(cca.MSCC) != 1 ||
		cca.MSCC[0].CCTime != 30 || cca.MSCC[0].ResultCode != dia.ResultSuccess || cca.MSCC[0].Validity != 600 ||
		cca.MSCC[0].ServiceID == nil || *cca.MSCC[0].ServiceID != 1000 || cca.MSCC[0].RatingGroup != nil || cca.ErrorBit {
		t.Fatalf("CCA-I %+v", cca)
	}
	if tg.chf.count("/chargingdata") != 1 || len(tg.chf.notifyURIs) != 1 {
		t.Fatalf("creates %d, notifyUris %v", tg.chf.count("/chargingdata"), tg.chf.notifyURIs)
	}
	notifyURI := tg.chf.notifyURIs[0]
	if nf := path(tg.chf.last().Body, "nfConsumerIdentification", "nodeFunctionality"); nf != "IMS_Node" {
		t.Fatalf("IMS nodeFunctionality %v", nf)
	}

	// A retransmission is answered from the cache, not charged again.
	dup := imsCCR(ccrSpec{session: sid, typ: dia.CCInitial, num: 0, rsuTime: u32p(30), si: u32p(1000)})
	dup.Flags |= dia.FlagRetransmitted
	if c := sc.send(t, dup); c.ResultCode != dia.ResultSuccess || c.MSCC[0].CCTime != 30 || tg.chf.count("/chargingdata") != 1 {
		t.Fatalf("retransmission: %+v, creates %d", c, tg.chf.count("/chargingdata"))
	}

	// CCR-Update.
	cca = sc.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCUpdate, num: 1, rsuTime: u32p(30), usuTime: u32p(30), si: u32p(1000)}))
	if cca.ResultCode != dia.ResultSuccess || cca.MSCC[0].CCTime != 30 || tg.chf.count("/update") != 1 {
		t.Fatalf("CCA-U %+v", cca)
	}
	if seq := tg.chf.last().Body["invocationSequenceNumber"]; seq != 2.0 {
		t.Fatalf("update sequence number %v", seq)
	}

	// REAUTHORIZATION from the CHF becomes a RAR to the S-CSCF, and the
	// next update carries FORCED_REAUTHORISATION.
	if code := notify(t, notifyURI, "REAUTHORIZATION"); code != http.StatusNoContent {
		t.Fatalf("notify answered %d", code)
	}
	select {
	case rar := <-sc.received:
		rt, _ := rar.Find(dia.CodeReAuthRequestType, 0)
		dh, _ := rar.Find(dia.CodeDestinationHost, 0)
		if rar.Code != dia.CmdReAuth || rar.AppID != dia.AppCreditControl || rar.SessionID() != sid || dh.String() != testSCSCF || len(rt.Data) != 4 {
			t.Fatalf("RAR %v", rar)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no RAR")
	}
	sc.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCUpdate, num: 2, rsuTime: u32p(30), usuTime: u32p(4)}))
	if trig := path(tg.chf.last().Body, "multipleUnitUsage", 0, "usedUnitContainer", 0, "triggers", 0, "triggerType"); trig != "FORCED_REAUTHORISATION" {
		t.Fatalf("trigger after RAR = %v", trig)
	}

	// CCR-Termination: Release, session gone.
	cca = sc.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCTermination, num: 3, usuTime: u32p(12), termCause: u32p(1)}))
	if cca.ResultCode != dia.ResultSuccess || tg.chf.count("/release") != 1 || len(cca.MSCC) != 0 {
		t.Fatalf("CCA-T %+v", cca)
	}
	if tg.g.srv.store.count() != 0 {
		t.Fatal("session kept after termination")
	}
	if c := sc.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCUpdate, num: 4, rsuTime: u32p(30)})); c.ResultCode != dia.ResultUnknownSessionID {
		t.Fatalf("update after termination: %d", c.ResultCode)
	}
	if code := notify(t, notifyURI, "REAUTHORIZATION"); code != http.StatusNotFound {
		t.Fatalf("notify for a closed session answered %d", code)
	}

	// IEC from the SMSC (its Origin-Host matches case-insensitively).
	smsc, err := dial(t, addr, testSMSC)
	if err != nil {
		t.Fatal(err)
	}
	cca = smsc.send(t, smsCCR("smsc;1;1", 0, testMSISDN, 1))
	if cca.ResultCode != dia.ResultSuccess || cca.ReqType != dia.CCEvent || len(cca.MSCC) != 1 || cca.MSCC[0].CCUnits != 1 {
		t.Fatalf("IEC CCA %+v", cca)
	}
	ev := tg.chf.last().Body
	if ev["oneTimeEvent"] != true || ev["oneTimeEventType"] != "IEC" || ev["notifyUri"] != nil ||
		path(ev, "nfConsumerIdentification", "nodeFunctionality") != "SMSF" ||
		path(ev, "multipleUnitUsage", 0, "usedUnitContainer", 0, "serviceSpecificUnits") != 1.0 {
		t.Fatalf("event request %v", ev)
	}

	// Refusals.
	tg.chf.set(func(f *fakeCHF) {
		f.refuse["msisdn-15550000001"] = "QUOTA_LIMIT_REACHED"
		f.refuse["msisdn-15550000002"] = "USER_UNKNOWN"
		f.refuse["msisdn-15550000003"] = "CHARGING_FAILED"
		f.refuse["msisdn-15550000004"] = "END_USER_REQUEST_DENIED"
	})
	for msisdn, want := range map[string]uint32{"15550000001": 4012, "15550000002": 5030, "15550000003": 5031, "15550000004": 4010} {
		c := sc.send(t, imsCCR(ccrSpec{session: "refuse;" + msisdn, typ: dia.CCInitial, rsuTime: u32p(30), subType: dia.SubscriptionE164, subData: msisdn}))
		if c.ResultCode != want {
			t.Errorf("%s: %d, want %d", msisdn, c.ResultCode, want)
		}
	}
	if tg.g.srv.store.count() != 0 {
		t.Fatal("refused sessions kept")
	}
	before := tg.chf.count("/chargingdata")
	c := sc.send(t, imsCCR(ccrSpec{session: "sip;1", typ: dia.CCInitial, rsuTime: u32p(30), subType: dia.SubscriptionSIPURI, subData: "sip:alice@ims.example.org"}))
	if c.ResultCode != dia.ResultUserUnknown || tg.chf.count("/chargingdata") != before {
		t.Fatalf("SIP URI subscriber: %d (CHF asked: %v)", c.ResultCode, tg.chf.count("/chargingdata") != before)
	}

	// ABORT_CHARGING becomes an ASR.
	sid2 := testSCSCF + ";1700000000;2"
	sc.send(t, imsCCR(ccrSpec{session: sid2, typ: dia.CCInitial, rsuTime: u32p(30)}))
	tg.chf.mu.Lock()
	abortURI := tg.chf.notifyURIs[len(tg.chf.notifyURIs)-1]
	tg.chf.mu.Unlock()
	if code := notify(t, abortURI, "ABORT_CHARGING"); code != http.StatusNoContent {
		t.Fatalf("abort answered %d", code)
	}
	select {
	case asr := <-sc.received:
		if asr.Code != dia.CmdAbortSession || asr.SessionID() != sid2 {
			t.Fatalf("ASR %v", asr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no ASR")
	}
	sc.answer = dia.ResultUnknownSessionID
	if code := notify(t, abortURI, "ABORT_CHARGING"); code != http.StatusNotFound {
		t.Fatalf("abort for a session the S-CSCF lost answered %d", code)
	}
	<-sc.received
	if tg.g.srv.store.count() != 0 {
		t.Fatal("session kept after the S-CSCF said 5002")
	}

	// Commands and applications the gateway does not serve.
	str := sc.p.NewRequest(dia.CmdSessionTermination, dia.AppCreditControl, true, "x;1")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if a, err := sc.p.Request(ctx, str); err != nil || mustResult(a) != dia.ResultCommandUnsupported || a.Flags&dia.FlagError == 0 {
		t.Fatalf("STR: %v %v", a, err)
	}
	other := sc.p.NewRequest(dia.CmdCreditControl, 16777238, true, "x;2")
	if a, err := sc.p.Request(ctx, other); err != nil || mustResult(a) != dia.ResultApplicationUnsupported {
		t.Fatalf("Gx CCR: %v %v", a, err)
	}
	bad := imsCCR(ccrSpec{session: "bad;1", typ: dia.CCInitial, rsuTime: u32p(30)})
	bad.AVPs = removeAVP(bad.AVPs, dia.CodeServiceContextID)
	if c := sc.send(t, bad); c.ResultCode != dia.ResultMissingAVP {
		t.Fatalf("missing Service-Context-Id: %d", c.ResultCode)
	}

	// The CHF fails: 3002 with the E bit, within the budget.
	tg.chf.set(func(f *fakeCHF) { f.status = http.StatusInternalServerError })
	start := time.Now()
	c = sc.send(t, imsCCR(ccrSpec{session: "down;1", typ: dia.CCInitial, rsuTime: u32p(30)}))
	if c.ResultCode != dia.ResultUnableToDeliver || !c.ErrorBit || time.Since(start) > 1500*time.Millisecond {
		t.Fatalf("CHF down: %+v after %s", c, time.Since(start))
	}
	tg.chf.set(func(f *fakeCHF) { f.status = 0 })

	// Status, health and metrics.
	base := "http://" + tg.g.HTTPAddr().String()
	if code, _ := getJSON(t, base+"/healthz"); code != http.StatusOK {
		t.Fatalf("healthz %d", code)
	}
	code, st := getJSON(t, base+"/v1/status")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if _, err := time.Parse(time.RFC3339, st["started"].(string)); err != nil {
		t.Fatalf("started: %v", err)
	}
	checks := map[string][2]any{
		"listen":         {path(st, "diameter", "listen"), tg.g.DiameterAddr().String()},
		"peers":          {len(path(st, "diameter", "peers").([]any)), 2},
		"api root":       {path(st, "chf", "api_roots", 0, "uri"), tg.g.cfg.CHF.APIRoots[0]},
		"source":         {path(st, "chf", "api_roots", 0, "source"), "static"},
		"nrf":            {path(st, "chf", "nrf", "enabled"), false},
		"oauth":          {path(st, "chf", "oauth2", "enabled"), false},
		"active":         {path(st, "sessions", "active"), 0.0},      // sid2 was dropped when the S-CSCF answered 5002
		"initial":        {path(st, "counters", "ccr_initial"), 9.0}, // retransmissions are not counted again
		"update":         {path(st, "counters", "ccr_update"), 3.0},
		"termination":    {path(st, "counters", "ccr_termination"), 1.0},
		"event":          {path(st, "counters", "ccr_event"), 1.0},
		"refused 4012":   {path(st, "counters", "refused", "4012"), 1.0},
		"refused 5002":   {path(st, "counters", "refused", "5002"), 1.0},
		"refused 5030":   {path(st, "counters", "refused", "5030"), 2.0},
		"unreachable":    {path(st, "counters", "unreachable"), 1.0},
		"peer watchdog":  {path(st, "diameter", "peers", 0, "last_watchdog"), nil},
		"last_error nil": {path(st, "chf", "oauth2", "last_error"), nil},
	}
	for name, v := range checks {
		if v[0] != v[1] {
			t.Errorf("status %s = %#v, want %#v", name, v[0], v[1])
		}
	}
	for _, k := range []string{"up", "last_ok", "last_error", "last_error_at", "latency_ms"} {
		if _, ok := path(st, "chf", "api_roots", 0).(map[string]any)[k]; !ok {
			t.Errorf("api_roots[0].%s missing", k)
		}
	}
	resp, err := http.Get(base + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, want := range []string{
		`easyims_chfgw_ccr_total{request_type="initial",result_code="2001"}`,
		`easyims_chfgw_ccr_total{request_type="initial",result_code="4012"} 1`,
		`easyims_chfgw_unreachable_total{request_type="initial"} 1`,
		`easyims_chfgw_nchf_requests_total{operation="create",api_root="` + tg.g.cfg.CHF.APIRoots[0] + `",outcome="201"}`,
		`easyims_chfgw_notifications_total{type="reauthorization",result="ok"} 1`,
		`easyims_chfgw_diameter_peers_connected{origin_host="` + testSCSCF + `"} 1`,
		`easyims_chfgw_sessions_active 0`,
		`easyims_chfgw_chf_up{api_root=`,
		`easyims_chfgw_build_info{version=`,
		`# TYPE easyims_chfgw_nchf_request_duration_seconds_sum untyped`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("metrics lack %s", want)
		}
	}

	// INFO logs show subscribers by their last four digits only.
	logs := tg.logs.String()
	if strings.Contains(logs, testMSISDN) || !strings.Contains(logs, "msisdn-…4567") {
		t.Fatalf("subscriber not masked in logs:\n%s", logs)
	}

	// Shutdown says goodbye with a DPR.
	tg.cancel()
	select {
	case <-sc.p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("peer not disconnected at shutdown")
	}
	if err := <-tg.done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
	tg.done <- nil // for the cleanup
}

// TestGatewaySigScaleDialect runs voice and SMS against a fake that
// behaves as the lab measured SigScale CHF 1.0.9: context from
// nodeFunctionality, event units only as requestedUnit.serviceSpecificUnit
// (201 + Location), grants without validityTime.
func TestGatewaySigScaleDialect(t *testing.T) {
	sigscale := func(f *fakeCHF) { f.sigscale, f.singularUnit = true, true }
	tg := startGateway(t, func(c *Config) { c.CHF.EventUnits, c.CHF.LegacyUnitNames = "requested", true })
	tg.chf.set(sigscale)
	sc, err := dial(t, tg.g.DiameterAddr(), testSCSCF)
	if err != nil {
		t.Fatal(err)
	}
	sid := "voice;1"
	if c := sc.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCInitial, rsuTime: u32p(60)})); c.ResultCode != dia.ResultSuccess ||
		c.MSCC[0].CCTime != 60 || c.MSCC[0].Validity != 0 {
		t.Fatalf("voice CCA-I %+v", c)
	}
	if c := sc.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCUpdate, num: 1, rsuTime: u32p(60), usuTime: u32p(60)})); c.ResultCode != dia.ResultSuccess {
		t.Fatalf("voice CCA-U %+v", c)
	}
	if c := sc.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCTermination, num: 2, usuTime: u32p(20)})); c.ResultCode != dia.ResultSuccess {
		t.Fatalf("voice CCA-T %+v", c)
	}

	smsc, err := dial(t, tg.g.DiameterAddr(), testSMSC)
	if err != nil {
		t.Fatal(err)
	}
	c := smsc.send(t, smsCCR("sms;1", 0, testMSISDN, 1))
	if c.ResultCode != dia.ResultSuccess || len(c.MSCC) != 1 || c.MSCC[0].CCUnits != 1 {
		t.Fatalf("SMS CCA %+v", c)
	}
	ev := tg.chf.last().Body
	if path(ev, "nfConsumerIdentification", "nodeFunctionality") != "SMSF" ||
		path(ev, "multipleUnitUsage", 0, "requestedUnit", "serviceSpecificUnit") != 1.0 {
		t.Fatalf("SMS request %v", ev)
	}

	// The standard placement is what SigScale refuses (400 -> 5031); this
	// is why chf.event_units exists.
	std := startGateway(t, func(c *Config) { c.CHF.LegacyUnitNames = true })
	std.chf.set(sigscale)
	smsc2, err := dial(t, std.g.DiameterAddr(), testSMSC)
	if err != nil {
		t.Fatal(err)
	}
	if c := smsc2.send(t, smsCCR("sms;2", 0, testMSISDN, 1)); c.ResultCode != dia.ResultRatingFailed {
		t.Fatalf("standard event units against SigScale: %d, want 5031", c.ResultCode)
	}
}

func TestGatewaySessionLimit(t *testing.T) {
	tg := startGateway(t, func(c *Config) { c.Sessions.Max = 1 })
	sc, err := dial(t, tg.g.DiameterAddr(), testSCSCF)
	if err != nil {
		t.Fatal(err)
	}
	if c := sc.send(t, imsCCR(ccrSpec{session: "a;1", typ: dia.CCInitial, rsuTime: u32p(30)})); c.ResultCode != dia.ResultSuccess {
		t.Fatalf("first session: %d", c.ResultCode)
	}
	if c := sc.send(t, imsCCR(ccrSpec{session: "b;1", typ: dia.CCInitial, rsuTime: u32p(30)})); c.ResultCode != dia.ResultTooBusy {
		t.Fatalf("second session: %d, want 3004", c.ResultCode)
	}
	if c := sc.send(t, imsCCR(ccrSpec{session: "a;1", typ: dia.CCInitial, num: 5, rsuTime: u32p(30)})); c.ResultCode != dia.ResultUnableToComply {
		t.Fatalf("second Initial on an open session: %d, want 5012", c.ResultCode)
	}
}

func TestGatewayReleasesResourceOfRefusedInitial(t *testing.T) {
	// A 201 whose rating group says QUOTA_LIMIT_REACHED: the call is
	// refused and the resource the CHF opened is released.
	h := &mui403{}
	srv := newSBIServer(h)
	defer srv.Close()
	tg := startGateway(t, func(c *Config) { c.CHF.APIRoots = []string{srv.URL} })
	sc, err := dial(t, tg.g.DiameterAddr(), testSCSCF)
	if err != nil {
		t.Fatal(err)
	}
	if c := sc.send(t, imsCCR(ccrSpec{session: "q;1", typ: dia.CCInitial, rsuTime: u32p(30)})); c.ResultCode != dia.ResultCreditLimitReached ||
		len(c.MSCC) != 1 || c.MSCC[0].ResultCode != dia.ResultCreditLimitReached {
		t.Fatalf("refused group: %+v", c)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !h.released() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !h.released() {
		t.Fatal("the unused resource was not released")
	}
}

// mui403 creates a resource but refuses its rating group.
type mui403 struct {
	mu  sync.Mutex
	rel bool
}

func (h *mui403) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/release") {
		h.mu.Lock()
		h.rel = true
		h.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Location", "/nchf-convergedcharging/v3/chargingdata/x1")
	writeJSON(w, http.StatusCreated, map[string]any{"multipleUnitInformation": []any{map[string]any{"ratingGroup": 0, "resultCode": "QUOTA_LIMIT_REACHED"}}})
}

func (h *mui403) released() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rel
}

func TestSessionExpiry(t *testing.T) {
	st := newSessionStore(10, 30*time.Second)
	now := time.Now()
	a, _ := st.create("a", testSCSCF, now)
	b, _ := st.create("b", testSCSCF, now)
	b.window = 60 // a 60 s grant: kept for 2*60+60 s
	if got := st.expire(now.Add(29 * time.Second)); len(got) != 0 {
		t.Fatal("expired too early")
	}
	got := st.expire(now.Add(31 * time.Second))
	if len(got) != 1 || got[0] != a || st.count() != 1 {
		t.Fatalf("expired %v", got)
	}
	if got := st.expire(now.Add(179 * time.Second)); len(got) != 0 {
		t.Fatal("a session inside its grant window expired")
	}
	if got := st.expire(now.Add(181 * time.Second)); len(got) != 1 || got[0] != b {
		t.Fatal("the long session did not expire")
	}
	if st.byNotifyToken(b.token) != nil {
		t.Fatal("token index kept")
	}
}

func TestReplayCache(t *testing.T) {
	st := newSessionStore(10, time.Minute)
	k := replayKey("s", 1)
	if a, dup := st.beginReplay(k, nil); a != nil || dup {
		t.Fatal("first copy reported as a duplicate")
	}
	// A concurrent copy waits for the first one's answer.
	got := make(chan *answer)
	go func() {
		a, _ := st.beginReplay(k, nil)
		got <- a
	}()
	time.Sleep(20 * time.Millisecond)
	st.finishReplay(k, &answer{ResultCode: 4012}, time.Now())
	if a := <-got; a == nil || a.ResultCode != 4012 {
		t.Fatalf("waiting copy got %v", a)
	}
	// "Unreachable" is not cached.
	k2 := replayKey("s", 2)
	st.beginReplay(k2, nil)
	st.finishReplay(k2, nil, time.Now())
	if a, dup := st.beginReplay(k2, nil); a != nil || dup {
		t.Fatal("an unreachable answer was replayed")
	}
	// Old entries go.
	st.expire(time.Now().Add(2 * replayTTL))
	if a, dup := st.beginReplay(k, nil); a != nil || dup {
		t.Fatal("old replay entry kept")
	}
}

func mustResult(m *dia.Message) uint32 {
	rc, _ := m.ResultCode()
	return rc
}

func removeAVP(avps []dia.AVP, code uint32) []dia.AVP {
	var out []dia.AVP
	for _, a := range avps {
		if !(a.Code == code && a.VendorID == 0) {
			out = append(out, a)
		}
	}
	return out
}
