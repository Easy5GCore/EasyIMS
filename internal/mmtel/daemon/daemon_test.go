package daemon

import (
	"context"
	"crypto/md5" //nolint:gosec
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/engine"
	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
	"github.com/paulmataruso/easyims/internal/mmtel/store"
)

type memBackend struct {
	mu       sync.Mutex
	recs     map[string]store.Record
	bindings map[string][]store.Binding
	puts     []store.Change
}

func newMem() *memBackend {
	return &memBackend{recs: map[string]store.Record{}, bindings: map[string][]store.Binding{}}
}

func (m *memBackend) Find(_ context.Context, id string) (store.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := store.Key(id)
	if r, ok := m.recs[k]; ok {
		return r, nil
	}
	for _, r := range m.recs {
		if r.MSISDN != "" && r.MSISDN == k {
			return r, nil
		}
	}
	return store.Record{}, store.ErrNotFound
}

func (m *memBackend) Get(_ context.Context, imsi string) (store.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.recs[imsi]; ok {
		return r, nil
	}
	return store.Record{}, store.ErrNotFound
}

func (m *memBackend) Put(_ context.Context, c store.Change) (store.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, exists := m.recs[c.IMSI]
	if (c.Expect == 0 && exists) || (c.Expect != 0 && (!exists || cur.Version != c.Expect)) {
		return store.Record{}, store.ErrConflict
	}
	r := cur
	r.IMSI, r.Doc, r.ETag, r.Version, r.DND = c.IMSI, c.Doc, store.ETag(c.Doc), c.Expect+1, c.DND
	if c.MSISDN != "" {
		r.MSISDN = c.MSISDN
	}
	m.recs[c.IMSI] = r
	m.puts = append(m.puts, c)
	return r, nil
}

func (m *memBackend) TouchUt(context.Context, string, string, string) error { return nil }
func (m *memBackend) Ping(context.Context) error                            { return nil }

func (m *memBackend) PutBinding(_ context.Context, addr, impu, imsi string, exp time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keep []store.Binding
	for _, b := range m.bindings[addr] {
		if b.IMPU != impu {
			keep = append(keep, b)
		}
	}
	if exp > 0 {
		keep = append(keep, store.Binding{Addr: addr, IMPU: impu, IMSI: imsi, Expires: time.Now().Add(exp)})
	}
	m.bindings[addr] = keep
	return nil
}

func (m *memBackend) Bindings(_ context.Context, addr string) ([]store.Binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]store.Binding(nil), m.bindings[addr]...), nil
}

func (m *memBackend) SweepBindings(context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, bs := range m.bindings {
		n += len(bs)
	}
	return n, nil
}

func (m *memBackend) All(_ context.Context, fn func(store.Record) error) error {
	m.mu.Lock()
	recs := make([]store.Record, 0, len(m.recs))
	for _, r := range m.recs {
		recs = append(recs, r)
	}
	m.mu.Unlock()
	for _, r := range recs {
		if err := fn(r); err != nil {
			return err
		}
	}
	return nil
}

type memDir map[string][2]string

func (d memDir) Lookup(_ context.Context, key string) (string, string, bool, error) {
	v, ok := d[key]
	return v[0], v[1], ok, nil
}

const (
	imsi   = "001010000000001"
	msisdn = "15551230001"
	domain = "ims.mnc001.mcc001.3gppnetwork.org"
	ueIP   = "10.45.0.2"
)

func testConfig() Config {
	var c Config
	c.Domain = domain
	c.Database.Password = "x"
	c.Ut.Enabled = true
	c.Ut.Listen = []string{"127.0.0.1:8080"}
	c.Ut.Auth = []string{"ims", "digest"}
	c.Ut.Lenient = true
	c.Ut.AutoCreate = true
	c.Engine.CountryCode = "1"
	c.Engine.IntlPrefix = "011"
	c.Provision.OIP, c.Provision.TIP, c.Provision.CW = true, true, true
	c.defaults()
	if err := c.Validate(); err != nil {
		panic(err)
	}
	return c
}

