package main

import (
	"log"
	"regexp"
	"sort"
	"strings"

	"github.com/paulmataruso/easyims/internal/catalog"
)

// MariaDB: every option of the installed server and command-line client,
// from their --verbose --help output (descriptions, value kinds, enum values
// and the "Value (after reading options)" defaults table). Server options
// are keyed under [mysqld] (MariaDB reads them from [mysqld], [server],
// [mariadb], [mariadbd], [galera] and their -<version> variants alike),
// client options under [client].

const mariadbVersion = "11.8.6"

// Options that only make sense on the command line.
var mariadbCLIOnly = map[string]bool{
	"help": true, "verbose": true, "version": true, "print-defaults": true, "no-defaults": true,
	"defaults-file": true, "defaults-extra-file": true, "defaults-group-suffix": true, "bootstrap": true,
	"debug-info": true, "debug-check": true, "i-am-a-dummy": true,
}

type myOpt struct {
	name    string
	hint    string // "#", "name" or "" (a switch)
	desc    string
	tabled  bool
	def     string
	noValue bool
}

var (
	myOptRe  = regexp.MustCompile(`^  (?:-\S, )?--([A-Za-z0-9_-]+)(\[?=(#|name)\]?)?(?:\s+(\S.*?))?\s*$`)
	myIntRe  = regexp.MustCompile(`^-?\d+$`)
	myContRe = regexp.MustCompile(`^ {20,}(\S.*)$`)
	myEnumRe = regexp.MustCompile(`One of: ([^.]+)`)
)

// mariadbHelp reads one --verbose --help output.
func mariadbHelp(help string) (map[string]*myOpt, []string) {
	opts := map[string]*myOpt{}
	var order []string
	lines := strings.Split(help, "\n")
	var cur *myOpt
	tableAt, valueCol := -1, 0
	started := false
	for i, l := range lines {
		if strings.HasPrefix(l, "Variables (--variable-name=value)") {
			tableAt = i
			break
		}
		if m := myOptRe.FindStringSubmatch(l); m != nil {
			if !started && strings.HasPrefix(m[1], "defaults-") {
				continue // the "which files are read" preamble
			}
			started = true
			name := strings.ToLower(strings.ReplaceAll(m[1], "_", "-"))
			if _, dup := opts[name]; dup {
				cur = nil
				continue
			}
			cur = &myOpt{name: name, hint: m[3], desc: strings.TrimSpace(m[4])}
			opts[name] = cur
			order = append(order, name)
			continue
		}
		if m := myContRe.FindStringSubmatch(l); m != nil && cur != nil {
			cur.desc = strings.TrimSpace(cur.desc + " " + m[1])
			continue
		}
		if strings.TrimSpace(l) == "" {
			cur = nil
		}
	}
	if tableAt < 0 {
		return opts, order
	}
	for i := tableAt; i < len(lines); i++ {
		l := lines[i]
		if strings.HasPrefix(l, "-----") {
			if j := strings.Index(l, " -"); j > 0 {
				valueCol = j + 1
			}
			for _, row := range lines[i+1:] {
				if strings.TrimSpace(row) == "" {
					break
				}
				name := strings.ToLower(strings.TrimSpace(strings.Fields(row)[0]))
				val := ""
				if len(row) > valueCol {
					val = strings.TrimRight(row[valueCol:], " ")
				}
				o := opts[name]
				if o == nil {
					o = &myOpt{name: name}
					opts[name] = o
					order = append(order, name)
				}
				o.tabled = true
				if val == "(No default value)" {
					o.noValue = true
				} else {
					o.def = val
				}
			}
			break
		}
	}
	return opts, order
}

type myGroup struct {
	group    string
	prefixes []string
}

