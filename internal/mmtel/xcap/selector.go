package xcap

import (
	"fmt"
	"strconv"
	"strings"
)

// Step is one element step of a node selector (RFC 4825 §6.3).
type Step struct {
	Prefix, Local string // as written; Local "*" matches any element
	Space         string // resolved namespace URI
	Pos           int    // 1-based position among same-name siblings; 0 when absent
	AttrPrefix    string
	AttrLocal     string // attribute test name; "" when absent
	AttrSpace     string
	AttrValue     string
}

// Terminal kinds.
const (
	TermNone = iota
	TermAttribute
	TermNamespace
)

// Selector is a parsed node selector.
type Selector struct {
	Steps []Step
	Term  int
	// The attribute selected when Term is TermAttribute.
	AttrPrefix, AttrLocal, AttrSpace string
}

// String renders the selector the way it was written (prefixes kept).
func (s Selector) String() string {
	var parts []string
	for _, st := range s.Steps {
		p := qname(st.Prefix, st.Local)
		if st.Pos > 0 {
			p += "[" + strconv.Itoa(st.Pos) + "]"
		}
		if st.AttrLocal != "" {
			p += `[@` + qname(st.AttrPrefix, st.AttrLocal) + `="` + st.AttrValue + `"]`
		}
		parts = append(parts, p)
	}
	switch s.Term {
	case TermAttribute:
		parts = append(parts, "@"+qname(s.AttrPrefix, s.AttrLocal))
	case TermNamespace:
		parts = append(parts, "namespace::*")
	}
	return strings.Join(parts, "/")
}

// MaxSelector is the longest node selector accepted.
const MaxSelector = 4096

// ParseQuery reads the xmlns() bindings of an XCAP query component
// (RFC 4825 §6.4), e.g. "xmlns(cp=urn:ietf:params:xml:ns:common-policy)".
func ParseQuery(q string) (map[string]string, error) {
	out := map[string]string{}
	q = strings.TrimSpace(q)
	for q != "" {
		if !strings.HasPrefix(q, "xmlns(") {
			return nil, fmt.Errorf("unsupported query %q", q)
		}
		end := strings.IndexByte(q, ')')
		if end < 0 {
			return nil, fmt.Errorf("unterminated xmlns() in query")
		}
		body := q[len("xmlns("):end]
		eq := strings.IndexByte(body, '=')
		if eq < 0 {
			return nil, fmt.Errorf("xmlns(%s) has no '='", body)
		}
		out[strings.TrimSpace(body[:eq])] = strings.TrimSpace(body[eq+1:])
		q = strings.TrimSpace(q[end+1:])
	}
	return out, nil
}

// ParseSelector parses a (percent-decoded) node selector. ns binds
// prefixes (from the query); unprefixed element names take defaultNS, the
// application usage's default document namespace. wellKnown supplies
// bindings for prefixes the client used without declaring them.
func ParseSelector(sel string, ns map[string]string, defaultNS string, wellKnown map[string]string) (Selector, error) {
	var out Selector
	if len(sel) > MaxSelector {
		return out, fmt.Errorf("the node selector is longer than %d bytes", MaxSelector)
	}
	parts, err := splitSteps(sel)
	if err != nil {
		return out, err
	}
	if len(parts) > MaxDepth {
		return out, fmt.Errorf("the node selector has more than %d steps", MaxDepth)
	}
	if len(parts) == 0 {
		return out, fmt.Errorf("empty node selector")
	}
	resolve := func(prefix string) (string, error) {
		if prefix == "" {
			return defaultNS, nil
		}
		if u, ok := ns[prefix]; ok {
			return u, nil
		}
		if u, ok := wellKnown[prefix]; ok {
			return u, nil
		}
		return "", fmt.Errorf("prefix %q is not bound", prefix)
	}
	for i, p := range parts {
		last := i == len(parts)-1
		if last && strings.HasPrefix(p, "@") {
			pre, loc := splitQName(p[1:])
			if !validName(loc) {
				return out, fmt.Errorf("bad attribute selector %q", p)
			}
			out.Term = TermAttribute
			out.AttrPrefix, out.AttrLocal = pre, loc
			if pre != "" {
				u, err := resolve(pre)
				if err != nil {
					return out, err
				}
				out.AttrSpace = u
			}
			break
		}
		if last && p == "namespace::*" {
			out.Term = TermNamespace
			break
		}
		st, err := parseStep(p)
		if err != nil {
			return out, err
		}
		if st.Local != "*" {
			u, err := resolve(st.Prefix)
			if err != nil {
				return out, err
			}
			st.Space = u
		}
		if st.AttrLocal != "" && st.AttrPrefix != "" {
			u, err := resolve(st.AttrPrefix)
			if err != nil {
				return out, err
			}
			st.AttrSpace = u
		}
		out.Steps = append(out.Steps, st)
	}
	if len(out.Steps) == 0 {
		return out, fmt.Errorf("the node selector selects no element")
	}
	return out, nil
}

