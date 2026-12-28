package logs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/configengine"
)

// Secrets is the part of the secret store the service uses.
type Secrets interface {
	Get(ctx context.Context, name string) (string, error)
	Put(ctx context.Context, name, value, description string) (bool, error)
	Delete(ctx context.Context, name string) error
}

// Auditor writes audit records.
type Auditor interface {
	Write(ctx context.Context, e audit.Entry) error
}

// Service is central logging: queries, exports, live streams and shipping.
type Service struct {
	src     Source
	store   *Store
	secrets Secrets
	audit   Auditor
	comps   func() []configengine.Component
	log     *slog.Logger
	host    string

	mu      sync.Mutex
	running map[uint64]bool
	workers map[uint64]*worker
	baseCtx context.Context
	kick    chan struct{}
}

// NewService returns the logging service. comps lists the configuration
// components (the source of the function catalog).
func NewService(db *sql.DB, src Source, secrets Secrets, aud Auditor, comps func() []configengine.Component, log *slog.Logger) *Service {
	host, _ := os.Hostname()
	if host == "" {
		host = "easyims"
	}
	return &Service{
		src: src, store: NewStore(db), secrets: secrets, audit: aud, comps: comps, log: log, host: host,
		running: map[uint64]bool{}, workers: map[uint64]*worker{}, baseCtx: context.Background(), kick: make(chan struct{}, 1),
	}
}

// Catalog returns the current function catalog.
func (s *Service) Catalog() *Catalog { return NewCatalog(s.comps()) }

// Host is this appliance's name as written into exported and shipped logs.
func (s *Service) Host() string { return s.host }

// JournalError is a failure reading the journal (reported by the agent).
type JournalError struct{ Msg string }

func (e *JournalError) Error() string { return e.Msg }

// InvalidError is a problem with the caller's input.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

func invalid(err error) error {
	if err == nil {
		return nil
	}
	return &InvalidError{Err: err}
}

// agentQuery turns a filter into an agent query.
func (s *Service) agentQuery(c *Catalog, f Filter) (agentapi.LogQuery, error) {
	if err := f.Validate(); err != nil {
		return agentapi.LogQuery{}, invalid(err)
	}
	units, fw, all, err := c.Resolve(f.Functions, f.Units, false)
	if err != nil {
		return agentapi.LogQuery{}, invalid(err)
	}
	if len(units) == 0 && !fw && !all {
		return agentapi.LogQuery{}, invalid(errors.New("no log source selected"))
	}
	pats, _ := f.Patterns()
	return agentapi.LogQuery{
		Units: units, Firewall: fw, All: all, MaxPriority: f.MaxPriority,
		Since: f.Since, Until: f.Until, Match: pats,
	}, nil
}

// Page is one page of the log view, oldest entry first.
type Page struct {
	Entries []Line `json:"entries"`
	// OlderCursor continues backwards (pass it as before).
	OlderCursor string `json:"older_cursor,omitempty"`
	// NewerCursor continues forwards (pass it as after).
	NewerCursor string `json:"newer_cursor,omitempty"`
	// More is true when there may be more entries in the paging direction.
	More bool `json:"more"`
	// Truncated is true when the search stopped at its scan or time limit.
	Truncated    bool     `json:"truncated,omitempty"`
	Scanned      int      `json:"scanned"`
	SkippedUnits []string `json:"skipped_units,omitempty"`
}

// QueryTimeLimit bounds an interactive query in the agent.
const QueryTimeLimit = 20 * time.Second

