package coreimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/subscribers"
)

const testKey = "00112233445566778899AABBCCDDEEFF" // a made-up K the leak test looks for
const testOPc = "FFEEDDCCBBAA99887766554433221100"

type fakeCore struct {
	items       []corelink.SubscriberItem
	imsDNN      string
	keyCalls    []int
	accessCalls []int
	missing     map[string]bool
	keysErr     error
	keysErrAt   int // the Nth keys call fails (1-based; 0: none)
	accessErr   error
}

func (f *fakeCore) AllSubscribers(context.Context) ([]corelink.SubscriberItem, error) {
	return f.items, nil
}
func (f *fakeCore) Manifest(context.Context) (*corelink.CoreInfo, error) {
	m := &corelink.CoreInfo{}
	if f.imsDNN != "" {
		m.DNNs = append(m.DNNs, struct {
			Name    string `json:"name"`
			Purpose string `json:"purpose"`
		}{f.imsDNN, "ims"})
	}
	return m, nil
}
func (f *fakeCore) Keys(_ context.Context, imsis []string) (*corelink.KeysResult, error) {
	f.keyCalls = append(f.keyCalls, len(imsis))
	if f.keysErr != nil && (f.keysErrAt == 0 || f.keysErrAt == len(f.keyCalls)) {
		return nil, f.keysErr
	}
	r := &corelink.KeysResult{}
	for _, i := range imsis {
		if f.missing[i] {
			r.Missing = append(r.Missing, i)
			continue
		}
		r.Items = append(r.Items, corelink.KeyItem{IMSI: i, K: testKey, OPc: testOPc, AMF: "8000"})
	}
	return r, nil
}
func (f *fakeCore) IMSAccess(_ context.Context, imsis []string) (*corelink.IMSAccessResult, error) {
	f.accessCalls = append(f.accessCalls, len(imsis))
	if f.accessErr != nil {
		return nil, f.accessErr
	}
	return &corelink.IMSAccessResult{Added: len(imsis), RestartRequired: true}, nil
}

type fakeHSS struct {
	mu        sync.Mutex
	subs      map[string]*subscribers.Subscriber
	created   []subscribers.Input
	over      []subscribers.OverwriteInput
	createErr map[string]error
	overErr   map[string]error
}

func newHSS(have ...*subscribers.Subscriber) *fakeHSS {
	h := &fakeHSS{subs: map[string]*subscribers.Subscriber{}, createErr: map[string]error{}, overErr: map[string]error{}}
	for _, s := range have {
		h.subs[s.IMSI] = s
	}
	return h
}
func (h *fakeHSS) Get(_ context.Context, imsi string) (*subscribers.Subscriber, error) {
	if s, ok := h.subs[imsi]; ok {
		return s, nil
	}
	return nil, subscribers.ErrNotFound
}
func (h *fakeHSS) Find(_ context.Context, id string) (*subscribers.Subscriber, error) {
	for _, s := range h.subs {
		if s.IMSI == id || s.MSISDN == id {
			return s, nil
		}
	}
	return nil, subscribers.ErrNotFound
}
func (h *fakeHSS) List(context.Context, string, int, int) (*subscribers.Page, error) {
	return &subscribers.Page{Total: len(h.subs)}, nil
}
func (h *fakeHSS) Create(_ context.Context, in subscribers.Input) (*subscribers.Subscriber, error) {
	if err := h.createErr[in.IMSI]; err != nil {
		return nil, err
	}
	h.created = append(h.created, in)
	s := &subscribers.Subscriber{IMSI: in.IMSI, MSISDN: in.MSISDN}
	h.subs[in.IMSI] = s
	return s, nil
}
func (h *fakeHSS) Overwrite(_ context.Context, in subscribers.OverwriteInput) (*subscribers.Subscriber, []string, error) {
	if err := h.overErr[in.IMSI]; err != nil {
		return nil, nil, err
	}
	h.over = append(h.over, in)
	return h.subs[in.IMSI], []string{"keys"}, nil
}

type memSync struct{ m map[string]string }

