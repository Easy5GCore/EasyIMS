package backup

import (
	"crypto"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// masker hides secret values in what a mock restore shows. A secret
// becomes «secret 1a2b3c4d»: the first 8 hex digits of an HMAC-SHA256 of
// the value under a random key made for the stage and held only in
// memory. An unchanged secret shows the same on both sides, a changed
// one differently, and nothing about the value leaves the host (a plain
// hash of a short password could be brute-forced).
type masker struct {
	key []byte
	// n counts the values masked.
	n int
}

func newMasker(key []byte) *masker { return &masker{key: key} }

// secret is the placeholder for v. An empty value stays empty: whether a
// secret is set at all is not a secret.
func (m *masker) secret(v string) string {
	if v == "" {
		return v
	}
	m.n++
	mac := hmac.New(sha256.New, m.key)
	mac.Write([]byte(v))
	return "«secret " + hex.EncodeToString(mac.Sum(nil))[:8] + "»"
}

var secretColumns = map[string]bool{
	"ki": true, "k": true, "opc": true, "op": true, "amf": true, "ha1": true, "ha1b": true, "eki": true, "kid": true,
	"key": true, "psk": true, "des": true, "passwd": true, "password": true, "secret": true, "token": true,
	"ciphertext": true, "private": true,
}

var pinColumnRe = regexp.MustCompile(`^(pin|puk|adm)\d*$`)

// secretName reports whether a column or JSON key holds a secret.
func secretName(name string) bool {
	n := strings.ToLower(name)
	if secretColumns[n] || pinColumnRe.MatchString(n) {
		return true
	}
	for _, s := range []string{"password", "passwd", "secret", "token", "psk", "private", "hash", "ciphertext", "api_key", "apikey", "auth_key", "key_string", "provisioning_key", "totp"} {
		if strings.Contains(n, s) {
			return true
		}
	}
	if strings.HasSuffix(n, "_enc") || strings.HasSuffix(n, "_ki") || strings.HasSuffix(n, "_opc") {
		return true
	}
	// *_key and key_* are secret unless they name a public key or an id.
	if strings.HasSuffix(n, "_key") || strings.HasPrefix(n, "key_") {
		return !strings.Contains(n, "public") && !strings.Contains(n, "pub_") && !strings.HasSuffix(n, "_id") && !strings.HasPrefix(n, "key_id")
	}
	return false
}

// maskJSON masks the values of secret keys in JSON text; ok is false when
// s is not a JSON object or array. Keys come out sorted, compact.
func (m *masker) maskJSON(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if len(t) < 2 || (t[0] != '{' && t[0] != '[') {
		return "", false
	}
	var v any
	if err := json.Unmarshal([]byte(t), &v); err != nil {
		return "", false
	}
	v = m.maskValue("", v)
	b, err := json.Marshal(v)
	if err != nil {
		return "", false
	}
	return string(b), true
}

func (m *masker) maskValue(key string, v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = m.maskValue(k, e)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = m.maskValue(key, e)
		}
		return x
	case string:
		if key != "" && secretName(key) {
			return m.secret(x)
		}
		return m.maskText(x)
	case float64, bool:
		if key != "" && secretName(key) {
			return m.secret(fmt.Sprint(x))
		}
	}
	return v
}

var (
	// key = value, key: value, key value (FRR) where the key names a secret.
	reSecretAssign  = regexp.MustCompile(`(?i)^(\s*[#;]*\s*[-\w."'/]*?(?:password|passwd|pass|secret|token|psk|private[-_ ]?key|auth[-_]?pass|api[-_]?key|key[-_]string|authentication[-_]key|message-digest-key\s+\d+\s+md5|provisioning[-_]?key|ha1|hash)[\w"']*\s*(?:=|:|\s)\s*)(.+?)\s*$`)
	reModparam      = regexp.MustCompile(`(?i)(modparam\s*\(\s*"[^"]*"\s*,\s*"[^"]*(?:db_url|url|pass(?:word|wd)?|secret|auth_pass|key)[^"]*"\s*,\s*")([^"]+)(")`)
	reDefine        = regexp.MustCompile(`(?i)(#!define\s+\w*(?:DB_URL|PASS\w*|SECRET\w*)\s+")([^"]+)(")`)
	reURLUser       = regexp.MustCompile(`(://[^/\s:@"']+:)([^/\s@"']+)(@)`)
	reMaskedAlready = regexp.MustCompile(`^["']?«secret[ :]`)
)

