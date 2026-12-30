package xcap

import (
	"fmt"
	"net/url"
	"strings"
)

// MaxPath is the longest request path or query ParseRef accepts.
const MaxPath = 8192

// Ref is a parsed XCAP resource reference (RFC 4825 §6).
type Ref struct {
	AUID string
	// Global is true for the global tree; else the document is in the
	// home directory of XUI.
	Global bool
	XUI    string
	Doc    string
	// Selector is the percent-decoded node selector, "" for the document.
	Selector string
	// NS holds the query's xmlns() bindings.
	NS map[string]string
}

// ParseRef splits an escaped request path (as in url.URL.EscapedPath)
// below the XCAP root. root is the root's path ("" or "/" for the host
// root, "/xcap-root" for OpenXCAP-style roots); a path that is not under
// it is an error. rawQuery is the undecoded query.
func ParseRef(escapedPath, rawQuery, root string) (Ref, error) {
	var r Ref
	if len(escapedPath) > MaxPath || len(rawQuery) > MaxPath {
		return r, fmt.Errorf("the request path or query is longer than %d bytes", MaxPath)
	}
	root = strings.TrimRight(root, "/")
	p := escapedPath
	if root != "" {
		if !strings.HasPrefix(p, root+"/") {
			return r, fmt.Errorf("not under the XCAP root %s", root)
		}
		p = p[len(root):]
	}
	p = strings.TrimPrefix(p, "/")
	docPart, selPart, hasSel := strings.Cut(p, "/~~/")
	if !hasSel && strings.HasSuffix(docPart, "/~~") {
		docPart = strings.TrimSuffix(docPart, "/~~")
	}
	segs := strings.Split(docPart, "/")
	dec := func(s string) (string, error) { return url.PathUnescape(s) }
	if len(segs) < 3 {
		return r, fmt.Errorf("the path has no document selector")
	}
	var err error
	if r.AUID, err = dec(segs[0]); err != nil {
		return r, err
	}
	switch segs[1] {
	case "global":
		r.Global = true
		if len(segs) != 3 {
			return r, fmt.Errorf("bad global document path")
		}
		if r.Doc, err = dec(segs[2]); err != nil {
			return r, err
		}
	case "users":
		if len(segs) != 4 {
			return r, fmt.Errorf("bad user document path")
		}
		if r.XUI, err = dec(segs[2]); err != nil {
			return r, err
		}
		if r.Doc, err = dec(segs[3]); err != nil {
			return r, err
		}
	default:
		return r, fmt.Errorf("the tree must be users or global")
	}
	if r.AUID == "" || r.Doc == "" || (!r.Global && r.XUI == "") {
		return r, fmt.Errorf("the path leaves out the application unique ID, the user or the document")
	}
	if hasSel {
		// Decode once: '/' stays the step separator because clients
		// percent-encode a '/' inside an attribute value as %2F and the
		// splitter honours quotes.
		if r.Selector, err = url.PathUnescape(selPart); err != nil {
			return r, err
		}
	}
	q, err := url.QueryUnescape(strings.ReplaceAll(rawQuery, "+", "%2B"))
	if err != nil {
		return r, err
	}
	if r.NS, err = ParseQuery(q); err != nil {
		return r, err
	}
	return r, nil
}
