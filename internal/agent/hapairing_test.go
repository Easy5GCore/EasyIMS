package agent

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/hajoin"
	"github.com/paulmataruso/easyims/internal/hapair"
)

// pairRig is node a and node b in one agent: b's peer endpoints behind a
// TLS server (as its API serves them), a's session reaching it pinned to
// the server's certificate. The host steps are stubs.
type pairRig struct {
	t        *testing.T
	s        *Server
	srv      *httptest.Server
	fp       string
	bPub     string
	aPub     string
	pairKey  string
	joins    atomic.Int32
	joinFail atomic.Int32 // the first n joins fail
	adopts   []hapair.AdoptInput
	mu       sync.Mutex
}

func newPairRig(t *testing.T) *pairRig {
	t.Helper()
	useNode(t, "")
	oldHap, oldEnv := hap, HAPairEnv
	oldKeygen, oldAdopt, oldReplace, oldBundle, oldJoin := haKeygen, haAdopt, haReplace, haBundle, haJoin
	oldDissolve, oldForce, oldLinks, oldPoll := haDissolve, haForce, haLinks, haJoinPoll
	oldPort, oldProbe, oldCheck, oldLocal, oldFloating := HAGUIPort, haProbe, haCheckTarget, haLocalPrefixes, haFloating
	t.Cleanup(func() {
		hap, HAPairEnv = oldHap, oldEnv
		haKeygen, haAdopt, haReplace, haBundle, haJoin = oldKeygen, oldAdopt, oldReplace, oldBundle, oldJoin
		haDissolve, haForce, haLinks, haJoinPoll = oldDissolve, oldForce, oldLinks, oldPoll
		HAGUIPort, haProbe, haCheckTarget, haLocalPrefixes, haFloating = oldPort, oldProbe, oldCheck, oldLocal, oldFloating
	})
	root := t.TempDir()
	hap = &haPairing{root: root, now: time.Now, spool: filepath.Join(root, audit.SpoolName)}
	HAPairEnv = func(out io.Writer, dry bool) *hapair.Env { return hapair.NewEnv(out, dry, nil, nil) }
	haJoinPoll = 10 * time.Millisecond
	r := &pairRig{t: t, s: New(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)}
	priv, err := hapair.NewWireGuardKey()
	if err != nil {
		t.Fatal(err)
	}
	r.bPub, _ = hapair.WireGuardPublic(priv)
	if priv, err = hapair.NewWireGuardKey(); err != nil {
		t.Fatal(err)
	}
	r.aPub, _ = hapair.WireGuardPublic(priv)
	r.pairKey = strings.Repeat("ab", 32)
	haKeygen = func(context.Context, *hapair.Env) (string, error) { return r.bPub, nil }
	haLinks = func() []agentapi.HAHostLink {
		return []agentapi.HAHostLink{{Name: "eth0", Addresses: []string{"192.0.2.10"}}, {Name: "eth1", Addresses: []string{"198.51.100.10"}}}
	}
	haAdopt = func(_ context.Context, e *hapair.Env, in hapair.AdoptInput) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if !e.DryRun {
			r.adopts = append(r.adopts, in)
		}
		_, _ = io.WriteString(e.Out, "Step 1/1: "+hapair.AdoptSteps[0]+"\n  - ok\n")
		return nil
	}
	haBundle = func(_ context.Context, _ *hapair.Env, out string) error {
		return os.WriteFile(out, r.bundle(), 0o600)
	}
	haJoin = func(_ context.Context, e *hapair.Env, b hapair.Bundle) error {
		n := r.joins.Add(1)
		if b.B.WireGuardKey != r.bPub || b.PairKey != r.pairKey {
			return errors.New("not the bundle node a made")
		}
		_, _ = io.WriteString(e.Out, "Step 1/1: "+hapair.JoinSteps[0]+"\n")
		if n <= r.joinFail.Load() {
			_, _ = io.WriteString(e.Out, "  FAILED: the seed broke\n")
			return errors.New("the seed broke")
		}
		return nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+hajoin.PathHello, r.s.handleHAPeerHello)
	mux.HandleFunc("POST "+hajoin.PathBundle, r.s.handleHAPeerBundle)
	mux.HandleFunc("POST "+hajoin.PathRetry, r.s.handleHAPeerRetry)
	mux.HandleFunc("GET "+hajoin.PathProgress, r.s.handleHAJoinProgress)
	r.srv = httptest.NewTLSServer(mux)
	t.Cleanup(r.srv.Close)
	r.fp = hajoin.Fingerprint(r.srv.Certificate().Raw)
	// Node b is this test's local server: its port is the "web UI port",
	// and the target check (which refuses loopback) is lifted here; the
	// refusals have their own tests.
	HAGUIPort = netip.MustParseAddrPort(r.srv.Listener.Addr().String()).Port()
	haCheckTarget = func(netip.Addr) error { return nil }
	return r
}

