package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// Service accounts and single sign-on sessions for the owner (EasyManager;
// internal/owner). A service account is a user nobody signs in as: it has an
// unusable password and holds API tokens, which can be limited to source
// addresses.

// ErrRole is returned for a single sign-on role EasyIMS does not have.
var ErrRole = errors.New("unknown role")

// ServiceAccount is a service account.
type ServiceAccount struct {
	ID          uint64
	Name        string
	Description string
	Roles       []string
}

// NormalizeSources validates addresses and CIDRs and returns them as
// prefixes ("192.0.2.5" becomes "192.0.2.5/32").
func NormalizeSources(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p.Masked().String())
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("%q is no IP address or CIDR", s)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()).String())
	}
	return out, nil
}

// SourceAllowed reports whether ip is covered by cidrs (empty cidrs: any).
func SourceAllowed(cidrs []string, ip string) bool {
	if len(cidrs) == 0 {
		return true
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil && p.Contains(a) {
			return true
		}
	}
	return false
}

// ServiceAccounts lists the service accounts.
func (s *Service) ServiceAccounts(ctx context.Context) ([]ServiceAccount, error) {
	us, err := s.listUsers(ctx, `WHERE u.service = TRUE`)
	if err != nil {
		return nil, err
	}
	out := make([]ServiceAccount, 0, len(us))
	for _, u := range us {
		out = append(out, ServiceAccount{ID: u.ID, Name: u.Username, Description: u.DisplayName, Roles: u.Roles})
	}
	return out, nil
}

// CreateServiceAccount makes a service account with roles. Nobody can sign
// in as it: its password is random and never kept.
func (s *Service) CreateServiceAccount(ctx context.Context, name, description string, roles []string) (uint64, error) {
	if !usernameRe.MatchString(name) {
		return 0, errors.New("invalid service account name")
	}
	pw := make([]byte, 32)
	if _, err := rand.Read(pw); err != nil {
		return 0, err
	}
	hash, err := HashPassword(hex.EncodeToString(pw))
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `INSERT INTO users (username, display_name, password_hash, service) VALUES (?,?,?,TRUE)`,
		name, strings.TrimSpace(description), hash)
	if err != nil {
		if isDup(err) {
			return 0, ErrConflict
		}
		return 0, err
	}
	id64, _ := res.LastInsertId()
	if err := setRolesTx(ctx, tx, uint64(id64), roles); err != nil {
		return 0, err
	}
	return uint64(id64), tx.Commit()
}