// Query returns up to limit entries: the newest ones, those before a
// cursor (scrolling back) or those after a cursor (catching up).
func (s *Service) Query(ctx context.Context, f Filter, before, after string, limit int) (*Page, error) {
	if before != "" && after != "" {
		return nil, invalid(errors.New("use before or after, not both"))
	}
	c := s.Catalog()
	q, err := s.agentQuery(c, f)
	if err != nil {
		return nil, err
	}
	q.Limit = limit
	q.TimeLimit = QueryTimeLimit
	switch {
	case after != "":
		q.After = after
	case before != "":
		q.Before = before
	default:
		q.Reverse = true
	}
	page := &Page{Entries: []Line{}}
	end, err := s.src.Logs(ctx, q, func(e agentapi.LogEntry) error {
		page.Entries = append(page.Entries, Line{LogEntry: e, Function: c.FunctionOf(e)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if end.Error != "" {
		return nil, &JournalError{Msg: end.Error}
	}
	page.More = !end.Done
	page.Truncated = end.Truncated
	page.Scanned = end.Scanned
	page.SkippedUnits = end.SkippedUnits
	if after != "" {
		page.NewerCursor = end.Cursor
		if page.NewerCursor == "" {
			page.NewerCursor = after
		}
		return page, nil
	}
	slices.Reverse(page.Entries)
	page.OlderCursor = end.Cursor
	if n := len(page.Entries); n > 0 {
		page.NewerCursor = page.Entries[n-1].Cursor
	}
	return page, nil
}

// ExportTimeLimit bounds an export.
const ExportTimeLimit = 10 * time.Minute

// Export writes the entries matching f, oldest first: from Since when it's
// set, otherwise the newest limit entries.
func (s *Service) Export(ctx context.Context, f Filter, format string, limit int, w io.Writer) (int, error) {
	c := s.Catalog()
	q, err := s.agentQuery(c, f)
	if err != nil {
		return 0, err
	}
	enc, err := NewEncoder(w, format, s.host)
	if err != nil {
		return 0, invalid(err)
	}
	q.Limit = limit
	q.TimeLimit = ExportTimeLimit
	if f.Since.IsZero() {
		// Find where the newest limit entries start, then read forwards.
		cq := q
		cq.Reverse, cq.CountOnly = true, true
		end, err := s.src.Logs(ctx, cq, func(agentapi.LogEntry) error { return nil })
		if err != nil {
			return 0, err
		}
		if end.Error != "" {
			return 0, &JournalError{Msg: end.Error}
		}
		if end.Matched == 0 || end.Cursor == "" {
			return 0, nil
		}
		q.From = end.Cursor
	}
	n := 0
	end, err := s.src.Logs(ctx, q, func(e agentapi.LogEntry) error {
		n++
		return enc.Write(Line{LogEntry: e, Function: c.FunctionOf(e)})
	})
	if err != nil {
		return n, err
	}
	if end.Error != "" {
		return n, &JournalError{Msg: end.Error}
	}
	if end.Truncated {
		return n, fmt.Errorf("stopped after scanning %d entries; narrow the time range", end.Scanned)
	}
	return n, nil
}

/* ---------- destinations ---------- */

const (
	secretCA   = "tls_ca"
	secretCert = "tls_cert"
	secretKey  = "tls_key"
	pollEvery  = 3 * time.Second
	backoffMin = 3 * time.Second
	backoffMax = time.Minute
)

func secretName(id uint64, part string) string { return fmt.Sprintf("logship.%d.%s", id, part) }

// worker is the in-memory state of one destination's forwarding.
type worker struct {
	sender  *Sender
	version time.Time // the destination's UpdatedAt the sender was built for
	nextAt  time.Time
	backoff time.Duration
	// failing is set after a failed run and on the first one: the backlog is
	// checked against its limit before sending.
	failing bool
	lastErr string
}

func (w *worker) close() {
	if w.sender != nil {
		w.sender.Close()
		w.sender = nil
	}
}

func (s *Service) decorate(d *Destination) *Destination {
	s.mu.Lock()
	d.Status.Running = s.running[d.ID]
	s.mu.Unlock()
	switch {
	case d.NeedsReconfiguration:
		d.Status.State = "needs_reconfiguration"
	case !d.Enabled:
		d.Status.State = "disabled"
	case d.Status.LastError != "" && (d.Status.LastSuccessAt == nil || d.Status.LastErrorAt == nil || d.Status.LastErrorAt.After(*d.Status.LastSuccessAt)):
		d.Status.State = "error"
	case d.Status.LastSuccessAt == nil:
		d.Status.State = "pending"
	default:
		d.Status.State = "ok"
	}
	return d
}

// Destinations lists the destinations.
func (s *Service) Destinations(ctx context.Context) ([]*Destination, error) {
	ds, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range ds {
		s.decorate(d)
	}
	return ds, nil
}

// Destination returns one destination.
func (s *Service) Destination(ctx context.Context, id uint64) (*Destination, error) {
	d, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.decorate(d), nil
}

// checkTLS validates the PEM data of an input and returns what will be stored.
func checkTLS(in *DestinationInput, hadCA, hadClient bool) (hasCA, hasClient bool, err error) {
	hasCA, hasClient = hadCA, hadClient
	if in.ClearCA {
		hasCA = false
	}
	if in.ClearClient {
		hasClient = false
	}
	if in.Transport != TransportTLS && (in.CAPEM != "" || in.ClientCertPEM != "" || in.ClientKeyPEM != "") {
		return false, false, errors.New("a CA bundle and client certificate apply to the TLS transport only")
	}
	if in.CAPEM != "" {
		if _, err := TLSConfig(TLSMaterial{CAPEM: in.CAPEM, Verify: true}, "x"); err != nil {
			return false, false, fmt.Errorf("CA bundle: %w", err)
		}
		hasCA = true
	}
	if (in.ClientCertPEM == "") != (in.ClientKeyPEM == "") {
		return false, false, errors.New("client certificate: give the certificate and its private key together")
	}
	if in.ClientCertPEM != "" {
		if _, err := TLSConfig(TLSMaterial{CertPEM: in.ClientCertPEM, KeyPEM: in.ClientKeyPEM, Verify: true}, "x"); err != nil {
			return false, false, err
		}
		hasClient = true
	}
	return hasCA, hasClient, nil
}

// storeTLS writes the submitted PEM data into the secret store.
func (s *Service) storeTLS(ctx context.Context, id uint64, name string, in DestinationInput) error {
	put := func(part, pem, what string) error {
		if _, err := s.secrets.Put(ctx, secretName(id, part), pem, what+" for log destination "+name); err != nil {
			return fmt.Errorf("store the %s: %w", what, err)
		}
		return nil
	}
	if in.CAPEM != "" {
		if err := put(secretCA, in.CAPEM, "CA bundle"); err != nil {
			return err
		}
	}
	if in.ClientCertPEM != "" {
		if err := put(secretCert, in.ClientCertPEM, "client certificate"); err != nil {
			return err
		}
		if err := put(secretKey, in.ClientKeyPEM, "client private key"); err != nil {
			return err
		}
	}
	if in.ClearCA && in.CAPEM == "" {
		_ = s.secrets.Delete(ctx, secretName(id, secretCA))
	}
	if in.ClearClient && in.ClientCertPEM == "" {
		_ = s.secrets.Delete(ctx, secretName(id, secretCert))
		_ = s.secrets.Delete(ctx, secretName(id, secretKey))
	}
	return nil
}

// CreateDestination stores a destination and its TLS material.
func (s *Service) CreateDestination(ctx context.Context, in DestinationInput) (*Destination, error) {
	if err := in.DestinationConfig.Validate(s.Catalog()); err != nil {
		return nil, invalid(err)
	}
	hasCA, hasClient, err := checkTLS(&in, false, false)
	if err != nil {
		return nil, invalid(err)
	}
	id, err := s.store.Create(ctx, in.DestinationConfig, hasCA, hasClient, time.Now())
	if err != nil {
		return nil, err
	}
	if err := s.storeTLS(ctx, id, in.Name, in); err != nil {
		_ = s.DeleteDestination(context.WithoutCancel(ctx), id)
		return nil, err
	}
	s.poke()
	return s.Destination(ctx, id)
}

// UpdateDestination changes a destination. Empty PEM fields keep what is stored.
func (s *Service) UpdateDestination(ctx context.Context, id uint64, in DestinationInput) (*Destination, error) {
	if err := in.DestinationConfig.Validate(s.Catalog()); err != nil {
		return nil, invalid(err)
	}
	cur, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	hasCA, hasClient, err := checkTLS(&in, cur.HasCA, cur.HasClientCert)
	if err != nil {
		return nil, invalid(err)
	}
	if err := s.storeTLS(ctx, id, in.Name, in); err != nil {
		return nil, err
	}
	if err := s.store.Update(ctx, id, in.DestinationConfig, hasCA, hasClient); err != nil {
		return nil, err
	}
	s.poke()
	return s.Destination(ctx, id)
}

// DeleteDestination removes a destination and its TLS material.
func (s *Service) DeleteDestination(ctx context.Context, id uint64) error {
	err := s.store.Delete(ctx, id)
	for _, p := range []string{secretCA, secretCert, secretKey} {
		_ = s.secrets.Delete(ctx, secretName(id, p))
	}
	s.mu.Lock()
	if w := s.workers[id]; w != nil && !s.running[id] {
		w.close()
		delete(s.workers, id)
	}
	s.mu.Unlock()
	return err
}

// senderConfig loads a destination's TLS material and builds its sender settings.
func (s *Service) senderConfig(ctx context.Context, d *Destination) (SenderConfig, error) {
	cfg := SenderConfig{Transport: d.Transport, Host: d.Host, Port: d.Port}
	if d.Transport != TransportTLS {
		return cfg, nil
	}
	m := TLSMaterial{ServerName: d.TLSServerName, Verify: d.TLSVerify}
	var err error
	if d.HasCA {
		if m.CAPEM, err = s.secrets.Get(ctx, secretName(d.ID, secretCA)); err != nil {
			return cfg, fmt.Errorf("the CA bundle is missing from the secret store (upload it again): %w", err)
		}
	}
	if d.HasClientCert {
		if m.CertPEM, err = s.secrets.Get(ctx, secretName(d.ID, secretCert)); err != nil {
			return cfg, fmt.Errorf("the client certificate is missing from the secret store (upload it again): %w", err)
		}
		if m.KeyPEM, err = s.secrets.Get(ctx, secretName(d.ID, secretKey)); err != nil {
			return cfg, fmt.Errorf("the client key is missing from the secret store (upload it again): %w", err)
		}
	}
	if cfg.TLS, err = TLSConfig(m, d.Host); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (d *Destination) msgOptions() MsgOptions {
	return MsgOptions{Format: d.Format, Facility: d.Facility, AppName: d.AppName, Hostname: d.Hostname,
		MaxMessage: MaxMessageFor(d.Transport)}
}

// TestMessageResult is the outcome of a test message.
type TestMessageResult struct {
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	DurationMS int64  `json:"duration_ms"`
	// Sample is the message that was sent.
	Sample string `json:"sample,omitempty"`
}

// Test sends one test message to the destination and reports the outcome.
// Over UDP only the local send can be confirmed.
func (s *Service) Test(ctx context.Context, id uint64) (*TestMessageResult, error) {
	d, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if d.NeedsReconfiguration {
		return nil, invalid(errors.New("this destination was migrated from SFTP shipping: edit and save it first"))
	}
	start := time.Now()
	res := &TestMessageResult{}
	err = func() error {
		cfg, err := s.senderConfig(ctx, d)
		if err != nil {
			return err
		}
		line := Line{LogEntry: agentapi.LogEntry{TS: time.Now().UTC(), Unit: "easyims-api.service", Priority: 6, Facility: 3,
			Ident: "easyims", Message: "EasyIMS log forwarding test message for destination " + d.Name}, Function: "easyims"}
		msg := d.msgOptions().Encode(s.host, line)
		res.Sample = string(msg)
		sender := NewSender(cfg)
		defer sender.Close()
		tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return sender.Send(tctx, [][]byte{msg})
	}()
	res.DurationMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Message = err.Error()
		return res, nil
	}
	res.OK = true
	if d.Transport == TransportUDP {
		res.Message = fmt.Sprintf("Sent one datagram to %s. UDP gives no confirmation: check the receiver.", HostAddr(d.Host, d.Port))
	} else {
		res.Message = fmt.Sprintf("Connected to %s over %s and sent one message.", HostAddr(d.Host, d.Port), strings.ToUpper(d.Transport))
	}
	return res, nil
}

func (s *Service) claim(id uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running[id] {
		return false
	}
	s.running[id] = true
	return true
}

func (s *Service) release(id uint64) {
	s.mu.Lock()
	delete(s.running, id)
	s.mu.Unlock()
}

func (s *Service) base() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.baseCtx
}

func (s *Service) poke() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// workerFor returns the destination's worker; a changed destination starts
// again with a fresh connection.
func (s *Service) workerFor(d *Destination) *worker {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.workers[d.ID]
	if w == nil {
		w = &worker{failing: true}
		s.workers[d.ID] = w
	}
	if !w.version.Equal(d.UpdatedAt) {
		w.close()
		w.version = d.UpdatedAt
		w.nextAt = time.Time{}
		w.backoff = 0
		w.failing = true
	}
	return w
}

// run forwards one destination; the caller has claimed it.
func (s *Service) run(d *Destination, w *worker) {
	defer s.release(d.ID)
	base := s.base()
	ctx, cancel := context.WithTimeout(base, 10*time.Minute)
	defer cancel()
	fail := func(res RunResult, err error) {
		w.backoff = min(max(2*w.backoff, backoffMin), backoffMax)
		w.nextAt = time.Now().Add(w.backoff)
		w.failing = true
		w.close()
		if err.Error() != w.lastErr {
			s.log.Warn("log forwarding failed", "destination", d.Name, "err", err)
		}
		w.lastErr = err.Error()
		if serr := s.store.SaveFailure(context.WithoutCancel(ctx), d.ID, time.Now(), res, err); serr != nil {
			s.log.Error("log forwarding: save status", "destination", d.Name, "err", serr)
		}
	}
	cfg, err := s.senderConfig(ctx, d)
	if err != nil {
		fail(RunResult{}, err)
		return
	}
	if w.sender == nil {
		w.sender = NewSender(cfg)
	}
	c := s.Catalog()
	units, fw, all, err := c.Resolve(d.Functions, d.Units, true)
	if err != nil {
		fail(RunResult{}, err)
		return
	}
	job := ForwardJob{
		Dest:         *d,
		Query:        agentapi.LogQuery{Units: units, Firewall: fw, All: all, MaxPriority: d.MaxPriority},
		Host:         s.host,
		Opts:         d.msgOptions(),
		Send:         w.sender.Send,
		Save:         func(ctx context.Context, p Progress) error { return s.store.SaveProgress(ctx, d.ID, p) },
		CheckBacklog: w.failing,
	}
	res, err := Forward(ctx, s.src, c, job)
	if base.Err() != nil {
		return
	}
	if res.Dropped > 0 {
		s.log.Warn("log forwarding: backlog over the limit, oldest entries dropped", "destination", d.Name, "dropped", res.Dropped)
	}
	if err != nil {
		fail(res, err)
		return
	}
	w.backoff, w.nextAt, w.failing = 0, time.Time{}, false
	if w.lastErr != "" || d.Status.Backlog > 0 {
		w.lastErr = ""
		if serr := s.store.SaveCaughtUp(context.WithoutCancel(ctx), d.ID); serr != nil {
			s.log.Error("log forwarding: save status", "destination", d.Name, "err", serr)
		}
	}
	if res.More {
		s.poke()
	}
}

// Run forwards the log to the enabled destinations until ctx ends: each
// destination is polled every few seconds in its own goroutine, with a
// growing pause after failures.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.baseCtx = ctx
	s.mu.Unlock()
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		ds, err := s.store.List(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("log forwarding: list destinations", "err", err)
		}
		now := time.Now()
		live := map[uint64]bool{}
		for _, d := range ds {
			live[d.ID] = true
			if !d.Enabled || d.NeedsReconfiguration {
				s.dropWorker(d.ID)
				continue
			}
			w := s.workerFor(d)
			if now.Before(w.nextAt) {
				continue
			}
			if s.claim(d.ID) {
				go s.run(d, w)
			}
		}
		s.mu.Lock()
		var gone []uint64
		for id := range s.workers {
			if !live[id] {
				gone = append(gone, id)
			}
		}
		s.mu.Unlock()
		for _, id := range gone {
			s.dropWorker(id)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kick:
		}
	}
}

// dropWorker closes and forgets a destination's worker unless it is running.
func (s *Service) dropWorker(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.workers[id]; w != nil && !s.running[id] {
		w.close()
		delete(s.workers, id)
	}
}
