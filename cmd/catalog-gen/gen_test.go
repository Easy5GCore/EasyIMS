package main

import (
	"os"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/catalog"
)

// The fixtures in testdata are excerpts of the pinned upstream sources.

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func byKey(es []catalog.Entry) map[string]catalog.Entry {
	m := map[string]catalog.Entry{}
	for _, e := range es {
		finalize(&e)
		m[e.Key] = e
	}
	return m
}

var testEntities = map[string]string{"kamailio": "Kamailio", "adminguide": "Admin Guide"}

func TestModuleParamsTM(t *testing.T) {
	es, err := moduleParams("tm", []byte(read(t, "tm_params.xml")), testEntities)
	if err != nil {
		t.Fatal(err)
	}
	m := byKey(es)
	e, ok := m["modparam:tm:fr_timer"]
	if !ok {
		t.Fatalf("fr_timer missing: %v", m)
	}
	if e.Type != catalog.TypeInt || e.Default != "30000" || e.DefaultText != "30000 ms (30 seconds)" || e.Unit != "ms" {
		t.Errorf("fr_timer = %+v", e)
	}
	if !strings.HasPrefix(e.Description, "This timer is used for all SIP requests.") || strings.Contains(e.Description, "<") {
		t.Errorf("description = %q", e.Description)
	}
	if e.Example != `modparam("tm", "fr_timer", 10000)` {
		t.Errorf("example = %q", e.Example)
	}
	if e.URL != "https://www.kamailio.org/docs/modules/6.0.x/modules/tm.html#tm.p.fr_timer" || e.Impact != catalog.ImpactRestart {
		t.Errorf("url/impact = %s %s", e.URL, e.Impact)
	}
	if e, ok := m["modparam:tm:fr_inv_timer"]; !ok || e.Default != "120000" {
		t.Errorf("fr_inv_timer = %+v", e)
	}
}

func TestModuleParamsSkipFunctions(t *testing.T) {
	es, err := moduleParams("ims_ipsec_pcscf", []byte(read(t, "ims_ipsec_pcscf_admin.xml")), testEntities)
	if err != nil {
		t.Fatal(err)
	}
	m := byKey(es)
	if len(m) != 3 {
		t.Errorf("want 3 parameters, got %d: %v", len(m), m)
	}
	e := m["modparam:ims_ipsec_pcscf:ipsec_client_port"]
	if e.Type != catalog.TypeInt || e.Default != "5062" || !strings.HasSuffix(e.URL, "/ims_ipsec_pcscf.html") {
		t.Errorf("ipsec_client_port = %+v", e)
	}
	if e := m["modparam:ims_ipsec_pcscf:ipsec_listen_addr"]; e.Type != catalog.TypeString {
		t.Errorf("ipsec_listen_addr = %+v", e)
	}
	for k := range m {
		if strings.Contains(k, "ipsec_create") {
			t.Error("function documented as parameter")
		}
	}
	// A function section with a parameter-style id ("dialplan.p.dp_replace")
	// is not a parameter.
	es, _ = moduleParams("dialplan", []byte(read(t, "dialplan_admin.xml")), testEntities)
	if len(es) != 0 {
		t.Errorf("dialplan functions parsed as parameters: %v", es)
	}
}

func TestCoreParams(t *testing.T) {
	m := byKey(coreParams(read(t, "core.md")))
	if len(m) != 8 {
		keys := []string{}
		for k := range m {
			keys = append(keys, k)
		}
		t.Errorf("want 8 core parameters, got %v", keys)
	}
	if e := m["core:children"]; e.Type != catalog.TypeInt || e.Default != "8" || e.Example != "children=16" || e.Group != "Core parameters" {
		t.Errorf("children = %+v", e)
	}
	if e := m["core:alias"]; !e.Multi || len(e.Aliases) != 1 || e.Aliases[0] != "domain" {
		t.Errorf("alias = %+v", e)
	}
	if e := m["core:loadpath"]; len(e.Aliases) != 1 || e.Aliases[0] != "mpath" || e.Type != catalog.TypeString {
		t.Errorf("loadpath = %+v", e)
	}
	if e := m["core:sip_warning"]; e.Type != catalog.TypeBool || e.Default != "0" || !strings.HasSuffix(e.URL, "#sip_warning-noisy-feedback") {
		t.Errorf("sip_warning = %+v", e)
	}
	// One heading documents four parameters with different defaults.
	if e := m["core:dns_tcp_pref"]; e.Default != "20" || e.Group != "DNS parameters" || len(e.Aliases) != 1 || e.Aliases[0] != "dns_tcp_preference" {
		t.Errorf("dns_tcp_pref = %+v", e)
	}
	if e := m["core:dns_udp_pref"]; e.Default != "30" {
		t.Errorf("dns_udp_pref = %+v", e)
	}
	if _, ok := m["core:add_local_rport"]; ok {
		t.Error("core function parsed as parameter")
	}
}

