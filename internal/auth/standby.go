package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// StandbyCheck verifies an administrator's credentials on an HA standby,
// whose MariaDB is a read-only replica of the active node's: the users,
// roles and the second-factor policy are read from it, nothing is written.
// It keeps Login's rules: one rate limit per source address and one per
// user name, a lockout after LockoutAfter failures (password or one-time
// code) for LockoutFor, a constant-time password check (an unknown user
// costs the same as a known one) and one generic error for a bad user name,
// password or one-time code. What Login writes to the users table lives in
// memory here: the failure count, the lockout, and each user's last used
// one-time code step (a code is refused when used again within its window).
// A lockout set on the active node (replicated) counts too.
type StandbyCheck struct {
	s     *Service // rate limits and configuration
	store standbyStore
	now   func() time.Time
	// totpMatch is matchTOTPStep (tests pin the clock).
	totpMatch func(secret, code string, after int64) (int64, bool)
	// tokenAuth resolves an API token (tests replace it).
	tokenAuth func(ctx context.Context, tok, ip string) (*Principal, error)

	mu       sync.Mutex
	failed   map[uint64]int
	locked   map[uint64]time.Time
	lastStep map[uint64]int64
}

// Errors of the standby check besides Login's.
var (
	ErrStandbyPasskeyOnly = errors.New("this account signs in with a passkey, which the standby cannot check: run easyims-agent ha leave as root on this node, or add an authenticator app to the account")
	ErrStandbyNeeds2FA    = errors.New("two-factor sign-in is required and this account has no second factor: set one up on the active node first")
	ErrStandbyNotAllowed  = errors.New("this account or token may not do this (it needs the ha.write permission: the admin role)")
)

// standbyUser is what the check reads about a user.
type standbyUser struct {
	ID          uint64
	Hash        string
	Disabled    bool
	LockedUntil time.Time
	TOTPOn      bool
	TOTPLast    int64 // -1: none
	Passkeys    int
	Principal   *Principal
}

type standbyStore interface {
	// user is nil (no error) when there is no such user.
	user(ctx context.Context, username string) (*standbyUser, error)
	totpSecret(ctx context.Context, id uint64) (string, error)
	require2FA(ctx context.Context) bool
}

// StandbyCheck is the credential check of a standby node: s's database is
// the read-only replica.
func (s *Service) StandbyCheck() *StandbyCheck {
	return newStandbyCheck(s, dbStandbyStore{s})
}

func newStandbyCheck(s *Service, st standbyStore) *StandbyCheck {
	return &StandbyCheck{s: s, store: st, now: time.Now, totpMatch: matchTOTPStep,
		tokenAuth: func(ctx context.Context, tok, ip string) (*Principal, error) {
			return s.authenticateAPIToken(ctx, tok, ip, false)
		},
		failed: map[uint64]int{}, locked: map[uint64]time.Time{}, lastStep: map[uint64]int64{}}
}

// Verify checks username, password and (for an account with an
// authenticator app) the one-time code from ip, and that the account has
// perm. It returns the principal, or one of Login's errors.
func (c *StandbyCheck) Verify(ctx context.Context, username, password, code, ip string, perm Permission) (*Principal, error) {
	username = strings.TrimSpace(username)
	if !c.s.allow("ip:"+ip) || !c.s.allow("user:"+strings.ToLower(username)) {
		return nil, ErrRateLimited
	}
	u, err := c.store.user(ctx, username)
	if err != nil {
		return nil, err
	}
	if u == nil {
		_, _ = VerifyPassword(password, dummyHash)
		return nil, ErrInvalidCredentials
	}
	now := c.now()
	c.mu.Lock()
	until := c.locked[u.ID]
	c.mu.Unlock()
	if until.After(now) || u.LockedUntil.After(now) {
		return nil, ErrLocked
	}
	ok, err := VerifyPassword(password, u.Hash)
	if err != nil {
		return nil, err
	}
	if !ok {
		c.fail(u.ID)
		return nil, ErrInvalidCredentials
	}
	if u.Disabled {
		return nil, ErrDisabled
	}
	switch {
	case u.TOTPOn:
		if !c.s.allow(fmt.Sprintf("mfa:%d", u.ID)) {
			return nil, ErrRateLimited
		}
		secret, err := c.store.totpSecret(ctx, u.ID)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		after := u.TOTPLast
		if last, ok := c.lastStep[u.ID]; ok && last > after {
			after = last
		}
		step, ok := c.totpMatch(secret, code, after)
		if !ok {
			c.failLocked(u.ID)
			return nil, ErrInvalidCredentials
		}
		c.lastStep[u.ID] = step
		delete(c.failed, u.ID)
	case u.Passkeys > 0:
		return nil, ErrStandbyPasskeyOnly
	case c.store.require2FA(ctx):
		return nil, ErrStandbyNeeds2FA
	default:
		c.mu.Lock()
		delete(c.failed, u.ID)
		c.mu.Unlock()
	}
	if !u.Principal.Can(perm) {
		return nil, ErrStandbyNotAllowed
	}
	return u.Principal, nil
}