// maskText masks the secrets in configuration text, line by line: values
// of password, secret, token, psk and key assignments, passwords in URLs
// and Kamailio modparams. Values already shown as «secret:name»
// placeholders (the configuration history keeps those) stay as they are.
func (m *masker) maskText(s string) string {
	if !mayHoldSecret(s) {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if !mayHoldSecret(l) {
			continue
		}
		l = reModparam.ReplaceAllStringFunc(l, func(x string) string {
			p := reModparam.FindStringSubmatch(x)
			return p[1] + m.keep(p[2]) + p[3]
		})
		l = reDefine.ReplaceAllStringFunc(l, func(x string) string {
			p := reDefine.FindStringSubmatch(x)
			return p[1] + m.keep(p[2]) + p[3]
		})
		l = reURLUser.ReplaceAllStringFunc(l, func(x string) string {
			p := reURLUser.FindStringSubmatch(x)
			return p[1] + m.keep(p[2]) + p[3]
		})
		if p := reSecretAssign.FindStringSubmatch(l); p != nil {
			val := p[2]
			quote := ""
			if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
				quote, val = val[:1], val[1:len(val)-1]
			}
			// A value that is only punctuation or a boolean is not a secret.
			if val != "" && !reMaskedAlready.MatchString(val) && !strings.HasPrefix(val, "«") && val != "true" && val != "false" && val != "{" && val != "[" {
				l = p[1] + quote + m.secret(val) + quote
			}
		}
		lines[i] = l
	}
	return strings.Join(lines, "\n")
}

func (m *masker) keep(v string) string {
	if strings.HasPrefix(v, "«secret") {
		return v
	}
	return m.secret(v)
}

var rePEM = regexp.MustCompile(`(?s)-----BEGIN ([A-Z0-9 ]+)-----.*?-----END [A-Z0-9 ]+-----`)

// maskPEM replaces every PEM block with what is safe to show: a
// certificate's subject, SANs, expiry and SPKI pin; a private key's type
// and a fingerprint of its public half (a key that can't be read shows an
// HMAC fingerprint). It reports whether a private key was found.
func (m *masker) maskPEM(s string) (string, bool) {
	private := false
	out := rePEM.ReplaceAllStringFunc(s, func(block string) string {
		b, _ := pem.Decode([]byte(block))
		if b == nil {
			private = true
			return "«unreadable PEM block " + m.secret(block) + "»"
		}
		switch {
		case b.Type == "CERTIFICATE":
			return certSummary(b.Bytes)
		case strings.Contains(b.Type, "PRIVATE KEY"):
			private = true
			return m.keySummary(b)
		case strings.Contains(b.Type, "PUBLIC KEY"):
			return fmt.Sprintf("public key (%s) spki sha256 %s", b.Type, sha256Hex(b.Bytes))
		}
		return fmt.Sprintf("%s block %s", b.Type, m.secret(string(b.Bytes)))
	})
	// A block cut off before its END line (a file read only in part) shows
	// nothing of its body.
	if i := strings.Index(out, "-----BEGIN "); i >= 0 {
		private = true
		out = out[:i] + "«PEM block cut off: not shown»"
	}
	return out, private
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func certSummary(der []byte) string {
	c, err := x509.ParseCertificate(der)
	if err != nil {
		return "certificate (unreadable) sha256 " + sha256Hex(der)
	}
	var sans []string
	sans = append(sans, c.DNSNames...)
	for _, ip := range c.IPAddresses {
		sans = append(sans, ip.String())
	}
	sans = append(sans, c.EmailAddresses...)
	for _, u := range c.URIs {
		sans = append(sans, u.String())
	}
	sort.Strings(sans)
	if sans == nil {
		sans = []string{}
	}
	return fmt.Sprintf("certificate\n  subject: %s\n  issuer: %s\n  sans: %s\n  not after: %s\n  spki sha256: %s",
		c.Subject.String(), c.Issuer.String(), strings.Join(sans, ", "), c.NotAfter.UTC().Format("2006-01-02T15:04:05Z"), sha256Hex(c.RawSubjectPublicKeyInfo))
}

func (m *masker) keySummary(b *pem.Block) string {
	var key any
	var err error
	switch b.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(b.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(b.Bytes)
	default:
		key, err = x509.ParsePKCS8PrivateKey(b.Bytes)
	}
	if err == nil {
		if pk, ok := key.(interface{ Public() crypto.PublicKey }); ok {
			if spki, err := x509.MarshalPKIXPublicKey(pk.Public()); err == nil {
				return fmt.Sprintf("key file (%s), public half spki sha256 %s", b.Type, sha256Hex(spki))
			}
		}
	}
	return fmt.Sprintf("key file (%s), fingerprint %s", b.Type, m.secret(string(b.Bytes)))
}

// triggerWords are what a text must hold (in any case) for the masking patterns to be worth running: a cheap test
// that lets through everything the patterns could match. A case-insensitive regexp here cost most of a large table's
// listing time (call traces, JSON).
var triggerWords = []string{"pass", "secret", "token", "psk", "private", "key", "ha1", "hash", "://"}

func mayHoldSecret(s string) bool {
	l := strings.ToLower(s)
	for _, w := range triggerWords {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}
