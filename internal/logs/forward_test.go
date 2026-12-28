package logs

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/configengine"
)

/* ---------- local syslog listeners ---------- */

// sink collects the messages a local listener received.
type sink struct {
	mu   sync.Mutex
	msgs []string
	addr string
	port int
}

func (s *sink) add(m string) {
	s.mu.Lock()
	s.msgs = append(s.msgs, m)
	s.mu.Unlock()
}

func (s *sink) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.msgs)
}

func (s *sink) waitFor(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if g := s.got(); len(g) >= n {
			return g
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("received %d messages, want %d", len(s.got()), n)
	return nil
}

func splitAddr(t *testing.T, a string) (string, int) {
	h, p, err := net.SplitHostPort(a)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(p)
	return h, n
}

func startUDP(t *testing.T) *sink {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	s := &sink{addr: pc.LocalAddr().String()}
	_, s.port = splitAddr(t, s.addr)
	go func() {
		buf := make([]byte, 65536)
		for {
			n, _, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			s.add(string(buf[:n]))
		}
	}()
	return s
}

// readOctetCounted parses RFC 6587 octet-counted frames.
func readOctetCounted(r io.Reader, s *sink) { readFrames(r, s, 0) }

// readFrames reads at most max frames (0: until the stream ends).
func readFrames(r io.Reader, s *sink, max int) {
	br := bufio.NewReader(r)
	for i := 0; max == 0 || i < max; i++ {
		lenStr, err := br.ReadString(' ')
		if err != nil {
			return
		}
		n, err := strconv.Atoi(strings.TrimSuffix(lenStr, " "))
		if err != nil {
			s.add("BAD FRAME " + lenStr)
			return
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(br, buf); err != nil {
			return
		}
		s.add(string(buf))
	}
}

func startStream(t *testing.T, tlsCfg *tls.Config) (*sink, net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if tlsCfg != nil {
		ln = tls.NewListener(ln, tlsCfg)
	}
	t.Cleanup(func() { ln.Close() })
	s := &sink{addr: ln.Addr().String()}
	_, s.port = splitAddr(t, s.addr)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				readOctetCounted(c, s)
			}()
		}
	}()
	return s, ln
}

type pki struct {
	caPEM, serverCert, serverKey, clientCert, clientKey string
	pool                                                *x509.CertPool
	otherCAPEM                                          string
}

func newCert(t *testing.T, tmpl, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey, string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if parent == nil {
		parent, parentKey = tmpl, key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	kd, _ := x509.MarshalECPrivateKey(key)
	return cert, key,
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}))
}

func newPKI(t *testing.T) *pki {
	t.Helper()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	caCert, caKey, caPEM, _ := newCert(t, ca, nil, nil)
	srv := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "syslog.test"}, DNSNames: []string{"syslog.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	_, _, srvCert, srvKey := newCert(t, srv, caCert, caKey)
	cli := &x509.Certificate{SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "easyims"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	_, _, cliCert, cliKey := newCert(t, cli, caCert, caKey)
	other := &x509.Certificate{SerialNumber: big.NewInt(9), Subject: pkix.Name{CommonName: "other ca"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	_, _, otherPEM, _ := newCert(t, other, nil, nil)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(caPEM))
	return &pki{caPEM: caPEM, serverCert: srvCert, serverKey: srvKey, clientCert: cliCert, clientKey: cliKey, pool: pool, otherCAPEM: otherPEM}
}

func (p *pki) serverConfig(t *testing.T, requireClient bool) *tls.Config {
	pair, err := tls.X509KeyPair([]byte(p.serverCert), []byte(p.serverKey))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	if requireClient {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = p.pool
	}
	return cfg
}

/* ---------- a journal in memory ---------- */

// memJournal implements Source over a slice, with the agent's semantics for
// the parts forwarding uses (After/Since, Limit, CountOnly, Reverse, trailer).
type memJournal struct {
	mu      sync.Mutex
	entries []agentapi.LogEntry
	hidden  map[string]bool // examined but filtered out (foreign kernel messages)
}

func (j *memJournal) add(unit string, prio int, msg string) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := len(j.entries)
	c := fmt.Sprintf("s=1;i=%x", n+1)
	j.entries = append(j.entries, agentapi.LogEntry{
		TS: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Second), Cursor: c,
		Unit: unit, Priority: prio, Facility: 3, Ident: "test", PID: "42", Message: msg,
	})
	return c
}

