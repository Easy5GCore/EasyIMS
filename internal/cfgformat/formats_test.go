package cfgformat

import (
	"strings"
	"testing"
)

func mustParse(t *testing.T, f Format, content string) []Setting {
	t.Helper()
	st, err := f.Parse(content)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func mustApply(t *testing.T, f Format, content string, ch ...Change) string {
	t.Helper()
	out, err := f.Apply(content, ch)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func noSetting(t *testing.T, st []Setting, key string) {
	t.Helper()
	for _, s := range st {
		if s.Key == key {
			t.Errorf("unexpected setting %+v", s)
		}
	}
}

func TestForPath(t *testing.T) {
	for path, want := range map[string]string{
		"/etc/kamailio_pcscf/kamailio_pcscf.cfg":     "kamailio",
		"/etc/pyhss/config.yaml":                     "yaml",
		"/etc/rtpengine/rtpengine.conf":              "ini",
		"/etc/mysql/mariadb.conf.d/50-server.cnf":    "ini",
		"/etc/redis/redis.conf":                      "redis",
		"/etc/default/prometheus":                    "env",
		"/etc/default/prometheus-node-exporter":      "env",
		"/etc/bind/named.conf.options":               "",
		"/etc/bind/db.ims.mnc001.mcc001.3gppnetwork": "",
		"/etc/named.conf":                            "",
		"/etc/chrony/chrony.conf":                    "",
		"/etc/chrony/conf.d/easyims.conf":            "",
		"/etc/grafana/grafana.ini":                   "ini",
		"/etc/prometheus/prometheus.yml":             "yaml",
	} {
		got := ""
		if f := ForPath(path); f != nil {
			got = f.Name()
		}
		if got != want {
			t.Errorf("ForPath(%s) = %q, want %q", path, got, want)
		}
	}
}

// --- INI ---------------------------------------------------------------

const mariadbServer = `# These groups are read by MariaDB server.
[server]

[mysqld]
#
# * Basic Settings
#
pid-file                = /run/mysqld/mysqld.pid
basedir                 = /usr
skip-name-resolve
#skip-external-locking
#max_connections        = 100
# Logging
bind-address            = 127.0.0.1

[embedded]
`

func TestINIFlagsAndRoundTrip(t *testing.T) {
	n := INI{}
	st := mustParse(t, n, mariadbServer)
	if s := settingByKey(t, st, "ini:mysqld.skip-name-resolve"); s.Type != TypeFlag || !s.Enabled {
		t.Errorf("bare option = %+v", s)
	}
	if s := settingByKey(t, st, "ini:mysqld.skip-external-locking"); s.Type != TypeFlag || s.Enabled {
		t.Errorf("commented bare option = %+v", s)
	}
	if s := settingByKey(t, st, "ini:mysqld.max_connections"); s.Enabled || s.Value != "100" {
		t.Errorf("commented option = %+v", s)
	}
	noSetting(t, st, "ini:mysqld.Logging") // a comment, not an option

	// Switch a flag off and on again, give it a value, re-enable a disabled
	// option: everything else stays byte for byte.
	out := mustApply(t, n, mariadbServer, Change{Key: "ini:mysqld.skip-name-resolve", Enabled: false})
	if !strings.Contains(out, "\n# skip-name-resolve\n") {
		t.Errorf("flag not switched off:\n%s", out)
	}
	back := mustApply(t, n, out, Change{Key: "ini:mysqld.skip-name-resolve", Enabled: true})
	if back != mariadbServer {
		t.Errorf("round trip changed the file:\n%s", back)
	}
	out = mustApply(t, n, mariadbServer, Change{Key: "ini:mysqld.skip-external-locking", Enabled: true},
		Change{Key: "ini:mysqld.max_connections", Enabled: true, Value: "200"})
	want := strings.Replace(mariadbServer, "#skip-external-locking", "skip-external-locking", 1)
	want = strings.Replace(want, "#max_connections        = 100", "max_connections        = 200", 1)
	if out != want {
		t.Errorf("enable:\n%s", out)
	}
}

func TestINIInsert(t *testing.T) {
	n := INI{}
	// Into an existing section, after its last option.
	out := mustApply(t, n, mariadbServer, Change{Key: "ini:mysqld.max-allowed-packet", Create: true, Enabled: true,
		Kind: "ini", Section: "mysqld", Name: "max-allowed-packet", Value: "64M"})
	if !strings.Contains(out, "bind-address            = 127.0.0.1\nmax-allowed-packet = 64M\n\n[embedded]") {
		t.Errorf("misplaced:\n%s", out)
	}
	// Into an empty section, right after its header.
	out = mustApply(t, n, mariadbServer, Change{Key: "ini:server.log-error", Create: true, Enabled: true, Section: "server", Name: "log-error", Value: "/var/log/mysql/error.log"})
	if !strings.Contains(out, "[server]\nlog-error = /var/log/mysql/error.log\n\n[mysqld]") {
		t.Errorf("empty section:\n%s", out)
	}
	// A flag, and a disabled one.
	out = mustApply(t, n, mariadbServer, Change{Key: "ini:mysqld.skip-log-bin", Create: true, Enabled: true, Type: TypeFlag, Section: "mysqld", Name: "skip-log-bin"},
		Change{Key: "ini:mysqld.log-bin", Create: true, Enabled: false, Section: "mysqld", Name: "log-bin", Value: "mysql-bin"})
	if !strings.Contains(out, "bind-address            = 127.0.0.1\nskip-log-bin\n# log-bin = mysql-bin\n") {
		t.Errorf("flag insert:\n%s", out)
	}
	st := mustParse(t, n, out)
	if s := settingByKey(t, st, "ini:mysqld.log-bin"); s.Enabled || s.Value != "mysql-bin" {
		t.Errorf("disabled insert = %+v", s)
	}
	// New section at the end of a file without a trailing newline.
	out = mustApply(t, n, "[a]\nx = 1", Change{Key: "ini:b.y", Create: true, Enabled: true, Section: "b", Name: "y", Value: "2"})
	if out != "[a]\nx = 1\n\n[b]\ny = 2\n" {
		t.Errorf("new section: %q", out)
	}
	// Settings outside any section go before the first header (never "[]").
	out = mustApply(t, n, "; global\n[paths]\ndata = /var/lib/grafana\n", Change{Key: "ini:.app_mode", Create: true, Enabled: true, Name: "app_mode", Value: "production"})
	if out != "; global\napp_mode = production\n\n[paths]\ndata = /var/lib/grafana\n" {
		t.Errorf("sectionless: %q", out)
	}
	st = mustParse(t, n, out)
	if s := settingByKey(t, st, "ini:.app_mode"); s.Section != "" || s.Value != "production" {
		t.Errorf("sectionless = %+v", s)
	}
	// Bad names are refused.
	for _, ch := range []Change{
		{Key: "ini:a.bad name", Create: true, Section: "a", Name: "bad name", Value: "1"},
		{Key: "ini:a]b.x", Create: true, Section: "a]b", Name: "x", Value: "1"},
		{Key: "ini:a.x", Create: true, Section: "a", Name: "x", Value: "1\n[evil]"},
	} {
		if _, err := n.Apply("[a]\n", []Change{ch}); err == nil {
			t.Errorf("accepted %+v", ch)
		}
	}
}

// --- YAML --------------------------------------------------------------

const pyhssCfg = `## HSS Parameters
hss:
  transport: "TCP"
  bind_ip: ["127.0.0.1"]
  # Port to listen on
  bind_port: 3868
  #OriginHost: hss01
  # Note: this is a long explanation of what follows
  # MNC: "001"
  scscf_pool:
    - 'scscf.ims'

eir:
  imsi_imei_logging: True    #Store current IMEI / IMSI pair in backend
  # Define an optional TAC csv file path
  #tac_database_csv: '/etc/pyhss/tac_database.csv'

database:
  db_type: sqlite
  database: hss.db

# database:
#   db_type: mysql
#   server: 127.0.0.1

geored:
  enabled: False
  endpoints:                         #List of PyHSS API Endpoints to update
    - 'http://hss01:8080'
`

func TestYAMLDisabledDetection(t *testing.T) {
	st := mustParse(t, YAML{}, pyhssCfg)
	if s := settingByKey(t, st, "yaml:eir.tac_database_csv"); s.Enabled || s.Value != "/etc/pyhss/tac_database.csv" || s.Section != "eir" {
		t.Errorf("commented key = %+v", s)
	}
	noSetting(t, st, "yaml:hss.MNC")        // upper case: only with a catalog
	noSetting(t, st, "yaml:hss.OriginHost") //
	noSetting(t, st, "yaml:hss.Note")       // prose
	noSetting(t, st, "yaml:db_type")        // part of a commented-out alternative section
	noSetting(t, st, "yaml:server")         //
	noSetting(t, st, "yaml:database.server")
	if s := settingByKey(t, st, "yaml:geored.endpoints[0]"); s.Value != "http://hss01:8080" {
		t.Errorf("key with a trailing comment = %+v", s)
	}
	if s := settingByKey(t, st, "yaml:hss.bind_ip[0]"); s.NoToggle == "" {
		t.Error("list items must not be switchable")
	}
	if s := settingByKey(t, st, "yaml:hss.bind_port"); s.NoToggle != "" || s.Line != 6 {
		t.Errorf("bind_port = %+v", s)
	}

	// With a catalog, documented keys count whatever their case.
	known := YAML{Known: func(p string) bool { return p == "hss.OriginHost" || p == "hss.MNC" }}
	st = mustParse(t, known, pyhssCfg)
	settingByKey(t, st, "yaml:eir.tac_database_csv") // one plain word: still a setting
	if s := settingByKey(t, st, "yaml:hss.MNC"); s.Enabled || s.Value != "001" || s.Line != 9 {
		t.Errorf("hss.MNC = %+v", s)
	}
	settingByKey(t, st, "yaml:hss.OriginHost")
	noSetting(t, st, "yaml:hss.Note")
	// Undocumented keys in a catalogued file: a value of one plain word only.
	st = mustParse(t, known, "a:\n  b: 1\n  # mode: fast and safe\n  # level: debug\n")
	noSetting(t, st, "yaml:a.mode")
	settingByKey(t, st, "yaml:a.level")
}

func TestYAMLToggle(t *testing.T) {
	y := YAML{Known: func(p string) bool { return p == "hss.MNC" || p == "hss.OriginHost" }}
	// Switch a setting off: "# " goes in at the key's column; on again: the
	// original text comes back.
	off := mustApply(t, y, pyhssCfg, Change{Key: "yaml:hss.bind_port", Value: "3868", Enabled: false})
	if !strings.Contains(off, "  # Port to listen on\n  # bind_port: 3868\n") {
		t.Errorf("off:\n%s", off)
	}
	on := mustApply(t, y, off, Change{Key: "yaml:hss.bind_port", Value: "3868", Enabled: true})
	if on != pyhssCfg {
		t.Errorf("off and on changed the file:\n%s", on)
	}
	// Switch a disabled one on with a new value, in both comment styles.
	on = mustApply(t, y, pyhssCfg, Change{Key: "yaml:hss.MNC", Value: "002", Enabled: true},
		Change{Key: "yaml:hss.OriginHost", Value: "hss01", Enabled: true},
		Change{Key: "yaml:eir.tac_database_csv", Value: "/etc/pyhss/tac.csv", Enabled: true})
	for _, want := range []string{"\n  MNC: \"002\"\n", "\n  OriginHost: hss01\n", "\n  tac_database_csv: '/etc/pyhss/tac.csv'\n"} {
		if !strings.Contains(on, want) {
			t.Errorf("missing %q in:\n%s", want, on)
		}
	}
	st := mustParse(t, y, on)
	if s := settingByKey(t, st, "yaml:hss.MNC"); !s.Enabled || s.Value != "002" {
		t.Errorf("MNC = %+v", s)
	}
	// Edit a disabled value without switching it on.
	ed := mustApply(t, y, pyhssCfg, Change{Key: "yaml:eir.tac_database_csv", Value: "/x.csv", Enabled: false})
	if !strings.Contains(ed, "\n  #tac_database_csv: '/x.csv'\n") {
		t.Errorf("disabled edit:\n%s", ed)
	}
	// List items and flow values can't be switched off.
	for _, k := range []string{"yaml:hss.scscf_pool[0]", "yaml:hss.bind_ip[0]"} {
		if _, err := y.Apply(pyhssCfg, []Change{{Key: k, Value: "x", Enabled: false}}); err == nil {
			t.Errorf("%s switched off", k)
		}
	}
	// A key set twice once enabled is refused.
	dup := "a:\n  x: 1\n  # x: 2\n"
	if _, err := (YAML{}).Apply(dup, []Change{{Key: "yaml:a.x#1", Value: "2", Enabled: true}}); err == nil {
		t.Error("duplicate key accepted")
	}
}

func TestYAMLCreateDisabled(t *testing.T) {
	y := YAML{}
	out := mustApply(t, y, pyhssCfg, Change{Key: "yaml:hss.MCC", Create: true, Enabled: false, Value: "001", Type: TypeString})
	if !strings.Contains(out, "    - 'scscf.ims'\n  # MCC: \"001\"\n") {
		t.Errorf("disabled create:\n%s", out)
	}
	st := mustParse(t, YAML{Known: func(p string) bool { return p == "hss.MCC" }}, out)
	if s := settingByKey(t, st, "yaml:hss.MCC"); s.Enabled || s.Value != "001" {
		t.Errorf("MCC = %+v", s)
	}
}

// --- Redis -------------------------------------------------------------

// An excerpt of Debian's redis.conf (Redis 8.0).
const redisConf = `# Redis configuration file example.
#
# include /path/to/local.conf
# include /path/to/other.conf

################################## NETWORK #####################################

# By default, if no "bind" configuration directive is specified, Redis listens
# for connections from all available network interfaces on the host machine.
#
# bind 192.168.1.100 10.0.0.1     # listens on two specific IPv4 addresses
# bind 127.0.0.1 ::1              # listens on loopback IPv4 and IPv6
bind 127.0.0.1 -::1

# Accept connections on the specified port, default is 6379 (IANA #815344).
port 6379

################################ SNAPSHOTTING  ################################

# Save the DB to disk.
#
#   save <seconds> <changes> [<seconds> <changes> ...]
#
# save ""
save 3600 1 300 100 60 10000

################################## SECURITY ###################################

# IMPORTANT NOTE: starting with Redis 6 "requirepass" is just a compatibility
# layer on top of the new ACL system.
#
# requirepass foobared

# min-replicas-max-lag is set to 10.
# maxmemory <bytes>

############################## MEMORY MANAGEMENT ################################

# maxmemory-policy noeviction
logfile ""
`

func TestRedisParse(t *testing.T) {
	r := Redis{}
	st := mustParse(t, r, redisConf)
	if s := settingByKey(t, st, "redis:bind"); s.Enabled || s.Value != "192.168.1.100 10.0.0.1" || s.Section != "Network" {
		t.Errorf("first bind example = %+v", s)
	}
	if s := settingByKey(t, st, "redis:bind#2"); !s.Enabled || s.Value != "127.0.0.1 -::1" || s.Line != 13 {
		t.Errorf("active bind = %+v", s)
	}
	if s := settingByKey(t, st, "redis:port"); !s.Enabled || s.Value != "6379" || s.Type != TypeInt {
		t.Errorf("port = %+v", s)
	}
	if s := settingByKey(t, st, "redis:save"); s.Enabled || s.Value != "" || s.Section != "Snapshotting" {
		t.Errorf(`save "" = %+v`, s)
	}
	if s := settingByKey(t, st, "redis:save#1"); !s.Enabled || s.Value != "3600 1 300 100 60 10000" {
		t.Errorf("save = %+v", s)
	}
	if s := settingByKey(t, st, "redis:requirepass"); s.Enabled || s.Value != "foobared" || s.Section != "Security" {
		t.Errorf("requirepass = %+v", s)
	}
	if s := settingByKey(t, st, "redis:include"); s.Enabled || s.Value != "/path/to/local.conf" {
		t.Errorf("include = %+v", s)
	}
	if s := settingByKey(t, st, "redis:logfile"); !s.Enabled || s.Value != "" || s.Section != "Memory management" {
		t.Errorf("logfile = %+v", s)
	}
	// Prose and usage lines that start with a directive name aren't settings.
	noSetting(t, st, "redis:min-replicas-max-lag")
	noSetting(t, st, "redis:maxmemory")
	noSetting(t, st, "redis:save#2")
	if n := len(st); n != 11 {
		t.Errorf("%d settings, want 11: %+v", n, st)
	}
}

func TestRedisApply(t *testing.T) {
	r := Redis{}
	// Off and on again: byte for byte.
	off := mustApply(t, r, redisConf, Change{Key: "redis:port", Value: "6379", Enabled: false})
	if !strings.Contains(off, "\n# port 6379\n") {
		t.Errorf("off:\n%s", off)
	}
	if on := mustApply(t, r, off, Change{Key: "redis:port", Value: "6379", Enabled: true}); on != redisConf {
		t.Errorf("round trip:\n%s", on)
	}
	// Switch an example on with a new value; quoting is kept.
	out := mustApply(t, r, redisConf, Change{Key: "redis:requirepass", Value: "«secret:redis.redis.requirepass»", Enabled: true},
		Change{Key: "redis:logfile", Value: "/var/log/redis/redis-server.log", Enabled: true},
		Change{Key: "redis:save", Value: "", Enabled: true})
	for _, want := range []string{"\nrequirepass «secret:redis.redis.requirepass»\n", "\nlogfile \"/var/log/redis/redis-server.log\"\n", "\nsave \"\"\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	// Only the changed lines differ.
	a, b := strings.Split(redisConf, "\n"), strings.Split(out, "\n")
	diff := 0
	for i := range a {
		if a[i] != b[i] {
			diff++
		}
	}
	if len(a) != len(b) || diff != 3 {
		t.Errorf("%d lines changed", diff)
	}
}

func TestRedisInsert(t *testing.T) {
	r := Redis{}
	// A repeatable directive goes after its last line.
	out := mustApply(t, r, redisConf, Change{Key: "redis:save#2", Create: true, Enabled: true, Value: "60 10000"})
	if !strings.Contains(out, "save 3600 1 300 100 60 10000\nsave 60 10000\n") {
		t.Errorf("save#2:\n%s", out)
	}
	// A new directive goes at the end of its section.
	out = mustApply(t, r, redisConf, Change{Key: "redis:maxmemory", Create: true, Enabled: true, Section: "Security", Value: "256mb"})
	if !strings.Contains(out, "# maxmemory <bytes>\n\nmaxmemory 256mb\n\n############################## MEMORY") {
		t.Errorf("maxmemory:\n%s", out)
	}
	out = mustApply(t, r, redisConf, Change{Key: "redis:tcp-backlog", Create: true, Enabled: true, Section: "Network", Value: "511"})
	if !strings.Contains(out, "port 6379\ntcp-backlog 511\n\n######") {
		t.Errorf("tcp-backlog:\n%s", out)
	}
	// Unknown section: end of the file.
	out = mustApply(t, r, redisConf, Change{Key: "redis:io-threads", Create: true, Enabled: true, Value: "4"})
	if !strings.HasSuffix(out, "logfile \"\"\nio-threads 4\n") {
		t.Errorf("io-threads:\n%s", out)
	}
	if _, err := r.Apply(redisConf, []Change{{Key: "redis:bad name", Create: true, Name: "bad name", Value: "1"}}); err == nil {
		t.Error("bad name accepted")
	}
	if _, err := r.Apply(redisConf, []Change{{Key: "redis:port", Value: "1\nrequirepass x", Enabled: true}}); err == nil {
		t.Error("multi-line value accepted")
	}
}

func TestRedisSection(t *testing.T) {
	for in, want := range map[string]string{"SNAPSHOTTING": "Snapshotting", "THREADED I/O": "Threaded I/O", "TLS/SSL": "TLS/SSL",
		"KERNEL OOM CONTROL": "Kernel OOM control", "CLUSTER DOCKER/NAT SUPPORT": "Cluster docker/NAT support", "SLOW LOG": "Slow log"} {
		if got := RedisSection(in); got != want {
			t.Errorf("RedisSection(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- Env ---------------------------------------------------------------

const envFile = `# Set the command-line arguments to pass to the server.
# Due to shell escaping, to pass backslashes for regexes, you need to double
# them (\\d for \d).
ARGS="--web.listen-address=127.0.0.1:9090"
# PIDFILE=/run/prometheus.pid
#OPTS='-x' # extra
export LANG=C.UTF-8   # locale
# FOO=bar does something useful
`

func TestEnv(t *testing.T) {
	e := Env{}
	st := mustParse(t, e, envFile)
	if s := settingByKey(t, st, "env:ARGS"); !s.Enabled || s.Value != "--web.listen-address=127.0.0.1:9090" || s.Line != 4 {
		t.Errorf("ARGS = %+v", s)
	}
	if s := settingByKey(t, st, "env:PIDFILE"); s.Enabled || s.Value != "/run/prometheus.pid" {
		t.Errorf("PIDFILE = %+v", s)
	}
	if s := settingByKey(t, st, "env:OPTS"); s.Enabled || s.Value != "-x" {
		t.Errorf("OPTS = %+v", s)
	}
	if s := settingByKey(t, st, "env:LANG"); !s.Enabled || s.Value != "C.UTF-8" || s.Comment != "# locale" {
		t.Errorf("LANG = %+v", s)
	}
	noSetting(t, st, "env:FOO")

	out := mustApply(t, e, envFile,
		Change{Key: "env:ARGS", Value: `--a="x y" $HOME`, Enabled: true},
		Change{Key: "env:PIDFILE", Value: "/run/p.pid", Enabled: true},
		Change{Key: "env:OPTS", Value: "-y", Enabled: true},
		Change{Key: "env:LANG", Value: "C.UTF-8", Enabled: false})
	for _, want := range []string{"\nARGS=\"--a=\\\"x y\\\" \\$HOME\"\n", "\nPIDFILE=/run/p.pid\n", "\nOPTS='-y' # extra\n", "\n# export LANG=C.UTF-8   # locale\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	// Back on: the export line returns as it was.
	back := mustApply(t, e, out, Change{Key: "env:LANG", Value: "C.UTF-8", Enabled: true})
	if !strings.Contains(back, "\nexport LANG=C.UTF-8   # locale\n") {
		t.Errorf("LANG back:\n%s", back)
	}
	// New variables go at the end; a secret placeholder is always quoted.
	out = mustApply(t, e, envFile, Change{Key: "env:TOKEN", Create: true, Enabled: true, Name: "TOKEN", Value: "«secret:x.y.token»"})
	if !strings.HasSuffix(out, "# FOO=bar does something useful\nTOKEN=\"«secret:x.y.token»\"\n") {
		t.Errorf("create:\n%s", out)
	}
	if _, err := e.Apply(envFile, []Change{{Key: "env:1X", Create: true, Name: "1X", Value: "1"}}); err == nil {
		t.Error("bad name accepted")
	}
}
