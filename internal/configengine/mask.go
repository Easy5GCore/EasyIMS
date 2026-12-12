package configengine

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/paulmataruso/easyims/internal/secretkey"
)

// Secret values in config files are replaced by «secret:NAME» placeholders
// before content is shown, stored in revisions or diffed. The agent puts the
// real values back only when it writes the live file.

// MaskRulesVersion numbers the masking rules. The history scrub
// (ScrubHistory) runs again at startup whenever it grows, so values a
// newer rule recognises are masked in revisions stored under older ones.
const MaskRulesVersion = 2

var (
	placeholderRe = regexp.MustCompile(`«secret:([A-Za-z0-9_.\-]+)»`)
	// scheme://user:password@host
	urlCredRe = regexp.MustCompile(`([a-z][a-z0-9+.\-]*://)([^:/@\s"'<>]+):([^@\s"'<>]+)@`)
	// key: value / key = value / key value / "key": "value" / - key: value /
	// #!define KEY "value" / export KEY=value. Whether key names a secret
	// is decided by isSecretKey. An unquoted value runs to whitespace or an
	// unescaped ';' ('#' inside a value is part of it).
	kvLineRe = regexp.MustCompile(`(?m)^([ \t]*(?:-[ \t]+)?(?:#!(?:define|trydef|redefine)[ \t]+|export[ \t]+)?)(["']?)([A-Za-z0-9_.\-/]+)(["']?)([ \t]*[:=][ \t]*|[ \t]+)("[^"\n]*"|'[^'\n]*'|(?:[^\s#;\\]|\\.)(?:[^\s;\\]|\\.)*)`)
	// modparam("module", "param", "value").
	modParamRe = regexp.MustCompile(`(?m)^(\s*modparam\s*\(\s*"([A-Za-z0-9_]+)"\s*,\s*"([A-Za-z0-9_]+)"\s*,\s*)"([^"\n]*)"`)
	// Kamailio #!substdef "/NAME/value/flags" (any delimiter).
	substLineRe = regexp.MustCompile(`(?m)^(\s*#!subst(?:def|defs)?\s+")([^"\n]*)(".*)$`)
	// systemd Environment=NAME=value NAME2="value 2".
	envLineRe = regexp.MustCompile(`(?m)^(\s*Environment\s*=\s*)(.*)$`)
)

var nameCleanRe = regexp.MustCompile(`[^A-Za-z0-9_.\-]+`)

// SecretName is the placeholder name used for a secret found under key in
// a component's file. Provisioning uses it so that generated files read
// back with identical placeholders.
func SecretName(component, path, key string) string { return secretName(component, path, key) }

func secretName(component, path, key string) string {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	n := component + "." + base + "." + strings.ToLower(key)
	return nameCleanRe.ReplaceAllString(n, "_")
}

func isPlaceholder(v string) bool { return placeholderRe.MatchString(v) }

// reservedSecretPrefixes name secrets that belong to EasyIMS itself, not to
// any configuration file: a file may never reference them, or an admin could
// have the agent write, say, a log-shipping private key into a file they
// can read.
var reservedSecretPrefixes = []string{"logship.", "open5gs.", "network.routing."}

