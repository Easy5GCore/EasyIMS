package subscribers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func p[T any](v T) *T { return &v }

// fixture is a made-up subscriber (no real data; no key material).
func fixture() *SubscriberDetail {
	d := &SubscriberDetail{
		AUC: AUCRecord{AucID: 7, IMSI: p("001010000000001"), ICCID: p("8988211000000000001"), AMF: "8000", SQN: p(int64(1200)),
			Algo: p("3"), BatchName: nil},
		Subscriber: SubscriberRecord{SubscriberID: 9, IMSI: p("001010000000001"), Enabled: p(true), AucID: 7, DefaultAPN: 1,
			APNList: "1", MSISDN: p("15550001"), UEAMBRDL: p(int64(999999)), UEAMBRUL: p(int64(999999)), NAM: p(int64(0)),
			RoamingEnabled: p(true), SubscribedRAUTAUTimer: p(int64(300))},
		IMS: &IMSRecord{IMSSubscriberID: 11, MSISDN: p("15550001"), MSISDNList: p("15550001,15550002"), IMSI: p("001010000000001"),
			IFCPath: p(defaultIFC), ShTemplatePath: p(defaultShTemplate)},
	}
	d.summarize()
	return d
}

func allRefs() refs {
	return refs{
		apns:  map[int]bool{1: true, 2: true, 3: true},
		rules: map[int]bool{4: true, 5: true},
		ifc:   map[string]bool{defaultIFC: true, "pyhss/other_ifc.xml": true},
		sh:    map[string]bool{defaultShTemplate: true},
	}
}

func TestSummarize(t *testing.T) {
	d := fixture()
	if d.IMSI != "001010000000001" || d.MSISDN != "15550001" || !d.Enabled || d.Registered {
		t.Fatalf("summary: %+v", d)
	}
	if !reflect.DeepEqual(d.ExtraMSISDNs, []string{"15550002"}) {
		t.Fatalf("extras: %v", d.ExtraMSISDNs)
	}
	d.Subscriber.Enabled = nil // pyHSS treats NULL as enabled
	d.IMS.SCSCF = p("sip:scscf.ims.example:6060")
	d.summarize()
	if !d.Enabled || !d.Registered {
		t.Fatalf("summary: %+v", d)
	}
}

func TestResolve(t *testing.T) {
	d := fixture()
	d.Subscriber.DefaultAPN, d.Subscriber.APNList = 2, "1,2,9"
	d.Subscriber.RoamingRuleList = p("5,8")
	d.resolve([]APNInfo{{APNID: 1, APN: "internet"}, {APNID: 2, APN: "ims"}},
		[]RoamingRuleInfo{{RoamingRuleID: 4}, {RoamingRuleID: 5}})
	var names []string
	for _, a := range d.APNs {
		names = append(names, a.APN)
	}
	if !reflect.DeepEqual(names, []string{"ims", "internet"}) || !reflect.DeepEqual(d.MissingAPNs, []int{9}) {
		t.Fatalf("apns %v missing %v", names, d.MissingAPNs)
	}
	if len(d.RoamingRules) != 1 || d.RoamingRules[0].RoamingRuleID != 5 {
		t.Fatalf("rules %+v", d.RoamingRules)
	}
}

func TestPlanUpdateNoChange(t *testing.T) {
	d := fixture()
	steps, fields, err := planUpdate(d, Update{
		MSISDN: p("+15550001"), ExtraMSISDNs: &[]string{"15550002"}, Enabled: p(true), AMF: p("8000"), SQN: p(int64(1200)),
		BatchName: p(""), DefaultAPN: p(1), APNList: &[]int{1}, NAM: p(0), RoamingRules: &[]int{}, IFCPath: p(defaultIFC),
		XCAPProfile: p("  "),
	}, allRefs())
	if err != nil || len(steps) != 0 || len(fields) != 0 {
		t.Fatalf("steps %+v fields %v err %v", steps, fields, err)
	}
}

