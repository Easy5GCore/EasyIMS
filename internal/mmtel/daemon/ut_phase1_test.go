package daemon

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/engine"
)

// Phase 1 of the Ut refactor: protocol polish, the phone quirks as named
// behaviours, and rule conditions the network cannot evaluate.

func TestGetIsNoStoreAndEverySuccessHasAnETag(t *testing.T) {
	_, _, h, doc := charServer(t)
	etag := do(t, h, "GET", doc, ueIP, "").Header().Get("ETag")
	for _, c := range []struct{ method, target, from, body string }{
		{"GET", doc, ueIP, ""},
		{"GET", doc + ruleSel, ueIP, ""},
		{"GET", doc + "/~~/simservs/communication-waiting/@active", ueIP, ""},
		{"HEAD", doc, ueIP, ""},
		{"OPTIONS", doc, ueIP, ""},
		{"GET", "/xcap-caps/global/index", ueIP, ""},
		{"PUT", doc + "/~~/simservs/communication-waiting/@active", ueIP, "true"}, // unchanged
		{"PUT", doc + "/~~/simservs/communication-waiting/@active", ueIP, "false"},
		{"DELETE", doc + ruleSel, ueIP, ""},
		{"PUT", doc + ruleSel, ueIP, cfuRule}, // created
	} {
		r := do(t, h, c.method, c.target, c.from, c.body)
		if r.Code/100 != 2 {
			t.Errorf("%s %s: %d %s", c.method, c.target, r.Code, r.Body)
			continue
		}
		if r.Header().Get("ETag") == "" {
			t.Errorf("%s %s: %d without an ETag", c.method, c.target, r.Code)
		}
		if c.method == "GET" || c.method == "HEAD" {
			if got := r.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("%s %s: Cache-Control %q", c.method, c.target, got)
			}
		}
	}
	if r := do(t, h, "GET", doc, ueIP, "", "If-None-Match", etag); r.Code == 304 && r.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("304 Cache-Control %q", r.Header().Get("Cache-Control"))
	}
	caps := do(t, h, "GET", "/xcap-caps/global/index", ueIP, "")
	if caps.Header().Get("ETag") != do(t, h, "GET", "/xcap-caps/global/index", ueIP, "").Header().Get("ETag") {
		t.Error("the caps ETag changes between requests")
	}
}

func TestOptionsAnswersWithAllow(t *testing.T) {
	_, _, h, doc := charServer(t)
	for _, target := range []string{doc, doc + ruleSel, "/xcap-caps/global/index"} {
		r := do(t, h, "OPTIONS", target, ueIP, "")
		if r.Code != 200 || r.Header().Get("Allow") == "" || !strings.Contains(r.Header().Get("Allow"), "GET") {
			t.Errorf("OPTIONS %s: %d Allow=%q", target, r.Code, r.Header().Get("Allow"))
		}
	}
	// OPTIONS still needs the same proof as a read.
	if r := do(t, h, "OPTIONS", doc, "10.10.0.99", ""); r.Code != 403 {
		t.Errorf("unregistered address: %d", r.Code)
	}
}

// Phone quirk: a phone that clears a rule sends an empty one (or one with
// no conditions and actions, or the rule-deactivated condition). The
// network answers success, never 400.
func TestQuirkEmptyAndDeactivatedRulePutSucceeds(t *testing.T) {
	_, _, h, doc := charServer(t)
	const open = `<cp:rule xmlns:cp="urn:ietf:params:xml:ns:common-policy" xmlns="http://uri.etsi.org/ngn/params/xml/simservs/xcap" id="call-diversion-unconditional"`
	for name, body := range map[string]string{
		"no children":             open + `/>`,
		"empty conditions":        open + `><cp:conditions/></cp:rule>`,
		"no actions":              open + `><cp:conditions><rule-deactivated/></cp:conditions></cp:rule>`,
		"deactivated":             open + `><cp:conditions><rule-deactivated/></cp:conditions><cp:actions><forward-to><target/></forward-to></cp:actions></cp:rule>`,
		"deactivated with target": open + `><cp:conditions><rule-deactivated/></cp:conditions><cp:actions><forward-to><target>tel:+15557654321</target></forward-to></cp:actions></cp:rule>`,
	} {
		if r := do(t, h, "PUT", doc+ruleSel, ueIP, body); r.Code != 200 && r.Code != 201 {
			t.Errorf("%s: %d %s", name, r.Code, strings.TrimSpace(r.Body.String()))
		}
	}
}

