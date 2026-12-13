package agent

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestDeactivateResult(t *testing.T) {
	impu := "sip:001010000009901@ims.mnc001.mcc001.3gppnetwork.org"
	r, err := deactivateResult(impu, json.RawMessage(`2`), nil)
	if err != nil || !r.Registered || r.Contacts != 2 || r.IMPU != impu {
		t.Fatalf("ended: %+v %v", r, err)
	}
	r, err = deactivateResult(impu, json.RawMessage(`[1]`), nil)
	if err != nil || !r.Registered || r.Contacts != 1 {
		t.Fatalf("list: %+v %v", r, err)
	}
	// regscscf.deactivate_impu's fault for an IMPU it does not hold.
	r, err = deactivateResult(impu, nil, errors.New("kamailio_scscf: regscscf.deactivate_impu: 404 IMPU not found"))
	if err != nil || r.Registered || r.Contacts != 0 {
		t.Fatalf("not held: %+v %v", r, err)
	}
	if _, err = deactivateResult(impu, nil, errors.New("kamailio_scscf is not answering")); err == nil {
		t.Fatal("an unreachable S-CSCF is an error")
	}
	if _, err = deactivateResult(impu, json.RawMessage(`"x"`), nil); err == nil {
		t.Fatal("an unexpected reply is an error")
	}
}

func TestIMPUArgument(t *testing.T) {
	for _, ok := range []string{"sip:001010000009901@ims.mnc001.mcc001.3gppnetwork.org", "sip:+15550009901@ims.mnc001.mcc001.3gppnetwork.org", "tel:+15550009901"} {
		if !impuRe.MatchString(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "sip:a b@x", "sip:x@y\" z", "tel:+1;x", "001010000009901", "sip:@x"} {
		if impuRe.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
