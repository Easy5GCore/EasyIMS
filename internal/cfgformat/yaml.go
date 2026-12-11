package cfgformat

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

// YAML exposes every scalar leaf of a YAML document as a setting and edits
// values by replacing only the value's characters in the original text, so
// comments, ordering, quoting and indentation are preserved.
//
// Commented-out "# key: value" lines are disabled settings when they fit
// the structure around them (see comments); switching a setting off
// comments its line out, switching it on uncomments it.
type YAML struct {
	// Known, when set, reports whether a dotted key path is a documented
	// setting. A commented-out line with a documented key is a disabled
	// setting; any other must start with a lower-case key and not read like
	// prose (with Known set: a value of one plain word at most).
	Known func(path string) bool
}

// Name implements Format.
func (YAML) Name() string { return "yaml" }

type yamlLeaf struct {
	path   string
	parent string
	name   string
	node   ast.Node
	key    *token.Token // the mapping key; nil for list items
	flow   bool         // inside a { } or [ ] collection
}

// yamlKey is a block mapping key line.
type yamlKey struct {
	col      int // 0-based column of the key
	path     string
	kind     string // mapping, sequence, null, scalar, other
	childCol int    // column of the first child key (kind mapping)
}

type yamlDoc struct {
	leaves  []yamlLeaf
	keys    map[int]yamlKey // 0-based line -> key
	rootCol int             // column of the root keys; -1 if the root isn't a block mapping
	// skip marks lines inside multi-line scalars, where '#' is content.
	skip map[int]bool
	docs int
}

func unwrapYAML(n ast.Node) ast.Node {
	for {
		switch v := n.(type) {
		case *ast.AnchorNode:
			n = v.Value
		case *ast.TagNode:
			n = v.Value
		default:
			return n
		}
	}
}

// yamlKeyName is a mapping key's text without the comment the parser
// attaches to it ("endpoints:   # list of peers").
func yamlKeyName(k ast.MapKeyNode) string {
	if s, ok := k.(*ast.StringNode); ok {
		return s.Value
	}
	if tk := k.GetToken(); tk != nil {
		return tk.Value
	}
	return k.String()
}

func scanYAML(content string) (*yamlDoc, error) {
	f, err := parser.ParseBytes([]byte(content), parser.ParseComments)
	if err != nil {
		return nil, err
	}
	d := &yamlDoc{keys: map[int]yamlKey{}, rootCol: -1, skip: map[int]bool{}, docs: len(f.Docs)}
	var walk func(n ast.Node, path, parent, name string, key *token.Token, flow bool)
	walk = func(n ast.Node, path, parent, name string, key *token.Token, flow bool) {
		switch v := n.(type) {
		case nil:
		case *ast.MappingNode:
			for _, kv := range v.Values {
				walk(kv, path, parent, name, nil, flow || v.IsFlowStyle)
			}
		case *ast.MappingValueNode:
			k := yamlKeyName(v.Key)
			p := k
			if path != "" {
				p = path + "." + k
			}
			ktk := v.Key.GetToken()
			isFlow := flow || v.IsFlowStyle
			if ktk != nil && !isFlow {
				yk := yamlKey{col: ktk.Position.Column - 1, path: p}
				switch val := unwrapYAML(v.Value).(type) {
				case *ast.MappingNode:
					if val.IsFlowStyle {
						yk.kind = "other"
					} else {
						yk.kind = "mapping"
						if len(val.Values) > 0 {
							yk.childCol = val.Values[0].Key.GetToken().Position.Column - 1
						}
					}
				case *ast.MappingValueNode:
					yk.kind = "mapping"
					yk.childCol = val.Key.GetToken().Position.Column - 1
				case *ast.SequenceNode:
					yk.kind = "sequence"
				case *ast.NullNode, nil:
					yk.kind = "null"
					if val != nil && val.GetToken() != nil && val.GetToken().Position.Line != ktk.Position.Line && val.GetToken().Value != "" {
						yk.kind = "other"
					}
				default:
					yk.kind = "scalar"
				}
				d.keys[ktk.Position.Line-1] = yk
			}
			walk(v.Value, p, path, k, ktk, isFlow)
		case *ast.SequenceNode:
			for i, item := range v.Values {
				walk(item, fmt.Sprintf("%s[%d]", path, i), path, fmt.Sprintf("%s[%d]", name, i), nil, flow || v.IsFlowStyle)
			}
		case *ast.CommentGroupNode:
		case *ast.AnchorNode:
			walk(v.Value, path, parent, name, key, flow)
		case *ast.TagNode:
			walk(v.Value, path, parent, name, key, flow)
		default:
			if lit, ok := n.(*ast.LiteralNode); ok && lit.Start != nil && lit.Value != nil {
				// Block scalar: its content lines follow the indicator.
				start := lit.Start.Position.Line // 0-based index of the first content line
				for i := 0; i <= strings.Count(lit.Value.Value, "\n"); i++ {
					d.skip[start+i] = true
				}
			}
			if path != "" {
				d.leaves = append(d.leaves, yamlLeaf{path: path, parent: parent, name: name, node: n, key: key, flow: flow})
			}
		}
	}
	for i, doc := range f.Docs {
		if i == 0 {
			switch b := unwrapYAML(doc.Body).(type) {
			case *ast.MappingNode:
				if !b.IsFlowStyle && len(b.Values) > 0 {
					d.rootCol = b.Values[0].Key.GetToken().Position.Column - 1
				}
			case *ast.MappingValueNode:
				d.rootCol = b.Key.GetToken().Position.Column - 1
			}
		}
		walk(doc.Body, "", "", "", nil, false)
	}
	return d, nil
}

