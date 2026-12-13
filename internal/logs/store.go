package logs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
)

// Destination is a remote server that receives log batches over SFTP.
type Destination struct {
	ID              uint64   `json:"id"`
	Name            string   `json:"name"`
	Host            string   `json:"host"`
	Port            int      `json:"port"`
	User            string   `json:"user"`
	RemoteDir       string   `json:"remote_dir"`
	Functions       []string `json:"functions" doc:"Function IDs to ship; empty ships every function"`
	MaxPriority     int      `json:"max_priority" doc:"Ship entries with priority <= this (0 emerg … 7 debug)"`
	IntervalSeconds int      `json:"interval_seconds"`
	Format          string   `json:"format" enum:"jsonl,syslog"`
	Gzip            bool     `json:"gzip"`
	Enabled         bool     `json:"enabled"`

	PublicKey            string `json:"public_key" doc:"EasyIMS's ed25519 public key for this destination"`
	PublicKeyFingerprint string `json:"public_key_fingerprint"`
	AuthorizedKeysLine   string `json:"authorized_keys_line" doc:"Line to add to the remote account's ~/.ssh/authorized_keys"`

	HostKey            string     `json:"host_key,omitempty" doc:"The accepted (pinned) server host key"`
	HostKeyFingerprint string     `json:"host_key_fingerprint,omitempty"`
	HostKeyAcceptedAt  *time.Time `json:"host_key_accepted_at,omitempty"`

	Status    DestinationStatus `json:"status"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`

	cursor  string
	startAt time.Time
}

