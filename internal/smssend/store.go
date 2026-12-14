package smssend

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SendRecord states.
const (
	StateRunning     = "running"     // submitting messages
	StateFollowing   = "following"   // all submitted, following delivery
	StateDone        = "done"        // finished (see the counts for failures)
	StateCancelled   = "cancelled"   // stopped by a user
	StateFailed      = "failed"      // stopped by an error
	StateInterrupted = "interrupted" // easyims-api restarted meanwhile
)

// Recipient states.
const (
	RecPending   = "pending"   // not handed to the SMSC yet
	RecSubmitted = "submitted" // the SMSC accepted it; delivery not confirmed
	RecDelivered = "delivered" // the phone acknowledged it
	RecFailed    = "failed"    // refused, failed or expired
	RecCancelled = "cancelled" // never sent, or withdrawn from the SMSC queue
)

// SendCounts are a send's recipients by state.
type SendCounts struct {
	Pending   int `json:"pending"`
	Submitted int `json:"submitted"`
	Delivered int `json:"delivered"`
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled"`
}

// SendRecord is a send in the history.
type SendRecord struct {
	ID         uint64     `json:"id"`
	JobID      *uint64    `json:"job_id,omitempty" required:"false"`
	State      string     `json:"state" enum:"running,following,done,cancelled,failed,interrupted"`
	Sender     string     `json:"sender"`
	Source     string     `json:"source" enum:"numbers,all,list"`
	ListName   string     `json:"list_name,omitempty" required:"false"`
	Recipients int        `json:"recipients"`
	Parts      int        `json:"parts" doc:"Messages one recipient receives (concatenated parts)"`
	Encoding   string     `json:"encoding" enum:"gsm7,ucs2"`
	Chars      int        `json:"characters"`
	Flash      bool       `json:"flash"`
	RatePerMin int        `json:"rate_per_minute"`
	Error      string     `json:"error,omitempty" required:"false"`
	CreatedBy  string     `json:"created_by"`
	Via        string     `json:"via" enum:"session,token"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at,omitempty" required:"false"`
	FinishedAt *time.Time `json:"finished_at,omitempty" required:"false"`
	Counts     SendCounts `json:"counts"`
	// HasText is false once the retention cleared the text.
	HasText bool `json:"has_text"`
	// Text is only filled in for a reveal (permission sms.content, audited).
	Text string `json:"text,omitempty" required:"false"`
}

// Active says whether the send is still working.
func (s SendRecord) Active() bool { return s.State == StateRunning || s.State == StateFollowing }

// SendRecipient is one recipient of a send.
type SendRecipient struct {
	Seq       int       `json:"seq"`
	Number    string    `json:"number"`
	State     string    `json:"state" enum:"pending,submitted,delivered,failed,cancelled"`
	Reason    string    `json:"reason,omitempty" required:"false" doc:"Why it failed or is still waiting"`
	UpdatedAt time.Time `json:"updated_at"`
	smppIDs   []string
	smscIDs   []string
}

