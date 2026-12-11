package cfgformat

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
)

var yamlKeyPartRe = regexp.MustCompile(`^[A-Za-z0-9_\-]+$`)

// yamlInsert adds the key at a dotted path, creating missing parent
// mappings. The new lines go at the end of the deepest existing parent block,
// indented like that block's other keys; nothing else in the text changes.
// A disabled key is written commented out ("# key: value").
func (y YAML) yamlInsert(content, path, value, typ string, enabled bool) (string, error) {
	if strings.ContainsAny(value, "\n\r") {
		return "", fmt.Errorf("value must be a single line")
	}
	parts := strings.Split(path, ".")
	for _, p := range parts {
		if !yamlKeyPartRe.MatchString(p) {
			return "", fmt.Errorf("only plain mapping keys can be added here; edit lists in Advanced mode")
		}
	}
	f, err := parser.ParseBytes([]byte(content), parser.ParseComments)
	if err != nil {
		return "", err
	}
	var body ast.Node
	if len(f.Docs) > 0 {
		body = f.Docs[0].Body
	}
	lines := strings.Split(content, "\n")

	// Walk down the existing mappings.
	parentIndent := -1 // the root block has no key line
	parentLine := -1   // 0-based line of the parent key
	childIndent := 0
	cur := body
	depth := 0
	for depth < len(parts)-1 {
		m := yamlMapping(cur)
		if m == nil {
			break
		}
		var next *ast.MappingValueNode
		for _, kv := range m.Values {
			if yamlKeyName(kv.Key) == parts[depth] {
				next = kv
				break
			}
		}
		if next == nil {
			break
		}
		tk := next.Key.GetToken()
		parentIndent = tk.Position.Column - 1
		parentLine = tk.Position.Line - 1
		switch v := next.Value.(type) {
		case *ast.MappingNode:
			if v.IsFlowStyle {
				return "", fmt.Errorf("%s is a flow mapping; edit it in Advanced mode", strings.Join(parts[:depth+1], "."))
			}
		case *ast.NullNode, nil:
		default:
			if yamlMapping(v) == nil {
				return "", fmt.Errorf("%s is not a mapping", strings.Join(parts[:depth+1], "."))
			}
		}
		cur = next.Value
		depth++
	}
	if depth == len(parts)-1 {
		if m := yamlMapping(cur); m != nil {
			for _, kv := range m.Values {
				if yamlKeyName(kv.Key) == parts[depth] {
					return "", fmt.Errorf("%s already exists", path)
				}
			}
		}
	}
	// Indentation of the keys inside the parent block.
	if m := yamlMapping(cur); m != nil && len(m.Values) > 0 && (depth > 0 || parentLine < 0) {
		childIndent = m.Values[0].Key.GetToken().Position.Column - 1
	} else if parentIndent >= 0 {
		childIndent = parentIndent + 2
	}
	if depth == 0 {
		childIndent = 0
		if m := yamlMapping(body); m != nil && len(m.Values) > 0 {
			childIndent = m.Values[0].Key.GetToken().Position.Column - 1
		}
	}
	step := 2
	if parentIndent >= 0 && childIndent > parentIndent {
		step = childIndent - parentIndent
	}

	// Insertion point: after the last content line of the parent block.
	insertAt := len(lines)
	if parentLine >= 0 {
		last := parentLine
		for i := parentLine + 1; i < len(lines); i++ {
			t := strings.TrimSpace(lines[i])
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			ind := len(lines[i]) - len(strings.TrimLeft(lines[i], " \t"))
			if ind <= parentIndent {
				break
			}
			last = i
		}
		insertAt = last + 1
	} else {
		for insertAt > 0 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
	}

	rendered, err := renderYAMLValue(value, typ)
	if err != nil {
		return "", err
	}
	var add []string
	ind := childIndent
	for i := depth; i < len(parts); i++ {
		pad := strings.Repeat(" ", ind)
		if i == len(parts)-1 {
			if enabled {
				add = append(add, pad+parts[i]+": "+rendered)
			} else {
				add = append(add, pad+"# "+parts[i]+": "+rendered)
			}
		} else {
			add = append(add, pad+parts[i]+":")
		}
		ind += step
	}
	out := make([]string, 0, len(lines)+len(add))
	out = append(out, lines[:insertAt]...)
	out = append(out, add...)
	out = append(out, lines[insertAt:]...)
	res := strings.Join(out, "\n")
	// The result must parse and contain the key.
	leaves, err := yamlLeaves(res)
	if err != nil {
		return "", fmt.Errorf("the new key would break the file: %w", err)
	}
	if !enabled {
		if y.hasSetting(res, path, false) {
			return res, nil
		}
		return "", fmt.Errorf("could not add the key switched off; add it switched on instead")
	}
	for _, l := range leaves {
		if l.path == path || strings.HasPrefix(l.path, path+"[") {
			return res, nil
		}
	}
	return "", fmt.Errorf("could not add the key")
}

func yamlMapping(n ast.Node) *ast.MappingNode {
	switch v := n.(type) {
	case *ast.MappingNode:
		return v
	case *ast.MappingValueNode:
		return &ast.MappingNode{Values: []*ast.MappingValueNode{v}}
	case *ast.DocumentNode:
		return yamlMapping(v.Body)
	}
	return nil
}

// renderYAMLValue renders a new value; lists are written in flow style from
// a JSON array or a comma-separated string.
func renderYAMLValue(value, typ string) (string, error) {
	switch typ {
	case "list":
		var items []any
		v := strings.TrimSpace(value)
		if strings.HasPrefix(v, "[") {
			if err := json.Unmarshal([]byte(v), &items); err != nil {
				return "", fmt.Errorf("list value must be a JSON array or comma-separated: %w", err)
			}
		} else if v != "" {
			for _, p := range strings.Split(v, ",") {
				items = append(items, strings.TrimSpace(p))
			}
		}
		var parts []string
		for _, it := range items {
			switch x := it.(type) {
			case string:
				r, err := renderYAMLScalar(x, TypeString, '"')
				if err != nil {
					return "", err
				}
				parts = append(parts, r)
			case float64, bool:
				b, _ := json.Marshal(x)
				parts = append(parts, string(b))
			default:
				return "", fmt.Errorf("lists of mappings are edited in Advanced mode")
			}
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case "float":
		if strings.TrimSpace(value) == "" {
			return "", fmt.Errorf("a number is required")
		}
		var f float64
		if _, err := fmt.Sscan(value, &f); err != nil {
			return "", fmt.Errorf("%q is not a number", value)
		}
		return strings.TrimSpace(value), nil
	case TypeInt, TypeBool:
		return renderYAMLScalar(value, typ, 0)
	}
	return renderYAMLScalar(value, TypeString, 0)
}
