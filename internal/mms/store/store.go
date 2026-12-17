// Package store keeps the MMS sender identities in the "mms" MariaDB
// database (ADR-0030 decision 3). easyims-mm1, the MMS phone gateway (MM1), reads it to
// learn who sends a message (a per-subscriber token in the MMSC URL, or a
// static UE address) and whether a number is a local subscriber;
// easyims-api mirrors the HSS's subscribers into it and sets the tokens
// and addresses from the GUI.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Names of the database and its account.
const (
	Database = "mms"
	User     = "mms"
)

// ErrNotFound means there is no such subscriber.
var ErrNotFound = errors.New("no MMS record for this number")

// ErrInUse means another subscriber has the address.
var ErrInUse = errors.New("another subscriber has this address")

// MMSPhone is one subscriber's MMS identity.
type MMSPhone struct {
	MSISDN string `json:"msisdn"`
	IMSI   string `json:"imsi"`
	// HasToken says a token (and so a personal MMSC URL) is set.
	HasToken bool `json:"has_token"`
	// TokenHint is the token's first characters, to tell URLs apart.
	TokenHint  string     `json:"token_hint,omitempty" required:"false"`
	TokenSetAt *time.Time `json:"token_set_at,omitempty" required:"false"`
	TokenSetBy string     `json:"token_set_by,omitempty" required:"false"`
	StaticIP   string     `json:"static_ip,omitempty" required:"false"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty" required:"false"`
	LastSeenIP string     `json:"last_seen_ip,omitempty" required:"false"`
	LastAgent  string     `json:"last_seen_agent,omitempty" required:"false"`
	Sent       int        `json:"sent" doc:"Messages the MMS phone gateway (MM1) accepted from this subscriber"`
	Refused    int        `json:"refused" doc:"Messages the MMS phone gateway (MM1) refused from this subscriber"`
}

// Store is the database handle.
type Store struct{ db *sql.DB }

// Open connects with the mms account over TCP to the local MariaDB.
func Open(ctx context.Context, addr, password string) (*Store, error) {
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr, cfg.DBName = User, password, "tcp", addr, Database
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	cfg.Params = map[string]string{"time_zone": "'+00:00'"}
	cfg.Collation = "utf8mb4_unicode_ci"
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetConnMaxIdleTime(5 * time.Minute)
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(pctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("mms database: %w", err)
	}
	return &Store{db: db}, nil
}

// New wraps an open handle (tests).
func New(db *sql.DB) *Store { return &Store{db: db} }

// Close closes the pool.
func (s *Store) Close() error { return s.db.Close() }

// Migrate creates or upgrades the tables. A MariaDB named lock keeps
// easyims-api and easyims-mm1 from migrating at the same time.
func (s *Store) Migrate(ctx context.Context) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var got sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK('easyims_mms_migrate', 30)`).Scan(&got); err != nil || got.Int64 != 1 {
		return fmt.Errorf("mms migration lock: %v", err)
	}
	defer conn.ExecContext(context.Background(), `SELECT RELEASE_LOCK('easyims_mms_migrate')`) //nolint:errcheck
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return err
	}
	p, err := goose.NewProvider(goose.DialectMySQL, s.db, sub, goose.WithTableName("goose_db_version"))
	if err != nil {
		return err
	}
	_, err = p.Up(ctx)
	return err
}

// HashToken is how a token is stored and looked up.
func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

var tokenEnc = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// NewToken returns a random token for an MMSC URL: 26 characters of
// lower-case base32 (130 bits).
func NewToken() (string, error) {
	b := make([]byte, 17)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return tokenEnc.EncodeToString(b)[:26], nil
}

// ValidToken says whether s could be a token (it is looked up only then).
func ValidToken(s string) bool {
	if len(s) != 26 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}

// Subscriber is an HSS subscriber with an MSISDN (digits, no "+").
type Subscriber struct {
	MSISDN string
	IMSI   string
}

// Sync makes the phone list the given subscribers: new numbers are added,
// numbers no longer in the HSS are removed with their token and address,
// and IMSIs follow the HSS.
func (s *Store) Sync(ctx context.Context, subs []Subscriber) (added, removed int, err error) {
	want := map[string]string{}
	for _, x := range subs {
		if m := Digits(x.MSISDN); m != "" {
			want[m] = x.IMSI
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT msisdn, imsi FROM phones`)
	if err != nil {
		return 0, 0, err
	}
	have := map[string]string{}
	for rows.Next() {
		var m, i string
		if err := rows.Scan(&m, &i); err != nil {
			rows.Close()
			return 0, 0, err
		}
		have[m] = i
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	for m, imsi := range want {
		old, ok := have[m]
		switch {
		case !ok:
			if _, err := s.db.ExecContext(ctx, `INSERT IGNORE INTO phones (msisdn, imsi) VALUES (?, ?)`, m, imsi); err != nil {
				return added, removed, err
			}
			added++
		case old != imsi:
			if _, err := s.db.ExecContext(ctx, `UPDATE phones SET imsi = ? WHERE msisdn = ?`, imsi, m); err != nil {
				return added, removed, err
			}
		}
	}
	for m := range have {
		if _, ok := want[m]; !ok {
			if _, err := s.db.ExecContext(ctx, `DELETE FROM phones WHERE msisdn = ?`, m); err != nil {
				return added, removed, err
			}
			removed++
		}
	}
	return added, removed, nil
}

