package chfgw

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	dia "github.com/paulmataruso/easyims/internal/diameter"
)

func testConfig() *Config {
	c, err := Parse([]byte(minimalYAML))
	if err != nil {
		panic(err)
	}
	return c
}

func mustParseCCR(t *testing.T, m *dia.Message) *creditRequest {
	t.Helper()
	b, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := dia.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	cr, err := parseCCR(back)
	if err != nil {
		t.Fatal(err)
	}
	return cr
}

// asMap renders a request as generic JSON, to check attribute names.
func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func path(m any, keys ...any) any {
	for _, k := range keys {
		switch k := k.(type) {
		case string:
			mm, ok := m.(map[string]any)
			if !ok {
				return nil
			}
			m = mm[k]
		case int:
			a, ok := m.([]any)
			if !ok || k >= len(a) {
				return nil
			}
			m = a[k]
		}
	}
	return m
}

func TestPickSubscriber(t *testing.T) {
	cases := []struct {
		name string
		subs []subscription
		want string
		ok   bool
	}{
		{"e164", []subscription{{dia.SubscriptionE164, "15551234567"}}, "msisdn-15551234567", true},
		{"e164 with plus and tel", []subscription{{dia.SubscriptionE164, "tel:+1-555-123-4567"}}, "msisdn-15551234567", true},
		{"imsi", []subscription{{dia.SubscriptionIMSI, "001010000000001"}}, "imsi-001010000000001", true},
		{"msisdn preferred over imsi", []subscription{{dia.SubscriptionIMSI, "001010000000001"}, {dia.SubscriptionE164, "15551234567"}}, "msisdn-15551234567", true},
		{"tel uri", []subscription{{dia.SubscriptionSIPURI, "tel:+15551234567"}}, "msisdn-15551234567", true},
		{"sip global number", []subscription{{dia.SubscriptionSIPURI, "sip:+15551234567@ims.example.org"}}, "msisdn-15551234567", true},
		{"sip user=phone", []subscription{{dia.SubscriptionSIPURI, "sip:15551234567@ims.example.org;user=phone"}}, "msisdn-15551234567", true},
		{"sip name", []subscription{{dia.SubscriptionSIPURI, "sip:alice@ims.example.org"}}, "", false},
		{"sip digits without plus", []subscription{{dia.SubscriptionSIPURI, "sip:001010000000001@ims.example.org"}}, "", false},
		{"tel local number", []subscription{{dia.SubscriptionSIPURI, "tel:5551234;phone-context=example.org"}}, "", false},
		{"nai", []subscription{{dia.SubscriptionNAI, "alice@example.org"}}, "", false},
		{"too short", []subscription{{dia.SubscriptionE164, "1234"}}, "", false},
		{"none", nil, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := pickSubscriber(tc.subs)
			if ok != tc.ok || got.ID != tc.want {
				t.Fatalf("got %q %v, want %q %v", got.ID, ok, tc.want, tc.ok)
			}
		})
	}
	if m := (subscriber{ID: "msisdn-15551234567"}).masked(); m != "msisdn-…4567" {
		t.Fatalf("masked = %q", m)
	}
}

func TestParseCCRRefusals(t *testing.T) {
	good := imsCCR(ccrSpec{session: "s1", typ: dia.CCInitial, rsuTime: u32p(30)})
	cases := []struct {
		name string
		drop uint32
		set  *dia.AVP
		want uint32
	}{
		{"no session", dia.CodeSessionID, nil, dia.ResultMissingAVP},
		{"no type", dia.CodeCCRequestType, nil, dia.ResultMissingAVP},
		{"no number", dia.CodeCCRequestNumber, nil, dia.ResultMissingAVP},
		{"no context", dia.CodeServiceContextID, nil, dia.ResultMissingAVP},
		{"bad type", dia.CodeCCRequestType, func() *dia.AVP { a := dia.Enumerated(dia.CodeCCRequestType, 9); return &a }(), dia.ResultInvalidAVPValue},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := *good
			m.AVPs = nil
			for _, a := range good.AVPs {
				if a.Code == tc.drop && a.VendorID == 0 {
					if tc.set != nil {
						m.AVPs = append(m.AVPs, *tc.set)
					}
					continue
				}
				m.AVPs = append(m.AVPs, a)
			}
			_, err := parseCCR(&m)
			var ce *ccrError
			if !errors.As(err, &ce) || ce.Code != tc.want {
				t.Fatalf("err = %v, want result %d", err, tc.want)
			}
		})
	}
}

