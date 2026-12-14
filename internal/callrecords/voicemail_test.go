package callrecords

import (
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// A call answered by the voicemail instance carries dir=vm (the S-CSCF saw
// the voicemail address in the 200's Contact): an on-net call with the
// voicemail flag.
func TestVoicemailCall(t *testing.T) {
	a := inv(1, t0+5, "200")
	a.Dir = "vm"
	bye := agentapi.AccountingRow{ID: 2, Method: "BYE", SIPCode: "200", Time: t0 + 20}
	r := derive(t, Lines{Acc: []agentapi.AccountingRow{a, bye}})
	if !r.Voicemail || r.Direction != DirOnNet || r.Result != ResultAnswered {
		t.Fatalf("%+v", r)
	}
}
