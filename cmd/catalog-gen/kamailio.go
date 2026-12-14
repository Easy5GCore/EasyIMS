package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/catalog"
)

func buildKamailio(f *fetcher) (*catalog.DataFile, error) {
	tgz, err := f.get(kamailioTarball)
	if err != nil {
		return nil, err
	}
	tree, err := kamailioTree(tgz)
	if err != nil {
		return nil, err
	}
	ents := map[string]string{}
	parseEntities(tree.entities, ents)

	df := &catalog.DataFile{Project: "Kamailio", Version: kamailioVersion, Sources: []string{
		kamailioTarball + " (src/modules/*/doc, param_export_t tables in src/modules/*/*.c)", kamailioCoreMD}}
	seen := map[string]bool{}
	modSet := map[string]bool{}
	for m := range tree.docs {
		modSet[m] = true
	}
	for m := range tree.code {
		modSet[m] = true
	}
	mods := make([]string, 0, len(modSet))
	for m := range modSet {
		mods = append(mods, m)
	}
	sort.Strings(mods)
	withParams, fromDocs, fromSrc, docOnly := 0, 0, 0, 0
	var docOnlyNames []string
	for _, mod := range mods {
		files := tree.docs[mod]
		names := make([]string, 0, len(files))
		for n := range files {
			names = append(names, n)
		}
		sort.Strings(names)
		n := 0
		docParams := map[string]bool{}
		for _, name := range names {
			es, err := moduleParams(mod, files[name], ents)
			if err != nil {
				log.Printf("kamailio: %s/doc/%s: %v (partial parse kept)", mod, name, err)
			}
			for _, e := range es {
				if seen[e.Key] {
					continue
				}
				seen[e.Key] = true
				docParams[e.Name] = true
				df.Entries = append(df.Entries, e)
				n++
				fromDocs++
			}
		}
		// Parameters the module exports but its docs don't describe.
		src := sourceParams(tree.code[mod])
		exported := map[string]bool{}
		for _, sp := range src {
			exported[sp.name] = true
			key := "modparam:" + mod + ":" + sp.name
			if seen[key] {
				continue
			}
			seen[key] = true
			e := catalog.Entry{
				Key: key, Kind: "modparam", Section: mod, Group: mod, Name: sp.name, Type: sp.typ, Default: sp.def,
				Impact: catalog.ImpactRestart, Source: "Kamailio " + kamailioVersion + " module source",
				Description: "Exported by the " + mod + " module (" + sp.file + ") but not described in its documentation.",
				URL:         kamailioSourceURL + mod + "/" + sp.file + "#L" + strconv.Itoa(sp.line),
				Secret:      secretName(sp.name),
			}
			df.Entries = append(df.Entries, e)
			n++
			fromSrc++
		}
		if len(src) > 0 {
			for p := range docParams {
				if !exported[p] {
					docOnly++
					docOnlyNames = append(docOnlyNames, mod+":"+p)
				}
			}
		}
		if n > 0 {
			withParams++
		}
		lm := catalog.Entry{
			Key: "loadmodule:" + mod, Kind: "loadmodule", Section: mod, Group: mod, Name: mod, Type: catalog.TypeFlag,
			Impact: catalog.ImpactRestart, Source: "Kamailio " + kamailioVersion + " module docs",
			Description: moduleOverview(mod, files, ents),
			URL:         "https://www.kamailio.org/docs/modules/6.0.x/modules/" + mod + ".html",
		}
		if len(files) == 0 {
			lm.Source = "Kamailio " + kamailioVersion + " module source"
			lm.URL = kamailioSourceURL + mod
			lm.Description = "The " + mod + " module has no documentation in Kamailio " + kamailioVersion + "."
		}
		df.Entries = append(df.Entries, lm)
	}
	log.Printf("kamailio: %d modules (%d with docs), %d with parameters; %d documented parameters, %d from source tables only; %d documented parameters missing from the export tables",
		len(mods), len(tree.docs), withParams, fromDocs, fromSrc, docOnly)
	sort.Strings(docOnlyNames)
	log.Printf("kamailio: documented but not in an export table (removed upstream, or exported by unusual code): %s", strings.Join(docOnlyNames, " "))

	md, err := f.get(kamailioCoreMD)
	if err != nil {
		return nil, err
	}
	core := coreParams(string(md))
	log.Printf("kamailio: %d core parameters", len(core))
	df.Entries = append(df.Entries, core...)
	if e, ok := customGlobalParam(string(md)); ok {
		df.Entries = append(df.Entries, e)
	}
	return df, nil
}