func (r *pairRig) bundle() []byte {
	a := func(s string) netip.Addr { return netip.MustParseAddr(s) }
	b := hapair.Bundle{Version: hapair.BundleVersion, Product: "easyims", Created: time.Now().UTC(),
		A:           hapair.Identity{ID: hanode.A, Hostname: "core-a", Management: a("192.0.2.10"), Transit: a("198.51.100.10"), Loopback: a("203.0.113.10"), Link: a("203.0.113.20"), WireGuardKey: r.aPub},
		B:           hapair.Identity{ID: hanode.B, Hostname: "core-b", Management: a("192.0.2.11"), Transit: a("198.51.100.11"), Loopback: a("203.0.113.11"), Link: a("203.0.113.21"), WireGuardKey: r.bPub},
		UpstreamRID: a("198.51.100.1"), Floating: []netip.Addr{a("192.0.2.50")}, TransitInterface: "eth1", TransitPrefixLen: 24,
		PairKey: r.pairKey, ReplPassword: "repl-secret", AdminPassword: "admin-secret", KEK: hex.EncodeToString(bytes.Repeat([]byte{7}, 32))}
	y, err := yaml.Marshal(b)
	if err != nil {
		r.t.Fatal(err)
	}
	return y
}

func (r *pairRig) call(h http.HandlerFunc, method string, body any) *httptest.ResponseRecorder {
	r.t.Helper()
	var rd io.Reader = http.NoBody
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	rr := httptest.NewRecorder()
	h(rr, httptest.NewRequest(method, "/", rd))
	return rr
}

// offer makes node b's join code.
func (r *pairRig) offer() agentapi.HAOffer {
	r.t.Helper()
	rr := r.call(r.s.handleHAOfferCreate, http.MethodPost, agentapi.HAOfferRequest{Fingerprint: r.fp, Management: "192.0.2.11"})
	if rr.Code != http.StatusOK {
		r.t.Fatalf("offer: %d %s", rr.Code, rr.Body)
	}
	var o agentapi.HAOffer
	_ = json.Unmarshal(rr.Body.Bytes(), &o)
	if o.Code == "" || o.Fingerprint != r.fp || o.WireGuardKey != r.bPub {
		r.t.Fatalf("offer: %+v", o)
	}
	return o
}

func (r *pairRig) request(code, fp string) agentapi.HAPairRequest {
	return agentapi.HAPairRequest{Mode: "pair", PeerAddress: netip.MustParseAddrPort(r.srv.Listener.Addr().String()).Addr().String(), Fingerprint: fp, Code: code, UpstreamRID: "198.51.100.1",
		Own:  agentapi.HAIdentity{Management: "192.0.2.10", Transit: "198.51.100.10", Loopback: "203.0.113.10", Link: "203.0.113.20"},
		Peer: agentapi.HAIdentity{Management: "192.0.2.11", Transit: "198.51.100.11", Loopback: "203.0.113.11", Link: "203.0.113.21"}}
}

func (r *pairRig) pairing() agentapi.HAPairing {
	r.t.Helper()
	rr := r.call(r.s.handleHAPairing, http.MethodGet, nil)
	var p agentapi.HAPairing
	if err := json.Unmarshal(rr.Body.Bytes(), &p); err != nil {
		r.t.Fatal(err)
	}
	return p
}