func TestBuildInitialIMS(t *testing.T) {
	cfg := testConfig()
	cfg.NF.PLMN = PLMN{MCC: "001", MNC: "01"}
	cfg.NF.IPv4Address = "192.0.2.7"
	cr := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCInitial, rsuTime: u32p(30), si: u32p(1000)}))
	sub, _ := pickSubscriber(cr.Subscriptions)
	var local uint32
	now := time.Date(2026, 12, 13, 10, 0, 1, 500e6, time.UTC)
	req := buildChargingRequest(cfg, cr, sub, requestOptions{Seq: 1, LocalSeq: &local, NotifyURI: "http://192.0.2.5:9172/nchf-notify/abc", Now: now})
	m := asMap(t, req)
	want := map[string]any{
		"subscriberIdentifier":                                            "msisdn-15551234567",
		"invocationTimeStamp":                                             "2026-12-13T10:00:01.500Z",
		"invocationSequenceNumber":                                        1.0,
		"notifyUri":                                                       "http://192.0.2.5:9172/nchf-notify/abc",
		"serviceSpecificationInfo":                                        testContext,
		"nfConsumerIdentification.nodeFunctionality":                      "IMS_Node",
		"nfConsumerIdentification.nFName":                                 cfg.NF.InstanceID,
		"nfConsumerIdentification.nFFqdn":                                 cfg.Diameter.OriginHost,
		"nfConsumerIdentification.nFIPv4Address":                          "192.0.2.7",
		"nfConsumerIdentification.nFPLMNID.mcc":                           "001",
		"multipleUnitUsage.0.ratingGroup":                                 0.0,
		"multipleUnitUsage.0.requestedUnit.time":                          30.0,
		"iMSChargingInformation.iMSNodeFunctionality":                     "IMS_GWF",
		"iMSChargingInformation.roleOfNode":                               "ORIGINATING",
		"iMSChargingInformation.eventType.sIPMethod":                      "INVITE",
		"iMSChargingInformation.userInformation.servedGPSI":               "msisdn-15551234567",
		"iMSChargingInformation.callingPartyAddresses.0":                  "tel:+15551234567",
		"iMSChargingInformation.calledPartyAddress":                       "tel:+15557654321",
		"iMSChargingInformation.imsChargingIdentifier":                    "icid-0001",
		"iMSChargingInformation.timeStamps":                               "2026-12-13T10:00:00.000Z",
		"iMSChargingInformation.fromAddress":                              "tel:+15551234567",
		"iMSChargingInformation.userSessionID":                            "a84b4c76e66710@pc33",
		"iMSChargingInformation.interOperatorIdentifier.0.originatingIOI": "ims.mnc001.mcc001.3gppnetwork.org",
		"iMSChargingInformation.accessNetworkInformation.0":               "3GPP-E-UTRAN-FDD;utran-cell-id-3gpp=0010100010019B01",
	}
	for k, v := range want {
		var keys []any
		for _, part := range strings.Split(k, ".") {
			if len(part) == 1 && part[0] >= '0' && part[0] <= '9' {
				keys = append(keys, int(part[0]-'0'))
			} else {
				keys = append(keys, part)
			}
		}
		if got := path(m, keys...); !reflect.DeepEqual(got, v) {
			t.Errorf("%s = %#v, want %#v", k, got, v)
		}
	}
	for _, absent := range []string{"oneTimeEvent", "triggers", "sMSChargingInformation"} {
		if _, ok := m[absent]; ok {
			t.Errorf("%s should be absent", absent)
		}
	}
	if path(m, "multipleUnitUsage", 0, "usedUnitContainer") != nil {
		t.Error("an Initial without USU should carry no usedUnitContainer")
	}
}