func (s *memSync) Digests(context.Context, string) (map[string]string, error) { return s.m, nil }
func (s *memSync) Put(_ context.Context, _, imsi, digest, _ string) error {
	s.m[imsi] = digest
	return nil
}

type hookLog struct{ created, over []string }

func (h *hookLog) Created(_ context.Context, imsi, _ string)     { h.created = append(h.created, imsi) }
func (h *hookLog) Overwritten(_ context.Context, imsi, _ string) { h.over = append(h.over, imsi) }

func imsi(n int) string { return fmt.Sprintf("00101%010d", n) }

func item(n int, msisdn string, dnns ...string) corelink.SubscriberItem {
	it := corelink.SubscriberItem{IMSI: imsi(n), KeyType: "opc", Digest: fmt.Sprintf("hm1:%d", n), DNNs: dnns}
	if msisdn != "" {
		it.MSISDN = []string{msisdn}
	}
	return it
}

func rig(items []corelink.SubscriberItem, have ...*subscribers.Subscriber) (*Runner, *fakeCore, *fakeHSS, *memSync, *hookLog) {
	c := &fakeCore{items: items, imsDNN: "ims"}
	h := newHSS(have...)
	s := &memSync{m: map[string]string{}}
	hk := &hookLog{}
	return &Runner{Core: c, HSS: h, Sync: s, Hooks: hk}, c, h, s, hk
}

func TestClassify(t *testing.T) {
	none := func(string) string { return "" }
	f := facts{imsDNN: "ims", holderOf: none}
	cases := []struct {
		name   string
		it     corelink.SubscriberItem
		f      facts
		status string
		reason string
	}{
		{"new", item(1, "15550001", "ims"), f, StatusNew, ""},
		{"no msisdn", item(2, ""), f, StatusNotEligible, ReasonNoMSISDN},
		{"blank msisdn", func() corelink.SubscriberItem { i := item(3, ""); i.MSISDN = []string{" "}; return i }(), f, StatusNotEligible, ReasonNoMSISDN},
		{"msisdn too long", item(4, "123456789012345"), f, StatusNotEligible, ReasonBadMSISDN},
		{"no keys", func() corelink.SubscriberItem { i := item(5, "1555"); i.KeyType = "unknown"; return i }(), f, StatusNotEligible, ReasonNoKeys},
		{"bad imsi", corelink.SubscriberItem{IMSI: "123", MSISDN: []string{"1555"}, KeyType: "opc"}, f, StatusNotEligible, ReasonBadIMSI},
		{"existing", item(6, "1555"), facts{imsDNN: "ims", exists: true, holderOf: none}, StatusExisting, ""},
		{"conflict", item(7, "1555"), facts{imsDNN: "ims", holderOf: func(string) string { return imsi(99) }}, StatusConflict, ReasonMSISDNInUse},
		{"own number is no conflict", item(8, "1555"), facts{imsDNN: "ims", exists: true, holderOf: func(string) string { return imsi(8) }}, StatusExisting, ""},
		{"plus is stripped", item(9, "+1555"), f, StatusNew, ""},
	}
	for _, c := range cases {
		e := classify(c.it, c.f)
		if e.Status != c.status || e.Reason != c.reason {
			t.Errorf("%s: %s/%s, want %s/%s", c.name, e.Status, e.Reason, c.status, c.reason)
		}
	}
	if e := classify(item(1, "1555", "internet"), f); !e.NeedsIMSAccess {
		t.Error("a subscriber without the ims DNN needs IMS access")
	}
	if e := classify(item(1, "1555", "IMS"), f); e.NeedsIMSAccess {
		t.Error("the DNN match ignores case")
	}
	if e := classify(item(2, "", "internet"), f); e.NeedsIMSAccess {
		t.Error("a subscriber that is not an IMS subscriber is not given IMS access")
	}
	same := classify(item(6, "1555"), facts{imsDNN: "ims", exists: true, holderOf: none, stored: "hm1:6"})
	diff := classify(item(6, "1555"), facts{imsDNN: "ims", exists: true, holderOf: none, stored: "hm1:other"})
	if same.ChangedOnCore || !diff.ChangedOnCore {
		t.Errorf("changed on core: same=%v diff=%v", same.ChangedOnCore, diff.ChangedOnCore)
	}
}

