package agent

import (
	"regexp"
	"strings"

	"github.com/paulmataruso/easyims/internal/logging"
)

// Log redaction: every log line leaves the agent through RedactLogLine
// (the per-unit journal, the central log stream, exports and shipping all
// read through it), so secrets are masked before they reach the API, the
// browser or a remote log server (docs/architecture/13-security.md §4).
//
// The rules follow what the wrapped components actually print:
//   - pyHSS (lib/S6a_crypt.py, lib/database.py) at DEBUG: "Input K:  …",
//     "Input OPc:  b'…'", "output rand: …", "Generated KASME: …",
//     "RAND is: …", and AuC rows as Python dicts
//     ({'ki': '…', 'opc': '…', 'pin1': …, 'adm1': …});
//   - Kamailio ims_auth (authorize.c): "nonce=… response=… cnonce=…",
//     "UE said: … and we expect … ha1 …", "authenticate(b64) is […]",
//     "Synchronization requested <AUTS>", and WWW-Authenticate's ck=/ik=;
//   - database URLs with credentials (mysql://user:pass@host/db), API
//     headers (Provisioning-Key, Authorization) and PEM private keys;
//   - as a safety net, any run of 32+ hex digits (K, OPc, CK, IK, RAND,
//     AUTN, KASME in hex dumps), except where it is a Call-ID.
//
// Matching is case-insensitive and RE2 (linear time).

// secretKeys are keys whose value is secret: subscriber key material,
// authentication vectors and SIM card secrets (the whole key, any case).
var secretKeys = setOf("k", "ki", "op", "opc", "ck", "ik", "ck_prime", "ik_prime", "res", "xres",
	"res_star", "xres_star", "hxres", "hxres_star", "sqn", "rand", "autn", "auts", "kasme", "kseaf",
	"kausf", "kamf", "kc", "sres", "ha1", "pin1", "pin2", "puk1", "puk2", "adm1", "kid", "psk", "des")

// credentialKeys are credentials; they also match after a prefix (db_password,
// redis.secret, X-Api-Key). Compared with "_" and "-" removed.
var credentialKeys = setOf("password", "passwd", "passphrase", "pwd", "secret", "token", "apikey",
	"privatekey", "accesskey", "clientsecret", "provisioningkey", "authkey")

