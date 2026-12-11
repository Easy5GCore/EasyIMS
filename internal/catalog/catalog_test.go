package catalog

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/cfgformat"
)

func mustDefault(t *testing.T) *Catalog {
	t.Helper()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDefaultCatalogLoads(t *testing.T) {
	c := mustDefault(t)
	for _, name := range []string{Kamailio, PyHSS, Rtpengine} {
		p := c.Project(name)
		if p == nil || len(p.Entries) == 0 {
			t.Fatalf("project %s missing or empty", name)
		}
		seen := map[string]bool{}
		for _, e := range p.Entries {
			if e.Key == "" || e.Name == "" || e.Type == "" || e.Kind == "" {
				t.Errorf("%s: incomplete entry %+v", name, e)
			}
			id := e.Key + "@" + strings.Join(e.Roles, ",")
			if seen[id] {
				t.Errorf("%s: duplicate entry %s", name, id)
			}
			seen[id] = true
		}
	}
	// Every module our routing scripts load has documented parameters
	// (a few have none upstream).
	k := c.Project(Kamailio)
	noParams := map[string]bool{"cfg_rpc": true, "kex": true, "pv": true, "sdpops": true, "textopsx": true, "jansson": true, "cdp_avp": true, "rtpping": true, "textops": true, "uuid": true}
	for _, m := range strings.Fields("acc auth cdp cdp_avp corex ctl db_cluster db_mysql debugger dispatcher enum htable http_client ims_auth ims_charging ims_dialog ims_icscf ims_ipsec_pcscf ims_isc ims_qos ims_registrar_pcscf ims_registrar_scscf ims_usrloc_pcscf ims_usrloc_scscf jsonrpcs maxfwd nathelper path pike presence pua registrar rr rtimer rtpengine rtpping sanity sctp siptrace siputils sl sqlops statistics textops tls tm tmx uac usrloc uuid websocket xhttp xlog xmlrpc") {
		if len(k.Module(m)) == 0 && !noParams[m] {
			t.Errorf("module %s has no parameters in the catalog", m)
		}
	}
}

func TestLookup(t *testing.T) {
	c := mustDefault(t)
	k := c.Project(Kamailio)
	cases := []struct {
		component, key, want string
	}{
		{"pcscf", "modparam:tm:fr_timer", "modparam:tm:fr_timer"},
		{"pcscf", "core:listen#1", "core:listen"},
		{"pcscf", "core:mpath", "core:loadpath"}, // alias
		{"pcscf", "define:WITH_IPSEC", "define:WITH_IPSEC"},
		{"icscf", "define:WITH_IPSEC", ""}, // a P-CSCF switch
		{"pcscf", "modparam:nosuchmodule:x", ""},
		{"scscf", "core:system.service", "core:group.variable"},                                             // custom global parameter
		{"scscf", "modparam:ims_registrar_scscf:max_contacts", "modparam:ims_registrar_scscf:max_contacts"}, // source-only
		{"scscf", "modparam:dispatcher:cnt_avp", ""},                                                        // removed upstream
		{"pcscf", "loadmodule:tm", "loadmodule:tm"},
	}
	for _, tc := range cases {
		if got := k.Resolve(tc.component, tc.key); got != tc.want {
			t.Errorf("Resolve(%s, %s) = %q, want %q", tc.component, tc.key, got, tc.want)
		}
	}
	e, ok := k.Lookup("pcscf", "modparam:tm:fr_timer")
	if !ok || e.Type != TypeInt || e.Default != "30000" || e.Unit != "ms" || e.Impact != ImpactRestart || !strings.Contains(e.URL, "tm.html#tm.p.fr_timer") {
		t.Errorf("tm fr_timer = %+v", e)
	}
	if e, _ := k.Lookup("pcscf", "loadmodule:tm"); e.Type != TypeFlag || !strings.Contains(e.Description, "stateful processing of SIP transactions") {
		t.Errorf("loadmodule:tm = %+v", e)
	}
	if e, _ := k.Lookup("scscf", "modparam:ims_registrar_scscf:max_contacts"); e.Default != "0" || !strings.Contains(e.URL, "/blob/6.0.5/src/modules/ims_registrar_scscf/") {
		t.Errorf("source-only parameter = %+v", e)
	}
	mods := k.Modules()
	if !slices.Contains(mods, "textopsx") || !slices.Contains(mods, "tm") || len(mods) < 250 {
		t.Errorf("modules: %d, textopsx/tm missing?", len(mods))
	}
	h := c.Project(PyHSS)
	if got := h.Resolve("pyhss", "yaml:hss.bind_ip[0]"); got != "yaml:hss.bind_ip" {
		t.Errorf("list item resolves to %q", got)
	}
	if e, _ := h.Lookup("pyhss", "yaml:hss.transport"); e.Type != TypeEnum || len(e.Values) != 2 {
		t.Errorf("overlay correction not applied: %+v", e)
	}
	if e, _ := h.Lookup("pyhss", "yaml:hss.provisioning_key"); !e.Secret {
		t.Error("provisioning_key should be secret")
	}
	r := c.Project(Rtpengine)
	if e, ok := r.Lookup("rtpengine", "ini:rtpengine.port-min"); !ok || e.Default != "30000" || e.Type != TypeInt {
		t.Errorf("rtpengine port-min = %+v", e)
	}
	if _, ok := r.Lookup("rtpengine", "ini:rtpengine.log-facility"); !ok {
		t.Error("log-facility missing (manual spells it log-facilty)")
	}
	if !c.Managed("pcscf", "core:listen") || c.Managed("pcscf", "modparam:tm:fr_timer") {
		t.Error("managed flags wrong")
	}
}

func TestSearch(t *testing.T) {
	c := mustDefault(t)
	k := c.Project(Kamailio)
	res := k.Search("pcscf", "fr_timer", 5)
	if len(res) == 0 || res[0].Name != "fr_timer" {
		t.Fatalf("search fr_timer: %v", res)
	}
	res = k.Search("pcscf", "ipsec security association", 0)
	if len(res) == 0 {
		t.Fatal("description search found nothing")
	}
	for _, e := range k.Search("icscf", "WITH_IPSEC", 0) {
		if e.Key == "define:WITH_IPSEC" {
			t.Error("P-CSCF define visible to the I-CSCF")
		}
	}
}

func parseKam(t *testing.T, s string) []cfgformat.Setting {
	t.Helper()
	st, err := cfgformat.KamailioCfg{}.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestMergeKamailio(t *testing.T) {
	c := mustDefault(t)
	main := "/etc/kamailio_pcscf/kamailio_pcscf.cfg"
	site := "/etc/kamailio_pcscf/pcscf.cfg"
	mainCfg := `#!KAMAILIO
include_file "pcscf.cfg"
children=4
system.service = "IMS" desc "Function of this server"
loadmodule "tm.so"
loadmodule "sl.so"
#!ifdef WITH_TLS
loadmodule "tls.so"
#!endif
#loadmodule "dispatcher.so"
modparam("tm", "fr_timer", 10000)
request_route {
	exit;
}
`
	siteCfg := `listen=udp:192.0.2.1:5060
#!define WITH_IPSEC
`
	files := []FileSettings{{Path: main, Settings: parseKam(t, mainCfg)}, {Path: site, Settings: parseKam(t, siteCfg)}}

	fc, st := c.Merge(MergeInput{Component: "pcscf", Path: main, Entry: main, Files: files})
	if fc == nil || fc.Project != Kamailio || !fc.Home {
		t.Fatalf("file catalog = %+v", fc)
	}
	docs := map[string]string{}
	for _, s := range st {
		docs[s.Key] = s.Doc
	}
	if docs["modparam:tm:fr_timer"] != "modparam:tm:fr_timer" || docs["core:children"] != "core:children" {
		t.Errorf("present settings not documented: %v", docs)
	}
	unset := map[string]UnsetItem{}
	for _, it := range fc.Unset {
		unset[it.Key] = it
	}
	if _, ok := unset["modparam:tm:fr_timer"]; ok {
		t.Error("a set parameter is listed as unset")
	}
	if it, ok := unset["modparam:tm:fr_inv_timer"]; !ok || !it.Addable {
		t.Errorf("tm fr_inv_timer should be unset and addable: %+v", it)
	}
	if _, ok := unset["modparam:tls:tls_method"]; !ok {
		t.Error("conditionally loaded module (tls) parameters missing")
	}
	if _, ok := unset["modparam:dispatcher:list_file"]; ok {
		t.Error("parameters of a commented-out module listed without AllModules")
	}
	if it := unset["core:listen"]; it.SetIn != site || it.Addable {
		t.Errorf("listen should be shown as set in the site file: %+v", it)
	}
	if !unset["core:listen"].Managed {
		t.Error("listen should be marked managed")
	}
	if _, ok := unset["core:group.variable"]; ok {
		t.Error("the custom global parameter pattern is listed as unset")
	}
	if docs["core:system.service"] != "core:group.variable" {
		t.Errorf("custom global parameter not documented: %q", docs["core:system.service"])
	}
	if _, ok := unset["core:tcp_children"]; !ok {
		t.Error("absent core parameter missing from the main file")
	}
	if _, ok := unset["define:WITH_RX"]; ok {
		t.Error("defines belong to the site file, not the main file")
	}
	var tm, disp *ModuleState
	for i := range fc.Modules {
		switch fc.Modules[i].Name {
		case "tm":
			tm = &fc.Modules[i]
		case "dispatcher":
			disp = &fc.Modules[i]
		}
	}
	if tm == nil || !tm.Loaded || !tm.Here || tm.Params == 0 || disp != nil {
		t.Errorf("modules = %+v", fc.Modules)
	}

	// The site file lists the defines, not the modparams.
	fc, _ = c.Merge(MergeInput{Component: "pcscf", Path: site, Entry: main, Files: files})
	unset = map[string]UnsetItem{}
	for _, it := range fc.Unset {
		unset[it.Key] = it
	}
	if it, ok := unset["define:WITH_RX"]; !ok || !it.Addable || !it.Managed {
		t.Errorf("WITH_RX should be unset, addable and managed in the site file: %+v", it)
	}
	if _, ok := unset["define:WITH_IPSEC"]; ok {
		t.Error("a define set in this file is listed as unset")
	}
	if _, ok := unset["modparam:tm:fr_inv_timer"]; ok {
		t.Error("modparams listed in a file that doesn't load the module")
	}

	// AllModules lists unloaded modules' parameters as not addable.
	fc, _ = c.Merge(MergeInput{Component: "pcscf", Path: main, Entry: main, Files: files, AllModules: true})
	found := false
	for _, it := range fc.Unset {
		if it.Key == "modparam:dispatcher:list_file" {
			found = true
			if it.Addable || it.Reason == "" {
				t.Errorf("unloaded module param = %+v", it)
			}
		}
	}
	if !found {
		t.Error("AllModules didn't list dispatcher")
	}
	loaded := 0
	for _, m := range fc.Modules {
		if m.Loaded {
			loaded++
		}
	}
	if loaded != 3 || len(fc.Modules) < 150 {
		t.Errorf("AllModules modules: %d loaded of %d", loaded, len(fc.Modules))
	}
}

func TestMergeYAMLAndINI(t *testing.T) {
	c := mustDefault(t)
	cfg := "hss:\n  MCC: \"001\"\n  bind_ip: [\"127.0.0.1\"]\n  provisioning_key: «secret:pyhss.config.provisioning_key»\n"
	st, err := cfgformat.YAML{}.Parse(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := "/etc/pyhss/config.yaml"
	fc, out := c.Merge(MergeInput{Component: "pyhss", Path: p, Files: []FileSettings{{Path: p, Settings: st}}})
	if fc.Project != PyHSS || !fc.Home {
		t.Fatalf("pyhss catalog = %+v", fc)
	}
	for _, s := range out {
		if s.Key == "yaml:hss.bind_ip[0]" && (s.Doc != "yaml:hss.bind_ip" || !s.Managed) {
			t.Errorf("list item docs = %+v", s)
		}
	}
	unset := map[string]UnsetItem{}
	for _, it := range fc.Unset {
		unset[it.Key] = it
	}
	if _, ok := unset["yaml:hss.bind_ip"]; ok {
		t.Error("present list listed as unset")
	}
	if it, ok := unset["yaml:hss.bind_port"]; !ok || !it.Addable {
		t.Errorf("hss.bind_port = %+v", it)
	}
	// Secrets are set from the form too (the engine stores the value and
	// writes a placeholder).
	if it := unset["yaml:database.password"]; !it.Addable || it.Reason != "" {
		t.Errorf("an absent secret must be addable from the form: %+v", it)
	}

	ini := "[rtpengine]\ninterface = 192.0.2.5\nport-min = 30000\n"
	ist, _ := cfgformat.INI{}.Parse(ini)
	rp := "/etc/rtpengine/rtpengine.conf"
	fc, _ = c.Merge(MergeInput{Component: "rtpengine", Path: rp, Files: []FileSettings{{Path: rp, Settings: ist}}})
	if fc.Project != Rtpengine || len(fc.Unset) < 150 {
		t.Fatalf("rtpengine unset = %d", len(fc.Unset))
	}
	for _, it := range fc.Unset {
		if it.Key == "ini:rtpengine.interface" {
			t.Error("present option listed as unset")
		}
	}

	if fc, _ := c.Merge(MergeInput{Component: "grafana", Path: "/etc/grafana/grafana.ini"}); fc != nil {
		t.Error("files without a catalog project should get none")
	}
}

func TestMergeMariaDB(t *testing.T) {
	c := mustDefault(t)
	server := "[server]\n\n[mysqld]\npid-file = /run/mysqld/mysqld.pid\n#max_connections        = 100\nskip-name-resolve\nloose_innodb_buffer_pool_size = 256M\n\n[mariadb]\nmax-allowed-packet = 64M\n"
	st, err := cfgformat.INI{}.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	p := "/etc/mysql/mariadb.conf.d/50-server.cnf"
	fc, out := c.Merge(MergeInput{Component: "mariadb", Path: p, Files: []FileSettings{{Path: p, Settings: st}}})
	if fc == nil || fc.Project != MariaDB || !fc.Home {
		t.Fatalf("catalog = %+v", fc)
	}
	docs := map[string]string{}
	for _, s := range out {
		docs[s.Key] = s.Doc
	}
	for key, want := range map[string]string{
		"ini:mysqld.pid-file":                      "ini:mysqld.pid-file",
		"ini:mysqld.max_connections":               "ini:mysqld.max-connections", // '_' and '-' alike, disabled too
		"ini:mysqld.skip-name-resolve":             "ini:mysqld.skip-name-resolve",
		"ini:mysqld.loose_innodb_buffer_pool_size": "ini:mysqld.innodb-buffer-pool-size",
		"ini:mariadb.max-allowed-packet":           "ini:mysqld.max-allowed-packet", // any server section
	} {
		if docs[key] != want {
			t.Errorf("%s documented by %q, want %q", key, docs[key], want)
		}
	}
	unset := map[string]bool{}
	for _, it := range fc.Unset {
		unset[it.Key] = true
		if strings.HasPrefix(it.Key, "ini:client.") {
			t.Fatalf("client option %s listed in the server file", it.Key)
		}
	}
	if unset["ini:mysqld.max-connections"] || unset["ini:mysqld.max-allowed-packet"] || !unset["ini:mysqld.innodb-log-file-size"] {
		t.Error("unset list wrong")
	}

	client := "[client]\ndefault-character-set = utf8mb4\n"
	cst, _ := cfgformat.INI{}.Parse(client)
	cp := "/etc/mysql/mariadb.conf.d/50-client.cnf"
	fc, _ = c.Merge(MergeInput{Component: "mariadb", Path: cp, Files: []FileSettings{{Path: cp, Settings: cst}}})
	var sawPassword bool
	for _, it := range fc.Unset {
		if !strings.HasPrefix(it.Key, "ini:client.") {
			t.Fatalf("server option %s listed in the client file", it.Key)
		}
		sawPassword = sawPassword || it.Key == "ini:client.password" && it.Addable
	}
	if !sawPassword {
		t.Error("client password not offered")
	}
	// A file with neither section documents what it sets but lists nothing.
	gst, _ := cfgformat.INI{}.Parse("[galera]\n#wsrep_on = ON\n")
	gp := "/etc/mysql/mariadb.conf.d/60-galera.cnf"
	fc, out = c.Merge(MergeInput{Component: "mariadb", Path: gp, Files: []FileSettings{{Path: gp, Settings: gst}}})
	if fc.Home || len(fc.Unset) != 0 || out[0].Doc != "ini:mysqld.wsrep-on" {
		t.Errorf("galera: home=%v unset=%d doc=%q", fc.Home, len(fc.Unset), out[0].Doc)
	}
	// Any server section makes the file home of the server options.
	mst, _ := cfgformat.INI{}.Parse("[mariadbd]\nport = 3307\n")
	mp := "/etc/mysql/conf.d/easyims.cnf"
	if fc, _ = c.Merge(MergeInput{Component: "mariadb", Path: mp, Files: []FileSettings{{Path: mp, Settings: mst}}}); !fc.Home || len(fc.Unset) < 700 {
		t.Errorf("[mariadbd]: home=%v unset=%d", fc.Home, len(fc.Unset))
	}
}

func TestMergeRedis(t *testing.T) {
	c := mustDefault(t)
	conf := "################################## NETWORK #####################################\nbind 127.0.0.1 -::1\n# requirepass foobared\nSLAVE-READ-ONLY yes\n"
	st, err := cfgformat.Redis{}.Parse(conf)
	if err != nil {
		t.Fatal(err)
	}
	p := "/etc/redis/redis.conf"
	fc, out := c.Merge(MergeInput{Component: "redis", Path: p, Files: []FileSettings{{Path: p, Settings: st}}})
	if fc == nil || fc.Project != Redis || !fc.Home {
		t.Fatalf("catalog = %+v", fc)
	}
	docs := map[string]string{}
	for _, s := range out {
		docs[s.Key] = s.Doc
	}
	if docs["redis:bind"] != "redis:bind" || docs["redis:requirepass"] != "redis:requirepass" || docs["redis:slave-read-only"] != "redis:replica-read-only" {
		t.Errorf("docs = %v", docs)
	}
	unset := map[string]bool{}
	for _, it := range fc.Unset {
		unset[it.Key] = true
	}
	if unset["redis:bind"] || unset["redis:requirepass"] || unset["redis:replica-read-only"] || !unset["redis:maxmemory"] || !unset["redis:save"] {
		t.Error("unset list wrong")
	}
	e, _ := c.Project(Redis).Lookup("redis", "redis:requirepass")
	if !e.Secret || e.Group != "Security" {
		t.Errorf("requirepass = %+v", e)
	}
	e, _ = c.Project(Redis).Lookup("redis", "redis:maxmemory-policy")
	if e.Type != TypeEnum || e.Default != "noeviction" || len(e.Values) < 8 {
		t.Errorf("maxmemory-policy = %+v", e)
	}
	// Column names aren't secrets; passwords are.
	if e, _ := c.Project(Kamailio).Lookup("pcscf", "modparam:auth_db:password_column"); e.Secret || e.Default != "ha1" {
		t.Errorf("password_column = %+v", e)
	}
	if e, _ := c.Project(Kamailio).Lookup("pcscf", "modparam:tls:private_key_password"); !e.Secret {
		t.Errorf("private_key_password = %+v", e)
	}
}
