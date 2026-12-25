package configengine

import "testing"

func TestHAOwnedFilesAreNotManaged(t *testing.T) {
	var mariadb Component
	for _, c := range DefaultComponents() {
		if c.Name == "mariadb" {
			mariadb = c
		}
	}
	e := &Engine{}
	ok, err := e.managed(t.Context(), mariadb, "/etc/mysql/mariadb.conf.d/70-easyims-ha.cnf")
	if err != nil || ok {
		t.Fatalf("the HA drop-in is managed: %v %v", ok, err)
	}
	if ok, _ := e.managed(t.Context(), mariadb, "/etc/mysql/mariadb.conf.d/50-server.cnf"); !ok {
		t.Fatal("the component's own files must stay managed")
	}
}
