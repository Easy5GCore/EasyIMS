package mm1

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/mms/pdu"
	"github.com/paulmataruso/easyims/internal/mms/store"
)

// Phones is what the front needs from the phones table.
type Phones interface {
	ByToken(ctx context.Context, token string) (string, error)
	ByIP(ctx context.Context, ip netip.Addr) (string, error)
	IsLocal(ctx context.Context, msisdn string) (bool, error)
	Seen(ctx context.Context, msisdn, ip, agent string, sent, refused bool) error
}

// mmsMediaType is the Content-Type of every MM1 request with a PDU.
const mmsMediaType = "application/vnd.wap.mms-message"

// Server is the MMS phone gateway's HTTP handler.
type Server struct {
	cfg     *Config
	phones  Phones
	log     *slog.Logger
	proxy   *httputil.ReverseProxy
	trusted []netip.Prefix
	limiter *limiter
	Stats   *Stats
	now     func() time.Time
	// seen updates the phones table off the request path.
	seen func(msisdn, ip, agent string, sent, refused bool)
}

// NewServer builds the handler.
func NewServer(cfg *Config, phones Phones, log *slog.Logger) (*Server, error) {
	up, err := url.Parse(cfg.Upstream)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, phones: phones, log: log, limiter: newLimiter(cfg.Limits.MessagesPerHour, time.Hour), Stats: newStats(), now: time.Now}
	for _, p := range cfg.Identity.TrustedProxies {
		pf, err := ParsePrefix(p)
		if err != nil {
			return nil, err
		}
		s.trusted = append(s.trusted, pf)
	}
	s.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(up)
			// The MMSC answers POSTs on any path and retrievals by ?id=;
			// the token never leaves the front.
			pr.Out.URL.Path = "/mms"
			if pr.In.Method == http.MethodGet {
				pr.Out.URL.Path = "/mms/retrieve"
			}
			pr.Out.URL.RawPath = ""
			pr.Out.Host = up.Host
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			s.log.Error("mm1: the MMSC is not answering", "err", err)
			s.Stats.upstreamError(err)
			http.Error(w, "MMSC unavailable", http.StatusBadGateway)
		},
	}
	s.seen = func(msisdn, ip, agent string, sent, refused bool) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := phones.Seen(ctx, msisdn, ip, agent, sent, refused); err != nil {
				s.log.Warn("mm1: recording the phone's request", "msisdn", msisdn, "err", err)
			}
		}()
	}
	return s, nil
}

// request is what the access log line says about one request.
type request struct {
	method, path, remote, agent string
	msgType                     string
	tid                         string
	sender                      string
	via                         string
	recipients                  int
	bytes                       int
	status                      int
	result                      string
	reason                      string
}

// redactPath hides a token in the path: /mms/<token> → /mms/…
func redactPath(p string) string {
	if rest, ok := strings.CutPrefix(p, "/mms/"); ok && rest != "retrieve" && rest != "" {
		return "/mms/…"
	}
	return p
}

// tokenOf returns the token of a /mms/<token> path.
func tokenOf(p string) string {
	if rest, ok := strings.CutPrefix(p, "/mms/"); ok && store.ValidToken(rest) {
		return rest
	}
	return ""
}

