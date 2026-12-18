package api

import (
	"reflect"
	"testing"

	"github.com/paulmataruso/easyims/internal/osupdate"
)

func TestClassifyOSUpdates(t *testing.T) {
	known := map[string][3]string{
		"mariadb.service":        {"mariadb", "MariaDB", "host"},
		"kamailio-pcscf.service": {"pcscf", "P-CSCF", "ims"},
		"kamailio-scscf.service": {"scscf", "S-CSCF", "ims"},
		"frr.service":            {"network", "FRR", "host"},
		"easyims-api.service":    {"easyims", "EasyIMS", "management"},
	}
	rep := osupdate.ParseBatch("NEEDRESTART-SVC: kamailio-pcscf.service\nNEEDRESTART-SVC: mariadb.service\nNEEDRESTART-SVC: dbus.service\n" +
		"NEEDRESTART-SVC: frr.service\nNEEDRESTART-SVC: easyims-api.service\nNEEDRESTART-SVC: kamailio-scscf.service\n")
	out := classifyOSUpdates(rep, known)
	if want := []string{"mariadb.service", "kamailio-scscf.service", "kamailio-pcscf.service"}; !reflect.DeepEqual(out.RestartOrder, want) {
		t.Fatalf("order %v, want %v", out.RestartOrder, want)
	}
	by := map[string]OSUpdateUnit{}
	for _, u := range out.Units {
		by[u.Unit] = u
	}
	if !by["mariadb.service"].Restartable || by["dbus.service"].Managed || by["dbus.service"].Note == "" {
		t.Fatalf("units %+v", by)
	}
	if by["frr.service"].Restartable || by["frr.service"].Note == "" || by["easyims-api.service"].Restartable {
		t.Fatalf("frr/api must be left out: %+v", by)
	}
}

func TestPickRestartUnits(t *testing.T) {
	allowed := []string{"mariadb.service", "kamailio-scscf.service", "kamailio-pcscf.service"}
	if got, err := pickRestartUnits(allowed, nil); err != nil || !reflect.DeepEqual(got, allowed) {
		t.Fatalf("%v %v", got, err)
	}
	got, err := pickRestartUnits(allowed, []string{"kamailio-pcscf.service", "mariadb.service"})
	if err != nil || !reflect.DeepEqual(got, []string{"mariadb.service", "kamailio-pcscf.service"}) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := pickRestartUnits(allowed, []string{"ssh.service"}); err == nil {
		t.Fatal("an unlisted unit was accepted")
	}
	if _, err := pickRestartUnits(nil, nil); err == nil {
		t.Fatal("nothing to restart must be an error")
	}
}