func yamlLeaves(content string) ([]yamlLeaf, error) {
	d, err := scanYAML(content)
	if err != nil {
		return nil, err
	}
	return d.leaves, nil
}

func yamlType(n ast.Node) (string, string) {
	switch v := n.(type) {
	case *ast.BoolNode:
		return v.GetToken().Value, TypeBool
	case *ast.IntegerNode:
		return v.GetToken().Value, TypeInt
	case *ast.FloatNode:
		return v.GetToken().Value, TypeRaw
	case *ast.NullNode:
		return "", TypeString
	case *ast.StringNode:
		return v.Value, TypeString
	case *ast.LiteralNode:
		return v.Value.Value, TypeRaw
	}
	if tk := n.GetToken(); tk != nil {
		return tk.Value, TypeRaw
	}
	return "", TypeRaw
}

// noToggle explains why an enabled leaf can't be commented out.
func (lf yamlLeaf) noToggle() string {
	switch {
	case strings.Contains(lf.path, "["):
		return "List items can't be switched off one by one. Edit the list in Advanced mode."
	case lf.flow:
		return "Values inside { } or [ ] can only be switched off in Advanced mode."
	case lf.key == nil:
		return "This value can only be switched off in Advanced mode."
	}
	if _, isNull := lf.node.(*ast.NullNode); isNull {
		return "Empty values can only be switched off in Advanced mode."
	}
	if _, isLit := lf.node.(*ast.LiteralNode); isLit {
		return "Multi-line values can only be switched off in Advanced mode."
	}
	if tk := lf.node.GetToken(); tk == nil || tk.Position.Line != lf.key.Position.Line || strings.Contains(tk.Value, "\n") {
		return "Multi-line values can only be switched off in Advanced mode."
	}
	return ""
}

// yamlCand is a commented-out "key: value" line that fits the document
// structure: a disabled setting.
type yamlCand struct {
	line    int // 0-based
	path    string
	parent  string
	name    string
	hashCol int
	keyCol  int
	// keep uncomments by replacing '#' with a space (the key keeps its
	// column); otherwise the key moves to the '#' column.
	keep bool
	text string // "key: value # comment", without the comment marker
	node ast.Node
}

var yamlCommentKeyRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_\-]*):[ \t]+\S`)

// parseYAMLLine parses a single "key: scalar" line; it returns the value
// node, or nil when the text isn't exactly that.
func parseYAMLLine(text string) ast.Node {
	f, err := parser.ParseBytes([]byte(text), parser.ParseComments)
	if err != nil || len(f.Docs) != 1 {
		return nil
	}
	var mv *ast.MappingValueNode
	switch b := unwrapYAML(f.Docs[0].Body).(type) {
	case *ast.MappingValueNode:
		mv = b
	case *ast.MappingNode:
		if b.IsFlowStyle || len(b.Values) != 1 {
			return nil
		}
		mv = b.Values[0]
	default:
		return nil
	}
	switch v := mv.Value.(type) {
	case *ast.StringNode, *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode:
		if tk := v.GetToken(); tk == nil || tk.Position.Line != 1 || strings.Contains(tk.Value, "\n") {
			return nil
		}
		return v
	}
	return nil
}

func lineIndent(l string) int { return len(l) - len(strings.TrimLeft(l, " \t")) }

// yamlParentAt finds the mapping a key at column k on line i belongs to,
// from the active (uncommented) lines above it. ok is false when a key at
// that column would not be a plain mapping entry (inside a list, a scalar,
// or at a column no sibling uses).
func (d *yamlDoc) parentAt(lines []string, i, k int) (string, bool) {
	for j := i - 1; j >= 0; j-- {
		t := strings.TrimSpace(lines[j])
		if t == "" || strings.HasPrefix(t, "#") || d.skip[j] {
			continue
		}
		col := lineIndent(lines[j])
		yk, isKey := d.keys[j]
		if col == k {
			if !isKey || yk.col != col {
				return "", false // a list item or something else at this column
			}
			continue // a sibling key
		}
		if col > k {
			continue // nested content of a sibling
		}
		if !isKey || yk.col != col || strings.Contains(yk.path, "[") {
			return "", false
		}
		switch yk.kind {
		case "mapping":
			if yk.childCol == k {
				return yk.path, true
			}
		case "null":
			return yk.path, true
		}
		return "", false
	}
	if d.rootCol >= 0 && k == d.rootCol {
		return "", true
	}
	return "", false
}

var yamlCommentHeadRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_\-]*:\s*(#.*)?$`)

// inCommentedMapping reports whether comment line i (key at column keyCol)
// is nested under a commented-out "key:" line of the same comment block,
// as in an alternative example section:
//
//	# database:
//	#   db_type: mysql
//
// Such lines aren't settings of the active document.
func inCommentedMapping(lines []string, i, keyCol int) bool {
	for j := i - 1; j >= 0; j-- {
		l := lines[j]
		h := lineIndent(l)
		if h >= len(l) || l[h] != '#' {
			return false // blank or active line ends the block
		}
		rest := l[h+1:]
		kc := h + 1 + lineIndent(rest)
		if kc < keyCol && yamlCommentHeadRe.MatchString(strings.TrimRight(l[kc:], " \t\r")) {
			return true
		}
	}
	return false
}

// comments finds the disabled settings: commented-out lines whose text is
// exactly one "key: scalar" entry with an identifier key, at a column that
// fits the surrounding mapping.
func (y YAML) comments(content string, d *yamlDoc) []yamlCand {
	if d.docs > 1 || d.rootCol < 0 {
		return nil
	}
	lines := strings.Split(content, "\n")
	var out []yamlCand
	for i, l := range lines {
		if d.skip[i] {
			continue
		}
		hashCol := lineIndent(l)
		if hashCol >= len(l) || l[hashCol] != '#' {
			continue
		}
		rest := l[hashCol+1:]
		keyCol := hashCol + 1 + lineIndent(rest)
		text := strings.TrimRight(l[keyCol:], " \t\r")
		m := yamlCommentKeyRe.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		node := parseYAMLLine(text)
		if node == nil || inCommentedMapping(lines, i, keyCol) {
			continue
		}
		cand := yamlCand{line: i, name: m[1], hashCol: hashCol, keyCol: keyCol, text: text, node: node}
		parent, ok := d.parentAt(lines, i, hashCol)
		if !ok && keyCol != hashCol {
			parent, ok = d.parentAt(lines, i, keyCol)
			cand.keep = ok
		}
		if !ok {
			continue
		}
		cand.parent = parent
		cand.path = m[1]
		if parent != "" {
			cand.path = parent + "." + m[1]
		}
		if y.Known == nil || !y.Known(cand.path) {
			// Not a documented key: only lines that look like settings.
			// Files with a catalog are stricter (one plain word at most).
			c := m[1][0]
			if c < 'a' || c > 'z' {
				continue
			}
			maxWords := 3
			if y.Known != nil {
				maxWords = 1
			}
			if s, isStr := node.(*ast.StringNode); isStr && s.GetToken().Type == token.StringType && len(strings.Fields(s.Value)) > maxWords {
				continue // reads like prose
			}
		}
		out = append(out, cand)
	}
	return out
}

type yamlSetting struct {
	Setting
	leaf *yamlLeaf
	cand *yamlCand
}

