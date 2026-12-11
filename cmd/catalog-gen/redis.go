package main

import (
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/catalog"
	"github.com/paulmataruso/easyims/internal/cfgformat"
)

// Redis: every directive of the config table in src/config.c (types,
// compiled defaults, enum values, aliases), documented by the comment blocks
// of the upstream redis.conf (grouped by its "#### SECTION ####" banners),
// cross-checked against CONFIG GET * of the installed server (a local
// capture: the directives that need a runtime value for their default).

// redisExtraDirectives are config-file directives that aren't in the config
// table (they're handled by the config loader itself) and may repeat.
var redisExtraDirectives = []string{"include", "loadmodule", "rename-command", "user"}

// redisMulti are directives given once per line, as often as needed.
var redisMulti = map[string]bool{
	"save": true, "include": true, "loadmodule": true, "rename-command": true, "user": true,
	"client-output-buffer-limit": true,
}

// redisDefaultOverrides are compiled defaults of special directives that the
// shipped redis.conf overrides, so CONFIG GET can't tell them.
var redisDefaultOverrides = map[string]string{
	"bind": "* -::*", // redis.conf: "like the default, all available interfaces"
	"dir":  "./",
}

type redisCfg struct {
	name  string
	alias string
	kind  string // Bool, String, SDS, Enum, Int, ..., Special
	flags string
	args  []string
}

var (
	redisCreateRe = regexp.MustCompile(`^\s*create(\w+)Config\((.*)\),?\s*(?:/\*.*\*/)?\s*$`)
	redisEnumRe   = regexp.MustCompile(`(?s)configEnum (\w+)\[\] = \{(.*?)\};`)
	redisEnumItem = regexp.MustCompile(`\{\s*"([^"]+)"\s*,\s*([^}]+?)\s*\}`)
)

// splitCArgs splits a C argument list at top-level commas.
func splitCArgs(s string) []string {
	var out []string
	depth, start := 0, 0
	inStr := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inStr:
			if c == '\\' {
				i++
			} else if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == '(' || c == '{':
			depth++
		case c == ')' || c == '}':
			depth--
		case c == ',' && depth == 0:
			out = append(out, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

// redisConfigTable reads the static_configs table of config.c, skipping
// entries compiled in only under #ifdef.
func redisConfigTable(src string) []redisCfg {
	i := strings.Index(src, "standardConfig static_configs[] = {")
	if i < 0 {
		return nil
	}
	body := src[i:]
	if j := strings.Index(body, "\n};"); j > 0 {
		body = body[:j]
	}
	var out []redisCfg
	cond := 0
	for _, l := range strings.Split(body, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, "#if"):
			cond++
			continue
		case strings.HasPrefix(t, "#endif"):
			cond--
			continue
		}
		if cond > 0 {
			continue
		}
		m := redisCreateRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		args := splitCArgs(m[2])
		if len(args) < 3 {
			continue
		}
		c := redisCfg{name: strings.Trim(args[0], `"`), kind: m[1], flags: args[2], args: args}
		if args[1] != "NULL" {
			c.alias = strings.Trim(args[1], `"`)
		}
		out = append(out, c)
	}
	return out
}

func redisEnums(src string) map[string][][2]string {
	out := map[string][][2]string{}
	for _, m := range redisEnumRe.FindAllStringSubmatch(src, -1) {
		for _, it := range redisEnumItem.FindAllStringSubmatch(m[2], -1) {
			out[m[1]] = append(out[m[1]], [2]string{it[1], it[2]})
		}
	}
	return out
}

// cInt evaluates a C integer expression of literals, '*' and '<<'.
func cInt(expr string) (int64, bool) {
	expr = strings.ReplaceAll(expr, " ", "")
	if strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") {
		expr = expr[1 : len(expr)-1]
	}
	lit := func(s string) (int64, bool) {
		s = strings.TrimRight(s, "uUlL")
		v, err := strconv.ParseInt(s, 0, 64)
		return v, err == nil
	}
	if a, b, ok := strings.Cut(expr, "<<"); ok {
		x, ok1 := cInt(a)
		y, ok2 := cInt(b)
		return x << y, ok1 && ok2
	}
	v := int64(1)
	for _, p := range strings.Split(expr, "*") {
		x, ok := lit(p)
		if !ok {
			return 0, false
		}
		v *= x
	}
	return v, true
}