func (j *memJournal) Logs(ctx context.Context, q agentapi.LogQuery, fn func(agentapi.LogEntry) error) (*agentapi.LogEnd, error) {
	j.mu.Lock()
	all := slices.Clone(j.entries)
	j.mu.Unlock()
	if q.Reverse {
		slices.Reverse(all)
	}
	start := 0
	if q.After != "" {
		start = slices.IndexFunc(all, func(e agentapi.LogEntry) bool { return e.Cursor == q.After }) + 1
	}
	end := &agentapi.LogEnd{Done: true}
	for _, e := range all[start:] {
		if q.After == "" && !q.Reverse && e.TS.Before(q.Since) {
			continue
		}
		if !slices.Contains(q.Units, e.Unit) || e.Priority > q.MaxPriority {
			continue
		}
		end.Scanned++
		end.Cursor = e.Cursor
		if j.hidden[e.Cursor] {
			continue
		}
		end.Matched++
		if !q.CountOnly {
			if err := fn(e); err != nil {
				return nil, err
			}
		}
		if end.Matched >= q.Limit {
			end.Done = false
			break
		}
	}
	return end, nil
}

type fixture struct {
	src     *memJournal
	catalog *Catalog
	dest    Destination
	sender  *Sender
	saved   []Progress
	failNth int // fail the n-th Save (1-based), 0 = never
	saves   int
	check   bool
	opts    MsgOptions
}

func newFixture(t *testing.T, cfg SenderConfig, opts MsgOptions) *fixture {
	t.Helper()
	f := &fixture{
		src: &memJournal{hidden: map[string]bool{}}, catalog: NewCatalog(configengine.DefaultComponents()),
		dest:   Destination{ID: 1, DestinationConfig: DestinationConfig{Name: "test", MaxBacklog: 1000}, startAt: time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC)},
		sender: NewSender(cfg),
	}
	t.Cleanup(f.sender.Close)
	f.opts = opts
	return f
}

