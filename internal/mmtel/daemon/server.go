package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/conf"
	"github.com/paulmataruso/easyims/internal/mmtel/engine"
	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
	"github.com/paulmataruso/easyims/internal/mmtel/store"
	"github.com/paulmataruso/easyims/internal/mmtel/vm"
	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

// Backend is the document store (store.Store in production).
type Backend interface {
	Find(ctx context.Context, identity string) (store.Record, error)
	Get(ctx context.Context, imsi string) (store.Record, error)
	Put(ctx context.Context, c store.Change) (store.Record, error)
	TouchUt(ctx context.Context, imsi, ip, agent string) error
	PutBinding(ctx context.Context, addr, impu, imsi string, expires time.Duration) error
	Bindings(ctx context.Context, addr string) ([]store.Binding, error)
	SweepBindings(ctx context.Context) (int, error)
	All(ctx context.Context, fn func(store.Record) error) error
	Ping(ctx context.Context) error
}

// Directory finds subscribers that have no document yet (pyHSS).
type Directory interface {
	Lookup(ctx context.Context, key string) (imsi, msisdn string, ok bool, err error)
}

// Server holds the daemon's handlers.
type Server struct {
	cfg      Config
	ecfg     engine.Config
	be       Backend
	dir      Directory
	log      *slog.Logger
	m        *metrics
	nonceKey []byte
	limit    *limiter
	subnets  []netip.Prefix
	stats    atomic.Pointer[stats]
	now      func() time.Time
	// calls remembers recent calls' parties for the conference focus;
	// conf and events run conferences (nil while they are off).
	calls  *conf.Calls
	conf   *conf.Controller
	events *conf.Events
	// vm is voicemail (nil while it is off); vmb its database side.
	vm  *vm.Service
	vmb vm.Backend
}

// engineMailbox is the engine's view of a mailbox.
type engineMailbox = engine.Mailbox

type stats struct {
	bindings  int
	documents int
	active    map[string]int
}

// New builds a server.
func New(cfg Config, be Backend, dir Directory, log *slog.Logger) *Server {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Server{cfg: cfg, ecfg: cfg.EngineConfig(), be: be, dir: dir, log: log, m: newMetrics(), now: time.Now}
	s.nonceKey = make([]byte, 32)
	_, _ = rand.Read(s.nonceKey)
	s.limit = newLimiter(cfg.Ut.RateLimit)
	for _, p := range cfg.Ut.TrustedSubnets {
		if pf, err := netip.ParsePrefix(p); err == nil {
			s.subnets = append(s.subnets, pf.Masked())
		}
	}
	s.stats.Store(&stats{active: map[string]int{}})
	if cfg.Conference.Enabled {
		s.calls = conf.NewCalls(12*time.Hour, 100000)
	}
	s.describeMetrics()
	return s
}

// Conference builds the conference focus's controller and events listener
// (ADR-0029); Run starts them.
func (s *Server) Conference() (*conf.Controller, *conf.Events, error) {
	cc := s.cfg.Conference
	ari := &conf.ARI{Base: cc.ARI, User: cc.ARIUser, Password: cc.ARIPassword, App: cc.App}
	ctl := conf.NewController(conf.Config{Domain: s.cfg.Domain, FocusHost: s.cfg.Engine.FocusHost, Endpoint: cc.Endpoint,
		MaxParticipants: cc.MaxParticipants, KeepWithoutCreator: cc.KeepWithoutCreator, JoinTones: cc.JoinTones}, ari, s.calls, s.log)
	ctl.Count = s.m.inc
	ev, err := conf.NewEvents(cc.Events, s.cfg.Engine.FocusHost, ctl, s.calls, s.log)
	if err != nil {
		return nil, nil, fmt.Errorf("conference events %s: %w", cc.Events, err)
	}
	ev.Count = s.m.inc
	ctl.Changed = ev.RoomChanged
	s.conf, s.events = ctl, ev
	return ctl, ev, nil
}

// ---- documents ----

