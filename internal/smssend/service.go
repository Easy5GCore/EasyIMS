package smssend

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/sms"
)

// Backend is what a send needs from the rest of EasyIMS.
type Backend interface {
	// SMSC returns the client of the deployed built-in SMSC, its SMPP
	// address and its own (service centre) address; an error when SMS
	// does not run here.
	SMSC(ctx context.Context) (c *sms.Client, smppAddr, scAddress string, err error)
	// Password is EasyIMS's SMPP password on the SMSC.
	Password(ctx context.Context) (string, error)
	// SubscriberNumbers are the MSISDNs of the enabled subscribers
	// (international digits, no "+").
	SubscriberNumbers(ctx context.Context) ([]string, error)
}

// Actor is who starts a send.
type Actor struct {
	UserID uint64
	Name   string
	Via    string // "session" or "token"
}

// SendRequest is what to send.
type SendRequest struct {
	Source  string   `json:"source" enum:"numbers,all,list" doc:"numbers: the numbers given; all: every enabled subscriber with a number; list: a saved recipient list"`
	Numbers []string `json:"numbers,omitempty" required:"false" maxItems:"100000" doc:"For source numbers: one number each; \"+\" and digits is international, plain digits go through the numbering plan"`
	ListID  uint64   `json:"list_id,omitempty" required:"false" doc:"For source list: the recipient list"`
	Sender  string   `json:"sender,omitempty" required:"false" maxLength:"24" doc:"Number or short code shown to the recipient; blank uses the default sender. It must be an allowed sender"`
	Text    string   `json:"text" maxLength:"1600" doc:"The message text; GSM 7-bit (160, or 153 per part) or UCS-2 (70, or 67 per part), up to the most parts the settings allow"`
	Flash   bool     `json:"flash,omitempty" required:"false" doc:"Flash message: shown on the screen, not stored (needs the setting)"`
	// ConfirmRecipients is required for source all: the number of recipients
	// the sender was shown, so a changed subscriber list cannot surprise them.
	ConfirmRecipients int `json:"confirm_recipients,omitempty" required:"false" doc:"For source all: the recipient count from the preview; the send is refused if the audience changed"`
}

// SendPreview is what a request would do.
type SendPreview struct {
	Plan       sms.TextPlan `json:"plan"`
	Recipients int          `json:"recipients"`
	Sample     []string     `json:"sample" doc:"The first recipients"`
	Invalid    []string     `json:"invalid" doc:"Entries that are not numbers"`
	Duplicates int          `json:"duplicates"`
	Messages   int          `json:"messages" doc:"Messages handed to the SMSC (recipients times parts)"`
	Seconds    int          `json:"seconds" doc:"How long handing them over takes at the rate limit"`
	Sender     string       `json:"sender"`
	ListName   string       `json:"list_name,omitempty" required:"false"`
	Problems   []string     `json:"problems" doc:"Why the send would be refused"`
}

// Invalid is a request the service refuses; Problems say why.
type Invalid struct{ Problems []string }

func (e *Invalid) Error() string { return strings.Join(e.Problems, "; ") }

// Service runs sends.
type Service struct {
	db    *sql.DB
	store *Store
	jobs  *jobs.Runner
	be    Backend
	log   *slog.Logger
	// OnFinish is called when a send ends (audit).
	OnFinish func(SendRecord)

	mu      sync.Mutex
	running map[uint64]*runState
	lastRef map[uint64]time.Time
}

type runState struct {
	cancel    context.CancelFunc
	cancelled bool
}

// New returns a service.
func New(db *sql.DB, j *jobs.Runner, be Backend, log *slog.Logger) *Service {
	return &Service{db: db, store: NewStore(db), jobs: j, be: be, log: log, running: map[uint64]*runState{}, lastRef: map[uint64]time.Time{}}
}

// Store gives the lists and the history.
func (s *Service) Store() *Store { return s.store }

// SendSettings loads the settings.
func (s *Service) Settings(ctx context.Context) (SendSettings, error) { return LoadSettings(ctx, s.db) }

// Recover ends sends a restart interrupted. Call once at startup.
func (s *Service) Recover(ctx context.Context) error { return s.store.Recover(ctx) }