// wait waits for the session to leave "running".
func (r *pairRig) wait() agentapi.HAPairSession {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		p := r.pairing()
		if p.Session != nil && p.Session.Phase != "running" {
			hap.mu.Lock()
			busy := hap.join
			hap.mu.Unlock()
			if !busy {
				return *p.Session
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatal("the session did not end")
	return agentapi.HAPairSession{}
}

// noSecretsLeft: once done, no file of the pairing directory holds the
// code or a secret of the bundle.
func (r *pairRig) noSecretsLeft(code string) {
	r.t.Helper()
	_ = filepath.WalkDir(filepath.Join(hap.root, haPairDir), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := os.ReadFile(p)
		norm, _ := hajoin.NormCode(code)
		for _, s := range []string{code, norm, r.pairKey, "repl-secret", "admin-secret"} {
			if s != "" && bytes.Contains(b, []byte(s)) {
				r.t.Errorf("%s holds a secret after the pairing", filepath.Base(p))
			}
		}
		if fi, _ := d.Info(); fi.Mode().Perm()&0o077 != 0 {
			r.t.Errorf("%s: mode %v", p, fi.Mode())
		}
		return nil
	})
}

func TestHAPairingFromTheGUI(t *testing.T) {
	r := newPairRig(t)
	o := r.offer()

	// The code is shown once: the state read never carries it.
	if p := r.pairing(); p.Offer == nil || p.Offer.Code != "" || p.Offer.State != "waiting" {
		t.Fatalf("pairing: %+v", p.Offer)
	}

	rr := r.call(r.s.handleHASessionStart, http.MethodPost, r.request(o.Code, r.fp))
	if rr.Code != http.StatusOK {
		t.Fatalf("session: %d %s", rr.Code, rr.Body)
	}
	if strings.Contains(rr.Body.String(), o.Code) {
		t.Fatal("the session view carries the code")
	}
	var sess agentapi.HAPairSession
	_ = json.Unmarshal(rr.Body.Bytes(), &sess)
	if sess.Phase != "checked" || blocking(sess.Checks) != "" || !sess.Plan.DryRun || sess.Peer.WireGuardKey != r.bPub {
		t.Fatalf("session: %+v", sess)
	}
	if len(r.adopts) != 0 {
		t.Fatal("the check ran adopt for real")
	}
	if p := r.pairing(); p.Offer.State != "contacted" {
		t.Fatalf("offer after the hello: %s", p.Offer.State)
	}

	if rr := r.call(r.s.handleHASessionConfirm, http.MethodPost, nil); rr.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", rr.Code, rr.Body)
	}
	done := r.wait()
	if done.Phase != "done" || done.Remote == nil || done.Remote.State != hajoin.StateDone {
		t.Fatalf("session: %+v", done)
	}
	if len(r.adopts) != 1 || r.adopts[0].Peer.WireGuardKey != r.bPub || r.adopts[0].Upstream.String() != "198.51.100.1" {
		t.Fatalf("adopt: %+v", r.adopts)
	}
	if r.joins.Load() != 1 {
		t.Fatalf("joins: %d", r.joins.Load())
	}
	p := r.pairing()
	if p.Offer != nil || p.Join == nil || p.Join.State != hajoin.StateDone {
		t.Fatalf("after: offer %+v join %+v", p.Offer, p.Join)
	}
	r.noSecretsLeft(o.Code)

	// A dissolve (or a leave) on this node since: the finished session no
	// longer shows, so the page offers a new pairing (lab pair: the
	// replace's "The pair is made" hid "Make a pair" after a dissolve).
	if p.Session == nil || p.Session.Phase != "done" {
		t.Fatalf("the finished session: %+v", p.Session)
	}
	for _, dir := range []string{hapair.DissolvedDir, hapair.LeftDir} {
		ended := filepath.Join(hap.root, dir, done.Updated.UTC().Add(time.Minute).Format("20060102T150405Z"))
		if err := os.MkdirAll(ended, 0o700); err != nil {
			t.Fatal(err)
		}
		if p := r.pairing(); p.Session != nil {
			t.Errorf("%s: the ended pair's session still shows (%s)", dir, p.Session.Phase)
		}
		if err := os.Remove(ended); err != nil {
			t.Fatal(err)
		}
	}
	// An archive older than the session hides nothing.
	older := filepath.Join(hap.root, hapair.DissolvedDir, done.Updated.UTC().Add(-time.Hour).Format("20060102T150405Z"))
	if err := os.MkdirAll(older, 0o700); err != nil {
		t.Fatal(err)
	}
	if p := r.pairing(); p.Session == nil {
		t.Error("an older dissolve hid the session")
	}

	// The code is spent: a second pairing with it finds no offer.
	if rr := r.call(r.s.handleHASessionCancel, http.MethodDelete, nil); rr.Code != http.StatusNoContent {
		t.Fatalf("cancel: %d", rr.Code)
	}
	if rr := r.call(r.s.handleHASessionStart, http.MethodPost, r.request(o.Code, r.fp)); rr.Code != http.StatusBadGateway || !strings.Contains(rr.Body.String(), "404") {
		t.Fatalf("reuse: %d %s", rr.Code, rr.Body)
	}
}

