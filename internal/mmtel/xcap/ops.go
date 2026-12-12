package xcap

import (
	"bytes"
	"errors"
	"net/http"
	"sort"
	"strings"
)

// MIME types (RFC 4825 §15, TS 24.623 §6.2).
const (
	TypeElement   = "application/xcap-el+xml"
	TypeAttribute = "application/xcap-att+xml"
	TypeNamespace = "application/xcap-ns+xml"
	TypeError     = "application/xcap-error+xml"
	TypeCaps      = "application/xcap-caps+xml"
	NSError       = "urn:ietf:params:xml:ns:xcap-error"
)

// Error is an XCAP failure: an HTTP status and, for 409, the xcap-error
// condition (RFC 4825 §11).
type Error struct {
	Status int
	// Tag is the xcap-error element: no-parent, cannot-insert,
	// cannot-delete, not-xml-frag, not-xml-att-value, not-well-formed,
	// schema-validation-error, constraint-failure, uniqueness-failure.
	Tag    string
	Phrase string
	// Ancestor is reported with no-parent (the deepest existing node).
	Ancestor string
}

func (e *Error) Error() string {
	if e.Phrase != "" {
		return e.Phrase
	}
	if e.Tag != "" {
		return e.Tag
	}
	return http.StatusText(e.Status)
}

// Body is the application/xcap-error+xml document, or nil when the status
// carries none.
func (e *Error) Body() []byte {
	if e.Tag == "" {
		return nil
	}
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<xcap-error xmlns="` + NSError + `"><` + e.Tag)
	if e.Phrase != "" {
		b.WriteString(` phrase="`)
		escapeAttr(&b, e.Phrase)
		b.WriteByte('"')
	}
	if e.Tag == "no-parent" && e.Ancestor != "" {
		b.WriteString("><ancestor>")
		escapeAttr(&b, e.Ancestor)
		b.WriteString("</ancestor></no-parent>")
	} else {
		b.WriteString("/>")
	}
	b.WriteString("</xcap-error>\n")
	return b.Bytes()
}

// Conflict builds a 409 with an xcap-error condition.
func Conflict(tag, phrase string) *Error {
	return &Error{Status: http.StatusConflict, Tag: tag, Phrase: phrase}
}

// NotFound is a 404 without a body.
func NotFound(phrase string) *Error { return &Error{Status: http.StatusNotFound, Phrase: phrase} }

// Get returns the selected element, attribute value or namespace bindings
// and the content type to send.
func Get(root *Element, sel Selector, lenient bool) ([]byte, string, error) {
	el, _, _, err := find(root, sel.Steps, lenient)
	if err != nil {
		return nil, "", NotFound(err.Error())
	}
	switch sel.Term {
	case TermAttribute:
		v, ok := el.Attr(sel.AttrSpace, sel.AttrLocal)
		if !ok {
			return nil, "", NotFound("no such attribute")
		}
		var b bytes.Buffer
		escapeAttr(&b, v)
		return b.Bytes(), TypeAttribute, nil
	case TermNamespace:
		return namespaces(el), TypeNamespace, nil
	}
	return Marshal(el), TypeElement, nil
}