// Phone quirk: switching call forwarding off marks the rule deactivated;
// the number stays, and the phone reads it back to show in its settings.
func TestQuirkDeactivatedForwardingKeepsItsTarget(t *testing.T) {
	_, _, h, doc := charServer(t)
	body := `<cp:rule xmlns:cp="urn:ietf:params:xml:ns:common-policy" xmlns="http://uri.etsi.org/ngn/params/xml/simservs/xcap" id="call-diversion-unconditional">` +
		`<cp:conditions><rule-deactivated/></cp:conditions><cp:actions><forward-to><target>tel:+15557654321</target><notify-caller>true</notify-caller></forward-to></cp:actions></cp:rule>`
	if r := do(t, h, "PUT", doc+ruleSel, ueIP, body); r.Code != 200 {
		t.Fatalf("PUT: %d %s", r.Code, r.Body)
	}
	for _, target := range []string{doc + ruleSel, doc, doc + "/~~/simservs/communication-diversion/cp:ruleset/cp:rule%5B@id=%22call-diversion-unconditional%22%5D/cp:actions/forward-to/target?xmlns(cp=urn:ietf:params:xml:ns:common-policy)"} {
		r := do(t, h, "GET", target, ueIP, "")
		if r.Code != 200 || !strings.Contains(r.Body.String(), "tel:+15557654321") {
			t.Errorf("GET %s: %d %s", target, r.Code, r.Body)
		}
	}
}

func ruleWithConditions(conds string) string {
	return `<cp:rule xmlns:cp="urn:ietf:params:xml:ns:common-policy" xmlns:ocp="urn:oma:xml:xdm:common-policy" xmlns="http://uri.etsi.org/ngn/params/xml/simservs/xcap" id="call-diversion-unconditional">` +
		`<cp:conditions>` + conds + `</cp:conditions><cp:actions><forward-to><target>tel:+15557654321</target></forward-to></cp:actions></cp:rule>`
}

