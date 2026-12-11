package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/catalog"
)

func TestRedisCatalog(t *testing.T) {
	installed := "bind 127.0.0.1 -::1\ndaemonize yes\n# save \"\"\n"
	get := map[string]string{"save": "3600 1 300 100 60 10000", "daemonize": "no", "databases": "16"}
	entries, names := redisBuild(read(t, "redis_config.c"), read(t, "redis.conf"), installed, get)
	m := byKey(entries)
	cases := []struct{ key, typ, def, group string }{
		{"redis:daemonize", catalog.TypeBool, "no", "General"},
		{"redis:replica-read-only", catalog.TypeBool, "yes", "Replication"},
		{"redis:databases", catalog.TypeInt, "16", "General"},
		{"redis:maxmemory-policy", catalog.TypeEnum, "noeviction", "Memory management"},
		{"redis:maxmemory", catalog.TypeString, "0", "Memory management"},
		{"redis:proto-max-bulk-len", catalog.TypeString, "512mb", "Advanced config"},
		{"redis:bind", catalog.TypeString, "* -::*", "Network"},                       // special: compiled default
		{"redis:save", catalog.TypeString, "3600 1 300 100 60 10000", "Snapshotting"}, // special: CONFIG GET
		{"redis:bind-source-addr", catalog.TypeString, "", "Network"},
	}
	for _, c := range cases {
		e, ok := m[c.key]
		if !ok || e.Type != c.typ || e.Default != c.def || e.Group != c.group {
			t.Errorf("%s = %+v, want %s %q in %s", c.key, e, c.typ, c.def, c.group)
		}
	}
	if e := m["redis:maxmemory-policy"]; len(e.Values) != 8 {
		t.Errorf("maxmemory-policy values = %v", e.Values)
	}
	if e := m["redis:bind"]; e.Example != "bind 192.168.1.100 10.0.0.1" || !strings.Contains(e.Description, "all available network interfaces") ||
		!strings.Contains(e.URL, "8.0.5/redis.conf#L") {
		t.Errorf("bind docs = %+v", e)
	}
	for _, k := range []string{"redis:requirepass", "redis:masterauth"} {
		if e := m[k]; !e.Secret || e.Default != "" || e.DefaultText != "not set" {
			t.Errorf("%s = %+v", k, e)
		}
	}
	if _, ok := m["redis:jemalloc-bg-thread"]; ok {
		t.Error("an #ifdef entry was taken")
	}
	if e := m["redis:include"]; e.Description == "" {
		t.Errorf("include = %+v", e)
	}
	if !slices.Contains(names, "slave-read-only") || !slices.Contains(names, "include") {
		t.Errorf("names = %v", names)
	}
}

func TestMariaDBCatalog(t *testing.T) {
	df := buildMariaDB(read(t, "mariadbd_help.txt"), read(t, "mariadb_client_help.txt"))
	m := byKey(df.Entries)
	cases := []struct{ key, typ, def, group string }{
		{"ini:mysqld.max-connections", catalog.TypeInt, "151", "Connections and threads"},
		{"ini:mysqld.innodb-buffer-pool-size", catalog.TypeInt, "134217728", "InnoDB"},
		{"ini:mysqld.skip-name-resolve", catalog.TypeBool, "OFF", "Connections and threads"},
		{"ini:mysqld.ssl", catalog.TypeBool, "ON", "TLS"},
		{"ini:mysqld.ssl-key", catalog.TypeString, "", "TLS"},
		{"ini:mysqld.binlog-format", catalog.TypeString, "MIXED", "Binary log"},
		{"ini:mysqld.wsrep-on", catalog.TypeBool, "OFF", "Galera cluster"},
		{"ini:client.default-character-set", catalog.TypeString, "auto", "Client"},
		{"ini:client.user", catalog.TypeString, "", "Client"},
	}
	for _, c := range cases {
		e, ok := m[c.key]
		if !ok || e.Type != c.typ || e.Default != c.def || e.Group != c.group {
			t.Errorf("%s = %+v, want %s %q in %s", c.key, e, c.typ, c.def, c.group)
		}
	}
	// The build host's name never ends up in the catalog.
	for _, e := range df.Entries {
		if strings.Contains(e.Default+e.DefaultText, "testhost") {
			t.Errorf("%s carries the host name: %+v", e.Key, e)
		}
	}
	if e := m["ini:mysqld.log-basename"]; e.DefaultText != "<hostname>" {
		t.Errorf("log-basename = %+v", e)
	}
	if e := m["ini:mysqld.pid-file"]; e.DefaultText != "/var/lib/mariadb/<hostname>.pid" {
		t.Errorf("pid-file = %+v", e)
	}
	if e := m["ini:mysqld.thread-pool-size"]; e.DefaultText != "number of CPU cores" {
		t.Errorf("thread-pool-size = %+v", e)
	}
	if e := m["ini:client.password"]; !e.Secret || e.Default != "" {
		t.Errorf("client password = %+v", e)
	}
	for _, k := range []string{"ini:client.help", "ini:mysqld.help", "ini:client.verbose"} {
		if _, ok := m[k]; ok {
			t.Errorf("command-line action %s listed", k)
		}
	}
}
