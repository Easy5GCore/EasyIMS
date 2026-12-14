package vm

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/store"
)

// Config is the voicemail side's configuration.
type Config struct {
	// Context is app_voicemail's mailbox context.
	Context string
	// Pilot is the voicemail number (the SMS indication's sender).
	Pilot string
	// SIP: NOTIFY message-summary subscribers. SMS: send the SMS
	// indication; SMSOnlyUnsubscribed: only to subscribers with no SIP
	// subscription.
	SIP, SMS, SMSOnlyUnsubscribed bool
	// PIN rules.
	PINMin, PINMax int
	LockAfter      int
	LockFor        time.Duration
}

// SMSSender sends an SMS indication of count new messages to a number.
type SMSSender func(ctx context.Context, to string, count int) error

// ErrLocked means PIN entry is locked after too many wrong PINs.
var ErrLocked = errors.New("too many wrong PINs: try again later")

// ErrNoMailbox means there is no enabled mailbox with that number.
var ErrNoMailbox = errors.New("no such mailbox")

// Service is voicemail in easyims-mmtel.
type Service struct {
	cfg Config
	be  Backend
	// Notifier sends the SIP indications (nil when that method is off).
	Notifier *Notifier
	sms      SMSSender
	log      *slog.Logger
	count    func(name string, labels ...string)
	now      func() time.Time
	// smsMu serialises the SMS indications of a subscriber, so a later
	// count never overtakes an earlier one.
	smsMu sync.Map
}

// NewService builds the service; sms may be nil when the SMS method is off.
func NewService(cfg Config, be Backend, n *Notifier, sms SMSSender, log *slog.Logger, count func(string, ...string)) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if count == nil {
		count = func(string, ...string) {}
	}
	if cfg.PINMin == 0 {
		cfg.PINMin = 4
	}
	if cfg.PINMax == 0 {
		cfg.PINMax = 10
	}
	if cfg.LockAfter == 0 {
		cfg.LockAfter = 5
	}
	if cfg.LockFor == 0 {
		cfg.LockFor = 15 * time.Minute
	}
	if cfg.Context == "" {
		cfg.Context = "easyims"
	}
	return &Service{cfg: cfg, be: be, Notifier: n, sms: sms, log: log, count: count, now: time.Now}
}

// Counts stores a mailbox's message counts (as Asterisk or the GUI report
// them) and sends the indications that changed.
func (s *Service) Counts(ctx context.Context, box string, newMsgs, oldMsgs, urgent int, source string) error {
	mb, err := s.be.FindMailbox(ctx, box)
	if err != nil {
		return err
	}
	prev, err := s.be.SetCounts(ctx, mb.IMSI, max(newMsgs, 0), max(oldMsgs, 0), max(urgent, 0))
	if err != nil {
		return err
	}
	s.count("easyims_mmtel_vm_count_reports_total", "source", source)
	changed := prev.New != newMsgs || prev.Old != oldMsgs || prev.Urgent != urgent
	s.log.Info("voicemail: counts", "mailbox", mb.MSISDN, "new", newMsgs, "old", oldMsgs, "urgent", urgent, "source", source, "changed", changed)
	s.Indicate(ctx, mb.IMSI, false)
	return nil
}

// Indicate sends the message-waiting indications for a subscriber: a
// NOTIFY to every SIP subscription, and an SMS when the number of new
// messages differs from the last one sent (or always, with force).
func (s *Service) Indicate(ctx context.Context, imsi string, force bool) (notified int, sms bool) {
	mb, err := s.be.Mailbox(ctx, imsi)
	if err != nil {
		return 0, false
	}
	if s.cfg.SIP && s.Notifier != nil {
		notified = s.Notifier.Changed(imsi)
	}
	if !s.cfg.SMS || s.sms == nil || mb.MSISDN == "" {
		return notified, false
	}
	if s.cfg.SMSOnlyUnsubscribed && s.Notifier != nil && s.Notifier.Subscriptions(imsi) > 0 {
		return notified, false
	}
	n := mb.New + mb.Urgent
	last := 0
	if mb.SMSNew != nil {
		last = *mb.SMSNew
	}
	if !force && n == last {
		return notified, false
	}
	go s.sendSMS(imsi, mb.MSISDN, n)
	return notified, true
}

