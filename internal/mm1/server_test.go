package mm1

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/mms/pdu"
	"github.com/paulmataruso/easyims/internal/mms/store"
)

const tok = "abcdefghijklmnopqrstuvwxyz"

type fakePhones struct {
	mu     sync.Mutex
	tokens map[string]string
	ips    map[netip.Addr]string
	local  map[string]bool
	seen   []string
}

func (f *fakePhones) ByToken(_ context.Context, t string) (string, error) {
	if m, ok := f.tokens[t]; ok {
		return m, nil
	}
	return "", store.ErrNotFound
}

func (f *fakePhones) ByIP(_ context.Context, a netip.Addr) (string, error) {
	if m, ok := f.ips[a]; ok {
		return m, nil
	}
	return "", store.ErrNotFound
}

func (f *fakePhones) IsLocal(_ context.Context, m string) (bool, error) { return f.local[m], nil }

func (f *fakePhones) Seen(_ context.Context, m, ip, agent string, sent, refused bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, m)
	return nil
}

// upstream records what the MMSC got and answers m-send-conf Ok.
type upstream struct {
	mu   sync.Mutex
	reqs []*http.Request
	body [][]byte
}

func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	u.reqs = append(u.reqs, r)
	u.body = append(u.body, b)
	u.mu.Unlock()
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", mmsMediaType)
		_, _ = w.Write([]byte("retrieved"))
		return
	}
	w.Header().Set("Content-Type", mmsMediaType)
	_, _ = w.Write(pdu.EncodeSendConf("T", pdu.StatusOK, ""))
}

