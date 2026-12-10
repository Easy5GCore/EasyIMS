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

	"golang.org/x/crypto/ssh"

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
		running: map[uint64]bool{}, baseCtx: context.Background(), kick: make(chan struct{}, 1),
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
	units, fw, err := c.Resolve(f.Functions, f.Units, false)
	if err != nil {
		return agentapi.LogQuery{}, invalid(err)
	}
	if len(units) == 0 && !fw {
		return agentapi.LogQuery{}, invalid(errors.New("no log source selected"))
	}
	pats, _ := f.Patterns()
	return agentapi.LogQuery{
		Units: units, Firewall: fw, MaxPriority: f.MaxPriority,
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

func secretName(id uint64) string { return fmt.Sprintf("logship.%d.ssh_key", id) }

func (s *Service) keyComment(name string) string {
	clean := strings.Map(func(r rune) rune {
		if r == ' ' {
			return '-'
		}
		return r
	}, name)
	return "easyims-logship-" + clean + "@" + s.host
}

func (s *Service) decorate(d *Destination) *Destination {
	d.AuthorizedKeysLine = AuthorizedKeysLine(d.PublicKey, s.keyComment(d.Name))
	s.mu.Lock()
	d.Status.Running = s.running[d.ID]
	s.mu.Unlock()
	switch {
	case !d.Enabled:
		d.Status.State = "disabled"
	case d.HostKey == "":
		d.Status.State = "needs_host_key"
	case d.Status.LastError != "" && (d.Status.LastSuccessAt == nil || d.Status.LastErrorAt == nil || d.Status.LastErrorAt.After(*d.Status.LastSuccessAt)):
		d.Status.State = "error"
	case d.Status.LastSuccessAt == nil:
		d.Status.State = "pending"
	default:
		d.Status.State = "ok"
	}
	if d.Enabled && d.HostKey != "" {
		next := time.Now().UTC()
		if d.Status.LastRunAt != nil {
			if n := d.Status.LastRunAt.Add(time.Duration(d.IntervalSeconds) * time.Second); n.After(next) {
				next = n
			}
		}
		d.Status.NextRunAt = &next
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

// CreateDestination stores a destination and generates its key pair.
func (s *Service) CreateDestination(ctx context.Context, in DestinationInput) (*Destination, error) {
	if err := in.Validate(s.Catalog()); err != nil {
		return nil, invalid(err)
	}
	id, err := s.store.Create(ctx, in, time.Now())
	if err != nil {
		return nil, err
	}
	if _, err := s.newKey(ctx, id, in.Name); err != nil {
		_ = s.store.Delete(context.WithoutCancel(ctx), id)
		return nil, err
	}
	s.poke()
	return s.Destination(ctx, id)
}

// newKey generates a key pair, stores the private key in the secret store
// and records the public key.
func (s *Service) newKey(ctx context.Context, id uint64, name string) (*KeyPair, error) {
	kp, err := GenerateKey(s.keyComment(name))
	if err != nil {
		return nil, err
	}
	if _, err := s.secrets.Put(ctx, secretName(id), kp.PrivatePEM, "SSH key for log shipping destination "+name); err != nil {
		return nil, fmt.Errorf("store the private key: %w", err)
	}
	if err := s.store.SetPublicKey(ctx, id, kp.Public, kp.Fingerprint); err != nil {
		return nil, err
	}
	return kp, nil
}

// UpdateDestination changes a destination. A new host or port clears the
// pinned host key; hostKeyCleared reports that.
func (s *Service) UpdateDestination(ctx context.Context, id uint64, in DestinationInput) (d *Destination, hostKeyCleared bool, err error) {
	if err := in.Validate(s.Catalog()); err != nil {
		return nil, false, invalid(err)
	}
	cur, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, false, err
	}
	hostKeyCleared = cur.HostKey != "" && (!strings.EqualFold(cur.Host, in.Host) || cur.Port != in.Port)
	if err := s.store.Update(ctx, id, in, hostKeyCleared); err != nil {
		return nil, false, err
	}
	s.poke()
	d, err = s.Destination(ctx, id)
	return d, hostKeyCleared, err
}

// DeleteDestination removes a destination and its private key.
func (s *Service) DeleteDestination(ctx context.Context, id uint64) error {
	if err := s.store.Delete(ctx, id); err != nil {
		return err
	}
	return s.secrets.Delete(ctx, secretName(id))
}

// RotateKey replaces a destination's key pair. The new public key must be
// added to the remote authorized_keys before the next run.
func (s *Service) RotateKey(ctx context.Context, id uint64) (*Destination, error) {
	d, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := s.newKey(ctx, id, d.Name); err != nil {
		return nil, err
	}
	return s.Destination(ctx, id)
}

// HostKeyInfo is a host key presented by a server.
type HostKeyInfo struct {
	Key         string `json:"key" doc:"authorized_keys format"`
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	// Pinned is the currently accepted fingerprint, if any.
	Pinned string `json:"pinned,omitempty"`
	// Matches is true when the presented key is the pinned one.
	Matches bool `json:"matches"`
}

// FetchHostKey connects to the destination and returns its host key.
func (s *Service) FetchHostKey(ctx context.Context, id uint64) (*HostKeyInfo, error) {
	d, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	k, err := FetchHostKey(ctx, HostAddr(d.Host, d.Port))
	if err != nil {
		return nil, fmt.Errorf("fetch the host key from %s: %w", HostAddr(d.Host, d.Port), err)
	}
	info := &HostKeyInfo{Key: MarshalHostKey(k), Type: k.Type(), Fingerprint: ssh.FingerprintSHA256(k), Pinned: d.HostKeyFingerprint}
	info.Matches = info.Pinned == info.Fingerprint
	return info, nil
}

// ErrHostKeyChanged is returned when the key changed between fetch and accept.
var ErrHostKeyChanged = errors.New("the server now presents a different host key than the one shown; fetch it again")

// AcceptHostKey pins the server's host key. The server is contacted again
// and its key must have the fingerprint the administrator saw.
func (s *Service) AcceptHostKey(ctx context.Context, id uint64, fingerprint string) (*Destination, *HostKeyInfo, error) {
	info, err := s.FetchHostKey(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if info.Fingerprint != strings.TrimSpace(fingerprint) {
		return nil, info, ErrHostKeyChanged
	}
	if err := s.store.SetHostKey(ctx, id, info.Key, info.Fingerprint, time.Now()); err != nil {
		return nil, nil, err
	}
	s.poke()
	d, err := s.Destination(ctx, id)
	return d, info, err
}

func (s *Service) target(ctx context.Context, d *Destination) (Target, error) {
	t := Target{Addr: HostAddr(d.Host, d.Port), User: d.User}
	if d.HostKey == "" {
		return t, ErrNoHostKey
	}
	hk, err := ParseHostKey(d.HostKey)
	if err != nil {
		return t, fmt.Errorf("pinned host key: %w", err)
	}
	t.HostKey = hk
	pemKey, err := s.secrets.Get(ctx, secretName(d.ID))
	if err != nil {
		return t, fmt.Errorf("the destination's private key is missing from the secret store (rotate the key): %w", err)
	}
	signer, err := ssh.ParsePrivateKey([]byte(pemKey))
	if err != nil {
		return t, errors.New("the destination's private key can't be read (rotate the key)")
	}
	t.Signer = signer
	return t, nil
}

// explain turns SSH errors into advice.
func explain(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "unable to authenticate") {
		return fmt.Errorf("the server refused EasyIMS's key: add the authorized_keys line to the remote account (%w)", err)
	}
	return err
}

// TestResult is the outcome of a connection test.
type TestResult struct {
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	DurationMS int64  `json:"duration_ms"`
}

// Test connects with the pinned host key and the destination's key, and
// writes and removes a file in the remote directory.
func (s *Service) Test(ctx context.Context, id uint64) (*TestResult, error) {
	d, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	res := &TestResult{}
	err = func() error {
		t, err := s.target(ctx, d)
		if err != nil {
			return err
		}
		sess, err := DialSFTP(ctx, t)
		if err != nil {
			s.noteMismatch(ctx, d, err)
			return explain(err)
		}
		defer sess.Close()
		return sess.Probe(d.RemoteDir)
	}()
	res.DurationMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Message = err.Error()
		return res, nil
	}
	res.OK = true
	res.Message = fmt.Sprintf("Connected to %s as %s and wrote a test file in %s.", HostAddr(d.Host, d.Port), d.User, d.RemoteDir)
	return res, nil
}

// noteMismatch audits a host key mismatch the first time it's seen.
func (s *Service) noteMismatch(ctx context.Context, d *Destination, err error) {
	var mm *HostKeyMismatchError
	if !errors.As(err, &mm) || strings.Contains(d.Status.LastError, mm.Got) {
		return
	}
	s.log.Error("log shipping: host key mismatch", "destination", d.Name, "addr", mm.Addr, "pinned", mm.Want, "presented", mm.Got)
	if s.audit != nil {
		_ = s.audit.Write(context.WithoutCancel(ctx), audit.Entry{
			Actor: audit.SystemActor, Action: "logship.host_key_mismatch", TargetType: "log_destination",
			TargetID: fmt.Sprint(d.ID), Result: audit.ResultFailure, Error: mm.Error(),
			Details: map[string]any{"name": d.Name, "pinned": mm.Want, "presented": mm.Got},
		})
	}
}

// ErrRunning is returned when a destination is already shipping.
var ErrRunning = errors.New("this destination is shipping right now")

// ShipNow starts a run in the background.
func (s *Service) ShipNow(ctx context.Context, id uint64) error {
	d, err := s.store.Get(ctx, id)
	if err != nil {
		return err
	}
	if d.HostKey == "" {
		return invalid(ErrNoHostKey)
	}
	if !s.claim(id) {
		return ErrRunning
	}
	go s.run(id)
	return nil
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

// run ships one destination; the caller has claimed it.
func (s *Service) run(id uint64) {
	defer s.release(id)
	base := s.base()
	ctx, cancel := context.WithTimeout(base, 30*time.Minute)
	defer cancel()
	d, err := s.store.Get(ctx, id)
	if err != nil {
		return
	}
	res, err := s.ship(ctx, d)
	if base.Err() != nil {
		return
	}
	if err != nil {
		s.log.Warn("log shipping failed", "destination", d.Name, "err", err)
	} else if res.Files > 0 {
		s.log.Info("log shipping", "destination", d.Name, "files", res.Files, "lines", res.Lines, "backlog", res.Backlog)
	}
	if serr := s.store.SaveRun(context.WithoutCancel(ctx), id, time.Now(), res, err); serr != nil {
		s.log.Error("log shipping: save status", "destination", d.Name, "err", serr)
	}
}

func (s *Service) ship(ctx context.Context, d *Destination) (RunResult, error) {
	c := s.Catalog()
	units, fw, err := c.Resolve(d.Functions, nil, true)
	if err != nil {
		return RunResult{}, err
	}
	t, err := s.target(ctx, d)
	if err != nil {
		return RunResult{}, err
	}
	job := ShipJob{
		Dest:  *d,
		Query: agentapi.LogQuery{Units: units, Firewall: fw, MaxPriority: d.MaxPriority},
		Host:  s.host,
		Connect: func(ctx context.Context) (*SFTPSession, error) {
			sess, err := DialSFTP(ctx, t)
			if err != nil {
				s.noteMismatch(ctx, d, err)
			}
			return sess, explain(err)
		},
		Save: func(ctx context.Context, p Progress) error { return s.store.SaveProgress(ctx, d.ID, p) },
	}
	return Ship(ctx, s.src, c, job)
}

// Run schedules shipping until ctx ends.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.baseCtx = ctx
	s.mu.Unlock()
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		ds, err := s.store.List(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("log shipping: list destinations", "err", err)
		}
		now := time.Now()
		for _, d := range ds {
			if !d.Enabled || d.HostKey == "" {
				continue
			}
			if d.Status.LastRunAt != nil && now.Sub(*d.Status.LastRunAt) < time.Duration(d.IntervalSeconds)*time.Second {
				continue
			}
			if s.claim(d.ID) {
				go s.run(d.ID)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kick:
		}
	}
}