func TestRtpengineDocs(t *testing.T) {
	opts := rtpengineOptionTable(read(t, "rtpengine_options.c"))
	if o := opts["interface"]; o.typ != catalog.TypeList || !o.multi {
		t.Errorf("interface option = %+v", o)
	}
	es := rtpengineDocs(read(t, "rtpengine.md"), opts, rtpengineSubsystems(read(t, "rtpengine_loglevels.h")))
	m := byKey(es)
	if _, ok := m["ini:rtpengine.help"]; ok {
		t.Error("command-line-only option included")
	}
	if e := m["ini:rtpengine.port-min"]; e.Default != "30000" || e.Type != catalog.TypeInt {
		t.Errorf("port-min = %+v", e)
	}
	if e := m["ini:rtpengine.port-max"]; e.Default != "40000" {
		t.Errorf("port-max = %+v", e)
	}
	if e := m["ini:rtpengine.no-fallback"]; e.Type != catalog.TypeBool || e.Default != "false" {
		t.Errorf("no-fallback = %+v", e)
	}
	if e := m["ini:rtpengine.log-facility"]; e.Default != "daemon" {
		t.Errorf("log-facility (spelled log-facilty in the manual) = %+v", e)
	}
	if e := m["ini:rtpengine.endpoint-learning"]; e.Type != catalog.TypeEnum || len(e.Values) != 4 || e.Values[0] != "delayed" {
		t.Errorf("endpoint-learning = %+v", e)
	}
	if e := m["ini:rtpengine.ng-client-timeout"]; e.Default != "50" {
		t.Errorf("ng-client-timeout = %+v", e)
	}
	if e := m["ini:rtpengine.ng-client-retries"]; e.Default != "5" {
		t.Errorf("ng-client-retries = %+v", e)
	}
	if e := m["ini:rtpengine.log-level-internals"]; e.Type != catalog.TypeInt || e.DefaultText != "disabled" {
		t.Errorf("log-level-internals = %+v", e)
	}
	if len(es) != 8+13 {
		t.Errorf("got %d entries", len(es))
	}
}

