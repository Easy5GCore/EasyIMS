package subscribers

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestIMPUs(t *testing.T) {
	got := IMPUs("001010000009901", "ims.mnc001.mcc001.3gppnetwork.org", []string{"15550009901", "+15550009911", " "})
	want := []string{
		"sip:001010000009901@ims.mnc001.mcc001.3gppnetwork.org",
		"sip:+15550009901@ims.mnc001.mcc001.3gppnetwork.org", "tel:+15550009901",
		"sip:+15550009911@ims.mnc001.mcc001.3gppnetwork.org", "tel:+15550009911",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("IMPUs = %v", got)
	}
}

// showIMPU is ulscscf.showimpu's answer for a registered IMPU (the reference lab).
const showIMPU = `{"impu":"sip:001010000009901@ims.mnc001.mcc001.3gppnetwork.org","state":"registered","barring":0,
"ccf1":"","ccf2":"","ecf1":"","ecf2":"",
"subscription":{"impi":"001010000009901@ims.mnc001.mcc001.3gppnetwork.org","service profiles":{"1":{"impus":{"1":"sip:001010000009901@ims.mnc001.mcc001.3gppnetwork.org"}}}},
"contacts":{"sip:001010000009901@10.62.0.10:5101;transport=udp":{"expires":3590,"client":"SIPp-VoLTE/1.0"}}}`

type fakeRPC map[string]string

func (f fakeRPC) KamailioRPC(_ context.Context, role, method string, params ...any) (json.RawMessage, error) {
	if role != "scscf" || method != "ulscscf.showimpu" {
		return nil, errors.New("unexpected call")
	}
	v, ok := f[params[0].(string)]
	if !ok {
		return json.RawMessage(""), nil // the IMPU is not held: no answer
	}
	return json.RawMessage(v), nil
}

func TestReadRegistration(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	impus := IMPUs("001010000009901", "ims.mnc001.mcc001.3gppnetwork.org", []string{"15550009901"})

	r := ReadRegistration(context.Background(), fakeRPC{impus[0]: showIMPU}, impus, now)
	if !r.Available || r.State != "registered" || r.IMPU != impus[0] || len(r.Contacts) != 1 {
		t.Fatalf("registered: %+v", r)
	}
	if c := r.Contacts[0]; c.ExpiresIn != 3590 || c.Client != "SIPp-VoLTE/1.0" || c.Contact != "sip:001010000009901@10.62.0.10:5101;transport=udp" {
		t.Fatalf("contact: %+v", c)
	}

	// Found by a later identity.
	r = ReadRegistration(context.Background(), fakeRPC{impus[2]: `{"impu":"tel:+15550009901","state":"unregistered","contacts":{}}`}, impus, now)
	if !r.Available || r.State != "unregistered" || r.IMPU != "tel:+15550009901" || len(r.Contacts) != 0 {
		t.Fatalf("unregistered: %+v", r)
	}

	r = ReadRegistration(context.Background(), fakeRPC{}, impus, now)
	if !r.Available || r.State != "not_registered" || r.IMPU != "" || r.Contacts == nil {
		t.Fatalf("none: %+v", r)
	}
}

// The S-CSCF's view a de-registration starts from: identities with phones
// bound count, an unregistered one (no phone) does not, and an S-CSCF that
// does not answer is reported as not checked.
func TestRegisteredAt(t *testing.T) {
	impus := IMPUs("001010000009901", "ims.mnc001.mcc001.3gppnetwork.org", []string{"15550009901"})
	held, ok, why := registeredAt(context.Background(), fakeRPC{
		impus[0]: showIMPU,
		impus[2]: `{"impu":"tel:+15550009901","state":"unregistered","contacts":{}}`,
	}, impus)
	if !ok || why != "" || !reflect.DeepEqual(held, []string{impus[0]}) {
		t.Fatalf("held %v ok %v why %q", held, ok, why)
	}
	// The implicit registration set as the S-CSCF holds it (the reference lab): the
	// P-CSCF's reg-event subscription is on sip:15550009901@, a form
	// IMPUs does not build.
	set := `{"impu":"sip:001010000009901@ims.mnc001.mcc001.3gppnetwork.org","state":"registered",
"subscription":{"impi":"001010000009901@ims.mnc001.mcc001.3gppnetwork.org","service profiles":{"1":{"impus":{
"1":"sip:15550009901@ims.mnc001.mcc001.3gppnetwork.org","2":"tel:15550009901","10":"sip:x@ims.mnc001.mcc001.3gppnetwork.org",
"3":"sip:001010000009901@ims.mnc001.mcc001.3gppnetwork.org"}}}},
"contacts":{"sip:001010000009901@10.46.0.2:40751;transport=UDP":{"expires":7195,"client":"SIPp-VoLTE/1.0"}}}`
	held, _, _ = registeredAt(context.Background(), fakeRPC{impus[0]: set}, impus)
	want := []string{impus[0], "sip:15550009901@ims.mnc001.mcc001.3gppnetwork.org", "tel:15550009901", "sip:x@ims.mnc001.mcc001.3gppnetwork.org"}
	if !reflect.DeepEqual(held, want) {
		t.Fatalf("implicit set: %v", held)
	}
	held, ok, _ = registeredAt(context.Background(), fakeRPC{}, impus)
	if !ok || len(held) != 0 {
		t.Fatalf("none: held %v ok %v", held, ok)
	}
	held, ok, why = registeredAt(context.Background(), downRPC{}, impus)
	if ok || len(held) != 0 || why == "" {
		t.Fatalf("down: held %v ok %v why %q", held, ok, why)
	}
}

type downRPC struct{}

func (downRPC) KamailioRPC(context.Context, string, string, ...any) (json.RawMessage, error) {
	return nil, errors.New("kamailio_scscf is not answering")
}

func TestDeregisterMode(t *testing.T) {
	s := &Service{}
	if _, err := s.Deregister(context.Background(), "001010000009901", DeregisterInput{Mode: "later"}, nil, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad mode: %v", err)
	}
}
