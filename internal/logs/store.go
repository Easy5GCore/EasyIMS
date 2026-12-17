package logs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// DestinationConfig is the editable, versioned part of a destination: its
// settings, not its credentials or state.
type DestinationConfig struct {
	Name      string `json:"name" minLength:"1" maxLength:"64"`
	Host      string `json:"host" minLength:"1" maxLength:"253"`
	Port      int    `json:"port" required:"false" minimum:"1" maximum:"65535" default:"514"`
	Transport string `json:"transport" required:"false" enum:"udp,tcp,tls" default:"tcp" doc:"udp: one datagram per message (RFC 5426); tcp: octet-counted stream (RFC 6587); tls: octet-counted stream inside TLS (RFC 5425)"`
	Format    string `json:"format" required:"false" enum:"rfc5424,rfc3164,json" default:"rfc5424" doc:"Message style: RFC 5424 syslog, RFC 3164 (BSD) syslog, or one JSON object per message"`
	Facility  int    `json:"facility" required:"false" minimum:"-1" maximum:"23" default:"16" doc:"Syslog facility number (16 is local0); -1 keeps each entry's own"`
	AppName   string `json:"app_name" required:"false" maxLength:"48" doc:"Program name written into every message; empty uses each entry's own"`
	Hostname  string `json:"hostname" required:"false" maxLength:"255" doc:"Host name written into every message; empty uses this appliance's"`

	Functions   []string `json:"functions" required:"false" maxItems:"64" doc:"Component (function) IDs to send; empty with no units sends everything"`
	Units       []string `json:"units" required:"false" maxItems:"128" doc:"Individual systemd units to send, in addition to the components"`
	MaxPriority int      `json:"max_priority" required:"false" minimum:"0" maximum:"7" default:"6" doc:"Send entries with priority <= this (0 emerg ... 7 debug): the minimum severity"`

	TLSServerName string `json:"tls_server_name" required:"false" maxLength:"253" doc:"Name the server's certificate must carry; empty uses the host"`
	TLSVerify     bool   `json:"tls_verify" required:"false" default:"true" doc:"Verify the server's certificate and name (turn off only for testing)"`

	MaxBacklog int  `json:"max_backlog" required:"false" minimum:"1000" maximum:"5000000" default:"200000" doc:"Entries kept waiting while the destination is unreachable; when more are waiting the oldest are dropped (and counted)"`
	Enabled    bool `json:"enabled" required:"false"`
}

// DestinationInput is a destination as submitted. The PEM fields are write
// only: they go into the secret store and are never returned.
type DestinationInput struct {
	DestinationConfig
	CAPEM         string `json:"ca_pem" required:"false" maxLength:"65536" doc:"CA bundle (PEM) the server's certificate must chain to; write-only. Empty keeps the stored one"`
	ClientCertPEM string `json:"client_cert_pem" required:"false" maxLength:"65536" doc:"Client certificate (PEM) for mutual TLS; write-only, give it with client_key_pem"`
	ClientKeyPEM  string `json:"client_key_pem" required:"false" maxLength:"65536" doc:"Client private key (PEM); write-only, never shown again"`
	ClearCA       bool   `json:"clear_ca" required:"false" doc:"Remove the stored CA bundle (the system roots are used)"`
	ClearClient   bool   `json:"clear_client_cert" required:"false" doc:"Remove the stored client certificate and key"`
}

// Destination is a syslog receiver of the central log.
type Destination struct {
	ID uint64 `json:"id"`
	DestinationConfig
	HasCA         bool `json:"has_ca" doc:"A CA bundle is stored"`
	HasClientCert bool `json:"has_client_cert" doc:"A client certificate and key are stored"`
	// NeedsReconfiguration marks a destination migrated from the SFTP
	// shipping of earlier versions: it keeps its name and filters, is
	// disabled, and ships nothing until it is saved again.
	NeedsReconfiguration bool `json:"needs_reconfiguration"`

	Status    DestinationStatus `json:"status"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`

	cursor  string
	startAt time.Time
}

