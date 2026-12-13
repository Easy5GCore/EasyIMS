package chfgw

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dia "github.com/paulmataruso/easyims/internal/diameter"
)

func clientConfig(roots ...string) *Config {
	c := testConfig()
	c.CHF.APIRoots = roots
	c.CHF.Timeout = Duration(500 * time.Millisecond)
	c.CHF.TotalBudget = Duration(1500 * time.Millisecond)
	return c
}

func newTestClient(t *testing.T, cfg *Config) *chfClient {
	t.Helper()
	c, err := newCHFClient(cfg, quietLogger(), newMetrics())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func createBody(t *testing.T) []byte {
	t.Helper()
	cr := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCInitial, rsuTime: u32p(30)}))
	sub, _ := pickSubscriber(cr.Subscriptions)
	return mustJSON(buildChargingRequest(testConfig(), cr, sub, requestOptions{Seq: 1, Now: time.Now()}))
}

func budget(c *Config) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), c.CHF.TotalBudget.D())
}

func TestCreateFailsOverToBackup(t *testing.T) {
	primary, backup := newFakeCHF(), newFakeCHF()
	primary.status = http.StatusServiceUnavailable
	ps, bs := newSBIServer(primary), newSBIServer(backup)
	defer ps.Close()
	defer bs.Close()
	cfg := clientConfig(ps.URL, bs.URL)
	c := newTestClient(t, cfg)
	ctx, cancel := budget(cfg)
	defer cancel()
	res := c.create(ctx, createBody(t))
	if res.Status != http.StatusCreated || res.APIRoot != bs.URL || res.Failovers != 1 {
		t.Fatalf("got %d from %s after %d failovers", res.Status, res.APIRoot, res.Failovers)
	}
	if !strings.HasPrefix(res.Location, bs.URL+"/nchf-convergedcharging/v3/chargingdata/ref") {
		t.Fatalf("relative Location not resolved: %q", res.Location)
	}
	states := map[string]rootState{}
	for _, s := range c.rootStates() {
		states[s.URI] = s
	}
	if states[ps.URL].Up || !states[bs.URL].Up || states[ps.URL].LastErr == "" {
		t.Fatalf("root states wrong: %+v", states)
	}
	if c.m.value("easyims_chfgw_failovers_total", "operation", "create") != 1 ||
		c.m.value("easyims_chfgw_nchf_requests_total", "operation", "create", "api_root", ps.URL, "outcome", "503") != 1 {
		t.Fatal("metrics not counted")
	}
}

func TestCreateTimeoutThenBackupWithinBudget(t *testing.T) {
	primary, backup := newFakeCHF(), newFakeCHF()
	primary.delay = 3 * time.Second
	ps, bs := newSBIServer(primary), newSBIServer(backup)
	defer ps.Close()
	defer bs.Close()
	cfg := clientConfig(ps.URL, bs.URL)
	c := newTestClient(t, cfg)
	ctx, cancel := budget(cfg)
	defer cancel()
	start := time.Now()
	res := c.create(ctx, createBody(t))
	if res.Status != http.StatusCreated || res.APIRoot != bs.URL {
		t.Fatalf("got %d from %s (%v)", res.Status, res.APIRoot, res.Err)
	}
	if d := time.Since(start); d > cfg.CHF.TotalBudget.D() {
		t.Fatalf("took %s, beyond the budget", d)
	}
	if c.m.value("easyims_chfgw_nchf_requests_total", "operation", "create", "api_root", ps.URL, "outcome", "timeout") != 1 {
		t.Fatal("timeout outcome not counted")
	}
}