func (f *fixture) forward(t *testing.T) (RunResult, error) {
	t.Helper()
	job := ForwardJob{
		Dest:  f.dest,
		Query: agentapi.LogQuery{Units: []string{"kamailio-pcscf.service", "pyhss-hss.service"}, MaxPriority: 6},
		Host:  "ims01", Opts: f.opts, Send: f.sender.Send, CheckBacklog: f.check,
		Save: func(_ context.Context, p Progress) error {
			f.saves++
			if f.saves == f.failNth {
				return errors.New("database went away")
			}
			f.saved = append(f.saved, p)
			f.dest.cursor = p.Cursor
			return nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return Forward(ctx, f.src, f.catalog, job)
}

/* ---------- message formats ---------- */

func TestEncodeFormats(t *testing.T) {
	l := testLine(0, "first\nsecond")
	l.Function = "pcscf"
	got := string(MsgOptions{Format: MsgRFC5424, Facility: -1}.Encode("ims 01", l))
	want := `<28>1 2026-12-10T22:48:50.123456Z ims_01 kamailio 1234 pcscf [easyims@32473 component="pcscf" unit="kamailio-pcscf.service"] first` + "\nsecond"
	if got != want {
		t.Errorf("5424:\n got %q\nwant %q", got, want)
	}
	// Facility override: local0 (16) * 8 + warning (4) = 132.
	if g := string(MsgOptions{Format: MsgRFC5424, Facility: 16, AppName: "ims", Hostname: "edge"}.Encode("x", l)); !strings.HasPrefix(g, "<132>1 2026-12-10T22:48:50.123456Z edge ims 1234 pcscf ") {
		t.Errorf("overrides: %q", g)
	}
	got = string(MsgOptions{Format: MsgRFC3164, Facility: -1}.Encode("ims01", l))
	if want := `<28>Dec 10 22:48:50 ims01 kamailio[1234]: first\nsecond`; got != want {
		t.Errorf("3164:\n got %q\nwant %q", got, want)
	}
	var rec map[string]any
	js := MsgOptions{Format: MsgJSON, Facility: 16}.Encode("ims01", l)
	if err := json.Unmarshal(js, &rec); err != nil {
		t.Fatalf("json: %v: %s", err, js)
	}
	if bytes.Contains(js, []byte("\n")) {
		t.Errorf("a JSON message is one line: %q", js)
	}
	for k, w := range map[string]any{"timestamp": "2026-12-10T22:48:50.123456Z", "host": "ims01", "app": "kamailio", "component": "pcscf",
		"unit": "kamailio-pcscf.service", "severity": "warning", "severity_code": float64(4), "facility": "local0", "message": "first\nsecond"} {
		if rec[k] != w {
			t.Errorf("json %s = %v, want %v", k, rec[k], w)
		}
	}
	if f, _ := rec["fields"].(map[string]any); f["pid"] != "1234" || f["ident"] != "kamailio" {
		t.Errorf("fields %v", rec["fields"])
	}
	// No ident: the unit names the program; no unit: the kernel.
	k := Line{LogEntry: agentapi.LogEntry{TS: time.Unix(0, 0), Kernel: true, Priority: 6, Facility: 0, Message: "drop"}, Function: "firewall"}
	if g := string(MsgOptions{Format: MsgRFC5424, Facility: -1}.Encode("h", k)); !strings.HasPrefix(g, "<6>1 1970-01-01T00:00:00.000000Z h kernel - firewall ") {
		t.Errorf("kernel: %q", g)
	}
	u := Line{LogEntry: agentapi.LogEntry{TS: time.Unix(0, 0), Unit: "pyhss-hss.service", Priority: 3, Facility: -1, Message: "x"}}
	if g := string(MsgOptions{Format: MsgRFC5424, Facility: -1}.Encode("h", u)); !strings.HasPrefix(g, "<27>1 1970-01-01T00:00:00.000000Z h pyhss-hss - - ") {
		t.Errorf("unit app: %q", g)
	}
}

func TestEncodeTruncatesOnACharacterBoundary(t *testing.T) {
	l := testLine(0, strings.Repeat("é", 50))
	for _, f := range []string{MsgRFC5424, MsgRFC3164, MsgJSON} {
		m := MsgOptions{Format: f, Facility: -1, MaxMessage: 11}.Encode("h", l)
		if !bytes.Contains(m, []byte(strings.Repeat("é", 5))) || bytes.Contains(m, []byte(strings.Repeat("é", 6))) {
			t.Errorf("%s: %q", f, m)
		}
	}
	if m := (MsgOptions{Format: MsgJSON, Facility: -1, MaxMessage: 11}).Encode("h", l); !bytes.Contains(m, []byte(`"truncated":true`)) {
		t.Errorf("json says it was cut: %s", m)
	}
}

func TestFrame(t *testing.T) {
	var b bytes.Buffer
	Frame(&b, []byte("<14>1 x"))
	Frame(&b, []byte("é"))
	if b.String() != "7 <14>1 x2 é" {
		t.Errorf("%q", b.String())
	}
}

/* ---------- forwarding over UDP, TCP and TLS ---------- */

func fill(j *memJournal, n int) []string {
	var want []string
	for i := range n {
		msg := fmt.Sprintf("message %d", i)
		unit := "kamailio-pcscf.service"
		if i%2 == 1 {
			unit = "pyhss-hss.service"
		}
		j.add(unit, 6, msg)
		want = append(want, msg)
	}
	return want
}

func messagesOf(t *testing.T, got []string) []string {
	var out []string
	for _, g := range got {
		if i := strings.Index(g, "] "); strings.HasPrefix(g, "<") && i > 0 {
			out = append(out, g[i+2:])
			continue
		}
		t.Fatalf("unexpected message %q", g)
	}
	return out
}

func TestForwardUDP(t *testing.T) {
	s := startUDP(t)
	host, _ := splitAddr(t, s.addr)
	f := newFixture(t, SenderConfig{Transport: TransportUDP, Host: host, Port: s.port}, MsgOptions{Format: MsgRFC5424, Facility: 16, MaxMessage: MaxMessageFor(TransportUDP)})
	want := fill(f.src, 5)
	res, err := f.forward(t)
	if err != nil || res.Lines != 5 {
		t.Fatalf("%+v %v", res, err)
	}
	got := s.waitFor(t, 5)
	if !slices.Equal(messagesOf(t, got), want) {
		t.Errorf("got %q", got)
	}
	if !strings.HasPrefix(got[0], "<134>1 ") {
		t.Errorf("local0 facility expected: %q", got[0])
	}
	// Nothing new: nothing sent, and the next entries follow on.
	if res, err := f.forward(t); err != nil || res.Lines != 0 {
		t.Fatalf("idle run: %+v %v", res, err)
	}
	f.src.add("kamailio-pcscf.service", 6, "later")
	if res, _ := f.forward(t); res.Lines != 1 {
		t.Fatalf("%+v", res)
	}
	if g := s.waitFor(t, 6); !strings.HasSuffix(g[5], "later") {
		t.Errorf("%q", g)
	}
}

func TestForwardTCPOctetCountingAndFilters(t *testing.T) {
	s, _ := startStream(t, nil)
	host, _ := splitAddr(t, s.addr)
	f := newFixture(t, SenderConfig{Transport: TransportTCP, Host: host, Port: s.port}, MsgOptions{Format: MsgJSON, Facility: -1, MaxMessage: 8192})
	f.src.add("kamailio-pcscf.service", 6, "info line\nwith a second line")
	f.src.add("kamailio-pcscf.service", 7, "debug is below the minimum severity")
	f.src.add("sshd.service", 3, "not an EasyIMS source")
	f.src.add("pyhss-hss.service", 3, "error line")
	res, err := f.forward(t)
	if err != nil || res.Lines != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	got := s.waitFor(t, 2)
	var a, b map[string]any
	if json.Unmarshal([]byte(got[0]), &a) != nil || json.Unmarshal([]byte(got[1]), &b) != nil {
		t.Fatalf("not JSON: %q", got)
	}
	if a["message"] != "info line\nwith a second line" || b["message"] != "error line" || b["severity"] != "err" || b["component"] != "hss" {
		t.Errorf("%v %v", a, b)
	}
}

func TestForwardBatchesAcrossRuns(t *testing.T) {
	s, _ := startStream(t, nil)
	host, _ := splitAddr(t, s.addr)
	f := newFixture(t, SenderConfig{Transport: TransportTCP, Host: host, Port: s.port}, MsgOptions{Format: MsgRFC3164, Facility: 16, MaxMessage: 8192})
	want := fill(f.src, batchMaxLines+250)
	res, err := f.forward(t)
	if err != nil || res.Lines != len(want) {
		t.Fatalf("%+v %v", res, err)
	}
	if len(f.saved) != 2 {
		t.Errorf("two batches expected, saved %d", len(f.saved))
	}
	got := s.waitFor(t, len(want))
	for i, g := range got {
		if !strings.HasSuffix(g, want[i]) || !strings.HasPrefix(g, "<134>Dec 10 ") {
			t.Fatalf("message %d: %q", i, g)
		}
	}
}

func TestForwardReconnectsAfterServerRestart(t *testing.T) {
	s, ln := startStream(t, nil)
	host, port := splitAddr(t, s.addr)
	f := newFixture(t, SenderConfig{Transport: TransportTCP, Host: host, Port: port}, MsgOptions{Format: MsgRFC5424, Facility: 16})
	f.src.add("kamailio-pcscf.service", 6, "one")
	if _, err := f.forward(t); err != nil {
		t.Fatal(err)
	}
	s.waitFor(t, 1)
	// The receiver goes away: the next run fails, keeps its place and
	// counts the backlog; nothing is lost.
	ln.Close()
	// Closing the listener doesn't close the accepted connection: drop it
	// the way a restart would.
	f.sender.Close()
	f.src.add("kamailio-pcscf.service", 6, "two")
	f.src.add("kamailio-pcscf.service", 6, "three")
	res, err := f.forward(t)
	if err == nil {
		t.Fatal("sending to a closed port should fail")
	}
	if !res.BacklogKnown || res.Backlog != 2 {
		t.Errorf("backlog after the failure: %+v", res)
	}
	// It comes back on the same port.
	ln2, err := net.Listen("tcp", s.addr)
	if err != nil {
		t.Skipf("port taken meanwhile: %v", err)
	}
	t.Cleanup(func() { ln2.Close() })
	go func() {
		for {
			c, err := ln2.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); readOctetCounted(c, s) }()
		}
	}()
	res, err = f.forward(t)
	if err != nil || res.Lines != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	got := messagesOf(t, s.waitFor(t, 3))
	if !slices.Equal(got, []string{"one", "two", "three"}) {
		t.Errorf("%q", got)
	}
}

