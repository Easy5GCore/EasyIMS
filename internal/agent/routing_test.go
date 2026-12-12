package agent

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func TestRedactFRR(t *testing.T) {
	in := `key chain EASYIMS-OSPF-vlan100
 key 1
  cryptographic-algorithm hmac-sha-256
  key-string S3cretKey!
 exit
exit
key chain other
 key 2
  key-string foreign
 exit
exit
interface eth0
 ip ospf message-digest-key 7 md5 Md5Secret
 ip ospf authentication-key plainpw
exit
router bgp 65010
 neighbor 10.0.100.1 password BgpPw1
 neighbor 2001:db8::1 password BgpPw2
exit
2026-12-12 21:15:15,271  INFO: Executed "router bgp 65010 neighbor 10.0.100.1 password BgpPw1"`
	out := redactFRR(in)
	for _, secret := range []string{"S3cretKey!", "foreign", "Md5Secret", "plainpw", "BgpPw1", "BgpPw2"} {
		if strings.Contains(out, secret) {
			t.Errorf("%q survived redaction:\n%s", secret, out)
		}
	}
	for _, want := range []string{
		"  key-string «secret:network.routing.ospf.vlan100»",
		"  key-string «secret:redacted»",
		" ip ospf message-digest-key 7 md5 «secret:network.routing.ospf.eth0»",
		" neighbor 10.0.100.1 password «secret:network.routing.bgp.10.0.100.1»",
		" neighbor 2001:db8::1 password «secret:network.routing.bgp.2001-db8--1»",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("redacted text lacks %q:\n%s", want, out)
		}
	}
	// The placeholders are the renderer's: names line up with the API's.
	if agentapi.RoutingSecretName("bgp", "2001:db8::1") != "network.routing.bgp.2001-db8--1" {
		t.Error("secret names changed")
	}
}

func TestRedactFRRReloadOutput(t *testing.T) {
	b, err := os.ReadFile("../agentapi/testdata/frr-reload-test.txt")
	if err != nil {
		t.Fatal(err)
	}
	out := redactFRR(string(b))
	for _, secret := range []string{"OldSecret1", "NewPw1", "NewKey2"} {
		if strings.Contains(out, secret) {
			t.Errorf("%q survived redaction", secret)
		}
	}
	add, _ := agentapi.ParseFRRReload(out)
	if !slices.Contains(add, "router bgp 65010 > neighbor 10.0.100.1 password «secret:network.routing.bgp.10.0.100.1»") {
		t.Errorf("parsed redacted delta: %q", add)
	}
}

func TestRoutingQueryArgs(t *testing.T) {
	for _, c := range []struct {
		kind, v string
		ok      bool
	}{
		{"addr", "10.0.100.1", true},
		{"addr", "2001:db8::1", true},
		{"addr", "2001:DB8::1", false},
		{"addr", "10.0.100.1 json; write", false},
		{"addr", "fe80::1%eth0", false},
		{"view", "received-routes", true},
		{"view", "routes json", false},
		{"dir", "in", true},
		{"dir", "both", false},
	} {
		if got := validQueryArg(c.kind, c.v); got != c.ok {
			t.Errorf("%s %q: got %v", c.kind, c.v, got)
		}
	}
	if _, ok := routingQueries["configure"]; ok {
		t.Error("configure must not be a query")
	}
	for name, q := range routingQueries {
		args := make([]string, len(q.args))
		for i, k := range q.args {
			args[i] = map[string]string{"addr": "10.0.0.1", "view": "routes", "dir": "in"}[k]
		}
		for _, c := range q.build(args) {
			if !strings.HasPrefix(c, "show ") && !strings.HasPrefix(c, "clear bgp ") {
				t.Errorf("%s builds %q", name, c)
			}
		}
	}
}

func TestStripRoutingRules(t *testing.T) {
	rules := "table inet easyims {\n chain input {\n  " + agentapi.RoutingFirewallBegin + "\n  ip saddr @bgp_peers4 tcp dport 179 accept\n  " + agentapi.RoutingFirewallEnd + "\n  tcp dport 22 accept\n }\n}\n"
	out, found := stripRoutingRules(rules)
	if !found || strings.Contains(out, "179") || !strings.Contains(out, "dport 22 accept") {
		t.Errorf("found %v:\n%s", found, out)
	}
	if _, found := stripRoutingRules("table inet easyims {}\n"); found {
		t.Error("nothing to strip")
	}
}

func TestDaemonsOn(t *testing.T) {
	got := daemonsOn("bgpd=yes\nospfd=no\nbfdd=yes\nvtysh_enable=yes\nzebra_options=\"  -A 127.0.0.1 -s 90000000\"\n")
	if !slices.Equal(got, []string{"watchfrr", "zebra", "mgmtd", "staticd", "bgpd", "bfdd"}) {
		t.Errorf("daemons: %v", got)
	}
}

func TestDroppedInterfaces(t *testing.T) {
	running := "frr version 10.5.1\n!\ninterface eth0\n ip ospf area 0.0.0.51\nexit\n!\ninterface rtlab0\n ip ospf area 0.0.0.51 10.199.250.1\n ip ospf passive 10.199.250.1\nexit\n!\nrouter bgp 65010\n neighbor 10.0.0.1 interface remote-as external\nexit\n"
	file := "frr defaults traditional\n!\ninterface eth0\n ip ospf area 0.0.0.51\nexit\n!\nrouter bgp 65010\nexit\n"
	if got := droppedInterfaces(running, file); !slices.Equal(got, []string{"rtlab0"}) {
		t.Errorf("got %q, want [rtlab0]", got)
	}
	if got := droppedInterfaces(file, file); len(got) != 0 {
		t.Errorf("same config: got %q", got)
	}
}