func TestHAPairingWrongCodeBurns(t *testing.T) {
	r := newPairRig(t)
	o := r.offer()
	wrong := hajoin.NewCode()
	for i := 1; i <= hajoin.MaxFailures; i++ {
		rr := r.call(r.s.handleHASessionStart, http.MethodPost, r.request(wrong, r.fp))
		if rr.Code != http.StatusBadGateway || !strings.Contains(rr.Body.String(), "403") {
			t.Fatalf("wrong code %d: %d %s", i, rr.Code, rr.Body)
		}
		if p := r.pairing(); p.Offer.Failures != i {
			t.Fatalf("failures %d, want %d", p.Offer.Failures, i)
		}
	}
	if p := r.pairing(); p.Offer.State != "burnt" {
		t.Fatalf("state %s", p.Offer.State)
	}
	// Burnt: the right code no longer works either.
	if rr := r.call(r.s.handleHASessionStart, http.MethodPost, r.request(o.Code, r.fp)); !strings.Contains(rr.Body.String(), "410") {
		t.Fatalf("right code on a burnt offer: %d %s", rr.Code, rr.Body)
	}
}

func TestHAPairingWrongFingerprintSendsNothing(t *testing.T) {
	r := newPairRig(t)
	o := r.offer()
	other := strings.Repeat("AB:", 31) + "AB"
	rr := r.call(r.s.handleHASessionStart, http.MethodPost, r.request(o.Code, other))
	if rr.Code != http.StatusBadGateway || !strings.Contains(rr.Body.String(), "fingerprint") {
		t.Fatalf("wrong fingerprint: %d %s", rr.Code, rr.Body)
	}
	if p := r.pairing(); p.Offer.HelloAt != nil || p.Offer.Failures != 0 || p.Session != nil {
		t.Fatalf("something reached node b: %+v %+v", p.Offer, p.Session)
	}
}

func TestHAPairingExpiredCode(t *testing.T) {
	r := newPairRig(t)
	o := r.offer()
	later := time.Now().Add(hajoin.CodeTTL + time.Minute)
	hap.now = func() time.Time { return later }
	if p := r.pairing(); p.Offer.State != "expired" {
		t.Fatalf("state %s", p.Offer.State)
	}
	rr := r.call(r.s.handleHASessionStart, http.MethodPost, r.request(o.Code, r.fp))
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("expired: %d %s", rr.Code, rr.Body)
	}
}

func TestHAPairingResumesAFailedJoin(t *testing.T) {
	r := newPairRig(t)
	r.joinFail.Store(1)
	o := r.offer()
	if rr := r.call(r.s.handleHASessionStart, http.MethodPost, r.request(o.Code, r.fp)); rr.Code != http.StatusOK {
		t.Fatalf("session: %d %s", rr.Code, rr.Body)
	}
	if rr := r.call(r.s.handleHASessionConfirm, http.MethodPost, nil); rr.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", rr.Code, rr.Body)
	}
	s := r.wait()
	if s.Phase != "failed" || s.Stage != "join" || !strings.Contains(s.Error, "seed broke") {
		t.Fatalf("first run: %+v", s)
	}
	// Confirming again is refused: only a retry resumes.
	if rr := r.call(r.s.handleHASessionConfirm, http.MethodPost, nil); rr.Code != http.StatusConflict {
		t.Fatalf("confirm again: %d", rr.Code)
	}
	if rr := r.call(r.s.handleHASessionRetry, http.MethodPost, nil); rr.Code != http.StatusOK {
		t.Fatalf("retry: %d %s", rr.Code, rr.Body)
	}
	s = r.wait()
	if s.Phase != "done" {
		t.Fatalf("after the retry: %+v", s)
	}
	if len(r.adopts) != 1 || r.joins.Load() != 2 {
		t.Fatalf("adopts %d joins %d: the retry ran adopt again or not the join", len(r.adopts), r.joins.Load())
	}
	r.noSecretsLeft(o.Code)
}