func TestBuildUpdateAndTermination(t *testing.T) {
	cfg := testConfig()
	local := uint32(0)
	upd := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCUpdate, num: 1, rsuTime: u32p(30), usuTime: u32p(28), rg: u32p(7), si: u32p(1000)}))
	sub, _ := pickSubscriber(upd.Subscriptions)
	r := asMap(t, buildChargingRequest(cfg, upd, sub, requestOptions{Seq: 2, LocalSeq: &local, Now: time.Now()}))
	if path(r, "multipleUnitUsage", 0, "ratingGroup") != 7.0 ||
		path(r, "multipleUnitUsage", 0, "requestedUnit", "time") != 30.0 ||
		path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "time") != 28.0 ||
		path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "serviceId") != 1000.0 ||
		path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "localSequenceNumber") != 1.0 ||
		path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "quotaManagementIndicator") != "ONLINE_CHARGING" ||
		path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "triggers", 0, "triggerType") != "QUOTA_THRESHOLD" ||
		path(r, "invocationSequenceNumber") != 2.0 {
		t.Fatalf("update request wrong: %v", r)
	}

	// Reporting-Reason wins; a pending re-authorisation is the default.
	upd2 := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCUpdate, num: 2, rsuTime: u32p(30), usuTime: u32p(30), reason: u32p(3)}))
	r = asMap(t, buildChargingRequest(cfg, upd2, sub, requestOptions{Seq: 3, LocalSeq: &local, Reauth: true, Now: time.Now()}))
	if path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "triggers", 0, "triggerType") != "QUOTA_EXHAUSTED" ||
		path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "localSequenceNumber") != 2.0 {
		t.Fatalf("reporting reason not used: %v", r)
	}
	upd3 := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCUpdate, num: 3, rsuTime: u32p(30), usuTime: u32p(5)}))
	r = asMap(t, buildChargingRequest(cfg, upd3, sub, requestOptions{Seq: 4, LocalSeq: &local, Reauth: true, Now: time.Now()}))
	if path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "triggers", 0, "triggerType") != "FORCED_REAUTHORISATION" {
		t.Fatalf("re-authorisation trigger missing: %v", r)
	}

	term := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCTermination, num: 4, usuTime: u32p(12), termCause: u32p(1)}))
	r = asMap(t, buildChargingRequest(cfg, term, sub, requestOptions{Seq: 5, LocalSeq: &local, Now: time.Now()}))
	if path(r, "triggers", 0, "triggerType") != "FINAL" ||
		path(r, "multipleUnitUsage", 0, "requestedUnit") != nil ||
		path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "time") != 12.0 ||
		path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "triggers", 0, "triggerType") != "FINAL" {
		t.Fatalf("termination request wrong: %v", r)
	}
	abn := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCTermination, num: 4, usuTime: u32p(12), termCause: u32p(4)}))
	r = asMap(t, buildChargingRequest(cfg, abn, sub, requestOptions{Seq: 5, LocalSeq: &local, Now: time.Now()}))
	if path(r, "triggers", 0, "triggerType") != "ABNORMAL_RELEASE" {
		t.Fatalf("abnormal termination trigger wrong: %v", r)
	}
}

// SigScale CHF charged a used-unit report with a serviceId apart from the
// reservation: with OmitUsedServiceID the update carries none.
func TestBuildUpdateOmitUsedServiceID(t *testing.T) {
	cfg := testConfig()
	up := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCUpdate, num: 1, usuTime: u32p(55), rsuTime: u32p(30), rg: u32p(100), si: u32p(1000)}))
	sub, ok := pickSubscriber(up.Subscriptions)
	if !ok {
		t.Fatal("no subscriber")
	}
	var local uint32
	r := asMap(t, buildChargingRequest(cfg, up, sub, requestOptions{Seq: 2, LocalSeq: &local, Now: time.Now()}))
	if path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "serviceId") == nil {
		t.Fatalf("standard: the used units carry the Service-Identifier: %v", r)
	}
	cfg.CHF.OmitUsedServiceID = true
	r = asMap(t, buildChargingRequest(cfg, up, sub, requestOptions{Seq: 2, LocalSeq: &local, Now: time.Now()}))
	if sid := path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "serviceId"); sid != nil {
		t.Errorf("serviceId = %v, want none", sid)
	}
	if tm := path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "time"); tm != 55.0 {
		t.Errorf("time = %v, want 55", tm)
	}
}