// ReservedSecret reports whether name is one of EasyIMS's own secrets.
func ReservedSecret(name string) bool {
	for _, p := range reservedSecretPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// checkPlaceholders refuses content that references a reserved secret.
func checkPlaceholders(content string) error {
	for _, n := range Placeholders(content) {
		if ReservedSecret(n) {
			return fmt.Errorf("%w: «secret:%s» belongs to EasyIMS and can't be used in a configuration file", ErrReservedSecret, n)
		}
	}
	return nil
}

func ignorableSecret(v string) bool {
	t := strings.Trim(v, `"'`)
	return t == "" || isPlaceholder(t) || t == "<redacted>" || strings.HasPrefix(t, "$") || strings.EqualFold(t, "none") || strings.EqualFold(t, "null")
}

// Mask replaces secret values with placeholders and returns the values found.
// Two different values under the same key name in one file get distinct
// placeholders (NAME, NAME.2, ...).
func Mask(component, path, content string) (string, map[string]string) {
	return mask(component, path, content, nil)
}

// mask is Mask; names for which avoid returns true are not used (a draft
// must not reuse a name whose stored value the live file still needs).
func mask(component, path, content string, avoid func(string) bool) (string, map[string]string) {
	found := map[string]string{}
	pick := func(base, val string) string {
		for i := 1; ; i++ {
			n := base
			if i > 1 {
				n = fmt.Sprintf("%s.%d", base, i)
			}
			if avoid != nil && avoid(n) {
				continue
			}
			if cur, ok := found[n]; ok && cur != val {
				continue
			}
			found[n] = val
			return n
		}
	}
	if component == "asterisk" {
		content = maskAsterisk(component, path, content, pick)
	}
	// Each pass runs its regular expression only on the lines that can
	// match (a cheap test first): over whole files Go's regexp engine is
	// far too slow for the history scrub.
	lines := strings.Split(content, "\n")
	pass := func(may func(string) bool, re *regexp.Regexp, fn func(string) string) {
		for i, l := range lines {
			if may(l) {
				lines[i] = re.ReplaceAllStringFunc(l, fn)
			}
		}
	}
	sec := secretKeyTest(component, path)
	pass(func(l string) bool { return strings.Contains(l, "://") && strings.Contains(l, "@") }, urlCredRe, func(m string) string {
		sm := urlCredRe.FindStringSubmatch(m)
		if ignorableSecret(sm[3]) {
			return m
		}
		name := pick(secretName(component, path, "url_"+sm[2]), sm[3])
		return sm[1] + sm[2] + ":«secret:" + name + "»@"
	})
	pass(func(l string) bool { k := lineKey(l); return k != "" && sec(k, "x") }, kvLineRe, func(m string) string {
		sm := kvLineRe.FindStringSubmatch(m)
		key, val := sm[3], sm[6]
		if sm[2] != sm[4] || !sec(key, val) || strings.Contains(val, "«secret:") {
			return m
		}
		q := ""
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') {
			q = val[:1]
			val = val[1 : len(val)-1]
		}
		if ignorableSecret(val) {
			return m
		}
		name := pick(secretName(component, path, key), val)
		return sm[1] + sm[2] + key + sm[4] + sm[5] + q + "«secret:" + name + "»" + q
	})
	pass(func(l string) bool { return strings.Contains(l, "modparam") }, modParamRe, func(m string) string {
		sm := modParamRe.FindStringSubmatch(m)
		if !sec(sm[3], sm[4]) || strings.Contains(sm[4], "«secret:") {
			return m
		}
		name := pick(secretName(component, path, sm[2]+"_"+sm[3]), sm[4])
		return sm[1] + `"«secret:` + name + `»"`
	})
	pass(func(l string) bool { return strings.Contains(l, "#!subst") }, substLineRe, func(m string) string {
		sm := substLineRe.FindStringSubmatch(m)
		body := sm[2] // /NAME/value/flags
		if len(body) < 3 {
			return m
		}
		d := body[:1]
		parts := strings.SplitN(body[1:], d, 3)
		if len(parts) < 2 || !sec(parts[0], parts[1]) || strings.Contains(parts[1], "«secret:") {
			return m
		}
		parts[1] = "«secret:" + pick(secretName(component, path, parts[0]), parts[1]) + "»"
		return sm[1] + d + strings.Join(parts, d) + sm[3]
	})
	pass(func(l string) bool { return strings.Contains(l, "Environment") }, envLineRe, func(m string) string {
		sm := envLineRe.FindStringSubmatch(m)
		changed := false
		toks := splitEnvAssignments(sm[2])
		for i, t := range toks {
			q := ""
			if strings.HasPrefix(t, `"`) && strings.HasSuffix(t, `"`) && len(t) >= 2 {
				q, t = `"`, t[1:len(t)-1]
			}
			k, v, ok := strings.Cut(t, "=")
			if !ok || !sec(k, v) || strings.Contains(v, "«secret:") {
				continue
			}
			toks[i] = q + k + "=«secret:" + pick(secretName(component, path, k), v) + "»" + q
			changed = true
		}
		if !changed {
			return m
		}
		return sm[1] + strings.Join(toks, " ")
	})
	return strings.Join(lines, "\n"), found
}