func TestPreviewCountsAndSkip(t *testing.T) {
	items := []corelink.SubscriberItem{item(1, "1001", "ims"), item(2, "1002", "ims"), item(3, ""), item(4, "1004", "internet")}
	r, _, _, _, _ := rig(items,
		&subscribers.Subscriber{IMSI: imsi(1), MSISDN: "1001"},
		&subscribers.Subscriber{IMSI: imsi(50), MSISDN: "1050"}) // only in EasyIMS
	pv, err := Build(context.Background(), r.Core, r.HSS, r.Sync, "lnk", true)
	if err != nil {
		t.Fatal(err)
	}
	c := pv.CoreCounts
	if c.Core != 4 || c.New != 2 || c.Existing != 1 || c.NotEligible != 1 || c.NoMSISDN != 1 || c.NeedsIMSAccess != 1 || c.OnlyInEasyIMS != 1 || c.ChangedOnCore != 1 {
		t.Errorf("counts %+v", c)
	}
	for _, e := range pv.Entries {
		if e.IMSI == imsi(3) && (e.Status != StatusNotEligible || e.Reason != ReasonNoMSISDN) {
			t.Errorf("the subscriber without a number: %+v", e)
		}
	}
}

func run(t *testing.T, r *Runner, req Request) (*ImportResult, error) {
	t.Helper()
	pl, err := r.Prepare(context.Background(), req)
	if err != nil {
		return nil, err
	}
	if req.IMSAccess {
		r.GrantAccess(context.Background(), pl, func(string) {})
	}
	err = r.Write(context.Background(), pl, func(int, int) {})
	return pl.Result, err
}