// kamTree holds the parts of the Kamailio tarball the generator reads.
type kamTree struct {
	docs     map[string]map[string][]byte // module -> doc/*.xml
	code     map[string]map[string][]byte // module -> *.c, *.h
	entities string                       // doc/docbook/entities.xml
}

// kamailioTree extracts src/modules/<mod>/doc/*.xml, the modules' C sources
// and doc/docbook/entities.xml.
func kamailioTree(tgz []byte) (*kamTree, error) {
	zr, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(zr)
	t := &kamTree{docs: map[string]map[string][]byte{}, code: map[string]map[string][]byte{}}
	add := func(m map[string]map[string][]byte, mod, name string) error {
		b, err := io.ReadAll(io.LimitReader(tr, 8<<20))
		if err != nil {
			return err
		}
		if m[mod] == nil {
			m[mod] = map[string][]byte{}
		}
		m[mod][name] = b
		return nil
	}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		parts := strings.Split(h.Name, "/")
		switch {
		// kamailio-6.0.5/src/modules/<mod>/doc/<file>.xml
		case len(parts) == 6 && parts[1] == "src" && parts[2] == "modules" && parts[4] == "doc" && strings.HasSuffix(parts[5], ".xml"):
			err = add(t.docs, parts[3], parts[5])
		// kamailio-6.0.5/src/modules/<mod>/<file>.c
		case len(parts) == 5 && parts[1] == "src" && parts[2] == "modules" && (strings.HasSuffix(parts[4], ".c") || strings.HasSuffix(parts[4], ".h")):
			err = add(t.code, parts[3], parts[4])
		case len(parts) == 4 && parts[1] == "doc" && parts[2] == "docbook" && parts[3] == "entities.xml":
			var b []byte
			b, err = io.ReadAll(tr)
			t.entities = string(b)
		}
		if err != nil {
			return nil, err
		}
	}
	if len(t.docs) == 0 || len(t.code) == 0 {
		return nil, fmt.Errorf("no module docs or sources found in tarball")
	}
	return t, nil
}

var (
	paramNameRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.\-]*$`)
	titleTypeRe   = regexp.MustCompile(`\(([^()]*)\)\s*(?::=.*)?$`)
	bareTitleRe   = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_.\-]*)\s*\(([^()]*)\)\s*$`)
	typeWordRe    = regexp.MustCompile(`(?i)^\s*(?:unsigned\s+)?(?:int|integer|str|string|bool|boolean|flags?|number|fixedpoint|float|avp string)\s*$`)
	paramsTitleRe = regexp.MustCompile(`(?i)\bparameters?\b`)
	notParamsRe   = regexp.MustCompile(`(?i)function|pseudo|variable|transformation|event|rpc|command|statistic|selects?\b|api`)
)

func titleOf(sec *node) *node { return sec.first("title") }

