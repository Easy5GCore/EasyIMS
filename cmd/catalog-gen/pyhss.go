package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/paulmataruso/easyims/internal/catalog"
)

func buildPyHSS(f *fetcher) (*catalog.DataFile, error) {
	tgz, err := f.get(pyhssTarball)
	if err != nil {
		return nil, err
	}
	cfg, code, err := pyhssSources(tgz)
	if err != nil {
		return nil, err
	}
	df := &catalog.DataFile{Project: "pyHSS", Version: pyhssVersion, Sources: []string{pyhssTarball + " (config.yaml, lib/, services/)"}}
	entries, err := pyhssConfig(cfg)
	if err != nil {
		return nil, err
	}
	extra := pyhssCodeKeys(code, entries)
	log.Printf("pyhss: %d keys in config.yaml, %d more read by the code", len(entries), len(extra))
	df.Entries = append(entries, extra...)
	return df, nil
}

// pyhssSources returns config.yaml and the Python sources (path -> text).
func pyhssSources(tgz []byte) (string, map[string]string, error) {
	zr, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return "", nil, err
	}
	tr := tar.NewReader(zr)
	cfg := ""
	code := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		parts := strings.SplitN(h.Name, "/", 2)
		if len(parts) != 2 {
			continue
		}
		rel := parts[1]
		switch {
		case rel == "config.yaml":
			b, err := io.ReadAll(tr)
			if err != nil {
				return "", nil, err
			}
			cfg = string(b)
		case (strings.HasPrefix(rel, "lib/") || strings.HasPrefix(rel, "services/")) && strings.HasSuffix(rel, ".py"):
			b, err := io.ReadAll(io.LimitReader(tr, 8<<20))
			if err != nil {
				return "", nil, err
			}
			code[rel] = string(b)
		}
	}
	if cfg == "" {
		return "", nil, fmt.Errorf("config.yaml not found in tarball")
	}
	return cfg, code, nil
}

var (
	yKeyRe       = regexp.MustCompile(`^(\s*)([A-Za-z_][A-Za-z0-9_]*)\s*:(?:\s+(.*?))?\s*$`)
	yCommentRe   = regexp.MustCompile(`^(\s*)#+\s?(.*)$`)
	yCommentedKV = regexp.MustCompile(`^(\s*)#\s?(\s*)([A-Za-z_][A-Za-z0-9_]*):(?:\s+(.*?))?\s*$`)
)

type yLine struct {
	indent  int
	key     string
	value   string // raw text after the colon (may hold an inline comment)
	comment string // preceding comment block
	line    int
	example bool // only present as a commented-out example
}

