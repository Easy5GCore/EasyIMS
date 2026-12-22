package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

const haNodeYAML = `id: b
hostname: core-b
management: 192.0.2.231
transit: 198.51.100.231
loopback: 203.0.113.30
link: 203.0.113.31
peer:
  id: a
  hostname: core-a
  management: 192.0.2.229
  transit: 198.51.100.229
  loopback: 203.0.113.47
  link: 203.0.113.48
`

func useNode(t *testing.T, yaml string) {
	t.Helper()
	old := haNodePath
	t.Cleanup(func() { haNodePath = old })
	haNodePath = filepath.Join(t.TempDir(), "node.yaml")
	if yaml != "" {
		if err := os.WriteFile(haNodePath, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

const floatingDummy = "[Match]\nName=dummy-amf\n\n[Network]\nConfigureWithoutCarrier=yes\nAddress=192.0.2.32/32\n"

func TestHACheckNetOnASingleNodeChangesNothing(t *testing.T) {
	useNode(t, "")
	files := []agentapi.NetFile{{Name: "05-easyims-dummy-amf.network", Content: floatingDummy}}
	if err := haCheckNet(files, &agentapi.NetRouting{Enabled: true, FRRConf: " ospf router-id 10.9.9.9\n"}); err != nil {
		t.Fatal(err)
	}
	if got := string(haScrub([]byte(floatingDummy))); got != floatingDummy {
		t.Fatal("a single node's restored file was changed")
	}
}

func TestHACheckNet(t *testing.T) {
	useNode(t, haNodeYAML)
	err := haCheckNet([]agentapi.NetFile{{Name: "05-easyims-dummy-amf.network", Content: floatingDummy}}, nil)
	if err == nil || !strings.Contains(err.Error(), "must not be persistent") {
		t.Fatalf("a floating address in a persistent file: %v", err)
	}
	err = haCheckNet([]agentapi.NetFile{{Name: "05-easyims-ens19.network", Content: "[Network]\nAddress=198.51.100.229/24\n"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "peer") {
		t.Fatalf("the peer's transit address: %v", err)
	}
	if err := haCheckNet(nil, &agentapi.NetRouting{Enabled: true, FRRConf: " bgp router-id 198.51.100.229\n"}); err == nil {
		t.Fatal("the peer's router ID")
	}
	ok := []agentapi.NetFile{{Name: "05-easyims-ens19.network", Content: "[Network]\nAddress=198.51.100.231/24\n"}}
	if err := haCheckNet(ok, &agentapi.NetRouting{Enabled: true, FRRConf: " bgp router-id 198.51.100.231\n"}); err != nil {
		t.Fatal(err)
	}
	useNode(t, "id: nope\n")
	if err := haCheckNet(ok, nil); err == nil {
		t.Fatal("an unusable node.yaml must refuse the change")
	}
}

// net-guard and every rollback write the snapshot back through haScrub.
func TestHAScrubRestoredSnapshot(t *testing.T) {
	useNode(t, haNodeYAML)
	got := string(haScrub([]byte(floatingDummy + "Address=203.0.113.30/32\n")))
	if strings.Contains(got, "192.0.2.32") || !strings.Contains(got, "Address=203.0.113.30/32") {
		t.Fatalf("restored file:\n%s", got)
	}
}

func TestAdvancedLines(t *testing.T) {
	conf := "router ospf\nexit\n!\n! Advanced (entered in EasyIMS)\nlog stdout\n ip route 192.0.2.0/24 blackhole\n!\n"
	got := advancedLines(conf)
	if len(got) != 2 || got[0] != "log stdout" || got[1] != "ip route 192.0.2.0/24 blackhole" {
		t.Fatalf("%q", got)
	}
	if advancedLines("router ospf\n") != nil {
		t.Fatal("no advanced lines expected")
	}
}

func TestHAManagedUnit(t *testing.T) {
	useNode(t, "")
	if haManagedUnit("open5gs-amfd.service") {
		t.Fatal("a single node manages no unit through the target")
	}
}
