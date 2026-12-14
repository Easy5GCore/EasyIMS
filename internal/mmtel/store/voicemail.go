package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// digitsRe is a mailbox number: an MSISDN's digits.
var digitsRe = regexp.MustCompile(`^[0-9]{3,20}$`)

// Mailbox is a subscriber's voicemail box (ADR-0033).
type Mailbox struct {
	IMSI   string `json:"imsi"`
	MSISDN string `json:"msisdn" doc:"The mailbox number (the subscriber's MSISDN)"`
	// Enabled: unanswered calls may go to voicemail, and the subscriber
	// may listen to the mailbox.
	Enabled bool `json:"enabled"`
	// Which unanswered calls go to voicemail (an explicit forward the
	// subscriber set for the same condition wins).
	OnBusy        bool `json:"on_busy"`
	OnNoAnswer    bool `json:"on_no_answer"`
	OnUnreachable bool `json:"on_unreachable"`
	HasPIN        bool `json:"has_pin"`
	pinHash       string
	PINSetAt      *time.Time `json:"pin_set_at,omitempty" required:"false"`
	PINFailures   int        `json:"pin_failures"`
	LockedUntil   *time.Time `json:"locked_until,omitempty" required:"false"`
	// Message counts as last reported.
	New      int        `json:"new"`
	Old      int        `json:"old"`
	Urgent   int        `json:"urgent"`
	CountsAt *time.Time `json:"counts_at,omitempty" required:"false"`
	// SMSNew is the count the last SMS indication carried (nil: none).
	SMSNew    *int       `json:"sms_new,omitempty" required:"false"`
	SMSAt     *time.Time `json:"sms_at,omitempty" required:"false"`
	UpdatedAt time.Time  `json:"updated_at"`
	UpdatedBy string     `json:"updated_by"`
}

// PINHash is the stored hash ("" when no PIN is set).
func (m Mailbox) PINHash() string { return m.pinHash }

// WithPINHash returns a copy holding a hash (tests and in-memory backends).
func (m Mailbox) WithPINHash(h string) Mailbox {
	m.pinHash, m.HasPIN = h, h != ""
	return m
}

// Locked says whether PIN entry is locked at now.
func (m Mailbox) Locked(now time.Time) bool {
	return m.LockedUntil != nil && now.Before(*m.LockedUntil)
}

// MailboxSettings are what an operator changes.
type MailboxSettings struct {
	IMSI, MSISDN                      string
	Enabled                           bool
	OnBusy, OnNoAnswer, OnUnreachable bool
	Actor                             string
}

const mailboxCols = `imsi, msisdn, enabled, on_busy, on_no_answer, on_unreachable, COALESCE(pin_hash,''), pin_set_at, pin_failures,
locked_until, new_msgs, old_msgs, urgent_msgs, counts_at, sms_new, sms_at, updated_at, updated_by`

func scanMailbox(row interface{ Scan(...any) error }) (Mailbox, error) {
	var m Mailbox
	var pinAt, locked, countsAt, smsAt sql.NullTime
	var smsNew sql.NullInt64
	if err := row.Scan(&m.IMSI, &m.MSISDN, &m.Enabled, &m.OnBusy, &m.OnNoAnswer, &m.OnUnreachable, &m.pinHash, &pinAt, &m.PINFailures,
		&locked, &m.New, &m.Old, &m.Urgent, &countsAt, &smsNew, &smsAt, &m.UpdatedAt, &m.UpdatedBy); err != nil {
		return m, err
	}
	m.HasPIN = m.pinHash != ""
	t := func(n sql.NullTime) *time.Time {
		if !n.Valid {
			return nil
		}
		v := n.Time
		return &v
	}
	m.PINSetAt, m.LockedUntil, m.CountsAt, m.SMSAt = t(pinAt), t(locked), t(countsAt), t(smsAt)
	if smsNew.Valid {
		n := int(smsNew.Int64)
		m.SMSNew = &n
	}
	return m, nil
}

