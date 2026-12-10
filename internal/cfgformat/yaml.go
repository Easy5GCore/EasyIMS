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
type YAML struct{}

// Name implements Format.
func (YAML) Name() string { return "yaml" }

type yamlLeaf struct {
	path   string
	parent string
	name   string
	node   ast.Node
}

func yamlLeaves(content string) ([]yamlLeaf, error) {
	f, err := parser.ParseBytes([]byte(content), parser.ParseComments)
	if err != nil {
		return nil, err
	}
	var out []yamlLeaf
	var walk func(n ast.Node, path, parent, name string)
	walk = func(n ast.Node, path, parent, name string) {
		switch v := n.(type) {
		case nil:
		case *ast.MappingNode:
			for _, kv := range v.Values {
				walk(kv, path, parent, name)
			}
		case *ast.MappingValueNode:
			k := v.Key.String()
			p := k
			if path != "" {
				p = path + "." + k
			}
			walk(v.Value, p, path, k)
		case *ast.SequenceNode:
			for i, item := range v.Values {
				walk(item, fmt.Sprintf("%s[%d]", path, i), path, fmt.Sprintf("%s[%d]", name, i))
			}
		case *ast.CommentGroupNode:
		case *ast.AnchorNode:
			walk(v.Value, path, parent, name)
		case *ast.TagNode:
			walk(v.Value, path, parent, name)
		default:
			if path != "" {
				out = append(out, yamlLeaf{path: path, parent: parent, name: name, node: n})
			}
		}
	}
	for _, d := range f.Docs {
		walk(d.Body, "", "", "")
	}
	return out, nil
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

// Parse implements Format.
func (YAML) Parse(content string) ([]Setting, error) {
	leaves, err := yamlLeaves(content)
	if err != nil {
		return nil, err
	}
	out := make([]Setting, 0, len(leaves))
	for _, lf := range leaves {
		val, typ := yamlType(lf.node)
		line := 0
		if tk := lf.node.GetToken(); tk != nil {
			line = tk.Position.Line
		}
		out = append(out, Setting{Key: "yaml:" + lf.path, Kind: "yaml", Section: lf.parent, Name: lf.name,
			Value: val, Type: typ, Enabled: true, Line: line})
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
		leaves, err := yamlLeaves(content)
		if err != nil {
			return "", err
		}
		path := strings.TrimPrefix(ch.Key, "yaml:")
		var lf *yamlLeaf
		for i := range leaves {
			if leaves[i].path == path {
				lf = &leaves[i]
				break
			}
		}
		if lf == nil {
			if !ch.Create {
				return "", fmt.Errorf("%s: %w", ch.Key, ErrUnknownSetting)
			}
			if content, err = yamlInsert(content, path, ch.Value, ch.Type); err != nil {
				return "", fmt.Errorf("%s: %w", ch.Key, err)
			}
			continue
		}
		if strings.ContainsAny(ch.Value, "\n\r") {
			return "", fmt.Errorf("%s: value must be a single line", ch.Key)
		}
		_, typ := yamlType(lf.node)
		if ch.Type != "" && typ == TypeString {
			typ = ch.Type
		}
		tk := lf.node.GetToken()
		if tk == nil {
			return "", fmt.Errorf("%s: cannot locate value", ch.Key)
		}
		content, err = replaceYAMLToken(content, tk, ch.Value, typ, lf.node)
		if err != nil {
			return "", fmt.Errorf("%s: %w", ch.Key, err)
		}
	}
	return content, nil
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
