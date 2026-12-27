package chfgw

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// waitFor polls cond for up to two seconds.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// fakeFree5GC answers as free5GC's CHF 1.2.6 does (lab, 2026-12-13):
// subscribers only as imsi-; Create grants nothing; Update grants the
// requested totalVolume from a quota (FUI {} always, FUI TERMINATE on the
// last grant, an empty grant once the quota is gone); usage without a
// requestedUnit is 400 with no cause; time is never rated; only a usage
// block with an ONLINE_CHARGING container is rated at all; an Update or a
// Release finds its UE by the body's subscriberIdentifier (400 without);
// a session whose usage reaches what it was granted leaves the UE "debit
// only" (empty grants) until a recharge.
type fakeFree5GC struct {
	mu       sync.Mutex
	quota    map[string]int64 // imsi -> volume units left
	used     map[string]int64 // imsi -> volume units debited
	requests []fakeRequest
	refs     map[string]string // ref -> imsi
	granted  map[string]int64  // ref -> volume granted
	usedRef  map[string]int64  // ref -> volume reported used
	debit    map[string]bool   // imsi -> debit only
	next     int
}

func newFakeFree5GC() *fakeFree5GC {
	return &fakeFree5GC{quota: map[string]int64{}, used: map[string]int64{}, refs: map[string]string{},
		granted: map[string]int64{}, usedRef: map[string]int64{}, debit: map[string]bool{}}
}

func (f *fakeFree5GC) bad(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = io.WriteString(w, `{"status":400}`)
}

func (f *fakeFree5GC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, fakeRequest{Method: r.Method, Path: r.URL.Path, Body: body})
	const collection = "/nchf-convergedcharging/v3/chargingdata"
	rest, ok := strings.CutPrefix(r.URL.Path, collection)
	if !ok || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	muu, _ := body["multipleUnitUsage"].([]any)
	for _, x := range muu {
		u, _ := x.(map[string]any)
		if _, used := u["usedUnitContainer"]; used {
			if _, req := u["requestedUnit"]; !req {
				f.bad(w) // ValidateOnlineChargingRequestedUnit
				return
			}
		}
	}
	if rest == "" {
		sub, _ := body["subscriberIdentifier"].(string)
		if !strings.HasPrefix(sub, "imsi-") {
			f.bad(w)
			return
		}
		f.next++
		ref := fmt.Sprint(f.next)
		f.refs[ref] = strings.TrimPrefix(sub, "imsi-")
		w.Header().Set("Location", "http://"+r.Host+collection+"/"+ref)
		writeJSON(w, http.StatusCreated, map[string]any{"invocationTimeStamp": "2026-12-13T00:00:00Z", "invocationSequenceNumber": body["invocationSequenceNumber"]})
		return
	}
	ref := strings.Trim(strings.TrimSuffix(strings.TrimSuffix(rest, "/update"), "/release"), "/")
	imsi, ok := f.refs[ref]
	if !ok || body["subscriberIdentifier"] != "imsi-"+imsi {
		f.bad(w)
		return
	}
	// Debit what is reported used (volume only).
	for _, x := range muu {
		u, _ := x.(map[string]any)
		cs, _ := u["usedUnitContainer"].([]any)
		for _, c := range cs {
			cm, _ := c.(map[string]any)
			if v, ok := cm["totalVolume"].(float64); ok {
				f.quota[imsi] -= int64(v)
				f.used[imsi] += int64(v)
				f.usedRef[ref] += int64(v)
			}
		}
	}
	if strings.HasSuffix(rest, "/release") {
		if f.granted[ref] > 0 && f.usedRef[ref] >= f.granted[ref] {
			f.debit[imsi] = true
		}
		delete(f.refs, ref)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var mui []any
	for _, x := range muu {
		u, _ := x.(map[string]any)
		online := false
		cs, _ := u["usedUnitContainer"].([]any)
		for _, c := range cs {
			cm, _ := c.(map[string]any)
			online = online || cm["quotaManagementIndicator"] == "ONLINE_CHARGING"
		}
		if !online {
			continue // "Credit Control are not required for rating group"
		}
		info := map[string]any{"ratingGroup": u["ratingGroup"], "grantedUnit": map[string]any{}, "finalUnitIndication": map[string]any{}}
		req, _ := u["requestedUnit"].(map[string]any)
		if v, ok := req["totalVolume"].(float64); ok && v > 0 && f.quota[imsi] > 0 && !f.debit[imsi] {
			info["grantedUnit"] = map[string]any{"totalVolume": v}
			f.granted[ref] += int64(v)
			if f.quota[imsi] <= int64(v) {
				info["finalUnitIndication"] = map[string]any{"finalUnitAction": "TERMINATE"}
			}
		}
		mui = append(mui, info)
	}
	writeJSON(w, http.StatusOK, map[string]any{"multipleUnitInformation": mui})
}