func TestPyHSSConfig(t *testing.T) {
	es, err := pyhssConfig(read(t, "pyhss_config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m := byKey(es)
	if e := m["yaml:hss.transport"]; e.Type != catalog.TypeString || e.Default != "TCP" || !strings.Contains(e.Description, `"TCP" and "SCTP" are valid options`) {
		t.Errorf("transport = %+v", e)
	}
	if e := m["yaml:hss.bind_ip"]; e.Type != catalog.TypeList || e.Default != `["127.0.0.1"]` {
		t.Errorf("bind_ip = %+v", e)
	}
	if e := m["yaml:hss.client_socket_timeout"]; e.Type != catalog.TypeInt || e.Unit != "s" {
		t.Errorf("client_socket_timeout = %+v", e)
	}
	if e := m["yaml:hss.sctp.rtoMax"]; e.Description != "SCTP Socket Parameters" {
		t.Errorf("block comment not inherited: %+v", e)
	}
	if e := m["yaml:hss.gsup.ussd.codes"]; e.Type != catalog.TypeList {
		t.Errorf("list of mappings = %+v", e)
	}
	if _, ok := m["yaml:hss.gsup.ussd.codes.msg"]; ok {
		t.Error("keys inside a list of mappings documented as settings")
	}
	if e := m["yaml:eir.imsi_imei_logging"]; e.Description != "Store current IMEI / IMSI pair in backend" {
		t.Errorf("inline comment = %q", e.Description)
	}
	// Commented-out examples are settings without a default.
	if e := m["yaml:eir.tac_database_csv"]; e.Default != "" || e.Example != "/etc/pyhss/tac_database.csv" {
		t.Errorf("tac_database_csv = %+v", e)
	}
	if e := m["yaml:database.password"]; !e.Secret || e.Default != "" || e.Example != "password" {
		t.Errorf("database.password = %+v", e)
	}
	if e := m["yaml:database.db_type"]; e.Default != "sqlite" {
		t.Errorf("db_type = %+v", e)
	}
	for k := range m {
		if strings.Contains(k, "Note") || strings.Contains(k, " ") {
			t.Errorf("prose parsed as key: %s", k)
		}
	}

	extra := pyhssCodeKeys(map[string]string{"services/x.py": read(t, "pyhss_code.py")}, es)
	em := byKey(extra)
	if e := em["yaml:hss.diameter_service_workers"]; e.Type != catalog.TypeInt || e.Default != "10" {
		t.Errorf("code-only key = %+v", e)
	}
	if e := em["yaml:redis.useUnixSocket"]; e.Type != catalog.TypeBool || e.Default != "false" {
		t.Errorf("useUnixSocket = %+v", e)
	}
	m = byKey(es)
	if !strings.Contains(m["yaml:api.page_size"].Description, "falls back to 100") {
		t.Errorf("code fallback not noted: %q", m["yaml:api.page_size"].Description)
	}
	// The code disagrees on geored.enabled's fallback: no note.
	if strings.Contains(m["yaml:geored.enabled"].Description, "falls back") {
		t.Errorf("conflicting fallbacks noted: %q", m["yaml:geored.enabled"].Description)
	}
}

func TestDefaultValue(t *testing.T) {
	cases := map[string]string{
		"30000 ms (30 seconds)":             "30000",
		"“NULL” (disable DB support)":       "",
		"\"/etc/kamailio/dispatcher.list\"": "/etc/kamailio/dispatcher.list",
		"empty":                             "",
		"yes":                               "1",
		"OS specific":                       "",
		"0x3d (61)":                         "0x3d",
	}
	for in, want := range cases {
		if got := defaultValue(in); got != want {
			t.Errorf("defaultValue(%q) = %q, want %q", in, got, want)
		}
	}
	if got := sentence("0) a 'Warning' header is added"); got != "0" {
		t.Errorf("sentence = %q", got)
	}
}

func TestSourceParams(t *testing.T) {
	code := map[string][]byte{}
	for _, f := range []string{"ims_registrar_scscf_mod.c", "config.c"} {
		code[f] = []byte(read(t, "ims_registrar_scscf/"+f))
	}
	ps := sourceParams(code)
	m := map[string]srcParam{}
	for _, p := range ps {
		m[p.name] = p
	}
	if len(ps) != 43 {
		t.Errorf("want 43 exported parameters, got %d", len(ps))
	}
	cases := []struct{ name, typ, def string }{
		{"max_contacts", "int", "0"},      // designated initializer of default_registrar_cfg
		{"em_max_expires", "int", "3600"}, // same
		{"default_q", "int", ""},          // Q_UNSPECIFIED is defined outside the module
		{"error_reply_code", "int", "500"},
		{"cxdx_dest_realm", "string", "ims.smilecoms.com"}, // str_init("...")
		{"cxdx_forced_peer", "string", ""},                 // {0, 0}
		{"realm_prefix", "string", ""},
	}
	for _, c := range cases {
		p, ok := m[c.name]
		if !ok || p.typ != c.typ || p.def != c.def {
			t.Errorf("%s = %+v, want type %s default %q", c.name, p, c.typ, c.def)
		}
	}
	if p := m["max_contacts"]; p.file != "ims_registrar_scscf_mod.c" || p.line != 104 {
		t.Errorf("max_contacts location = %s:%d", p.file, p.line)
	}
}

func TestModuleOverviewAndCustomParam(t *testing.T) {
	ov := moduleOverview("ims_ipsec_pcscf", map[string][]byte{"ims_ipsec_pcscf_admin.xml": []byte(read(t, "ims_ipsec_pcscf_admin.xml"))}, testEntities)
	if !strings.Contains(ov, "IPSec") || strings.Contains(ov, "ipsec_client_port") {
		t.Errorf("overview = %q", ov)
	}
	e, ok := customGlobalParam(read(t, "core.md"))
	if !ok || !e.Pattern || e.Key != "core:group.variable" || !strings.Contains(e.Description, "changed at runtime") || e.Example != `pstn.gw_ip = "1.2.3.4" desc "PSTN GW Address"` {
		t.Errorf("custom global parameter = %+v", e)
	}
}