// moduleParams extracts the parameter sections of one docbook file.
func moduleParams(mod string, src []byte, ents map[string]string) ([]catalog.Entry, error) {
	root, perr := parseDocbook(src, ents)
	var out []catalog.Entry
	root.walk(func(n *node) bool {
		if n.name != "section" {
			return true
		}
		t := titleOf(n)
		if t == nil {
			return true
		}
		name, typ, ok := paramTitle(t)
		if !ok {
			return true
		}
		if !insideParameters(n) && !strings.Contains(n.attrs["id"], ".p.") && !strings.Contains(firstExample(n), `"`+name+`"`) {
			return true
		}
		e := catalog.Entry{
			Key: "modparam:" + mod + ":" + name, Kind: "modparam", Section: mod, Group: mod, Name: name,
			Impact: catalog.ImpactRestart, Source: "Kamailio " + kamailioVersion + " module docs",
			URL: "https://www.kamailio.org/docs/modules/6.0.x/modules/" + mod + ".html",
		}
		if id := n.attrs["id"]; id != "" {
			e.URL += "#" + id
		}
		e.Type, e.Values = kamailioType(typ)
		desc := blockText(n)
		e.Description, e.Default, e.DefaultText = splitDefault(desc)
		if ex := firstExample(n); ex != "" {
			e.Example = ex
		}
		e.Unit = unitOf(e.DefaultText, e.Description)
		e.Multi = multiRe.MatchString(e.Description)
		e.Secret = secretName(name)
		if e.Type == catalog.TypeBool && e.Default == "" {
			if d := strings.ToLower(e.DefaultText); strings.HasPrefix(d, "no") || strings.HasPrefix(d, "false") || strings.HasPrefix(d, "off") || strings.HasPrefix(d, "disabled") {
				e.Default = "0"
			}
		}
		out = append(out, e)
		return false
	})
	return out, perr
}

// insideParameters reports whether a section is nested in a "Parameters"
// section (and not in functions, pseudo-variables, ...).
func insideParameters(n *node) bool {
	for p := n.parent; p != nil; p = p.parent {
		if p.name != "section" && p.name != "chapter" {
			continue
		}
		t := titleOf(p)
		if t == nil {
			continue
		}
		tt := collapse(inlineText(t))
		if notParamsRe.MatchString(tt) && !strings.Contains(strings.ToLower(tt), "parameter") {
			return false
		}
		if paramsTitleRe.MatchString(tt) && !notParamsRe.MatchString(tt) {
			return true
		}
		if id := p.attrs["id"]; strings.HasSuffix(id, ".parameters") || strings.HasSuffix(id, "params") || strings.HasSuffix(id, ".parameter") {
			return true
		}
	}
	return false
}

// paramTitle parses "<varname>fr_timer</varname> (integer)".
func paramTitle(t *node) (name, typ string, ok bool) {
	full := collapse(inlineText(t))
	if t.first("function") != nil {
		return "", "", false
	}
	if v := t.first("varname"); v != nil {
		name = collapse(inlineText(v))
	} else if v := t.first("parameter"); v != nil {
		name = collapse(inlineText(v))
	} else {
		// "param_name (int)" without markup
		m := bareTitleRe.FindStringSubmatch(full)
		if m == nil || !typeWordRe.MatchString(m[2]) {
			return "", "", false
		}
		name = m[1]
	}
	name = strings.Trim(name, `"' `)
	if !paramNameRe.MatchString(name) || strings.Contains(strings.ToLower(full), " usage") || strings.HasSuffix(strings.ToLower(full), "example") {
		return "", "", false
	}
	if m := titleTypeRe.FindStringSubmatch(full); m != nil {
		typ = strings.ToLower(strings.TrimSpace(m[1]))
	}
	return name, typ, true
}

func kamailioType(t string) (string, []string) {
	switch {
	case t == "":
		return catalog.TypeString, nil
	case strings.Contains(t, "bool"):
		return catalog.TypeBool, []string{"0", "1"}
	case strings.Contains(t, "fixedpoint") || strings.Contains(t, "float"):
		return catalog.TypeFloat, nil
	case strings.Contains(t, "str") || strings.Contains(t, " or ") || strings.Contains(t, ":") || strings.Contains(t, "avp") || strings.Contains(t, "uri") || strings.Contains(t, "route") || strings.Contains(t, "file"):
		return catalog.TypeString, nil
	case strings.Contains(t, "int") || strings.Contains(t, "flag") || strings.Contains(t, "number"):
		return catalog.TypeInt, nil
	}
	return catalog.TypeString, nil
}