func TestImportSkipsExistingAndCreatesNew(t *testing.T) {
	items := []corelink.SubscriberItem{item(1, "1001", "ims"), item(2, "1002", "ims"), item(3, "")}
	r, c, h, s, hk := rig(items, &subscribers.Subscriber{IMSI: imsi(1), MSISDN: "1001"})
	res, err := run(t, r, Request{LinkID: "lnk", KeysScope: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Created != 1 || res.Overwritten != 0 || res.Skipped != 2 || res.Failed != 0 {
		t.Errorf("result %+v", res)
	}
	if len(h.created) != 1 || h.created[0].IMSI != imsi(2) || len(h.over) != 0 {
		t.Errorf("writes: %+v %+v", h.created, h.over)
	}
	if len(hk.created) != 1 || s.m[imsi(2)] != "hm1:2" {
		t.Errorf("hook/sync: %v %v", hk.created, s.m)
	}
	if len(c.keyCalls) != 1 || c.keyCalls[0] != 1 {
		t.Errorf("keys fetched for %v: only the new subscriber's keys are asked for", c.keyCalls)
	}
	// The no-MSISDN subscriber is reported, with the reason.
	found := false
	for _, row := range res.Rows {
		if row.IMSI == imsi(3) && row.Action == ActionSkipped && row.Reason == ReasonNoMSISDN {
			found = true
		}
	}
	if !found {
		t.Errorf("rows: %+v", res.Rows)
	}
}

func TestForceOverwrite(t *testing.T) {
	items := []corelink.SubscriberItem{item(1, "1001", "ims"), item(2, "1002", "ims")}
	r, c, h, s, hk := rig(items, &subscribers.Subscriber{IMSI: imsi(1), MSISDN: "1000"}, &subscribers.Subscriber{IMSI: imsi(2), MSISDN: "1002"})
	if _, err := r.Prepare(context.Background(), Request{Overwrite: true, KeysScope: true}); !errors.Is(err, ErrNeedIMSIs) {
		t.Errorf("an overwrite without a list: %v", err)
	}
	res, err := run(t, r, Request{LinkID: "lnk", Overwrite: true, IMSIs: []string{imsi(1)}, KeysScope: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Overwritten != 1 || res.Created != 0 || len(h.over) != 1 || h.over[0].IMSI != imsi(1) || h.over[0].MSISDN != "1001" {
		t.Errorf("result %+v writes %+v", res, h.over)
	}
	if len(hk.over) != 1 || s.m[imsi(1)] == "" || s.m[imsi(2)] != "" {
		t.Errorf("only the chosen subscriber is touched: %v %v", hk.over, s.m)
	}
	if len(c.keyCalls) != 1 || c.keyCalls[0] != 1 {
		t.Errorf("key calls %v", c.keyCalls)
	}
}

func TestOverwriteConflictFails(t *testing.T) {
	items := []corelink.SubscriberItem{item(1, "1001", "ims")}
	r, _, h, _, _ := rig(items, &subscribers.Subscriber{IMSI: imsi(1), MSISDN: "1000"}, &subscribers.Subscriber{IMSI: imsi(2), MSISDN: "1001"})
	res, err := run(t, r, Request{LinkID: "lnk", Overwrite: true, IMSIs: []string{imsi(1)}, KeysScope: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 1 || res.Overwritten != 0 || len(h.over) != 0 || !strings.Contains(res.Rows[0].Reason, imsi(2)) {
		t.Errorf("a number held by another subscriber fails the row, naming the holder: %+v", res)
	}
}

func TestKeysPagedPast100(t *testing.T) {
	var items []corelink.SubscriberItem
	for i := 1; i <= 250; i++ {
		items = append(items, item(i, fmt.Sprintf("%d", 2000+i), "ims"))
	}
	r, c, h, _, _ := rig(items)
	res, err := run(t, r, Request{LinkID: "lnk", KeysScope: true})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(c.keyCalls) != "[100 100 50]" {
		t.Errorf("key calls %v", c.keyCalls)
	}
	if res.Created != 250 || len(h.created) != 250 {
		t.Errorf("created %d", res.Created)
	}
}

func TestIMSAccessBatches(t *testing.T) {
	var items []corelink.SubscriberItem
	for i := 1; i <= 1200; i++ {
		items = append(items, item(i, fmt.Sprintf("%d", 3000+i), "internet"))
	}
	r, c, _, _, _ := rig(items)
	res, err := run(t, r, Request{LinkID: "lnk", KeysScope: true, IMSAccess: true})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(c.accessCalls) != "[500 500 200]" || res.IMSAccessAdded != 1200 || !res.RestartNeeded {
		t.Errorf("access calls %v result %+v", c.accessCalls, res)
	}
	r2, c2, _, _, _ := rig(items[:3])
	if _, err := run(t, r2, Request{LinkID: "lnk", KeysScope: true}); err != nil || len(c2.accessCalls) != 0 {
		t.Errorf("without the option the core is not touched: %v %v", err, c2.accessCalls)
	}
}

func TestKeysScopeOff(t *testing.T) {
	r, c, h, _, _ := rig([]corelink.SubscriberItem{item(1, "1001", "ims")})
	if _, err := run(t, r, Request{LinkID: "lnk", KeysScope: false}); !errors.Is(err, ErrKeysScope) {
		t.Errorf("scope off: %v", err)
	}
	if len(c.keyCalls) != 0 || len(h.created) != 0 {
		t.Error("nothing is fetched or written without the scope")
	}
	// The preview still works.
	if _, err := Build(context.Background(), r.Core, r.HSS, r.Sync, "lnk", false); err != nil {
		t.Error(err)
	}
	// The core refusing the scope mid-way (the link changed) stops the import.
	c.keysErr = &corelink.Error{Status: 403, Code: "link.scope_missing", Detail: "x"}
	if _, err := run(t, r, Request{LinkID: "lnk", KeysScope: true}); !errors.Is(err, ErrKeysScope) {
		t.Errorf("core says scope missing: %v", err)
	}
}

func TestPartialFailures(t *testing.T) {
	var items []corelink.SubscriberItem
	for i := 1; i <= 230; i++ {
		items = append(items, item(i, fmt.Sprintf("%d", 4000+i), "ims"))
	}
	r, c, h, _, _ := rig(items)
	c.missing = map[string]bool{imsi(5): true}                        // removed on the core meanwhile
	h.createErr[imsi(7)] = errors.New("HSS: duplicate ICCID")         // one write fails
	h.createErr[imsi(8)] = fmt.Errorf("x: %w", subscribers.ErrExists) // created by someone else meanwhile
	c.keysErr, c.keysErrAt = errors.New("connection reset"), 2        // the second batch fails
	res, err := run(t, r, Request{LinkID: "lnk", KeysScope: true})
	if err != nil {
		t.Fatal(err)
	}
	// 230 = 100 + 100 (fails) + 30: 100 - 1 missing - 1 failed - 1 exists = 97, + 30 = 127 created.
	if res.Created != 127 || res.Failed != 102 || res.Skipped != 1 {
		t.Errorf("created %d failed %d skipped %d", res.Created, res.Failed, res.Skipped)
	}
	reasons := map[string]string{}
	for _, row := range res.Rows {
		if row.Action == ActionFailed {
			reasons[row.IMSI] = row.Reason
		}
	}
	if !strings.Contains(reasons[imsi(5)], "removed on the core") || !strings.Contains(reasons[imsi(7)], "duplicate ICCID") ||
		!strings.Contains(reasons[imsi(150)], "connection reset") {
		t.Errorf("reasons: %v / %v / %v", reasons[imsi(5)], reasons[imsi(7)], reasons[imsi(150)])
	}
}

func TestRevokedTokenStops(t *testing.T) {
	r, c, _, _, _ := rig([]corelink.SubscriberItem{item(1, "1001", "ims")})
	c.keysErr = &corelink.Error{Status: 401, Code: "link.token_revoked"}
	if _, err := run(t, r, Request{LinkID: "lnk", KeysScope: true}); corelink.Code(err) != "link.token_revoked" {
		t.Errorf("revoked: %v", err)
	}
}

func TestOnlyChosenIMSIsAndUnknown(t *testing.T) {
	items := []corelink.SubscriberItem{item(1, "1001", "ims"), item(2, "1002", "ims"), item(3, "1003", "ims")}
	r, _, h, _, _ := rig(items)
	res, err := run(t, r, Request{LinkID: "lnk", KeysScope: true, IMSIs: []string{imsi(2), imsi(77)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.created) != 1 || h.created[0].IMSI != imsi(2) || res.Failed != 1 {
		t.Errorf("created %+v result %+v", h.created, res)
	}
}

func TestOneImportAtATime(t *testing.T) {
	var g Gate
	release, err := g.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Acquire(); !errors.Is(err, ErrRunning) {
		t.Errorf("second import: %v", err)
	}
	release()
	if rel, err := g.Acquire(); err != nil {
		t.Error(err)
	} else {
		rel()
	}
}

// Keys travel API to API: they must not appear in the results, the rows, the
// errors or the preview (what the job, the audit entry and the API answers
// are made of).
func TestNoKeysInResults(t *testing.T) {
	items := []corelink.SubscriberItem{item(1, "1001", "ims"), item(2, "1002", "ims"), item(3, "1003", "ims")}
	r, _, h, _, _ := rig(items, &subscribers.Subscriber{IMSI: imsi(3), MSISDN: "1003"})
	h.createErr[imsi(2)] = errors.New("HSS: rejected")
	pv, _ := Build(context.Background(), r.Core, r.HSS, r.Sync, "lnk", true)
	res, err := run(t, r, Request{LinkID: "lnk", KeysScope: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.created) != 1 || h.created[0].Ki != testKey {
		t.Fatalf("the HSS did get the keys: %+v", h.created)
	}
	for _, v := range []any{pv, res} {
		b, _ := json.Marshal(v)
		if strings.Contains(strings.ToUpper(string(b)), testKey) || strings.Contains(strings.ToUpper(string(b)), testOPc) {
			t.Errorf("a key is in %s", b)
		}
	}
}