// pyhssConfig documents every key of config.yaml. Values come from parsing
// the YAML; descriptions from the comments above (or after) each key.
// Commented-out example keys (e.g. the MySQL database block) are included as
// settings without a default.
func pyhssConfig(src string) ([]catalog.Entry, error) {
	var doc any
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		return nil, fmt.Errorf("config.yaml: %w", err)
	}
	lines := strings.Split(src, "\n")
	var items []yLine
	var pending []string
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if strings.TrimSpace(l) == "" {
			pending = nil
			continue
		}
		if m := yCommentedKV.FindStringSubmatch(l); m != nil && commentedKey(lines, i, m) {
			ind := len(m[1]) + len(m[2])
			items = append(items, yLine{indent: ind, key: m[3], value: m[4], comment: strings.Join(pending, "\n"), line: i + 1, example: true})
			continue
		}
		if m := yCommentRe.FindStringSubmatch(l); m != nil {
			t := strings.TrimSpace(m[2])
			if t != "" {
				pending = append(pending, t)
			}
			continue
		}
		if m := yKeyRe.FindStringSubmatch(l); m != nil {
			items = append(items, yLine{indent: len(m[1]), key: m[2], value: m[3], comment: strings.Join(pending, "\n"), line: i + 1})
			pending = nil
		} else {
			pending = nil
		}
	}

	type frame struct {
		indent  int
		key     string
		comment string
	}
	var stack []frame
	var exStack []frame
	var out []catalog.Entry
	seen := map[string]bool{}
	skipBelow := -1
	for idx, it := range items {
		if !it.example && skipBelow >= 0 {
			if it.indent > skipBelow {
				continue // keys inside a list of mappings
			}
			skipBelow = -1
		}
		st := &stack
		if it.example {
			// Commented-out blocks nest among themselves, under the real keys
			// at a lower indentation.
			if len(exStack) == 0 || it.indent <= exStack[0].indent {
				exStack = nil
				for _, f := range stack {
					if f.indent < it.indent {
						exStack = append(exStack, f)
					}
				}
			}
			st = &exStack
		} else {
			exStack = nil
		}
		for len(*st) > 0 && (*st)[len(*st)-1].indent >= it.indent {
			*st = (*st)[:len(*st)-1]
		}
		var parts []string
		for _, f := range *st {
			parts = append(parts, f.key)
		}
		parent := strings.Join(parts, ".")
		path := it.key
		if parent != "" {
			path = parent + "." + it.key
		}
		raw, inline := splitYAMLComment(it.value)
		var isParent bool
		if v, ok := lookupYAML(doc, path); ok && !it.example {
			_, isParent = v.(map[string]any)
			if _, isList := v.([]any); isList {
				skipBelow = it.indent
			}
		} else {
			isParent = raw == "" && idx+1 < len(items) && items[idx+1].indent > it.indent && items[idx+1].example == it.example
		}
		if isParent {
			*st = append(*st, frame{indent: it.indent, key: it.key, comment: cleanYAMLComment(it.comment)})
			continue
		}
		val, found := lookupYAML(doc, path)
		if it.example {
			found = false
		}
		e := catalog.Entry{
			Key: "yaml:" + path, Kind: "yaml", Section: parent, Group: parent, Name: it.key,
			Impact: catalog.ImpactRestart, Source: "pyHSS " + pyhssVersion + " config.yaml",
			URL: fmt.Sprintf("https://github.com/pyhss/pyhss/blob/%s/config.yaml#L%d", pyhssVersion, it.line),
		}
		if e.Group == "" {
			e.Group = "general"
		}
		var desc []string
		if c := cleanYAMLComment(it.comment); c != "" {
			desc = append(desc, c)
		}
		if inline != "" {
			desc = append(desc, inline)
		}
		if len(desc) == 0 {
			// Use the comment of the enclosing block ("# SCTP Socket Parameters").
			for i := len(*st) - 1; i >= 0; i-- {
				if c := (*st)[i].comment; c != "" {
					desc = append(desc, c)
					break
				}
			}
		}
		if found {
			e.Type, e.Default = yamlValue(val)
		} else {
			var v any
			if raw != "" {
				var m map[string]any
				if yaml.Unmarshal([]byte("v: "+raw), &m) == nil {
					v = m["v"]
				}
			}
			e.Type, e.Example = yamlValue(v)
			desc = append(desc, "Not set in the upstream default config, which shows it only as a commented-out example.")
		}
		e.Description = strings.Join(desc, "\n\n")
		e.Secret = secretName(it.key)
		e.Unit = pyhssUnit(e.Description)
		if seen[e.Key] {
			continue
		}
		seen[e.Key] = true
		out = append(out, e)
	}
	return out, nil
}

// commentedKey decides whether a "# key: value" comment line is a
// commented-out setting rather than prose ("# Note: SCTP works ...").
func commentedKey(lines []string, i int, m []string) bool {
	v := strings.TrimSpace(m[4])
	switch {
	case v == "":
		// "# database:" opens a commented block if the next line continues it.
		if i+1 < len(lines) {
			if n := yCommentedKV.FindStringSubmatch(lines[i+1]); n != nil && len(n[1])+len(n[2]) > len(m[1])+len(m[2]) {
				return true
			}
		}
		return false
	case strings.HasPrefix(v, "'") || strings.HasPrefix(v, `"`) || strings.HasPrefix(v, "["):
		return true
	}
	return !strings.Contains(v, " ")
}