// redisSize renders a byte count the way redis.conf writes sizes.
func redisSize(n int64) string {
	switch {
	case n == 0:
		return "0"
	case n%(1<<30) == 0:
		return fmt.Sprintf("%dgb", n>>30)
	case n%(1<<20) == 0:
		return fmt.Sprintf("%dmb", n>>20)
	case n%(1<<10) == 0:
		return fmt.Sprintf("%dkb", n>>10)
	}
	return strconv.FormatInt(n, 10)
}

// redisTyped returns the catalog type, compiled default (ok=false when the
// source doesn't say, e.g. a macro), enum values and whether it is a size.
func redisTyped(c redisCfg, enums map[string][][2]string) (typ, def string, ok bool, values []string, size bool) {
	a := c.args
	switch c.kind {
	case "Bool":
		if len(a) > 4 {
			return catalog.TypeBool, map[string]string{"1": "yes", "0": "no"}[a[4]], a[4] == "1" || a[4] == "0", nil, false
		}
	case "String", "SDS":
		if len(a) > 5 {
			switch {
			case a[5] == "NULL":
				return catalog.TypeString, "", true, nil, false
			case strings.HasPrefix(a[5], `"`):
				v, err := strconv.Unquote(a[5])
				return catalog.TypeString, v, err == nil, nil, false
			}
			return catalog.TypeString, "", false, nil, false
		}
	case "Enum":
		if len(a) > 5 {
			items := enums[a[3]]
			seen := map[string]bool{}
			for _, it := range items {
				if !seen[it[0]] {
					values = append(values, it[0])
					seen[it[0]] = true
				}
			}
			typ = catalog.TypeEnum
			if strings.Contains(c.flags, "MULTI_ARG_CONFIG") {
				typ = catalog.TypeString // several flags at once
			}
			for _, it := range items {
				if it[1] == a[5] {
					return typ, it[0], true, values, false
				}
			}
			return typ, "", false, values, false
		}
	case "Special":
		return catalog.TypeString, "", false, nil, false
	default: // integer kinds: name, alias, flags, lower, upper, var, default, type, ...
		if len(a) > 7 {
			size = strings.Contains(a[7], "MEMORY_CONFIG")
			v, ok := cInt(a[6])
			if !ok {
				return catalog.TypeInt, "", false, nil, size
			}
			if size {
				return catalog.TypeString, redisSize(v), true, nil, true
			}
			if strings.Contains(a[7], "OCTAL_CONFIG") {
				return catalog.TypeString, strconv.FormatInt(v, 8), true, nil, false
			}
			return catalog.TypeInt, strconv.FormatInt(v, 10), true, nil, false
		}
	}
	return catalog.TypeString, "", false, nil, false
}

type redisDoc struct {
	group   string
	desc    string
	example string
	line    int
	active  []string // values of the directive's active lines
}

var (
	redisConfActiveRe = regexp.MustCompile(`^([a-z][a-z0-9-]*)\s+(.*?)\s*$`)
	redisConfCommRe   = regexp.MustCompile(`^#\s?([a-z][a-z0-9-]*)\s+\S`)
	redisBannerRe     = regexp.MustCompile(`^#{3,}\s*(\S.*?)\s*#{3,}$`)
	redisConfUsageRe  = regexp.MustCompile(`^#\s+([a-z][a-z0-9-]*) <`)
	redisNoteRe       = regexp.MustCompile(`\s{2,}#\s.*$`)
)