func TestHAPairingRefusals(t *testing.T) {
	r := newPairRig(t)
	o := r.offer()
	// A failed pre-check blocks the confirmation.
	bad := r.request(o.Code, r.fp)
	bad.Own.Transit = "198.51.100.99" // not on this host
	rr := r.call(r.s.handleHASessionStart, http.MethodPost, bad)
	if rr.Code != http.StatusOK || blocking(r.pairing().Session.Checks) == "" {
		t.Fatalf("check: %d %s", rr.Code, rr.Body)
	}
	if rr := r.call(r.s.handleHASessionConfirm, http.MethodPost, nil); rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "transit") {
		t.Fatalf("confirm with a failed check: %d %s", rr.Code, rr.Body)
	}
	// Bad input.
	for _, req := range []agentapi.HAPairRequest{
		{Mode: "pair", PeerAddress: "192.0.2.11", Fingerprint: r.fp, Code: "short"},
		{Mode: "other", PeerAddress: "192.0.2.11", Fingerprint: r.fp, Code: o.Code},
		{Mode: "pair", PeerAddress: "192.0.2.11", Fingerprint: "nope", Code: o.Code},
	} {
		if rr := r.call(r.s.handleHASessionStart, http.MethodPost, req); rr.Code != http.StatusBadRequest {
			t.Errorf("%+v: %d", req, rr.Code)
		}
	}
	// Replace needs a pair; pair needs a single node.
	req := r.request(o.Code, r.fp)
	req.Mode = "replace"
	if rr := r.call(r.s.handleHASessionStart, http.MethodPost, req); rr.Code != http.StatusConflict {
		t.Errorf("replace on a single node: %d", rr.Code)
	}
	useNode(t, haNodeYAML)
	if rr := r.call(r.s.handleHASessionStart, http.MethodPost, r.request(o.Code, r.fp)); rr.Code != http.StatusConflict {
		t.Errorf("pair on a paired node: %d", rr.Code)
	}
	if rr := r.call(r.s.handleHAOfferCreate, http.MethodPost, agentapi.HAOfferRequest{Fingerprint: r.fp}); rr.Code != http.StatusConflict {
		t.Errorf("a join code on a paired node: %d", rr.Code)
	}
}