// ServeHTTP handles one MM1 request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := s.now()
	rq := &request{method: r.Method, path: redactPath(r.URL.Path), agent: r.UserAgent()}
	remote, _ := netip.ParseAddrPort(r.RemoteAddr)
	rq.remote = remote.Addr().Unmap().String()
	sender, via := s.identify(r.Context(), r, remote.Addr().Unmap())
	rq.sender, rq.via = sender, via
	for _, h := range IdentityHeaders {
		r.Header.Del(h)
	}
	r.Header.Del(s.cfg.Identity.Header)
	if sender != "" {
		r.Header.Set("X-MSISDN", "+"+sender)
	}
	rec := &statusRecorder{ResponseWriter: w}
	defer func() {
		rq.status = rec.status
		s.Stats.add(rq)
		s.access(rq, s.now().Sub(start))
	}()
	switch r.Method {
	case http.MethodGet:
		rq.msgType, rq.result = "retrieve", "forwarded"
		r.Body = http.NoBody
		s.proxy.ServeHTTP(rec, r)
		return
	case http.MethodPost:
	default:
		rq.result, rq.reason = "refused", "method"
		http.Error(rec, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mt, mmsMediaType) {
		rq.result, rq.reason = "refused", "content type "+r.Header.Get("Content-Type")
		http.Error(rec, "an MMS PDU ("+mmsMediaType+") is expected", http.StatusUnsupportedMediaType)
		return
	}
	limit := s.cfg.Limits.MaxMessageBytes
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		rq.result, rq.reason = "refused", "body: "+err.Error()
		http.Error(rec, "can't read the request", http.StatusBadRequest)
		return
	}
	rq.bytes = len(body)
	p, derr := pdu.Decode(body)
	if p == nil || p.Type == 0 {
		rq.result, rq.reason = "refused", "not an MMS PDU"
		if derr != nil {
			rq.reason += ": " + derr.Error()
		}
		http.Error(rec, "not an MMS PDU", http.StatusBadRequest)
		return
	}
	rq.msgType, rq.tid = pdu.TypeName(p.Type), p.TransactionID
	rq.recipients = len(p.Recipients())
	if int64(len(body)) > limit {
		// A part of the message was read: enough for the headers.
		s.refuse(rec, rq, p, pdu.StatusPermanentContentNotAccepted, fmt.Sprintf("the message is larger than %d KB", limit/1024))
		return
	}
	switch p.Type {
	case pdu.TypeSendReq, pdu.TypeForwardReq:
		if derr != nil {
			s.refuse(rec, rq, p, pdu.StatusPermanentFormatCorrupt, "the message can't be read")
			return
		}
		if sender == "" {
			s.refuse(rec, rq, p, pdu.StatusPermanentAddressUnresolved, "the sender is not known to this network (MMSC URL or address not set up)")
			return
		}
		if why, st := s.checkRecipients(r.Context(), p); why != "" {
			s.refuse(rec, rq, p, st, why)
			return
		}
		if !s.limiter.allow(sender, s.now()) {
			s.refuse(rec, rq, p, pdu.StatusTransientFailure, fmt.Sprintf("more than %d messages in an hour; try again later", s.cfg.Limits.MessagesPerHour))
			return
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Header.Del("Transfer-Encoding")
	if p.Type == pdu.TypeSendReq || p.Type == pdu.TypeForwardReq {
		s.forwardSend(rec, r, rq)
		return
	}
	rq.result = "forwarded"
	if sender != "" {
		s.seen(sender, rq.remote, rq.agent, false, false)
	}
	s.proxy.ServeHTTP(rec, r)
}

// forwardSend passes a message on and reads the MMSC's m-send-conf to
// count it accepted or refused.
func (s *Server) forwardSend(w http.ResponseWriter, r *http.Request, rq *request) {
	proxy := *s.proxy
	proxy.ModifyResponse = func(resp *http.Response) error {
		b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if err != nil {
			return err
		}
		resp.Body = io.NopCloser(bytes.NewReader(b))
		resp.ContentLength = int64(len(b))
		resp.Header.Del("Transfer-Encoding")
		rq.result = "accepted"
		if resp.StatusCode/100 != 2 {
			rq.result, rq.reason = "failed", fmt.Sprintf("MMSC answered %d: %s", resp.StatusCode, strings.TrimSpace(firstLine(b)))
			return nil
		}
		if c, err := pdu.Decode(b); err == nil && c.Type == pdu.TypeSendConf && c.ResponseStatus != pdu.StatusOK && c.ResponseStatus != 0 {
			rq.result, rq.reason = "failed", "MMSC: "+pdu.StatusName(c.ResponseStatus)
			if c.ResponseText != "" {
				rq.reason += " (" + c.ResponseText + ")"
			}
		}
		return nil
	}
	proxy.ServeHTTP(w, r)
	s.seen(rq.sender, rq.remote, rq.agent, rq.result == "accepted", rq.result != "accepted")
}

func firstLine(b []byte) string {
	s := string(b)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// refuse answers a message with an m-send-conf error, as phones expect.
func (s *Server) refuse(w http.ResponseWriter, rq *request, p *pdu.PDU, status byte, why string) {
	rq.result, rq.reason = "refused", why
	if rq.sender != "" {
		s.seen(rq.sender, rq.remote, rq.agent, false, true)
	}
	if p.Type != pdu.TypeSendReq && p.Type != pdu.TypeForwardReq {
		http.Error(w, why, http.StatusRequestEntityTooLarge)
		return
	}
	w.Header().Set("Content-Type", mmsMediaType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pdu.EncodeSendConf(p.TransactionID, status, why))
}

// checkRecipients refuses addresses that are not numbers of this network
// (there is no MM4 or MM3 yet) and messages to too many people.
func (s *Server) checkRecipients(ctx context.Context, p *pdu.PDU) (string, byte) {
	rs := p.Recipients()
	if len(rs) == 0 {
		return "the message has no recipient", pdu.StatusPermanentAddressUnresolved
	}
	if len(rs) > s.cfg.Limits.MaxRecipients {
		return fmt.Sprintf("more than %d recipients", s.cfg.Limits.MaxRecipients), pdu.StatusPermanentServiceDenied
	}
	for _, a := range rs {
		n := pdu.Number(a)
		if strings.Contains(n, "@") {
			return "e-mail recipients are not supported", pdu.StatusPermanentAddressUnresolved
		}
		m := s.cfg.Numbering.Normalise(n)
		if m == "" {
			return fmt.Sprintf("recipient %q is not a number", n), pdu.StatusPermanentAddressUnresolved
		}
		ok, err := s.phones.IsLocal(ctx, m)
		if err != nil {
			s.log.Error("mm1: checking a recipient", "err", err)
			return "the subscriber list is not available", pdu.StatusTransientFailure
		}
		if !ok {
			return fmt.Sprintf("%s is not a subscriber of this network", n), pdu.StatusPermanentAddressUnresolved
		}
	}
	return "", 0
}

// identify finds the sender by the site's identity mode; "" when unknown.
func (s *Server) identify(ctx context.Context, r *http.Request, remote netip.Addr) (msisdn, via string) {
	var err error
	switch s.cfg.Identity.Mode {
	case ModeToken:
		tok := tokenOf(r.URL.Path)
		if tok == "" {
			return "", ""
		}
		msisdn, err = s.phones.ByToken(ctx, tok)
		via = "token"
	case ModeStaticIP:
		if !remote.IsValid() {
			return "", ""
		}
		msisdn, err = s.phones.ByIP(ctx, remote)
		via = "address"
	case ModeTrustedHeader:
		if !s.isTrusted(remote) {
			return "", ""
		}
		v := strings.TrimSpace(r.Header.Get(s.cfg.Identity.Header))
		if v == "" {
			return "", ""
		}
		m := s.cfg.Numbering.Normalise(pdu.Number(v))
		ok, lerr := s.phones.IsLocal(ctx, m)
		if lerr != nil || !ok {
			err = lerr
			if err == nil {
				err = store.ErrNotFound
			}
		}
		msisdn, via = m, "header"
	}
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Error("mm1: looking up the sender", "mode", s.cfg.Identity.Mode, "err", err)
		}
		return "", ""
	}
	return msisdn, via
}