func TestForwardDetectsAConnectionClosedByThePeer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	s := &sink{}
	var first sync.Once
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			closeNow := false
			first.Do(func() { closeNow = true })
			if closeNow {
				// The first connection gets one batch, then the peer hangs up.
				go func() { readFrames(c, s, 1); c.Close() }()
				continue
			}
			go func() { defer c.Close(); readOctetCounted(c, s) }()
		}
	}()
	host, port := splitAddr(t, ln.Addr().String())
	f := newFixture(t, SenderConfig{Transport: TransportTCP, Host: host, Port: port}, MsgOptions{Format: MsgRFC3164, Facility: 16})
	f.src.add("kamailio-pcscf.service", 6, "a")
	if _, err := f.forward(t); err != nil {
		t.Fatal(err)
	}
	s.waitFor(t, 1)
	time.Sleep(100 * time.Millisecond) // the FIN arrives
	f.src.add("kamailio-pcscf.service", 6, "b")
	if _, err := f.forward(t); err != nil {
		t.Fatal(err)
	}
	if got := s.waitFor(t, 2); !strings.HasSuffix(got[1], ": b") {
		t.Errorf("%q", got)
	}
}

func TestForwardCrashBeforeCursorSaveRepeatsOnlyTheBatch(t *testing.T) {
	s, _ := startStream(t, nil)
	host, _ := splitAddr(t, s.addr)
	f := newFixture(t, SenderConfig{Transport: TransportTCP, Host: host, Port: s.port}, MsgOptions{Format: MsgRFC3164, Facility: 16})
	fill(f.src, batchMaxLines+10)
	f.failNth = 2 // the second batch is sent but its position is not saved
	if _, err := f.forward(t); err == nil {
		t.Fatal("save failure should surface")
	}
	if f.dest.cursor != f.saved[0].Cursor {
		t.Fatal("cursor must stay at the first batch")
	}
	res, err := f.forward(t)
	if err != nil || res.Lines != 10 {
		t.Fatalf("%+v %v", res, err)
	}
	got := s.waitFor(t, batchMaxLines+20)
	if len(got) != batchMaxLines+20 {
		t.Fatalf("received %d", len(got))
	}
	// Every message arrived; only the interrupted batch (10 lines) twice.
	seen := map[string]int{}
	for _, g := range messagesOf2(got) {
		seen[g]++
	}
	dups := 0
	for i := range batchMaxLines + 10 {
		switch seen[fmt.Sprintf("message %d", i)] {
		case 0:
			t.Fatalf("message %d lost", i)
		case 2:
			dups++
		}
	}
	if dups != 10 {
		t.Errorf("%d duplicates, want 10", dups)
	}
}

