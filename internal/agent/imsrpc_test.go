package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// htable.dump may read only the P-CSCF's access tables, one at a time.
func TestKamRPCHTableAllowList(t *testing.T) {
	s := &Server{}
	for _, req := range []agentapi.KamailioRPCRequest{
		{Role: "pcscf", Method: "htable.dump"},
		{Role: "pcscf", Method: "htable.dump", Params: []any{"n5_reg"}},
		{Role: "pcscf", Method: "htable.dump", Params: []any{"ue_acc", "wifi_bad_apn"}},
		{Role: "scscf", Method: "htable.dump", Params: []any{"ue_acc"}},
		{Role: "pcscf", Method: "htable.sets", Params: []any{"ue_acc", "x", "y"}},
		{Role: "pcscf", Method: "htable.delete", Params: []any{"ue_acc", "x"}},
	} {
		_, err := s.kamRPC(context.Background(), req)
		var be badReq
		if !errors.As(err, &be) {
			t.Errorf("%+v: %v", req, err)
		}
	}
	for _, name := range []string{"ue_acc", "ue_access", "wifi_bad_apn"} {
		if !kamTables["pcscf"][name] {
			t.Errorf("%s not readable", name)
		}
	}
}