// ProvisionedDocument renders a new subscriber's document.
func ProvisionedDocument(p simservs.Provision) []byte {
	d := simservs.NewDocument(p)
	xcap.Indent(d)
	return xcap.MarshalDocument(d)
}

// resolve finds the record of an identity, creating the provisioned
// document for a subscriber the HSS knows when create is set.
func (s *Server) resolve(ctx context.Context, identity string, create bool) (store.Record, bool, error) {
	rec, err := s.be.Find(ctx, identity)
	if err == nil {
		return rec, true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return rec, false, err
	}
	if !create || s.dir == nil {
		return rec, false, nil
	}
	imsi, msisdn, ok, err := s.dir.Lookup(ctx, store.Key(identity))
	if err != nil || !ok {
		return rec, false, err
	}
	if r, err := s.be.Get(ctx, imsi); err == nil {
		return r, true, nil
	}
	rec, err = s.be.Put(ctx, store.Change{IMSI: imsi, MSISDN: msisdn, Doc: ProvisionedDocument(s.cfg.ProvisionOf()),
		Source: store.SourceProvision, Summary: "Provisioned on the phone's first Ut request"})
	if errors.Is(err, store.ErrConflict) {
		rec, err = s.be.Get(ctx, imsi)
	}
	if err != nil {
		return rec, false, err
	}
	s.m.inc("easyims_mmtel_documents_created_total", "source", "ut")
	return rec, true, nil
}

// ---- Ut ----

