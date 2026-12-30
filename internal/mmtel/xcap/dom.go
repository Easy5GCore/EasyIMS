// Package xcap implements the parts of XCAP (RFC 4825) a Ut server needs
// for the supplementary-services application usage (3GPP TS 24.623): a
// small namespace-preserving XML tree, node selectors, and the GET, PUT and
// DELETE operations on documents, elements and attributes with their
// error conditions. It knows nothing about simservs itself; package
// simservs supplies the validation hook.
package xcap

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Element is an XML element. Space is the namespace URI; Prefix is the
// prefix the element was written with, kept so a round trip looks like
// what the client sent.
type Element struct {
	Space, Local, Prefix string
	Attrs                []Attr
	// Decls are the namespace declarations written on this element
	// (Prefix "" is the default namespace).
	Decls    []Decl
	Children []Node
	Parent   *Element
}

// Attr is an attribute. Unprefixed attributes have no namespace.
type Attr struct {
	Space, Local, Prefix, Value string
}

// Decl is a namespace declaration.
type Decl struct{ Prefix, URI string }

// Node is *Element, CharData or Comment.
type Node interface{}

// CharData is text content.
type CharData string

// Comment is an XML comment.
type Comment string

// ErrNotXML is returned for input that is not one well-formed element.
var ErrNotXML = errors.New("not a well-formed XML element")

// Limits on what Parse accepts. A phone's body is capped far lower at the
// HTTP edge; these bound stored and uploaded documents and keep a
// hostile one from exhausting the stack or memory.
const (
	// MaxDepth is the deepest element nesting (the simservs schema needs
	// about 8).
	MaxDepth = 64
	// MaxBytes is the largest document or fragment.
	MaxBytes = 1 << 20
	// MaxNodes is the most elements, text runs and comments in one document.
	MaxNodes = 50000
)

// ErrTooBig is wrapped in ErrNotXML errors for input over a limit.
var ErrTooBig = errors.New("over the size or depth limit")

// Parse reads one document (or fragment) whose single top-level node is an
// element. ctx gives the namespace bindings in force where a fragment is
// to be placed; prefixes the fragment uses without declaring them resolve
// through it, which tolerates clients that rely on the document's
// declarations.
func Parse(data []byte, ctx map[string]string) (*Element, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("%w: %w: more than %d bytes", ErrNotXML, ErrTooBig, MaxBytes)
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = true
	var root *Element
	var stack []*Element
	nodes := 0
	scopes := []map[string]string{copyScope(ctx)}
	for {
		tok, err := d.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNotXML, err)
		}
		if nodes++; nodes > MaxNodes {
			return nil, fmt.Errorf("%w: %w: more than %d nodes", ErrNotXML, ErrTooBig, MaxNodes)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if len(stack) >= MaxDepth {
				return nil, fmt.Errorf("%w: %w: nested deeper than %d elements", ErrNotXML, ErrTooBig, MaxDepth)
			}
			if len(stack) == 0 && root != nil {
				return nil, fmt.Errorf("%w: more than one top-level element", ErrNotXML)
			}
			scope := copyScope(scopes[len(scopes)-1])
			e := &Element{Local: t.Name.Local, Prefix: t.Name.Space}
			var attrs []xml.Attr
			for _, a := range t.Attr {
				switch {
				case a.Name.Space == "xmlns":
					e.Decls = append(e.Decls, Decl{a.Name.Local, a.Value})
					scope[a.Name.Local] = a.Value
				case a.Name.Space == "" && a.Name.Local == "xmlns":
					e.Decls = append(e.Decls, Decl{"", a.Value})
					scope[""] = a.Value
				default:
					attrs = append(attrs, a)
				}
			}
			uri, ok := scope[e.Prefix]
			if !ok && e.Prefix != "" {
				return nil, fmt.Errorf("%w: undeclared prefix %q", ErrNotXML, e.Prefix)
			}
			e.Space = uri
			for _, a := range attrs {
				at := Attr{Local: a.Name.Local, Prefix: a.Name.Space, Value: a.Value}
				if at.Prefix == "xml" {
					at.Space = "http://www.w3.org/XML/1998/namespace"
				} else if at.Prefix != "" {
					u, ok := scope[at.Prefix]
					if !ok {
						return nil, fmt.Errorf("%w: undeclared prefix %q", ErrNotXML, at.Prefix)
					}
					at.Space = u
				}
				for _, o := range e.Attrs {
					if o.Space == at.Space && o.Local == at.Local {
						return nil, fmt.Errorf("%w: duplicate attribute %q", ErrNotXML, at.Local)
					}
				}
				e.Attrs = append(e.Attrs, at)
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				e.Parent = p
				p.Children = append(p.Children, e)
			} else {
				root = e
			}
			stack = append(stack, e)
			scopes = append(scopes, scope)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, fmt.Errorf("%w: unbalanced end tag", ErrNotXML)
			}
			stack = stack[:len(stack)-1]
			scopes = scopes[:len(scopes)-1]
		case xml.CharData:
			if len(stack) == 0 {
				if len(bytes.TrimSpace(t)) > 0 {
					return nil, fmt.Errorf("%w: text outside the element", ErrNotXML)
				}
				continue
			}
			p := stack[len(stack)-1]
			p.Children = append(p.Children, CharData(t))
		case xml.Comment:
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.Children = append(p.Children, Comment(t))
			}
		case xml.ProcInst, xml.Directive:
			if len(stack) > 0 {
				return nil, fmt.Errorf("%w: processing instruction inside the element", ErrNotXML)
			}
			if d, ok := t.(xml.Directive); ok && bytes.HasPrefix(bytes.TrimSpace(d), []byte("DOCTYPE")) {
				return nil, fmt.Errorf("%w: DTDs are not accepted", ErrNotXML)
			}
		}
	}
	if root == nil || len(stack) != 0 {
		return nil, fmt.Errorf("%w: no complete element", ErrNotXML)
	}
	return root, nil
}

