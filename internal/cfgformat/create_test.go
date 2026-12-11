package cfgformat

import (
	"strings"
	"testing"
)

const kamCfg = `#!KAMAILIO
# P-CSCF test script
#!define WITH_TCP
#!ifdef WITH_RX
#!define RX_FLAG 1
#!endif
children=4

loadmodule "tm.so"
loadmodule "sl.so"
#!ifdef WITH_TLS
loadmodule "tls.so"
#!endif
#!ifdef WITH_IPSEC
loadmodule "ims_ipsec_pcscf.so"
#!endif

# ----- module parameters -----
modparam("tm", "fr_timer", 10000)
#!ifdef WITH_IPSEC
modparam("ims_ipsec_pcscf", "ipsec_max_connections", 10)
#!endif
#!ifdef WITH_DEBUG
modparam("tm", "auto_inv_100", 0)
#!endif

request_route {
	t_relay();
}
`

func lineOf(t *testing.T, content, needle string) int {
	t.Helper()
	for i, l := range strings.Split(content, "\n") {
		if strings.Contains(l, needle) {
			return i + 1
		}
	}
	t.Fatalf("%q not found in:\n%s", needle, content)
	return 0
}

func settingByKey(t *testing.T, st []Setting, key string) Setting {
	t.Helper()
	for _, s := range st {
		if s.Key == key {
			return s
		}
	}
	t.Fatalf("setting %s not found", key)
	return Setting{}
}

func TestKamailioCreateModparam(t *testing.T) {
	k := KamailioCfg{}
	// Unconditional module: after its last unconditional modparam (the one in
	// the WITH_DEBUG block is skipped), outside any #!ifdef.
	out, err := k.Apply(kamCfg, []Change{{Key: "modparam:tm:fr_inv_timer", Create: true, Enabled: true, Kind: "modparam", Section: "tm", Name: "fr_inv_timer", Value: "120000", Type: TypeInt}})
	if err != nil {
		t.Fatal(err)
	}
	if lineOf(t, out, `"fr_inv_timer", 120000)`) != lineOf(t, out, `"fr_timer", 10000)`)+1 {
		t.Errorf("fr_inv_timer not placed after fr_timer:\n%s", out)
	}
	st, _ := k.Parse(out)
	if s := settingByKey(t, st, "modparam:tm:fr_inv_timer"); len(s.Condition) != 0 || s.Value != "120000" || !s.Enabled {
		t.Errorf("new modparam = %+v", s)
	}

	// A module without modparams: right after its loadmodule line.
	out, err = k.Apply(kamCfg, []Change{{Key: "modparam:sl:bind_tm", Create: true, Enabled: true, Kind: "modparam", Section: "sl", Name: "bind_tm", Value: "1", Type: TypeInt}})
	if err != nil {
		t.Fatal(err)
	}
	if lineOf(t, out, `modparam("sl", "bind_tm", 1)`) != lineOf(t, out, `loadmodule "sl.so"`)+1 {
		t.Errorf("bind_tm not placed after loadmodule sl:\n%s", out)
	}
	st, _ = k.Parse(out)
	if s := settingByKey(t, st, "modparam:sl:bind_tm"); len(s.Condition) != 0 {
		t.Errorf("bind_tm inside a condition: %v", s.Condition)
	}

	// A conditionally loaded module: inside the same condition.
	out, err = k.Apply(kamCfg, []Change{{Key: "modparam:tls:config", Create: true, Enabled: true, Kind: "modparam", Section: "tls", Name: "config", Value: "/etc/kamailio/tls.cfg", Type: TypeString}})
	if err != nil {
		t.Fatal(err)
	}
	st, _ = k.Parse(out)
	if s := settingByKey(t, st, "modparam:tls:config"); len(s.Condition) != 1 || s.Condition[0] != "WITH_TLS" || s.Value != "/etc/kamailio/tls.cfg" {
		t.Errorf("tls config = %+v\n%s", s, out)
	}
	if !strings.Contains(out, `modparam("tls", "config", "/etc/kamailio/tls.cfg")`) {
		t.Errorf("string value not quoted:\n%s", out)
	}
	out, err = k.Apply(kamCfg, []Change{{Key: "modparam:ims_ipsec_pcscf:ipsec_client_port", Create: true, Enabled: true, Kind: "modparam", Section: "ims_ipsec_pcscf", Name: "ipsec_client_port", Value: "5100", Type: TypeInt}})
	if err != nil {
		t.Fatal(err)
	}
	if lineOf(t, out, "ipsec_client_port") != lineOf(t, out, "ipsec_max_connections")+1 {
		t.Errorf("ipsec_client_port not placed with the module's other WITH_IPSEC params:\n%s", out)
	}
	st, _ = k.Parse(out)
	if s := settingByKey(t, st, "modparam:ims_ipsec_pcscf:ipsec_client_port"); len(s.Condition) != 1 || s.Condition[0] != "WITH_IPSEC" {
		t.Errorf("ipsec_client_port condition = %v", s.Condition)
	}

	// A module this file doesn't load is refused.
	if _, err := k.Apply(kamCfg, []Change{{Key: "modparam:dispatcher:list_file", Create: true, Enabled: true, Kind: "modparam", Section: "dispatcher", Name: "list_file", Value: "x"}}); err == nil {
		t.Error("modparam for an unloaded module was accepted")
	}
	// The route block is untouched.
	if !strings.Contains(out, "request_route {\n\tt_relay();\n}") {
		t.Error("route block changed")
	}
}