func (f *fakeFree5GC) bodies(suffix string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, r := range f.requests {
		if strings.HasSuffix(r.Path, suffix) && len(r.Body) > 0 { // not the health probe
			out = append(out, r.Body)
		}
	}
	return out
}

// fakeHSS is pyHSS's MSISDN lookup.
func fakeHSS(t *testing.T, numbers map[string]string) (*httptest.Server, *int) {
	calls := new(int)
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*calls++
		mu.Unlock()
		msisdn, ok := strings.CutPrefix(r.URL.Path, "/ims_subscriber/ims_subscriber_msisdn/")
		imsi, known := numbers[msisdn]
		if !ok || !known {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"result":"Failed"}`)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ims_subscriber_id": 1, "msisdn": msisdn, "imsi": imsi})
	}))
	t.Cleanup(srv.Close)
	return srv, calls
}

const testIMSI = "001010000000001"

// free5GC's settings, as EasyIMS's free5gc dialect sets them.
func free5gcDialect(f5 *httptest.Server, hss *httptest.Server) func(*Config) {
	return func(c *Config) {
		c.CHF.APIRoots = []string{f5.URL}
		c.CHF.SubscriberID = "imsi"
		c.CHF.IMSILookup = hss.URL
		c.CHF.UnitsAsVolume = true
		c.CHF.GrantByUpdate = true
		c.CHF.RequestedUnitAlways = true
		c.CHF.EmptyGrant = "refused"
		c.CHF.EventAsSession = true
		c.CHF.EventExtraUnits = 1
	}
}

// A call charged by free5GC's CHF through the dialect: the IMSI from the
// HSS, seconds as volume, the grant from an Update after the Create, usage
// reported with an empty requestedUnit, the last grant ending the call and
// the next call refused for credit.
func TestFree5GCCall(t *testing.T) {
	f5 := newFakeFree5GC()
	f5.quota[testIMSI] = 50
	f5srv := newSBIServer(f5)
	t.Cleanup(f5srv.Close)
	hss, lookups := fakeHSS(t, map[string]string{testMSISDN: testIMSI})
	tg := startGateway(t, free5gcDialect(f5srv, hss))
	sc, err := dial(t, tg.g.DiameterAddr(), testSCSCF)
	if err != nil {
		t.Fatal(err)
	}
	sid := testSCSCF + ";1;f5"
	cca := sc.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCInitial, rsuTime: u32p(30), si: u32p(1000)}))
	if cca.ResultCode != dia.ResultSuccess || len(cca.MSCC) != 1 || cca.MSCC[0].CCTime != 30 || cca.MSCC[0].FUIAction != -1 {
		t.Fatalf("CCA-I %+v", cca)
	}
	creates := f5.bodies("/chargingdata")
	if len(creates) != 1 || creates[0]["subscriberIdentifier"] != "imsi-"+testIMSI ||
		path(creates[0], "multipleUnitUsage", 0, "requestedUnit", "totalVolume") != 30.0 ||
		path(creates[0], "multipleUnitUsage", 0, "requestedUnit", "time") != nil {
		t.Fatalf("Create %+v", creates)
	}
	if ups := f5.bodies("/update"); len(ups) != 1 || ups[0]["invocationSequenceNumber"] != 2.0 ||
		path(ups[0], "multipleUnitUsage", 0, "usedUnitContainer", 0, "totalVolume") != 0.0 {
		t.Fatalf("grant Update %+v", ups)
	}
	// 30 used, 30 more asked: 20 left, so the grant is the last (FUI TERMINATE).
	cca = sc.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCUpdate, num: 1, rsuTime: u32p(30), usuTime: u32p(30), si: u32p(1000)}))
	if cca.ResultCode != dia.ResultSuccess || cca.MSCC[0].CCTime != 30 || cca.MSCC[0].FUIAction != int64(dia.FinalUnitTerminate) {
		t.Fatalf("CCA-U %+v", cca)
	}
	cca = sc.send(t, imsCCR(ccrSpec{session: sid, typ: dia.CCTermination, num: 2, usuTime: u32p(30), termCause: u32p(1)}))
	if cca.ResultCode != dia.ResultSuccess {
		t.Fatalf("CCA-T %+v", cca)
	}
	rel := f5.bodies("/release")
	if len(rel) != 1 || path(rel[0], "multipleUnitUsage", 0, "requestedUnit") == nil ||
		path(rel[0], "multipleUnitUsage", 0, "usedUnitContainer", 0, "totalVolume") != 30.0 {
		t.Fatalf("Release %+v", rel)
	}
	if f5.used[testIMSI] != 60 || f5.quota[testIMSI] != -10 {
		t.Fatalf("debited %d, left %d", f5.used[testIMSI], f5.quota[testIMSI])
	}
	// Out of quota: the next call's grant is empty, which is 4012.
	cca = sc.send(t, imsCCR(ccrSpec{session: sid + "b", typ: dia.CCInitial, rsuTime: u32p(30), si: u32p(1000)}))
	if cca.ResultCode != dia.ResultCreditLimitReached {
		t.Fatalf("CCA-I without quota %+v", cca)
	}
	if *lookups != 1 {
		t.Fatalf("%d HSS lookups (the IMSI is cached)", *lookups)
	}
	// A number the HSS doesn't know is nobody to charge.
	cca = sc.send(t, imsCCR(ccrSpec{session: sid + "c", typ: dia.CCInitial, rsuTime: u32p(30), subType: dia.SubscriptionE164, subData: "15550000999"}))
	if cca.ResultCode != dia.ResultUserUnknown {
		t.Fatalf("unknown number %+v", cca)
	}
}

// An SMS through free5GC's CHF: a short session (Create, Update granting
// the message as one volume unit, Release reporting it used), answered
// with the message granted, and debited.
func TestFree5GCSMS(t *testing.T) {
	f5 := newFakeFree5GC()
	f5.quota[testIMSI] = 2
	f5srv := newSBIServer(f5)
	t.Cleanup(f5srv.Close)
	hss, _ := fakeHSS(t, map[string]string{testMSISDN: testIMSI})
	dir := t.TempDir()
	dialect := free5gcDialect(f5srv, hss)
	tg := startGateway(t, func(c *Config) { dialect(c); c.State.Dir, c.State.Records = dir, true })
	sms, err := dial(t, tg.g.DiameterAddr(), testSMSC)
	if err != nil {
		t.Fatal(err)
	}
	cca := sms.send(t, smsCCR(testSMSC+";1;s1", 0, testMSISDN, 1))
	if cca.ResultCode != dia.ResultSuccess || len(cca.MSCC) != 1 || cca.MSCC[0].CCUnits != 1 {
		t.Fatalf("SMS CCA %+v", cca)
	}
	if c, u, r := len(f5.bodies("/chargingdata")), len(f5.bodies("/update")), len(f5.bodies("/release")); c != 1 || u != 1 || r != 1 {
		t.Fatalf("create %d update %d release %d", c, u, r)
	}
	if create := f5.bodies("/chargingdata")[0]; create["oneTimeEvent"] != nil {
		t.Fatalf("an event as a session is no oneTimeEvent: %+v", create)
	}
	if ups := f5.bodies("/update"); path(ups[0], "multipleUnitUsage", 0, "requestedUnit", "totalVolume") != 2.0 {
		t.Fatalf("the SMS reserves a spare unit: %+v", ups[0])
	}
	if f5.used[testIMSI] != 1 || f5.debit[testIMSI] {
		t.Fatalf("debited %d, debit only %v", f5.used[testIMSI], f5.debit[testIMSI])
	}
	if recs := readRecords(t, dir); len(recs) != 1 || recs[0].Resource != "1" || recs[0].Result != "charged" || recs[0].Used != 1 {
		t.Fatalf("SMS record %+v", recs)
	}
	// The spare unit keeps free5GC granting: a second SMS is charged too.
	if cca = sms.send(t, smsCCR(testSMSC+";1;s2", 0, testMSISDN, 1)); cca.ResultCode != dia.ResultSuccess || cca.MSCC[0].CCUnits != 1 {
		t.Fatalf("second SMS %+v", cca)
	}
	// The quota is gone: the next SMS is refused for credit.
	cca = sms.send(t, smsCCR(testSMSC+";1;s3", 0, testMSISDN, 1))
	if cca.ResultCode != dia.ResultCreditLimitReached {
		t.Fatalf("SMS without quota %+v", cca)
	}
	// The refused session's resource is released, and free5GC took it.
	waitFor(t, func() bool { return len(f5.bodies("/release")) == 3 })
	if rel := f5.bodies("/release")[2]; rel["subscriberIdentifier"] != "imsi-"+testIMSI || rel["invocationSequenceNumber"] != 3.0 {
		t.Fatalf("orphan Release %+v", rel)
	}
	waitFor(t, func() bool { f5.mu.Lock(); defer f5.mu.Unlock(); return len(f5.refs) == 0 })
}

// An HSS that can't be reached is a charging system that can't be
// reached: 3002, and the failure policy decides.
func TestIMSILookupUnreachable(t *testing.T) {
	f5srv := newSBIServer(newFakeFree5GC())
	t.Cleanup(f5srv.Close)
	hss, _ := fakeHSS(t, nil)
	hss.Close()
	tg := startGateway(t, free5gcDialect(f5srv, hss))
	sc, err := dial(t, tg.g.DiameterAddr(), testSCSCF)
	if err != nil {
		t.Fatal(err)
	}
	cca := sc.send(t, imsCCR(ccrSpec{session: testSCSCF + ";1;u", typ: dia.CCInitial, rsuTime: u32p(30)}))
	if cca.ResultCode != dia.ResultUnableToDeliver {
		t.Fatalf("CCA-I %+v", cca)
	}
}

// The quirks one by one, on the mapping.
func TestFree5GCMapping(t *testing.T) {
	cfg := testConfig()
	cfg.CHF.UnitsAsVolume, cfg.CHF.RequestedUnitAlways = true, true
	cr := &creditRequest{RequestType: dia.CCUpdate, MSCC: []mscc{{USU: []units{{Time: u32p(12)}}}}}
	r := buildChargingRequest(cfg, cr, subscriber{ID: "imsi-1"}, requestOptions{Seq: 2})
	mu := r.MultipleUnitUsage[0]
	if mu.RequestedUnit == nil || !mu.RequestedUnit.empty() || *mu.UsedUnitContainer[0].TotalVolume != 12 || mu.UsedUnitContainer[0].Time != nil {
		t.Fatalf("usage %+v", mu)
	}
	// An empty Final-Unit-Indication is no final grant.
	ini := &creditRequest{RequestType: dia.CCInitial, MSCC: []mscc{{RSU: &units{Time: u32p(30)}}}}
	res := chfResult{Op: "update", Status: 200, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"grantedUnit":{"totalVolume":30},"finalUnitIndication":{}}]}`)}
	a := mapResultWith(ini, res, mapOptions{unitsAsVolume: true})
	if a.ResultCode != dia.ResultSuccess {
		t.Fatalf("answer %+v", a)
	}
	kids, _ := a.MSCC[0].Grouped()
	if _, fui := dia.Find(kids, dia.CodeFinalUnitIndication, 0); fui {
		t.Fatal("an FUI without an action was passed on")
	}
	gsu, _ := dia.Find(kids, dia.CodeGrantedServiceUnit, 0)
	g, _ := gsu.Grouped()
	if t30, ok := dia.Find(g, dia.CodeCCTime, 0); !ok {
		t.Fatalf("no CC-Time in %+v", g)
	} else if v, _ := t30.Unsigned32(); v != 30 {
		t.Fatalf("CC-Time %d", v)
	}
	// Without the quirk an empty grant is granted as asked.
	empty := chfResult{Op: "update", Status: 200, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"grantedUnit":{}}]}`)}
	if a := mapResult(ini, empty); a.ResultCode != dia.ResultSuccess {
		t.Fatalf("standard empty grant %+v", a)
	}
	if a := mapResultWith(ini, empty, mapOptions{refuseEmpty: true}); a.ResultCode != dia.ResultCreditLimitReached {
		t.Fatalf("free5gc empty grant %+v", a)
	}
}

// free5GC's NRF registers the CHF with its whole apiRoot as apiPrefix.
func TestAbsoluteAPIPrefix(t *testing.T) {
	p := nfProfile{IPv4Addresses: []string{"10.10.50.63"}}
	s := nfService{Scheme: "http", APIPrefix: "http://10.10.50.63:8000", IPEndPoints: []ipEndPoint{{IPv4Address: "10.10.50.63", Port: 8000}}}
	if got := serviceRoot(p, s); got != "http://10.10.50.63:8000" {
		t.Fatalf("root %q", got)
	}
	s.APIPrefix = "/prefix"
	if got := serviceRoot(p, s); got != "http://10.10.50.63:8000/prefix" {
		t.Fatalf("root %q", got)
	}
}