// DestinationStatus is the delivery state of a destination.
type DestinationStatus struct {
	State         string     `json:"state" enum:"disabled,needs_reconfiguration,pending,ok,error" doc:"Summary state"`
	Running       bool       `json:"running" doc:"A batch is being sent right now"`
	LastRunAt     *time.Time `json:"last_run_at,omitempty"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	LastErrorAt   *time.Time `json:"last_error_at,omitempty"`
	SentMessages  int64      `json:"sent_messages" doc:"Messages delivered so far"`
	// SentThrough is the time of the newest entry sent so far.
	SentThrough   *time.Time `json:"sent_through,omitempty"`
	Backlog       int        `json:"backlog" doc:"Entries waiting to be sent, as counted at the last failure or catch-up"`
	BacklogCapped bool       `json:"backlog_capped,omitempty" doc:"The backlog is at least this large"`
	Dropped       int64      `json:"dropped" doc:"Entries dropped because the backlog exceeded the limit"`
}

var (
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.\-]{0,63}$`)
	hostRe = regexp.MustCompile(`^(\[?[0-9A-Fa-f:.]+\]?|[A-Za-z0-9]([A-Za-z0-9\-]{0,62})(\.[A-Za-z0-9]([A-Za-z0-9\-]{0,62}))*\.?)$`)
	// tokenRe is a syslog header token: printable ASCII, no spaces.
	tokenRe = regexp.MustCompile(`^[!-~]{1,255}$`)
)

// Normalize applies the defaults of omitted fields.
func (c *DestinationConfig) Normalize() {
	if c.Port == 0 {
		c.Port = 514
	}
	if c.Transport == "" {
		c.Transport = TransportTCP
	}
	if c.Format == "" {
		c.Format = MsgRFC5424
	}
	if c.MaxBacklog == 0 {
		c.MaxBacklog = 200000
	}
}