func (c *StandbyCheck) fail(id uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failLocked(id)
}

func (c *StandbyCheck) failLocked(id uint64) {
	c.failed[id]++
	if c.s.cfg.LockoutAfter > 0 && c.failed[id] >= c.s.cfg.LockoutAfter {
		c.locked[id] = c.now().Add(c.s.cfg.LockoutFor)
		delete(c.failed, id)
	}
}

// dbStandbyStore reads the replica.
type dbStandbyStore struct{ s *Service }

func (d dbStandbyStore) user(ctx context.Context, username string) (*standbyUser, error) {
	var (
		u           standbyUser
		lockedUntil sql.NullTime
		last        sql.NullInt64
	)
	err := d.s.db.QueryRowContext(ctx,
		`SELECT id, password_hash, disabled, locked_until, totp_enabled, totp_last_step
		   FROM users WHERE username = ? AND kind = 'user'`, username).
		Scan(&u.ID, &u.Hash, &u.Disabled, &lockedUntil, &u.TOTPOn, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if lockedUntil.Valid {
		u.LockedUntil = lockedUntil.Time
	}
	u.TOTPLast = -1
	if last.Valid {
		u.TOTPLast = last.Int64
	}
	_, hosts, err := d.s.factors(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	u.Passkeys = len(hosts)
	if u.Principal, err = d.s.loadPrincipal(ctx, u.ID); err != nil {
		return nil, err
	}
	u.Principal.Via = "standby"
	return &u, nil
}

func (d dbStandbyStore) totpSecret(ctx context.Context, id uint64) (string, error) {
	var enc []byte
	if err := d.s.db.QueryRowContext(ctx, `SELECT totp_secret_enc FROM users WHERE id = ?`, id).Scan(&enc); err != nil {
		return "", err
	}
	secret, err := d.s.box.Open(fmt.Sprintf("user:%d:totp", id), enc)
	if err != nil {
		return "", fmt.Errorf("decrypt totp secret: %w", err)
	}
	return string(secret), nil
}

func (d dbStandbyStore) require2FA(ctx context.Context) bool {
	return d.s.Policy(ctx).Require2FA
}

// VerifyToken checks an API token (a service account's, or a user's) used
// from ip against the replica, without recording its use, and that it
// carries perm: the API-driven Leave the pair and the standby node scope.
// Rate limited per source address, but only FAILED checks spend from the
// sign-in limiter: an address with no token left is refused before the token
// is looked at, a bad token spends one, and a good token never does, so the
// owner's steady polling is never throttled by its own successful calls.
func (c *StandbyCheck) VerifyToken(ctx context.Context, token, ip string, perm Permission) (*Principal, error) {
	key := "ip:" + ip
	if !c.s.limitLeft(key) {
		return nil, ErrRateLimited
	}
	p, err := c.tokenAuth(ctx, token, ip)
	if err != nil {
		if errors.Is(err, ErrUnauthenticated) {
			c.s.allow(key)
		}
		return nil, err
	}
	if !p.Can(perm) {
		return nil, ErrStandbyNotAllowed
	}
	return p, nil
}