// mariadbGroups sorts server options by topic, by name prefix (first match).
var mariadbGroups = []myGroup{
	{"InnoDB", []string{"innodb"}},
	{"Aria", []string{"aria"}},
	{"MyISAM", []string{"myisam", "key-buffer", "key-cache", "concurrent-insert", "delay-key-write", "bulk-insert"}},
	{"Performance Schema", []string{"performance-schema"}},
	{"Galera cluster", []string{"wsrep"}},
	{"Binary log", []string{"binlog", "log-bin", "max-binlog", "sync-binlog", "expire-logs"}},
	{"Replication", []string{"master", "slave", "replicate", "relay", "gtid", "rpl", "server-id", "read-only", "log-slave",
		"init-slave", "report-", "sync-master", "sync-relay", "skip-slave", "max-relay", "skip-replica", "replica"}},
	{"Logging", []string{"log", "general-log", "slow", "long-query", "sql-error-log"}},
	{"TLS", []string{"ssl", "tls", "have-ssl"}},
	{"Query cache", []string{"query-cache"}},
	{"Character sets and locale", []string{"character-set", "collation", "lc-", "default-time-zone", "time-format", "date-format", "datetime-format"}},
	{"Query optimizer and execution", []string{"optimizer", "join", "sort", "read-buffer", "read-rnd", "tmp-", "max-heap-table",
		"max-sort", "max-join", "max-seeks", "eq-range", "range-alloc", "in-predicate", "histogram", "use-stat-tables", "analyze",
		"big-tables", "expensive", "max-recursive", "cte-max", "div-precision", "group-concat", "max-length-for-sort", "query-alloc",
		"query-prealloc", "transaction-alloc", "transaction-prealloc", "max-statement-time", "max-execution-time", "low-priority-updates"}},
	{"Connections and threads", []string{"thread", "max-connections", "max-user-connections", "connect-timeout", "wait-timeout",
		"interactive-timeout", "net-", "bind-address", "port", "socket", "skip-networking", "skip-name-resolve", "back-log",
		"max-connect-errors", "extra-", "proxy-protocol", "max-allowed-packet", "host-cache", "skip-host-cache", "max-password-errors",
		"init-connect", "max-delayed", "delayed-"}},
	{"Caches and limits", []string{"table-open-cache", "table-definition-cache", "table-cache", "open-files-limit", "max-prepared",
		"stored-program-cache", "metadata-locks", "max-write-lock", "lock-wait-timeout", "max-tmp-tables"}},
	{"Plugins", []string{"plugin", "early-plugin-load"}},
	{"Security", []string{"secure-", "local-infile", "old-passwords", "skip-grant", "strict-password", "simple-password", "auth",
		"default-auth", "password", "require-secure-transport", "disconnect-on-expired-password", "default-password-lifetime", "chroot"}},
}

func mariadbGroup(name string) string {
	for _, g := range mariadbGroups {
		for _, p := range g.prefixes {
			if strings.HasPrefix(name, p) {
				return g.group
			}
		}
	}
	return "General"
}

// mariadbEntries turns one program's options into catalog entries under
// section; host is the build host name found in defaults (replaced by
// "<hostname>").
func mariadbEntries(opts map[string]*myOpt, order []string, section, group, source, host string) []catalog.Entry {
	var out []catalog.Entry
	for _, n := range order {
		o := opts[n]
		if mariadbCLIOnly[n] || !o.tabled && o.hint == "" {
			continue // command-line actions ("--help") rather than settings
		}
		e := catalog.Entry{Key: "ini:" + section + "." + n, Kind: "ini", Section: section, Name: n, Impact: catalog.ImpactRestart,
			Source: source, Description: o.desc}
		if group == "" {
			e.Group = mariadbGroup(n)
		} else {
			e.Group = group
		}
		def := o.def
		switch {
		case def == "TRUE" || def == "FALSE":
			e.Type = catalog.TypeBool
			def = map[string]string{"TRUE": "ON", "FALSE": "OFF"}[def]
		case o.hint == "" && !o.noValue && def == "":
			e.Type = catalog.TypeBool
		case o.hint == "#":
			e.Type = catalog.TypeInt
			if def != "" && !myIntRe.MatchString(def) {
				e.Type = catalog.TypeString
			}
		default:
			e.Type = catalog.TypeString
		}
		if m := myEnumRe.FindStringSubmatch(o.desc); m != nil && e.Type != catalog.TypeBool {
			for _, v := range strings.Split(m[1], ",") {
				if v = strings.TrimSpace(v); v != "" {
					e.Values = append(e.Values, v)
				}
			}
			if len(e.Values) > 1 {
				e.Type = catalog.TypeEnum
			} else {
				e.Values = nil
			}
		}
		if host != "" && strings.Contains(def, host) {
			e.DefaultText = strings.ReplaceAll(def, host, "<hostname>")
			def = ""
		}
		if n == "thread-pool-size" {
			e.DefaultText, def = "number of CPU cores", ""
		}
		e.Default = def
		if e.Description == "" {
			e.Description = "Listed by --verbose --help without a description."
		}
		if secretName(n) {
			e.Secret = true
			e.Default, e.DefaultText = "", "not set"
		}
		out = append(out, e)
	}
	return out
}

// buildMariaDB reads the captured help of mariadbd and the mariadb client.
func buildMariaDB(serverHelp, clientHelp string) *catalog.DataFile {
	sopts, sorder := mariadbHelp(serverHelp)
	copts, corder := mariadbHelp(clientHelp)
	host := ""
	if o := sopts["log-basename"]; o != nil {
		host = o.def
	}
	src := "MariaDB " + mariadbVersion
	entries := mariadbEntries(sopts, sorder, "mysqld", "", src+" mariadbd --verbose --help", host)
	nServer := len(entries)
	entries = append(entries, mariadbEntries(copts, corder, "client", "Client", src+" mariadb --verbose --help", host)...)
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Key < entries[j].Key })
	log.Printf("mariadb: %d server options, %d client options", nServer, len(entries)-nServer)
	return &catalog.DataFile{Project: "MariaDB", Version: mariadbVersion,
		Sources: []string{"mariadbd --no-defaults --verbose --help (" + mariadbVersion + ")", "mariadb --no-defaults --verbose --help (" + mariadbVersion + ")"},
		Entries: entries}
}
