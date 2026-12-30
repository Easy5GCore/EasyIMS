package daemon

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/store"
)

// Characterization tests: they pin what the Ut server answers today, so a
// refactor shows what it changed.

func charServer(t *testing.T) (*Server, *memBackend, http.Handler, string) {
	t.Helper()
	s, be := newTestServer(t, testConfig())
	bind(t, s, ueIP, "sip:+"+msisdn+"@"+domain)
	return s, be, s.Ut(), "/simservs.ngn.etsi.org/users/" + xui("sip:+"+msisdn+"@"+domain) + "/simservs.xml"
}

const (
	ruleSel = "/~~/simservs/communication-diversion/cp:ruleset/cp:rule%5B@id=%22call-diversion-unconditional%22%5D?xmlns(cp=urn:ietf:params:xml:ns:common-policy)"
	ctEl    = "application/xcap-el+xml"
)

func TestCharacterizeGetHeaders(t *testing.T) {
	_, _, h, doc := charServer(t)
	for _, target := range []string{doc, doc + ruleSel, doc + "/~~/simservs/communication-waiting/@active"} {
		r := do(t, h, "GET", target, ueIP, "")
		if r.Code != 200 || r.Header().Get("ETag") == "" || r.Header().Get("Content-Length") == "" {
			t.Errorf("%s: %d etag=%q", target, r.Code, r.Header().Get("ETag"))
		}
	}
	r := do(t, h, "GET", doc, ueIP, "")
	if got := r.Header().Get("Content-Type"); got != "application/vnd.etsi.simservs+xml" {
		t.Errorf("document type %q", got)
	}
}

func TestCharacterizeConditionalGet(t *testing.T) {
	_, _, h, doc := charServer(t)
	etag := do(t, h, "GET", doc, ueIP, "").Header().Get("ETag")
	if r := do(t, h, "GET", doc, ueIP, "", "If-None-Match", etag); r.Code != 304 || r.Header().Get("ETag") != etag || r.Body.Len() != 0 {
		t.Errorf("If-None-Match: %d", r.Code)
	}
	if r := do(t, h, "GET", doc, ueIP, "", "If-Match", `"nope"`); r.Code != 412 {
		t.Errorf("If-Match mismatch: %d", r.Code)
	}
	r := do(t, h, "HEAD", doc, ueIP, "")
	if r.Code != 200 || r.Body.Len() != 0 || r.Header().Get("ETag") != etag {
		t.Errorf("HEAD: %d body %d", r.Code, r.Body.Len())
	}
}

func TestCharacterizeStatusCodes(t *testing.T) {
	_, _, h, doc := charServer(t)
	other := "/simservs.ngn.etsi.org/users/" + xui("sip:+15550009999@"+domain) + "/simservs.xml"
	cases := []struct {
		name, method, target, from, body string
		want                             int
	}{
		{"unknown subscriber", "GET", other, ueIP, "", 404},
		{"wrong AUID", "GET", "/other.auid/users/x/simservs.xml", ueIP, "", 404},
		{"global tree", "GET", "/simservs.ngn.etsi.org/global/simservs.xml", ueIP, "", 404},
		{"unregistered address", "GET", doc, "10.10.0.99", "", 403},
		{"missing node", "GET", doc + "/~~/simservs/nothing", ueIP, "", 404},
		{"bad selector", "GET", doc + "/~~/simservs/x[", ueIP, "", 400},
		{"delete document", "DELETE", doc, ueIP, "", 405},
		{"put not xml", "PUT", doc + ruleSel, ueIP, "not xml", 409},
		{"put namespace", "PUT", doc + "/~~/simservs/namespace::*", ueIP, "<a/>", 405},
		{"caps post", "POST", "/xcap-caps/global/index", ueIP, "", 405},
		{"too large", "PUT", doc + ruleSel, ueIP, strings.Repeat("x", 70<<10), 413},
	}
	for _, c := range cases {
		if r := do(t, h, c.method, c.target, c.from, c.body); r.Code != c.want {
			t.Errorf("%s: %d, want %d (%s)", c.name, r.Code, c.want, strings.TrimSpace(r.Body.String()))
		}
	}
}