func TestBothSlowAnswersUnreachableWithinBudget(t *testing.T) {
	primary, backup := newFakeCHF(), newFakeCHF()
	primary.delay, backup.delay = 3*time.Second, 3*time.Second
	ps, bs := newSBIServer(primary), newSBIServer(backup)
	defer ps.Close()
	defer bs.Close()
	cfg := clientConfig(ps.URL, bs.URL)
	cfg.CHF.Timeout = Duration(400 * time.Millisecond)
	cfg.CHF.TotalBudget = Duration(600 * time.Millisecond)
	c := newTestClient(t, cfg)
	ctx, cancel := budget(cfg)
	defer cancel()
	start := time.Now()
	res := c.create(ctx, createBody(t))
	elapsed := time.Since(start)
	if res.Status != 0 || res.Err == nil {
		t.Fatalf("got %d, want no answer", res.Status)
	}
	if elapsed < 550*time.Millisecond || elapsed > 900*time.Millisecond {
		t.Fatalf("took %s; the budget is 600ms", elapsed)
	}
	cr := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCInitial, rsuTime: u32p(30)}))
	if a := mapResult(cr, res); a.ResultCode != dia.ResultUnableToDeliver {
		t.Fatalf("result %d, want 3002", a.ResultCode)
	}
}

func TestBusyBackupAnswers3004(t *testing.T) {
	primary, backup := newFakeCHF(), newFakeCHF()
	primary.status, backup.status = http.StatusInternalServerError, http.StatusTooManyRequests
	ps, bs := newSBIServer(primary), newSBIServer(backup)
	defer ps.Close()
	defer bs.Close()
	cfg := clientConfig(ps.URL, bs.URL)
	c := newTestClient(t, cfg)
	ctx, cancel := budget(cfg)
	defer cancel()
	res := c.create(ctx, createBody(t))
	cr := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCInitial, rsuTime: u32p(30)}))
	if a := mapResult(cr, res); a.ResultCode != dia.ResultTooBusy {
		t.Fatalf("result %d, want 3004", a.ResultCode)
	}
}

func TestRefusalIsNotFailedOver(t *testing.T) {
	primary, backup := newFakeCHF(), newFakeCHF()
	primary.refuse["msisdn-15551234567"] = "QUOTA_LIMIT_REACHED"
	ps, bs := newSBIServer(primary), newSBIServer(backup)
	defer ps.Close()
	defer bs.Close()
	cfg := clientConfig(ps.URL, bs.URL)
	c := newTestClient(t, cfg)
	ctx, cancel := budget(cfg)
	defer cancel()
	res := c.create(ctx, createBody(t))
	if res.Status != http.StatusForbidden || backup.count("chargingdata") != 0 {
		t.Fatalf("a definite refusal must not go to the backup (status %d, backup %d)", res.Status, backup.count("chargingdata"))
	}
}

func TestSessionStaysOnCreatingCHF(t *testing.T) {
	primary, backup := newFakeCHF(), newFakeCHF()
	primary.status = http.StatusServiceUnavailable
	ps, bs := newSBIServer(primary), newSBIServer(backup)
	defer ps.Close()
	defer bs.Close()
	cfg := clientConfig(ps.URL, bs.URL)
	c := newTestClient(t, cfg)
	ctx, cancel := budget(cfg)
	defer cancel()
	res := c.create(ctx, createBody(t))
	if res.APIRoot != bs.URL {
		t.Fatalf("created on %s", res.APIRoot)
	}
	primary.set(func(f *fakeCHF) { f.status = 0 }) // the primary is back
	s := &session{apiRoot: res.APIRoot, rootSource: "static", resourceURI: res.Location}
	upd := c.session(ctx, "update", s, []byte(`{}`))
	if upd.Status != http.StatusOK || backup.count("/update") != 1 || primary.count("/update") != 0 {
		t.Fatalf("update went to the wrong CHF (status %d)", upd.Status)
	}

	// The creating CHF disappears: without FAILOVER_SUPPORTED nothing else
	// is tried, and the answer is "unreachable".
	bs.Close()
	upd = c.session(ctx, "update", s, []byte(`{}`))
	if upd.Status != 0 || primary.count("/update") != 0 {
		t.Fatalf("got %d; primary updates %d", upd.Status, primary.count("/update"))
	}
	cr := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCUpdate, num: 1, rsuTime: u32p(30)}))
	if a := mapResult(cr, upd); a.ResultCode != dia.ResultUnableToDeliver {
		t.Fatalf("result %d, want 3002", a.ResultCode)
	}
}