type resolved struct {
	numbers  []string
	invalid  []string
	dups     int
	listName string
	sender   string
	plan     sms.TextPlan
	problems []string
	set      SendSettings
	sc       string
}

func (s *Service) resolve(ctx context.Context, r SendRequest) (*resolved, error) {
	set, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	out := &resolved{set: set, problems: []string{}}
	// The service centre address: known when SMS runs here.
	if _, _, sc, err := s.be.SMSC(ctx); err == nil {
		out.sc = sc
	} else {
		return nil, err
	}
	switch r.Source {
	case "numbers":
		out.numbers, out.invalid, out.dups = NormaliseList(r.Numbers)
	case "list":
		l, err := s.store.GetList(ctx, r.ListID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				out.problems = append(out.problems, "the recipient list does not exist")
				out.numbers = []string{}
				break
			}
			return nil, err
		}
		out.listName = l.Name
		out.numbers, out.invalid, out.dups = NormaliseList(l.Numbers)
	case "all":
		subs, err := s.be.SubscriberNumbers(ctx)
		if err != nil {
			return nil, err
		}
		for i := range subs {
			subs[i] = "+" + strings.TrimPrefix(subs[i], "+")
		}
		out.numbers, out.invalid, out.dups = NormaliseList(subs)
		out.listName = "all subscribers"
	default:
		out.problems = append(out.problems, "the source must be numbers, list or all")
		out.numbers = []string{}
	}
	if len(out.numbers) == 0 {
		out.problems = append(out.problems, "there are no recipients")
	}
	if len(out.numbers) > set.MaxRecipients {
		out.problems = append(out.problems, fmt.Sprintf("%d recipients is more than the limit of %d (Send settings)", len(out.numbers), set.MaxRecipients))
	}
	out.plan = sms.PlanFor(r.Text)
	if strings.TrimSpace(r.Text) == "" {
		out.problems = append(out.problems, "the message is empty")
	}
	if out.plan.Parts > set.MaxParts {
		out.problems = append(out.problems, fmt.Sprintf("the text takes %d parts; at most %d (Send settings)", out.plan.Parts, set.MaxParts))
	}
	if r.Flash && !set.AllowFlash {
		out.problems = append(out.problems, "flash messages are not allowed (Send settings)")
	}
	out.sender = strings.TrimSpace(r.Sender)
	if out.sender == "" {
		out.sender = set.DefaultSender
	}
	if out.sender == "" {
		out.sender = out.sc
	}
	if n, err := NormaliseNumber(out.sender); err != nil {
		out.problems = append(out.problems, "sender: "+err.Error())
	} else {
		out.sender = n
		if !set.SenderAllowed(n, out.sc) {
			out.problems = append(out.problems, fmt.Sprintf("%s is not an allowed sender (Send settings)", n))
		}
	}
	return out, nil
}

// SendPreview says what a request would do, without sending.
func (s *Service) Preview(ctx context.Context, r SendRequest) (*SendPreview, error) {
	rs, err := s.resolve(ctx, r)
	if err != nil {
		return nil, err
	}
	p := &SendPreview{Plan: rs.plan, Recipients: len(rs.numbers), Sample: rs.numbers, Invalid: rs.invalid, Duplicates: rs.dups,
		Sender: rs.sender, ListName: rs.listName, Problems: rs.problems}
	if len(p.Sample) > 5 {
		p.Sample = p.Sample[:5]
	}
	if p.Invalid == nil {
		p.Invalid = []string{}
	}
	parts := max(rs.plan.Parts, 1)
	p.Messages = p.Recipients * parts
	p.Seconds = p.Messages * 60 / max(rs.set.RatePerMinute, 1)
	return p, nil
}

