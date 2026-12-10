package main

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/catalog"
)

// srcParam is a module parameter exported by a module's param_export_t table.
type srcParam struct {
	name, typ, def, file string
	line                 int
}

var (
	paramTableRe = regexp.MustCompile(`(?s)param_export_t\s+\w+\s*\[\s*\]\s*=\s*\{(.*?)\n[ \t]*\}\s*;`)
	paramRowRe   = regexp.MustCompile(`\{\s*"([A-Za-z0-9_.\-]+)"\s*,\s*([A-Z_|()\s]+?)\s*,\s*([^{}]*?)\s*\}`)
	numLitRe     = regexp.MustCompile(`^[-+]?(?:0[xX][0-9a-fA-F]+|\d+)[uUlL]*$`)
	strLitRe     = regexp.MustCompile(`^(?:str_init|STR_STATIC_INIT)?\(?\s*\{?\s*"((?:[^"\\]|\\.)*)"`)
	fieldRefRe   = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\.([A-Za-z_][A-Za-z0-9_]*)$`)
	cCommentRe   = regexp.MustCompile(`/\*.*?\*/|//.*$`)
	cDefineRe    = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*define[ \t]+([A-Za-z_][A-Za-z0-9_]*)[ \t]+([^\n/]+?)[ \t]*(?:/[*/].*)?$`)
)

// sourceParams parses the param_export_t tables of a module's C sources.
// Defaults come from the initializer of the exported variable when it is a
// literal (or a #define of one in the module).
func sourceParams(code map[string][]byte) []srcParam {
	files := make([]string, 0, len(code))
	for f := range code {
		files = append(files, f)
	}
	sort.Strings(files)
	macros := map[string]string{}
	for _, f := range files {
		for _, m := range cDefineRe.FindAllStringSubmatch(string(code[f]), -1) {
			if _, ok := macros[m[1]]; !ok {
				macros[m[1]] = strings.TrimSpace(m[2])
			}
		}
	}
	var out []srcParam
	seen := map[string]bool{}
	for _, f := range files {
		if !strings.HasSuffix(f, ".c") {
			continue
		}
		src := string(code[f])
		for _, tm := range paramTableRe.FindAllStringSubmatchIndex(src, -1) {
			body := src[tm[2]:tm[3]]
			for _, rm := range paramRowRe.FindAllStringSubmatchIndex(body, -1) {
				name := body[rm[2]:rm[3]]
				if seen[name] {
					continue
				}
				seen[name] = true
				flags, target := body[rm[4]:rm[5]], body[rm[6]:rm[7]]
				p := srcParam{name: name, typ: "string", file: f, line: 1 + strings.Count(src[:tm[2]+rm[0]], "\n")}
				if strings.Contains(flags, "INT") {
					p.typ = "int"
				}
				if v, ok := cVarInit(code, files, target, macros); ok {
					p.def = v
				}
				out = append(out, p)
			}
		}
	}
	return out
}

// cVarInit finds the literal initializer of "&var" (or "&var.s" for a str).
func cVarInit(code map[string][]byte, files []string, target string, macros map[string]string) (string, bool) {
	t := strings.TrimSpace(target)
	for _, cast := range []string{"(void *)", "(void*)", "(char **)", "(char**)", "(int *)", "(int*)"} {
		t = strings.TrimSpace(strings.TrimPrefix(t, cast))
	}
	if !strings.HasPrefix(t, "&") {
		return "", false // a setter function
	}
	t = strings.TrimSuffix(strings.TrimPrefix(t, "&"), ".s")
	if m := fieldRefRe.FindStringSubmatch(t); m != nil {
		// &default_cfg.field: a designated initializer ".field = value" of
		// the struct variable (the cfg framework's default_*_cfg pattern).
		decl := regexp.MustCompile(`(?s)\b` + regexp.QuoteMeta(m[1]) + `\s*=\s*\{(.*?)\n\s*\}\s*;`)
		field := regexp.MustCompile(`\.` + regexp.QuoteMeta(m[2]) + `\s*=\s*([^,\n}]+)`)
		for _, f := range files {
			d := decl.FindStringSubmatch(string(code[f]))
			if d == nil {
				continue
			}
			if v := field.FindStringSubmatch(d[1]); v != nil {
				return cLiteral(strings.TrimSpace(cCommentRe.ReplaceAllString(v[1], "")), macros, 0)
			}
		}
		return "", false
	}
	if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(t) {
		return "", false
	}
	re := regexp.MustCompile(`(?m)^[ \t]*(?:static[ \t]+)?(?:const[ \t]+)?(?:(?:unsigned|signed|long|short|int|char|str|double|float|size_t|time_t|u?int\d*_t)[ \t*]+)+` + regexp.QuoteMeta(t) + `[ \t]*(?:\[[^\]]*\])?[ \t]*=[ \t]*([^;]+);`)
	for _, f := range files {
		m := re.FindStringSubmatch(string(code[f]))
		if m == nil {
			continue
		}
		return cLiteral(strings.TrimSpace(m[1]), macros, 0)
	}
	return "", false
}

func cLiteral(v string, macros map[string]string, depth int) (string, bool) {
	v = strings.TrimSpace(v)
	if numLitRe.MatchString(v) {
		v = strings.TrimRight(v, "uUlL")
		if strings.HasPrefix(v, "0x") || strings.HasPrefix(v, "0X") {
			if n, err := strconv.ParseInt(v[2:], 16, 64); err == nil {
				return strconv.FormatInt(n, 10), true
			}
			return "", false
		}
		return strings.TrimPrefix(v, "+"), true
	}
	if m := strLitRe.FindStringSubmatch(v); m != nil {
		s, err := strconv.Unquote(`"` + m[1] + `"`)
		if err != nil {
			s = m[1]
		}
		return s, true
	}
	if depth < 3 {
		inner := strings.TrimSuffix(strings.TrimPrefix(v, "("), ")")
		if d, ok := macros[inner]; ok {
			return cLiteral(d, macros, depth+1)
		}
	}
	return "", false
}

// customGlobalParam documents the script-defined "group.variable = value
// desc ..." parameters with one pattern entry.
func customGlobalParam(md string) (catalog.Entry, bool) {
	const heading = "Custom Global Parameters"
	var lines []string
	in, inFence := false, false
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			inFence = !inFence
		}
		if !inFence && strings.HasPrefix(l, "## ") {
			if in {
				break
			}
			in = strings.TrimSpace(strings.TrimPrefix(l, "## ")) == heading
			continue
		}
		if in {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return catalog.Entry{}, false
	}
	desc, example, _ := coreBody("pstn.gw_ip", lines)
	return catalog.Entry{
		Key: "core:group.variable", Kind: "core", Section: "Core", Group: "Custom global parameters", Name: "group.variable",
		Type: catalog.TypeString, Pattern: true, Impact: catalog.ImpactRestart,
		Source:      "Kamailio " + kamailioVersion + " core cookbook",
		URL:         "https://www.kamailio.org/wikidocs/cookbooks/6.0.x/core/#" + mkdocsSlug(heading),
		Description: desc, Example: example,
	}, true
}

// moduleOverview returns the text of the module's "Overview" section,
// without its subsections.
func moduleOverview(mod string, files map[string][]byte, ents map[string]string) string {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		// <mod>_admin.xml first
		ai, aj := strings.HasSuffix(names[i], "_admin.xml"), strings.HasSuffix(names[j], "_admin.xml")
		if ai != aj {
			return ai
		}
		return names[i] < names[j]
	})
	for _, n := range names {
		root, _ := parseDocbook(files[n], ents)
		if root == nil {
			continue
		}
		var ov *node
		root.walk(func(x *node) bool {
			if ov != nil {
				return false
			}
			if x.name == "section" {
				if t := titleOf(x); t != nil && strings.EqualFold(collapse(inlineText(t)), "overview") {
					ov = x
					return false
				}
			}
			return true
		})
		if ov == nil {
			continue
		}
		flat := &node{}
		for _, c := range ov.children {
			if c.name != "section" {
				flat.children = append(flat.children, c)
			}
		}
		if t := strings.TrimSpace(blockText(flat)); t != "" {
			return t
		}
	}
	return ""
}
