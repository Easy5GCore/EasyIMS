package subscribers

import (
	"errors"
	"reflect"
	"testing"
)

func TestPlanOverwriteOnlyWhatTheCoreOwns(t *testing.T) {
	cur := fixture()
	in := OverwriteInput{IMSI: cur.IMSI, MSISDN: "15550009", ExtraMSISDNs: []string{"15550010"}, Keys: Keys{AMF: "8000"}}
	u := planOverwrite(cur, 1, in)
	// Kept: enabled, ICCID, SQN, templates present, SIM data, custom iFC/Sh.
	for name, kept := range map[string]bool{"enabled": u.Enabled == nil, "iccid": u.ICCID == nil, "sqn": u.SQN == nil,
		"ifc": u.IFCPath == nil, "sh": u.ShTemplatePath == nil, "xcap": u.XCAPProfile == nil, "apn list": u.APNList == nil,
		"batch": u.BatchName == nil} {
		if !kept {
			t.Errorf("overwrite would change %s", name)
		}
	}
	if *u.MSISDN != "15550009" || !reflect.DeepEqual(*u.ExtraMSISDNs, []string{"15550010"}) {
		t.Errorf("numbers not replaced: %+v", u)
	}
	// Nothing to do on the records but the numbers: the plan is those writes.
	if _, fields, err := planUpdate(cur, u, allRefs()); err != nil || len(fields) == 0 {
		t.Errorf("plan: %v %v", fields, err)
	}
}

func TestPlanOverwriteRestoresIMSProfile(t *testing.T) {
	cur := fixture()
	cur.Subscriber.APNList = "2,3"
	cur.IMS.IFCPath, cur.IMS.ShTemplatePath = nil, p("")
	u := planOverwrite(cur, 1, OverwriteInput{MSISDN: "15550001", Keys: Keys{AMF: "8000"}})
	if u.APNList == nil || !reflect.DeepEqual(*u.APNList, []int{2, 3, 1}) {
		t.Errorf("ims APN not added: %v", u.APNList)
	}
	if u.DefaultAPN != nil {
		t.Error("an existing default APN was replaced")
	}
	if u.IFCPath == nil || *u.IFCPath != defaultIFC || u.ShTemplatePath == nil || *u.ShTemplatePath != defaultShTemplate {
		t.Errorf("templates: %v %v", u.IFCPath, u.ShTemplatePath)
	}
}

func TestPlanOverwriteKeepsCustomTemplates(t *testing.T) {
	cur := fixture()
	cur.IMS.IFCPath = p("pyhss/custom_ifc.xml")
	u := planOverwrite(cur, 1, OverwriteInput{MSISDN: "15550001", Keys: Keys{AMF: "8000"}})
	if u.IFCPath != nil {
		t.Error("a custom iFC was replaced")
	}
}

func TestConflictErrorIsExists(t *testing.T) {
	var err error = &ConflictError{MSISDN: "1555", Holder: "001010000000002"}
	if !errors.Is(err, ErrExists) {
		t.Error("a conflict is a 409")
	}
}