func (y YAML) settings(content string) ([]yamlSetting, error) {
	d, err := scanYAML(content)
	if err != nil {
		return nil, err
	}
	cands := y.comments(content, d)
	out := make([]yamlSetting, 0, len(d.leaves)+len(cands))
	count := map[string]int{}
	key := func(path string) string {
		k := "yaml:" + path
		n := count[k]
		count[k]++
		if n > 0 {
			return fmt.Sprintf("%s#%d", k, n)
		}
		return k
	}
	for i := range d.leaves {
		lf := &d.leaves[i]
		val, typ := yamlType(lf.node)
		line := 0
		if tk := lf.node.GetToken(); tk != nil {
			line = tk.Position.Line
		}
		if lf.key != nil {
			line = lf.key.Position.Line
		}
		out = append(out, yamlSetting{Setting: Setting{Key: key(lf.path), Kind: "yaml", Section: lf.parent, Name: lf.name,
			Value: val, Type: typ, Enabled: true, Line: line, NoToggle: lf.noToggle()}, leaf: lf})
	}
	for i := range cands {
		c := &cands[i]
		val, typ := yamlType(c.node)
		out = append(out, yamlSetting{Setting: Setting{Key: key(c.path), Kind: "yaml", Section: c.parent, Name: c.name,
			Value: val, Type: typ, Enabled: false, Line: c.line + 1}, cand: c})
	}
	return out, nil
}

// Parse implements Format.
func (y YAML) Parse(content string) ([]Setting, error) {
	st, err := y.settings(content)
	if err != nil {
		return nil, err
	}
	out := make([]Setting, len(st))
	for i := range st {
		out[i] = st[i].Setting
	}
	return out, nil
}

var yamlPlainSafe = regexp.MustCompile(`^[A-Za-z0-9_./@:+\-][A-Za-z0-9_./@:+\- ]*$`)

func renderYAMLScalar(value, typ string, origQuote byte) (string, error) {
	switch typ {
	case TypeInt:
		if _, err := strconv.ParseInt(value, 0, 64); err != nil {
			return "", fmt.Errorf("%q is not an integer", value)
		}
		return value, nil
	case TypeBool:
		switch strings.ToLower(value) {
		case "true", "false":
			return strings.ToLower(value), nil
		}
		return "", fmt.Errorf("%q is not true/false", value)
	case TypeRaw:
		return "", fmt.Errorf("this value can only be edited in Advanced mode")
	}
	switch origQuote {
	case '\'':
		return "'" + strings.ReplaceAll(value, "'", "''") + "'", nil
	case '"':
		return strconv.Quote(value), nil
	}
	// Plain originally: keep plain only if it stays a string when re-read.
	lower := strings.ToLower(value)
	if value != "" && yamlPlainSafe.MatchString(value) && !strings.HasSuffix(value, ":") && !strings.Contains(value, ": ") &&
		lower != "true" && lower != "false" && lower != "null" && lower != "yes" && lower != "no" && lower != "~" {
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return value, nil
		}
	}
	return strconv.Quote(value), nil
}

// Apply implements Format.
func (y YAML) Apply(content string, changes []Change) (string, error) {
	for _, ch := range changes {
		st, err := y.settings(content)
		if err != nil {
			return "", err
		}
		var target *yamlSetting
		for i := range st {
			if st[i].Key == ch.Key {
				target = &st[i]
				break
			}
		}
		if target == nil {
			if !ch.Create {
				return "", fmt.Errorf("%s: %w", ch.Key, ErrUnknownSetting)
			}
			path := strings.TrimPrefix(ch.Key, "yaml:")
			if i := strings.LastIndex(path, "#"); i > 0 {
				path = path[:i]
			}
			if content, err = y.yamlInsert(content, path, ch.Value, ch.Type, ch.Enabled); err != nil {
				return "", fmt.Errorf("%s: %w", ch.Key, err)
			}
			continue
		}
		if strings.ContainsAny(ch.Value, "\n\r") {
			return "", fmt.Errorf("%s: value must be a single line", ch.Key)
		}
		if target.cand != nil {
			content, err = y.applyDisabled(content, target, ch)
		} else {
			content, err = y.applyEnabled(content, target, ch)
		}
		if err != nil {
			return "", fmt.Errorf("%s: %w", ch.Key, err)
		}
	}
	return content, nil
}

func changeType(cur string, ch Change) string {
	if ch.Type != "" && cur == TypeString {
		return ch.Type
	}
	return cur
}