func firstExample(n *node) string {
	for _, ex := range n.elems("example") {
		var code []string
		ex.walk(func(x *node) bool {
			if x.name == "programlisting" || x.name == "screen" {
				if t := codeText(x); t != "" {
					code = append(code, t)
				}
				return false
			}
			return true
		})
		if len(code) > 0 {
			return strings.Join(code, "\n")
		}
	}
	return ""
}

var (
	defaultRe = regexp.MustCompile(`(?i)\b(?:the\s+)?default(?:\s+value)?\s*(?:is|:|=|value\s+is|to|set\s+to|being)\s*:?\s*`)
	multiRe   = regexp.MustCompile(`(?i)\b(?:can|may|could)\s+be\s+(?:set|given|used|defined|specified|added|declared|provided)\s+(?:many|multiple|several|more\s+than\s+(?:one|once))\s*(?:times)?|\b(?:set|given|used|defined|specified)\s+(?:many|multiple|several)\s+times`)
	numLeadRe = regexp.MustCompile(`^(-?(?:0x[0-9a-fA-F]+|\d+(?:\.\d+)?))\b`)
	quoteRe   = regexp.MustCompile(`^(?:"([^"]*)"|'([^']*)'|\x{201c}([^\x{201d}]*)\x{201d}|\x{2018}([^\x{2019}]*)\x{2019})`)
)

// splitDefault finds the "Default value is …" sentence in a description and
// returns the description, the default as a plain value (when it is one)
// and the upstream wording.
func splitDefault(desc string) (string, string, string) {
	paras := strings.Split(desc, "\n\n")
	for i, p := range paras {
		loc := defaultRe.FindStringIndex(p)
		if loc == nil {
			continue
		}
		// Only "Default value is X" style statements, not "the default route".
		lead := strings.ToLower(p[loc[0]:loc[1]])
		if !strings.Contains(lead, "value") && !strings.Contains(lead, " is") && !strings.Contains(lead, ":") && !strings.Contains(lead, "=") {
			continue
		}
		rest := strings.TrimSpace(p[loc[1]:])
		if rest == "" {
			// "Default value is:" followed by a listing.
			if i+1 < len(paras) {
				rest = strings.TrimSpace(paras[i+1])
			}
		}
		text := sentence(rest)
		if text == "" {
			continue
		}
		return desc, defaultValue(text), text
	}
	return desc, "", ""
}