func messagesOf2(got []string) []string {
	out := make([]string, len(got))
	for i, g := range got {
		out[i] = g[strings.Index(g, ": ")+2:]
	}
	return out
}

func TestForwardSkipsFilteredEntries(t *testing.T) {
	s := startUDP(t)
	host, _ := splitAddr(t, s.addr)
	f := newFixture(t, SenderConfig{Transport: TransportUDP, Host: host, Port: s.port}, MsgOptions{Format: MsgRFC5424, Facility: 16})
	c := f.src.add("kamailio-pcscf.service", 6, "foreign kernel message")
	f.src.hidden[c] = true
	res, err := f.forward(t)
	if err != nil || res.Lines != 0 || f.dest.cursor != c {
		t.Fatalf("%+v %v cursor %q", res, err, f.dest.cursor)
	}
}

/* ---------- backlog limit ---------- */

func TestForwardDropsTheOldestBeyondTheBacklogLimit(t *testing.T) {
	s, ln := startStream(t, nil)
	host, port := splitAddr(t, s.addr)
	ln.Close()
	f := newFixture(t, SenderConfig{Transport: TransportTCP, Host: host, Port: port}, MsgOptions{Format: MsgRFC3164, Facility: 16})
	f.dest.MaxBacklog = 1000
	fill(f.src, 1500)
	f.check = true
	res, err := f.forward(t)
	if err == nil {
		t.Fatal("destination is down")
	}
	if res.Dropped != 500 || !res.BacklogKnown || res.Backlog != 1000 {
		t.Fatalf("%+v", res)
	}
	// Back up: the newest 1000 arrive, in order, starting at message 500.
	ln2, err := net.Listen("tcp", s.addr)
	if err != nil {
		t.Skipf("port taken: %v", err)
	}
	t.Cleanup(func() { ln2.Close() })
	go func() {
		for {
			c, err := ln2.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); readOctetCounted(c, s) }()
		}
	}()
	res, err = f.forward(t)
	if err != nil || res.Lines != 1000 {
		t.Fatalf("%+v %v", res, err)
	}
	got := messagesOf2(s.waitFor(t, 1000))
	if got[0] != "message 500" || got[999] != "message 1499" {
		t.Errorf("first %q last %q", got[0], got[999])
	}
	var dropped int
	for _, p := range f.saved {
		dropped += p.Dropped
	}
	if dropped != 500 {
		t.Errorf("dropped recorded %d", dropped)
	}
}