func (s *Server) isTrusted(a netip.Addr) bool {
	for _, p := range s.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func (s *Server) access(rq *request, d time.Duration) {
	lvl := slog.LevelInfo
	if rq.result == "refused" || rq.result == "failed" {
		lvl = slog.LevelWarn
	}
	attrs := []any{"remote", rq.remote, "method", rq.method, "path", rq.path, "type", rq.msgType, "status", rq.status,
		"result", rq.result, "bytes", rq.bytes, "ms", d.Milliseconds()}
	if rq.tid != "" {
		attrs = append(attrs, "transaction", rq.tid)
	}
	if rq.sender != "" {
		attrs = append(attrs, "sender", "+"+rq.sender, "identified_by", rq.via)
	}
	if rq.recipients > 0 {
		attrs = append(attrs, "recipients", rq.recipients)
	}
	if rq.reason != "" {
		attrs = append(attrs, "reason", rq.reason)
	}
	if rq.agent != "" {
		attrs = append(attrs, "agent", rq.agent)
	}
	s.log.Log(context.Background(), lvl, "mm1 request", attrs...)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(c int) {
	if r.status == 0 {
		r.status = c
	}
	r.ResponseWriter.WriteHeader(c)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// limiter allows n messages per sender in a sliding window.
type limiter struct {
	mu     sync.Mutex
	n      int
	window time.Duration
	sent   map[string][]time.Time
}

func newLimiter(n int, window time.Duration) *limiter {
	return &limiter{n: n, window: window, sent: map[string][]time.Time{}}
}

func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := now.Add(-l.window)
	ts := l.sent[key]
	i := 0
	for i < len(ts) && !ts[i].After(cut) {
		i++
	}
	ts = ts[i:]
	if len(ts) >= l.n {
		l.sent[key] = ts
		return false
	}
	l.sent[key] = append(ts, now)
	if len(l.sent) > 10000 {
		for k, v := range l.sent {
			if len(v) == 0 || !v[len(v)-1].After(cut) {
				delete(l.sent, k)
			}
		}
	}
	return true
}
