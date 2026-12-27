package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pquerna/otp/hotp"

	"github.com/paulmataruso/easyims/internal/appconfig"
)

// fakeStandby is the replica's users table.
type fakeStandby struct {
	users map[string]*standbyUser
	twoFA bool
}

func (f *fakeStandby) user(_ context.Context, name string) (*standbyUser, error) {
	if u, ok := f.users[name]; ok {
		c := *u
		return &c, nil
	}
	return nil, nil
}
func (f *fakeStandby) totpSecret(context.Context, uint64) (string, error) { return testSecret, nil }
func (f *fakeStandby) require2FA(context.Context) bool                    { return f.twoFA }

var standbyHash, _ = HashPassword("correct horse battery")

func standbyRig(t *testing.T, cfg appconfig.Auth) (*StandbyCheck, *fakeStandby) {
	t.Helper()
	admin := &Principal{UserID: 1, Username: "admin", Permissions: map[Permission]bool{PermHAWrite: true}}
	viewer := &Principal{UserID: 4, Username: "viewer", Permissions: map[Permission]bool{PermHARead: true}}
	f := &fakeStandby{users: map[string]*standbyUser{
		"admin":    {ID: 1, Hash: standbyHash, TOTPLast: -1, Principal: admin},
		"totp":     {ID: 2, Hash: standbyHash, TOTPOn: true, TOTPLast: -1, Principal: &Principal{UserID: 2, Permissions: admin.Permissions}},
		"disabled": {ID: 3, Hash: standbyHash, Disabled: true, TOTPLast: -1, Principal: admin},
		"viewer":   {ID: 4, Hash: standbyHash, TOTPLast: -1, Principal: viewer},
		"passkey":  {ID: 5, Hash: standbyHash, Passkeys: 1, TOTPLast: -1, Principal: admin},
	}}
	if cfg.LoginRatePerMin == 0 {
		cfg.LoginRatePerMin = 1000
	}
	return newStandbyCheck(NewService(nil, nil, cfg), f), f
}

func code(t *testing.T, step int64) string {
	t.Helper()
	c, err := hotp.GenerateCodeCustom(testSecret, uint64(step), totpOpts)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestStandbyCheck(t *testing.T) {
	c, f := standbyRig(t, appconfig.Auth{})
	ctx := context.Background()
	p, err := c.Verify(ctx, " admin ", "correct horse battery", "", "192.0.2.50", PermHAWrite)
	if err != nil || p.UserID != 1 {
		t.Fatalf("admin: %+v %v", p, err)
	}
	// One generic error for a bad user name, password or one-time code.
	now := time.Now().Unix() / 30
	for name, tc := range map[string][3]string{
		"unknown user":   {"nobody", "correct horse battery", ""},
		"wrong password": {"admin", "wrong", ""},
		"wrong code":     {"totp", "correct horse battery", "000000"},
		"no code":        {"totp", "correct horse battery", ""},
	} {
		if _, err := c.Verify(ctx, tc[0], tc[1], tc[2], "192.0.2.50", PermHAWrite); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := c.Verify(ctx, "totp", "correct horse battery", code(t, now), "192.0.2.50", PermHAWrite); err != nil {
		t.Errorf("totp: %v", err)
	}
	for name, tc := range map[string]struct {
		user string
		want error
	}{
		"no ha.write":  {"viewer", ErrStandbyNotAllowed},
		"passkey only": {"passkey", ErrStandbyPasskeyOnly},
	} {
		if _, err := c.Verify(ctx, tc.user, "correct horse battery", "", "192.0.2.50", PermHAWrite); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	f.twoFA = true
	if _, err := c.Verify(ctx, "admin", "correct horse battery", "", "192.0.2.50", PermHAWrite); !errors.Is(err, ErrStandbyNeeds2FA) {
		t.Errorf("2FA required, no factor: %v", err)
	}
}

// A one-time code is refused when used again within its window (the
// replica cannot record it: the check keeps it in memory), and a code the
// active node recorded (replicated) is refused too.
func TestStandbyCheckRefusesAReplayedCode(t *testing.T) {
	c, f := standbyRig(t, appconfig.Auth{})
	ctx := context.Background()
	now := time.Now().Unix() / 30
	cd := code(t, now)
	if _, err := c.Verify(ctx, "totp", "correct horse battery", cd, "192.0.2.50", PermHAWrite); err != nil {
		t.Fatalf("first use: %v", err)
	}
	if _, err := c.Verify(ctx, "totp", "correct horse battery", cd, "192.0.2.51", PermHAWrite); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("replayed code: %v", err)
	}
	c2, _ := standbyRig(t, appconfig.Auth{})
	c2.store = f
	f.users["totp"].TOTPLast = now + 1
	if _, err := c2.Verify(ctx, "totp", "correct horse battery", code(t, now), "192.0.2.50", PermHAWrite); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("code the active node used: %v", err)
	}
}

// Failed passwords and codes lock the account after LockoutAfter tries for
// LockoutFor, also against the right password; a lockout the active node
// set (replicated) counts too.
func TestStandbyCheckLockout(t *testing.T) {
	c, f := standbyRig(t, appconfig.Auth{LockoutAfter: 3, LockoutFor: 15 * time.Minute})
	ctx := context.Background()
	t0 := time.Now()
	c.now = func() time.Time { return t0 }
	for i := 0; i < 2; i++ {
		if _, err := c.Verify(ctx, "totp", "wrong", "", "192.0.2.50", PermHAWrite); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if _, err := c.Verify(ctx, "totp", "correct horse battery", "000000", "192.0.2.51", PermHAWrite); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("third try (wrong code): %v", err)
	}
	now := time.Now().Unix() / 30
	if _, err := c.Verify(ctx, "totp", "correct horse battery", code(t, now), "192.0.2.52", PermHAWrite); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked account, right password and code: %v", err)
	}
	c.now = func() time.Time { return t0.Add(16 * time.Minute) }
	if _, err := c.Verify(ctx, "totp", "correct horse battery", code(t, now), "192.0.2.52", PermHAWrite); err != nil {
		t.Fatalf("after the lockout: %v", err)
	}
	f.users["admin"].LockedUntil = t0.Add(time.Hour)
	if _, err := c.Verify(ctx, "admin", "correct horse battery", "", "192.0.2.50", PermHAWrite); !errors.Is(err, ErrLocked) {
		t.Fatalf("replicated lockout: %v", err)
	}
}