func TestSessionFailoverSupported(t *testing.T) {
	primary, backup := newFakeCHF(), newFakeCHF()
	primary.failover, backup.anyRef = true, true
	ps, bs := newSBIServer(primary), newSBIServer(backup)
	defer bs.Close()
	cfg := clientConfig(ps.URL, bs.URL)
	c := newTestClient(t, cfg)
	ctx, cancel := budget(cfg)
	defer cancel()
	res := c.create(ctx, createBody(t))
	cr := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCInitial, rsuTime: u32p(30)}))
	a := mapResult(cr, res)
	if !a.Failover {
		t.Fatal("FAILOVER_SUPPORTED not seen")
	}
	s := &session{apiRoot: res.APIRoot, rootSource: "static", resourceURI: res.Location, failover: true}
	ps.Close()
	upd := c.session(ctx, "update", s, []byte(`{}`))
	if upd.Status != http.StatusOK || upd.APIRoot != bs.URL {
		t.Fatalf("got %d from %s", upd.Status, upd.APIRoot)
	}
	if got := backup.last().Path; got != "/nchf-convergedcharging/v3/chargingdata/ref1/update" {
		t.Fatalf("backup got %s, want the same resource", got)
	}
	if s.apiRoot != bs.URL || !strings.HasPrefix(s.resourceURI, bs.URL) {
		t.Fatal("the session did not move to the backup")
	}
}

// TestH2CCleartext checks cleartext HTTP/2 is prior knowledge, never an
// HTTP/1.1 Upgrade (SigScale CHF breaks on an Upgrade with a POST): the
// h2c-only server below speaks no HTTP/1.1 at all.
func TestH2CCleartext(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol string
		h1Server bool
		major    int
	}{
		{"default", "", true, 2},
		{"h2c", "h2c", true, 2},
		{"h2c-only server", "", false, 2},
		{"http1", "http1", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeCHF()
			srv := httptest.NewUnstartedServer(f)
			p := new(http.Protocols)
			p.SetHTTP1(tc.h1Server)
			p.SetUnencryptedHTTP2(true)
			srv.Config.Protocols = p
			srv.Config.ErrorLog = log.New(io.Discard, "", 0)
			srv.Start()
			defer srv.Close()
			cfg := clientConfig(srv.URL)
			cfg.CHF.Protocol = tc.protocol
			c := newTestClient(t, cfg)
			ctx, cancel := budget(cfg)
			defer cancel()
			if res := c.create(ctx, createBody(t)); res.Status != http.StatusCreated {
				t.Fatalf("status %d (%v)", res.Status, res.Err)
			}
			s := &session{apiRoot: srv.URL, resourceURI: srv.URL + "/nchf-convergedcharging/v3/chargingdata/ref1"}
			if res := c.session(ctx, "release", s, []byte(`{}`)); res.Status != http.StatusNoContent {
				t.Fatalf("release status %d (%v)", res.Status, res.Err)
			}
			for _, r := range f.all() {
				if r.ProtoMajor != tc.major || r.Upgrade != "" {
					t.Fatalf("%s went as HTTP/%d (Upgrade %q), want HTTP/%d without Upgrade", r.Path, r.ProtoMajor, r.Upgrade, tc.major)
				}
			}
		})
	}
}

