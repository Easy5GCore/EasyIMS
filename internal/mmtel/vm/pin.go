// Package vm is easyims-mmtel's side of voicemail (ADR-0033): mailbox PINs,
// the message-waiting indication (SIP NOTIFY for message-summary
// subscriptions, and the SMS special message indication), the mailbox
// lookups the voicemail Asterisk makes over HTTP (res_config_curl realtime)
// and the hooks its dialplan and app_voicemail call.
package vm

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// argon2id parameters for PINs: a PIN is short, so a slow hash keeps a
// leaked database from giving PINs away at once (OWASP's minimum set).
const (
	pinTime    = 2
	pinMemory  = 19 * 1024
	pinThreads = 1
	pinKeyLen  = 32
)

// HashPIN returns an encoded argon2id hash (PHC string format).
func HashPIN(pin string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pin), salt, pinTime, pinMemory, pinThreads, pinKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, pinMemory, pinTime, pinThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPIN checks a PIN against an encoded hash.
func VerifyPIN(pin, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("not an argon2id hash")
	}
	var v int
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[2], "v=%d", &v); err != nil || v != argon2.Version {
		return false, errors.New("unsupported argon2 version")
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m == 0 || t == 0 || p == 0 || m > 1<<20 {
		return false, errors.New("bad argon2 parameters")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, err
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, errors.New("bad hash")
	}
	got := argon2.IDKey([]byte(pin), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// CheckPIN says why a PIN is not acceptable ("" when it is): digits only,
// min to max of them, not all the same digit and not a simple run.
func CheckPIN(pin string, minLen, maxLen int) string {
	if len(pin) < minLen || len(pin) > maxLen {
		return fmt.Sprintf("a PIN has %d to %d digits", minLen, maxLen)
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			return "a PIN has digits only"
		}
	}
	same, up, down := true, true, true
	for i := 1; i < len(pin); i++ {
		same = same && pin[i] == pin[0]
		up = up && pin[i] == pin[i-1]+1
		down = down && pin[i] == pin[i-1]-1
	}
	if same || up || down {
		return "the PIN is too easy to guess (one digit repeated, or a run such as 1234)"
	}
	return ""
}

// RandomPIN makes a PIN of n digits that CheckPIN accepts.
func RandomPIN(n int) (string, error) {
	for {
		b := make([]byte, n)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		for i := range b {
			// 250 is a multiple of 10: no bias from the modulo.
			for b[i] >= 250 {
				if _, err := rand.Read(b[i : i+1]); err != nil {
					return "", err
				}
			}
			b[i] = '0' + b[i]%10
		}
		if CheckPIN(string(b), n, n) == "" {
			return string(b), nil
		}
	}
}