/* ---------- TLS ---------- */

func tlsSender(t *testing.T, p *pki, port int, m TLSMaterial) *Sender {
	t.Helper()
	cfg, err := TLSConfig(m, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return NewSender(SenderConfig{Transport: TransportTLS, Host: "127.0.0.1", Port: port, TLS: cfg})
}

func TestForwardTLSWithMutualAuth(t *testing.T) {
	p := newPKI(t)
	s, _ := startStream(t, p.serverConfig(t, true))
	snd := tlsSender(t, p, s.port, TLSMaterial{ServerName: "syslog.test", Verify: true, CAPEM: p.caPEM, CertPEM: p.clientCert, KeyPEM: p.clientKey})
	defer snd.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := snd.Send(ctx, [][]byte{[]byte("<14>1 hello"), []byte("<14>1 second")}); err != nil {
		t.Fatal(err)
	}
	if got := s.waitFor(t, 2); got[0] != "<14>1 hello" || got[1] != "<14>1 second" {
		t.Errorf("%q", got)
	}
	// The connection is reused, and survives the idle probe.
	if err := snd.Send(ctx, [][]byte{[]byte("<14>1 third")}); err != nil {
		t.Fatal(err)
	}
	s.waitFor(t, 3)
}

func TestTLSRejectsWhatItShould(t *testing.T) {
	p := newPKI(t)
	s, _ := startStream(t, p.serverConfig(t, true))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	msg := [][]byte{[]byte("<14>1 x")}
	for name, m := range map[string]TLSMaterial{
		"wrong server name": {ServerName: "other.test", Verify: true, CAPEM: p.caPEM, CertPEM: p.clientCert, KeyPEM: p.clientKey},
		"unknown CA":        {ServerName: "syslog.test", Verify: true, CAPEM: p.otherCAPEM, CertPEM: p.clientCert, KeyPEM: p.clientKey},
		"system roots only": {ServerName: "syslog.test", Verify: true, CertPEM: p.clientCert, KeyPEM: p.clientKey},
	} {
		snd := tlsSender(t, p, s.port, m)
		err := snd.Send(ctx, msg)
		snd.Close()
		if err == nil || !strings.Contains(err.Error(), "certificate") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// No client certificate where the server demands one: the handshake
	// completes on the client side, the server then rejects it; either way
	// nothing is delivered.
	snd := tlsSender(t, p, s.port, TLSMaterial{ServerName: "syslog.test", Verify: true, CAPEM: p.caPEM})
	_ = snd.Send(ctx, msg)
	_ = snd.Send(ctx, msg)
	snd.Close()
	time.Sleep(100 * time.Millisecond)
	if n := len(s.got()); n != 0 {
		t.Errorf("%d messages got through without the client certificate", n)
	}
	// With verification off the unknown CA is tolerated, on purpose.
	snd = tlsSender(t, p, s.port, TLSMaterial{Verify: false, CertPEM: p.clientCert, KeyPEM: p.clientKey})
	defer snd.Close()
	if err := snd.Send(ctx, msg); err != nil {
		t.Errorf("verification off: %v", err)
	}
	s.waitFor(t, 1)
}

func TestTLSConfigErrors(t *testing.T) {
	p := newPKI(t)
	if _, err := TLSConfig(TLSMaterial{CAPEM: "nonsense", Verify: true}, "h"); err == nil {
		t.Error("garbage CA accepted")
	}
	if _, err := TLSConfig(TLSMaterial{CertPEM: p.clientCert, KeyPEM: p.serverKey}, "h"); err == nil {
		t.Error("mismatched certificate and key accepted")
	}
	cfg, err := TLSConfig(TLSMaterial{Verify: true}, "[2001:db8::1]")
	if err != nil || cfg.ServerName != "2001:db8::1" || cfg.MinVersion < tls.VersionTLS12 {
		t.Errorf("%+v %v", cfg, err)
	}
}

/* ---------- configuration ---------- */

func TestDestinationConfigValidate(t *testing.T) {
	c := NewCatalog(configengine.DefaultComponents())
	ok := DestinationConfig{Name: "Central syslog", Host: "logs.example.net", Functions: []string{"pcscf", "hss", "pcscf"}, MaxPriority: 6}
	if err := ok.Validate(c); err != nil {
		t.Fatal(err)
	}
	if ok.Port != 514 || ok.Transport != TransportTCP || ok.Format != MsgRFC5424 || ok.MaxBacklog != 200000 || !slices.Equal(ok.Functions, []string{"pcscf", "hss"}) {
		t.Errorf("normalized %+v", ok)
	}
	for name, mut := range map[string]func(*DestinationConfig){
		"host":        func(d *DestinationConfig) { d.Host = "bad host" },
		"option host": func(d *DestinationConfig) { d.Host = "-oProxyCommand=x" },
		"port":        func(d *DestinationConfig) { d.Port = 70000 },
		"transport":   func(d *DestinationConfig) { d.Transport = "sctp" },
		"format":      func(d *DestinationConfig) { d.Format = "xml" },
		"facility":    func(d *DestinationConfig) { d.Facility = 24 },
		"app name":    func(d *DestinationConfig) { d.AppName = "has space" },
		"hostname":    func(d *DestinationConfig) { d.Hostname = "a b" },
		"priority":    func(d *DestinationConfig) { d.MaxPriority = 8 },
		"function":    func(d *DestinationConfig) { d.Functions = []string{"nope"} },
		"unit":        func(d *DestinationConfig) { d.Units = []string{"sshd.service"} },
		"backlog":     func(d *DestinationConfig) { d.MaxBacklog = 10 },
		"server name": func(d *DestinationConfig) { d.TLSServerName = "a b" },
	} {
		in := ok
		mut(&in)
		if err := in.Validate(c); err == nil {
			t.Errorf("%s: accepted %+v", name, in)
		}
	}
	v6 := ok
	v6.Host = "2001:db8::1"
	if err := v6.Validate(c); err != nil || HostAddr(v6.Host, 514) != "[2001:db8::1]:514" {
		t.Errorf("ipv6 host: %v %s", err, HostAddr(v6.Host, 514))
	}
	u := ok
	u.Functions, u.Units = nil, []string{"kamailio-pcscf.service"}
	if err := u.Validate(c); err != nil {
		t.Errorf("a unit filter: %v", err)
	}
}

func TestCheckTLS(t *testing.T) {
	p := newPKI(t)
	in := DestinationInput{DestinationConfig: DestinationConfig{Transport: TransportTLS}, CAPEM: p.caPEM, ClientCertPEM: p.clientCert, ClientKeyPEM: p.clientKey}
	if ca, cl, err := checkTLS(&in, false, false); err != nil || !ca || !cl {
		t.Errorf("%v %v %v", ca, cl, err)
	}
	// Nothing submitted keeps what is stored; clearing removes it.
	keep := DestinationInput{DestinationConfig: DestinationConfig{Transport: TransportTLS}}
	if ca, cl, err := checkTLS(&keep, true, true); err != nil || !ca || !cl {
		t.Errorf("keep: %v %v %v", ca, cl, err)
	}
	clr := DestinationInput{DestinationConfig: DestinationConfig{Transport: TransportTLS}, ClearCA: true, ClearClient: true}
	if ca, cl, err := checkTLS(&clr, true, true); err != nil || ca || cl {
		t.Errorf("clear: %v %v %v", ca, cl, err)
	}
	for name, bad := range map[string]DestinationInput{
		"cert without key": {DestinationConfig: DestinationConfig{Transport: TransportTLS}, ClientCertPEM: p.clientCert},
		"key without cert": {DestinationConfig: DestinationConfig{Transport: TransportTLS}, ClientKeyPEM: p.clientKey},
		"mismatch":         {DestinationConfig: DestinationConfig{Transport: TransportTLS}, ClientCertPEM: p.clientCert, ClientKeyPEM: p.serverKey},
		"garbage CA":       {DestinationConfig: DestinationConfig{Transport: TransportTLS}, CAPEM: "x"},
		"not TLS":          {DestinationConfig: DestinationConfig{Transport: TransportTCP}, CAPEM: p.caPEM},
	} {
		if _, _, err := checkTLS(&bad, false, false); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// The system function is a valid destination selection, and a destination
// with nothing selected ships the whole journal.
func TestDestinationSystemFunction(t *testing.T) {
	c := NewCatalog(configengine.DefaultComponents())
	d := DestinationConfig{Name: "Central syslog", Host: "logs.example.net", Functions: []string{"system"}, MaxPriority: 6}
	if err := d.Validate(c); err != nil {
		t.Fatal(err)
	}
	if _, _, all, err := c.Resolve(d.Functions, d.Units, true); err != nil || !all {
		t.Errorf("system destination: all=%v err=%v", all, err)
	}
	if _, _, all, err := c.Resolve(nil, nil, true); err != nil || !all {
		t.Errorf("empty destination: all=%v err=%v", all, err)
	}
}
