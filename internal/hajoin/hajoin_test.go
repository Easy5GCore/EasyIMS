package hajoin

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const product = "easyims"

var t0 = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

const fpB = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"

func offer(t *testing.T) *Offer {
	t.Helper()
	o, err := NewOffer(product, fpB, t0)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func sender(t *testing.T, code, fp string) *Sender {
	t.Helper()
	s, err := NewSender(product, code, fp)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var nodeA = NodeInfo{Product: product, Version: "1.0", Hostname: "core-a", Management: "198.51.100.10"}
var nodeB = NodeInfo{Product: product, Version: "1.0", Hostname: "core-b", Management: "198.51.100.11", WireGuardKey: "pub"}

func TestCode(t *testing.T) {
	c := NewCode()
	if len(c) != 24 || strings.Count(c, "-") != 4 {
		t.Fatalf("code %q", c)
	}
	n, err := NormCode(strings.ToLower(strings.ReplaceAll(c, "-", " ")))
	if err != nil || len(n) != 20 {
		t.Fatalf("norm %q %v", n, err)
	}
	if NewCode() == c {
		t.Fatal("two codes alike")
	}
	if _, err := NormCode("ABCD"); err == nil {
		t.Fatal("short code accepted")
	}
	if a, _ := NormCode("OOOO-IIII-LLLL-0000-1111"); a != "00001111111100001111" {
		t.Fatalf("aliases: %s", a)
	}
}

func TestFingerprintForms(t *testing.T) {
	a, err := NormFingerprint(strings.ToLower(strings.ReplaceAll(fpB, ":", "")))
	if err != nil || a != fpB {
		t.Fatalf("%s %v", a, err)
	}
	if _, err := NormFingerprint("AA:BB"); err == nil {
		t.Fatal("short fingerprint accepted")
	}
}

func TestHappyPath(t *testing.T) {
	o := offer(t)
	s := sender(t, o.Code, fpB)
	h := s.Hello(nodeA, t0.Add(time.Minute))
	r, err := o.AcceptHello(h, nodeB, t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CheckReply(h, r); err != nil {
		t.Fatal(err)
	}
	if r.Node.WireGuardKey != "pub" || o.State(t0.Add(time.Minute)) != "contacted" || o.HelloFrom.Hostname != "core-a" {
		t.Fatalf("reply %+v state %s", r, o.State(t0))
	}
	m, err := s.Bundle(r.ServerNonce, []byte("bundle: secret"), t0.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.Sealed, "secret") {
		t.Fatal("bundle not sealed")
	}
	plain, br, err := o.AcceptBundle(m, t0.Add(2*time.Minute))
	if err != nil || string(plain) != "bundle: secret" {
		t.Fatalf("%q %v", plain, err)
	}
	if err := s.CheckBundleReply(m, br); err != nil {
		t.Fatal(err)
	}
	// Used: no second hello or bundle.
	if _, err := o.AcceptHello(s.Hello(nodeA, t0.Add(3*time.Minute)), nodeB, t0.Add(3*time.Minute)); !errors.Is(err, ErrUsed) {
		t.Fatalf("hello after use: %v", err)
	}
	// Retry works after the bundle, with the code.
	if err := o.AcceptRetry(s.Retry(t0.Add(4*time.Minute)), t0.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := o.AcceptRetry(s.Retry(t0.Add(25*time.Hour)), t0.Add(25*time.Hour)); !errors.Is(err, ErrExpired) {
		t.Fatalf("retry past RetryTTL: %v", err)
	}
}

func TestReplay(t *testing.T) {
	o := offer(t)
	s := sender(t, o.Code, fpB)
	h := s.Hello(nodeA, t0)
	r, err := o.AcceptHello(h, nodeB, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.AcceptHello(h, nodeB, t0.Add(time.Second)); !errors.Is(err, ErrReplay) {
		t.Fatalf("replayed hello: %v", err)
	}
	m, _ := s.Bundle(r.ServerNonce, []byte("x"), t0)
	// A bundle replayed after it was used is refused (the code is used).
	if _, _, err := o.AcceptBundle(m, t0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := o.AcceptBundle(m, t0); !errors.Is(err, ErrUsed) {
		t.Fatalf("replayed bundle: %v", err)
	}
	// A retry replayed is refused.
	rt := s.Retry(t0)
	if err := o.AcceptRetry(rt, t0); err != nil {
		t.Fatal(err)
	}
	if err := o.AcceptRetry(rt, t0); !errors.Is(err, ErrReplay) {
		t.Fatalf("replayed retry: %v", err)
	}
}

func TestBundleNeedsAServerNonce(t *testing.T) {
	o := offer(t)
	s := sender(t, o.Code, fpB)
	m, _ := s.Bundle("made-up", []byte("x"), t0)
	if _, _, err := o.AcceptBundle(m, t0); !errors.Is(err, ErrBadProof) || o.Failures != 1 {
		t.Fatalf("bundle without a hello: %v failures %d", err, o.Failures)
	}
}

func TestExpiry(t *testing.T) {
	o := offer(t)
	s := sender(t, o.Code, fpB)
	late := t0.Add(CodeTTL + time.Second)
	if _, err := o.AcceptHello(s.Hello(nodeA, late), nodeB, late); !errors.Is(err, ErrExpired) || Status(err) != 410 {
		t.Fatalf("expired hello: %v", err)
	}
	if o.State(late) != "expired" || o.ExpiresIn(late) != 0 {
		t.Fatalf("state %s", o.State(late))
	}
	// A hello that was answered just in time cannot be completed later.
	o2 := offer(t)
	s2 := sender(t, o2.Code, fpB)
	r, err := o2.AcceptHello(s2.Hello(nodeA, t0), nodeB, t0)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := s2.Bundle(r.ServerNonce, []byte("x"), late)
	if _, _, err := o2.AcceptBundle(m, late); !errors.Is(err, ErrExpired) {
		t.Fatalf("bundle after expiry: %v", err)
	}
}

func TestStaleTime(t *testing.T) {
	o := offer(t)
	s := sender(t, o.Code, fpB)
	if _, err := o.AcceptHello(s.Hello(nodeA, t0.Add(-ClockSkew-time.Second)), nodeB, t0); !errors.Is(err, ErrStale) {
		t.Fatalf("old hello: %v", err)
	}
}

func TestWrongCodeAndRateLimit(t *testing.T) {
	o := offer(t)
	wrong := NewCode()
	s := sender(t, wrong, fpB)
	for i := 1; i <= MaxFailures; i++ {
		_, err := o.AcceptHello(s.Hello(nodeA, t0), nodeB, t0)
		if !errors.Is(err, ErrBadProof) || Status(err) != 403 {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if !o.Burnt || o.State(t0) != "burnt" {
		t.Fatal("not burnt after MaxFailures")
	}
	// Even the right code is refused now.
	good := sender(t, o.Code, fpB)
	if _, err := o.AcceptHello(good.Hello(nodeA, t0), nodeB, t0); !errors.Is(err, ErrBurnt) {
		t.Fatalf("right code after burn: %v", err)
	}
}

func TestWrongFingerprintDerivesOtherKeys(t *testing.T) {
	o := offer(t)
	other := strings.Replace(fpB, "AA", "AB", 1)
	s := sender(t, o.Code, other)
	if _, err := o.AcceptHello(s.Hello(nodeA, t0), nodeB, t0); !errors.Is(err, ErrBadProof) {
		t.Fatalf("hello with another fingerprint: %v", err)
	}
	// A reply forged by a server without the code fails on node a.
	good := sender(t, o.Code, fpB)
	h := good.Hello(nodeA, t0)
	forged := HelloReply{V: Version, Product: product, Nonce: h.Nonce, ServerNonce: "x", Node: nodeB, MAC: "bad"}
	if err := good.CheckReply(h, forged); !errors.Is(err, ErrBadProof) {
		t.Fatalf("forged reply: %v", err)
	}
}

func TestTamperedBundle(t *testing.T) {
	o := offer(t)
	s := sender(t, o.Code, fpB)
	r, _ := o.AcceptHello(s.Hello(nodeA, t0), nodeB, t0)
	m, _ := s.Bundle(r.ServerNonce, []byte("x"), t0)
	m.Sealed = m.Sealed[:len(m.Sealed)-2] + "AA"
	if _, _, err := o.AcceptBundle(m, t0); !errors.Is(err, ErrBadProof) {
		t.Fatalf("tampered: %v", err)
	}
	if !o.Accepted.IsZero() {
		t.Fatal("accepted a tampered bundle")
	}
}

func TestOtherProduct(t *testing.T) {
	o := offer(t)
	s, _ := NewSender("easyopen5gs", o.Code, fpB)
	if _, err := o.AcceptHello(s.Hello(nodeA, t0), nodeB, t0); !errors.Is(err, ErrVersion) {
		t.Fatalf("other product: %v", err)
	}
}

// joiningNode is node b's HTTP side for the client tests.
type joiningNode struct {
	mu    sync.Mutex
	o     *Offer
	now   func() time.Time
	got   []byte
	tries int
}

func (j *joiningNode) handler() http.Handler {
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, v any, err error) {
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(Status(err))
			_ = json.NewEncoder(w).Encode(map[string]string{"detail": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST "+PathHello, func(w http.ResponseWriter, r *http.Request) {
		var h Hello
		_ = json.NewDecoder(r.Body).Decode(&h)
		j.mu.Lock()
		defer j.mu.Unlock()
		rep, err := j.o.AcceptHello(h, nodeB, j.now())
		write(w, rep, err)
	})
	mux.HandleFunc("POST "+PathBundle, func(w http.ResponseWriter, r *http.Request) {
		var m BundleMsg
		_ = json.NewDecoder(r.Body).Decode(&m)
		j.mu.Lock()
		defer j.mu.Unlock()
		plain, rep, err := j.o.AcceptBundle(m, j.now())
		j.got = plain
		write(w, rep, err)
	})
	mux.HandleFunc("POST "+PathRetry, func(w http.ResponseWriter, r *http.Request) {
		var rt Retry
		_ = json.NewDecoder(r.Body).Decode(&rt)
		j.mu.Lock()
		defer j.mu.Unlock()
		err := j.o.AcceptRetry(rt, j.now())
		if err == nil {
			j.tries++
		}
		write(w, struct{}{}, err)
	})
	mux.HandleFunc("GET "+PathProgress, func(w http.ResponseWriter, r *http.Request) {
		write(w, Progress{Kind: "join", State: StateRunning}, nil)
	})
	return mux
}

func TestClientAgainstPinnedServer(t *testing.T) {
	now := func() time.Time { return t0 }
	j := &joiningNode{now: now}
	srv := httptest.NewTLSServer(j.handler())
	defer srv.Close()
	fp := Fingerprint(srv.Certificate().Raw)
	o, err := NewOffer(product, fp, t0)
	if err != nil {
		t.Fatal(err)
	}
	j.o = o
	ctx := context.Background()

	cs, err := ProbeCertificate(ctx, netip.MustParseAddrPort(srv.Listener.Addr().String()), ProbeTimeout)
	if err != nil || cs.Fingerprint != fp {
		t.Fatalf("probe: %+v %v", cs, err)
	}

	hc, err := PinnedClient(fp, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{Base: srv.URL, HTTP: hc, Sender: sender(t, o.Code, fp), Now: now}
	r, err := c.Hello(ctx, nodeA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SendBundle(ctx, r.ServerNonce, []byte("the bundle")); err != nil {
		t.Fatal(err)
	}
	if string(j.got) != "the bundle" {
		t.Fatalf("node b got %q", j.got)
	}
	if err := c.Retry(ctx); err != nil || j.tries != 1 {
		t.Fatalf("retry: %v %d", err, j.tries)
	}
	if p, err := c.Progress(ctx); err != nil || p.Kind != "join" {
		t.Fatalf("progress %+v %v", p, err)
	}

	// The wrong fingerprint: nothing is sent.
	other := strings.Replace(fp, fp[:2], "00", 1)
	if other == fp {
		other = strings.Replace(fp, fp[:2], "11", 1)
	}
	hc2, _ := PinnedClient(other, 5*time.Second)
	c2 := &Client{Base: srv.URL, HTTP: hc2, Sender: sender(t, o.Code, other), Now: now}
	if _, err := c2.Hello(ctx, nodeA); !errors.Is(err, ErrFingerprint) {
		t.Fatalf("pinned to another fingerprint: %v", err)
	}
	if o.Failures != 0 {
		t.Fatal("a request reached node b through the wrong pin")
	}

	// A used code: the peer error carries the status.
	c3 := &Client{Base: srv.URL, HTTP: hc, Sender: sender(t, o.Code, fp), Now: now}
	_, err = c3.Hello(ctx, nodeA)
	var pe *PeerError
	if !errors.As(err, &pe) || pe.Status != 409 {
		t.Fatalf("hello after use: %v", err)
	}
}

func TestParseTarget(t *testing.T) {
	for in, want := range map[string]string{
		"198.51.100.11":          "198.51.100.11",
		" 198.51.100.11 ":        "198.51.100.11",
		"https://198.51.100.11/": "198.51.100.11",
		"::ffff:198.51.100.11":   "198.51.100.11",
	} {
		got, err := ParseTarget(in)
		if err != nil || got.String() != want {
			t.Errorf("%q: %s %v", in, got, err)
		}
	}
	// No port (the product's port is used), no name, no URL path, nothing empty.
	for _, bad := range []string{"", "198.51.100.11:8443", "198.51.100.11:22", "[2001:db8::1]:443", "core-b.example.net", "core-b.example.net:443", "https://198.51.100.11/x", "user@198.51.100.11"} {
		if _, err := ParseTarget(bad); !errors.Is(err, ErrTarget) {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
}

func TestCheckTarget(t *testing.T) {
	local := []netip.Prefix{
		netip.MustParsePrefix("127.0.0.1/8"),
		netip.MustParsePrefix("198.51.100.10/24"),
		netip.MustParsePrefix("203.0.113.30/32"),
	}
	floating := []netip.Addr{netip.MustParseAddr("203.0.113.40")}
	refused := map[string]string{
		"0.0.0.0":         "unspecified",
		"127.0.0.1":       "loopback",
		"127.8.9.10":      "loopback",
		"169.254.1.1":     "link-local",
		"224.0.0.5":       "link-local", // OSPF's AllSPFRouters: link-local multicast
		"239.1.2.3":       "multicast",
		"255.255.255.255": "the broadcast address",
		"198.51.100.255":  "the broadcast address of 198.51.100.0/24",
		"198.51.100.10":   "own addresses",
		"203.0.113.30":    "own addresses",
		"203.0.113.40":    "service address",
		"::1":             "loopback",
		"fe80::1":         "link-local",
		"ff02::1":         "link-local",
		"2001:db8::1":     "not an IPv4 address",
	}
	for in, why := range refused {
		err := CheckTarget(netip.MustParseAddr(in), local, floating)
		if !errors.Is(err, ErrTarget) || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v, want %q", in, err, why)
		}
	}
	if err := CheckTarget(netip.Addr{}, local, floating); !errors.Is(err, ErrTarget) {
		t.Errorf("no address: %v", err)
	}
	for _, ok := range []string{"198.51.100.11", "198.51.100.0", "203.0.113.31", "192.0.2.11"} {
		if err := CheckTarget(netip.MustParseAddr(ok), local, floating); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	if got := TargetBase(netip.MustParseAddr("198.51.100.11"), 443); got != "https://198.51.100.11" {
		t.Errorf("base %s", got)
	}
	if got := TargetBase(netip.MustParseAddr("198.51.100.11"), 8443); got != "https://198.51.100.11:8443" {
		t.Errorf("base %s", got)
	}
}

func TestProbeIsHandshakeOnly(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	var conns atomic.Int32
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.StartTLS()
	defer srv.Close()
	cs, err := ProbeCertificate(context.Background(), netip.MustParseAddrPort(srv.Listener.Addr().String()), ProbeTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if cs.Fingerprint != Fingerprint(srv.Certificate().Raw) || cs.Subject == "" {
		t.Fatalf("probe: %+v", cs)
	}
	time.Sleep(100 * time.Millisecond)
	if conns.Load() != 1 || requests.Load() != 0 {
		t.Fatalf("connections %d, HTTP requests %d: the probe must send nothing after the handshake", conns.Load(), requests.Load())
	}
}

func TestProbeTimesOut(t *testing.T) {
	// A server that accepts and never answers the handshake.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	start := time.Now()
	_, err = ProbeCertificate(context.Background(), netip.MustParseAddrPort(ln.Addr().String()), 300*time.Millisecond)
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("probe of a silent server: %v after %v", err, time.Since(start))
	}
	if ProbeTimeout != 5*time.Second {
		t.Fatalf("ProbeTimeout %v", ProbeTimeout)
	}
}

func TestRecorder(t *testing.T) {
	r := NewRecorder("adopt", []string{"Check this host", "Databases primary"}, true, func() time.Time { return t0 })
	var last Progress
	r.OnChange = func(p Progress) { last = p }
	_, _ = r.Write([]byte("EasyIMS HA: convert this node into node a (dry run: nothing is changed)\nStep 1/2: Check this host\n  - attached to the upstream router 198.51.100.1\n"))
	_, _ = r.Write([]byte("Step 2/2: Databases primary\n  disrupts: none\n  - would make"))
	_, _ = r.Write([]byte(" the databases primary\n"))
	if last.Title == "" || last.Steps[0].State != "done" || last.Steps[1].State != "running" || len(last.Steps[1].Notes) != 1 || last.Steps[1].Disrupts != "none" {
		t.Fatalf("%+v", last)
	}
	p := r.Finish(nil)
	if p.State != StateDone || p.Steps[1].State != "done" || !p.DryRun {
		t.Fatalf("%+v", p)
	}
	r2 := NewRecorder("join", nil, false, nil)
	_, _ = r2.Write([]byte("Step 1/3: Check\n  FAILED: no key\n"))
	p2 := r2.Finish(errors.New("step 1 (Check): no key"))
	if p2.State != StateFailed || p2.Steps[0].State != "failed" || p2.Error != "no key" {
		t.Fatalf("%+v", p2)
	}
}
