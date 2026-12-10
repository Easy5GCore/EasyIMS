package main

import (
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// node is a minimal DOM for docbook files.
type node struct {
	name     string // "" for text
	attrs    map[string]string
	text     string
	children []*node
	parent   *node
}

func (n *node) elems(name string) []*node {
	var out []*node
	for _, c := range n.children {
		if c.name == name {
			out = append(out, c)
		}
	}
	return out
}

func (n *node) first(name string) *node {
	for _, c := range n.children {
		if c.name == name {
			return c
		}
	}
	return nil
}

// walk visits n and its descendants depth-first.
func (n *node) walk(fn func(*node) bool) {
	if !fn(n) {
		return
	}
	for _, c := range n.children {
		c.walk(fn)
	}
}

var entityDeclRe = regexp.MustCompile(`<!ENTITY\s+([A-Za-z0-9_.\-]+)\s+(?:"([^"]*)"|'([^']*)')\s*>`)
var tagRe = regexp.MustCompile(`<[^>]+>`)
var entityRefRe = regexp.MustCompile(`&([A-Za-z0-9_.\-]+);`)

// parseEntities reads general entity declarations (e.g. doc/docbook/entities.xml
// or a file's DOCTYPE internal subset). Values are expanded and stripped of
// markup, since they are used as plain text.
func parseEntities(src string, into map[string]string) {
	for _, m := range entityDeclRe.FindAllStringSubmatch(src, -1) {
		v := m[2]
		if v == "" {
			v = m[3]
		}
		into[m[1]] = v
	}
	// Expand nested references and strip tags.
	for i := 0; i < 4; i++ {
		for k, v := range into {
			v = entityRefRe.ReplaceAllStringFunc(v, func(r string) string {
				if x, ok := into[r[1:len(r)-1]]; ok {
					return x
				}
				return r
			})
			into[k] = v
		}
	}
	for k, v := range into {
		into[k] = tagRe.ReplaceAllString(v, "")
	}
}

// charsetReader accepts files declared ISO-8859-1: many are in fact UTF-8,
// so valid UTF-8 passes through and anything else is decoded as Latin-1.
func charsetReader(_ string, r io.Reader) (io.Reader, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if utf8.Valid(b) {
		return bytes.NewReader(b), nil
	}
	var sb strings.Builder
	for _, c := range b {
		sb.WriteRune(rune(c))
	}
	return strings.NewReader(sb.String()), nil
}

// parseDocbook parses a docbook XML file tolerantly.
func parseDocbook(src []byte, entities map[string]string) (*node, error) {
	ents := make(map[string]string, len(entities)+8)
	for k, v := range entities {
		ents[k] = v
	}
	if i := bytes.Index(src, []byte("<!DOCTYPE")); i >= 0 {
		end := bytes.Index(src[i:], []byte("]>"))
		if end > 0 {
			parseEntities(string(src[i:i+end]), ents)
		}
	}
	d := xml.NewDecoder(bytes.NewReader(src))
	d.Strict = false
	d.Entity = ents
	d.CharsetReader = charsetReader
	root := &node{name: "#root"}
	cur := root
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return root, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &node{name: t.Name.Local, parent: cur, attrs: map[string]string{}}
			for _, a := range t.Attr {
				n.attrs[a.Name.Local] = a.Value
			}
			cur.children = append(cur.children, n)
			cur = n
		case xml.EndElement:
			if cur.parent != nil {
				cur = cur.parent
			}
		case xml.CharData:
			cur.children = append(cur.children, &node{text: string(t), parent: cur})
		}
	}
	return root, nil
}

// inlineText renders a node's content as one line of plain text.
func inlineText(n *node) string {
	var sb strings.Builder
	var rec func(*node)
	rec = func(x *node) {
		if x.name == "" {
			sb.WriteString(x.text)
			return
		}
		switch x.name {
		case "quote":
			sb.WriteString("“")
			for _, c := range x.children {
				rec(c)
			}
			sb.WriteString("”")
			return
		case "ulink":
			before := sb.Len()
			for _, c := range x.children {
				rec(c)
			}
			if u := x.attrs["url"]; u != "" && !strings.Contains(sb.String()[before:], u) {
				sb.WriteString(" (" + u + ")")
			}
			return
		case "footnote", "indexterm", "remark":
			return
		}
		for _, c := range x.children {
			rec(c)
		}
	}
	for _, c := range n.children {
		rec(c)
	}
	return sb.String()
}

