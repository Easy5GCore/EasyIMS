// Package store keeps the MMTel supplementary-service documents in the
// "mmtel" MariaDB database. easyims-mmtel (Ut and the TAS decisions) and
// easyims-api (the GUI) share it; writes are optimistic on the version
// column, so a phone's Ut change and a GUI edit cannot overwrite each
// other unseen.
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Sources of a change.
const (
	SourceUt        = "ut"
	SourceGUI       = "gui"
	SourceProvision = "provision"
	SourceRollback  = "rollback"
	// SourceCode is a feature code the subscriber dialled (*72 …).
	SourceCode = "code"
	// SourceRestore is a subscriber backup being restored.
	SourceRestore = "restore"
)

// Names of the database and its account.
const (
	Database = "mmtel"
	User     = "mmtel"
)

// ErrConflict means the record changed since it was read.
var ErrConflict = errors.New("the services were changed by someone else; reload and try again")

// ErrNotFound means there is no record.
var ErrNotFound = errors.New("no supplementary-service data for this subscriber")

// Record is one subscriber's service data.
type Record struct {
	IMSI      string
	MSISDN    string
	Doc       []byte
	ETag      string // unquoted
	Version   int
	DND       bool
	UpdatedAt time.Time
	UpdatedBy string
	HasUtPass bool
	UtRealm   string
	ha1       string
	LastUtAt  *time.Time
	LastUtIP  string
	LastUtUA  string
}

// HA1 is the Digest HA1 for Ut ("" when none is set).
func (r Record) HA1() string { return r.ha1 }

// Version is one history entry.
type Version struct {
	ID        int64
	Version   int
	Doc       []byte
	DND       bool
	Source    string
	Actor     string
	Summary   string
	CreatedAt time.Time
}

// Store is the database handle.
type Store struct{ db *sql.DB }

// Open connects with the mmtel account over TCP to the local MariaDB.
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
		return nil, fmt.Errorf("mmtel database: %w", err)
	}
	return &Store{db: db}, nil
}

// New wraps an open handle (tests).
func New(db *sql.DB) *Store { return &Store{db: db} }

// Close closes the pool.
func (s *Store) Close() error { return s.db.Close() }

// Ping checks the connection.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// Migrate creates or upgrades the tables. A MariaDB named lock keeps
// easyims-api and easyims-mmtel from migrating at the same time.
func (s *Store) Migrate(ctx context.Context) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var got sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK('easyims_mmtel_migrate', 30)`).Scan(&got); err != nil || got.Int64 != 1 {
		return fmt.Errorf("mmtel migration lock: %v", err)
	}
	defer conn.ExecContext(context.Background(), `SELECT RELEASE_LOCK('easyims_mmtel_migrate')`) //nolint:errcheck
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return err
	}
	p, err := goose.NewProvider(goose.DialectMySQL, s.db, sub)
	if err != nil {
		return err
	}
	_, err = p.Up(ctx)
	return err
}

// ETag is the entity tag of a document: a short hash of its bytes.
func ETag(doc []byte) string {
	h := sha256.Sum256(doc)
	return hex.EncodeToString(h[:8])
}

const cols = `imsi, msisdn, doc, etag, version, dnd, COALESCE(ut_ha1,''), COALESCE(ut_realm,''), updated_at, updated_by, last_ut_at, COALESCE(last_ut_ip,''), COALESCE(last_ut_agent,'')`

func scan(row interface{ Scan(...any) error }) (Record, error) {
	var r Record
	var doc string
	var last sql.NullTime
	if err := row.Scan(&r.IMSI, &r.MSISDN, &doc, &r.ETag, &r.Version, &r.DND, &r.ha1, &r.UtRealm, &r.UpdatedAt, &r.UpdatedBy, &last, &r.LastUtIP, &r.LastUtUA); err != nil {
		return r, err
	}
	r.Doc = []byte(doc)
	r.HasUtPass = r.ha1 != ""
	if last.Valid {
		t := last.Time
		r.LastUtAt = &t
	}
	return r, nil
}

// Get loads a record by IMSI.
func (s *Store) Get(ctx context.Context, imsi string) (Record, error) {
	r, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM services WHERE imsi = ?`, imsi))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

var imsiRe = regexp.MustCompile(`^[0-9]{15}$`)

// Key extracts the lookup key of an identity: the user part of a SIP URI
// or the number of a tel URI, without '+' and visual separators. An IMSI
// (15 digits) and an MSISDN are told apart by the caller.
func Key(identity string) string {
	u := strings.TrimSpace(strings.Trim(strings.TrimSpace(identity), "<>"))
	low := strings.ToLower(u)
	switch {
	case strings.HasPrefix(low, "tel:"):
		u = u[4:]
	case strings.HasPrefix(low, "sip:"), strings.HasPrefix(low, "sips:"):
		u = u[strings.IndexByte(u, ':')+1:]
		if at := strings.IndexByte(u, '@'); at >= 0 {
			u = u[:at]
		}
	}
	if i := strings.IndexAny(u, ";?"); i >= 0 {
		u = u[:i]
	}
	u = strings.NewReplacer("+", "", "-", "", ".", "", "(", "", ")", "", " ", "", "%2B", "", "%2b", "").Replace(u)
	return u
}