// splitSteps splits on '/' outside quotes and brackets.
func splitSteps(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	var quote rune
	depth := 0
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '[':
			depth++
		case r == ']':
			depth--
		case r == '/' && depth == 0:
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	if quote != 0 || depth != 0 {
		return nil, fmt.Errorf("unbalanced quotes or brackets in node selector")
	}
	out = append(out, cur.String())
	for _, p := range out {
		if p == "" {
			return nil, fmt.Errorf("empty step in node selector")
		}
	}
	return out, nil
}

func parseStep(p string) (Step, error) {
	var st Step
	name := p
	rest := ""
	if i := strings.IndexByte(p, '['); i >= 0 {
		name, rest = p[:i], p[i:]
	}
	st.Prefix, st.Local = splitQName(name)
	if st.Local != "*" && !validName(st.Local) || st.Prefix != "" && !validName(st.Prefix) {
		return st, fmt.Errorf("bad step %q", p)
	}
	for rest != "" {
		if rest[0] != '[' {
			return st, fmt.Errorf("bad predicate in %q", p)
		}
		end := predicateEnd(rest)
		if end < 0 {
			return st, fmt.Errorf("unterminated predicate in %q", p)
		}
		pred := strings.TrimSpace(rest[1:end])
		rest = rest[end+1:]
		if strings.HasPrefix(pred, "@") {
			if st.AttrLocal != "" {
				return st, fmt.Errorf("two attribute tests in %q", p)
			}
			eq := strings.IndexByte(pred, '=')
			if eq < 0 {
				return st, fmt.Errorf("attribute test without a value in %q", p)
			}
			st.AttrPrefix, st.AttrLocal = splitQName(strings.TrimSpace(pred[1:eq]))
			v := strings.TrimSpace(pred[eq+1:])
			if len(v) < 2 || (v[0] != '"' && v[0] != '\'') || v[len(v)-1] != v[0] {
				return st, fmt.Errorf("attribute value must be quoted in %q", p)
			}
			st.AttrValue = unescapeEntities(v[1 : len(v)-1])
			if !validName(st.AttrLocal) {
				return st, fmt.Errorf("bad attribute name in %q", p)
			}
			continue
		}
		n, err := strconv.Atoi(pred)
		if err != nil || n < 1 || st.Pos != 0 || st.AttrLocal != "" {
			return st, fmt.Errorf("bad position %q in %q", pred, p)
		}
		st.Pos = n
	}
	return st, nil
}

func predicateEnd(s string) int {
	var quote byte
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == ']':
			return i
		}
	}
	return -1
}

func unescapeEntities(s string) string {
	r := strings.NewReplacer("&quot;", `"`, "&apos;", "'", "&lt;", "<", "&gt;", ">", "&amp;", "&")
	return r.Replace(s)
}

func splitQName(s string) (prefix, local string) {
	if i := strings.IndexByte(s, ':'); i >= 0 {
		return s[:i], s[i+1:]
	}
	return "", s
}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		ok := r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 0x7f
		if i > 0 {
			ok = ok || r == '-' || r == '.' || r >= '0' && r <= '9'
		}
		if !ok {
			return false
		}
	}
	return true
}

// nameMatches reports whether element e matches step st's name.
func nameMatches(st Step, e *Element, lenient bool) bool {
	if st.Local == "*" {
		return true
	}
	if e.Local != st.Local {
		return false
	}
	return lenient || e.Space == st.Space
}

func attrMatches(st Step, e *Element) bool {
	if st.AttrLocal == "" {
		return true
	}
	for _, a := range e.Attrs {
		if a.Local == st.AttrLocal && a.Space == st.AttrSpace && a.Value == st.AttrValue {
			return true
		}
	}
	return false
}

// matchStep returns the children of parent the step selects.
func matchStep(parent *Element, st Step, lenient bool) []*Element {
	var named []*Element
	for _, c := range parent.Elements() {
		if nameMatches(st, c, lenient) {
			named = append(named, c)
		}
	}
	if st.Pos > 0 {
		if st.Pos > len(named) {
			return nil
		}
		named = named[st.Pos-1 : st.Pos]
	}
	var out []*Element
	for _, c := range named {
		if attrMatches(st, c) {
			out = append(out, c)
		}
	}
	return out
}

// Lookup errors.
var (
	errNoMatch   = fmt.Errorf("no such node")
	errAmbiguous = fmt.Errorf("the node selector matches more than one element")
)

// find walks steps from the root. It returns the selected element, or the
// deepest existing parent and the index of the first step that matched
// nothing. Namespace-strict matching is tried first; when Lenient is set
// and a step finds nothing, a local-name-only match is tried (some phones
// leave prefixes out).
func find(root *Element, steps []Step, lenient bool) (el *Element, parent *Element, missing int, err error) {
	first := steps[0]
	if !nameMatches(first, root, false) && !(lenient && nameMatches(first, root, true)) || first.Pos > 1 || !attrMatches(first, root) {
		return nil, nil, 0, errNoMatch
	}
	cur := root
	for i := 1; i < len(steps); i++ {
		m := matchStep(cur, steps[i], false)
		if len(m) == 0 && lenient {
			m = matchStep(cur, steps[i], true)
		}
		switch {
		case len(m) == 0:
			return nil, cur, i, errNoMatch
		case len(m) > 1:
			return nil, cur, i, errAmbiguous
		}
		cur = m[0]
	}
	return cur, cur.Parent, -1, nil
}