// redisConfDocs reads redis.conf: each blank-line separated block documents
// the directives it shows (set or commented out); a block of prose alone
// documents the directives of the block that follows it.
func redisConfDocs(conf string, known map[string]bool) map[string]*redisDoc {
	lines := strings.Split(conf, "\n")
	docs := map[string]*redisDoc{}
	section := ""
	var block []int
	pending := ""
	flush := func() {
		if len(block) == 0 {
			return
		}
		var names []string
		seen := map[string]bool{}
		var text []string
		example := map[string]string{}
		first := map[string]int{}
		for _, i := range block {
			l := lines[i]
			if m := redisConfActiveRe.FindStringSubmatch(l); m != nil && !strings.HasPrefix(l, "#") && known[m[1]] {
				if !seen[m[1]] {
					seen[m[1]] = true
					names = append(names, m[1])
					first[m[1]] = i + 1
				}
				if d := docs[m[1]]; d != nil {
					d.active = append(d.active, m[2])
				} else {
					docs[m[1]] = &redisDoc{active: []string{m[2]}, line: -1}
				}
				continue
			}
			c := strings.TrimPrefix(strings.TrimPrefix(l, "#"), " ")
			m := redisConfCommRe.FindStringSubmatch(l)
			if m == nil {
				m = redisConfUsageRe.FindStringSubmatch(l) // "#   user <username> ... acl rules ..."
			}
			if m != nil && known[m[1]] {
				if !seen[m[1]] {
					seen[m[1]] = true
					names = append(names, m[1])
					first[m[1]] = i + 1
				}
				if example[m[1]] == "" {
					example[m[1]] = redisNoteRe.ReplaceAllString(strings.TrimSpace(c), "")
				}
				text = append(text, "    "+strings.TrimSpace(c))
				continue
			}
			text = append(text, strings.TrimRight(c, " "))
		}
		desc := redisParagraphs(text)
		if len(names) == 0 {
			pending = desc
		} else {
			if strings.TrimSpace(desc) == "" {
				desc = pending
			}
			pending = ""
			for _, n := range names {
				d := docs[n]
				if d == nil {
					d = &redisDoc{line: -1}
					docs[n] = d
				}
				if d.line < 0 || d.desc == "" && desc != "" {
					d.group, d.desc, d.line = section, desc, first[n]
					if d.example == "" {
						d.example = example[n]
					}
				}
			}
		}
		block = nil
	}
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if m := redisBannerRe.FindStringSubmatch(t); m != nil {
			flush()
			pending = ""
			section = cfgformat.RedisSection(m[1])
			continue
		}
		if t == "" {
			flush()
			continue
		}
		block = append(block, i)
	}
	flush()
	return docs
}

// redisParagraphs joins comment lines into paragraphs ("#" alone separates
// them), keeping the line breaks inside a paragraph.
func redisParagraphs(text []string) string {
	var paras []string
	var cur []string
	for _, t := range text {
		if strings.TrimSpace(t) == "" {
			if len(cur) > 0 {
				paras = append(paras, strings.Join(cur, "\n"))
				cur = nil
			}
			continue
		}
		cur = append(cur, t)
	}
	if len(cur) > 0 {
		paras = append(paras, strings.Join(cur, "\n"))
	}
	return strings.Join(paras, "\n\n")
}