// Find resolves an identity (IMPU, tel URI, number or IMSI) to a record.
func (s *Store) Find(ctx context.Context, identity string) (Record, error) {
	k := Key(identity)
	if k == "" {
		return Record{}, ErrNotFound
	}
	if imsiRe.MatchString(k) {
		if r, err := s.Get(ctx, k); err == nil || !errors.Is(err, ErrNotFound) {
			return r, err
		}
	}
	r, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM services WHERE msisdn = ? ORDER BY imsi LIMIT 1`, k))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// Change is a write: the new document (and DND flag) with who made it.
type Change struct {
	IMSI, MSISDN string
	Doc          []byte
	DND          bool
	// Expect is the version the change was based on; 0 creates.
	Expect  int
	Source  string
	Actor   string
	Summary string
}

// Put writes a change and records it in the history. It returns the new
// record.
func (s *Store) Put(ctx context.Context, c Change) (Record, error) {
	if !imsiRe.MatchString(c.IMSI) {
		return Record{}, fmt.Errorf("bad IMSI")
	}
	etag := ETag(c.Doc)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Record{}, err
	}
	defer tx.Rollback() //nolint:errcheck
	var version int
	if c.Expect == 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO services (imsi, msisdn, doc, etag, version, dnd, updated_at, updated_by) VALUES (?, ?, ?, ?, 1, ?, CURRENT_TIMESTAMP(6), ?)`,
			c.IMSI, c.MSISDN, string(c.Doc), etag, c.DND, actorOf(c))
		var me *mysql.MySQLError
		if errors.As(err, &me) && me.Number == 1062 {
			return Record{}, ErrConflict
		}
		version = 1
	} else {
		var res sql.Result
		res, err = tx.ExecContext(ctx, `UPDATE services SET msisdn = IF(? = '', msisdn, ?), doc = ?, etag = ?, version = version + 1, dnd = ?, updated_at = CURRENT_TIMESTAMP(6), updated_by = ?
			WHERE imsi = ? AND version = ?`, c.MSISDN, c.MSISDN, string(c.Doc), etag, c.DND, actorOf(c), c.IMSI, c.Expect)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				return Record{}, ErrConflict
			}
		}
		version = c.Expect + 1
	}
	if err != nil {
		return Record{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO services_history (imsi, version, doc, dnd, source, actor, summary) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.IMSI, version, string(c.Doc), c.DND, c.Source, trunc(c.Actor, 64), trunc(c.Summary, 512)); err != nil {
		return Record{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM services_history WHERE imsi = ? AND id < COALESCE((SELECT id FROM (SELECT id FROM services_history WHERE imsi = ? ORDER BY id DESC LIMIT 1 OFFSET 49) x), 0)`,
		c.IMSI, c.IMSI); err != nil {
		return Record{}, err
	}
	if err := tx.Commit(); err != nil {
		return Record{}, err
	}
	return s.Get(ctx, c.IMSI)
}

func actorOf(c Change) string {
	if c.Actor == "" {
		return c.Source
	}
	return trunc(c.Source+":"+c.Actor, 64)
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// SetMSISDN keeps the lookup number in step with the HSS.
func (s *Store) SetMSISDN(ctx context.Context, imsi, msisdn string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE services SET msisdn = ? WHERE imsi = ?`, msisdn, imsi); err != nil {
		return err
	}
	// The mailbox follows the number (ADR-0033); its messages are moved by
	// the caller.
	_, err := s.db.ExecContext(ctx, `UPDATE voicemail_boxes SET msisdn = ? WHERE imsi = ? AND ? <> ''`, msisdn, imsi, msisdn)
	return err
}

// SetUtPassword stores (or with ha1 "" clears) the Ut Digest HA1.
func (s *Store) SetUtPassword(ctx context.Context, imsi, ha1, realm string) error {
	var v, rv any
	if ha1 != "" {
		v, rv = ha1, realm
	}
	res, err := s.db.ExecContext(ctx, `UPDATE services SET ut_ha1 = ?, ut_realm = ? WHERE imsi = ?`, v, rv, imsi)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.Get(ctx, imsi); errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
	}
	return nil
}

// TouchUt records the last Ut access.
func (s *Store) TouchUt(ctx context.Context, imsi, ip, agent string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE services SET last_ut_at = CURRENT_TIMESTAMP(6), last_ut_ip = ?, last_ut_agent = ? WHERE imsi = ?`, trunc(ip, 45), trunc(agent, 255), imsi)
	return err
}

// Delete removes a subscriber's data and history.
func (s *Store) Delete(ctx context.Context, imsi string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM services_history WHERE imsi = ?`, imsi); err != nil {
		return err
	}
	if err := s.DeleteMailbox(ctx, imsi); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM services WHERE imsi = ?`, imsi)
	return err
}

// History lists versions, newest first.
func (s *Store) History(ctx context.Context, imsi string, limit int) ([]Version, error) {
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, version, doc, dnd, source, actor, summary, created_at FROM services_history WHERE imsi = ? ORDER BY id DESC LIMIT ?`, imsi, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Version{}
	for rows.Next() {
		var v Version
		var doc string
		if err := rows.Scan(&v.ID, &v.Version, &doc, &v.DND, &v.Source, &v.Actor, &v.Summary, &v.CreatedAt); err != nil {
			return nil, err
		}
		v.Doc = []byte(doc)
		out = append(out, v)
	}
	return out, rows.Err()
}

// All streams every record (for the reconcile and the statistics).
func (s *Store) All(ctx context.Context, fn func(Record) error) error {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM services ORDER BY imsi`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return err
		}
		if err := fn(r); err != nil {
			return err
		}
	}
	return rows.Err()
}