func namespaces(el *Element) []byte {
	scope := el.Scope()
	keys := make([]string, 0, len(scope))
	for k := range scope {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	b.WriteString("<" + qname(el.Prefix, el.Local))
	for _, k := range keys {
		if k == "" {
			b.WriteString(` xmlns="`)
		} else {
			b.WriteString(` xmlns:` + k + `="`)
		}
		escapeAttr(&b, scope[k])
		b.WriteByte('"')
	}
	b.WriteString("/>")
	return b.Bytes()
}

// PutElement creates or replaces the selected element with body (one XML
// element, RFC 4825 §8.2.3). It reports whether the element was created.
// root is modified in place; callers work on a clone.
func PutElement(root *Element, sel Selector, body []byte, lenient bool) (created bool, err error) {
	if sel.Term != TermNone {
		return false, Conflict("cannot-insert", "the node selector does not select an element")
	}
	last := sel.Steps[len(sel.Steps)-1]
	el, parent, missing, ferr := find(root, sel.Steps, lenient)
	switch {
	case errors.Is(ferr, errAmbiguous):
		return false, Conflict("cannot-insert", ferr.Error())
	case ferr != nil && (parent == nil || missing != len(sel.Steps)-1):
		anc := "/"
		if parent != nil {
			anc = pathOf(parent)
		}
		return false, &Error{Status: http.StatusConflict, Tag: "no-parent", Phrase: "the parent element does not exist", Ancestor: anc}
	}
	ctxEl := parent
	if el != nil {
		ctxEl = el.Parent
	}
	if len(sel.Steps) == 1 {
		return false, Conflict("cannot-insert", "replace the document with a document PUT")
	}
	n, perr := Parse(body, ctxEl.Scope())
	if perr != nil {
		return false, Conflict("not-xml-frag", perr.Error())
	}
	if last.Local == "*" && el == nil {
		return false, Conflict("cannot-insert", "a wildcard step cannot create an element")
	}
	if last.Local != "*" && (n.Local != last.Local || n.Space != last.Space && !(lenient && el != nil && n.Space == el.Space)) {
		return false, Conflict("cannot-insert", "the element in the body is not the one the node selector names")
	}
	if last.AttrLocal != "" {
		if v, ok := n.Attr(last.AttrSpace, last.AttrLocal); !ok || v != last.AttrValue {
			return false, Conflict("cannot-insert", "the element in the body does not carry the attribute value the node selector names")
		}
	}
	if el != nil {
		el.Parent.Replace(el, n)
	} else {
		insertChild(parent, n, last, lenient)
		if last.Pos > 0 {
			if got := matchStep(parent, Step{Prefix: last.Prefix, Local: last.Local, Space: last.Space}, lenient); len(got) != last.Pos {
				parent.Remove(n)
				return false, Conflict("cannot-insert", "there is no position "+itoa(last.Pos)+" to insert at")
			}
		}
		created = true
	}
	if got, _, _, err := find(root, sel.Steps, lenient); err != nil || got != n {
		return false, Conflict("cannot-insert", "after the change the node selector would not select the new element")
	}
	return created, nil
}

func insertChild(parent, n *Element, st Step, lenient bool) {
	idx := -1
	for i, c := range parent.Children {
		if ce, ok := c.(*Element); ok && nameMatches(Step{Local: st.Local, Space: st.Space}, ce, lenient) {
			idx = i
		}
	}
	if idx >= 0 {
		parent.InsertAt(idx+1, n)
		return
	}
	parent.Append(n)
}

// PutAttribute sets the selected attribute to value (RFC 4825 §8.2.4).
func PutAttribute(root *Element, sel Selector, value []byte, lenient bool) (created bool, err error) {
	if sel.Term != TermAttribute {
		return false, Conflict("cannot-insert", "the node selector does not select an attribute")
	}
	el, _, _, ferr := find(root, sel.Steps, lenient)
	if ferr != nil {
		return false, &Error{Status: http.StatusConflict, Tag: "no-parent", Phrase: "the element does not exist"}
	}
	v, verr := attValue(value)
	if verr != nil {
		return false, Conflict("not-xml-att-value", verr.Error())
	}
	_, had := el.Attr(sel.AttrSpace, sel.AttrLocal)
	el.SetAttr(sel.AttrSpace, sel.AttrLocal, v)
	if sel.AttrSpace != "" {
		for i, a := range el.Attrs {
			if a.Space == sel.AttrSpace && a.Local == sel.AttrLocal {
				el.Attrs[i].Prefix = sel.AttrPrefix
			}
		}
	}
	return !had, nil
}

// attValue decodes an attribute value body: escaped text, no markup.
func attValue(b []byte) (string, error) {
	s := string(b)
	if strings.ContainsAny(s, "<\"") {
		return "", errors.New("an attribute value may not contain '<' or '\"' unescaped")
	}
	if strings.Contains(s, "&") {
		e, err := Parse([]byte("<v a=\""+s+"\"/>"), nil)
		if err != nil {
			return "", errors.New("bad character reference")
		}
		return e.Attrs[0].Value, nil
	}
	return s, nil
}

// Delete removes the selected element or attribute (RFC 4825 §8.4).
func Delete(root *Element, sel Selector, lenient bool) error {
	el, _, _, err := find(root, sel.Steps, lenient)
	if err != nil {
		return NotFound(err.Error())
	}
	switch sel.Term {
	case TermAttribute:
		if !el.RemoveAttr(sel.AttrSpace, sel.AttrLocal) {
			return NotFound("no such attribute")
		}
		return nil
	case TermNamespace:
		return &Error{Status: http.StatusMethodNotAllowed, Phrase: "namespace bindings cannot be deleted"}
	}
	if el.Parent == nil {
		return Conflict("cannot-delete", "delete the document with a document DELETE")
	}
	el.Parent.Remove(el)
	if _, _, _, err := find(root, sel.Steps, lenient); err == nil {
		return Conflict("cannot-delete", "after the delete the node selector would select another element")
	}
	return nil
}

// pathOf is an absolute XPath-like path to e, for no-parent reports.
func pathOf(e *Element) string {
	var parts []string
	for x := e; x != nil; x = x.Parent {
		parts = append([]string{qname(x.Prefix, x.Local)}, parts...)
	}
	return "/" + strings.Join(parts, "/")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