func TestHAPairingBundleForAnotherNode(t *testing.T) {
	r := newPairRig(t)
	o := r.offer()
	other, _ := hapair.NewWireGuardKey()
	otherPub, _ := hapair.WireGuardPublic(other)
	haBundle = func(_ context.Context, _ *hapair.Env, out string) error {
		var b hapair.Bundle
		_ = yaml.Unmarshal(r.bundle(), &b)
		b.B.WireGuardKey = otherPub
		y, _ := yaml.Marshal(b)
		return os.WriteFile(out, y, 0o600)
	}
	_ = r.call(r.s.handleHASessionStart, http.MethodPost, r.request(o.Code, r.fp))
	_ = r.call(r.s.handleHASessionConfirm, http.MethodPost, nil)
	s := r.wait()
	if s.Phase != "failed" || s.Stage != "send" || r.joins.Load() != 0 {
		t.Fatalf("session: %+v joins %d", s, r.joins.Load())
	}
	if _, err := os.Stat(hap.path("bundle.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("node b kept a refused bundle")
	}
	// The code still works for a good bundle.
	haBundle = func(_ context.Context, _ *hapair.Env, out string) error { return os.WriteFile(out, r.bundle(), 0o600) }
	_ = r.call(r.s.handleHASessionRetry, http.MethodPost, nil)
	if s := r.wait(); s.Phase != "done" || len(r.adopts) != 1 {
		t.Fatalf("after the retry: %+v adopts %d", s, len(r.adopts))
	}
}

func TestHAJoinInterrupted(t *testing.T) {
	newPairRig(t)
	if err := hap.save("join.json", hajoin.Progress{Kind: "join", State: hajoin.StateRunning}); err != nil {
		t.Fatal(err)
	}
	if p := hap.joinProgress(); p.State != hajoin.StateFailed || !strings.Contains(p.Error, "interrupted") {
		t.Fatalf("%+v", p)
	}
}

func TestHARekeyOperation(t *testing.T) {
	r := newPairRig(t)
	old := haRekey
	t.Cleanup(func() { haRekey = old })
	var got []hapair.RekeyInput
	var dry []bool
	haRekey = func(_ context.Context, e *hapair.Env, in hapair.RekeyInput) error {
		got, dry = append(got, in), append(dry, e.DryRun)
		_, _ = io.WriteString(e.Out, "Step 1/5: "+hapair.RekeySteps[0]+"\n  - would check\n")
		return nil
	}
	rr := r.call(r.s.handleHARekey, http.MethodPost, agentapi.HARekeyRequest{Scope: "peer", DryRun: true})
	var p hajoin.Progress
	_ = json.Unmarshal(rr.Body.Bytes(), &p)
	if rr.Code != http.StatusOK || !p.DryRun || p.Kind != "rekey" || len(p.Steps) != len(hapair.RekeySteps) || len(got) != 1 || got[0].Scope != "peer" || !dry[0] {
		t.Fatalf("rekey dry run: %d %+v %+v", rr.Code, p, got)
	}
	// A real rotation runs in the background and spools its outcome.
	haRekey = func(context.Context, *hapair.Env, hapair.RekeyInput) error {
		return errors.New("rolled back to the old keys")
	}
	if rr := r.call(r.s.handleHARekey, http.MethodPost, agentapi.HARekeyRequest{}); rr.Code != http.StatusOK {
		t.Fatalf("rekey: %d %s", rr.Code, rr.Body)
	}
	var ents []audit.Entry
	for i := 0; i < 200 && len(ents) == 0; i++ {
		_, _ = audit.ImportSpool(context.Background(), hap.spoolPath(), func(_ context.Context, e audit.Entry) error { ents = append(ents, e); return nil })
		time.Sleep(10 * time.Millisecond)
	}
	if len(ents) != 1 || ents[0].Action != "ha.rekey.finished" || ents[0].Result != audit.ResultFailure || !strings.Contains(ents[0].Error, "rolled back") {
		t.Fatalf("outcome audit %+v", ents)
	}
}

func TestHAOperations(t *testing.T) {
	r := newPairRig(t)
	var ran []bool
	haDissolve = func(_ context.Context, e *hapair.Env) error {
		ran = append(ran, e.DryRun)
		_, _ = io.WriteString(e.Out, "Step 1/7: "+hapair.DissolveSteps[0]+"\n  - would check\n")
		return nil
	}
	rr := r.call(r.s.handleHADissolve, http.MethodPost, agentapi.HADryRun{DryRun: true})
	var p hajoin.Progress
	_ = json.Unmarshal(rr.Body.Bytes(), &p)
	if rr.Code != http.StatusOK || !p.DryRun || p.State != hajoin.StateDone || len(p.Steps) != len(hapair.DissolveSteps) || p.Steps[0].Notes[0] != "would check" {
		t.Fatalf("dissolve dry run: %d %+v", rr.Code, p)
	}
	rr = r.call(r.s.handleHAOperation, http.MethodGet, nil)
	_ = json.Unmarshal(rr.Body.Bytes(), &p)
	if p.Kind != "dissolve" || p.State != hajoin.StateDone {
		t.Fatalf("operation: %+v", p)
	}
	if len(ran) != 1 || !ran[0] {
		t.Fatalf("ran %v", ran)
	}
	if _, err := os.Stat(hap.spoolPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a dry run spooled an audit entry")
	}

	// A real dissolve runs in the background: its outcome is spooled for
	// the audit log when it ends (the API audited only the request).
	haDissolve = func(_ context.Context, e *hapair.Env) error {
		ran = append(ran, e.DryRun)
		return errors.New("the deployment failed: rolled back")
	}
	if rr := r.call(r.s.handleHADissolve, http.MethodPost, agentapi.HADryRun{}); rr.Code != http.StatusOK {
		t.Fatalf("dissolve: %d %s", rr.Code, rr.Body)
	}
	for i := 0; i < 200; i++ {
		rr = r.call(r.s.handleHAOperation, http.MethodGet, nil)
		_ = json.Unmarshal(rr.Body.Bytes(), &p)
		if p.State != hajoin.StateRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	var got []audit.Entry
	for i := 0; i < 100 && len(got) == 0; i++ {
		_, _ = audit.ImportSpool(context.Background(), hap.spoolPath(), func(_ context.Context, e audit.Entry) error { got = append(got, e); return nil })
		time.Sleep(10 * time.Millisecond)
	}
	if len(got) != 1 || got[0].Action != "ha.dissolve.finished" || got[0].Result != audit.ResultFailure || !strings.Contains(got[0].Error, "rolled back") {
		t.Fatalf("outcome audit %+v", got)
	}

	var forced []string
	haForce = func(_ context.Context, kind string, override bool, confirm string) (hactl.SwitchoverResult, error) {
		forced = append(forced, kind)
		return hactl.SwitchoverResult{Accepted: true}, nil
	}
	for _, k := range []string{"stop", "promote"} {
		if rr := r.call(r.s.handleHAForce, http.MethodPost, agentapi.HAForceRequest{Kind: k}); rr.Code != http.StatusBadRequest {
			t.Errorf("force %s: %d", k, rr.Code)
		}
	}
	if rr := r.call(r.s.handleHAForce, http.MethodPost, agentapi.HAForceRequest{Kind: "promote", OverrideRouting: true, Confirm: "x"}); rr.Code != http.StatusBadRequest {
		t.Errorf("forced promotion with override: %d", rr.Code)
	}
	if rr := r.call(r.s.handleHAForce, http.MethodPost, agentapi.HAForceRequest{Kind: "release", OverrideRouting: true}); rr.Code != http.StatusBadRequest {
		t.Errorf("override on a release: %d", rr.Code)
	}
	if rr := r.call(r.s.handleHAForce, http.MethodPost, agentapi.HAForceRequest{Kind: "release"}); rr.Code != http.StatusOK || len(forced) != 1 {
		t.Errorf("release: %d %v", rr.Code, forced)
	}

	if rr := r.call(r.s.handleHAUpstream, http.MethodPost, agentapi.HAUpstreamRequest{UpstreamRID: "not-an-ip"}); rr.Code != http.StatusBadRequest {
		t.Errorf("bad upstream: %d", rr.Code)
	}
}

// The certificate probe connects only to a checked address on the web UI
// port, and the pairing session obeys the same refusals.
func TestHAPeerCertProbeTargets(t *testing.T) {
	r := newPairRig(t)
	HAGUIPort = 8443
	haCheckTarget = checkTarget
	haLocalPrefixes = func() []netip.Prefix {
		return []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8"), netip.MustParsePrefix("192.0.2.10/24"), netip.MustParsePrefix("203.0.113.10/32")}
	}
	haFloating = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("203.0.113.40")} }
	var probed []netip.AddrPort
	var timeout time.Duration
	haProbe = func(_ context.Context, t netip.AddrPort, d time.Duration) (hajoin.CertSummary, error) {
		probed, timeout = append(probed, t), d
		return hajoin.CertSummary{Fingerprint: r.fp, Subject: "CN=node-b"}, nil
	}
	probe := func(address string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		r.s.handleHAPeerCert(rr, httptest.NewRequest(http.MethodGet, "/v1/ha/pair/peer-certificate?"+url.Values{"address": {address}}.Encode(), nil))
		return rr
	}

	refused := map[string]string{
		"loopback":               "127.0.0.1",
		"loopback, other":        "127.1.2.3",
		"link-local":             "169.254.10.1",
		"link-local multicast":   "224.0.0.5",
		"multicast":              "239.1.2.3",
		"unspecified":            "0.0.0.0",
		"broadcast":              "255.255.255.255",
		"subnet broadcast":       "192.0.2.255",
		"own address":            "192.0.2.10",
		"own loopback /32":       "203.0.113.10",
		"service (floating) /32": "203.0.113.40",
		"IPv6 loopback":          "::1",
		"IPv6 link-local":        "fe80::1",
		"IPv6":                   "2001:db8::11",
		"another port":           "192.0.2.11:22",
		"the web UI port given":  "192.0.2.11:8443",
		"a name":                 "node-b.example.net",
		"a URL path":             "https://192.0.2.11/admin",
		"nothing":                "",
	}
	for name, addr := range refused {
		rr := probe(addr)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "refused") {
			t.Errorf("%s (%q): %d %s", name, addr, rr.Code, rr.Body)
		}
	}
	if len(probed) != 0 {
		t.Fatalf("refused targets were contacted: %v", probed)
	}

	// A plausible peer: the web UI port, 5 s, fingerprint and subject only.
	rr := probe(" 192.0.2.11 ")
	if rr.Code != http.StatusOK {
		t.Fatalf("probe: %d %s", rr.Code, rr.Body)
	}
	if len(probed) != 1 || probed[0].String() != "192.0.2.11:8443" || timeout != 5*time.Second {
		t.Fatalf("probed %v with %v", probed, timeout)
	}
	var got map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got["target"] != "192.0.2.11:8443" || got["fingerprint"] != r.fp || got["subject"] != "CN=node-b" {
		t.Fatalf("answer %v", got)
	}

	// A failed probe names the target and answers 502.
	haProbe = func(context.Context, netip.AddrPort, time.Duration) (hajoin.CertSummary, error) {
		return hajoin.CertSummary{}, errors.New("i/o timeout")
	}
	if rr := probe("192.0.2.11"); rr.Code != http.StatusBadGateway || !strings.Contains(rr.Body.String(), "192.0.2.11:8443") {
		t.Fatalf("failed probe: %d %s", rr.Code, rr.Body)
	}

	// The pairing session refuses the same targets before it connects.
	o := r.offer()
	for _, addr := range []string{"127.0.0.1", "203.0.113.40", "192.0.2.10", "192.0.2.11:22"} {
		req := r.request(o.Code, r.fp)
		req.PeerAddress = addr
		if rr := r.call(r.s.handleHASessionStart, http.MethodPost, req); rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "refused") {
			t.Errorf("session to %s: %d %s", addr, rr.Code, rr.Body)
		}
	}
}