func TestPlanUpdateMSISDN(t *testing.T) {
	d := fixture()
	steps, fields, err := planUpdate(d, Update{MSISDN: p("15550009")}, allRefs())
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 2 || steps[0].record != "ims_subscriber" || steps[0].path != "/ims_subscriber/11" ||
		steps[1].record != "subscriber" || steps[1].path != "/subscriber/9" {
		t.Fatalf("steps %+v", steps)
	}
	if !reflect.DeepEqual(steps[0].set, map[string]any{"msisdn": "15550009", "msisdn_list": "15550009,15550002"}) ||
		!reflect.DeepEqual(steps[0].undo, map[string]any{"msisdn": "15550001", "msisdn_list": "15550001,15550002"}) {
		t.Fatalf("ims step %+v", steps[0])
	}
	if !reflect.DeepEqual(steps[1].set, map[string]any{"msisdn": "15550009"}) {
		t.Fatalf("subscriber step %+v", steps[1])
	}
	if !reflect.DeepEqual(fields, []string{"ims_subscriber.msisdn", "ims_subscriber.msisdn_list", "subscriber.msisdn"}) {
		t.Fatalf("fields %v", fields)
	}

	// Only the extra numbers: just the IMS list changes.
	steps, _, err = planUpdate(d, Update{ExtraMSISDNs: &[]string{"15550003", "15550001", "15550003"}}, allRefs())
	if err != nil || len(steps) != 1 || !reflect.DeepEqual(steps[0].set, map[string]any{"msisdn_list": "15550001,15550003"}) {
		t.Fatalf("steps %+v err %v", steps, err)
	}

	for _, bad := range []string{"", "123456789012345", "12ab"} {
		if _, _, err := planUpdate(d, Update{MSISDN: p(bad)}, allRefs()); !errors.Is(err, ErrInvalid) {
			t.Errorf("MSISDN %q: %v", bad, err)
		}
	}
}