// RecipientList is a saved recipient list.
type RecipientList struct {
	ID          uint64    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Size        int       `json:"size"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Numbers is only in a single list's answer.
	Numbers []string `json:"numbers,omitempty" required:"false"`
}

// ErrNotFound means no such send or list.
var ErrNotFound = errors.New("not found")

// ErrExists means a list with that name exists.
var ErrExists = errors.New("a list with that name already exists")

// Store keeps lists and sends.
type Store struct{ db *sql.DB }

// NewStore returns a store on the app database.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// --- lists ---

const listCols = `id, name, description, size, created_by, created_at, updated_at`

func scanList(r interface{ Scan(...any) error }) (RecipientList, error) {
	var l RecipientList
	err := r.Scan(&l.ID, &l.Name, &l.Description, &l.Size, &l.CreatedBy, &l.CreatedAt, &l.UpdatedAt)
	return l, err
}

// Lists returns the saved lists, without their numbers.
func (s *Store) Lists(ctx context.Context) ([]RecipientList, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+listCols+` FROM sms_recipient_lists ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RecipientList{}
	for rows.Next() {
		l, err := scanList(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// GetList returns a list with its numbers.
func (s *Store) GetList(ctx context.Context, id uint64) (*RecipientList, error) {
	var nums string
	var l RecipientList
	err := s.db.QueryRowContext(ctx, `SELECT `+listCols+`, numbers FROM sms_recipient_lists WHERE id = ?`, id).
		Scan(&l.ID, &l.Name, &l.Description, &l.Size, &l.CreatedBy, &l.CreatedAt, &l.UpdatedAt, &nums)
	if err != nil {
		return nil, notFound(err)
	}
	l.Numbers = []string{}
	for _, n := range strings.Split(nums, "\n") {
		if n != "" {
			l.Numbers = append(l.Numbers, n)
		}
	}
	return &l, nil
}

// SaveList creates (id 0) or replaces a list. numbers are already
// normalised.
func (s *Store) SaveList(ctx context.Context, id uint64, name, desc string, numbers []string, by string) (uint64, error) {
	joined := strings.Join(numbers, "\n")
	var err error
	if id == 0 {
		var res sql.Result
		res, err = s.db.ExecContext(ctx, `INSERT INTO sms_recipient_lists (name, description, numbers, size, created_by) VALUES (?,?,?,?,?)`,
			name, desc, joined, len(numbers), by)
		if err == nil {
			n, _ := res.LastInsertId()
			id = uint64(n)
		}
	} else {
		var res sql.Result
		res, err = s.db.ExecContext(ctx, `UPDATE sms_recipient_lists SET name=?, description=?, numbers=?, size=? WHERE id=?`,
			name, desc, joined, len(numbers), id)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				// MySQL reports 0 for an unchanged row: check it exists.
				if _, e := s.GetList(ctx, id); e != nil {
					return 0, e
				}
			}
		}
	}
	if err != nil && strings.Contains(err.Error(), "Duplicate entry") {
		return 0, ErrExists
	}
	return id, err
}

// DeleteList removes a list.
func (s *Store) DeleteList(ctx context.Context, id uint64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sms_recipient_lists WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- sends ---

const sendCols = `s.id, s.job_id, s.state, s.sender, s.source, s.list_name, s.recipients, s.parts, s.encoding, s.chars, s.flash,
	s.rate_per_min, s.error, s.created_by, s.via, s.created_at, s.started_at, s.finished_at, s.text IS NOT NULL,
	COALESCE(SUM(r.state='pending'),0), COALESCE(SUM(r.state='submitted'),0), COALESCE(SUM(r.state='delivered'),0),
	COALESCE(SUM(r.state='failed'),0), COALESCE(SUM(r.state='cancelled'),0)
	FROM sms_sends s LEFT JOIN sms_send_recipients r ON r.send_id = s.id`

func scanSend(r interface{ Scan(...any) error }) (SendRecord, error) {
	var x SendRecord
	var job sql.NullInt64
	var started, finished sql.NullTime
	err := r.Scan(&x.ID, &job, &x.State, &x.Sender, &x.Source, &x.ListName, &x.Recipients, &x.Parts, &x.Encoding, &x.Chars, &x.Flash,
		&x.RatePerMin, &x.Error, &x.CreatedBy, &x.Via, &x.CreatedAt, &started, &finished, &x.HasText,
		&x.Counts.Pending, &x.Counts.Submitted, &x.Counts.Delivered, &x.Counts.Failed, &x.Counts.Cancelled)
	if job.Valid {
		v := uint64(job.Int64)
		x.JobID = &v
	}
	if started.Valid {
		x.StartedAt = &started.Time
	}
	if finished.Valid {
		x.FinishedAt = &finished.Time
	}
	return x, err
}

// Sends returns the newest sends first.
func (s *Store) Sends(ctx context.Context, limit int) ([]SendRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sendCols+` GROUP BY s.id ORDER BY s.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SendRecord{}
	for rows.Next() {
		x, err := scanSend(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// GetSend returns one send; withText adds its text.
func (s *Store) GetSend(ctx context.Context, id uint64, withText bool) (*SendRecord, error) {
	x, err := scanSend(s.db.QueryRowContext(ctx, `SELECT `+sendCols+` WHERE s.id = ? GROUP BY s.id`, id))
	if err != nil {
		return nil, notFound(err)
	}
	if withText {
		var t sql.NullString
		if err := s.db.QueryRowContext(ctx, `SELECT text FROM sms_sends WHERE id = ?`, id).Scan(&t); err == nil {
			x.Text = t.String
		}
	}
	return &x, nil
}

func (s *Store) sendText(ctx context.Context, id uint64) (string, error) {
	var t sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT text FROM sms_sends WHERE id = ?`, id).Scan(&t)
	return t.String, notFound(err)
}

// newSend records a send and its recipients.
func (s *Store) newSend(ctx context.Context, x SendRecord, text string, numbers []string) (uint64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO sms_sends (state, sender, source, list_name, recipients, parts, encoding, chars, flash, rate_per_min, text, created_by, via)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		StateRunning, x.Sender, x.Source, x.ListName, len(numbers), x.Parts, x.Encoding, x.Chars, x.Flash, x.RatePerMin, text, x.CreatedBy, x.Via)
	if err != nil {
		return 0, err
	}
	n, _ := res.LastInsertId()
	id := uint64(n)
	for i := 0; i < len(numbers); i += 500 {
		end := min(i+500, len(numbers))
		var q strings.Builder
		var args []any
		q.WriteString(`INSERT INTO sms_send_recipients (send_id, seq, number) VALUES `)
		for j := i; j < end; j++ {
			if j > i {
				q.WriteByte(',')
			}
			q.WriteString("(?,?,?)")
			args = append(args, id, j, numbers[j])
		}
		if _, err := tx.ExecContext(ctx, q.String(), args...); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func (s *Store) setJob(ctx context.Context, id, job uint64) {
	_, _ = s.db.ExecContext(ctx, `UPDATE sms_sends SET job_id = ? WHERE id = ?`, job, id)
}

func (s *Store) setState(ctx context.Context, id uint64, state, errText string) error {
	q := `UPDATE sms_sends SET state = ?, error = ?`
	switch state {
	case StateRunning:
		q += `, started_at = COALESCE(started_at, UTC_TIMESTAMP(3))`
	case StateFollowing:
	default:
		q += `, finished_at = UTC_TIMESTAMP(3)`
	}
	if len(errText) > 500 {
		errText = errText[:500]
	}
	_, err := s.db.ExecContext(ctx, q+` WHERE id = ?`, state, errText, id)
	return err
}

// Recipients returns a send's recipients, optionally of one state.
func (s *Store) Recipients(ctx context.Context, id uint64, state string, limit, offset int) ([]SendRecipient, int, error) {
	where, args := ` WHERE send_id = ?`, []any{id}
	if state != "" {
		where += ` AND state = ?`
		args = append(args, state)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sms_send_recipients`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT seq, number, state, reason, updated_at, smpp_ids, smsc_ids FROM sms_send_recipients`+where+` ORDER BY seq LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []SendRecipient{}
	for rows.Next() {
		var r SendRecipient
		var sm, sc string
		if err := rows.Scan(&r.Seq, &r.Number, &r.State, &r.Reason, &r.UpdatedAt, &sm, &sc); err != nil {
			return nil, 0, err
		}
		r.smppIDs, r.smscIDs = splitIDs(sm), splitIDs(sc)
		out = append(out, r)
	}
	return out, total, rows.Err()
}

func splitIDs(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

func (s *Store) setRecipient(ctx context.Context, id uint64, seq int, state, reason string, smpp, smsc []string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sms_send_recipients SET state = ?, reason = ?, smpp_ids = ?, smsc_ids = ? WHERE send_id = ? AND seq = ?`,
		state, trunc(reason, 250), trunc(strings.Join(smpp, ","), 250), trunc(strings.Join(smsc, ","), 500), id, seq)
	return err
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// open returns the recipients still to follow (submitted).
func (s *Store) submitted(ctx context.Context, id uint64) ([]SendRecipient, error) {
	r, _, err := s.Recipients(ctx, id, RecSubmitted, 1000000, 0)
	return r, err
}

// pendingFrom returns the recipients not yet handed over.
func (s *Store) pending(ctx context.Context, id uint64) ([]SendRecipient, error) {
	r, _, err := s.Recipients(ctx, id, RecPending, 1000000, 0)
	return r, err
}

// cancelPending marks every pending recipient cancelled.
func (s *Store) cancelPending(ctx context.Context, id uint64, reason string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sms_send_recipients SET state = ?, reason = ? WHERE send_id = ? AND state = ?`, RecCancelled, reason, id, RecPending)
	return err
}

// Recover ends sends a restart interrupted.
func (s *Store) Recover(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE sms_send_recipients r JOIN sms_sends s ON s.id = r.send_id
		SET r.state = ?, r.reason = 'easyims-api restarted before it was sent' WHERE s.state = ? AND r.state = ?`, RecCancelled, StateRunning, RecPending); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE sms_sends SET state = ?, error = 'easyims-api restarted while this send was running', finished_at = UTC_TIMESTAMP(3)
		WHERE state IN (?, ?)`, StateInterrupted, StateRunning, StateFollowing)
	return err
}

// Sweep clears old texts and drops old sends, as the settings say.
func (s *Store) Sweep(ctx context.Context, st SendSettings) error {
	if st.TextDays > 0 {
		if _, err := s.db.ExecContext(ctx, `UPDATE sms_sends SET text = NULL WHERE text IS NOT NULL AND finished_at IS NOT NULL AND finished_at < ?`,
			time.Now().UTC().AddDate(0, 0, -st.TextDays)); err != nil {
			return fmt.Errorf("clear old texts: %w", err)
		}
	}
	if st.HistoryDays > 0 {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM sms_sends WHERE finished_at IS NOT NULL AND finished_at < ?`,
			time.Now().UTC().AddDate(0, 0, -st.HistoryDays)); err != nil {
			return fmt.Errorf("drop old sends: %w", err)
		}
	}
	return nil
}
