package observability

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Behind EasyManager's reverse proxy the UI lives under /p/<seg>, so Grafana
// (which serves itself from /grafana/) must be told, in what it sends the
// browser, that its sub-path is <prefix>/grafana. Grafana has no setting for
// that: root_url is fixed at install time. The proxy therefore rewrites what
// Grafana sends back, and only when the request carried a valid
// X-Forwarded-Prefix. Without one nothing here changes a byte.

// maxHTMLRewrite caps the HTML page held in memory for the rewrite.
const maxHTMLRewrite = 8 << 20

// prefixKey carries the validated proxy prefix through the request context,
// and originKey the origin the browser used.
type (
	prefixKey struct{}
	originKey struct{}
)

// subPathRe matches Grafana's sub-path as Grafana writes it into its HTML:
// a quoted absolute path ("/grafana/...", "/grafana", '/grafana/'). Quoted
// only, so URLs that merely contain the word (https://github.com/grafana/,
// public/plugins/grafana/img) are left alone, and so is anything already
// rewritten.
var subPathRe = regexp.MustCompile("([\"'`])/grafana([/\"'`?#])")

// requestPrefix is the validated prefix of the request ("" for none).
func requestPrefix(r *http.Request) string {
	p, _ := r.Context().Value(prefixKey{}).(string)
	return p
}

// requestOrigin is the origin the browser used ("" if unknown).
func requestOrigin(r *http.Request) string {
	o, _ := r.Context().Value(originKey{}).(string)
	return o
}

// externalOrigin is the origin the browser used, for the absolute appUrl in
// Grafana's boot data: the forwarded scheme and host if the proxy set them,
// else the request's own.
func externalOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if v := r.Header.Get("X-Forwarded-Proto"); v == "https" || v == "http" {
		scheme = v
	}
	host := r.Host
	if v := r.Header.Get("X-Forwarded-Host"); v != "" && !strings.ContainsAny(v, " ,/\"'<>") {
		host = v
	}
	if host == "" {
		return GrafanaOrigin
	}
	return scheme + "://" + host
}

// prefixSubPath puts prefix in front of every Grafana sub-path reference in
// an HTML page or JSON answer: <base href>, appSubUrl, the navigation tree and the avatar
// URL, and appUrl (the absolute form, on origin).
func prefixSubPath(html []byte, prefix, origin string) []byte {
	if origin == "" {
		origin = GrafanaOrigin
	}
	html = bytes.ReplaceAll(html, []byte(GrafanaOrigin+"/grafana"), []byte(origin+prefix+"/grafana"))
	return subPathRe.ReplaceAll(html, []byte("${1}"+prefix+"/grafana${2}"))
}

// prefixLocation prefixes a redirect Grafana sends: a path under /grafana,
// or the same as an absolute URL on Grafana's own origin. Other Locations
// (and ones already prefixed) are returned unchanged.
func prefixLocation(loc, prefix string) string {
	switch {
	case loc == "/grafana" || strings.HasPrefix(loc, "/grafana/"):
		return prefix + loc
	case loc == GrafanaOrigin+"/grafana" || strings.HasPrefix(loc, GrafanaOrigin+"/grafana/"):
		return prefix + strings.TrimPrefix(loc, GrafanaOrigin)
	}
	return loc
}

// rewritable reports whether a response of this Content-Type carries Grafana
// URLs the browser will follow: the HTML pages, and the JSON API answers
// whose "url" fields (dashboard meta, search results, redirects) the
// front-end navigates to, which Grafana also writes as /grafana/... .
func rewritable(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	return strings.HasPrefix(ct, "text/html") || strings.HasPrefix(ct, "application/json") ||
		(strings.HasPrefix(ct, "application/") && strings.Contains(strings.SplitN(ct, ";", 2)[0], "+json"))
}

// rewriteResponse applies the prefix to a Grafana response: the Location
// header, and the body of an HTML or JSON answer (also if Grafana gzipped it).
func rewriteResponse(res *http.Response, prefix string) error {
	if loc := res.Header.Get("Location"); loc != "" {
		res.Header.Set("Location", prefixLocation(loc, prefix))
	}
	if !rewritable(res.Header.Get("Content-Type")) || res.Body == nil {
		return nil
	}
	enc := strings.ToLower(res.Header.Get("Content-Encoding"))
	if enc != "" && enc != "gzip" {
		return nil // an encoding we cannot undo: pass it through untouched
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxHTMLRewrite+1))
	if err != nil {
		return err
	}
	_ = res.Body.Close()
	if len(raw) > maxHTMLRewrite {
		return io.ErrShortBuffer
	}
	if enc == "gzip" {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return err
		}
		raw, err = io.ReadAll(io.LimitReader(zr, maxHTMLRewrite+1))
		if err != nil {
			return err
		}
		res.Header.Del("Content-Encoding")
	}
	out := prefixSubPath(raw, prefix, requestOrigin(res.Request))
	res.Body = io.NopCloser(bytes.NewReader(out))
	res.ContentLength = int64(len(out))
	res.Header.Set("Content-Length", strconv.Itoa(len(out)))
	res.Header.Del("Etag")
	res.TransferEncoding = nil
	return nil
}