// Ut returns the XCAP handler phones reach.
func (s *Server) Ut() http.Handler { return http.HandlerFunc(s.serveUt) }

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(c int) {
	if w.code == 0 {
		w.code = c
	}
	w.ResponseWriter.WriteHeader(c)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func remoteAddr(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, _ := netip.ParseAddr(host)
	return a.Unmap()
}

func writeXCAPError(w http.ResponseWriter, err error) {
	var xe *xcap.Error
	if errors.As(err, &xe) {
		if xe.Status == http.StatusConflict {
			w.Header().Set("Content-Type", xcap.TypeError)
			w.WriteHeader(xe.Status)
			_, _ = w.Write(xe.Body())
			return
		}
		http.Error(w, xe.Phrase, xe.Status)
		return
	}
	var ce *simservs.CheckError
	if errors.As(err, &ce) {
		writeXCAPError(w, xcap.Conflict(ce.Tag, ce.Phrase))
		return
	}
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// trimToAUID drops anything between the XCAP root and the AUID: some
// phones put "XCAP.3gpp.org/" (MediaTek) or an operator path there.
func trimToAUID(p string) string {
	head, tail, hasSel := strings.Cut(p, "/~~/")
	segs := strings.Split(strings.TrimPrefix(head, "/"), "/")
	for i, sg := range segs {
		if strings.EqualFold(sg, simservs.AUID) || strings.EqualFold(sg, "xcap-caps") {
			segs[i] = strings.ToLower(sg)
			out := "/" + strings.Join(segs[i:], "/")
			if hasSel {
				out += "/~~/" + tail
			}
			return out
		}
	}
	return p
}

const maxBody = 64 << 10

func (s *Server) serveUt(w http.ResponseWriter, r *http.Request) {
	start := s.now()
	sw := &statusWriter{ResponseWriter: w}
	src := remoteAddr(r)
	var authBy, xui string
	defer func() {
		code := sw.code
		if code == 0 {
			code = http.StatusOK
		}
		s.m.inc("easyims_mmtel_ut_requests_total", "method", r.Method, "code", strconv.Itoa(code))
		s.log.Info("ut", "src", src.String(), "method", r.Method, "path", r.URL.RequestURI(), "xui", xui,
			"auth", authBy, "code", code, "ms", s.now().Sub(start).Milliseconds(), "ua", r.UserAgent())
	}()
	w = sw
	if !s.limit.allow(src, s.now()) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	p := r.URL.EscapedPath()
	root := strings.TrimRight(s.cfg.Ut.Root, "/")
	if root != "" {
		if !strings.HasPrefix(p, root+"/") {
			http.NotFound(w, r)
			return
		}
		p = p[len(root):]
	}
	ref, err := xcap.ParseRef(trimToAUID(p), r.URL.RawQuery, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	switch {
	case ref.AUID == "xcap-caps" && ref.Global && ref.Doc == "index" && ref.Selector == "":
		switch r.Method {
		case http.MethodGet, http.MethodHead:
		case http.MethodOptions:
			w.Header().Set("Allow", "GET, HEAD, OPTIONS")
			w.WriteHeader(http.StatusOK)
			return
		default:
			w.Header().Set("Allow", "GET, HEAD, OPTIONS")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", xcap.TypeCaps)
		w.Header().Set("ETag", quoteETag(capsETag))
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(len(capsDocument)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(capsDocument)
		}
		return
	case ref.AUID != simservs.AUID || ref.Global || (ref.Doc != simservs.DocName && ref.Doc != "simservs"):
		http.NotFound(w, r)
		return
	}
	xui = ref.XUI
	ctx := r.Context()
	rec, ok, err := s.resolve(ctx, ref.XUI, s.cfg.Ut.AutoCreate)
	if err != nil {
		s.log.Error("ut: subscriber lookup", "xui", ref.XUI, "err", err)
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		// TS 24.623 §5.3.1.2: on 404 the phone retries with another
		// form of its identity.
		http.Error(w, "no such user", http.StatusNotFound)
		return
	}
	method, challenge := s.authenticate(ctx, r, src, rec)
	authBy = method
	s.m.inc("easyims_mmtel_ut_auth_total", "method", orDash(method), "result", authResult(method, challenge))
	if method == "" {
		if challenge != "" {
			w.Header().Set("WWW-Authenticate", challenge)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		http.Error(w, "this address may not manage the user's services", http.StatusForbidden)
		return
	}
	_ = s.be.TouchUt(ctx, rec.IMSI, src.String(), r.UserAgent())
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.utGet(w, r, ref, rec)
	case http.MethodOptions:
		// What this resource allows (RFC 7231 §4.3.7): the document is
		// never deleted, but a node in it can be.
		w.Header().Set("Allow", utAllow)
		w.Header().Set("ETag", quoteETag(rec.ETag))
		w.WriteHeader(http.StatusOK)
	case http.MethodPut, http.MethodDelete:
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil || len(body) > maxBody {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		s.utWrite(w, r, ref, rec, body, method+" "+src.String())
	default:
		w.Header().Set("Allow", utAllow)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// utAllow are the methods the Ut resources accept.
const utAllow = "GET, HEAD, PUT, DELETE, OPTIONS"

func orDash(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func authResult(method, challenge string) string {
	switch {
	case method != "":
		return "ok"
	case challenge != "":
		return "challenge"
	}
	return "denied"
}

func quoteETag(e string) string { return `"` + e + `"` }

// etagMatches reports whether an If-Match / If-None-Match list names etag.
func etagMatches(list, etag string) bool {
	for _, t := range strings.Split(list, ",") {
		t = strings.TrimSpace(t)
		t = strings.TrimPrefix(t, "W/")
		if t == "*" || t == quoteETag(etag) || t == etag {
			return true
		}
	}
	return false
}

func (s *Server) selector(ref xcap.Ref) (xcap.Selector, error) {
	sel, err := xcap.ParseSelector(ref.Selector, ref.NS, simservs.NS, simservs.WellKnown)
	if err != nil {
		return sel, err
	}
	// Samsung asks for TIP/TIR without the simservs step and Sentinel-
	// style clients put the document name in its place.
	if s.cfg.Ut.Lenient && len(sel.Steps) > 0 && sel.Steps[0].Local != "simservs" && sel.Steps[0].Local != "*" {
		sel.Steps = append([]xcap.Step{{Local: "simservs", Space: simservs.NS}}, sel.Steps...)
	}
	return sel, nil
}

func (s *Server) utGet(w http.ResponseWriter, r *http.Request, ref xcap.Ref, rec store.Record) {
	if im := r.Header.Get("If-Match"); im != "" && !etagMatches(im, rec.ETag) {
		http.Error(w, "precondition failed", http.StatusPreconditionFailed)
		return
	}
	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatches(inm, rec.ETag) {
		w.Header().Set("ETag", quoteETag(rec.ETag))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body, ctype := rec.Doc, simservs.MIME
	if ref.Selector != "" {
		doc, err := simservs.ParseDocument(rec.Doc)
		if err != nil {
			s.log.Error("ut: stored document does not parse", "imsi", rec.IMSI, "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		sel, err := s.selector(ref)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		body, ctype, err = xcap.Get(doc, sel, s.cfg.Ut.Lenient)
		if err != nil {
			writeXCAPError(w, err)
			return
		}
	}
	w.Header().Set("ETag", quoteETag(rec.ETag))
	w.Header().Set("Content-Type", ctype)
	// A phone must read the network's copy every time: a rule changed
	// from the GUI or by a dialled code is not in any cache it holds.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}

// apply runs one PUT or DELETE on a copy of the document.
func (s *Server) apply(method string, ref xcap.Ref, doc *xcap.Element, body []byte) (*xcap.Element, bool, string, error) {
	if ref.Selector == "" {
		if method == http.MethodDelete {
			return nil, false, "", &xcap.Error{Status: http.StatusMethodNotAllowed, Phrase: "the services document cannot be deleted"}
		}
		nd, err := simservs.ParseDocument(body)
		if err != nil {
			return nil, false, "", xcap.Conflict("not-well-formed", err.Error())
		}
		return nd, false, "Replaced the whole document", nil
	}
	sel, err := s.selector(ref)
	if err != nil {
		return nil, false, "", &xcap.Error{Status: http.StatusBadRequest, Phrase: err.Error()}
	}
	c := doc.Clone()
	var created bool
	switch {
	case method == http.MethodDelete:
		err = xcap.Delete(c, sel, s.cfg.Ut.Lenient)
	case sel.Term == xcap.TermNamespace:
		err = &xcap.Error{Status: http.StatusMethodNotAllowed, Phrase: "namespace bindings are read-only"}
	case sel.Term == xcap.TermAttribute:
		created, err = xcap.PutAttribute(c, sel, body, s.cfg.Ut.Lenient)
	default:
		created, err = xcap.PutElement(c, sel, body, s.cfg.Ut.Lenient)
	}
	if err != nil {
		return nil, false, "", err
	}
	verb := map[string]string{http.MethodPut: "Set", http.MethodDelete: "Deleted"}[method]
	return c, created, verb + " " + sel.String(), nil
}

func (s *Server) utWrite(w http.ResponseWriter, r *http.Request, ref xcap.Ref, rec store.Record, body []byte, actor string) {
	ctx := r.Context()
	ifMatch, ifNone := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			var err error
			if rec, err = s.be.Get(ctx, rec.IMSI); err != nil {
				http.Error(w, "service unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		if (ifMatch != "" && !etagMatches(ifMatch, rec.ETag)) || (ifNone != "" && etagMatches(ifNone, rec.ETag)) {
			w.Header().Set("ETag", quoteETag(rec.ETag))
			http.Error(w, "precondition failed", http.StatusPreconditionFailed)
			return
		}
		doc, err := simservs.ParseDocument(rec.Doc)
		if err != nil {
			s.log.Error("ut: stored document does not parse", "imsi", rec.IMSI, "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		nd, created, summary, err := s.apply(r.Method, ref, doc, body)
		if err == nil {
			err = simservs.Check(nd, doc, s.cfg.PolicyFor(rec.MSISDN, ref.XUI, rec.IMSI))
		}
		if err != nil {
			s.m.inc("easyims_mmtel_ut_rejected_total", "reason", rejectReason(err))
			writeXCAPError(w, err)
			return
		}
		out := xcap.MarshalDocument(nd)
		if len(out) > xcap.MaxBytes {
			s.m.inc("easyims_mmtel_ut_rejected_total", "reason", "constraint-failure")
			writeXCAPError(w, xcap.Conflict("constraint-failure", "the services document would be too large"))
			return
		}
		if bytes.Equal(out, rec.Doc) {
			w.Header().Set("ETag", quoteETag(rec.ETag))
			w.WriteHeader(http.StatusOK)
			return
		}
		nrec, err := s.be.Put(ctx, store.Change{IMSI: rec.IMSI, Doc: out, DND: rec.DND, Expect: rec.Version,
			Source: store.SourceUt, Actor: actor, Summary: summary})
		if errors.Is(err, store.ErrConflict) {
			if ifMatch != "" {
				http.Error(w, "precondition failed", http.StatusPreconditionFailed)
				return
			}
			continue
		}
		if err != nil {
			s.log.Error("ut: store", "imsi", rec.IMSI, "err", err)
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			return
		}
		for _, svc := range changedServices(doc, nd) {
			s.m.inc("easyims_mmtel_ut_changes_total", "service", svc)
		}
		w.Header().Set("ETag", quoteETag(nrec.ETag))
		if created {
			w.WriteHeader(http.StatusCreated)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		return
	}
	http.Error(w, "the document keeps changing; try again", http.StatusConflict)
}

func rejectReason(err error) string {
	var xe *xcap.Error
	if errors.As(err, &xe) {
		if xe.Tag != "" {
			return xe.Tag
		}
		return strconv.Itoa(xe.Status)
	}
	var ce *simservs.CheckError
	if errors.As(err, &ce) {
		return ce.Tag
	}
	return "error"
}

// changedServices names the services (root children) that differ.
func changedServices(a, b *xcap.Element) []string {
	seen := map[string]string{}
	for _, e := range a.Elements() {
		seen[e.Local] = string(xcap.Marshal(e))
	}
	var out []string
	for _, e := range b.Elements() {
		if seen[e.Local] != string(xcap.Marshal(e)) {
			out = append(out, e.Local)
		}
	}
	return out
}

// capsETag is the caps document's entity tag.
var capsETag = store.ETag(capsDocument)

var capsDocument = []byte(`<?xml version="1.0" encoding="UTF-8"?>
<xcap-caps xmlns="urn:ietf:params:xml:ns:xcap-caps">
  <auids>
    <auid>xcap-caps</auid>
    <auid>` + simservs.AUID + `</auid>
  </auids>
  <extensions/>
  <namespaces>
    <namespace>urn:ietf:params:xml:ns:xcap-caps</namespace>
    <namespace>urn:ietf:params:xml:ns:xcap-error</namespace>
    <namespace>` + simservs.NS + `</namespace>
    <namespace>` + simservs.NSCP + `</namespace>
  </namespaces>
</xcap-caps>
`)

// ---- rate limit ----

type limiter struct {
	mu     sync.Mutex
	per    int
	window time.Time
	counts map[netip.Addr]int
}

func newLimiter(per int) *limiter {
	if per <= 0 {
		per = 120
	}
	return &limiter{per: per, counts: map[netip.Addr]int{}}
}

func (l *limiter) allow(a netip.Addr, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.window) >= time.Minute {
		l.window, l.counts = now, map[netip.Addr]int{}
	}
	l.counts[a]++
	return l.counts[a] <= l.per
}

// ---- control: decisions, registrations, metrics ----

// Control returns the loopback handler for kamailio-tas and Prometheus.
func (s *Server) Control() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/decide", s.serveDecide)
	mux.HandleFunc("POST /v1/register", s.serveRegister)
	s.registerVoicemail(mux)
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		s.m.write(w)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.be.Ping(ctx); err != nil {
			http.Error(w, "database: "+err.Error(), http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.Status(r.Context()))
	})
	return mux
}

// MMTelStatus is the daemon's summary for EasyIMS's health page.
type MMTelStatus struct {
	Database  string         `json:"database"` // "ok" or the error
	Documents int            `json:"documents"`
	Bindings  int            `json:"ut_bindings"`
	Active    map[string]int `json:"active"`
	Decisions float64        `json:"decisions"`
	UtReqs    float64        `json:"ut_requests"`
	UtDenied  float64        `json:"ut_denied"`
	Errors    float64        `json:"decide_errors"`
	// Conference is the focus's state; absent while conferences are off.
	Conference *ConferenceStatus `json:"conference,omitempty"`
	// Voicemail is the voicemail side's state; absent while it is off.
	Voicemail *VoicemailStatus `json:"voicemail,omitempty"`
}

// VoicemailStatus is the voicemail side's state.
type VoicemailStatus struct {
	Mailboxes     int `json:"mailboxes" doc:"Mailboxes turned on"`
	Waiting       int `json:"waiting" doc:"Mailboxes with new messages"`
	Subscriptions int `json:"subscriptions" doc:"Phones subscribed to the message-waiting indication (SIP)"`
}

// ConferenceStatus is the conference focus's state.
type ConferenceStatus struct {
	// Connected says easyims-mmtel reaches the focus over ARI.
	Connected     bool `json:"connected"`
	Conferences   int  `json:"conferences"`
	Participants  int  `json:"participants"`
	Subscriptions int  `json:"subscriptions"`
}

// Status reports the counters EasyIMS shows next to the units.
func (s *Server) Status(ctx context.Context) MMTelStatus {
	st := MMTelStatus{Database: "ok", Active: map[string]int{}}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.be.Ping(cctx); err != nil {
		st.Database = err.Error()
	}
	if p := s.stats.Load(); p != nil {
		st.Documents, st.Bindings = p.documents, p.bindings
		for k, v := range p.active {
			st.Active[k] = v
		}
	}
	st.Decisions = s.m.total("easyims_mmtel_decisions_total", "")
	st.UtReqs = s.m.total("easyims_mmtel_ut_requests_total", "")
	st.UtDenied = s.m.total("easyims_mmtel_ut_auth_total", `result="denied"`)
	st.Errors = s.m.total("easyims_mmtel_decide_errors_total", "")
	if s.conf != nil {
		cs := s.conf.Stats()
		st.Conference = &ConferenceStatus{Connected: cs.Up, Conferences: cs.Conferences, Participants: cs.Participants,
			Subscriptions: s.events.Subscriptions()}
	}
	if s.vm != nil {
		vs := &VoicemailStatus{}
		if all, err := s.vmb.Mailboxes(cctx); err == nil {
			for _, mb := range all {
				if mb.Enabled {
					vs.Mailboxes++
					if mb.New+mb.Urgent > 0 {
						vs.Waiting++
					}
				}
			}
		}
		if s.vm.Notifier != nil {
			vs.Subscriptions = s.vm.Notifier.Subscriptions("")
		}
		st.Voicemail = vs
	}
	return st
}

func (s *Server) subscriberLookup(ctx context.Context) engine.Lookup {
	return func(id string) (engine.Subscriber, bool, error) {
		rec, err := s.be.Find(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			// No services document, but perhaps a mailbox.
			if s.vmb != nil && s.cfg.Voicemail.Enabled {
				if mb, err := s.vmb.FindMailbox(ctx, id); err == nil {
					m, _ := s.mailboxOf(ctx, mb.IMSI)
					return engine.Subscriber{IMSI: mb.IMSI, MSISDN: mb.MSISDN, Mailbox: m}, true, nil
				}
			}
			return engine.Subscriber{}, false, nil
		}
		if err != nil {
			return engine.Subscriber{}, false, err
		}
		doc, err := simservs.ParseDocument(rec.Doc)
		if err != nil {
			return engine.Subscriber{}, false, fmt.Errorf("document of %s: %w", rec.IMSI, err)
		}
		m, _ := s.mailboxOf(ctx, rec.IMSI)
		return engine.Subscriber{IMSI: rec.IMSI, MSISDN: rec.MSISDN, Doc: simservs.Read(doc), DND: rec.DND, Mailbox: m}, true, nil
	}
}

func (s *Server) serveDecide(w http.ResponseWriter, r *http.Request) {
	start := s.now()
	q := r.URL.Query()
	req := engine.Request{
		Case: q.Get("case"), RegState: q.Get("reg"), Served: q.Get("served"), RURI: q.Get("ruri"),
		From: q.Get("from"), PAI: q.Get("pai"), Privacy: q.Get("priv"), History: q.Get("hi"),
		Video: q.Get("video") == "1", CallID: q.Get("cid"),
	}
	d, err := engine.Decide(s.ecfg, req, s.subscriberLookup(r.Context()))
	if err == nil && d.Action == "feature" {
		s.feature(r.Context(), req, &d)
	}
	el := s.now().Sub(start).Seconds()
	s.m.add("easyims_mmtel_decide_seconds_sum", el)
	s.m.inc("easyims_mmtel_decide_seconds_count")
	if err != nil {
		s.m.inc("easyims_mmtel_decide_errors_total")
		s.log.Error("decide", "case", req.Case, "served", req.Served, "callid", req.CallID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.m.inc("easyims_mmtel_decisions_total", "case", req.Case, "action", d.Action, "service", orDash(d.Service))
	s.calls.Record(req.CallID, req.Case, req.Served, req.RURI, req.From, req.PAI)
	if d.Action != "continue" || d.Service != "" {
		s.log.Info("decide", "case", req.Case, "served", req.Served, "callid", req.CallID, "action", d.Action,
			"service", d.Service, "code", d.Code, "target", d.Target, "feature", d.Feature, "ruri", d.RURI, "vm", d.VMMode)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(d)
}

func (s *Server) serveRegister(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	impu := q.Get("impu")
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil || impu == "" {
		http.Error(w, "impu and the UE's REGISTER are required", http.StatusBadRequest)
		return
	}
	addr, exp, ok := ParseEmbeddedRegister(body)
	if !ok {
		s.m.inc("easyims_mmtel_registrations_total", "kind", "unreadable")
		http.Error(w, "the body is not a REGISTER with a contact address", http.StatusBadRequest)
		return
	}
	if v := q.Get("expires"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			exp = n
		}
	}
	imsi := ""
	if rec, err := s.be.Find(r.Context(), impu); err == nil {
		imsi = rec.IMSI
	} else if s.dir != nil {
		if i, _, ok, err := s.dir.Lookup(r.Context(), store.Key(impu)); err == nil && ok {
			imsi = i
		}
	}
	if err := s.be.PutBinding(r.Context(), addr.String(), impu, imsi, time.Duration(exp)*time.Second); err != nil {
		s.log.Error("register", "impu", impu, "err", err)
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	kind := "register"
	if exp == 0 {
		kind = "deregister"
	}
	s.m.inc("easyims_mmtel_registrations_total", "kind", kind)
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"addr":%q,"expires":%d}`+"\n", addr.String(), exp)
}

// ---- metrics ----

func (s *Server) describeMetrics() {
	for name, help := range map[string]string{
		"easyims_mmtel_ut_requests_total":       "Ut (XCAP) requests by method and HTTP status.",
		"easyims_mmtel_ut_auth_total":           "Ut authentication outcomes by method (ims, digest, subnet, none).",
		"easyims_mmtel_ut_changes_total":        "Services changed by phones over Ut.",
		"easyims_mmtel_ut_rejected_total":       "Ut changes refused, by XCAP error condition.",
		"easyims_mmtel_documents_created_total": "Service documents provisioned by the daemon.",
		"easyims_mmtel_decisions_total":         "TAS decisions by session case, action and service.",
		"easyims_mmtel_decide_errors_total":     "TAS decisions that failed (the TAS lets the call continue).",
		"easyims_mmtel_decide_seconds_sum":      "Total time spent deciding, seconds.",
		"easyims_mmtel_decide_seconds_count":    "Number of decisions timed.",
		"easyims_mmtel_registrations_total":     "Third-party REGISTERs received by kind.",
		"easyims_mmtel_feature_codes_total":     "Dialled change codes (*72 …), by feature and result (changed, unchanged, refused, error).",
	} {
		s.m.describe(name, help)
	}
	if s.cfg.Conference.Enabled {
		for name, help := range map[string]string{
			"easyims_mmtel_conferences_created_total": "Conferences created through the factory URI.",
			"easyims_mmtel_conference_joins_total":    "Calls to an existing conference URI, by result (joined, full, unknown).",
			"easyims_mmtel_conference_invites_total":  "Participants the focus dialled for a REFER, by result (answered, busy, declined, no_answer, unavailable, full, bad_target, error).",
			"easyims_mmtel_conference_removals_total": "Participants removed by a REFER.",
			"easyims_mmtel_conference_events_total":   "Requests to the conference events listener, by method and response code.",
			"easyims_mmtel_conference_notifies_total": "NOTIFYs sent, by event package (conference, refer).",
		} {
			s.m.describe(name, help)
		}
		s.m.gauge("easyims_mmtel_conference_up", "1 while easyims-mmtel reaches the conference focus over ARI.", func() []sample {
			if s.conf != nil && s.conf.Up() {
				return []sample{{value: 1}}
			}
			return []sample{{value: 0}}
		})
		s.m.gauge("easyims_mmtel_conferences", "Conferences in progress.", func() []sample {
			if s.conf == nil {
				return []sample{{value: 0}}
			}
			return []sample{{value: float64(s.conf.Stats().Conferences)}}
		})
		s.m.gauge("easyims_mmtel_conference_participants", "Participants connected to conferences.", func() []sample {
			if s.conf == nil {
				return []sample{{value: 0}}
			}
			return []sample{{value: float64(s.conf.Stats().Participants)}}
		})
		s.m.gauge("easyims_mmtel_conference_subscriptions", "Conference event package subscriptions.", func() []sample {
			if s.events == nil {
				return []sample{{value: 0}}
			}
			return []sample{{value: float64(s.events.Subscriptions())}}
		})
	}
	s.m.gauge("easyims_mmtel_up", "1 while easyims-mmtel runs.", func() []sample { return []sample{{value: 1}} })
	s.m.gauge("easyims_mmtel_ut_bindings", "Registered UE addresses that may use Ut without a challenge.", func() []sample {
		return []sample{{value: float64(s.stats.Load().bindings)}}
	})
	s.m.gauge("easyims_mmtel_documents", "Subscribers with a service document.", func() []sample {
		return []sample{{value: float64(s.stats.Load().documents)}}
	})
	s.m.gauge("easyims_mmtel_services_active", "Subscribers with a service active, by service.", func() []sample {
		st := s.stats.Load()
		out := make([]sample, 0, len(activeServices))
		for _, k := range activeServices {
			out = append(out, sample{labels: `service="` + k + `"`, value: float64(st.active[k])})
		}
		return out
	})
}

var activeServices = []string{"cfu", "cfb", "cfnr", "cfnrc", "cfnl", "baic", "acr", "baoc", "boic", "boic_exhc", "oir", "tir", "dnd"}

// refreshStats recomputes the gauges.
func (s *Server) refreshStats(ctx context.Context) error {
	n, err := s.be.SweepBindings(ctx)
	if err != nil {
		return err
	}
	st := &stats{bindings: n, active: map[string]int{}}
	err = s.be.All(ctx, func(rec store.Record) error {
		st.documents++
		doc, err := simservs.ParseDocument(rec.Doc)
		if err != nil {
			return nil
		}
		f := simservs.FormOf(doc)
		cdiv := f.CDIVActive
		for k, on := range map[string]bool{
			"cfu": cdiv && f.CFU.Active, "cfb": cdiv && f.CFB.Active, "cfnr": cdiv && f.CFNR.Active,
			"cfnrc": cdiv && f.CFNRc.Active, "cfnl": cdiv && f.CFNL.Active,
			"baic": f.ICBActive && f.BAIC, "acr": f.ICBActive && f.ACR,
			"baoc": f.OCBActive && f.BAOC, "boic": f.OCBActive && f.BOIC, "boic_exhc": f.OCBActive && f.BOICExHC,
			"oir": f.OIR == "restricted", "tir": f.TIR, "dnd": rec.DND,
		} {
			if on {
				st.active[k]++
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.stats.Store(st)
	return nil
}

// StatsLoop refreshes the gauges every interval until ctx ends.
func (s *Server) StatsLoop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := s.refreshStats(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("statistics", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