// sentence cuts s at the end of its first sentence.
func sentence(s string) string {
	s = strings.TrimSpace(s)
	depth := 0
	inQ := rune(0)
	for i, r := range s {
		switch {
		case inQ != 0:
			if r == inQ || (inQ == '“' && r == '”') {
				inQ = 0
			}
		case r == '"' || r == '“':
			inQ = r
		case r == '(':
			depth++
		case r == ')':
			if depth == 0 {
				return strings.TrimSpace(s[:i])
			}
			depth--
		case r == '.' && depth == 0:
			// End of sentence: ". " followed by a capital, or end of text.
			rest := s[i+1:]
			if rest == "" {
				return strings.TrimSpace(s[:i])
			}
			if strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, "\n") {
				return strings.TrimSpace(s[:i])
			}
		case r == '\n':
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(strings.TrimSuffix(s, "."))
}

// defaultValue reduces a default statement to a plain value, or "".
func defaultValue(text string) string {
	t := strings.TrimSpace(text)
	if m := quoteRe.FindStringSubmatch(t); m != nil {
		v := m[1] + m[2] + m[3] + m[4]
		lv := strings.ToLower(v)
		if lv == "null" || lv == "empty" || lv == "not set" || lv == "not-set" {
			return ""
		}
		return v
	}
	if m := numLeadRe.FindStringSubmatch(t); m != nil {
		return m[1]
	}
	lt := strings.ToLower(t)
	for _, w := range []string{"null", "empty", "not set", "not-set", "none", "unset", "no value", "\"\"", "''"} {
		if strings.HasPrefix(lt, w) {
			return ""
		}
	}
	switch {
	case strings.HasPrefix(lt, "yes") || strings.HasPrefix(lt, "on ") || lt == "on" || strings.HasPrefix(lt, "true") || strings.HasPrefix(lt, "enabled"):
		return "1"
	case strings.HasPrefix(lt, "no ") || lt == "no" || strings.HasPrefix(lt, "off") || strings.HasPrefix(lt, "false") || strings.HasPrefix(lt, "disabled"):
		return "0"
	}
	if f := strings.Fields(t); len(f) == 1 {
		return strings.Trim(f[0], ",;")
	}
	return ""
}

var (
	unitMsRe  = regexp.MustCompile(`(?i)\b(?:\d+\s*ms|milli-?seconds?|in\s+ms)\b`)
	unitSRe   = regexp.MustCompile(`(?i)\b(?:\d+\s*(?:s|sec|secs)\b|seconds?)\b`)
	unitMinRe = regexp.MustCompile(`(?i)\bminutes?\b`)
	unitBRe   = regexp.MustCompile(`(?i)\b(?:\d+\s*)?(bytes|kb|kib|kilobytes|mb|megabytes)\b`)
	perRe     = regexp.MustCompile(`(?i)\b(?:per|a|each|every)\s+(?:second|minute|millisecond)\b|/s(?:ec)?\b|\b\d+-(?:second|minute|millisecond)s?\b`)
	bpsRe     = regexp.MustCompile(`(?i)\bbytes (?:per|/) ?second\b|\bbytes/s\b`)
	unitUsRe  = regexp.MustCompile(`(?i)\b(?:micro-?seconds?|usec|\d+\s*us)\b`)
)

// unitOf guesses a unit from the default text first, then the description.
func unitOf(defText, desc string) string {
	for _, s := range []string{defText, firstSentences(desc, 3)} {
		if bpsRe.MatchString(s) {
			return "bytes/s"
		}
		s = perRe.ReplaceAllString(s, "")
		switch {
		case s == "":
			continue
		case unitUsRe.MatchString(s):
			return "µs"
		case unitMsRe.MatchString(s):
			return "ms"
		case unitSRe.MatchString(s):
			return "s"
		case unitMinRe.MatchString(s):
			return "min"
		}
		if m := unitBRe.FindStringSubmatch(s); m != nil {
			switch strings.ToLower(m[1]) {
			case "kb", "kilobytes", "kib":
				return "KB"
			case "mb", "megabytes":
				return "MB"
			}
			return "bytes"
		}
	}
	return ""
}

func firstSentences(s string, n int) string {
	s = strings.SplitN(s, "\n\n", 2)[0]
	parts := strings.SplitAfterN(s, ". ", n+1)
	if len(parts) > n {
		parts = parts[:n]
	}
	return strings.Join(parts, "")
}

// --- core parameters (kamailio-wiki core cookbook) ---

var (
	mdH2Re         = regexp.MustCompile(`^##\s+(.+?)\s*$`)
	mdH3Re         = regexp.MustCompile(`^###\s+(.+?)\s*$`)
	mdAliasRe      = regexp.MustCompile(`^\*\*Alias name:\*\*\s*(.+)$`)
	mdLinkRe       = regexp.MustCompile(`\[([^\]]*)\]\(([^)]*)\)`)
	mdEmphRe       = regexp.MustCompile(`\*\*([^*]+)\*\*|__([^_]+)__`)
	mdCodeRe       = regexp.MustCompile("`([^`]*)`")
	mdEscRe        = regexp.MustCompile(`\\([_*\[\]()#\-.!\\])`)
	coreAssignRe   = regexp.MustCompile(`^\s*([a-z_][a-z0-9_.]*)\s*=\s*(.+?)\s*;?\s*(?:#.*)?$`)
	headingParenRe = regexp.MustCompile(`\s*\([^)]*\)\s*$`)
	coreIgnore     = map[string]bool{"loadmodule": true, "loadmodulex": true, "modparam": true, "modparamx": true}
)

// coreSections are the cookbook's "##" sections that list core parameters,
// with the display group used for them.
var coreSections = map[string]string{
	"Core parameters":      "Core parameters",
	"DNS Parameters":       "DNS parameters",
	"TCP Parameters":       "TCP parameters",
	"TLS Parameters":       "TLS parameters",
	"SCTP Parameters":      "SCTP parameters",
	"UDP Parameters":       "UDP parameters",
	"Blocklist Parameters": "Blocklist parameters",
	"Real-Time Parameters": "Real-time parameters",
}

func mdPlain(s string) string {
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = mdEmphRe.ReplaceAllString(s, "$1$2")
	s = mdCodeRe.ReplaceAllString(s, "$1")
	s = mdEscRe.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "\u200b", "")
	return s
}