func (y YAML) applyEnabled(content string, t *yamlSetting, ch Change) (string, error) {
	lf := t.leaf
	if ch.Value != t.Value || ch.Type != "" && ch.Type != t.Type {
		tk := lf.node.GetToken()
		if tk == nil {
			return "", fmt.Errorf("cannot locate value")
		}
		var err error
		if content, err = replaceYAMLToken(content, tk, ch.Value, changeType(t.Type, ch), lf.node); err != nil {
			return "", err
		}
	}
	if ch.Enabled {
		return content, nil
	}
	if t.NoToggle != "" {
		return "", fmt.Errorf("%s", t.NoToggle)
	}
	lines := strings.Split(content, "\n")
	li := lf.key.Position.Line - 1
	col := lf.key.Position.Column - 1
	if li < 0 || li >= len(lines) || col > len(lines[li]) {
		return "", fmt.Errorf("cannot locate the key")
	}
	lines[li] = lines[li][:col] + "# " + lines[li][col:]
	out := strings.Join(lines, "\n")
	if !y.hasSetting(out, lf.path, false) {
		return "", fmt.Errorf("can't be switched off safely here; use Advanced mode")
	}
	return out, nil
}

func (y YAML) applyDisabled(content string, t *yamlSetting, ch Change) (string, error) {
	c := t.cand
	text := c.text
	if ch.Value != t.Value || ch.Type != "" && ch.Type != t.Type {
		// Edit the value within the commented text.
		node := parseYAMLLine(text)
		if node == nil || node.GetToken() == nil {
			return "", fmt.Errorf("cannot locate value")
		}
		var err error
		if text, err = replaceYAMLToken(text, node.GetToken(), ch.Value, changeType(t.Type, ch), node); err != nil {
			return "", err
		}
	}
	lines := strings.Split(content, "\n")
	l := lines[c.line]
	switch {
	case !ch.Enabled:
		lines[c.line] = l[:c.keyCol] + text
	case c.keep:
		lines[c.line] = l[:c.hashCol] + " " + l[c.hashCol+1:c.keyCol] + text
	default:
		lines[c.line] = l[:c.hashCol] + text
	}
	out := strings.Join(lines, "\n")
	if ch.Enabled && !y.hasSetting(out, c.path, true) {
		return "", fmt.Errorf("can't be switched on here (is it set elsewhere in the file?); use Advanced mode")
	}
	return out, nil
}

// hasSetting reports whether content parses and has the key path in the
// given state (a commented-out line of that path counts whatever its case
// or value).
func (y YAML) hasSetting(content, path string, enabled bool) bool {
	check := YAML{Known: func(p string) bool { return p == path || y.Known != nil && y.Known(p) }}
	st, err := check.settings(content)
	if err != nil {
		return false
	}
	for _, s := range st {
		p := strings.TrimPrefix(s.Key, "yaml:")
		if i := strings.LastIndex(p, "#"); i > 0 {
			p = p[:i]
		}
		if p == path && s.Enabled == enabled {
			return true
		}
	}
	return false
}

func replaceYAMLToken(content string, tk *token.Token, value, typ string, n ast.Node) (string, error) {
	lines := strings.Split(content, "\n")
	li := tk.Position.Line - 1
	if li < 0 || li >= len(lines) {
		return "", fmt.Errorf("value position out of range")
	}
	line := lines[li]
	start := tk.Position.Column - 1
	if _, isNull := n.(*ast.NullNode); isNull && (start >= len(line) || tk.Value == "") {
		// "key:" with no value: append after the colon.
		start = len(strings.TrimRight(line, " \t"))
		rendered, err := renderYAMLScalar(value, typ, 0)
		if err != nil {
			return "", err
		}
		lines[li] = line[:start] + " " + rendered
		return strings.Join(lines, "\n"), nil
	}
	if start < 0 || start > len(line) {
		return "", fmt.Errorf("value position out of range")
	}
	end := len(line)
	var quote byte
	if start < len(line) && (line[start] == '"' || line[start] == '\'') {
		quote = line[start]
		j := start + 1
		for j < len(line) {
			if quote == '"' && line[j] == '\\' {
				j += 2
				continue
			}
			if line[j] == quote {
				if quote == '\'' && j+1 < len(line) && line[j+1] == '\'' {
					j += 2
					continue
				}
				break
			}
			j++
		}
		if j >= len(line) {
			return "", fmt.Errorf("multi-line quoted values can only be edited in Advanced mode")
		}
		end = j + 1
	} else {
		if i := strings.Index(line[start:], " #"); i >= 0 {
			end = start + i
		}
		for end > start && (line[end-1] == ' ' || line[end-1] == '\t') {
			end--
		}
	}
	rendered, err := renderYAMLScalar(value, typ, quote)
	if err != nil {
		return "", err
	}
	lines[li] = line[:start] + rendered + line[end:]
	return strings.Join(lines, "\n"), nil
}