func TestKamailioCreateCoreAndDefine(t *testing.T) {
	k := KamailioCfg{}
	out, err := k.Apply(kamCfg, []Change{
		{Key: "core:tcp_children", Create: true, Enabled: true, Kind: "core", Name: "tcp_children", Value: "8", Type: TypeInt},
		{Key: "define:WITH_NATPING", Create: true, Enabled: true, Kind: "define", Name: "WITH_NATPING", Type: TypeFlag},
		{Key: "define:CAPTURE_NODE", Create: true, Enabled: true, Kind: "define", Name: "CAPTURE_NODE", Value: "sip:127.0.0.1:9060", Type: TypeString},
		{Key: "loadmodule:dispatcher", Create: true, Enabled: true, Kind: "loadmodule", Name: "dispatcher"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if lineOf(t, out, "tcp_children=8") != lineOf(t, out, "children=4")+1 {
		t.Errorf("core param misplaced:\n%s", out)
	}
	// Defines go after the last unconditional define, not into #!ifdef WITH_RX.
	if lineOf(t, out, "#!define WITH_NATPING") != lineOf(t, out, "#!define WITH_TCP")+1 {
		t.Errorf("define misplaced:\n%s", out)
	}
	if !strings.Contains(out, `#!define CAPTURE_NODE "sip:127.0.0.1:9060"`) {
		t.Errorf("valued define not rendered:\n%s", out)
	}
	if lineOf(t, out, `loadmodule "dispatcher.so"`) != lineOf(t, out, `loadmodule "sl.so"`)+1 {
		t.Errorf("loadmodule misplaced:\n%s", out)
	}
	st, _ := k.Parse(out)
	for _, key := range []string{"core:tcp_children", "define:WITH_NATPING", "define:CAPTURE_NODE"} {
		if s := settingByKey(t, st, key); len(s.Condition) != 0 || !s.Enabled {
			t.Errorf("%s = %+v", key, s)
		}
	}
	// Substitutions.
	out, err = k.Apply(kamCfg, []Change{
		{Key: "substdef:UE_REGISTRATION_EXPIRES", Create: true, Enabled: true, Kind: "substdef", Name: "UE_REGISTRATION_EXPIRES", Value: "3600", Type: TypeString},
		{Key: "subst:NETWORKNAME", Create: true, Enabled: true, Kind: "subst", Name: "NETWORKNAME", Value: "ims.mnc001.mcc001.3gppnetwork.org"},
		{Key: "substdef:URL", Create: true, Enabled: true, Kind: "substdef", Name: "URL", Value: "sip:a!b@x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`#!substdef "!UE_REGISTRATION_EXPIRES!3600!g"`, `#!subst "!NETWORKNAME!ims.mnc001.mcc001.3gppnetwork.org!"`, `#!substdef "/URL/sip:a!b@x/g"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	st, _ = k.Parse(out)
	if s := settingByKey(t, st, "substdef:URL"); s.Value != "sip:a!b@x" {
		t.Errorf("substdef round trip = %+v", s)
	}
	if s := settingByKey(t, st, "subst:NETWORKNAME"); s.Value != "ims.mnc001.mcc001.3gppnetwork.org" {
		t.Errorf("subst round trip = %+v", s)
	}
	// A file without settings of the kind: after the leading comment.
	out, err = k.Apply("# site file\n// generated\nrequest_route {\n}\n", []Change{{Key: "core:debug", Create: true, Enabled: true, Kind: "core", Name: "debug", Value: "2", Type: TypeInt}})
	if err != nil {
		t.Fatal(err)
	}
	if lineOf(t, out, "debug=2") != 3 {
		t.Errorf("core param not placed after the header:\n%s", out)
	}
}

const yamlCfg = `## HSS Parameters
hss:
  transport: "TCP"
  # Port to listen on
  bind_port: 3868
  sctp:
    rtoMax: 5000
  # trailing comment of hss

api:
    page_size: 200 # comment

redis:
  host: localhost
`

func TestYAMLCreate(t *testing.T) {
	y := YAML{}
	out, err := y.Apply(yamlCfg, []Change{{Key: "yaml:hss.MCC", Create: true, Enabled: true, Value: "001", Type: TypeString}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "    rtoMax: 5000\n  MCC: \"001\"\n  # trailing comment of hss") {
		t.Errorf("hss.MCC misplaced:\n%s", out)
	}
	// Nested key under an existing mapping, keeping that block's indentation.
	out, err = y.Apply(yamlCfg, []Change{{Key: "yaml:api.enable_insecure_auc", Create: true, Enabled: true, Value: "false", Type: TypeBool}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "    page_size: 200 # comment\n    enable_insecure_auc: false\n") {
		t.Errorf("api key misplaced:\n%s", out)
	}
	// Missing parents are created.
	out, err = y.Apply(yamlCfg, []Change{{Key: "yaml:hss.roaming.inbound.reject_unknown_imsis_with", Create: true, Enabled: true, Value: "IMSI_UNKNOWN", Type: TypeString}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "  roaming:\n    inbound:\n      reject_unknown_imsis_with: IMSI_UNKNOWN\n") {
		t.Errorf("nested parents not created:\n%s", out)
	}
	// New top-level section at the end; lists in flow style.
	out, err = y.Apply(yamlCfg, []Change{
		{Key: "yaml:geored.endpoints", Create: true, Enabled: true, Value: `["http://a:8080", "http://b:8080"]`, Type: "list"},
		{Key: "yaml:geored.enabled", Create: true, Enabled: true, Value: "true", Type: TypeBool},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "redis:\n  host: localhost\ngeored:\n  endpoints: [\"http://a:8080\", \"http://b:8080\"]\n  enabled: true\n") {
		t.Errorf("top-level section misplaced:\n%s", out)
	}
	st, err := y.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if s := settingByKey(t, st, "yaml:geored.endpoints[1]"); s.Value != "http://b:8080" {
		t.Errorf("list item = %+v", s)
	}
	// Comments and the rest of the file are untouched.
	if !strings.Contains(out, "  # Port to listen on\n  bind_port: 3868\n") || !strings.HasPrefix(out, "## HSS Parameters\n") {
		t.Errorf("comments lost:\n%s", out)
	}
	// Existing keys and list paths are refused.
	if _, err := y.Apply(yamlCfg, []Change{{Key: "yaml:hss.sctp", Create: true, Value: "1", Type: TypeInt}}); err == nil {
		t.Error("creating an existing mapping key was accepted")
	}
	if _, err := y.Apply(yamlCfg, []Change{{Key: "yaml:hss.bind_ip[0]", Create: true, Value: "1.2.3.4"}}); err == nil {
		t.Error("creating a list item path was accepted")
	}
	if _, err := y.Apply(yamlCfg, []Change{{Key: "yaml:hss.bind_port.x", Create: true, Value: "1"}}); err == nil {
		t.Error("creating a key under a scalar was accepted")
	}
}

func TestINICreate(t *testing.T) {
	n := INI{}
	cfg := "[rtpengine]\n# media address\ninterface = 192.0.2.1\nport-min = 30000\n\n[other]\nx = 1\n"
	out, err := n.Apply(cfg, []Change{{Key: "ini:rtpengine.port-max", Create: true, Enabled: true, Section: "rtpengine", Name: "port-max", Value: "40000"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "port-min = 30000\nport-max = 40000\n\n[other]") {
		t.Errorf("port-max misplaced:\n%s", out)
	}
	st, _ := n.Parse(out)
	if s := settingByKey(t, st, "ini:rtpengine.port-max"); s.Value != "40000" || s.Section != "rtpengine" {
		t.Errorf("port-max = %+v", s)
	}
	out, err = n.Apply(cfg, []Change{{Key: "ini:new.k", Create: true, Enabled: true, Section: "new", Name: "k", Value: "v"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out, "x = 1\n\n[new]\nk = v\n") {
		t.Errorf("new section not appended:\n%s", out)
	}
}