func TestBuildEventSMS(t *testing.T) {
	cfg := testConfig()
	cfg.CHF.LegacyUnitNames = true
	cr := mustParseCCR(t, smsCCR("sms-1", 0, testMSISDN, 1))
	sub, ok := pickSubscriber(cr.Subscriptions)
	if !ok {
		t.Fatal("no subscriber")
	}
	r := asMap(t, buildChargingRequest(cfg, cr, sub, requestOptions{Seq: 1, Now: time.Now()}))
	checks := map[string][2]any{
		"oneTimeEvent":     {path(r, "oneTimeEvent"), true},
		"oneTimeEventType": {path(r, "oneTimeEventType"), "IEC"},
		"context":          {path(r, "serviceSpecificationInfo"), smsContext},
		"rating group":     {path(r, "multipleUnitUsage", 0, "ratingGroup"), 2.0},
		"no requested":     {path(r, "multipleUnitUsage", 0, "requestedUnit"), nil},
		"units":            {path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "serviceSpecificUnits"), 1.0},
		"legacy units":     {path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "serviceSpecificUnit"), 1.0},
		"service id":       {path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "serviceId"), 4.0},
		"originator":       {path(r, "sMSChargingInformation", "originatorInfo", "originatorGPSI"), "msisdn-15551234567"},
		"smsc":             {path(r, "sMSChargingInformation", "sMSCAddress"), "15550000000"},
		"message type":     {path(r, "sMSChargingInformation", "sMMessageType"), "SUBMISSION"},
		"udh":              {path(r, "sMSChargingInformation", "sMUserDataHeader"), "050003"},
		"recipient gpsi":   {path(r, "sMSChargingInformation", "recipientInfo", 0, "recipientGPSI"), "msisdn-15557654321"},
		"recipient type":   {path(r, "sMSChargingInformation", "recipientInfo", 0, "recipientOtherAddresses", 0, "recipientAddressInfo", "sMaddressType"), "MSISDN"},
		"addressee":        {path(r, "sMSChargingInformation", "recipientInfo", 0, "recipientOtherAddresses", 0, "sMaddresseeType"), "TO"},
		"no ims":           {path(r, "iMSChargingInformation"), nil},
	}
	for name, c := range checks {
		if !reflect.DeepEqual(c[0], c[1]) {
			t.Errorf("%s = %#v, want %#v", name, c[0], c[1])
		}
	}
	if nf := path(r, "nfConsumerIdentification", "nodeFunctionality"); nf != "SMSF" {
		t.Errorf("SMS nodeFunctionality = %v, want SMSF", nf)
	}
}

func TestNodeFunctionalityPerContext(t *testing.T) {
	cfg := testConfig()
	cfg.NF.PLMN = PLMN{MCC: "001", MNC: "01"}
	for ctx, want := range map[string]string{
		"32274@3gpp.org":              "SMSF",
		"ext.01.001.8.32274@3gpp.org": "SMSF",
		"32274@3GPP.ORG":              "SMSF",
		"32260@3gpp.org":              "IMS_Node",
		testContext:                   "IMS_Node",
		"32251@3gpp.org":              "IMS_Node",
	} {
		id := consumerIdentification(cfg, ctx)
		if id.NodeFunctionality != want || id.NFName != cfg.NF.InstanceID || id.NFPLMNID == nil {
			t.Errorf("%s: %+v, want %s", ctx, id, want)
		}
	}
	cfg.NF.SMSNodeFunctionality = "SMF"
	if got := consumerIdentification(cfg, "32274@3gpp.org").NodeFunctionality; got != "SMF" {
		t.Errorf("nf.sms_node_functionality not used: %s", got)
	}
}

func TestBuildEventRequestedUnits(t *testing.T) {
	cfg := testConfig()
	cfg.CHF.EventUnits = "requested"
	cfg.CHF.LegacyUnitNames = true
	cr := mustParseCCR(t, smsCCR("sms-1", 0, testMSISDN, 1))
	sub, _ := pickSubscriber(cr.Subscriptions)
	r := asMap(t, buildChargingRequest(cfg, cr, sub, requestOptions{Seq: 1, Now: time.Now()}))
	if path(r, "multipleUnitUsage", 0, "requestedUnit", "serviceSpecificUnit") != 1.0 ||
		path(r, "multipleUnitUsage", 0, "requestedUnit", "serviceSpecificUnits") != 1.0 ||
		path(r, "multipleUnitUsage", 0, "usedUnitContainer") != nil ||
		path(r, "oneTimeEvent") != true {
		t.Fatalf("event with requested units: %v", r)
	}
	// Session charging is not affected by the switch.
	upd := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCUpdate, num: 1, rsuTime: u32p(30), usuTime: u32p(28)}))
	r = asMap(t, buildChargingRequest(cfg, upd, sub, requestOptions{Seq: 2, Now: time.Now()}))
	if path(r, "multipleUnitUsage", 0, "usedUnitContainer", 0, "time") != 28.0 ||
		path(r, "multipleUnitUsage", 0, "requestedUnit", "time") != 30.0 {
		t.Fatalf("session update changed: %v", r)
	}
}