func setOf(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

type redactRule struct {
	// trigger is a lower-case substring the line must contain for the rule
	// to run (regexps are expensive; most lines contain none of these).
	trigger []string
	re      *regexp.Regexp
	repl    string
}

var redactRules = []redactRule{
	// PEM private keys (possibly multi-line, possibly cut off).
	{[]string{"private key-----"}, regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`), logging.Redacted},
	// SIP digest parameters (Authorization, WWW-Authenticate, Authentication-Info).
	{[]string{"nonce", "response", "rspauth", "auts"}, regexp.MustCompile(`(?i)\b((?:nonce|nextnonce|cnonce|response|rspauth|auts)\s*=\s*)("(?:[^"\\]|\\.)*"|[^\s,;]+)`), "${1}" + logging.Redacted},
	// Kamailio ims_auth narrative lines.
	{[]string{"said", "expect", "ha1"}, regexp.MustCompile(`(?i)(\bUE said:?\s+|\bwe expect\s+|\bha1\s+)([^\s,()]+)`), "${1}" + logging.Redacted},
	{[]string{"authenticate(", "authorise is"}, regexp.MustCompile(`(?i)(\bauthenticate\((?:b64|hex)\) is \[|\bauthorise is \[\d*\] \[)([^\]]*)`), "${1}" + logging.Redacted},
	{[]string{"synchronization requested"}, regexp.MustCompile(`(?i)(synchronization requested\s*<)([^>]*)`), "${1}" + logging.Redacted},
	// "new auth-vector with ck [...]" and similar bracketed vector parts.
	{[]string{"ck [", "ik [", "res [", "rand [", "autn [", "ha1 [", "kasme ["},
		regexp.MustCompile(`(?i)(\b(?:ck|ik|x?res|rand|autn|ha1|kasme)\s+\[)([^\]]*)`), "${1}" + logging.Redacted},
	// Credentials in URLs: scheme://user:password@host.
	{[]string{"://"}, regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://[^/\s:@]*:)([^@\s/]+)(@)`), "${1}" + logging.Redacted + "${3}"},
	// Authorization: Bearer/Basic credentials.
	{[]string{"authorization"}, regexp.MustCompile(`(?i)\b(authorization\s*:\s*(?:bearer|basic)\s+)(\S+)`), "${1}" + logging.Redacted},
}

// callIDContext marks a hex run that is a Call-ID, which is kept so that
// the Call-ID quick filter works: after a Call-ID label, or in the Call-ID
// slot of the CSCFs' log prefix "{$mt $cs $rm $ci $cfg(route)}".
var callIDContext = regexp.MustCompile(`(?i)(?:(?:call-?id|callid|\$ci|\bci)\s*[=:]?\s*["'<\[]?|\{\d+ \d+ [A-Z]+ )$`)

// RedactLogLine removes secret material from a log line.
func RedactLogLine(s string) string {
	lower := strings.ToLower(s)
	for _, r := range redactRules {
		for _, t := range r.trigger {
			if strings.Contains(lower, t) {
				s = r.re.ReplaceAllString(s, r.repl)
				lower = strings.ToLower(s)
				break
			}
		}
	}
	return redactLongHex(redactKeyValues(s))
}

func isKeyChar(c byte) bool {
	return isWord(c) || c == '-' || c == '.'
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' }

// keyBefore returns the key that ends just before a separator at p,
// skipping blanks, a closing quote and a "KEY is:" form.
func keyBefore(s string, p int) string {
	i := p
	for i > 0 && isSpace(s[i-1]) {
		i--
	}
	if i > 0 && (s[i-1] == '\'' || s[i-1] == '"') {
		i--
	}
	j := i
	for j > 0 && isKeyChar(s[j-1]) {
		j--
	}
	key := s[j:i]
	if strings.EqualFold(key, "is") && j > 0 && isSpace(s[j-1]) {
		for j > 0 && isSpace(s[j-1]) {
			j--
		}
		k := j
		for k > 0 && isKeyChar(s[k-1]) {
			k--
		}
		key = s[k:j]
	}
	return key
}

func isSecretKey(key string) bool {
	if key == "" {
		return false
	}
	key = strings.ToLower(key)
	if secretKeys[key] {
		return true
	}
	// The key itself or any suffix after a "_", "-" or "." separator.
	for i := -1; i < len(key); i++ {
		if i >= 0 && key[i] != '_' && key[i] != '-' && key[i] != '.' {
			continue
		}
		if credentialKeys[stripSeparators(key[i+1:])] {
			return true
		}
	}
	return false
}

func stripSeparators(s string) string {
	if !strings.ContainsAny(s, "_-") {
		return s
	}
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '_' && s[i] != '-' {
			b = append(b, s[i])
		}
	}
	return string(b)
}

// valueEnd returns the end of the value starting at i: a quoted string
// (with escapes, optionally a Python b” literal), a bracketed list or a
// bare token.
func valueEnd(s string, i int) int {
	if i >= len(s) {
		return i
	}
	j := i
	if s[j] == 'b' && j+1 < len(s) && (s[j+1] == '\'' || s[j+1] == '"') {
		j++
	}
	switch q := s[j]; q {
	case '\'', '"':
		for k := j + 1; k < len(s); k++ {
			if s[k] == '\\' {
				k++
				continue
			}
			if s[k] == q {
				return k + 1
			}
		}
		return len(s)
	case '[':
		if k := strings.IndexByte(s[j:], ']'); k >= 0 {
			return j + k + 1
		}
		return len(s)
	}
	k := i
	for k < len(s) && !strings.ContainsRune(" \t\r\n,;)}]>", rune(s[k])) {
		k++
	}
	return k
}

// redactKeyValues masks the values of secret keys in "key=value",
// "key: value", "'key': value", "\"key\":value" and "KEY is: value".
func redactKeyValues(s string) string {
	var b strings.Builder
	last := 0
	for p := 0; p < len(s); p++ {
		if c := s[p]; c != '=' && c != ':' {
			continue
		}
		if !isSecretKey(keyBefore(s, p)) {
			continue
		}
		v := p + 1
		for v < len(s) && isSpace(s[v]) {
			v++
		}
		end := valueEnd(s, v)
		if end <= v {
			continue
		}
		b.WriteString(s[last:v])
		b.WriteString(logging.Redacted)
		last = end
		p = end - 1
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func isHex(c byte) bool {
	return ('0' <= c && c <= '9') || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F')
}

func isWord(c byte) bool {
	return isHex(c) || ('g' <= c && c <= 'z') || ('G' <= c && c <= 'Z') || c == '_'
}

// redactLongHex replaces whole words of 32 or more hex digits.
func redactLongHex(s string) string {
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); {
		// A word starts here, or after a "0x" prefix.
		start := i == 0 || !isWord(s[i-1]) ||
			(i >= 2 && s[i-1] == 'x' && s[i-2] == '0' && (i == 2 || !isWord(s[i-3])))
		if !isHex(s[i]) || !start {
			i++
			continue
		}
		j := i
		for j < len(s) && isHex(s[j]) {
			j++
		}
		if j-i >= 32 && (j == len(s) || !isWord(s[j])) {
			lo := max(0, i-24)
			if !callIDContext.MatchString(s[lo:i]) {
				b.WriteString(s[last:i])
				b.WriteString(logging.Redacted)
				last = j
			}
		}
		i = j
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}