// Mailbox loads a subscriber's mailbox (ErrNotFound when it was never set).
func (s *Store) Mailbox(ctx context.Context, imsi string) (Mailbox, error) {
	m, err := scanMailbox(s.db.QueryRowContext(ctx, `SELECT `+mailboxCols+` FROM voicemail_boxes WHERE imsi = ?`, imsi))
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// FindMailbox resolves an identity (IMPU, tel URI, number, IMSI or the
// mailbox number) to a mailbox.
func (s *Store) FindMailbox(ctx context.Context, identity string) (Mailbox, error) {
	k := Key(identity)
	if k == "" {
		return Mailbox{}, ErrNotFound
	}
	if imsiRe.MatchString(k) {
		if m, err := s.Mailbox(ctx, k); err == nil || !errors.Is(err, ErrNotFound) {
			return m, err
		}
	}
	m, err := scanMailbox(s.db.QueryRowContext(ctx, `SELECT `+mailboxCols+` FROM voicemail_boxes WHERE msisdn = ? ORDER BY imsi LIMIT 1`, k))
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// Mailboxes lists every mailbox row.
func (s *Store) Mailboxes(ctx context.Context) ([]Mailbox, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+mailboxCols+` FROM voicemail_boxes ORDER BY msisdn, imsi`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Mailbox{}
	for rows.Next() {
		m, err := scanMailbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PutMailbox creates or changes a mailbox's settings.
func (s *Store) PutMailbox(ctx context.Context, c MailboxSettings) (Mailbox, error) {
	if !imsiRe.MatchString(c.IMSI) {
		return Mailbox{}, fmt.Errorf("bad IMSI")
	}
	if !digitsRe.MatchString(c.MSISDN) {
		return Mailbox{}, fmt.Errorf("the subscriber has no MSISDN: a mailbox is numbered by it")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO voicemail_boxes (imsi, msisdn, enabled, on_busy, on_no_answer, on_unreachable, updated_by)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE msisdn = VALUES(msisdn), enabled = VALUES(enabled), on_busy = VALUES(on_busy),
  on_no_answer = VALUES(on_no_answer), on_unreachable = VALUES(on_unreachable), updated_by = VALUES(updated_by),
  updated_at = CURRENT_TIMESTAMP(6)`,
		c.IMSI, c.MSISDN, c.Enabled, c.OnBusy, c.OnNoAnswer, c.OnUnreachable, trunc(c.Actor, 64))
	if err != nil {
		return Mailbox{}, err
	}
	return s.Mailbox(ctx, c.IMSI)
}

// SetPIN stores a PIN hash ("" removes the PIN) and clears the failures.
func (s *Store) SetPIN(ctx context.Context, imsi, hash, actor string) error {
	var v, at any
	if hash != "" {
		v, at = hash, time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE voicemail_boxes SET pin_hash = ?, pin_set_at = ?, pin_failures = 0, locked_until = NULL,
updated_by = ?, updated_at = CURRENT_TIMESTAMP(6) WHERE imsi = ?`, v, at, trunc(actor, 64), imsi)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PINResult records a PIN check: a success clears the failures; a failure
// counts, and the lockAfter-th in a row locks entry for lockFor.
func (s *Store) PINResult(ctx context.Context, imsi string, ok bool, lockAfter int, lockFor time.Duration) error {
	if ok {
		_, err := s.db.ExecContext(ctx, `UPDATE voicemail_boxes SET pin_failures = 0, locked_until = NULL WHERE imsi = ?`, imsi)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE voicemail_boxes SET pin_failures = pin_failures + 1,
locked_until = IF(pin_failures >= ?, ?, locked_until) WHERE imsi = ?`, lockAfter, time.Now().UTC().Add(lockFor), imsi)
	return err
}

// SetCounts stores the message counts and returns the mailbox as it was
// before (ErrNotFound when there is none).
func (s *Store) SetCounts(ctx context.Context, imsi string, newMsgs, oldMsgs, urgent int) (Mailbox, error) {
	prev, err := s.Mailbox(ctx, imsi)
	if err != nil {
		return prev, err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE voicemail_boxes SET new_msgs = ?, old_msgs = ?, urgent_msgs = ?, counts_at = CURRENT_TIMESTAMP(6)
WHERE imsi = ?`, newMsgs, oldMsgs, urgent, imsi)
	return prev, err
}

// SetSMSSent records the count an SMS indication carried.
func (s *Store) SetSMSSent(ctx context.Context, imsi string, n int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE voicemail_boxes SET sms_new = ?, sms_at = CURRENT_TIMESTAMP(6) WHERE imsi = ?`, n, imsi)
	return err
}

// DeleteMailbox removes a mailbox row and its subscriptions (the messages
// are files, removed by the agent).
func (s *Store) DeleteMailbox(ctx context.Context, imsi string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM mwi_subscriptions WHERE imsi = ?`, imsi); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM voicemail_boxes WHERE imsi = ?`, imsi)
	return err
}

// MWISub is a message-summary subscription's dialog.
type MWISub struct {
	ID        string    `json:"-"`
	IMSI      string    `json:"imsi"`
	CallID    string    `json:"-"`
	LocalTag  string    `json:"-"`
	RemoteTag string    `json:"-"`
	LocalURI  string    `json:"-"`
	RemoteURI string    `json:"identity" doc:"Who subscribed (the phone's public identity)"`
	Target    string    `json:"-"`
	Routes    []string  `json:"-"`
	CSeq      int       `json:"-"`
	UserAgent string    `json:"user_agent"`
	Expires   time.Time `json:"expires"`
	Created   time.Time `json:"created"`
}

const mwiCols = `id, imsi, call_id, local_tag, remote_tag, local_uri, remote_uri, target, routes, cseq, user_agent, expires_at, created_at`

func scanMWI(row interface{ Scan(...any) error }) (MWISub, error) {
	var m MWISub
	var routes string
	if err := row.Scan(&m.ID, &m.IMSI, &m.CallID, &m.LocalTag, &m.RemoteTag, &m.LocalURI, &m.RemoteURI, &m.Target, &routes, &m.CSeq,
		&m.UserAgent, &m.Expires, &m.Created); err != nil {
		return m, err
	}
	_ = json.Unmarshal([]byte(routes), &m.Routes)
	return m, nil
}

// PutMWISub creates or refreshes a subscription.
func (s *Store) PutMWISub(ctx context.Context, m MWISub) error {
	routes, _ := json.Marshal(m.Routes)
	if m.Routes == nil {
		routes = []byte("[]")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO mwi_subscriptions (id, imsi, call_id, local_tag, remote_tag, local_uri, remote_uri, target, routes, cseq, user_agent, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE target = VALUES(target), routes = VALUES(routes), cseq = GREATEST(cseq, VALUES(cseq)),
  user_agent = VALUES(user_agent), expires_at = VALUES(expires_at)`,
		trunc(m.ID, 191), m.IMSI, trunc(m.CallID, 255), trunc(m.LocalTag, 64), trunc(m.RemoteTag, 128), trunc(m.LocalURI, 512),
		trunc(m.RemoteURI, 512), trunc(m.Target, 512), string(routes), m.CSeq, trunc(m.UserAgent, 255), m.Expires.UTC())
	return err
}

// SetMWICSeq stores the CSeq of the last NOTIFY sent in a subscription.
func (s *Store) SetMWICSeq(ctx context.Context, id string, cseq int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE mwi_subscriptions SET cseq = GREATEST(cseq, ?) WHERE id = ?`, cseq, id)
	return err
}

// DeleteMWISub ends a subscription.
func (s *Store) DeleteMWISub(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM mwi_subscriptions WHERE id = ?`, id)
	return err
}

// MWISubs lists the subscriptions that have not expired (of one
// subscriber when imsi is set).
func (s *Store) MWISubs(ctx context.Context, imsi string) ([]MWISub, error) {
	q, args := `SELECT `+mwiCols+` FROM mwi_subscriptions WHERE expires_at > ?`, []any{time.Now().UTC()}
	if imsi != "" {
		q += ` AND imsi = ?`
		args = append(args, imsi)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MWISub{}
	for rows.Next() {
		m, err := scanMWI(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SweepMWISubs removes expired subscriptions.
func (s *Store) SweepMWISubs(ctx context.Context) (int, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM mwi_subscriptions WHERE expires_at <= ?`, time.Now().UTC())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}