func TestUnsupportedConditionIsRefusedAtWrite(t *testing.T) {
	for name, conds := range map[string]string{
		"sphere":          `<cp:sphere value="work"/>`,
		"presence-status": `<presence-status/>`,
		"external-list":   `<ocp:external-list/>`,
	} {
		_, be, h, doc := charServer(t)
		n := len(be.puts)
		r := do(t, h, "PUT", doc+ruleSel, ueIP, ruleWithConditions(conds))
		if r.Code != 409 || r.Header().Get("Content-Type") != "application/xcap-error+xml" ||
			!strings.Contains(r.Body.String(), `<constraint-failure phrase="condition not supported by this network`) {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
		if len(be.puts) != n {
			t.Errorf("%s: a refused rule was stored", name)
		}
	}
}

func TestUnsupportedConditionIsStoredWhenTheSiteAsks(t *testing.T) {
	cfg := testConfig()
	cfg.Ut.StoreUnsupported = true
	s, _ := newTestServer(t, cfg)
	bind(t, s, ueIP, "sip:+"+msisdn+"@"+domain)
	doc := "/simservs.ngn.etsi.org/users/" + xui("sip:+"+msisdn+"@"+domain) + "/simservs.xml"
	if r := do(t, s.Ut(), "PUT", doc+ruleSel, ueIP, ruleWithConditions(`<cp:sphere value="work"/>`)); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// A phone can still change other rules of a document that already holds
// an unsupported rule.
func TestStoredUnsupportedRuleDoesNotBlockOtherChanges(t *testing.T) {
	cfg := testConfig()
	cfg.Ut.StoreUnsupported = true
	s, _ := newTestServer(t, cfg)
	bind(t, s, ueIP, "sip:+"+msisdn+"@"+domain)
	doc := "/simservs.ngn.etsi.org/users/" + xui("sip:+"+msisdn+"@"+domain) + "/simservs.xml"
	if r := do(t, s.Ut(), "PUT", doc+ruleSel, ueIP, ruleWithConditions(`<cp:sphere value="work"/>`)); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	s.cfg.Ut.StoreUnsupported = false
	if r := do(t, s.Ut(), "PUT", doc+"/~~/simservs/communication-waiting/@active", ueIP, "false"); r.Code != 200 {
		t.Errorf("other change: %d %s", r.Code, r.Body)
	}
	other := strings.Replace(ruleWithConditions(`<cp:sphere value="work"/>`), "call-diversion-unconditional", "call-diversion-busy", 1)
	rule := "/~~/simservs/communication-diversion/cp:ruleset/cp:rule%5B@id=%22call-diversion-busy%22%5D?xmlns(cp=urn:ietf:params:xml:ns:common-policy)"
	if r := do(t, s.Ut(), "PUT", doc+rule, ueIP, other); r.Code != 409 {
		t.Errorf("a new unsupported rule: %d", r.Code)
	}
}

func TestValidityRuleIsSavedAndEvaluated(t *testing.T) {
	_, _, h, doc := charServer(t)
	rule := ruleWithConditions(`<cp:validity><cp:from>2000-01-01T00:00:00Z</cp:from><cp:until>2100-01-01T00:00:00Z</cp:until></cp:validity>`)
	if r := do(t, h, "PUT", doc+ruleSel, ueIP, rule); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := do(t, h, "PUT", doc+ruleSel, ueIP, ruleWithConditions(`<cp:validity><cp:from>tomorrow</cp:from></cp:validity>`)); r.Code != 409 {
		t.Errorf("unreadable time: %d", r.Code)
	}
}

func TestDocumentDepthAndSizeLimits(t *testing.T) {
	_, _, h, doc := charServer(t)
	deep := strings.Repeat("<x>", 100) + strings.Repeat("</x>", 100)
	if r := do(t, h, "PUT", doc+"/~~/simservs/communication-waiting/extensions?xmlns(ss=urn:x)", ueIP, deep); r.Code != 409 {
		t.Errorf("deep element: %d %s", r.Code, r.Body)
	}
	// Many small nested levels that each parse but together exceed the depth.
	if r := do(t, h, "PUT", doc, ueIP, strings.Repeat("<a>", 70)+strings.Repeat("</a>", 70)); r.Code != 409 {
		t.Errorf("deep document: %d", r.Code)
	}
	long := "/simservs.ngn.etsi.org/users/x/simservs.xml/~~/" + strings.Repeat("a/", 3000)
	if r := do(t, h, "GET", long, ueIP, ""); r.Code != 404 {
		t.Errorf("long selector: %d", r.Code)
	}
}

func TestTimeZoneAndBarringOptionsReachTheEngine(t *testing.T) {
	cfg := testConfig()
	cfg.Engine.TimeZone = "Europe/Berlin"
	cfg.Engine.UnknownBarringMatch = true
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	ec := cfg.EngineConfig()
	if ec.Location == nil || ec.Location.String() != "Europe/Berlin" || !ec.UnknownBarringMatches {
		t.Fatalf("%+v", ec)
	}
	cfg.Engine.TimeZone = "Mars/Olympus"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "time_zone") {
		t.Errorf("a bad zone: %v", err)
	}
	if loc := testConfig().EngineConfig().Location; loc == nil || loc.String() != "UTC" {
		t.Errorf("default zone %v", loc)
	}
}

// An already-stored barring rule with an unsupported condition is skipped
// by default and counts as matching when the site says so.
func TestStoredUnsupportedBarringRuleFollowsTheSiteOption(t *testing.T) {
	for _, on := range []bool{false, true} {
		cfg := testConfig()
		cfg.Ut.StoreUnsupported = true
		cfg.Engine.UnknownBarringMatch = on
		s, _ := newTestServer(t, cfg)
		bind(t, s, ueIP, "sip:+"+msisdn+"@"+domain)
		doc := "/simservs.ngn.etsi.org/users/" + xui("sip:+"+msisdn+"@"+domain) + "/simservs.xml"
		bar := `<cp:rule xmlns:cp="urn:ietf:params:xml:ns:common-policy" xmlns="http://uri.etsi.org/ngn/params/xml/simservs/xcap" id="call-barring-all-incoming"><cp:conditions><cp:sphere value="work"/></cp:conditions><cp:actions><allow>false</allow></cp:actions></cp:rule>`
		sel := "/~~/simservs/incoming-communication-barring/cp:ruleset/cp:rule%5B@id=%22call-barring-all-incoming%22%5D?xmlns(cp=urn:ietf:params:xml:ns:common-policy)"
		if r := do(t, s.Ut(), "PUT", doc+sel, ueIP, bar); r.Code != 200 {
			t.Fatalf("PUT: %d %s", r.Code, r.Body)
		}
		q := url.Values{"case": {"term"}, "reg": {"reg"}, "served": {"sip:+" + msisdn + "@" + domain}, "ruri": {"sip:+" + msisdn + "@" + domain},
			"pai": {"<sip:+15550000001@" + domain + ">"}, "cid": {"abc"}}
		d := do(t, s.Control(), "GET", "/v1/decide?"+q.Encode(), "127.0.0.1", "")
		var dec engine.Decision
		if err := json.Unmarshal(d.Body.Bytes(), &dec); err != nil {
			t.Fatal(err)
		}
		if got := dec.Action == "reject"; got != on {
			t.Errorf("unknown_barring_match=%v: %+v", on, dec)
		}
	}
}
