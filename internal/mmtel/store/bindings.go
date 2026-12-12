package store

import (
	"context"
	"crypto/md5" //nolint:gosec // RFC 7616 MD5 is what phones implement
	"encoding/hex"
	"encoding/json"
	"time"
)

// HA1For returns the Digest HA1 stored for a username ("" if none). The
// column holds a JSON object of username to HA1, one entry per form a
// phone may use as its Ut username (IMSI, MSISDN, +MSISDN, IMPI).
func (r Record) HA1For(user string) string {
	if r.ha1 == "" {
		return ""
	}
	var m map[string]string
	if json.Unmarshal([]byte(r.ha1), &m) != nil {
		return ""
	}
	return m[user]
}

// WithHA1 returns a copy of the record holding the stored value (tests
// and in-memory backends).
func (r Record) WithHA1(v string) Record {
	r.ha1 = v
	r.HasUtPass = v != ""
	return r
}

// HA1Set builds the stored value for a password and the usernames it is
// valid for: MD5(username:realm:password) per username (RFC 7616 MD5).
func HA1Set(realm, password string, users ...string) string {
	m := map[string]string{}
	for _, u := range users {
		if u == "" {
			continue
		}
		h := md5.Sum([]byte(u + ":" + realm + ":" + password)) //nolint:gosec
		m[u] = hex.EncodeToString(h[:])
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// Binding is one registered address of a public identity.
type Binding struct {
	Addr, IMPU, IMSI string
	Expires          time.Time
}

// PutBinding records (expires > 0) or removes (expires <= 0) the address
// an identity registered from.
func (s *Store) PutBinding(ctx context.Context, addr, impu, imsi string, expires time.Duration) error {
	if expires <= 0 {
		_, err := s.db.ExecContext(ctx, `DELETE FROM ut_bindings WHERE addr = ? AND impu = ?`, addr, trunc(impu, 255))
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO ut_bindings (addr, impu, imsi, expires_at) VALUES (?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE imsi = VALUES(imsi), expires_at = VALUES(expires_at), updated_at = CURRENT_TIMESTAMP(6)`,
		addr, trunc(impu, 255), imsi, time.Now().UTC().Add(expires))
	return err
}

func (s *Store) bindings(ctx context.Context, where string, arg any) ([]Binding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT addr, impu, imsi, expires_at FROM ut_bindings WHERE `+where+` = ? AND expires_at > ? ORDER BY addr, impu`, arg, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Binding
	for rows.Next() {
		var b Binding
		if err := rows.Scan(&b.Addr, &b.IMPU, &b.IMSI, &b.Expires); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Bindings returns the live identities registered from an address.
func (s *Store) Bindings(ctx context.Context, addr string) ([]Binding, error) {
	return s.bindings(ctx, "addr", addr)
}

// SubscriberBindings returns a subscriber's live registered addresses.
func (s *Store) SubscriberBindings(ctx context.Context, imsi string) ([]Binding, error) {
	return s.bindings(ctx, "imsi", imsi)
}

// SweepBindings deletes expired bindings and returns how many are live.
func (s *Store) SweepBindings(ctx context.Context) (int, error) {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ut_bindings WHERE expires_at <= ?`, time.Now().UTC()); err != nil {
		return 0, err
	}
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ut_bindings`).Scan(&n)
	return n, err
}

// Count returns how many subscribers have a document.
func (s *Store) Count(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM services`).Scan(&n)
	return n, err
}