func (s *Service) sendSMS(imsi, msisdn string, n int) {
	mu, _ := s.smsMu.LoadOrStore(imsi, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	// The latest count wins: a later report may have changed it while
	// this one waited.
	if mb, err := s.be.Mailbox(ctx, imsi); err == nil {
		n = mb.New + mb.Urgent
	}
	if err := s.sms(ctx, msisdn, n); err != nil {
		s.count("easyims_mmtel_vm_sms_total", "result", "error")
		s.log.Warn("voicemail: SMS indication not sent", "mailbox", msisdn, "count", n, "err", err)
		return
	}
	s.count("easyims_mmtel_vm_sms_total", "result", "sent")
	if err := s.be.SetSMSSent(ctx, imsi, n); err != nil {
		s.log.Warn("voicemail: SMS indication not recorded", "mailbox", msisdn, "err", err)
	}
	s.log.Info("voicemail: SMS indication sent", "mailbox", msisdn, "count", n)
}

// CheckPIN checks a PIN entered for a mailbox from another phone.
func (s *Service) CheckPIN(ctx context.Context, box, pin string) error {
	mb, err := s.be.FindMailbox(ctx, box)
	if errors.Is(err, store.ErrNotFound) || err == nil && (!mb.Enabled || !mb.HasPIN) {
		s.count("easyims_mmtel_vm_pin_checks_total", "result", "no_mailbox")
		return ErrNoMailbox
	}
	if err != nil {
		return err
	}
	if mb.Locked(s.now()) {
		s.count("easyims_mmtel_vm_pin_checks_total", "result", "locked")
		return ErrLocked
	}
	ok, err := VerifyPIN(pin, mb.PINHash())
	if err != nil {
		return err
	}
	if err := s.be.PINResult(ctx, mb.IMSI, ok, s.cfg.LockAfter, s.cfg.LockFor); err != nil {
		return err
	}
	if !ok {
		s.count("easyims_mmtel_vm_pin_checks_total", "result", "wrong")
		s.log.Info("voicemail: wrong PIN", "mailbox", mb.MSISDN, "failures", mb.PINFailures+1)
		return ErrNoMailbox
	}
	s.count("easyims_mmtel_vm_pin_checks_total", "result", "ok")
	return nil
}

// ValidPIN says why a new PIN is refused ("" when it is fine).
func (s *Service) ValidPIN(pin string) string { return CheckPIN(pin, s.cfg.PINMin, s.cfg.PINMax) }

// SetPIN stores a new PIN the subscriber chose in the mailbox menu.
func (s *Service) SetPIN(ctx context.Context, box, pin, actor string) error {
	if why := s.ValidPIN(pin); why != "" {
		return errors.New(why)
	}
	mb, err := s.be.FindMailbox(ctx, box)
	if err != nil {
		return err
	}
	h, err := HashPIN(pin)
	if err != nil {
		return err
	}
	return s.be.SetPIN(ctx, mb.IMSI, h, actor)
}

// Realtime answers app_voicemail's lookups through res_config_curl:
// "single" (one mailbox by mailbox and context) and "multi" (every
// mailbox, for the CLI). Each record is a line of key=value pairs joined
// with & and URL-encoded. Only enabled mailboxes exist for Asterisk; the
// password column is empty: easyims-mmtel checks PINs, and the dialplan
// always opens a mailbox with VoiceMailMain's s option.
func (s *Service) Realtime(ctx context.Context, op string, form url.Values) (string, error) {
	ctxName := s.cfg.Context
	if c := form.Get("context"); c != "" && c != ctxName {
		return "", nil
	}
	row := func(mb store.Mailbox) string {
		v := []string{"uniqueid=" + url.QueryEscape(mb.IMSI), "context=" + url.QueryEscape(ctxName),
			"mailbox=" + url.QueryEscape(mb.MSISDN), "password=", "fullname=" + url.QueryEscape(mb.MSISDN)}
		return strings.Join(v, "&")
	}
	switch op {
	case "single":
		box := form.Get("mailbox")
		if box == "" || strings.ContainsAny(box, "%_ ") {
			return "", nil
		}
		mb, err := s.be.FindMailbox(ctx, box)
		if errors.Is(err, store.ErrNotFound) || err == nil && (!mb.Enabled || mb.MSISDN != store.Key(box)) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		return row(mb), nil
	case "multi":
		all, err := s.be.Mailboxes(ctx)
		if err != nil {
			return "", err
		}
		sort.Slice(all, func(i, j int) bool { return all[i].MSISDN < all[j].MSISDN })
		var lines []string
		for _, mb := range all {
			if mb.Enabled && mb.MSISDN != "" {
				lines = append(lines, row(mb))
			}
		}
		return strings.Join(lines, "\n"), nil
	case "require":
		// The columns app_voicemail asks for exist (or are not needed).
		return "0", nil
	}
	// update, store, destroy, static: Asterisk never changes mailboxes.
	return "", nil
}