// TestMapResult is the result-code table, case by case.
func TestMapResult(t *testing.T) {
	initial := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCInitial, rsuTime: u32p(30), si: u32p(1000)}))
	initialRG := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCInitial, rsuTime: u32p(30), rg: u32p(7)}))
	update := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCUpdate, num: 1, rsuTime: u32p(30), usuTime: u32p(30)}))
	term := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCTermination, num: 2, usuTime: u32p(3)}))
	event := mustParseCCR(t, smsCCR("e1", 0, testMSISDN, 1))

	type want struct {
		code     uint32
		msccCode uint32 // 0: no MSCC expected
		ccTime   int64
		units    int64
		validity uint32
		tqt      uint32
		fui      int64
		ccfh     *uint32
		failover bool
	}
	cases := []struct {
		name string
		cr   *creditRequest
		res  chfResult
		want want
	}{
		{"grant", initial, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"resultCode":"SUCCESS","grantedUnit":{"time":60},"validityTime":300,"timeQuotaThreshold":10}]}`)},
			want{code: 2001, msccCode: 2001, ccTime: 60, units: -1, validity: 300, tqt: 10, fui: -1}},
		{"grant without resultCode", initial, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"grantedUnit":{"time":45}}]}`)},
			want{code: 2001, msccCode: 2001, ccTime: 45, units: -1, fui: -1}},
		{"final units", initial, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"resultCode":"SUCCESS","grantedUnit":{"time":20},"finalUnitIndication":{"finalUnitAction":"TERMINATE","redirectServer":{"redirectAddressType":"URL","redirectServerAddress":"http://x"}}}]}`)},
			want{code: 2001, msccCode: 2001, ccTime: 20, units: -1, fui: 0}},
		{"grant only what was asked", initial, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"grantedUnit":{"time":45,"totalVolume":1000}}]}`)},
			want{code: 2001, msccCode: 2001, ccTime: 45, units: -1, fui: -1}},
		{"quota management suspended", initial, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"resultCode":"QUOTA_MANAGEMENT"}]}`)},
			want{code: 2001, msccCode: 2001, ccTime: 30, units: -1, fui: -1}},
		{"rating group echoed", initialRG, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":7,"grantedUnit":{"time":60}}]}`)},
			want{code: 2001, msccCode: 2001, ccTime: 60, units: -1, fui: -1}},
		{"no grant for the asked group", initialRG, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":8,"grantedUnit":{"time":60}}]}`)},
			want{code: 5012, msccCode: 5012, ccTime: -1, units: -1, fui: -1}},
		{"mui quota limit", initial, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"resultCode":"QUOTA_LIMIT_REACHED"}]}`)},
			want{code: 4012, msccCode: 4012, ccTime: -1, units: -1, fui: -1}},
		{"mui denied", initial, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"resultCode":"END_USER_SERVICE_DENIED"}]}`)},
			want{code: 4010, msccCode: 4010, ccTime: -1, units: -1, fui: -1}},
		{"mui rating failed", initial, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"resultCode":"RATING_FAILED"}]}`)},
			want{code: 5031, msccCode: 5031, ccTime: -1, units: -1, fui: -1}},
		{"mui not applicable", initial, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"resultCode":"QUOTA_MANAGEMENT_NOT_APPLICABLE"}]}`)},
			want{code: 4011, msccCode: 4011, ccTime: -1, units: -1, fui: -1}},
		{"403 quota limit", initial, chfResult{Op: "create", Status: 403, Body: []byte(`{"status":403,"cause":"QUOTA_LIMIT_REACHED"}`)},
			want{code: 4012, msccCode: 4012, ccTime: -1, units: -1, fui: -1}},
		{"403 request denied", initial, chfResult{Op: "create", Status: 403, Body: []byte(`{"cause":"END_USER_REQUEST_DENIED"}`)},
			want{code: 4010, msccCode: 4010, ccTime: -1, units: -1, fui: -1}},
		{"403 request rejected", initial, chfResult{Op: "create", Status: 403, Body: []byte(`{"cause":"END_USER_REQUEST_REJECTED"}`)},
			want{code: 4010, msccCode: 4010, ccTime: -1, units: -1, fui: -1}},
		{"403 not applicable", initial, chfResult{Op: "create", Status: 403, Body: []byte(`{"cause":"CHARGING_NOT_APPLICABLE"}`)},
			want{code: 4011, msccCode: 4011, ccTime: -1, units: -1, fui: -1}},
		{"403 other", initial, chfResult{Op: "create", Status: 403, Body: []byte(`{"cause":"SOMETHING_ELSE"}`)},
			want{code: 5003, ccTime: -1, units: -1, fui: -1}},
		{"403 embedded response", initial, chfResult{Op: "create", Status: 403, Body: []byte(`{"invocationResult":{"error":{"cause":"QUOTA_LIMIT_REACHED"},"failureHandling":"CONTINUE"},"multipleUnitInformation":[{"ratingGroup":0,"resultCode":"QUOTA_LIMIT_REACHED"}]}`)},
			want{code: 4012, msccCode: 4012, ccTime: -1, units: -1, fui: -1, ccfh: u32p(1)}},
		{"404 user unknown", initial, chfResult{Op: "create", Status: 404, Body: []byte(`{"cause":"USER_UNKNOWN"}`)},
			want{code: 5030, ccTime: -1, units: -1, fui: -1}},
		{"404 on create", initial, chfResult{Op: "create", Status: 404},
			want{code: 5030, ccTime: -1, units: -1, fui: -1}},
		{"400 charging failed", initial, chfResult{Op: "create", Status: 400, Body: []byte(`{"cause":"CHARGING_FAILED"}`)},
			want{code: 5031, msccCode: 5031, ccTime: -1, units: -1, fui: -1}},
		{"400 no cause", initial, chfResult{Op: "create", Status: 400, Body: []byte(`garbage`)},
			want{code: 5012, ccTime: -1, units: -1, fui: -1}},
		{"404 on update", update, chfResult{Op: "update", Status: 404},
			want{code: 5002, ccTime: -1, units: -1, fui: -1}},
		{"410 on update", update, chfResult{Op: "update", Status: 410},
			want{code: 5002, ccTime: -1, units: -1, fui: -1}},
		{"update grant", update, chfResult{Op: "update", Status: 200, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":0,"grantedUnit":{"time":30}}],"sessionFailover":"FAILOVER_SUPPORTED"}`)},
			want{code: 2001, msccCode: 2001, ccTime: 30, units: -1, fui: -1, failover: true}},
		{"release 204", term, chfResult{Op: "release", Status: 204},
			want{code: 2001, ccTime: -1, units: -1, fui: -1}},
		{"release 200", term, chfResult{Op: "release", Status: 200, Body: []byte(`{}`)},
			want{code: 2001, ccTime: -1, units: -1, fui: -1}},
		{"release 404", term, chfResult{Op: "release", Status: 404},
			want{code: 5002, ccTime: -1, units: -1, fui: -1}},
		{"unparsable 2xx", initial, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":`)},
			want{code: 5012, ccTime: -1, units: -1, fui: -1}},
		{"unreachable", initial, chfResult{Op: "create", Err: errors.New("dial tcp: connection refused")},
			want{code: 3002, ccTime: -1, units: -1, fui: -1}},
		{"timeout", initial, chfResult{Op: "create", Err: errors.New("timeout: context deadline exceeded")},
			want{code: 3002, ccTime: -1, units: -1, fui: -1}},
		{"500", initial, chfResult{Op: "create", Status: 500},
			want{code: 3002, ccTime: -1, units: -1, fui: -1}},
		{"503 busy", initial, chfResult{Op: "create", Status: 503, Busy: true},
			want{code: 3004, ccTime: -1, units: -1, fui: -1}},
		{"429 busy", update, chfResult{Op: "update", Status: 429, Busy: true},
			want{code: 3004, ccTime: -1, units: -1, fui: -1}},
		{"401 after refresh", initial, chfResult{Op: "create", Status: 401},
			want{code: 3002, ccTime: -1, units: -1, fui: -1}},
		{"307 not followed", initial, chfResult{Op: "create", Status: 307},
			want{code: 3002, ccTime: -1, units: -1, fui: -1}},
		{"event success without grant", event, chfResult{Op: "create", Status: 200, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":2,"resultCode":"SUCCESS"}]}`)},
			want{code: 2001, msccCode: 2001, ccTime: -1, units: 1, fui: -1}},
		{"event success singular units", event, chfResult{Op: "create", Status: 201, Body: []byte(`{"multipleUnitInformation":[{"ratingGroup":2,"grantedUnit":{"serviceSpecificUnit":1}}]}`)},
			want{code: 2001, msccCode: 2001, ccTime: -1, units: 1, fui: -1}},
		{"event no mui", event, chfResult{Op: "create", Status: 200, Body: []byte(`{}`)},
			want{code: 2001, msccCode: 2001, ccTime: -1, units: 1, fui: -1}},
		{"event out of credit", event, chfResult{Op: "create", Status: 403, Body: []byte(`{"cause":"QUOTA_LIMIT_REACHED"}`)},
			want{code: 4012, msccCode: 4012, ccTime: -1, units: -1, fui: -1}},
		{"event failure handling", event, chfResult{Op: "create", Status: 200, Body: []byte(`{"invocationResult":{"failureHandling":"CONTINUE"},"multipleUnitInformation":[{"ratingGroup":2}]}`)},
			want{code: 2001, msccCode: 2001, ccTime: -1, units: 1, fui: -1, ccfh: u32p(1)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := mapResult(tc.cr, tc.res)
			if a.ResultCode != tc.want.code {
				t.Fatalf("result %d, want %d (%s)", a.ResultCode, tc.want.code, a.Reason)
			}
			if a.Failover != tc.want.failover {
				t.Errorf("failover = %v", a.Failover)
			}
			if (a.CCFH == nil) != (tc.want.ccfh == nil) || a.CCFH != nil && *a.CCFH != *tc.want.ccfh {
				t.Errorf("CCFH = %v, want %v", a.CCFH, tc.want.ccfh)
			}
			// Read the MSCCs back the way ims_charging does.
			m := dia.NewAnswer(dia.NewRequest(dia.CmdCreditControl, dia.AppCreditControl, true,
				dia.UTF8String(dia.CodeSessionID, "s1")), a.ResultCode)
			m.AVPs = append(m.AVPs, a.MSCC...)
			c := readCCA(t, m)
			if tc.want.msccCode == 0 {
				if len(c.MSCC) != 0 {
					t.Fatalf("unexpected MSCC: %+v", c.MSCC)
				}
				return
			}
			if len(c.MSCC) != 1 {
				t.Fatalf("got %d MSCC, want 1", len(c.MSCC))
			}
			ms := c.MSCC[0]
			if ms.ResultCode != tc.want.msccCode || ms.CCTime != tc.want.ccTime || ms.CCUnits != tc.want.units ||
				ms.Validity != tc.want.validity || ms.TQT != tc.want.tqt || ms.FUIAction != tc.want.fui {
				t.Fatalf("MSCC %+v, want %+v", ms, tc.want)
			}
			if ms.Redirect {
				t.Fatal("Redirect-Server must never be sent (ims_charging frees it while parsing)")
			}
			if len(ms.GSUOther) > 0 && tc.cr.RequestType != dia.CCEvent {
				t.Fatalf("GSU carries %v; ims_charging reads only CC-Time", ms.GSUOther)
			}
			// Rating-Group and Service-Identifier are echoed exactly as asked.
			src := tc.cr.MSCC[0]
			if !reflect.DeepEqual(ms.RatingGroup, src.RatingGroup) || !reflect.DeepEqual(ms.ServiceID, src.ServiceIdentifier) {
				t.Fatalf("echo RG %v SI %v, want %v %v", ms.RatingGroup, ms.ServiceID, src.RatingGroup, src.ServiceIdentifier)
			}
		})
	}
}

func TestRetryable(t *testing.T) {
	for status, want := range map[int]bool{0: true, 200: false, 201: false, 204: false, 301: true, 307: true,
		400: false, 401: false, 403: false, 404: false, 408: true, 429: true, 500: true, 503: true, 504: true} {
		if retryable(status) != want {
			t.Errorf("retryable(%d) = %v", status, !want)
		}
	}
	_ = http.StatusOK
}