func TestPlanUpdateSIM(t *testing.T) {
	d := fixture()
	steps, fields, err := planUpdate(d, Update{ICCID: p(""), AMF: p("9001"), SQN: p(int64(0)), ESIM: p(true),
		LPA: p(" LPA:1$smdp.example.com$MATCHING-ID "), Algo: p("4"), Misc1: p("rack 3")}, allRefs())
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].record != "auc" || steps[0].path != "/auc/7" {
		t.Fatalf("steps %+v", steps)
	}
	want := map[string]any{"iccid": nil, "amf": "9001", "sqn": int64(0), "esim": true, "lpa": "LPA:1$smdp.example.com$MATCHING-ID",
		"algo": "4", "misc1": "rack 3"}
	if !reflect.DeepEqual(steps[0].set, want) {
		t.Fatalf("set %+v", steps[0].set)
	}
	if steps[0].undo["iccid"] != "8988211000000000001" || steps[0].undo["sqn"] != int64(1200) || steps[0].undo["esim"] != nil || steps[0].undo["misc1"] != nil {
		t.Fatalf("undo %+v", steps[0].undo)
	}
	if len(fields) != 7 || fields[0] != "auc.iccid" {
		t.Fatalf("fields %v", fields)
	}

	for name, u := range map[string]Update{
		"iccid":      {ICCID: p("1234")},
		"amf":        {AMF: p("80000")},
		"sqn<0":      {SQN: p(int64(-1))},
		"sqn>48bit":  {SQN: p(int64(1 << 48))},
		"algo":       {Algo: p("comp128")},
		"batch":      {BatchName: p(strings.Repeat("x", 21))},
		"misc ctl":   {Misc2: p("a\x00b")},
		"lpa length": {LPA: p(strings.Repeat("x", 129))},
	} {
		if _, _, err := planUpdate(d, u, allRefs()); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPlanUpdatePacketCore(t *testing.T) {
	d := fixture()
	steps, fields, err := planUpdate(d, Update{DefaultAPN: p(2), APNList: &[]int{2, 1, 2}, UEAMBRDL: p(int64(50_000_000)),
		NAM: p(2), RoamingEnabled: p(false), RoamingRules: &[]int{5, 4}, SubscribedRAUTAUTimer: p(int64(3240))}, allRefs())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"default_apn": int64(2), "apn_list": "2,1", "ue_ambr_dl": int64(50_000_000), "nam": int64(2),
		"roaming_enabled": false, "roaming_rule_list": "5,4", "subscribed_rau_tau_timer": int64(3240)}
	if len(steps) != 1 || !reflect.DeepEqual(steps[0].set, want) {
		t.Fatalf("steps %+v", steps)
	}
	if steps[0].undo["roaming_rule_list"] != nil || steps[0].undo["apn_list"] != "1" || steps[0].undo["default_apn"] != int64(1) {
		t.Fatalf("undo %+v", steps[0].undo)
	}
	if len(fields) != 7 {
		t.Fatalf("fields %v", fields)
	}

	for name, u := range map[string]Update{
		"unknown apn":         {APNList: &[]int{1, 42}},
		"unknown default":     {DefaultAPN: p(42)},
		"default not in list": {DefaultAPN: p(2)},
		"no apns":             {APNList: &[]int{}},
		"ambr negative":       {UEAMBRUL: p(int64(-1))},
		"ambr too large":      {UEAMBRDL: p(int64(1 << 31))},
		"nam":                 {NAM: p(1)},
		"unknown rule":        {RoamingRules: &[]int{6}},
		"tau":                 {SubscribedRAUTAUTimer: p(int64(-5))},
	} {
		if _, _, err := planUpdate(d, u, allRefs()); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPlanUpdateIMS(t *testing.T) {
	d := fixture()
	xcap := `<?xml version="1.0"?><simservs><communication-diversion active="true"/></simservs>`
	steps, _, err := planUpdate(d, Update{IFCPath: p("pyhss/other_ifc.xml"), XCAPProfile: p(xcap)}, allRefs())
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || !reflect.DeepEqual(steps[0].set, map[string]any{"ifc_path": "pyhss/other_ifc.xml", "xcap_profile": xcap}) {
		t.Fatalf("steps %+v", steps)
	}

	// A path that's no longer present is fine as long as it isn't changed.
	d.IMS.IFCPath = p("pyhss/gone.xml")
	if steps, _, err := planUpdate(d, Update{IFCPath: p("pyhss/gone.xml")}, allRefs()); err != nil || len(steps) != 0 {
		t.Fatalf("unchanged missing template: %v %v", steps, err)
	}

	for name, u := range map[string]Update{
		"unknown ifc": {IFCPath: p("pyhss/nope.xml")},
		"traversal":   {IFCPath: p("../etc/passwd")},
		"unknown sh":  {ShTemplatePath: p(defaultIFC)},
		"bad xml":     {XCAPProfile: p("<a><b></a>")},
		"two roots":   {ShProfile: p("<a/><b/>")},
		"not xml":     {XCAPProfile: p("hello")},
	} {
		if _, _, err := planUpdate(d, u, allRefs()); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}

	d.IMS = nil
	d.summarize()
	if _, _, err := planUpdate(d, Update{IFCPath: p(defaultIFC)}, allRefs()); !errors.Is(err, ErrInvalid) {
		t.Errorf("no IMS record: %v", err)
	}
	if _, _, err := planUpdate(d, Update{ExtraMSISDNs: &[]string{"15550004"}}, allRefs()); !errors.Is(err, ErrInvalid) {
		t.Errorf("extras without IMS record: %v", err)
	}
	if steps, _, err := planUpdate(d, Update{MSISDN: p("15550004")}, allRefs()); err != nil || len(steps) != 1 || steps[0].record != "subscriber" {
		t.Errorf("MSISDN without IMS record: %+v %v", steps, err)
	}
}

// pyHSS can acknowledge a write it didn't store; unstored finds it.
func TestUnstored(t *testing.T) {
	u := Update{MSISDN: p("15550009"), LPA: p("LPA:1$x$y"), SQN: p(int64(5000))}
	d := fixture()
	if got := unstored(d, u, allRefs()); !reflect.DeepEqual(got, []string{"ims_subscriber.msisdn", "ims_subscriber.msisdn_list", "subscriber.msisdn", "auc.sqn", "auc.lpa"}) {
		t.Fatalf("nothing stored: %v", got)
	}
	d.Subscriber.MSISDN, d.IMS.MSISDN, d.IMS.MSISDNList = p("15550009"), p("15550009"), p("15550009,15550002")
	d.AUC.LPA = p("LPA:1$x$y")
	d.AUC.SQN = p(int64(5100)) // advanced by vector generation since
	d.summarize()
	if got := unstored(d, u, allRefs()); len(got) != 0 {
		t.Fatalf("all stored: %v", got)
	}
	d.AUC.SQN = p(int64(4900))
	if got := unstored(d, u, allRefs()); !reflect.DeepEqual(got, []string{"auc.sqn"}) {
		t.Fatalf("sqn behind: %v", got)
	}
}

func TestSecretsMissed(t *testing.T) {
	st := SecretState{Ki: true, OPc: true, PIN1: true, PUK1: false, ADM1: true}
	if got := secretsMissed(st, []string{"pin1", "puk1"}, []string{"adm1", "des"}); !reflect.DeepEqual(got, []string{"puk1", "adm1"}) {
		t.Fatalf("missed %v", got)
	}
}

func TestUpdateFields(t *testing.T) {
	got := Update{MSISDN: p("1"), SQN: p(int64(5)), RoamingRules: &[]int{}}.Fields()
	if !reflect.DeepEqual(got, []string{"msisdn", "sqn", "roaming_rule_list"}) {
		t.Fatalf("fields %v", got)
	}
}

func TestSecretsPatch(t *testing.T) {
	body, set, cleared, values, err := secretsPatch(SIMSecrets{PIN1: p("1234"), PUK1: p("12345678"), ADM1: p("aabbccdd"), DES: p("")})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(body, map[string]any{"pin1": "1234", "puk1": "12345678", "adm1": "AABBCCDD", "des": nil}) {
		t.Fatalf("body %+v", body)
	}
	if !reflect.DeepEqual(set, []string{"pin1", "puk1", "adm1"}) || !reflect.DeepEqual(cleared, []string{"des"}) || len(values) != 3 {
		t.Fatalf("set %v cleared %v", set, cleared)
	}
	for name, in := range map[string]SIMSecrets{
		"pin short": {PIN1: p("123")},
		"pin alpha": {PIN2: p("12a4")},
		"puk":       {PUK2: p("1234567")},
		"adm1":      {ADM1: p("XYZXYZXY")},
		"kid":       {KID: p(strings.Repeat("A", 21))},
		"psk":       {PSK: p("not hex")},
		"nothing":   {},
	} {
		_, _, _, _, err := secretsPatch(in)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, v := range []*string{in.PIN1, in.PIN2, in.PUK2, in.ADM1, in.KID, in.PSK} {
			if v != nil && strings.Contains(err.Error(), *v) {
				t.Errorf("%s: error %q contains the value", name, err)
			}
		}
	}
}

func TestRedact(t *testing.T) {
	err := redact(&HSSError{Status: 400, Reason: "Data too long: '12345678' for puk1"}, "12345678")
	if err.Error() != "HSS: Data too long: '<redacted>' for puk1" {
		t.Fatalf("redact: %v", err)
	}
}

func TestTemplates(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"default_ifc.xml":          `<?xml version="1.0"?><IMSSubscription><PrivateID/></IMSSubscription>`,
		"zz_ifc.xml":               `<IMSSubscription/>`,
		"default_sh_user_data.xml": `<?xml version="1.0"?><Sh-Data></Sh-Data>`,
		"other.xml":                `<foo/>`,
		"has space.xml":            `<IMSSubscription/>`,
		"config.yaml":              `IMSSubscription`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.xml"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := &Service{tmplDir: dir}
	ifc, sh := s.templates()
	if !reflect.DeepEqual(ifc, []TemplateFile{{Path: "pyhss/default_ifc.xml", Name: "default_ifc.xml"}, {Path: "pyhss/zz_ifc.xml", Name: "zz_ifc.xml"}}) {
		t.Fatalf("ifc %+v", ifc)
	}
	if !reflect.DeepEqual(sh, []TemplateFile{{Path: "pyhss/default_sh_user_data.xml", Name: "default_sh_user_data.xml"}}) {
		t.Fatalf("sh %+v", sh)
	}
	s.tmplDir = filepath.Join(dir, "missing")
	if ifc, sh := s.templates(); len(ifc) != 0 || len(sh) != 0 {
		t.Fatalf("missing dir: %v %v", ifc, sh)
	}
}

type call struct {
	path string
	body map[string]any
}

// What the fake HSS does with a PATCH.
const (
	ok   = iota
	fail // answers with a pyHSS failure
	drop // closes the connection without an answer
)

// fakeHSS answers PATCHes; plan[path] says, call by call, what happens to
// the PATCHes to that path (ok once the list runs out).
func fakeHSS(t *testing.T, plan map[string][]int) (*Service, *[]call) {
	var mu sync.Mutex
	calls := &[]call{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		*calls = append(*calls, call{r.URL.Path, body})
		what := ok
		if seq := plan[r.URL.Path]; len(seq) > 0 {
			what, plan[r.URL.Path] = seq[0], seq[1:]
		}
		mu.Unlock()
		switch what {
		case fail:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"result":"Failed","reason":"A database integrity error occurred"}`))
		case drop:
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	s := &Service{hss: &hssClient{http: srv.Client(), base: srv.URL, key: func(context.Context) (string, error) { return "", nil }}}
	return s, calls
}

func TestApplyCompensates(t *testing.T) {
	steps, _, err := planUpdate(fixture(), Update{MSISDN: p("15550009"), SQN: p(int64(5000))}, allRefs())
	if err != nil || len(steps) != 3 {
		t.Fatalf("steps %+v %v", steps, err)
	}

	paths := func(calls *[]call) []string {
		out := []string{}
		for _, c := range *calls {
			out = append(out, c.path)
		}
		return out
	}

	// The subscriber PATCH fails: it (in case pyHSS committed before
	// failing) and the IMS change are undone, newest first; the AuC
	// record is never touched.
	s, calls := fakeHSS(t, map[string][]int{"/subscriber/9": {fail}})
	err = s.apply(context.Background(), steps)
	var he *HSSError
	if !errors.As(err, &he) || !strings.Contains(err.Error(), "undone") {
		t.Fatalf("err %v", err)
	}
	if got := paths(calls); !reflect.DeepEqual(got, []string{"/ims_subscriber/11", "/subscriber/9", "/subscriber/9", "/ims_subscriber/11"}) {
		t.Fatalf("calls %v", got)
	}
	if undo := (*calls)[2].body; !reflect.DeepEqual(undo, map[string]any{"msisdn": "15550001"}) {
		t.Fatalf("subscriber undo body %v", undo)
	}
	if undo := (*calls)[3].body; undo["msisdn"] != "15550001" || undo["msisdn_list"] != "15550001,15550002" {
		t.Fatalf("IMS undo body %v", undo)
	}

	// The undo fails too: the error says the records may disagree.
	s, _ = fakeHSS(t, map[string][]int{"/subscriber/9": {ok, fail}, "/auc/7": {fail}})
	err = s.apply(context.Background(), steps)
	if err == nil || !strings.Contains(err.Error(), "may disagree") || !strings.Contains(err.Error(), "subscriber record also failed") {
		t.Fatalf("err %v", err)
	}

	// No answer from pyHSS: same compensation.
	s, calls = fakeHSS(t, map[string][]int{"/subscriber/9": {drop}})
	if err := s.apply(context.Background(), steps); err == nil || errors.As(err, &he) {
		t.Fatalf("err %v", err)
	}
	if got := paths(calls); !reflect.DeepEqual(got, []string{"/ims_subscriber/11", "/subscriber/9", "/subscriber/9", "/ims_subscriber/11"}) {
		t.Fatalf("calls %v", got)
	}

	// Success: one PATCH per record, nothing undone.
	s, calls = fakeHSS(t, nil)
	if err := s.apply(context.Background(), steps); err != nil || len(*calls) != 3 {
		t.Fatalf("err %v calls %v", err, *calls)
	}
}