// lineKey returns the key a "key: value" style line starts with, after
// indentation, a YAML list dash, #!define (#!trydef, #!redefine) or export
// and an opening quote; "" when the line starts otherwise.
func lineKey(l string) string {
	t := strings.TrimLeft(l, " \t")
	if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "-\t") {
		t = strings.TrimLeft(t[1:], " \t")
	}
	for _, p := range []string{"#!define", "#!trydef", "#!redefine", "export"} {
		if strings.HasPrefix(t, p) && len(t) > len(p) && (t[len(p)] == ' ' || t[len(p)] == '\t') {
			t = strings.TrimLeft(t[len(p):], " \t")
			break
		}
	}
	t = strings.TrimLeft(t, `"'`)
	end := 0
	for end < len(t) {
		c := t[end]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-' || c == '/' {
			end++
			continue
		}
		break
	}
	return t[:end]
}

// secretKeyTest returns the test of whether a key holds a secret in a
// component's file: the key-name rules (secretkey) or the secret settings
// the component declares (Component.SecretKeys, the settings catalog). A
// declared key is a secret whatever its name. Values that are switches,
// empty markers or references are never secrets, nor is a path under a
// key-class name (private_key = /etc/tls/key.pem).
func secretKeyTest(component, path string) func(key, val string) bool {
	decl := declaredSecretKeys(component, path)
	return func(key, val string) bool {
		k := strings.ToLower(key)
		if ignorableSecret(val) || secretkey.NotAValue(val) {
			return false
		}
		if decl[k] {
			return true
		}
		switch secretkey.Classify(key) {
		case secretkey.Password:
			return true
		case secretkey.Key:
			return !secretkey.PathLike(val)
		}
		return false
	}
}

// splitEnvAssignments splits a systemd Environment= value into its
// assignments, keeping double-quoted ones whole.
func splitEnvAssignments(s string) []string {
	var out []string
	var cur strings.Builder
	inQ := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			cur.WriteByte(c)
			i++
			cur.WriteByte(s[i])
		case c == '"':
			inQ = !inQ
			cur.WriteByte(c)
		case (c == ' ' || c == '\t') && !inQ:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// asteriskSecretRe is an Asterisk secret line: password, secret or a
// wizard's outbound_auth/password, inbound_auth/password.
var asteriskSecretRe = regexp.MustCompile(`(?i)^(\s*)((?:(?:outbound|inbound)_auth/)?(?:password|secret))(\s*=>?\s*)(\S.*?)\s*$`)

// maskAsterisk names Asterisk secrets after their section, so each
// carrier's password keeps its own placeholder ([carrier-x] password →
// «secret:asterisk.<file>.carrier-x-password»), whatever order the
// sections are in.
func maskAsterisk(component, path, content string, pick func(base, val string) string) string {
	lines := strings.Split(content, "\n")
	section := ""
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") {
			if j := strings.Index(t, "]"); j > 0 {
				section = t[1:j]
			}
			continue
		}
		sm := asteriskSecretRe.FindStringSubmatch(l)
		if sm == nil || strings.HasPrefix(t, ";") || strings.Contains(sm[4], "«secret:") || ignorableSecret(sm[4]) {
			continue
		}
		key := sm[2]
		if k := strings.LastIndex(key, "/"); k >= 0 {
			key = key[k+1:]
		}
		if section != "" {
			key = section + "-" + key
		}
		lines[i] = sm[1] + sm[2] + sm[3] + "«secret:" + pick(secretName(component, path, key), sm[4]) + "»"
	}
	return strings.Join(lines, "\n")
}

// Placeholders lists the secret names referenced by content.
func Placeholders(content string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range placeholderRe.FindAllStringSubmatch(content, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}