// Start validates a request and starts its job.
func (s *Service) Start(ctx context.Context, r SendRequest, who Actor) (*SendRecord, error) {
	rs, err := s.resolve(ctx, r)
	if err != nil {
		return nil, err
	}
	if len(rs.invalid) > 0 {
		shown := rs.invalid
		if len(shown) > 5 {
			shown = append(shown[:5:5], fmt.Sprintf("and %d more", len(rs.invalid)-5))
		}
		rs.problems = append(rs.problems, "not numbers: "+strings.Join(shown, ", "))
	}
	if len(rs.problems) > 0 {
		return nil, &Invalid{Problems: rs.problems}
	}
	if r.Source == "all" && r.ConfirmRecipients != len(rs.numbers) {
		return nil, &Invalid{Problems: []string{fmt.Sprintf("sending to all subscribers needs confirm_recipients = %d (the number of subscribers with a number now)", len(rs.numbers))}}
	}
	if set, err := s.Settings(ctx); err == nil {
		_ = s.store.Sweep(ctx, set)
	}
	id, err := s.store.newSend(ctx, SendRecord{Sender: rs.sender, Source: r.Source, ListName: rs.listName, Parts: rs.plan.Parts, Encoding: rs.plan.Encoding,
		Chars: rs.plan.Characters, Flash: r.Flash, RatePerMin: rs.set.RatePerMinute, CreatedBy: who.Name, Via: who.Via}, r.Text, rs.numbers)
	if err != nil {
		return nil, err
	}
	trigger := "SMS page, Send"
	if who.Via == "token" {
		trigger = "API token"
	}
	jobID, err := s.jobs.Start(ctx, jobs.Spec{
		Kind: "sms.send", Title: fmt.Sprintf("Send SMS to %d recipients", len(rs.numbers)), CreatedBy: who.UserID, Trigger: trigger,
		// The text is never part of a job's input.
		Input: map[string]any{"send_id": id, "recipients": len(rs.numbers), "sender": rs.sender, "parts": rs.plan.Parts, "source": r.Source},
		Steps: []jobs.Step{
			{Name: "Hand the messages to the SMSC", Do: func(sc *jobs.StepContext) error { return s.submitAll(sc, id, rs.set) }},
			{Name: "Follow delivery", Do: func(sc *jobs.StepContext) error { return s.follow(sc, id, rs.set) }},
		},
	})
	if err != nil {
		_ = s.store.setState(ctx, id, StateFailed, err.Error())
		return nil, err
	}
	s.store.setJob(ctx, id, jobID)
	return s.store.GetSend(ctx, id, false)
}

func (s *Service) register(id uint64, cancel context.CancelFunc) *runState {
	s.mu.Lock()
	defer s.mu.Unlock()
	rs := &runState{cancel: cancel}
	s.running[id] = rs
	return rs
}

func (s *Service) finish(id uint64) {
	if s.OnFinish == nil {
		return
	}
	if x, err := s.store.GetSend(context.Background(), id, false); err == nil {
		s.OnFinish(*x)
	}
}

// fail ends a send with an error.
func (s *Service) fail(id uint64, err error) error {
	ctx := context.Background()
	_ = s.store.cancelPending(ctx, id, "the send stopped: "+err.Error())
	_ = s.store.setState(ctx, id, StateFailed, err.Error())
	s.mu.Lock()
	delete(s.running, id)
	s.mu.Unlock()
	s.finish(id)
	return err
}

// openSession binds to the SMSC, making EasyIMS's SMPP account if needed.
func (s *Service) openSession(ctx context.Context) (*sms.Session, error) {
	c, addr, _, err := s.be.SMSC(ctx)
	if err != nil {
		return nil, err
	}
	pw, err := s.be.Password(ctx)
	if err != nil {
		return nil, err
	}
	return c.OpenSession(ctx, addr, "easyims", pw)
}

