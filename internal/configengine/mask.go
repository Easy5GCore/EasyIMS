package configengine

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Secret values in config files are replaced by «secret:NAME» placeholders
// before content is shown, stored in revisions or diffed. The agent puts the
// real values back only when it writes the live file.

var (
	placeholderRe = regexp.MustCompile(`«secret:([A-Za-z0-9_.\-]+)»`)
	// scheme://user:password@host
	urlCredRe = regexp.MustCompile(`([a-z][a-z0-9+.\-]*://)([^:/@\s"'<>]+):([^@\s"'<>]+)@`)
	// key: value / key = value / key value / #!define KEY "value" /
	// export KEY=value where key names a secret (or ends in -pass/_pass:
	// Redis tls-key-file-pass, rtpengine mysql-pass).
	kvSecretRe = regexp.MustCompile(`(?im)^(\s*(?:#!define\s+|export\s+)?)([A-Za-z0-9_.\-]*(?:` + secretWords + `)[A-Za-z0-9_\-]*|[A-Za-z0-9_.\-]*[-_]pass)(\s*[:=]\s*|\s+)("[^"\n]*"|'[^'\n]*'|[^\s#;\n]+)`)
	// modparam("module", "param", "value") where param names a secret.
	modSecretRe = regexp.MustCompile(`(?im)^(\s*modparam\s*\(\s*"([A-Za-z0-9_]+)"\s*,\s*"([A-Za-z0-9_]*(?:` + secretWords + `|_pass)[A-Za-z0-9_]*)"\s*,\s*)"([^"\n]*)"`)
)

const secretWords = `password|passwd|secret|api_key|apikey|token|requirepass|provisioning_key|masterauth`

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
var reservedSecretPrefixes = []string{"logship.", "open5gs."}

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
	out := urlCredRe.ReplaceAllStringFunc(content, func(m string) string {
		sm := urlCredRe.FindStringSubmatch(m)
		if ignorableSecret(sm[3]) {
			return m
		}
		name := pick(secretName(component, path, "url_"+sm[2]), sm[3])
		return sm[1] + sm[2] + ":«secret:" + name + "»@"
	})
	out = kvSecretRe.ReplaceAllStringFunc(out, func(m string) string {
		sm := kvSecretRe.FindStringSubmatch(m)
		val := sm[4]
		if ignorableSecret(val) || strings.Contains(val, "«secret:") {
			return m
		}
		q := ""
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') {
			q = val[:1]
			val = val[1 : len(val)-1]
		}
		name := pick(secretName(component, path, sm[2]), val)
		return sm[1] + sm[2] + sm[3] + q + "«secret:" + name + "»" + q
	})
	out = modSecretRe.ReplaceAllStringFunc(out, func(m string) string {
		sm := modSecretRe.FindStringSubmatch(m)
		param := strings.ToLower(sm[3])
		if ignorableSecret(sm[4]) || strings.Contains(sm[4], "«secret:") ||
			strings.Contains(param, "_column") || strings.HasSuffix(param, "_mode") || strings.HasSuffix(param, "_avp") {
			return m // names of columns, modes and AVPs, not secrets
		}
		name := pick(secretName(component, path, sm[2]+"_"+sm[3]), sm[4])
		return sm[1] + `"«secret:` + name + `»"`
	})
	return out, found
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