func TestCharacterizeAllowOn405(t *testing.T) {
	_, _, h, doc := charServer(t)
	r := do(t, h, "PATCH", doc, ueIP, "")
	if r.Code != 405 || r.Header().Get("Allow") != "GET, HEAD, PUT, DELETE" {
		t.Errorf("PATCH: %d Allow=%q", r.Code, r.Header().Get("Allow"))
	}
}

func TestCharacterizeCreatedVersusReplaced(t *testing.T) {
	_, _, h, doc := charServer(t)
	// The provisioned document already has the rule: replacing it is 200.
	if r := do(t, h, "PUT", doc+ruleSel, ueIP, cfuRule); r.Code != 200 {
		t.Errorf("replace: %d %s", r.Code, r.Body)
	}
	// An element the document lacks is created: 201. Delete the rule, then put it back.
	if r := do(t, h, "DELETE", doc+ruleSel, ueIP, ""); r.Code != 200 {
		t.Fatalf("delete rule: %d %s", r.Code, r.Body)
	}
	if r := do(t, h, "PUT", doc+ruleSel, ueIP, cfuRule); r.Code != 201 {
		t.Errorf("create: %d %s", r.Code, r.Body)
	}
}

func TestCharacterizeXCAPErrorBody(t *testing.T) {
	_, _, h, doc := charServer(t)
	r := do(t, h, "PUT", doc+"/~~/simservs/communication-diversion/NoReplyTimer?xmlns(ss=urn:x)", ueIP,
		`<NoReplyTimer xmlns="http://uri.etsi.org/ngn/params/xml/simservs/xcap">3</NoReplyTimer>`)
	if r.Code != 409 || r.Header().Get("Content-Type") != "application/xcap-error+xml" || !strings.Contains(r.Body.String(), "constraint-failure") {
		t.Errorf("%d %s %s", r.Code, r.Header().Get("Content-Type"), r.Body)
	}
}

// A phone's write is stored as a new version with the source "ut".
func TestCharacterizeWriteIsHistory(t *testing.T) {
	_, be, h, doc := charServer(t)
	before := len(be.puts)
	if r := do(t, h, "PUT", doc+"/~~/simservs/communication-waiting/@active", ueIP, "false"); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if len(be.puts) != before+1 || be.puts[before].Source != store.SourceUt {
		t.Fatalf("puts %d", len(be.puts))
	}
}

// W1 as it is before phase 1: a rule with a condition the engine cannot
// evaluate is saved with 200.
func TestCharacterizeUnsupportedConditionSavedAsIs(t *testing.T) {
	_, _, h, doc := charServer(t)
	rule := `<cp:rule xmlns:cp="urn:ietf:params:xml:ns:common-policy" xmlns="http://uri.etsi.org/ngn/params/xml/simservs/xcap" id="call-diversion-unconditional">` +
		`<cp:conditions><cp:sphere value="work"/></cp:conditions><cp:actions><forward-to><target>tel:+15557654321</target></forward-to></cp:actions></cp:rule>`
	if r := do(t, h, "PUT", doc+ruleSel, ueIP, rule); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// BenchmarkDecide is one call decision through the control API: look the
// subscriber up, parse the stored document, read it, decide, encode.
func BenchmarkDecide(b *testing.B) {
	s, _ := newTestServer(b, testConfig())
	h := s.Control()
	target := "/v1/decide?case=term&reg=reg&served=sip:%2B" + msisdn + "@" + domain + "&ruri=sip:%2B" + msisdn + "@" + domain +
		"&pai=sip:%2B15550000001@" + domain + "&cid=abc"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest("GET", target, nil)
		req.RemoteAddr = "127.0.0.1:40000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 {
			b.Fatalf("%d %s", w.Code, w.Body)
		}
	}
}