func splitYAMLComment(v string) (string, string) {
	inQ := byte(0)
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case inQ != 0:
			if c == inQ {
				inQ = 0
			}
		case c == '"' || c == '\'':
			inQ = c
		case c == '#' && (i == 0 || v[i-1] == ' ' || v[i-1] == '\t'):
			return strings.TrimSpace(v[:i]), strings.TrimSpace(strings.TrimLeft(v[i:], "# "))
		}
	}
	return strings.TrimSpace(v), ""
}

func cleanYAMLComment(c string) string {
	var out []string
	for _, l := range strings.Split(c, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(l, "#"))
		if l == "" {
			continue
		}
		out = append(out, l)
	}
	// Keep list-like lines ("tcp - ...", "IMSI_UNKNOWN - ...") on their own lines.
	var sb strings.Builder
	for i, l := range out {
		if i > 0 {
			if listish(l) {
				sb.WriteString("\n- ")
			} else {
				sb.WriteString(" ")
			}
		} else if listish(l) {
			sb.WriteString("- ")
		}
		sb.WriteString(l)
	}
	return sb.String()
}

var listishRe = regexp.MustCompile(`^[A-Za-z_0-9]+ - `)

func listish(l string) bool { return listishRe.MatchString(l) }

func lookupYAML(doc any, path string) (any, bool) {
	cur := doc
	for _, p := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[p]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// yamlValue returns a catalog type and the value rendered as text.
func yamlValue(v any) (string, string) {
	switch x := v.(type) {
	case nil:
		return catalog.TypeString, ""
	case bool:
		return catalog.TypeBool, strconv.FormatBool(x)
	case int, int64, uint64, int32:
		return catalog.TypeInt, fmt.Sprint(x)
	case float64:
		return catalog.TypeFloat, strconv.FormatFloat(x, 'f', -1, 64)
	case string:
		return catalog.TypeString, x
	case []any:
		b, _ := json.Marshal(x)
		return catalog.TypeList, string(b)
	case map[string]any:
		b, _ := json.Marshal(x)
		return catalog.TypeString, string(b)
	}
	return catalog.TypeString, fmt.Sprint(v)
}

var (
	pyUnitS   = regexp.MustCompile(`(?i)\bin seconds\b|, in seconds|\(seconds\)|\bseconds\b`)
	pyUnitMin = regexp.MustCompile(`(?i)\bin minutes\b`)
)

func pyhssUnit(desc string) string {
	switch {
	case pyUnitMin.MatchString(desc):
		return "min"
	case pyUnitS.MatchString(desc):
		return "s"
	}
	return ""
}

// --- keys read by the code ---

var (
	pyChainRe = regexp.MustCompile(`\bconfig((?:\[\s*['"][A-Za-z_][A-Za-z0-9_]*['"]\s*\]|\.get\(\s*['"][A-Za-z_][A-Za-z0-9_]*['"]\s*(?:,\s*(?:[^()]|\([^()]*\))*?)?\))+)`)
	pySegRe   = regexp.MustCompile(`\[\s*['"]([A-Za-z_][A-Za-z0-9_]*)['"]\s*\]|\.get\(\s*['"]([A-Za-z_][A-Za-z0-9_]*)['"]\s*(?:,\s*((?:[^()]|\([^()]*\))*?))?\)`)
)

type codeKey struct {
	path     string
	def      string
	hasD     bool
	conflict bool // the code uses different fallbacks in different places
	files    map[string]bool
}

// pyhssCodeKeys finds config keys the code reads (config['a']['b'],
// config.get('a', {}).get('b', default)) that config.yaml lacks, and adds
// the code's fallback to keys it has.
func pyhssCodeKeys(code map[string]string, entries []catalog.Entry) []catalog.Entry {
	top := map[string]bool{}
	known := map[string]int{}
	for i, e := range entries {
		p := strings.TrimPrefix(e.Key, "yaml:")
		top[strings.Split(p, ".")[0]] = true
		known[p] = i
	}
	keys := map[string]*codeKey{}
	files := make([]string, 0, len(code))
	for f := range code {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		for _, m := range pyChainRe.FindAllStringSubmatch(code[f], -1) {
			var parts []string
			last := ""
			lastHas := false
			for _, s := range pySegRe.FindAllStringSubmatch(m[1], -1) {
				parts = append(parts, s[1]+s[2])
				last = strings.TrimSpace(s[3])
				lastHas = s[2] != "" && last != ""
			}
			if len(parts) < 2 || !top[parts[0]] {
				continue
			}
			if last == "{}" || last == "[]" && len(parts) < 2 {
				lastHas = false
			}
			p := strings.Join(parts, ".")
			k := keys[p]
			if k == nil {
				k = &codeKey{path: p, files: map[string]bool{}}
				keys[p] = k
			}
			k.files[f] = true
			if lastHas && last != "{}" {
				if !k.hasD {
					k.def, k.hasD = last, true
				} else if k.def != last {
					k.conflict = true
				}
			}
		}
	}
	// Drop intermediate maps (a.b when a.b.c is read too).
	var out []catalog.Entry
	paths := make([]string, 0, len(keys))
	for p := range keys {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		k := keys[p]
		parent := false
		for q := range keys {
			if strings.HasPrefix(q, p+".") {
				parent = true
				break
			}
		}
		if parent {
			continue
		}
		fl := make([]string, 0, len(k.files))
		for f := range k.files {
			fl = append(fl, f)
		}
		sort.Strings(fl)
		if i, ok := known[p]; ok {
			if k.hasD && !k.conflict {
				typ, v := pyLiteral(k.def)
				if typ != "" && v != entries[i].Default {
					shown := v
					if shown == "" {
						shown = "an empty value"
					}
					entries[i].Description = strings.TrimSpace(entries[i].Description + "\n\nIf the key is missing, pyHSS falls back to " + shown + " (" + fl[0] + ").")
				}
			}
			continue
		}
		if prefixKnown(known, p) {
			continue // e.g. hss.gsup when hss.gsup.bind_ip is documented
		}
		i := strings.LastIndex(p, ".")
		e := catalog.Entry{
			Key: "yaml:" + p, Kind: "yaml", Section: p[:i], Group: p[:i], Name: p[i+1:],
			Impact: catalog.ImpactRestart, Source: "pyHSS " + pyhssVersion + " source",
			URL:    fmt.Sprintf("https://github.com/pyhss/pyhss/blob/%s/%s", pyhssVersion, fl[0]),
			Secret: secretName(p[i+1:]),
		}
		e.Description = "Read by pyHSS (" + strings.Join(fl, ", ") + ") but not present in the upstream default config.yaml."
		if k.hasD {
			e.Type, e.Default = pyLiteral(k.def)
		}
		if e.Type == "" {
			e.Type = catalog.TypeString
			if k.hasD {
				e.DefaultText = k.def
			}
		}
		out = append(out, e)
	}
	return out
}

func prefixKnown(known map[string]int, p string) bool {
	for q := range known {
		if strings.HasPrefix(q, p+".") {
			return true
		}
	}
	return false
}

// pyLiteral converts a Python literal default to a catalog type and value.
func pyLiteral(s string) (string, string) {
	s = strings.TrimSpace(s)
	switch {
	case s == "True" || s == "False":
		return catalog.TypeBool, strings.ToLower(s)
	case s == "None":
		return catalog.TypeString, ""
	case s == "[]":
		return catalog.TypeList, "[]"
	case len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] && !strings.ContainsAny(s[1:len(s)-1], "'\"{}"):
		return catalog.TypeString, s[1 : len(s)-1]
	}
	if _, err := strconv.ParseInt(s, 10, 64); err == nil {
		return catalog.TypeInt, s
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return catalog.TypeFloat, s
	}
	return "", ""
}