// mkdocsSlug mirrors Python-Markdown's default toc slugify.
func mkdocsSlug(h string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(h) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-', r == ' ':
			sb.WriteRune(r)
		}
	}
	s := strings.TrimSpace(sb.String())
	return regexp.MustCompile(`[-\s]+`).ReplaceAllString(s, "-")
}

type mdSection struct {
	heading string
	group   string
	lines   []string
}

func coreParams(md string) []catalog.Entry {
	var secs []mdSection
	group := ""
	var cur *mdSection
	inFence := false
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			inFence = !inFence
		}
		if !inFence {
			if m := mdH2Re.FindStringSubmatch(l); m != nil && !strings.HasPrefix(l, "###") {
				group = coreSections[m[1]]
				cur = nil
				continue
			}
			if m := mdH3Re.FindStringSubmatch(l); m != nil {
				cur = nil
				if group != "" {
					secs = append(secs, mdSection{heading: m[1], group: group})
					cur = &secs[len(secs)-1]
				}
				continue
			}
		}
		if cur != nil {
			cur.lines = append(cur.lines, l)
		}
	}
	var out []catalog.Entry
	for _, s := range secs {
		heading := mdPlain(s.heading)
		names := strings.Split(headingParenRe.ReplaceAllString(heading, ""), ",")
		desc, example, aliases := coreBody(strings.TrimSpace(names[0]), s.lines)
		for i, n := range names {
			n = strings.TrimSpace(n)
			if !paramNameRe.MatchString(n) || coreIgnore[n] {
				continue
			}
			e := catalog.Entry{
				Key: "core:" + n, Kind: "core", Section: "Core", Group: s.group, Name: n,
				Impact: catalog.ImpactRestart, Source: "Kamailio " + kamailioVersion + " core cookbook",
				URL:         "https://www.kamailio.org/wikidocs/cookbooks/6.0.x/core/#" + mkdocsSlug(s.heading),
				Description: desc, Example: example,
			}
			if len(aliases) == len(names) {
				e.Aliases = []string{aliases[i]}
			} else if len(names) == 1 {
				e.Aliases = aliases
			}
			_, e.Default, e.DefaultText = splitDefault(desc)
			if len(names) > 1 {
				// "By default dns_udp_pref=30, dns_tcp_pref=20, ..."
				if m := regexp.MustCompile(`\b` + regexp.QuoteMeta(n) + `\s*=\s*(-?\d+)`).FindStringSubmatch(desc); m != nil {
					e.Default, e.DefaultText = m[1], ""
				}
			}
			e.Type = coreType(n, example, e.Default, desc)
			if e.Type == catalog.TypeBool {
				switch strings.ToLower(e.Default) {
				case "yes", "on", "true":
					e.Default = "yes"
				case "no", "off", "false":
					e.Default = "no"
				}
			}
			e.Unit = unitOf(e.DefaultText, desc)
			e.Multi = multiRe.MatchString(desc) || n == "listen" || n == "alias" || n == "socket"
			e.Secret = secretName(n)
			out = append(out, e)
		}
	}
	return out
}