// Validate checks the configuration against the catalog and normalizes it.
func (c *DestinationConfig) Validate(cat *Catalog) error {
	c.Normalize()
	c.Name = strings.TrimSpace(c.Name)
	c.Host = strings.TrimSpace(c.Host)
	c.AppName = strings.TrimSpace(c.AppName)
	c.Hostname = strings.TrimSpace(c.Hostname)
	c.TLSServerName = strings.TrimSpace(c.TLSServerName)
	switch {
	case !nameRe.MatchString(c.Name):
		return errors.New("name: letters, digits, spaces, '.', '_' and '-' (up to 64)")
	case !hostRe.MatchString(c.Host):
		return errors.New("host: a host name or IP address")
	case c.Port < 1 || c.Port > 65535:
		return errors.New("port: 1-65535")
	case c.Transport != TransportUDP && c.Transport != TransportTCP && c.Transport != TransportTLS:
		return errors.New("transport: udp, tcp or tls")
	case c.Format != MsgRFC5424 && c.Format != MsgRFC3164 && c.Format != MsgJSON:
		return errors.New("format: rfc5424, rfc3164 or json")
	case c.Facility < -1 || c.Facility > 23:
		return errors.New("facility: 0-23, or -1 to keep each entry's own")
	case c.AppName != "" && !(tokenRe.MatchString(c.AppName) && len(c.AppName) <= 48):
		return errors.New("app name: up to 48 printable characters without spaces")
	case c.Hostname != "" && !tokenRe.MatchString(c.Hostname):
		return errors.New("hostname: printable characters without spaces")
	case c.MaxPriority < 0 || c.MaxPriority > 7:
		return errors.New("minimum severity: 0-7")
	case c.MaxBacklog < 1000 || c.MaxBacklog > 5_000_000:
		return errors.New("backlog limit: 1,000 to 5,000,000 entries")
	case c.TLSServerName != "" && !hostRe.MatchString(c.TLSServerName):
		return errors.New("server name: a host name or IP address")
	}
	seen := map[string]bool{}
	fns := []string{}
	for _, f := range c.Functions {
		if _, ok := cat.Function(f); !ok {
			return fmt.Errorf("unknown function %q", f)
		}
		if !seen[f] {
			seen[f] = true
			fns = append(fns, f)
		}
	}
	units := []string{}
	for _, u := range c.Units {
		if _, ok := cat.byUnit[u]; !ok {
			return fmt.Errorf("unit %q is not an EasyIMS log source", u)
		}
		if !seen["u:"+u] {
			seen["u:"+u] = true
			units = append(units, u)
		}
	}
	c.Functions, c.Units = fns, units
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

const destColumns = `id, name, host, port, transport, format, facility, app_name, hostname, functions, units, max_priority,
	tls_server_name, tls_verify, has_ca, has_client_cert, max_backlog, enabled, needs_reconfig,
	journal_cursor, start_at, shipped_through, last_run_at, last_success_at, last_error, last_error_at,
	shipped_lines, dropped_lines, backlog, backlog_capped, created_at, updated_at`

type scanner interface{ Scan(...any) error }

func scanDest(r scanner) (*Destination, error) {
	var d Destination
	var fns string
	var units, lastErr sql.NullString
	var through, lastRun, lastOK, lastErrAt sql.NullTime
	err := r.Scan(&d.ID, &d.Name, &d.Host, &d.Port, &d.Transport, &d.Format, &d.Facility, &d.AppName, &d.Hostname, &fns, &units, &d.MaxPriority,
		&d.TLSServerName, &d.TLSVerify, &d.HasCA, &d.HasClientCert, &d.MaxBacklog, &d.Enabled, &d.NeedsReconfiguration,
		&d.cursor, &d.startAt, &through, &lastRun, &lastOK, &lastErr, &lastErrAt,
		&d.Status.SentMessages, &d.Status.Dropped, &d.Status.Backlog, &d.Status.BacklogCapped,
		&d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(fns), &d.Functions); err != nil || d.Functions == nil {
		d.Functions = []string{}
	}
	if err := json.Unmarshal([]byte(units.String), &d.Units); err != nil || d.Units == nil {
		d.Units = []string{}
	}
	tp := func(n sql.NullTime) *time.Time {
		if !n.Valid {
			return nil
		}
		t := n.Time.UTC()
		return &t
	}
	d.Status.SentThrough = tp(through)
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

// Create inserts a destination and returns its ID. Shipping starts at
// startAt (it doesn't send old history).
func (s *Store) Create(ctx context.Context, c DestinationConfig, hasCA, hasClient bool, startAt time.Time) (uint64, error) {
	fns, _ := json.Marshal(c.Functions)
	units, _ := json.Marshal(c.Units)
	r, err := s.db.ExecContext(ctx, `INSERT INTO log_destinations
		(name, host, port, transport, format, facility, app_name, hostname, functions, units, max_priority,
		 tls_server_name, tls_verify, has_ca, has_client_cert, max_backlog, enabled, start_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.Name, c.Host, c.Port, c.Transport, c.Format, c.Facility, c.AppName, c.Hostname, string(fns), string(units), c.MaxPriority,
		c.TLSServerName, c.TLSVerify, hasCA, hasClient, c.MaxBacklog, c.Enabled, startAt.UTC())
	if isDuplicate(err) {
		return 0, ErrDuplicateName
	}
	if err != nil {
		return 0, err
	}
	id, err := r.LastInsertId()
	return uint64(id), err
}

// Update changes a destination. Saving clears the "needs reconfiguration"
// flag of a migrated destination.
func (s *Store) Update(ctx context.Context, id uint64, c DestinationConfig, hasCA, hasClient bool) error {
	fns, _ := json.Marshal(c.Functions)
	units, _ := json.Marshal(c.Units)
	r, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET name=?, host=?, port=?, transport=?, format=?, facility=?,
		app_name=?, hostname=?, functions=?, units=?, max_priority=?, tls_server_name=?, tls_verify=?, has_ca=?,
		has_client_cert=?, max_backlog=?, enabled=?, needs_reconfig=FALSE WHERE id=?`,
		c.Name, c.Host, c.Port, c.Transport, c.Format, c.Facility, c.AppName, c.Hostname, string(fns), string(units), c.MaxPriority,
		c.TLSServerName, c.TLSVerify, hasCA, hasClient, c.MaxBacklog, c.Enabled, id)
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

// SaveProgress records what a batch changed: the journal position, and when
// lines were sent or dropped, the counters. A batch sent clears the last error.
func (s *Store) SaveProgress(ctx context.Context, id uint64, p Progress) error {
	if p.Lines == 0 && p.Dropped == 0 {
		_, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET journal_cursor=? WHERE id=?`, p.Cursor, id)
		return err
	}
	if p.Lines == 0 {
		_, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET journal_cursor=?, dropped_lines=dropped_lines+? WHERE id=?`,
			p.Cursor, p.Dropped, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET journal_cursor=?, shipped_through=?, shipped_lines=shipped_lines+?,
		last_run_at=?, last_success_at=?, last_error=NULL WHERE id=?`,
		p.Cursor, p.LastEntry.UTC(), p.Lines, time.Now().UTC(), time.Now().UTC(), id)
	return err
}

// SaveFailure records a failed run and the backlog counted after it.
func (s *Store) SaveFailure(ctx context.Context, id uint64, at time.Time, res RunResult, runErr error) error {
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

// SaveCaughtUp records that nothing is waiting any more.
func (s *Store) SaveCaughtUp(ctx context.Context, id uint64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE log_destinations SET backlog=0, backlog_capped=FALSE WHERE id=?`, id)
	return err
}