// DestinationStatus is the shipping state of a destination.
type DestinationStatus struct {
	State         string     `json:"state" enum:"disabled,needs_host_key,pending,ok,error" doc:"Summary state"`
	Running       bool       `json:"running"`
	LastRunAt     *time.Time `json:"last_run_at,omitempty"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	LastErrorAt   *time.Time `json:"last_error_at,omitempty"`
	LastFile      string     `json:"last_file,omitempty"`
	LastLines     int        `json:"last_lines"`
	ShippedLines  int64      `json:"shipped_lines"`
	ShippedFiles  int64      `json:"shipped_files"`
	// ShippedThrough is the time of the newest entry shipped so far.
	ShippedThrough *time.Time `json:"shipped_through,omitempty"`
	Backlog        int        `json:"backlog" doc:"Entries waiting to be shipped at the last run"`
	BacklogCapped  bool       `json:"backlog_capped,omitempty" doc:"The backlog is at least this large"`
	NextRunAt      *time.Time `json:"next_run_at,omitempty"`
}

// DestinationInput is the editable part of a destination.
type DestinationInput struct {
	Name            string   `json:"name" minLength:"1" maxLength:"64"`
	Host            string   `json:"host" minLength:"1" maxLength:"253"`
	Port            int      `json:"port" required:"false" minimum:"1" maximum:"65535" default:"22"`
	User            string   `json:"user" minLength:"1" maxLength:"64"`
	RemoteDir       string   `json:"remote_dir" minLength:"1" maxLength:"512" doc:"Absolute, or relative to the account's home"`
	Functions       []string `json:"functions" required:"false" maxItems:"64"`
	MaxPriority     int      `json:"max_priority" required:"false" minimum:"0" maximum:"7" default:"6"`
	IntervalSeconds int      `json:"interval_seconds" required:"false" minimum:"60" maximum:"86400" default:"300"`
	Format          string   `json:"format" required:"false" enum:"jsonl,syslog" default:"jsonl"`
	Gzip            bool     `json:"gzip" required:"false"`
	Enabled         bool     `json:"enabled" required:"false"`
}

var (
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.\-]{0,63}$`)
	hostRe = regexp.MustCompile(`^(\[?[0-9A-Fa-f:.]+\]?|[A-Za-z0-9]([A-Za-z0-9\-]{0,62})(\.[A-Za-z0-9]([A-Za-z0-9\-]{0,62}))*\.?)$`)
	userRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-]{0,63}$`)
)

// Validate checks the input against the catalog.
func (in *DestinationInput) Validate(c *Catalog) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Host = strings.TrimSpace(in.Host)
	in.RemoteDir = strings.TrimSpace(in.RemoteDir)
	switch {
	case !nameRe.MatchString(in.Name):
		return errors.New("name: letters, digits, spaces, '.', '_' and '-' (up to 64)")
	case !hostRe.MatchString(in.Host):
		return errors.New("host: a host name or IP address")
	case in.Port < 1 || in.Port > 65535:
		return errors.New("port: 1-65535")
	case !userRe.MatchString(in.User):
		return errors.New("user: letters, digits, '.', '_' and '-'")
	case in.RemoteDir == "" || strings.ContainsAny(in.RemoteDir, "\x00\r\n"):
		return errors.New("remote directory: required, one line")
	case in.MaxPriority < 0 || in.MaxPriority > 7:
		return errors.New("priority: 0-7")
	case in.IntervalSeconds < 60 || in.IntervalSeconds > 86400:
		return errors.New("interval: 60 seconds to 24 hours")
	case in.Format != FormatJSONL && in.Format != FormatSyslog:
		return errors.New("format: jsonl or syslog")
	}
	for _, seg := range strings.Split(in.RemoteDir, "/") {
		if seg == ".." {
			return errors.New("remote directory: no '..'")
		}
	}
	in.RemoteDir = path.Clean(in.RemoteDir)
	seen := map[string]bool{}
	var fns []string
	for _, f := range in.Functions {
		if _, ok := c.Function(f); !ok {
			return fmt.Errorf("unknown function %q", f)
		}
		if !seen[f] {
			seen[f] = true
			fns = append(fns, f)
		}
	}
	if fns == nil {
		fns = []string{}
	}
	in.Functions = fns
	return nil
}

// ErrNotFound is returned for unknown destinations.
var ErrNotFound = errors.New("log destination not found")

// ErrDuplicateName is returned when the name is taken.
var ErrDuplicateName = errors.New("a log destination with this name already exists")

// Store keeps destinations in the management database.
type Store struct {
	db *sql.DB
}

// NewStore returns a store.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

const destColumns = `id, name, host, port, username, remote_dir, functions, max_priority, interval_seconds,
	format, gzip, enabled, public_key, public_key_fp, host_key, host_key_fp, host_key_accepted_at,
	journal_cursor, start_at, shipped_through, last_run_at, last_success_at, last_error, last_error_at,
	last_file, last_lines, shipped_lines, shipped_files, backlog, backlog_capped, created_at, updated_at`

type scanner interface{ Scan(...any) error }

func scanDest(r scanner) (*Destination, error) {
	var d Destination
	var fns string
	var lastErr sql.NullString
	var accepted, through, lastRun, lastOK, lastErrAt sql.NullTime
	err := r.Scan(&d.ID, &d.Name, &d.Host, &d.Port, &d.User, &d.RemoteDir, &fns, &d.MaxPriority, &d.IntervalSeconds,
		&d.Format, &d.Gzip, &d.Enabled, &d.PublicKey, &d.PublicKeyFingerprint, &d.HostKey, &d.HostKeyFingerprint, &accepted,
		&d.cursor, &d.startAt, &through, &lastRun, &lastOK, &lastErr, &lastErrAt,
		&d.Status.LastFile, &d.Status.LastLines, &d.Status.ShippedLines, &d.Status.ShippedFiles, &d.Status.Backlog, &d.Status.BacklogCapped,
		&d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(fns), &d.Functions); err != nil || d.Functions == nil {
		d.Functions = []string{}
	}
	tp := func(n sql.NullTime) *time.Time {
		if !n.Valid {
			return nil
		}
		t := n.Time.UTC()
		return &t
	}
	d.HostKeyAcceptedAt = tp(accepted)
	d.Status.ShippedThrough = tp(through)
	d.Status.LastRunAt = tp(lastRun)
	d.Status.LastSuccessAt = tp(lastOK)
	d.Status.LastErrorAt = tp(lastErrAt)
	d.Status.LastError = lastErr.String
	d.startAt = d.startAt.UTC()
	d.CreatedAt = d.CreatedAt.UTC()
	d.UpdatedAt = d.UpdatedAt.UTC()
	return &d, nil
}

// List returns every destination.
func (s *Store) List(ctx context.Context) ([]*Destination, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+destColumns+` FROM log_destinations ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Destination{}
	for rows.Next() {
		d, err := scanDest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Get returns one destination.
func (s *Store) Get(ctx context.Context, id uint64) (*Destination, error) {
	d, err := scanDest(s.db.QueryRowContext(ctx, `SELECT `+destColumns+` FROM log_destinations WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func isDuplicate(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Duplicate entry")
}

// Create inserts a destination and returns its ID.
func (s *Store) Create(ctx context.Context, in DestinationInput, startAt time.Time) (uint64, error) {
	fns, _ := json.Marshal(in.Functions)
	r, err := s.db.ExecContext(ctx, `INSERT INTO log_destinations
		(name, host, port, username, remote_dir, functions, max_priority, interval_seconds, format, gzip, enabled, start_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		in.Name, in.Host, in.Port, in.User, in.RemoteDir, string(fns), in.MaxPriority, in.IntervalSeconds, in.Format, in.Gzip, in.Enabled, startAt.UTC())
	if isDuplicate(err) {
		return 0, ErrDuplicateName
	}
	if err != nil {
		return 0, err
	}
	id, err := r.LastInsertId()
	return uint64(id), err
}

// Update changes the editable fields. If the host or port changed, the
// pinned host key is cleared (it belongs to the old server).
func (s *Store) Update(ctx context.Context, id uint64, in DestinationInput, clearHostKey bool) error {
	fns, _ := json.Marshal(in.Functions)
	q := `UPDATE log_destinations SET name=?, host=?, port=?, username=?, remote_dir=?, functions=?, max_priority=?,
		interval_seconds=?, format=?, gzip=?, enabled=?`
	if clearHostKey {
		q += `, host_key='', host_key_fp='', host_key_accepted_at=NULL`
	}
	r, err := s.db.ExecContext(ctx, q+` WHERE id=?`,
		in.Name, in.Host, in.Port, in.User, in.RemoteDir, string(fns), in.MaxPriority, in.IntervalSeconds, in.Format, in.Gzip, in.Enabled, id)
	if isDuplicate(err) {
		return ErrDuplicateName
	}
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		if _, err := s.Get(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// Delete removes a destination.
func (s *Store) Delete(ctx context.Context, id uint64) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM log_destinations WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetPublicKey records the destination's client public key.
func (s *Store) SetPublicKey(ctx context.Context, id uint64, pub, fp string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET public_key=?, public_key_fp=? WHERE id=?`, pub, fp, id)
	return err
}

// SetHostKey pins the server's host key.
func (s *Store) SetHostKey(ctx context.Context, id uint64, key, fp string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET host_key=?, host_key_fp=?, host_key_accepted_at=?, last_error=NULL WHERE id=?`,
		key, fp, at.UTC(), id)
	return err
}

// SaveProgress records a shipped batch (or a cursor move past filtered entries).
func (s *Store) SaveProgress(ctx context.Context, id uint64, p Progress) error {
	if p.Lines == 0 {
		_, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET journal_cursor=? WHERE id=?`, p.Cursor, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET journal_cursor=?, shipped_through=?, last_file=?, last_lines=?,
		shipped_lines=shipped_lines+?, shipped_files=shipped_files+1 WHERE id=?`,
		p.Cursor, p.LastEntry.UTC(), p.File, p.Lines, p.Lines, id)
	return err
}

// SaveRun records the outcome of a run.
func (s *Store) SaveRun(ctx context.Context, id uint64, at time.Time, res RunResult, runErr error) error {
	if runErr != nil {
		msg := runErr.Error()
		if len(msg) > 2000 {
			msg = msg[:2000]
		}
		if res.BacklogKnown {
			_, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET last_run_at=?, last_error=?, last_error_at=?,
				backlog=?, backlog_capped=? WHERE id=?`, at.UTC(), msg, at.UTC(), res.Backlog, res.BacklogCapped, id)
			return err
		}
		_, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET last_run_at=?, last_error=?, last_error_at=? WHERE id=?`,
			at.UTC(), msg, at.UTC(), id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET last_run_at=?, last_success_at=?, last_error=NULL,
		backlog=?, backlog_capped=? WHERE id=?`, at.UTC(), at.UTC(), res.Backlog, res.BacklogCapped, id)
	return err
}