// submitAll hands every pending recipient's message to the SMSC at the
// rate limit.
func (s *Service) submitAll(sc *jobs.StepContext, id uint64, set SendSettings) error {
	ctx, cancel := context.WithCancel(sc.Context)
	defer cancel()
	rs := s.register(id, cancel)
	bg := context.Background()
	if err := s.store.setState(bg, id, StateRunning, ""); err != nil {
		return s.fail(id, err)
	}
	send, err := s.store.GetSend(bg, id, false)
	if err != nil {
		return s.fail(id, err)
	}
	text, err := s.store.sendText(bg, id)
	if err != nil {
		return s.fail(id, err)
	}
	pend, err := s.store.pending(bg, id)
	if err != nil {
		return s.fail(id, err)
	}
	sess, err := s.openSession(ctx)
	if err != nil {
		return s.fail(id, err)
	}
	defer func() {
		if sess != nil {
			sess.Close()
		}
	}()
	parts := max(send.Parts, 1)
	gap := time.Minute / time.Duration(max(send.RatePerMin, 1)) * time.Duration(parts)
	next := time.Now()
	sent, consecutive := 0, 0
	for _, r := range pend {
		if wait := time.Until(next); wait > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
		}
		if ctx.Err() != nil {
			break
		}
		next = maxTime(next, time.Now().Add(-gap)).Add(gap)
		ids, err := s.submitOne(ctx, &sess, sms.Submission{From: send.Sender, To: r.Number, Text: text, Flash: send.Flash})
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			_ = s.store.setRecipient(bg, id, r.Seq, RecFailed, err.Error(), ids, nil)
			if isLocal(err) {
				continue
			}
			if consecutive++; consecutive >= 5 {
				return s.fail(id, fmt.Errorf("stopped after 5 failures in a row: %w", err))
			}
			continue
		}
		consecutive = 0
		sent++
		_ = s.store.setRecipient(bg, id, r.Seq, RecSubmitted, "", ids, nil)
		if sent%25 == 0 {
			sc.Detail(fmt.Sprintf("%d of %d handed to the SMSC", sent, len(pend)))
		}
	}
	sc.Detail(fmt.Sprintf("%d of %d handed to the SMSC", sent, len(pend)))
	if ctx.Err() != nil {
		s.mu.Lock()
		rs.cancelled = true
		s.mu.Unlock()
		_ = s.store.cancelPending(bg, id, "the send was cancelled before this message was sent")
	}
	return nil
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// isLocal is an error that says nothing about the SMSC (a bad number).
func isLocal(err error) bool {
	m := err.Error()
	return strings.HasPrefix(m, "sender:") || strings.HasPrefix(m, "recipient:")
}

// submitOne submits one recipient's message, reopening the session once
// when the connection dropped and waiting out a throttle.
func (s *Service) submitOne(ctx context.Context, sess **sms.Session, sub sms.Submission) ([]string, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if *sess == nil {
			ns, err := s.openSession(ctx)
			if err != nil {
				return nil, err
			}
			*sess = ns
		}
		parts, err := (*sess).Submit(sub)
		if err == nil {
			return partIDs(parts), nil
		}
		lastErr = err
		var se *sms.SMPPError
		switch {
		case isLocal(err):
			return nil, err
		case errors.As(err, &se):
			if se.Status != 0x58 && se.Status != 0x14 { // throttled, queue full: wait and retry
				return partIDs(parts), err
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
			}
		default: // the connection broke
			(*sess).Close()
			*sess = nil
		}
	}
	return nil, lastErr
}

func partIDs(p []sms.Part) []string {
	out := make([]string, 0, len(p))
	for _, x := range p {
		out = append(out, x.MessageID)
	}
	return out
}

// follow watches the SMSC's records until every handed-over message is
// delivered, failed or the follow time ends.
func (s *Service) follow(sc *jobs.StepContext, id uint64, set SendSettings) error {
	bg := context.Background()
	s.mu.Lock()
	rs := s.running[id]
	cancelled := rs != nil && rs.cancelled
	s.mu.Unlock()
	if cancelled {
		s.withdraw(bg, id)
		_ = s.store.setState(bg, id, StateCancelled, "")
		s.endRun(id)
		return nil
	}
	_ = s.store.setState(bg, id, StateFollowing, "")
	deadline := time.Now().Add(time.Duration(set.FollowMinutes) * time.Minute)
	for {
		left, err := s.refresh(bg, id)
		if err != nil {
			sc.Detail("could not read the SMSC's records: " + err.Error())
		}
		if err == nil && left == 0 {
			break
		}
		if time.Now().After(deadline) {
			sc.Detail(fmt.Sprintf("%d messages are still waiting at the SMSC; the history keeps following them", left))
			break
		}
		// A cancel arrives as the run state's flag.
		s.mu.Lock()
		c := rs != nil && rs.cancelled
		s.mu.Unlock()
		if c {
			s.withdraw(bg, id)
			_ = s.store.setState(bg, id, StateCancelled, "")
			s.endRun(id)
			return nil
		}
		select {
		case <-sc.Done():
			return sc.Err()
		case <-time.After(3 * time.Second):
		}
	}
	_ = s.store.setState(bg, id, StateDone, "")
	s.endRun(id)
	return nil
}