// A disabled account is refused after the right password only (Login's
// rule); a wrong password gets the generic error and counts.
func TestStandbyCheckDisabledUser(t *testing.T) {
	c, _ := standbyRig(t, appconfig.Auth{LockoutAfter: 10, LockoutFor: time.Minute})
	ctx := context.Background()
	if _, err := c.Verify(ctx, "disabled", "correct horse battery", "", "192.0.2.50", PermHAWrite); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled: %v", err)
	}
	if _, err := c.Verify(ctx, "disabled", "wrong", "", "192.0.2.50", PermHAWrite); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("disabled, wrong password: %v", err)
	}
	if c.failed[3] != 1 {
		t.Errorf("the failure was not counted: %v", c.failed)
	}
}

// The rate limits are Login's: per source address and per user name.
func TestStandbyCheckRateLimit(t *testing.T) {
	c, _ := standbyRig(t, appconfig.Auth{LoginRatePerMin: 2})
	ctx := context.Background()
	for i, u := range []string{"admin", "viewer"} {
		if _, err := c.Verify(ctx, u, "wrong", "", "192.0.2.50", PermHAWrite); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if _, err := c.Verify(ctx, "passkey", "correct horse battery", "", "192.0.2.50", PermHAWrite); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("third try from one address: %v", err)
	}
	if _, err := c.Verify(ctx, "admin", "correct horse battery", "", "192.0.2.60", PermHAWrite); err != nil {
		t.Fatalf("another address: %v", err)
	}
	if _, err := c.Verify(ctx, "admin", "correct horse battery", "", "192.0.2.61", PermHAWrite); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("third try for one user: %v", err)
	}
}

// Only failed token checks spend from the sign-in limiter: the owner's
// steady polling is never throttled by its own successful calls, and bad
// tokens are still limited.
func TestStandbyVerifyTokenSpendsOnFailureOnly(t *testing.T) {
	c, _ := standbyRig(t, appconfig.Auth{LoginRatePerMin: 10})
	good := &Principal{UserID: 7, Username: "easymanager", Via: "token", Permissions: map[Permission]bool{PermSystemRead: true}}
	c.tokenAuth = func(_ context.Context, tok, _ string) (*Principal, error) {
		if tok == "good" {
			return good, nil
		}
		return nil, ErrUnauthenticated
	}
	ctx := context.Background()
	for i := 0; i < 100; i++ {
		if _, err := c.VerifyToken(ctx, "good", "192.0.2.50", PermSystemRead); err != nil {
			t.Fatalf("valid call %d: %v", i, err)
		}
	}
	// A valid token without the permission is no brute-force try either.
	for i := 0; i < 20; i++ {
		if _, err := c.VerifyToken(ctx, "good", "192.0.2.50", PermHAWrite); !errors.Is(err, ErrStandbyNotAllowed) {
			t.Fatalf("missing permission %d: %v", i, err)
		}
	}
	for i := 0; i < 10; i++ {
		if _, err := c.VerifyToken(ctx, "bad", "192.0.2.50", PermSystemRead); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("bad token %d: %v", i, err)
		}
	}
	if _, err := c.VerifyToken(ctx, "bad", "192.0.2.50", PermSystemRead); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("11th bad token: %v", err)
	}
	// The address is limited, a valid token included, until the window passes.
	if _, err := c.VerifyToken(ctx, "good", "192.0.2.50", PermSystemRead); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("valid token from a limited address: %v", err)
	}
	// Another address is untouched.
	if _, err := c.VerifyToken(ctx, "good", "192.0.2.51", PermSystemRead); err != nil {
		t.Fatalf("another address: %v", err)
	}
}
