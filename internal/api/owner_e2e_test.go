package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/callrecords"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/owner"
	"github.com/paulmataruso/easyims/internal/secrets"
	"github.com/paulmataruso/easyims/internal/tlsutil"
)

// ownerEnv is an EasyIMS API over HTTPS with a real database, the real auth
// and owner services and an administrator's API token. EasyManager is played
// by the real ownerclaim.EasyIMS Claimer (ownerclaim.Client).
type ownerEnv struct {
	t     *testing.T
	ts    *httptest.Server
	db    *sql.DB
	admin string // the administrator's API token
	fp    string // the node's certificate fingerprint
	http  *http.Client
	own   *owner.Service
}

// ownerTestDB opens a fresh, migrated database on the MariaDB named by
// EASYIMS_TEST_DB (user:password@host:port/anything) and drops it afterwards.
func ownerTestDB(t *testing.T) *sql.DB {
	t.Helper()
	spec := os.Getenv("EASYIMS_TEST_DB")
	if spec == "" {
		t.Skip("EASYIMS_TEST_DB not set (user:password@host:port/database)")
	}
	cred, rest, _ := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(cred, ":")
	addr, _, _ := strings.Cut(rest, "/")
	ctx := context.Background()
	admin, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: ""})
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "eims_owner_" + hex.EncodeToString(b)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name+" CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Close()
		_, _ = admin.Exec("DROP DATABASE " + name)
		admin.Close()
	})
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	return d
}

func newOwnerEnv(t *testing.T, tune func(*owner.Options)) *ownerEnv {
	t.Helper()
	d := ownerTestDB(t)
	ctx := context.Background()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	box, err := secrets.New(kek)
	if err != nil {
		t.Fatal(err)
	}
	as := auth.NewService(d, box, appconfig.Auth{SessionTTL: time.Hour, SessionIdle: time.Hour})
	if err := as.SeedBuiltinRoles(ctx); err != nil {
		t.Fatal(err)
	}
	u, err := as.CreateUser(ctx, "admin", "", "correct-horse-battery", []string{"admin"})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := as.CreateAPIToken(ctx, u.ID, "test", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if _, err := tlsutil.EnsureSelfSigned(cert, key, []net.IP{net.IPv4(127, 0, 0, 1)}); err != nil {
		t.Fatal(err)
	}
	store, err := tlsutil.NewStore(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	ci, _ := store.Info()
	log := slog.New(slog.DiscardHandler)
	al := audit.New(d)
	o := owner.Options{DB: d, Box: box, Accounts: as, Audit: al, Version: "test", Log: log,
		Instance: func(context.Context) (string, error) { return "ims-instance-1", nil }}
	if tune != nil {
		tune(&o)
	}
	cr := callrecords.New(d, nil, log)
	osvc := owner.New(o)
	h := New(Deps{DB: d, Auth: as, Audit: al, TLS: store, Owner: osvc, CallRecords: cr, Log: log})
	e := &ownerEnv{t: t, db: d, own: osvc, admin: tok.Token, fp: ci.Fingerprint}
	e.ts = httptest.NewUnstartedServer(h)
	kp, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	e.ts.TLS = &tls.Config{Certificates: []tls.Certificate{kp}}
	e.ts.StartTLS()
	t.Cleanup(e.ts.Close)
	e.http = &http.Client{Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec // test server
	return e
}

// req makes an API request with a bearer token ("" for none) and/or extra
// headers and returns the status, the decoded body and the response.
func (e *ownerEnv) req(method, path, token string, body any, hdr map[string]string) (int, map[string]any, *http.Response) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	if !strings.HasPrefix(path, "/sso") {
		path = "/api/v1" + path
	}
	rq, _ := http.NewRequest(method, e.ts.URL+path, r)
	if body != nil {
		rq.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		rq.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		rq.Header.Set(k, v)
	}
	resp, err := e.http.Do(rq)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]any{}
	}
	out["_raw"] = string(b)
	return resp.StatusCode, out, resp
}