func setup(t *testing.T, mode string) (*Server, *upstream, *fakePhones) {
	t.Helper()
	up := &upstream{}
	ts := httptest.NewServer(up)
	t.Cleanup(ts.Close)
	cfg := &Config{Listen: []string{"127.0.0.1:8002"}, Upstream: ts.URL, Database: Database{Password: "x"},
		Identity:  Identity{Mode: mode, TrustedProxies: []string{"192.0.2.0/24"}},
		Numbering: Numbering{CountryCode: "1", NationalLength: 10, TrunkPrefix: "1", IntlPrefix: "011"},
		Limits:    Limits{MessagesPerHour: 2}}
	cfg.Defaults()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	ph := &fakePhones{tokens: map[string]string{tok: "15551230001"},
		ips:   map[netip.Addr]string{netip.MustParseAddr("10.45.0.7"): "15551230001"},
		local: map[string]bool{"15551230001": true, "15551230002": true, "15551230003": true}}
	s, err := NewServer(cfg, ph, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.seen = func(string, string, string, bool, bool) {}
	return s, up, ph
}

func send(s *Server, path, remote string, body []byte, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "http://mms"+path, bytes.NewReader(body))
	r.RemoteAddr = remote
	r.Header.Set("Content-Type", "application/vnd.wap.mms-message; charset=utf-8")
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func sendReq(to ...string) []byte {
	return pdu.EncodeSendReq(pdu.SendReq{TransactionID: "T1", To: to, Parts: []pdu.Part{{ContentType: "text/plain", Data: []byte("hi")}}})
}

func conf(t *testing.T, w *httptest.ResponseRecorder) *pdu.PDU {
	t.Helper()
	p, err := pdu.Decode(w.Body.Bytes())
	if err != nil || p.Type != pdu.TypeSendConf {
		t.Fatalf("not an m-send-conf (%d %q): %v", w.Code, w.Body.String(), err)
	}
	return p
}

func TestTokenIdentifiesAndStripsClientHeaders(t *testing.T) {
	s, up, _ := setup(t, ModeToken)
	w := send(s, "/mms/"+tok, "10.45.0.9:4000", sendReq("+15551230002/TYPE=PLMN", "5551230003"),
		map[string]string{"X-MSISDN": "+19999999999", "X-WAP-Network-Client-MSISDN": "19999999999"})
	if c := conf(t, w); c.ResponseStatus != pdu.StatusOK {
		t.Fatalf("status %#x", c.ResponseStatus)
	}
	if len(up.reqs) != 1 {
		t.Fatalf("%d upstream requests", len(up.reqs))
	}
	r := up.reqs[0]
	if r.Header.Get("X-MSISDN") != "+15551230001" || r.Header.Get("X-WAP-Network-Client-MSISDN") != "" {
		t.Fatalf("headers %v", r.Header)
	}
	if strings.Contains(r.URL.Path, tok) {
		t.Fatalf("the token went to the MMSC: %s", r.URL.Path)
	}
	st := s.Stats.Snapshot(s.cfg, "v")
	if st.Accepted != 1 || st.Recent[0].Sender != "+15551230001" || st.Recent[0].Via != "token" {
		t.Fatalf("%+v", st)
	}
}

func TestUnknownSenderRefused(t *testing.T) {
	s, up, _ := setup(t, ModeToken)
	for _, path := range []string{"/mms", "/mms/zzzzzzzzzzzzzzzzzzzzzzzzzz", "/mms/" + strings.ToUpper(tok)} {
		w := send(s, path, "10.45.0.9:4000", sendReq("+15551230002"), map[string]string{"X-MSISDN": "+15551230001"})
		if c := conf(t, w); c.ResponseStatus != pdu.StatusPermanentAddressUnresolved || c.TransactionID != "T1" {
			t.Fatalf("%s: %+v", path, c)
		}
	}
	if len(up.reqs) != 0 {
		t.Fatal("an unidentified message reached the MMSC")
	}
}

func TestRecipientsMustBeLocal(t *testing.T) {
	s, up, _ := setup(t, ModeToken)
	for _, to := range [][]string{{"+15551230002", "+447700900000"}, {"someone@example.org"}} {
		w := send(s, "/mms/"+tok, "10.45.0.9:4000", sendReq(to...), nil)
		if c := conf(t, w); c.ResponseStatus != pdu.StatusPermanentAddressUnresolved {
			t.Fatalf("%v: %#x", to, c.ResponseStatus)
		}
	}
	if len(up.reqs) != 0 {
		t.Fatal("refused messages reached the MMSC")
	}
}

func TestStaticIPAndRateLimit(t *testing.T) {
	s, up, _ := setup(t, ModeStaticIP)
	for i := 0; i < 2; i++ {
		if c := conf(t, send(s, "/", "10.45.0.7:1", sendReq("+15551230002"), nil)); c.ResponseStatus != pdu.StatusOK {
			t.Fatalf("message %d: %#x", i, c.ResponseStatus)
		}
	}
	if c := conf(t, send(s, "/", "10.45.0.7:1", sendReq("+15551230002"), nil)); c.ResponseStatus != pdu.StatusTransientFailure {
		t.Fatalf("third message: %#x", c.ResponseStatus)
	}
	// Another address is nobody.
	if c := conf(t, send(s, "/", "10.45.0.8:1", sendReq("+15551230002"), nil)); c.ResponseStatus != pdu.StatusPermanentAddressUnresolved {
		t.Fatalf("unknown address: %#x", c.ResponseStatus)
	}
	if len(up.reqs) != 2 {
		t.Fatalf("%d upstream requests", len(up.reqs))
	}
	// The window slides.
	s.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if c := conf(t, send(s, "/", "10.45.0.7:1", sendReq("+15551230002"), nil)); c.ResponseStatus != pdu.StatusOK {
		t.Fatalf("after an hour: %#x", c.ResponseStatus)
	}
}

func TestTrustedHeader(t *testing.T) {
	s, up, _ := setup(t, ModeTrustedHeader)
	// From a listed proxy the header is kept (normalised, as X-MSISDN).
	if c := conf(t, send(s, "/", "192.0.2.10:1", sendReq("+15551230002"), map[string]string{"X-MSISDN": "5551230001"})); c.ResponseStatus != pdu.StatusOK {
		t.Fatalf("trusted: %#x", c.ResponseStatus)
	}
	if up.reqs[0].Header.Get("X-MSISDN") != "+15551230001" {
		t.Fatal(up.reqs[0].Header)
	}
	// From anywhere else it is ignored.
	if c := conf(t, send(s, "/", "10.45.0.9:1", sendReq("+15551230002"), map[string]string{"X-MSISDN": "+15551230001"})); c.ResponseStatus != pdu.StatusPermanentAddressUnresolved {
		t.Fatalf("untrusted: %#x", c.ResponseStatus)
	}
}

func TestSizeLimitAndContentType(t *testing.T) {
	s, up, _ := setup(t, ModeToken)
	s.cfg.Limits.MaxMessageBytes = 2048
	big := pdu.EncodeSendReq(pdu.SendReq{TransactionID: "T7", To: []string{"+15551230002"},
		Parts: []pdu.Part{{ContentType: "image/png", Data: bytes.Repeat([]byte{1}, 4096)}}})
	if c := conf(t, send(s, "/mms/"+tok, "10.45.0.9:1", big, nil)); c.ResponseStatus != pdu.StatusPermanentContentNotAccepted || c.TransactionID != "T7" {
		t.Fatalf("%+v", c)
	}
	r := httptest.NewRequest(http.MethodPost, "http://mms/mms/"+tok, strings.NewReader("x"))
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusUnsupportedMediaType || len(up.reqs) != 0 {
		t.Fatalf("%d %d", w.Code, len(up.reqs))
	}
}

func TestRetrieveAndNotifyRespPassThrough(t *testing.T) {
	s, up, _ := setup(t, ModeToken)
	r := httptest.NewRequest(http.MethodGet, "http://mms/mms/retrieve?id=abc", nil)
	r.RemoteAddr = "10.45.0.9:1"
	r.Header.Set("X-MSISDN", "+19999999999")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Body.String() != "retrieved" || up.reqs[0].URL.RawQuery != "id=abc" || up.reqs[0].Header.Get("X-MSISDN") != "" {
		t.Fatalf("%q %v", w.Body.String(), up.reqs[0].URL)
	}
	w = send(s, "/mms/"+tok, "10.45.0.9:1", pdu.EncodeNotifyResp("T2"), nil)
	if w.Code != 200 || len(up.reqs) != 2 || up.reqs[1].Header.Get("X-MSISDN") != "+15551230001" {
		t.Fatalf("%d %d", w.Code, len(up.reqs))
	}
}

func TestRedactPath(t *testing.T) {
	if redactPath("/mms/"+tok) != "/mms/…" || redactPath("/mms/retrieve") != "/mms/retrieve" || redactPath("/") != "/" {
		t.Fatal("redaction")
	}
}

func TestNumbering(t *testing.T) {
	n := Numbering{CountryCode: "1", NationalLength: 10, TrunkPrefix: "1", IntlPrefix: "011"}
	for in, want := range map[string]string{"+1 555 123 0001": "15551230001", "5551230001": "15551230001", "15551230001": "15551230001",
		"01144770090000": "44770090000"} {
		if got := n.Normalise(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestParseRejectsUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "mm1.yaml")
	if err := os.WriteFile(p, []byte("listen: [\"10.0.0.1:8002\"]\ndatabase: {password: x}\nnumbering: {country_code: \"1\"}\nbogus: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(p); err == nil {
		t.Fatal("an unknown key was accepted")
	}
	if err := os.WriteFile(p, []byte("listen: [\"10.0.0.1:8002\"]\ndatabase: {password: x}\nnumbering: {country_code: \"1\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Parse(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Identity.Mode != ModeToken || c.Upstream != "http://127.0.0.1:18002" {
		t.Fatalf("%+v", c)
	}
}