func coreBody(name string, lines []string) (desc, example string, aliases []string) {
	var paras []string
	var para []string
	var code []string
	var examples []string
	inFence := false
	flush := func() {
		if len(para) > 0 {
			if t := collapse(mdPlain(strings.Join(para, " "))); t != "" {
				paras = append(paras, t)
			}
			para = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		tl := strings.TrimSpace(l)
		if strings.HasPrefix(tl, "```") {
			if inFence {
				inFence = false
				block := strings.Trim(strings.Join(code, "\n"), "\n")
				examples = append(examples, block)
				if block != "" {
					paras = append(paras, indentLines(block, "    "))
				}
				code = nil
			} else {
				flush()
				inFence = true
			}
			continue
		}
		if inFence {
			code = append(code, strings.ReplaceAll(l, "\u200b", ""))
			continue
		}
		if m := mdAliasRe.FindStringSubmatch(tl); m != nil {
			// The alias list can continue on the next lines.
			al := m[1]
			for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
				i++
				al += " " + strings.TrimSpace(lines[i])
			}
			for _, a := range strings.Split(mdPlain(al), ",") {
				if a = strings.TrimSpace(a); paramNameRe.MatchString(a) {
					aliases = append(aliases, a)
				}
			}
			continue
		}
		if tl == "" {
			flush()
			continue
		}
		if strings.HasPrefix(l, "    ") && len(para) == 0 {
			// indented block (warning lists etc.)
			paras = append(paras, "    "+strings.TrimSpace(mdPlain(l)))
			continue
		}
		low := strings.ToLower(strings.TrimSuffix(tl, ":"))
		if low == "example" || low == "example of usage" || low == "examples" || low == "example of use" || low == "examples of usage" {
			continue
		}
		if strings.HasPrefix(tl, "- ") || strings.HasPrefix(tl, "* ") {
			flush()
			tl = "- " + tl[2:]
		}
		para = append(para, tl)
	}
	flush()
	// Merge consecutive indented lines into one block.
	var merged []string
	for _, p := range paras {
		if strings.HasPrefix(p, "    ") && len(merged) > 0 && strings.HasPrefix(merged[len(merged)-1], "    ") && !strings.Contains(p, "\n") && !strings.Contains(merged[len(merged)-1], "\n\n") {
			merged[len(merged)-1] += "\n" + p
			continue
		}
		merged = append(merged, p)
	}
	desc = strings.Join(merged, "\n\n")
	// The example is the listing lines that set this parameter, else the
	// first listing.
	var own []string
	for _, b := range examples {
		for _, l := range strings.Split(b, "\n") {
			t := strings.TrimSpace(l)
			if strings.HasPrefix(t, name+"=") || strings.HasPrefix(t, name+" =") || strings.HasPrefix(t, name+" ") {
				own = append(own, t)
			}
		}
	}
	switch {
	case len(own) > 0:
		example = strings.Join(own, "\n")
	case len(examples) > 0:
		example = examples[0]
	}
	return desc, example, aliases
}

func coreType(name, example, def, desc string) string {
	for _, l := range strings.Split(example, "\n") {
		m := coreAssignRe.FindStringSubmatch(l)
		if m == nil || m[1] != name {
			continue
		}
		v := strings.TrimSpace(m[2])
		switch {
		case strings.HasPrefix(v, `"`) || strings.HasPrefix(v, `'`):
			return catalog.TypeString
		case numLeadRe.MatchString(v) && numLeadRe.FindString(v) == v:
			if strings.Contains(v, ".") {
				return catalog.TypeFloat
			}
			if (v == "0" || v == "1") && boolish(desc) {
				return catalog.TypeBool
			}
			return catalog.TypeInt
		}
		switch strings.ToLower(v) {
		case "yes", "no", "on", "off", "true", "false":
			return catalog.TypeBool
		}
		return catalog.TypeString
	}
	switch strings.ToLower(def) {
	case "yes", "no", "on", "off", "true", "false":
		return catalog.TypeBool
	}
	if def != "" && numLeadRe.FindString(def) == def {
		if (def == "0" || def == "1") && boolish(desc) {
			return catalog.TypeBool
		}
		return catalog.TypeInt
	}
	return catalog.TypeString
}

var boolishRe = regexp.MustCompile(`(?i)\b(?:can be (?:yes|on|0) or (?:no|off|1)|yes/no|on/off|set to (?:yes|on)|if set to 1|if enabled|enable|disable)`)

func boolish(desc string) bool { return boolishRe.MatchString(firstSentences(desc, 3)) }