func (e *ownerEnv) call(method, path, token string, body any) (int, map[string]any) {
	st, out, _ := e.req(method, path, token, body, nil)
	return st, out
}

func (e *ownerEnv) port() string {
	_, p, _ := net.SplitHostPort(strings.TrimPrefix(e.ts.URL, "https://"))
	return p
}

func (e *ownerEnv) audits(action string) []map[string]any {
	e.t.Helper()
	rows, err := e.db.Query(`SELECT actor_type, actor_name, result FROM audit_log WHERE action = ? ORDER BY id`, action)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var at, an, res string
		if err := rows.Scan(&at, &an, &res); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, map[string]any{"actor_type": at, "actor_name": an, "result": res})
	}
	return out
}

func wantProblem(t *testing.T, what string, st int, out map[string]any, status int, code string) {
	t.Helper()
	if st != status || out["code"] != code {
		t.Fatalf("%s: got %d %v, want %d %s", what, st, out["_raw"], status, code)
	}
}

// TestOwnerByEasyManagerEndToEnd claims the node with the real ownerclaim
// Claimer and walks the contract: owned writes answer 409 for a normal
// administrator and pass for the owner token and an SSO session; a ticket
// works once; rotate and caller addresses bind the token; release returns
// the node to normal with its configuration intact.
func TestOwnerByEasyManagerEndToEnd(t *testing.T) {
	e := newOwnerEnv(t, nil)
	const settings = "/call-records-settings"
	put := map[string]any{"retention_days": 30}

	// Standalone: every call works, GET /owner says so.
	st, out := e.call("GET", "/owner", e.admin, nil)
	if st != 200 || out["owned"] != false || out["instance_id"] != "ims-instance-1" {
		t.Fatalf("status: %d %v", st, out["_raw"])
	}
	if st, out = e.call("PUT", settings, e.admin, put); st != 200 {
		t.Fatalf("standalone write: %d %v", st, out["_raw"])
	}

	// The code, then the claim by the real Claimer.
	st, out = e.call("POST", "/owner/code", e.admin, map[string]any{"address": "127.0.0.1"})
	if st != 201 || !strings.HasPrefix(out["code"].(string), "eims-owner1:") {
		t.Fatalf("code: %d %v", st, out["_raw"])
	}
	code := out["code"].(string)
	cl, err := ownerclaim.EasyIMS.NewClient(code, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	res, err := cl.Claim(context.Background(),
		ownerclaim.CoreInfo{InstanceID: "mgr-1", Name: "manager-west", Product: "easymanager", Version: "1.0.0"},
		ownerclaim.Owner{InstanceID: "mgr-1", Name: "manager-west", Product: "easymanager", Version: "1.0.0",
			Nodes:           []ownerclaim.OwnerNode{{Name: "a", URL: "https://198.51.100.5", Fingerprint: e.fp}},
			CallerAddresses: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Token, "eims_"+res.TokenPrefix+"_") || res.Account != "easymanager-owner" || res.Node.InstanceID != "ims-instance-1" {
		t.Fatalf("claim result: %+v", res)
	}
	tok := res.Token

	// GET /owner: the record, the areas, the code used; never the token.
	st, out = e.call("GET", "/owner", e.admin, nil)
	o, _ := out["owner"].(map[string]any)
	if st != 200 || out["owned"] != true || o["name"] != "manager-west" || o["product"] != "easymanager" || o["url"] != "" ||
		o["account"] != "easymanager-owner" || len(out["areas"].([]any)) == 0 || strings.Contains(out["_raw"].(string), tok) {
		t.Fatalf("owner: %d %v", st, out["_raw"])
	}

	// A normal administrator's configuration write: 409, the manager's URL
	// (its first node until PUT /owner sets url).
	st, out = e.call("PUT", settings, e.admin, put)
	wantProblem(t, "owned write", st, out, 409, "managed_by_easymanager")
	if out["manager_url"] != "https://198.51.100.5" || out["type"] != "urn:easyims:problem:managed_by_easymanager" || out["detail"] == "" {
		t.Fatalf("problem: %v", out["_raw"])
	}
	// Exempt: local users and passwords are not owned.
	if st, out = e.call("POST", "/users", e.admin, map[string]any{"username": "carol", "password": "correct-horse-battery-2", "roles": []string{"viewer"}}); st != 201 {
		t.Fatalf("exempt write (users): %d %v", st, out["_raw"])
	}
	// The owner token passes.
	if st, out = e.call("PUT", settings, tok, put); st != 200 {
		t.Fatalf("owner token write: %d %v", st, out["_raw"])
	}
	// Owner-only calls refuse the administrator.
	oneNode := []map[string]any{{"name": "a", "url": "https://198.51.100.5", "fingerprint": e.fp}}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/owner/rotate", nil},
		{"POST", "/owner/sso", map[string]any{"user": "u", "role": "admin"}},
		{"PUT", "/owner", map[string]any{"name": "x", "nodes": oneNode, "caller_addresses": []string{}}},
	} {
		st, out = e.call(c.method, c.path, e.admin, c.body)
		if st != 409 || out["code"] != "managed_by_easymanager" {
			t.Fatalf("%s %s by the administrator: %d %v", c.method, c.path, st, out["_raw"])
		}
	}
	// The service account and its tokens can't be changed locally.
	_, out = e.call("GET", "/users", e.admin, nil)
	var svcID float64
	var users []map[string]any
	_ = json.Unmarshal([]byte(out["_raw"].(string)), &users)
	for _, u := range users {
		if u["username"] == "easymanager-owner" {
			svcID = u["id"].(float64)
			if u["service"] != true {
				t.Errorf("the owner account is not flagged service: %v", u)
			}
		}
	}
	if svcID == 0 {
		t.Fatalf("no owner account in %v", users)
	}
	st, out = e.call("DELETE", "/users/"+itoa(svcID), e.admin, nil)
	wantProblem(t, "delete owner account", st, out, 409, "managed_by_easymanager")
	if _, err := e.loginPassword("easymanager-owner", "x"); err == nil {
		t.Error("the service account signed in")
	}

	// PUT /owner with the optional addresses: stored and read back; without them it still works.
	node := []map[string]any{{"name": "a", "url": "https://198.51.100.5", "fingerprint": e.fp}}
	st, out = e.call("PUT", "/owner", tok, map[string]any{"name": "manager-west", "management": "192.0.2.20", "transit": "198.51.100.20", "address": "2001:db8::20",
		"caller_addresses": []string{"127.0.0.1"}, "nodes": node})
	if st != 200 || out["management"] != "192.0.2.20" || out["transit"] != "198.51.100.20" || out["address"] != "2001:db8::20" {
		t.Fatalf("PUT /owner with addresses: %d %v", st, out["_raw"])
	}
	_, out = e.call("GET", "/owner", e.admin, nil)
	if o, _ := out["owner"].(map[string]any); o["management"] != "192.0.2.20" || o["transit"] != "198.51.100.20" || o["address"] != "2001:db8::20" {
		t.Fatalf("addresses read back: %v", out["_raw"])
	}
	if st, out = e.call("PUT", "/owner", tok, map[string]any{"name": "manager-west", "management": "not-an-ip", "caller_addresses": []string{"127.0.0.1"}, "nodes": node}); st != 422 || out["code"] != "owner.invalid" {
		t.Fatalf("bad management: %d %v", st, out["_raw"])
	}
	st, out = e.call("PUT", "/owner", tok, map[string]any{"name": "manager-west", "caller_addresses": []string{"127.0.0.1"}, "nodes": node})
	if _, has := out["management"]; st != 200 || has {
		t.Fatalf("PUT /owner without addresses: %d %v", st, out["_raw"])
	}

	// PUT /owner (owner token): url, nodes, caller addresses.
	st, out = e.call("PUT", "/owner", tok, map[string]any{"name": "manager-west", "product": "easymanager", "version": "1.0.1",
		"url": "https://manager.example.net", "caller_addresses": []string{"127.0.0.1", "192.0.2.0/24"},
		"nodes": []map[string]any{{"name": "a", "url": "https://198.51.100.5", "fingerprint": e.fp}}})
	if st != 200 || out["url"] != "https://manager.example.net" || out["version"] != "1.0.1" {
		t.Fatalf("PUT /owner: %d %v", st, out["_raw"])
	}
	if st, out = e.call("PUT", "/owner", tok, map[string]any{"name": "m", "url": "javascript:alert(1)", "caller_addresses": []string{},
		"nodes": []map[string]any{{"name": "a", "url": "https://198.51.100.5", "fingerprint": e.fp}}}); st != 422 || out["code"] != "owner.invalid" {
		t.Fatalf("bad url: %d %v", st, out["_raw"])
	}
	_, out = e.call("PUT", settings, e.admin, put)
	if out["manager_url"] != "https://manager.example.net" {
		t.Fatalf("manager_url after PUT /owner: %v", out["_raw"])
	}

	// SSO: a ticket opens a via-owner session once.
	for _, bad := range []map[string]any{{"user": "alice", "role": "root", "return_to": "/"}, {"user": "alice", "role": "admin", "return_to": "//evil.example.net/"},
		{"user": "alice", "role": "admin", "return_to": "https://evil.example.net/"}, {"user": "alice", "role": "admin", "return_to": "/\\evil"}} {
		if st, out = e.call("POST", "/owner/sso", tok, bad); st != 422 {
			t.Fatalf("bad sso %v: %d %v", bad, st, out["_raw"])
		}
	}
	st, out = e.call("POST", "/owner/sso", tok, map[string]any{"user": "alice", "display_name": "Alice A", "role": "admin", "return_to": "/ims/site"})
	if st != 201 || !strings.HasPrefix(out["url"].(string), "/sso?ticket=") || out["expires_at"] == nil {
		t.Fatalf("sso: %d %v", st, out["_raw"])
	}
	ticketURL := out["url"].(string)
	st, _, resp := e.req("GET", ticketURL, "", nil, nil)
	if st != 303 || resp.Header.Get("Location") != "/ims/site" {
		t.Fatalf("open ticket: %d %v", st, resp.Header)
	}
	var cookie string
	for _, c := range resp.Cookies() {
		if c.Name == SessionCookie {
			cookie = c.Name + "=" + c.Value
		}
	}
	if cookie == "" {
		t.Fatal("no session cookie")
	}
	st, out, _ = e.req("GET", "/auth/me", "", nil, map[string]string{"Cookie": cookie})
	if st != 200 || out["via_owner"] != true || out["username"] != "alice" || out["display_name"] != "Alice A" {
		t.Fatalf("me: %d %v", st, out["_raw"])
	}
	csrf, _ := out["csrf_token"].(string)
	hdr := map[string]string{"Cookie": cookie, "X-CSRF-Token": csrf}
	// The via-owner session passes the owned-write check; it can't release.
	if st, out, _ = e.req("PUT", settings, "", put, hdr); st != 200 {
		t.Fatalf("sso write: %d %v", st, out["_raw"])
	}
	st, out, _ = e.req("POST", "/owner/release", "", nil, hdr)
	wantProblem(t, "release by sso", st, out, 409, "managed_by_easymanager")
	// A via-owner admin has the whole built-in admin role: users, a full
	// backup, Advanced (raw) config. What it asks for is answered by the
	// feature, never by the ownership (403 / 409).
	st, out, _ = e.req("POST", "/users", "", map[string]any{"username": "erin", "display_name": "Erin", "password": "correct-horse-battery-3", "roles": []string{"viewer"}}, hdr)
	if st != 201 {
		t.Fatalf("via-owner admin creating a user: %d %v", st, out["_raw"])
	}
	for _, c := range []struct {
		m, p string
		b    any
	}{
		{"POST", "/backups/full", map[string]any{}},
		{"PUT", "/config/components/pcscf/draft/file", map[string]any{"content": "x"}},
	} {
		if st, out, _ = e.req(c.m, c.p, "", c.b, hdr); st == 403 || st == 409 || st == 401 {
			t.Errorf("via-owner admin %s %s refused: %d %v", c.m, c.p, st, out["_raw"])
		}
	}
	// ... but never the owner account itself or a token: 403 owner.sso_session.
	own := "/users/" + itoa(svcID)
	for _, c := range []struct {
		m, p string
		b    any
	}{
		{"PATCH", own, map[string]any{"disabled": true}},
		{"PATCH", own, map[string]any{"roles": []string{"viewer"}}},
		{"POST", own + "/password", map[string]any{"password": "Aa1!aaaaaaaaaaaa"}},
		{"DELETE", own, nil},
		{"POST", "/tokens", map[string]any{"name": "mine"}},
	} {
		st, out, _ = e.req(c.m, c.p, "", c.b, hdr)
		wantProblem(t, "via-owner "+c.m+" "+c.p, st, out, 403, "owner.sso_session")
	}
	// Other users stay manageable.
	if st, out, _ = e.req("DELETE", "/users/"+itoa(findUser(t, e, "erin")), "", nil, hdr); st != 204 && st != 200 {
		t.Errorf("via-owner admin deleting a local user: %d %v", st, out["_raw"])
	}
	// Single use: the same link again is gone.
	if st, _, _ = e.req("GET", ticketURL, "", nil, nil); st != 401 {
		t.Fatalf("ticket reuse: %d", st)
	}
	if a := e.audits("owner.sso"); len(a) < 2 || a[0]["actor_name"] != "alice via EasyManager" || a[0]["result"] != "success" || a[len(a)-1]["result"] != "denied" {
		t.Fatalf("sso audit: %v", a)
	}
	// Expiry: a ticket past 60 seconds is refused.
	st, out = e.call("POST", "/owner/sso", tok, map[string]any{"user": "bob", "role": "viewer"})
	if st != 201 {
		t.Fatal(out["_raw"])
	}
	if _, err := e.db.Exec(`UPDATE owner_sso_tickets SET expires_at = ?`, time.Now().Add(-time.Second).UTC()); err != nil {
		t.Fatal(err)
	}
	if st, _, _ = e.req("GET", out["url"].(string), "", nil, nil); st != 401 {
		t.Fatalf("expired ticket: %d", st)
	}
	// A viewer session via SSO can't write (the role caps it).
	_, out = e.call("POST", "/owner/sso", tok, map[string]any{"user": "bob", "role": "viewer"})
	_, _, resp = e.req("GET", out["url"].(string), "", nil, nil)
	for _, c := range resp.Cookies() {
		cookie = c.Name + "=" + c.Value
	}
	_, out, _ = e.req("GET", "/auth/me", "", nil, map[string]string{"Cookie": cookie})
	hdr = map[string]string{"Cookie": cookie, "X-CSRF-Token": out["csrf_token"].(string)}
	if st, out, _ = e.req("PUT", settings, "", put, hdr); st != 403 {
		t.Fatalf("viewer via sso wrote: %d %v", st, out["_raw"])
	}

	// Rotate: a new token; the old one stops at once.
	st, out = e.call("POST", "/owner/rotate", tok, nil)
	if st != 201 || out["token"] == "" || out["old_prefix"] != res.TokenPrefix {
		t.Fatalf("rotate: %d %v", st, out["_raw"])
	}
	newTok := out["token"].(string)
	if st, _ = e.call("GET", "/owner", tok, nil); st != 401 {
		t.Fatalf("old token after rotate: %d", st)
	}
	if st, _ = e.call("PUT", settings, newTok, put); st != 200 {
		t.Fatalf("new token: %d", st)
	}

	// The token works only from the caller addresses.
	st, out = e.call("PUT", "/owner", newTok, map[string]any{"name": "manager-west", "url": "https://manager.example.net", "caller_addresses": []string{"192.0.2.0/24"},
		"nodes": []map[string]any{{"name": "a", "url": "https://198.51.100.5", "fingerprint": e.fp}}})
	if st != 200 {
		t.Fatalf("restrict: %d %v", st, out["_raw"])
	}
	if st, _ = e.call("PUT", settings, newTok, put); st != 401 {
		t.Fatalf("token from another address: %d", st)
	}

	// Release: a local administrator, audited; the settings stay.
	st, out = e.call("POST", "/owner/release", e.admin, nil)
	if st != 200 || out["name"] != "manager-west" {
		t.Fatalf("release: %d %v", st, out["_raw"])
	}
	if a := e.audits("owner.release"); len(a) != 1 || a[0]["result"] != "success" {
		t.Fatalf("release audit: %v", a)
	}
	if st, out = e.call("PUT", settings, e.admin, map[string]any{"retention_days": 45}); st != 200 {
		t.Fatalf("write after release: %d %v", st, out["_raw"])
	}
	if st, _ = e.call("GET", "/owner", newTok, nil); st != 401 {
		t.Fatalf("owner token after release: %d", st)
	}
	_, out = e.call("GET", "/owner", e.admin, nil)
	if out["owned"] != false {
		t.Fatalf("still owned: %v", out["_raw"])
	}
	if st, out = e.call("GET", "/call-records", e.admin, nil); st == 200 {
		if s, _ := out["settings"].(map[string]any); s != nil && s["retention_days"] != float64(45) {
			t.Errorf("configuration changed: %v", s)
		}
	}
	// A second claim works after the release (a fresh code).
	if st, out = e.call("POST", "/owner/code", e.admin, map[string]any{"address": "127.0.0.1"}); st != 201 {
		t.Fatalf("code after release: %d %v", st, out["_raw"])
	}
}

func TestOwnerClaimRateLimit(t *testing.T) {
	e := newOwnerEnv(t, func(o *owner.Options) { o.ClaimBurst = 3; o.ClaimRate = rate.Every(time.Hour) })
	// A code nobody made: 404 until the address's burst is spent, then 429.
	other := ownerclaim.EasyIMS.Encode(ownerclaim.Code{Address: netip.MustParseAddrPort("127.0.0.1:" + e.port()), Fingerprint: e.fp, Secret: ownerclaim.NewSecret()})
	cl, err := ownerclaim.EasyIMS.NewClient(other, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var last error
	for range 5 {
		_, last = cl.Claim(context.Background(), ownerclaim.CoreInfo{InstanceID: "m", Name: "m", Product: "easymanager"}, ownerclaim.Owner{InstanceID: "m", Name: "m"})
	}
	var pe *ownerclaim.PeerError
	if !errors.As(last, &pe) || pe.Status != 429 || pe.Code != "owner.rate_limited" {
		t.Fatalf("5th hello: %v, want 429 owner.rate_limited", last)
	}
}

func itoa(f float64) string { return strings.TrimSuffix(strings.TrimSuffix(jsonNum(f), ".0"), "\n") }

func jsonNum(f float64) string { b, _ := json.Marshal(f); return string(b) }

// loginPassword tries a password sign-in.
func (e *ownerEnv) loginPassword(user, pw string) (int, error) {
	st, out := e.call("POST", "/auth/login", "", map[string]any{"username": user, "password": pw})
	if st == 200 && out["status"] == "signed_in" {
		return st, nil
	}
	return st, http.ErrNoCookie
}

func findUser(t *testing.T, e *ownerEnv, name string) float64 {
	t.Helper()
	_, out := e.call("GET", "/users", e.admin, nil)
	var users []map[string]any
	_ = json.Unmarshal([]byte(out["_raw"].(string)), &users)
	for _, u := range users {
		if u["username"] == name {
			return u["id"].(float64)
		}
	}
	t.Fatalf("no user %s", name)
	return 0
}

func TestOwnerNodesAndFrameHeaders(t *testing.T) {
	e := newOwnerEnv(t, nil)
	if _, err := e.db.Exec(`INSERT INTO owner_nodes (letter,name,url,fingerprint,updated_at) VALUES ('a','ims-a','https://192.0.2.10:8443',?,NOW(6)),('b','ims-b','https://192.0.2.11:8443',?,NOW(6))`, e.fp, e.fp); err != nil {
		t.Fatal(err)
	}
	if st, out := e.call("GET", "/owner/nodes", e.admin, nil); st != 404 {
		t.Fatalf("nodes while not owned: %d %v", st, out["_raw"])
	}
	st, out := e.call("POST", "/owner/code", e.admin, map[string]any{"address": "127.0.0.1"})
	if st != 201 {
		t.Fatal(out["_raw"])
	}
	cl, err := ownerclaim.EasyIMS.NewClient(out["code"].(string), 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	res, err := cl.Claim(context.Background(),
		ownerclaim.CoreInfo{InstanceID: "m1", Name: "mgr", Product: "easymanager", Version: "1"},
		ownerclaim.Owner{InstanceID: "m1", Name: "mgr", Product: "easymanager", Version: "1",
			Nodes: []ownerclaim.OwnerNode{{Name: "a", URL: "https://198.51.100.5", Fingerprint: e.fp}}, CallerAddresses: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	tok := res.Token
	st, out = e.call("GET", "/owner/nodes", tok, nil)
	nodes, _ := out["nodes"].([]any)
	if st != 200 || len(nodes) != 2 {
		t.Fatalf("nodes: %d %v", st, out["_raw"])
	}
	n0 := nodes[0].(map[string]any)
	if n0["letter"] != "a" || n0["name"] != "ims-a" || n0["url"] != "https://192.0.2.10:8443" || n0["fingerprint"] != e.fp {
		t.Errorf("node a: %v", n0)
	}
	st, out = e.call("GET", "/owner/nodes", e.admin, nil)
	wantProblem(t, "nodes by a local admin", st, out, 409, "managed_by_easymanager")

	// Frame headers only for the embedded console.
	_, _, resp := e.req("GET", "/healthz", "", nil, nil)
	if resp.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Errorf("default frame headers: %v", resp.Header)
	}
	_, _, resp = e.req("GET", "/healthz", "", nil, map[string]string{"X-Easy-Embed": "1"})
	if resp.Header.Get("X-Frame-Options") != "SAMEORIGIN" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'self'") {
		t.Errorf("embed frame headers: %v", resp.Header)
	}

	// The redirect of the sign-in link carries the proxy prefix.
	st, out = e.call("POST", "/owner/sso", tok, map[string]any{"user": "dave", "role": "viewer", "return_to": "/health"})
	if st != 201 {
		t.Fatal(out["_raw"])
	}
	_, _, resp = e.req("GET", out["url"].(string), "", nil, map[string]string{"X-Forwarded-Prefix": "/c/ims"})
	if resp.StatusCode != 303 || resp.Header.Get("Location") != "/c/ims/health" {
		t.Errorf("prefixed redirect: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

// The active node writes the peer's row next to its own (a standby's
// database is a read-only replica), and GET /owner/nodes lists both.
func TestOwnerNodesWrittenByActive(t *testing.T) {
	e := newOwnerEnv(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	peer := func(context.Context) (owner.PairNode, bool) {
		return owner.PairNode{Letter: "b", Name: "ims-b", URL: "https://192.0.2.11:8443", Fingerprint: e.fp}, true
	}
	haNode := filepath.Join(t.TempDir(), "node.yaml") // absent: a standalone own row (letter a)
	e.own.KeepNodes(ctx, haNode, "192.0.2.10:8443", func() string { return e.fp }, peer, func(err error) { t.Error(err) })
	ns, err := e.own.Nodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ns.Nodes) != 2 || ns.Nodes[1].Letter != "b" || ns.Nodes[1].Name != "ims-b" || ns.Nodes[1].Fingerprint != e.fp {
		t.Fatalf("rows: %+v", ns.Nodes)
	}
	// Idempotent: a second pass writes nothing.
	if ch, err := e.own.PutNode(ctx, ns.Nodes[1]); err != nil || ch {
		t.Errorf("rewrite: %v %v", ch, err)
	}
}