func copyScope(m map[string]string) map[string]string {
	out := map[string]string{"xml": "http://www.w3.org/XML/1998/namespace"}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Scope returns the namespace bindings in force at e (its own
// declarations included).
func (e *Element) Scope() map[string]string {
	var chain []*Element
	for x := e; x != nil; x = x.Parent {
		chain = append(chain, x)
	}
	out := map[string]string{}
	for i := len(chain) - 1; i >= 0; i-- {
		for _, d := range chain[i].Decls {
			out[d.Prefix] = d.URI
		}
	}
	return out
}

// Elements returns the element children.
func (e *Element) Elements() []*Element {
	var out []*Element
	for _, c := range e.Children {
		if ce, ok := c.(*Element); ok {
			out = append(out, ce)
		}
	}
	return out
}

// Child returns the first child element with the namespace and local name.
func (e *Element) Child(space, local string) *Element {
	for _, c := range e.Elements() {
		if c.Space == space && c.Local == local {
			return c
		}
	}
	return nil
}

// Text returns the concatenated character data of e's direct children.
func (e *Element) Text() string {
	var b strings.Builder
	for _, c := range e.Children {
		if t, ok := c.(CharData); ok {
			b.WriteString(string(t))
		}
	}
	return b.String()
}

// Attr returns an attribute's value.
func (e *Element) Attr(space, local string) (string, bool) {
	for _, a := range e.Attrs {
		if a.Space == space && a.Local == local {
			return a.Value, true
		}
	}
	return "", false
}

// SetAttr sets (or adds) an attribute.
func (e *Element) SetAttr(space, local, value string) {
	for i, a := range e.Attrs {
		if a.Space == space && a.Local == local {
			e.Attrs[i].Value = value
			return
		}
	}
	e.Attrs = append(e.Attrs, Attr{Space: space, Local: local, Value: value})
}

// RemoveAttr deletes an attribute; it reports whether one was removed.
func (e *Element) RemoveAttr(space, local string) bool {
	for i, a := range e.Attrs {
		if a.Space == space && a.Local == local {
			e.Attrs = append(e.Attrs[:i], e.Attrs[i+1:]...)
			return true
		}
	}
	return false
}

// Clone deep-copies e; the copy has no parent.
func (e *Element) Clone() *Element {
	c := &Element{Space: e.Space, Local: e.Local, Prefix: e.Prefix}
	c.Attrs = append([]Attr(nil), e.Attrs...)
	c.Decls = append([]Decl(nil), e.Decls...)
	for _, n := range e.Children {
		switch t := n.(type) {
		case *Element:
			cc := t.Clone()
			cc.Parent = c
			c.Children = append(c.Children, cc)
		default:
			c.Children = append(c.Children, t)
		}
	}
	return c
}

// indexOf returns the child index of x in e, or -1.
func (e *Element) indexOf(x *Element) int {
	for i, c := range e.Children {
		if c == Node(x) {
			return i
		}
	}
	return -1
}

// Replace puts n where old was.
func (e *Element) Replace(old, n *Element) {
	if i := e.indexOf(old); i >= 0 {
		e.Children[i] = n
		n.Parent = e
		old.Parent = nil
	}
}

// Remove detaches x, with the whitespace that indented it.
func (e *Element) Remove(x *Element) {
	i := e.indexOf(x)
	if i < 0 {
		return
	}
	end := i + 1
	if i > 0 {
		if t, ok := e.Children[i-1].(CharData); ok && strings.TrimSpace(string(t)) == "" {
			i--
		}
	}
	e.Children = append(e.Children[:i], e.Children[end:]...)
	x.Parent = nil
}

// InsertAt inserts x as child node index i (clamped).
func (e *Element) InsertAt(i int, x *Element) {
	if i < 0 || i > len(e.Children) {
		i = len(e.Children)
	}
	e.Children = append(e.Children, nil)
	copy(e.Children[i+1:], e.Children[i:])
	e.Children[i] = x
	x.Parent = e
}

// Append adds x as the last child.
func (e *Element) Append(x *Element) {
	e.Children = append(e.Children, x)
	x.Parent = e
}

// Marshal serialises e as a standalone fragment: every namespace e or its
// descendants use is declared on it.
func Marshal(e *Element) []byte {
	var b bytes.Buffer
	write(&b, e, map[string]string{"xml": "http://www.w3.org/XML/1998/namespace"}, true)
	return b.Bytes()
}

// MarshalDocument serialises a document with the XML declaration.
func MarshalDocument(e *Element) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	write(&b, e, map[string]string{"xml": "http://www.w3.org/XML/1998/namespace"}, true)
	b.WriteByte('\n')
	return b.Bytes()
}

func write(b *bytes.Buffer, e *Element, scope map[string]string, top bool) {
	s := map[string]string{}
	for k, v := range scope {
		s[k] = v
	}
	var decls []Decl
	declare := func(prefix, uri string) {
		cur, ok := s[prefix]
		if ok && cur == uri {
			return
		}
		if !ok && prefix == "" && uri == "" {
			return
		}
		s[prefix] = uri
		for i, d := range decls {
			if d.Prefix == prefix {
				decls[i].URI = uri
				return
			}
		}
		decls = append(decls, Decl{prefix, uri})
	}
	if top {
		// A fragment carries the declarations it inherited.
		inherited := e.Scope()
		for _, p := range sortedKeys(inherited) {
			if usesPrefix(e, p, inherited[p]) {
				declare(p, inherited[p])
			}
		}
	}
	for _, d := range e.Decls {
		declare(d.Prefix, d.URI)
	}
	prefix := e.Prefix
	if cur, ok := s[prefix]; !ok || cur != e.Space {
		// The original prefix is unbound or rebound here: reuse any
		// prefix bound to the namespace, else declare one.
		if p, found := prefixFor(s, e.Space); found {
			prefix = p
		} else {
			declare(prefix, e.Space)
		}
	}
	attrPrefix := make([]string, len(e.Attrs))
	for i, a := range e.Attrs {
		if a.Space == "" {
			continue
		}
		p := a.Prefix
		if cur, ok := s[p]; p == "" || !ok || cur != a.Space {
			if q, found := prefixFor(s, a.Space); found && q != "" {
				p = q
			} else {
				if p == "" {
					p = "ns" + fmt.Sprint(i+1)
				}
				declare(p, a.Space)
			}
		}
		attrPrefix[i] = p
	}
	b.WriteByte('<')
	b.WriteString(qname(prefix, e.Local))
	for _, d := range decls {
		if d.Prefix == "xml" {
			continue
		}
		b.WriteByte(' ')
		if d.Prefix == "" {
			b.WriteString("xmlns")
		} else {
			b.WriteString("xmlns:" + d.Prefix)
		}
		b.WriteString(`="`)
		escapeAttr(b, d.URI)
		b.WriteByte('"')
	}
	for i, a := range e.Attrs {
		b.WriteByte(' ')
		b.WriteString(qname(attrPrefix[i], a.Local))
		b.WriteString(`="`)
		escapeAttr(b, a.Value)
		b.WriteByte('"')
	}
	if len(e.Children) == 0 {
		b.WriteString("/>")
		return
	}
	b.WriteByte('>')
	for _, c := range e.Children {
		switch t := c.(type) {
		case *Element:
			write(b, t, s, false)
		case CharData:
			escapeText(b, string(t))
		case Comment:
			b.WriteString("<!--")
			b.WriteString(strings.ReplaceAll(string(t), "--", "- -"))
			b.WriteString("-->")
		}
	}
	b.WriteString("</")
	b.WriteString(qname(prefix, e.Local))
	b.WriteByte('>')
}

func qname(prefix, local string) string {
	if prefix == "" {
		return local
	}
	return prefix + ":" + local
}

func prefixFor(scope map[string]string, uri string) (string, bool) {
	if uri == "" {
		if v, ok := scope[""]; !ok || v == "" {
			return "", true
		}
		return "", false
	}
	if scope[""] == uri {
		return "", true
	}
	for _, k := range sortedKeys(scope) {
		if k != "" && scope[k] == uri {
			return k, true
		}
	}
	return "", false
}

// usesPrefix reports whether e or a descendant needs the binding.
func usesPrefix(e *Element, prefix, uri string) bool {
	if e.Prefix == prefix && e.Space == uri {
		return true
	}
	for _, a := range e.Attrs {
		if a.Prefix == prefix && a.Space == uri && prefix != "" {
			return true
		}
	}
	for _, c := range e.Elements() {
		redeclared := false
		for _, d := range c.Decls {
			if d.Prefix == prefix {
				redeclared = true
			}
		}
		if !redeclared && usesPrefix(c, prefix, uri) {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	// insertion sort: tiny maps
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func escapeText(b *bytes.Buffer, s string) {
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '\r':
			b.WriteString("&#xD;")
		default:
			b.WriteRune(r)
		}
	}
}

func escapeAttr(b *bytes.Buffer, s string) {
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\t':
			b.WriteString("&#x9;")
		case '\n':
			b.WriteString("&#xA;")
		case '\r':
			b.WriteString("&#xD;")
		default:
			b.WriteRune(r)
		}
	}
}

// Indent re-indents e's element-only content with two spaces per level,
// leaving mixed content alone. Used for documents EasyIMS writes.
func Indent(e *Element) {
	indent(e, 0)
}

func indent(e *Element, depth int) {
	els := e.Elements()
	if len(els) == 0 {
		return
	}
	for _, c := range e.Children {
		if t, ok := c.(CharData); ok && strings.TrimSpace(string(t)) != "" {
			return // mixed content
		}
	}
	pad := "\n" + strings.Repeat("  ", depth+1)
	var out []Node
	for _, c := range e.Children {
		switch t := c.(type) {
		case CharData:
			continue
		case *Element:
			out = append(out, CharData(pad), t)
			indent(t, depth+1)
		default:
			out = append(out, CharData(pad), t)
		}
	}
	out = append(out, CharData("\n"+strings.Repeat("  ", depth)))
	e.Children = out
}

// Depth is the nesting depth of the tree under e (1 for an element with
// no element children).
func Depth(e *Element) int {
	deepest := 0
	for _, c := range e.Elements() {
		if d := Depth(c); d > deepest {
			deepest = d
		}
	}
	return deepest + 1
}