// redisBuild assembles the Redis catalog. configGet is CONFIG GET * of the
// installed server (name -> value) and installedConf the redis.conf it runs
// with; it returns the entries and every directive name (with aliases) the
// config file accepts.
func redisBuild(configC, upstreamConf, installedConf string, configGet map[string]string) ([]catalog.Entry, []string) {
	table := redisConfigTable(configC)
	enums := redisEnums(configC)
	known := map[string]bool{}
	for _, c := range table {
		known[c.name] = true
		if c.alias != "" {
			known[c.alias] = true
		}
	}
	for _, n := range redisExtraDirectives {
		known[n] = true
	}
	docs := redisConfDocs(upstreamConf, known)
	setInstalled := map[string]bool{}
	for _, l := range strings.Split(installedConf, "\n") {
		if m := redisConfActiveRe.FindStringSubmatch(l); m != nil && !strings.HasPrefix(l, "#") {
			setInstalled[m[1]] = true
		}
	}

	var entries []catalog.Entry
	mk := func(name string) catalog.Entry {
		e := catalog.Entry{Key: "redis:" + name, Kind: "redis", Name: name, Impact: catalog.ImpactRestart,
			Source: "Redis " + redisVersion + " redis.conf and src/config.c", Multi: redisMulti[name]}
		if d := docs[name]; d != nil && d.line > 0 {
			e.Group, e.Section, e.Description, e.Example = d.group, d.group, d.desc, d.example
			e.URL = redisBlob + "redis.conf#L" + strconv.Itoa(d.line)
		} else {
			e.URL = redisBlob + "src/config.c"
		}
		if e.Group == "" {
			e.Group, e.Section = "Other", "Other"
		}
		e.Secret = secretName(name) || name == "masterauth"
		return e
	}
	undocumented := 0
	for _, c := range table {
		e := mk(c.name)
		typ, def, ok, values, size := redisTyped(c, enums)
		e.Type, e.Values = typ, values
		if c.alias != "" {
			e.Aliases = []string{c.alias}
		}
		if !ok {
			// A macro or a special directive: the installed server's value
			// when its redis.conf doesn't set it, else the upstream file's.
			if v, has := redisDefaultOverrides[c.name]; has {
				def = v
			} else if v, has := configGet[c.name]; has && !setInstalled[c.name] && (c.alias == "" || !setInstalled[c.alias]) {
				def = v
			} else if d := docs[c.name]; d != nil && len(d.active) == 1 {
				def = strings.Trim(d.active[0], `"`)
			} else if d != nil && len(d.active) > 1 {
				e.DefaultText = strings.Join(d.active, "; ")
			}
		}
		if e.Multi && len(docs[c.name].activeOrNil()) > 1 {
			e.DefaultText = strings.Join(docs[c.name].active, "; ")
			def = ""
		}
		e.Default = def
		if size {
			e.Description = strings.TrimSpace(e.Description + "\n\nSizes are written like 64mb or 1gb (1k = 1000 bytes, 1kb = 1024 bytes).")
		}
		if strings.Contains(c.flags, "HIDDEN_CONFIG") {
			e.Description = strings.TrimSpace(e.Description + "\n\nHidden directive (not listed by CONFIG GET): meant for testing and debugging.")
		} else if _, inGet := configGet[c.name]; !inGet {
			log.Printf("redis: %s is not listed by CONFIG GET of the installed server", c.name)
		}
		if e.Description == "" {
			undocumented++
			e.Description = "Not described in redis.conf."
		}
		if e.Secret {
			e.Default, e.DefaultText = "", "not set"
		}
		entries = append(entries, e)
	}
	for _, n := range redisExtraDirectives {
		e := mk(n)
		e.Type = catalog.TypeString
		if e.Description == "" {
			undocumented++
			e.Description = "Not described in redis.conf."
		}
		entries = append(entries, e)
	}
	log.Printf("redis: %d directives (%d without a redis.conf description)", len(entries), undocumented)

	names := make([]string, 0, len(known))
	for n := range known {
		names = append(names, n)
	}
	sort.Strings(names)
	return entries, names
}

func (d *redisDoc) activeOrNil() []string {
	if d == nil {
		return nil
	}
	return d.active
}

const redisVersion = "8.0.5"

var (
	redisRaw  = "https://raw.githubusercontent.com/redis/redis/" + redisVersion + "/"
	redisBlob = "https://github.com/redis/redis/blob/" + redisVersion + "/"
)

// buildRedis downloads config.c and redis.conf at the pinned tag and reads
// the local captures of the installed server.
func buildRedis(f *fetcher, configGetJSON []byte, installedConf string) (*catalog.DataFile, []string, error) {
	configC, err := f.get(redisRaw + "src/config.c")
	if err != nil {
		return nil, nil, err
	}
	conf, err := f.get(redisRaw + "redis.conf")
	if err != nil {
		return nil, nil, err
	}
	var get map[string]string
	if err := json.Unmarshal(configGetJSON, &get); err != nil {
		return nil, nil, fmt.Errorf("CONFIG GET capture: %w", err)
	}
	if installedConf == "" {
		installedConf = string(conf)
	}
	entries, names := redisBuild(string(configC), string(conf), installedConf, get)
	return &catalog.DataFile{Project: "Redis", Version: redisVersion,
		Sources: []string{redisRaw + "src/config.c", redisRaw + "redis.conf", "CONFIG GET * of the installed redis-server " + redisVersion},
		Entries: entries}, names, nil
}
