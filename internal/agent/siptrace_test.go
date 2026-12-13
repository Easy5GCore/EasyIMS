package agent

import (
	"reflect"
	"testing"
)

// The P-CSCF script reads $shv(trace_on) before it reports N5 to the
// trace; pv.shvSet takes name, type and value.
func TestTraceFlagParams(t *testing.T) {
	if got := traceFlagParams(true); !reflect.DeepEqual(got, []any{"trace_on", "int", 1}) {
		t.Errorf("on: %v", got)
	}
	if got := traceFlagParams(false); !reflect.DeepEqual(got, []any{"trace_on", "int", 0}) {
		t.Errorf("off: %v", got)
	}
	if !traceFlagRoles["pcscf"] || traceFlagRoles["icscf"] || traceFlagRoles["scscf"] {
		t.Error("only the P-CSCF has the variable")
	}
}

// The API asks for the P-CSCF's n5_reg and ue_acc tables by name.
func TestN5RegTableFixup(t *testing.T) {
	if dbFixups["pcscf_n5_reg_table"] == nil {
		t.Fatal("no pcscf_n5_reg_table fixup")
	}
	if dbFixups["pcscf_ue_acc_table"] == nil {
		t.Fatal("no pcscf_ue_acc_table fixup")
	}
}