func newTestServer(t *testing.T, cfg Config) (*Server, *memBackend) {
	t.Helper()
	be := newMem()
	be.recs[imsi] = store.Record{IMSI: imsi, MSISDN: msisdn, Version: 1}
	doc := ProvisionedDocument(cfg.ProvisionOf())
	r := be.recs[imsi]
	r.Doc, r.ETag = doc, store.ETag(doc)
	be.recs[imsi] = r
	return New(cfg, be, memDir{"15551230002": {"001010000000002", "15551230002"}}, nil), be
}

func do(t *testing.T, h http.Handler, method, target, from string, body string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.RemoteAddr = from + ":40000"
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func xui(form string) string { return url.PathEscape(form) }

func docPath(id string) string {
	return "/simservs.ngn.etsi.org/users/" + xui(id) + "/simservs.xml"
}

func bind(t *testing.T, s *Server, addr, impu string) {
	t.Helper()
	body := "REGISTER sip:" + domain + " SIP/2.0\r\nContact: <sip:" + imsi + "@" + addr + ":5060>;expires=600\r\nExpires: 600\r\n\r\n"
	r := do(t, s.Control(), "POST", "/v1/register?impu="+url.QueryEscape(impu)+"&expires=3600", "127.0.0.1", body)
	if r.Code != 200 {
		t.Fatalf("register: %d %s", r.Code, r.Body)
	}
}

func TestTrimToAUID(t *testing.T) {
	for in, want := range map[string]string{
		"/simservs.ngn.etsi.org/users/x/simservs.xml":                   "/simservs.ngn.etsi.org/users/x/simservs.xml",
		"/XCAP.3gpp.org/simservs.ngn.etsi.org/users/x/simservs.xml":     "/simservs.ngn.etsi.org/users/x/simservs.xml",
		"/a/b/Simservs.ngn.etsi.org/users/x/simservs.xml/~~/simservs/a": "/simservs.ngn.etsi.org/users/x/simservs.xml/~~/simservs/a",
		"/xcap-root/xcap-caps/global/index":                             "/xcap-caps/global/index",
		"/other/users/x/doc/~~/simservs.ngn.etsi.org":                   "/other/users/x/doc/~~/simservs.ngn.etsi.org",
	} {
		if got := trimToAUID(in); got != want {
			t.Errorf("trimToAUID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseEmbeddedRegister(t *testing.T) {
	cases := []struct {
		body string
		addr string
		exp  int
		ok   bool
	}{
		{"REGISTER sip:x SIP/2.0\r\nContact: <sip:u@10.45.0.2:5060;transport=udp>;expires=600\r\n\r\n", "10.45.0.2", 600, true},
		{"REGISTER sip:x SIP/2.0\r\nExpires: 0\r\nm: <sip:u@[2001:db8::5]:5060>\r\n\r\n", "2001:db8::5", 0, true},
		{"REGISTER sip:x SIP/2.0\r\nContact: sip:u@10.0.0.9\r\n\r\n", "10.0.0.9", 3600, true},
		{"REGISTER sip:x SIP/2.0\r\nContact: *\r\n\r\n", "", 0, false},
		{"INVITE sip:x SIP/2.0\r\nContact: <sip:u@10.0.0.9>\r\n\r\n", "", 0, false},
		{"REGISTER sip:x SIP/2.0\r\nContact: <sip:u@ue.example>\r\n\r\n", "", 0, false},
	}
	for _, c := range cases {
		a, e, ok := ParseEmbeddedRegister([]byte(c.body))
		if ok != c.ok || (ok && (a.String() != c.addr || e != c.exp)) {
			t.Errorf("%q: got %v %d %v", c.body, a, e, ok)
		}
	}
}

func TestUtAuthByRegisteredAddress(t *testing.T) {
	s, _ := newTestServer(t, testConfig())
	h := s.Ut()
	if r := do(t, h, "GET", docPath("sip:+"+msisdn+"@"+domain), ueIP, ""); r.Code != 403 {
		t.Fatalf("unbound address: %d, want 403", r.Code)
	}
	bind(t, s, ueIP, "sip:"+imsi+"@"+domain)
	for _, id := range []string{"sip:+" + msisdn + "@" + domain, "tel:+" + msisdn, "sip:" + imsi + "@" + domain} {
		r := do(t, h, "GET", docPath(id), ueIP, "")
		if r.Code != 200 || r.Header().Get("Content-Type") != simservs.MIME || r.Header().Get("ETag") == "" {
			t.Fatalf("GET %s: %d %v", id, r.Code, r.Header())
		}
		if !strings.Contains(r.Body.String(), "communication-diversion") {
			t.Fatalf("body: %s", r.Body)
		}
	}
	// Another phone may not read it.
	if r := do(t, h, "GET", docPath("tel:+"+msisdn), "10.45.0.3", ""); r.Code != 403 {
		t.Fatalf("other address: %d", r.Code)
	}
	// De-registration removes the binding.
	body := "REGISTER sip:" + domain + " SIP/2.0\r\nContact: <sip:" + imsi + "@" + ueIP + ":5060>;expires=0\r\n\r\n"
	do(t, s.Control(), "POST", "/v1/register?impu="+url.QueryEscape("sip:"+imsi+"@"+domain), "127.0.0.1", body)
	if r := do(t, h, "GET", docPath("tel:+"+msisdn), ueIP, ""); r.Code != 403 {
		t.Fatalf("after de-registration: %d", r.Code)
	}
}

func TestUtUnknownAndAutoCreate(t *testing.T) {
	s, be := newTestServer(t, testConfig())
	h := s.Ut()
	if r := do(t, h, "GET", docPath("tel:+15559999999"), ueIP, ""); r.Code != 404 {
		t.Fatalf("unknown: %d", r.Code)
	}
	// Known to the HSS, no document yet: provisioned on first use.
	s.cfg.Ut.Auth = []string{"subnet"}
	s.subnets = []netip.Prefix{netip.MustParsePrefix("10.45.0.0/16")}
	r := do(t, h, "GET", docPath("sip:+15551230002@"+domain), ueIP, "")
	if r.Code != 200 {
		t.Fatalf("auto-create: %d %s", r.Code, r.Body)
	}
	if _, ok := be.recs["001010000000002"]; !ok {
		t.Fatal("no document was created")
	}
	// Outside the trusted pool: refused.
	if r := do(t, h, "GET", docPath("sip:+15551230002@"+domain), "192.0.2.1", ""); r.Code != 403 {
		t.Fatalf("outside pool: %d", r.Code)
	}
	// The intended identity must be the XUI's subscriber.
	if r := do(t, h, "GET", docPath("sip:+15551230002@"+domain), ueIP, "", "X-3GPP-Intended-Identity", `"tel:+`+msisdn+`"`); r.Code != 403 {
		t.Fatalf("foreign intended identity: %d", r.Code)
	}
}

func TestUtRequestFormsPhonesSend(t *testing.T) {
	s, _ := newTestServer(t, testConfig())
	h := s.Ut()
	bind(t, s, ueIP, "sip:+"+msisdn+"@"+domain)
	id := xui("sip:+" + msisdn + "@" + domain)
	cases := []struct{ name, path, ctype, want string }{
		{"samsung rule", "/simservs.ngn.etsi.org/users/" + id + "/simservs.xml/~~/simservs/communication-diversion/cp:ruleset/cp:rule%5B@id=%22call-diversion-unconditional%22%5D?xmlns(cp=urn:ietf:params:xml:ns:common-policy)",
			"application/xcap-el+xml", `id="call-diversion-unconditional"`},
		{"samsung ss prefix", "/simservs.ngn.etsi.org/users/" + id + "/simservs.xml/~~/simservs/ss:communication-diversion/ss:NoReplyTimer?xmlns(ss=http://uri.etsi.org/ngn/params/xml/simservs/xcap)",
			"application/xcap-el+xml", "NoReplyTimer"},
		{"mediatek prefix", "/XCAP.3gpp.org/simservs.ngn.etsi.org/users/" + id + "/simservs.xml/~~/simservs/communication-waiting",
			"application/xcap-el+xml", "communication-waiting"},
		{"samsung tip without simservs step", "/simservs.ngn.etsi.org/users/" + id + "/simservs.xml/~~/terminating-identity-presentation",
			"application/xcap-el+xml", "terminating-identity-presentation"},
		{"sentinel attribute", "/simservs.ngn.etsi.org/users/" + id + "/simservs/~~/originating-identity-presentation/@active",
			"application/xcap-att+xml", "true"},
		{"unprefixed cp step (lenient)", "/simservs.ngn.etsi.org/users/" + id + "/simservs.xml/~~/simservs/incoming-communication-barring/ruleset",
			"application/xcap-el+xml", "anonymous-call-rejection"},
	}
	for _, c := range cases {
		r := do(t, h, "GET", c.path, ueIP, "")
		if r.Code != 200 || r.Header().Get("Content-Type") != c.ctype || !strings.Contains(r.Body.String(), c.want) {
			t.Errorf("%s: %d %s %q", c.name, r.Code, r.Header().Get("Content-Type"), r.Body)
		}
	}
	if r := do(t, h, "GET", "/xcap-caps/global/index", ueIP, ""); r.Code != 200 || !strings.Contains(r.Body.String(), simservs.AUID) {
		t.Errorf("caps: %d %s", r.Code, r.Body)
	}
	if r := do(t, h, "GET", "/simservs.ngn.etsi.org/users/"+id+"/simservs.xml/~~/simservs/no-such-service", ueIP, ""); r.Code != 404 {
		t.Errorf("missing node: %d", r.Code)
	}
}

const cfuRule = `<cp:rule xmlns:cp="urn:ietf:params:xml:ns:common-policy" xmlns="http://uri.etsi.org/ngn/params/xml/simservs/xcap" id="call-diversion-unconditional"><cp:conditions/><cp:actions><forward-to><target>tel:+15557654321</target><notify-caller>true</notify-caller></forward-to></cp:actions></cp:rule>`

func TestUtWriteAndDecide(t *testing.T) {
	s, be := newTestServer(t, testConfig())
	h := s.Ut()
	bind(t, s, ueIP, "sip:+"+msisdn+"@"+domain)
	base := "/simservs.ngn.etsi.org/users/" + xui("sip:+"+msisdn+"@"+domain) + "/simservs.xml/~~/simservs/communication-diversion"
	rule := base + "/cp:ruleset/cp:rule%5B@id=%22call-diversion-unconditional%22%5D?xmlns(cp=urn:ietf:params:xml:ns:common-policy)"

	g := do(t, h, "GET", rule, ueIP, "")
	etag := g.Header().Get("ETag")
	// A stale ETag is refused.
	if r := do(t, h, "PUT", rule, ueIP, cfuRule, "If-Match", `"0000"`, "Content-Type", "application/xcap-el+xml"); r.Code != 412 {
		t.Fatalf("stale If-Match: %d", r.Code)
	}
	r := do(t, h, "PUT", rule, ueIP, cfuRule, "If-Match", etag, "Content-Type", "application/xcap-el+xml")
	if r.Code != 200 || r.Header().Get("ETag") == etag {
		t.Fatalf("PUT rule: %d %s", r.Code, r.Body)
	}
	if last := be.puts[len(be.puts)-1]; last.Source != store.SourceUt || !strings.Contains(last.Summary, "call-diversion-unconditional") {
		t.Fatalf("history entry: %s %s", last.Source, last.Summary)
	}
	// The service switch is an attribute.
	for _, v := range []string{"false", "true"} {
		if r := do(t, h, "PUT", base+"/@active", ueIP, v, "Content-Type", "application/xcap-att+xml"); r.Code != 200 {
			t.Fatalf("PUT @active=%s: %d %s", v, r.Code, r.Body)
		}
		if last := be.puts[len(be.puts)-1]; !strings.Contains(last.Summary, "@active") {
			t.Fatalf("history entry: %s", last.Summary)
		}
	}
	// The TAS now diverts.
	q := url.Values{"case": {"term"}, "reg": {"reg"}, "served": {"sip:+" + msisdn + "@" + domain}, "ruri": {"sip:+" + msisdn + "@" + domain},
		"pai": {"<sip:+15550000001@" + domain + ">"}, "cid": {"abc"}}
	d := do(t, s.Control(), "GET", "/v1/decide?"+q.Encode(), "127.0.0.1", "")
	var dec engine.Decision
	if err := json.Unmarshal(d.Body.Bytes(), &dec); err != nil || dec.Action != "divert" || dec.Service != "CFU" || !strings.Contains(dec.Target, "15557654321") {
		t.Fatalf("decide: %s (%v)", d.Body, err)
	}
	// Adding a service the operator did not provision is refused.
	add := "/simservs.ngn.etsi.org/users/" + xui("sip:+"+msisdn+"@"+domain) + "/simservs.xml/~~/simservs/foo"
	if r := do(t, h, "PUT", add, ueIP, `<foo xmlns="http://uri.etsi.org/ngn/params/xml/simservs/xcap"/>`); r.Code != 409 || !strings.Contains(r.Body.String(), "xcap-error") {
		t.Fatalf("add service: %d %s", r.Code, r.Body)
	}
	// Forwarding to an emergency number is refused.
	bad := strings.Replace(cfuRule, "tel:+15557654321", "tel:911", 1)
	s.cfg.Engine.Forbidden = []string{"911"}
	if r := do(t, h, "PUT", rule, ueIP, bad); r.Code != 409 {
		t.Fatalf("forward to 911: %d %s", r.Code, r.Body)
	}
	// The whole document cannot be deleted.
	if r := do(t, h, "DELETE", docPath("tel:+"+msisdn), ueIP, ""); r.Code != 405 {
		t.Fatalf("DELETE document: %d", r.Code)
	}
	// Writing the same value again changes nothing.
	n := len(be.puts)
	do(t, h, "PUT", base+"/@active", ueIP, "true")
	if len(be.puts) != n {
		t.Fatal("an unchanged document was stored")
	}
}

func TestUtDigest(t *testing.T) {
	cfg := testConfig()
	cfg.Ut.Auth = []string{"digest"}
	s, be := newTestServer(t, cfg)
	h := s.Ut()
	path := docPath("tel:+" + msisdn)
	// No password set: 403, not a challenge the phone cannot answer.
	if r := do(t, h, "GET", path, ueIP, ""); r.Code != 403 {
		t.Fatalf("no password: %d", r.Code)
	}
	r0 := be.recs[imsi]
	be.recs[imsi] = r0.WithHA1(store.HA1Set(cfg.Ut.Realm, "s3cret", msisdn, imsi))
	r := do(t, h, "GET", path, ueIP, "")
	ch := r.Header().Get("WWW-Authenticate")
	if r.Code != 401 || !strings.HasPrefix(ch, "Digest ") {
		t.Fatalf("challenge: %d %q", r.Code, ch)
	}
	p := parseDigest(ch[7:])
	md := func(s string) string { h := md5.Sum([]byte(s)); return hex.EncodeToString(h[:]) } //nolint:gosec
	resp := func(pass, nonce string) string {
		ha1 := md(msisdn + ":" + cfg.Ut.Realm + ":" + pass)
		return md(ha1 + ":" + nonce + ":00000001:abcd:auth:" + md("GET:"+path))
	}
	auth := func(pass, nonce string) string {
		return fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", qop=auth, nc=00000001, cnonce="abcd", response="%s", algorithm=MD5`,
			msisdn, cfg.Ut.Realm, nonce, path, resp(pass, nonce))
	}
	if r := do(t, h, "GET", path, ueIP, "", "Authorization", auth("s3cret", p["nonce"])); r.Code != 200 {
		t.Fatalf("good credentials: %d", r.Code)
	}
	if r := do(t, h, "GET", path, ueIP, "", "Authorization", auth("wrong", p["nonce"])); r.Code != 401 {
		t.Fatalf("bad credentials: %d", r.Code)
	}
	// A nonce is bound to the client address.
	if r := do(t, h, "GET", path, "10.45.0.9", "", "Authorization", auth("s3cret", p["nonce"])); r.Code != 401 {
		t.Fatalf("nonce from another address: %d", r.Code)
	}
	// An old nonce with the right password gets stale=true.
	s.now = func() time.Time { return time.Now().Add(10 * time.Minute) }
	r = do(t, h, "GET", path, ueIP, "", "Authorization", auth("s3cret", p["nonce"]))
	if r.Code != 401 || !strings.Contains(r.Header().Get("WWW-Authenticate"), "stale=true") {
		t.Fatalf("stale nonce: %d %q", r.Code, r.Header().Get("WWW-Authenticate"))
	}
}

func TestRateLimit(t *testing.T) {
	cfg := testConfig()
	cfg.Ut.RateLimit = 3
	s, _ := newTestServer(t, cfg)
	var last int
	for i := 0; i < 4; i++ {
		last = do(t, s.Ut(), "GET", docPath("tel:+"+msisdn), ueIP, "").Code
	}
	if last != 429 {
		t.Fatalf("fourth request: %d", last)
	}
}

func TestMetricsAndHealth(t *testing.T) {
	s, _ := newTestServer(t, testConfig())
	do(t, s.Ut(), "GET", docPath("tel:+"+msisdn), ueIP, "")
	if err := s.refreshStats(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := do(t, s.Control(), "GET", "/metrics", "127.0.0.1", "")
	body, _ := io.ReadAll(r.Body)
	for _, want := range []string{
		`easyims_mmtel_ut_requests_total{method="GET",code="403"} 1`,
		"easyims_mmtel_documents 1",
		`easyims_mmtel_services_active{service="cfu"} 0`,
		"easyims_mmtel_up 1",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("metrics lack %q:\n%s", want, body)
		}
	}
	if r := do(t, s.Control(), "GET", "/healthz", "127.0.0.1", ""); r.Code != 200 {
		t.Fatalf("healthz: %d", r.Code)
	}
	var st MMTelStatus
	r = do(t, s.Control(), "GET", "/v1/status", "127.0.0.1", "")
	if err := json.NewDecoder(r.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if st.Database != "ok" || st.Documents != 1 || st.UtReqs != 1 || st.UtDenied != 1 {
		t.Fatalf("status: %+v", st)
	}
}

func TestConfigValidate(t *testing.T) {
	c := testConfig()
	c.Control = "0.0.0.0:8095"
	c.Ut.Listen = []string{"0.0.0.0:80"}
	c.Ut.Auth = []string{"gba"}
	c.Engine.Conference = true
	err := c.Validate()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"loopback", "explicit address", "unknown auth method", "focus_host"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}

	// The conference focus.
	c = testConfig()
	c.Conference = Conference{Enabled: true, ARI: "http://192.0.2.1:8088", Events: "0.0.0.0:5062", App: "a,b", MaxParticipants: 40}
	err = c.Validate()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"engine.conference", "ari must be on a loopback address", "ari_user and ari_password",
		"events must be a loopback", "without commas", "max_participants"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
	c = testConfig()
	c.Engine.Conference, c.Engine.FocusHost = true, "conf.example.org"
	c.Conference = Conference{Enabled: true, ARI: "http://127.0.0.1:8089", ARIUser: "u", ARIPassword: "p", Events: "127.0.1.27:5062",
		App: "easyims-conf", Endpoint: "tas", MaxParticipants: 6}
	if err := c.Validate(); err != nil {
		t.Errorf("valid conference config refused: %v", err)
	}
}