// SetServiceAccountDescription changes a service account's description.
func (s *Service) SetServiceAccountDescription(ctx context.Context, id uint64, d string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET display_name = ? WHERE id = ? AND service = TRUE`, strings.TrimSpace(d), id)
	return err
}

// DeleteServiceAccount deletes a service account with its tokens and sessions.
func (s *Service) DeleteServiceAccount(ctx context.Context, id uint64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM users WHERE id = ? AND service = TRUE`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// IsService reports whether the user is a service account.
func (s *Service) IsService(ctx context.Context, id uint64) (bool, error) {
	var b bool
	err := s.db.QueryRowContext(ctx, `SELECT service FROM users WHERE id = ?`, id).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return b, err
}

// IsServiceToken reports whether the token belongs to a service account.
func (s *Service) IsServiceToken(ctx context.Context, tokenID uint64) (bool, error) {
	var b bool
	err := s.db.QueryRowContext(ctx, `SELECT u.service FROM api_tokens t JOIN users u ON u.id = t.user_id WHERE t.id = ?`, tokenID).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return b, err
}

// SetTokenSources replaces a token's allowed sources (empty: anywhere).
func (s *Service) SetTokenSources(ctx context.Context, tokenID uint64, sources []string) error {
	var v any
	if len(sources) > 0 {
		n, err := NormalizeSources(sources)
		if err != nil {
			return err
		}
		v = `["` + strings.Join(n, `","`) + `"]`
	}
	_, err := s.db.ExecContext(ctx, `UPDATE api_tokens SET allowed_sources = ? WHERE id = ?`, v, tokenID)
	return err
}

// SetTokenExpiry sets when a token stops working.
func (s *Service) SetTokenExpiry(ctx context.Context, tokenID uint64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE api_tokens SET expires_at = ? WHERE id = ?`, at.UTC(), tokenID)
	return err
}

// SSORoles are the roles a single sign-on ticket may name (the built-in
// ones, admin at most).
var SSORoles = []string{"admin", "operator", "viewer"}

// CreateOwnerSession opens a session for the owner's single sign-on: it
// belongs to the owner's service account (ownerID) but acts as user with
// role.
func (s *Service) CreateOwnerSession(ctx context.Context, ownerID uint64, user, display, role, ip, ua string) (*LoginResult, error) {
	var ok bool
	for _, r := range SSORoles {
		ok = ok || r == role
	}
	if !ok {
		return nil, fmt.Errorf("%w %q (admin, operator or viewer)", ErrRole, role)
	}
	tok, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	csrf := make([]byte, 32)
	if _, err := rand.Read(csrf); err != nil {
		return nil, err
	}
	csrfHex := hex.EncodeToString(csrf)
	exp := time.Now().UTC().Add(s.cfg.SessionTTL)
	if len(ua) > 255 {
		ua = ua[:255]
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id_hash, user_id, csrf_token, mfa_ok, ip, user_agent, expires_at, via_owner, owner_user, owner_display, owner_role)
		 VALUES (?,?,?,TRUE,?,?,?,TRUE,?,?,?)`,
		hashToken(tok), ownerID, csrfHex, ip, ua, exp, user, display, role); err != nil {
		return nil, err
	}
	p, err := s.loadPrincipal(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	s.applyOwnerSession(ctx, p, user, display, role)
	p.Via = "session"
	p.SessionHash = hashToken(tok)
	p.CSRFToken = csrfHex
	return &LoginResult{SessionToken: tok, Principal: p, ExpiresAt: exp}, nil
}

// applyOwnerSession makes p the person behind a via-owner session, holding
// the permissions of the ticket's role (not the service account's).
func (s *Service) applyOwnerSession(ctx context.Context, p *Principal, user, display, role string) {
	p.ViaOwner, p.OwnerUser = true, user
	p.Username, p.DisplayName = user, display
	p.Roles = []string{role}
	p.Permissions = map[Permission]bool{}
	rows, err := s.db.QueryContext(ctx,
		`SELECT rp.permission FROM roles r JOIN role_permissions rp ON rp.role_id = r.id WHERE r.name = ?`, role)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var perm string
		if rows.Scan(&perm) == nil {
			p.Permissions[Permission(perm)] = true
		}
	}
}

// SSOTicket is a pending single sign-on ticket.
type SSOTicket struct {
	Username, Display, Role, ReturnTo string
}

// MakeSSOTicket stores a ticket valid for ttl and returns its secret.
func (s *Service) MakeSSOTicket(ctx context.Context, t SSOTicket, ttl time.Duration) (string, error) {
	tok, err := randomToken(32)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	_, _ = s.db.ExecContext(ctx, `DELETE FROM owner_sso_tickets WHERE expires_at < ?`, now)
	_, err = s.db.ExecContext(ctx, `INSERT INTO owner_sso_tickets (ticket_hash, username, display_name, role, return_to, expires_at) VALUES (?,?,?,?,?,?)`,
		hashToken(tok), t.Username, t.Display, t.Role, t.ReturnTo, now.Add(ttl))
	return tok, err
}

// SpendSSOTicket uses a ticket once: it returns ErrUnauthenticated for an
// unknown, spent or expired one.
func (s *Service) SpendSSOTicket(ctx context.Context, tok string) (*SSOTicket, error) {
	h := hashToken(tok)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var t SSOTicket
	var exp time.Time
	err = tx.QueryRowContext(ctx, `SELECT username, display_name, role, return_to, expires_at FROM owner_sso_tickets WHERE ticket_hash = ? FOR UPDATE`, h).
		Scan(&t.Username, &t.Display, &t.Role, &t.ReturnTo, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM owner_sso_tickets WHERE ticket_hash = ?`, h); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if time.Now().UTC().After(exp) {
		return nil, ErrUnauthenticated
	}
	return &t, nil
}