// blockText renders block content (paras, lists, program listings) as plain
// text with blank lines between paragraphs. Examples are skipped (they are
// returned separately).
func blockText(n *node) string {
	var parts []string
	var rec func(x *node, indent string)
	rec = func(x *node, indent string) {
		for _, c := range x.children {
			switch c.name {
			case "":
				if t := collapse(c.text); t != "" {
					parts = append(parts, indent+t)
				}
			case "title", "example", "sectioninfo", "indexterm", "remark":
			case "para", "simpara", "note", "warning", "important", "tip", "caution", "formalpara", "blockquote":
				// A para can contain lists or listings; split around them.
				var buf []*node
				flush := func() {
					if len(buf) == 0 {
						return
					}
					tmp := &node{children: buf}
					if t := collapse(inlineText(tmp)); t != "" {
						if c.name == "note" || c.name == "warning" || c.name == "important" || c.name == "caution" {
							if len(parts) == 0 || !strings.HasPrefix(t, "Note") {
								t = strings.ToUpper(c.name[:1]) + c.name[1:] + ": " + t
							}
						}
						parts = append(parts, indent+t)
					}
					buf = nil
				}
				for _, cc := range c.children {
					switch cc.name {
					case "itemizedlist", "orderedlist", "variablelist", "programlisting", "screen", "literallayout", "para", "simpara", "example", "table", "informaltable":
						flush()
						if cc.name == "example" {
							continue
						}
						rec(&node{children: []*node{cc}}, indent)
					default:
						buf = append(buf, cc)
					}
				}
				flush()
			case "itemizedlist", "orderedlist":
				for i, li := range c.elems("listitem") {
					mark := "- "
					if c.name == "orderedlist" {
						mark = strconv.Itoa(i+1) + ". "
					}
					sub := blockText(li)
					lines := strings.Split(sub, "\n\n")
					for j, l := range lines {
						if j == 0 {
							parts = append(parts, indent+mark+strings.TrimSpace(l))
						} else {
							parts = append(parts, indent+"  "+strings.TrimSpace(l))
						}
					}
				}
			case "variablelist":
				for _, e := range c.elems("varlistentry") {
					term := ""
					if t := e.first("term"); t != nil {
						term = collapse(inlineText(t))
					}
					body := ""
					if li := e.first("listitem"); li != nil {
						body = strings.ReplaceAll(blockText(li), "\n\n", " ")
					}
					parts = append(parts, indent+"- "+term+": "+body)
				}
			case "programlisting", "screen", "literallayout":
				if t := codeText(c); t != "" {
					parts = append(parts, indentLines(t, indent+"    "))
				}
			case "table", "informaltable":
				c.walk(func(r *node) bool {
					if r.name == "row" {
						var cells []string
						for _, e := range r.elems("entry") {
							cells = append(cells, collapse(inlineText(e)))
						}
						parts = append(parts, indent+"- "+strings.Join(cells, " | "))
						return false
					}
					return true
				})
			case "section":
				// nested sections inside a parameter are rare; include their text
				rec(c, indent)
			default:
				if t := collapse(inlineText(c)); t != "" {
					parts = append(parts, indent+t)
				}
			}
		}
	}
	rec(n, "")
	return strings.Join(parts, "\n\n")
}

// codeText returns a program listing's text with the docs' "..." filler
// lines and common indentation removed.
func codeText(n *node) string {
	raw := inlineText(n)
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(raw, "\t", "    "), "\n") {
		if strings.TrimSpace(l) == "..." {
			continue
		}
		lines = append(lines, strings.TrimRight(l, " "))
	}
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	minIndent := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		ind := len(l) - len(strings.TrimLeft(l, " "))
		if minIndent < 0 || ind < minIndent {
			minIndent = ind
		}
	}
	for i, l := range lines {
		if len(l) >= minIndent && minIndent > 0 {
			lines[i] = l[minIndent:]
		}
	}
	return strings.Join(lines, "\n")
}

func indentLines(s, ind string) string {
	ls := strings.Split(s, "\n")
	for i, l := range ls {
		if l != "" {
			ls[i] = ind + l
		}
	}
	return strings.Join(ls, "\n")
}