func (s *Service) endRun(id uint64) {
	s.mu.Lock()
	delete(s.running, id)
	s.mu.Unlock()
	s.finish(id)
}

// Refresh brings a send's recipients up to date with the SMSC's records
// (at most every few seconds per send) and returns how many still wait.
func (s *Service) Refresh(ctx context.Context, id uint64) (int, error) {
	s.mu.Lock()
	if t, ok := s.lastRef[id]; ok && time.Since(t) < 4*time.Second {
		s.mu.Unlock()
		return 0, nil
	}
	s.lastRef[id] = time.Now()
	s.mu.Unlock()
	return s.refresh(ctx, id)
}

func (s *Service) refresh(ctx context.Context, id uint64) (int, error) {
	rows, err := s.store.submitted(ctx, id)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	c, _, _, err := s.be.SMSC(ctx)
	if err != nil {
		return len(rows), err
	}
	send, err := s.store.GetSend(ctx, id, false)
	if err != nil {
		return len(rows), err
	}
	n := 0
	for _, r := range rows {
		n += max(len(r.smppIDs), 1)
	}
	byID, err := c.ByPartIDs(ctx, min(max(n*3, 500), 20000))
	if err != nil {
		return len(rows), err
	}
	left := 0
	for _, r := range rows {
		state, reason, smsc := RecSubmitted, "", []string{}
		delivered, known := 0, 0
		for _, pid := range r.smppIDs {
			m, ok := byID[pid]
			// An id the SMSC reused for an older message is not ours.
			if !ok || m.SubmittedAt.Before(send.CreatedAt.Add(-time.Minute)) {
				continue
			}
			known++
			smsc = append(smsc, m.ID)
			switch {
			case m.Status == "DELIVERED":
				delivered++
			case m.Status == "FAILED" || m.Status == "EXPIRED":
				state = RecFailed
				reason = strings.ToLower(m.Status)
				if m.Reason != "" {
					reason += ": " + m.Reason
				}
			default:
				if reason == "" {
					reason = "waiting at the SMSC"
					if m.Reason != "" {
						reason += ": " + m.Reason
					}
				}
			}
		}
		if state != RecFailed && delivered == len(r.smppIDs) && len(r.smppIDs) > 0 {
			state, reason = RecDelivered, ""
		}
		if state == RecSubmitted {
			left++
			if known == 0 {
				reason = ""
			}
		}
		if state != RecSubmitted || reason != r.Reason || len(smsc) != len(r.smscIDs) {
			if state == RecSubmitted && len(smsc) == 0 {
				smsc = r.smscIDs
			}
			_ = s.store.setRecipient(ctx, id, r.Seq, state, reason, r.smppIDs, smsc)
		}
	}
	return left, nil
}

// withdraw takes a send's waiting messages out of the SMSC's queue.
func (s *Service) withdraw(ctx context.Context, id uint64) int {
	_, _ = s.refresh(ctx, id)
	rows, err := s.store.submitted(ctx, id)
	if err != nil {
		return 0
	}
	c, _, _, err := s.be.SMSC(ctx)
	if err != nil {
		return 0
	}
	n := 0
	for _, r := range rows {
		for _, mid := range r.smscIDs {
			if err := c.Cancel(ctx, mid); err == nil {
				n++
			}
		}
		_ = s.store.setRecipient(ctx, id, r.Seq, RecCancelled, "withdrawn from the SMSC's queue", r.smppIDs, r.smscIDs)
	}
	return n
}

// Cancel stops a send: nothing more is handed over, and messages still
// waiting in the SMSC's queue are withdrawn (delivered ones stay
// delivered). It returns how many queued messages were withdrawn.
func (s *Service) Cancel(ctx context.Context, id uint64) (int, error) {
	x, err := s.store.GetSend(ctx, id, false)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	rs := s.running[id]
	s.mu.Unlock()
	if rs != nil {
		s.mu.Lock()
		rs.cancelled = true
		s.mu.Unlock()
		rs.cancel()
		return 0, nil // the job withdraws the queue and ends the send
	}
	if x.Counts.Submitted == 0 {
		return 0, ErrNothingToCancel
	}
	n := s.withdraw(ctx, id)
	return n, nil
}

// ErrNothingToCancel means the send has nothing running or waiting.
var ErrNothingToCancel = errors.New("the send has nothing left to cancel")