func TestTLSPinnedCA(t *testing.T) {
	f := newFakeCHF()
	srv := httptest.NewUnstartedServer(f)
	srv.EnableHTTP2 = true
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "chf-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other-ca.pem")
	writeTestCA(t, other)

	try := func(tls TLS) chfResult {
		cfg := clientConfig(srv.URL)
		cfg.CHF.TLS = tls
		c := newTestClient(t, cfg)
		ctx, cancel := budget(cfg)
		defer cancel()
		return c.create(ctx, createBody(t))
	}
	if res := try(TLS{CAFile: ca}); res.Status != http.StatusCreated {
		t.Fatalf("pinned CA: status %d (%v)", res.Status, res.Err)
	}
	if got := f.last().ProtoMajor; got != 2 {
		t.Fatalf("HTTP/%d over TLS, want HTTP/2", got)
	}
	if res := try(TLS{CAFile: ca, ServerName: "example.com"}); res.Status != http.StatusCreated {
		t.Fatalf("server_name: status %d (%v)", res.Status, res.Err)
	}
	if res := try(TLS{CAFile: ca, ServerName: "chf.wrong.example"}); res.Status != 0 {
		t.Fatalf("a wrong server_name was accepted (%d)", res.Status)
	}
	if res := try(TLS{CAFile: other}); res.Status != 0 || res.Err == nil {
		t.Fatalf("a certificate from another CA was accepted (%d)", res.Status)
	}
	if res := try(TLS{}); res.Status != 0 {
		t.Fatalf("the test certificate was accepted by the system roots (%d)", res.Status)
	}
}

func TestOAuth2TokenFlow(t *testing.T) {
	var mu sync.Mutex
	var fetches int
	var forms []map[string]string
	var basic []string
	tokenSrv := newSBIServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		fetches++
		n := fetches
		form := map[string]string{}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		forms = append(forms, form)
		basic = append(basic, r.Header.Get("Authorization"))
		mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"access_token": []string{"tok-1", "tok-2"}[min(n-1, 1)], "token_type": "Bearer", "expires_in": 3600})
	}))
	defer tokenSrv.Close()
	count := func() int { mu.Lock(); defer mu.Unlock(); return fetches }
	f := newFakeCHF()
	f.token = "tok-1"
	chf := newSBIServer(f)
	defer chf.Close()

	cfg := clientConfig(chf.URL)
	cfg.CHF.OAuth2 = OAuth2{Enabled: true, TokenURL: tokenSrv.URL + "/oauth2/token", ClientID: "chfgw", ClientSecret: "s3cret", Scope: "nchf-convergedcharging"}
	c := newTestClient(t, cfg)
	ctx, cancel := budget(cfg)
	defer cancel()
	for i := 0; i < 2; i++ {
		if res := c.create(ctx, createBody(t)); res.Status != http.StatusCreated {
			t.Fatalf("create %d: status %d (%v)", i, res.Status, res.Err)
		}
	}
	if n := count(); n != 1 {
		t.Fatalf("token fetched %d times, want 1 (cached)", n)
	}
	mu.Lock()
	form0, basic0 := forms[0], basic[0]
	mu.Unlock()
	want := map[string]string{"grant_type": "client_credentials", "nfInstanceId": cfg.NF.InstanceID, "nfType": "SCSCF",
		"targetNfType": "CHF", "scope": "nchf-convergedcharging"}
	for k, v := range want {
		if form0[k] != v {
			t.Errorf("form %s = %q, want %q", k, form0[k], v)
		}
	}
	if basic0 != "Basic "+base64.StdEncoding.EncodeToString([]byte("chfgw:s3cret")) {
		t.Errorf("client credentials not sent with HTTP Basic: %q", basic0)
	}
	if f.last().Auth != "Bearer tok-1" {
		t.Fatalf("CHF saw %q", f.last().Auth)
	}

	// The CHF stops accepting the cached token: one 401, a new token, a retry.
	f.set(func(f *fakeCHF) { f.token = "tok-2" })
	res := c.create(ctx, createBody(t))
	if res.Status != http.StatusCreated || count() != 2 || f.last().Auth != "Bearer tok-2" {
		t.Fatalf("refresh on 401 failed: status %d, fetches %d", res.Status, count())
	}
	until, lastErr := c.tokens.status()
	if until.IsZero() || lastErr != "" {
		t.Fatalf("token status %v %q", until, lastErr)
	}

	// A token that keeps being refused ends as "unreachable" after one retry.
	f.set(func(f *fakeCHF) { f.token = "never" })
	before := len(f.all())
	res = c.create(ctx, createBody(t))
	if res.Status != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", res.Status)
	}
	if n := len(f.all()) - before; n != 2 {
		t.Fatalf("%d attempts on the CHF, want 2 (one refresh)", n)
	}
	cr := mustParseCCR(t, imsCCR(ccrSpec{session: "s1", typ: dia.CCInitial, rsuTime: u32p(30)}))
	if a := mapResult(cr, res); a.ResultCode != dia.ResultUnableToDeliver {
		t.Fatalf("result %d, want 3002", a.ResultCode)
	}
}