const cols = `msisdn, imsi, token_hash IS NOT NULL, COALESCE(token_hint,''), token_set_at, COALESCE(token_set_by,''),
	COALESCE(static_ip,''), last_seen_at, COALESCE(last_seen_ip,''), COALESCE(last_seen_agent,''), sent, refused`

func scan(row interface{ Scan(...any) error }) (MMSPhone, error) {
	var p MMSPhone
	var set, seen sql.NullTime
	if err := row.Scan(&p.MSISDN, &p.IMSI, &p.HasToken, &p.TokenHint, &set, &p.TokenSetBy, &p.StaticIP, &seen, &p.LastSeenIP, &p.LastAgent,
		&p.Sent, &p.Refused); err != nil {
		return p, err
	}
	if set.Valid {
		t := set.Time
		p.TokenSetAt = &t
	}
	if seen.Valid {
		t := seen.Time
		p.LastSeenAt = &t
	}
	return p, nil
}

// List returns every phone, by number.
func (s *Store) List(ctx context.Context) ([]MMSPhone, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM phones ORDER BY msisdn`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MMSPhone{}
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Get returns one phone by MSISDN.
func (s *Store) Get(ctx context.Context, msisdn string) (MMSPhone, error) {
	p, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM phones WHERE msisdn = ?`, Digits(msisdn)))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// SetToken gives a subscriber a new token and returns it; the old one
// stops working at once.
func (s *Store) SetToken(ctx context.Context, msisdn, actor string) (string, error) {
	tok, err := NewToken()
	if err != nil {
		return "", err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE phones SET token_hash = ?, token_hint = ?, token_set_at = UTC_TIMESTAMP(6), token_set_by = ?,
		updated_at = UTC_TIMESTAMP(6) WHERE msisdn = ?`, HashToken(tok), tok[:4], clip(actor, 64), Digits(msisdn))
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", ErrNotFound
	}
	return tok, nil
}

// ClearToken removes a subscriber's token.
func (s *Store) ClearToken(ctx context.Context, msisdn string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE phones SET token_hash = NULL, token_hint = NULL, token_set_at = NULL, token_set_by = NULL,
		updated_at = UTC_TIMESTAMP(6) WHERE msisdn = ?`, Digits(msisdn))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetStaticIP sets (or, with "", clears) a subscriber's static UE address.
func (s *Store) SetStaticIP(ctx context.Context, msisdn, ip string) error {
	var v any
	if ip = strings.TrimSpace(ip); ip != "" {
		a, err := netip.ParseAddr(ip)
		if err != nil {
			return fmt.Errorf("%q is not an IP address", ip)
		}
		v = a.Unmap().String()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE phones SET static_ip = ?, updated_at = UTC_TIMESTAMP(6) WHERE msisdn = ?`, v, Digits(msisdn))
	var me *mysql.MySQLError
	if errors.As(err, &me) && me.Number == 1062 {
		return ErrInUse
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Same value again counts as no rows changed: check it exists.
		if _, err := s.Get(ctx, msisdn); err != nil {
			return err
		}
	}
	return nil
}

// ByToken finds the MSISDN a token belongs to.
func (s *Store) ByToken(ctx context.Context, token string) (string, error) {
	if !ValidToken(token) {
		return "", ErrNotFound
	}
	return s.one(ctx, `SELECT msisdn FROM phones WHERE token_hash = ?`, HashToken(token))
}

// ByIP finds the MSISDN with this static UE address.
func (s *Store) ByIP(ctx context.Context, ip netip.Addr) (string, error) {
	return s.one(ctx, `SELECT msisdn FROM phones WHERE static_ip = ?`, ip.Unmap().String())
}

// IsLocal says whether a number (international digits) is a subscriber.
func (s *Store) IsLocal(ctx context.Context, msisdn string) (bool, error) {
	_, err := s.one(ctx, `SELECT msisdn FROM phones WHERE msisdn = ?`, Digits(msisdn))
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) one(ctx context.Context, q string, args ...any) (string, error) {
	var m string
	err := s.db.QueryRowContext(ctx, q, args...).Scan(&m)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return m, err
}

// Seen records a request from a subscriber's phone: where from, which
// client, and whether its message was accepted or refused.
func (s *Store) Seen(ctx context.Context, msisdn, ip, agent string, sent, refused bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE phones SET last_seen_at = UTC_TIMESTAMP(6), last_seen_ip = ?, last_seen_agent = ?,
		sent = sent + ?, refused = refused + ? WHERE msisdn = ?`, clip(ip, 45), clip(agent, 255), b2i(sent), b2i(refused), Digits(msisdn))
	return err
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// Digits keeps the digits of a number ("+1 555-123" → "1555123").
func Digits(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
	}
	return b.String()
}