func TestCheckTargetReadsTheFloatingSet(t *testing.T) {
	oldLocal, oldFloating := haLocalPrefixes, haFloating
	t.Cleanup(func() { haLocalPrefixes, haFloating = oldLocal, oldFloating })
	haLocalPrefixes = func() []netip.Prefix { return nil }
	haFloating = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("198.51.100.40")} }
	if err := checkTarget(netip.MustParseAddr("198.51.100.40")); !errors.Is(err, hajoin.ErrTarget) {
		t.Fatalf("floating: %v", err)
	}
	if err := checkTarget(netip.MustParseAddr("198.51.100.41")); err != nil {
		t.Fatalf("peer: %v", err)
	}
}

// The installer's maintenance marker is removed by the agent, once.
func TestHAMaintenanceMarkerClear(t *testing.T) {
	old := haMaintenanceMarker
	haMaintenanceMarker = filepath.Join(t.TempDir(), "marker")
	t.Cleanup(func() { haMaintenanceMarker = old })
	s := &Server{log: slog.New(slog.DiscardHandler)}
	do := func() string {
		w := httptest.NewRecorder()
		s.handleHAMaintenanceMarkerClear(w, httptest.NewRequest("DELETE", "/v1/ha/maintenance/marker", nil))
		return strings.TrimSpace(w.Body.String())
	}
	if err := os.WriteFile(haMaintenanceMarker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := do(); got != `{"removed":true}` {
		t.Errorf("first: %s", got)
	}
	if got := do(); got != `{"removed":false}` {
		t.Errorf("second: %s", got)
	}
}