func TestOAuth2TokenEndpointDown(t *testing.T) {
	tokenSrv := newSBIServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_client"})
	}))
	defer tokenSrv.Close()
	f := newFakeCHF()
	chf := newSBIServer(f)
	defer chf.Close()
	cfg := clientConfig(chf.URL)
	cfg.CHF.OAuth2 = OAuth2{Enabled: true, TokenURL: tokenSrv.URL, Scope: "nchf-convergedcharging"}
	c := newTestClient(t, cfg)
	ctx, cancel := budget(cfg)
	defer cancel()
	res := c.create(ctx, createBody(t))
	if !res.TokenError || res.Status != 0 || len(f.all()) != 0 {
		t.Fatalf("token failure not reported: %+v", res)
	}
	if _, lastErr := c.tokens.status(); !strings.Contains(lastErr, "invalid_client") {
		t.Fatalf("last error %q", lastErr)
	}
	if c.m.value("easyims_chfgw_oauth_token_fetches_total", "result", "error") == 0 {
		t.Fatal("failed fetch not counted")
	}
}

func TestAPIRootsFromProfiles(t *testing.T) {
	js := `[
	 {"nfInstanceId":"a","nfType":"CHF","nfStatus":"REGISTERED","priority":20,"fqdn":"chf-a.example.org",
	  "nfServices":[{"serviceInstanceId":"1","serviceName":"nchf-convergedcharging","versions":[{"apiVersionInUri":"v3"}],
	    "scheme":"https","nfServiceStatus":"REGISTERED","ipEndPoints":[{"ipv4Address":"192.0.2.20","port":8443}]}]},
	 {"nfInstanceId":"b","nfType":"CHF","nfStatus":"REGISTERED","priority":10,
	  "nfServiceList":{"x":{"serviceInstanceId":"x","serviceName":"nchf-convergedcharging","versions":[{"apiVersionInUri":"v3"}],
	    "scheme":"http","fqdn":"chf-b.example.org","apiPrefix":"/charging","nfServiceStatus":"REGISTERED"}}},
	 {"nfInstanceId":"c","nfType":"CHF","nfStatus":"SUSPENDED","priority":1,"ipv4Addresses":["192.0.2.30"],
	  "nfServices":[{"serviceName":"nchf-convergedcharging","scheme":"http"}]},
	 {"nfInstanceId":"d","nfType":"CHF","nfStatus":"REGISTERED","priority":0,"ipv6Addresses":["2001:db8::40"],
	  "nfServices":[{"serviceName":"nchf-convergedcharging","versions":[{"apiVersionInUri":"v2"}],"scheme":"http"}]},
	 {"nfInstanceId":"e","nfType":"CHF","nfStatus":"REGISTERED","priority":0,"fqdn":"other.example.org",
	  "nfServices":[{"serviceName":"nchf-spendinglimitcontrol","scheme":"http"}]}
	]`
	var profiles []nfProfile
	if err := json.Unmarshal([]byte(js), &profiles); err != nil {
		t.Fatal(err)
	}
	got := apiRootsFromProfiles(profiles, "v3")
	want := []string{"http://chf-b.example.org/charging", "https://192.0.2.20:8443"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := apiRootsFromProfiles(profiles[3:4], "v3"); len(got) != 1 || got[0] != "http://[2001:db8::40]" {
		t.Fatalf("IPv6 fallback: %v", got)
	}
}

func TestNRFDiscovery(t *testing.T) {
	var mu sync.Mutex
	var queries []map[string]string
	fail := false
	chfA := newFakeCHF()
	chfSrv := newSBIServer(chfA)
	defer chfSrv.Close()
	host := strings.TrimPrefix(chfSrv.URL, "http://")
	nrf := newSBIServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		q := map[string]string{"path": r.URL.Path}
		for k := range r.URL.Query() {
			q[k] = r.URL.Query().Get(k)
		}
		queries = append(queries, q)
		f := fail
		mu.Unlock()
		if f {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		ip, port, _ := strings.Cut(host, ":")
		writeJSON(w, http.StatusOK, map[string]any{"validityPeriod": 1, "nfInstances": []any{map[string]any{
			"nfInstanceId": "a", "nfType": "CHF", "nfStatus": "REGISTERED",
			"nfServices": []any{map[string]any{"serviceInstanceId": "1", "serviceName": "nchf-convergedcharging",
				"versions": []any{map[string]any{"apiVersionInUri": "v3"}}, "scheme": "http",
				"ipEndPoints": []any{map[string]any{"ipv4Address": ip, "port": atoi(port)}}}},
		}}})
	}))
	defer nrf.Close()

	static := newFakeCHF()
	staticSrv := newSBIServer(static)
	defer staticSrv.Close()
	cfg := clientConfig(staticSrv.URL)
	cfg.CHF.NRF = NRF{Enabled: true, URI: nrf.URL, RequesterNFType: "SCSCF"}
	c := newTestClient(t, cfg)

	if err := c.disc.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	q := queries[0]
	if q["path"] != "/nnrf-disc/v1/nf-instances" || q["target-nf-type"] != "CHF" || q["requester-nf-type"] != "SCSCF" ||
		q["service-names"] != "nchf-convergedcharging" || q["requester-nf-instance-id"] != cfg.NF.InstanceID {
		t.Fatalf("discovery query %v", q)
	}
	roots := c.apiRoots()
	if len(roots) != 1 || roots[0].URI != chfSrv.URL || roots[0].Source != "nrf" {
		t.Fatalf("roots %v", roots)
	}
	ctx, cancel := budget(cfg)
	defer cancel()
	if res := c.create(ctx, createBody(t)); res.APIRoot != chfSrv.URL || res.Status != http.StatusCreated {
		t.Fatalf("create went to %s (%d)", res.APIRoot, res.Status)
	}
	if last, lastErr := c.disc.status(); last.IsZero() || lastErr != "" {
		t.Fatal("discovery status not recorded")
	}

	// validityPeriod passes and the NRF fails: back to the static list.
	mu.Lock()
	fail = true
	mu.Unlock()
	time.Sleep(1100 * time.Millisecond)
	if err := c.disc.refresh(context.Background()); err == nil {
		t.Fatal("failing NRF reported success")
	}
	roots = c.apiRoots()
	if len(roots) != 1 || roots[0].URI != staticSrv.URL || roots[0].Source != "static" {
		t.Fatalf("no fallback to the static list: %v", roots)
	}
	if _, lastErr := c.disc.status(); !strings.Contains(lastErr, "503") {
		t.Fatalf("last error %q", lastErr)
	}
}

func TestNRFWithoutStaticKeepsStaleResult(t *testing.T) {
	d := &discovery{roots: []string{"http://chf.example.org"}, validUntil: time.Now().Add(-time.Minute)}
	if got := d.current(false); len(got) != 1 {
		t.Fatal("stale CHFs dropped although nothing else is configured")
	}
	if got := d.current(true); got != nil {
		t.Fatal("stale CHFs kept although a static fallback exists")
	}
}

// newSBIServer is an httptest server speaking HTTP/1.1 and h2c (prior
// knowledge), as an SBI server on a cleartext port does.
func newSBIServer(h http.Handler) *httptest.Server {
	srv := httptest.NewUnstartedServer(h)
	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	srv.Config.Protocols = p
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.Start()
	return srv
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}
