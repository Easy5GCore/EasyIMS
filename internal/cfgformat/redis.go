package cfgformat

import (
	_ "embed"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// Redis handles redis.conf: one "directive arg..." per line, '#' comment
// lines. A commented "# directive args" line is a disabled setting only when
// directive is a known Redis directive (so prose such as "# 1k => 1000
// bytes" isn't). Repeatable directives (save, include, loadmodule,
// rename-command, client-output-buffer-limit, ...) are one setting per line:
// "redis:save", "redis:save#1", ...
//
// Redis has no inline comments: everything after the directive is its
// arguments, kept verbatim. A value that was a single quoted argument
// ("{title} {listen-addr}") is shown unquoted and written back quoted.
type Redis struct{}

// Name implements Format.
func (Redis) Name() string { return "redis" }

// redis_directives.txt lists every directive Redis 8.0 accepts in its
// config file (written by cmd/catalog-gen from CONFIG GET * and redis.conf).
//
//go:embed redis_directives.txt
var redisDirectivesTxt string

var redisDirectives = sync.OnceValue(func() map[string]bool {
	m := map[string]bool{}
	for _, l := range strings.Split(redisDirectivesTxt, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			m[l] = true
		}
	}
	return m
})

// RedisDirective reports whether name is a Redis config directive.
func RedisDirective(name string) bool { return redisDirectives()[strings.ToLower(name)] }

var (
	redisHeaderRe   = regexp.MustCompile(`^#{3,}\s*(\S.*?)\s*#{3,}\s*$`)
	redisActiveRe   = regexp.MustCompile(`^(\s*)([A-Za-z][A-Za-z0-9_-]*)(?:[ \t]+(.*?))?\s*$`)
	redisDisabledRe = regexp.MustCompile(`^(\s*#[ \t]?)([a-z][a-z0-9-]*)[ \t]+(\S.*?)\s*$`)
	redisNameOK     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
	// An example's trailing explanation: "bind 127.0.0.1 ::1   # listens on loopback".
	redisTrailingNoteRe = regexp.MustCompile(`\s{2,}#\s.*$|\s+#\s+[a-z].*$`)
	// Usage placeholders such as "<bytes>" or "<masterip> <masterport>".
	redisPlaceholderRe = regexp.MustCompile(`<[a-z][a-z0-9 _-]*>`)
	redisWordRe        = regexp.MustCompile(`^[a-z]+$`)
)

// redisProse reports whether the text after a directive name on a comment
// line reads as documentation rather than arguments: "# masteruser
// configuration as such:", "# min-replicas-max-lag is set to 10.", or a
// usage line such as "# maxmemory <bytes>". Switching such a line on would
// break the file.
func redisProse(args string) bool {
	a := strings.TrimSpace(args)
	if redisPlaceholderRe.MatchString(a) {
		return true
	}
	words := strings.Fields(a)
	if len(words) < 2 {
		return false
	}
	if strings.ContainsAny(a[len(a)-1:], ".:,;") || strings.Contains(a, ". ") || strings.Contains(a, ", ") {
		return true
	}
	plain := 0
	for _, w := range words {
		if redisWordRe.MatchString(w) {
			plain++
		}
	}
	return len(words) >= 4 && plain == len(words)
}

// RedisSection turns a redis.conf section banner ("SNAPSHOTTING",
// "THREADED I/O") into a display title ("Snapshotting", "Threaded I/O").
func RedisSection(banner string) string {
	words := strings.Fields(banner)
	for i, w := range words {
		parts := strings.Split(w, "/")
		for j, p := range parts {
			if redisAcronyms[strings.ToUpper(p)] {
				parts[j] = strings.ToUpper(p)
				continue
			}
			p = strings.ToLower(p)
			if i == 0 && j == 0 && p != "" {
				p = strings.ToUpper(p[:1]) + p[1:]
			}
			parts[j] = p
		}
		words[i] = strings.Join(parts, "/")
	}
	return strings.Join(words, " ")
}

var redisAcronyms = map[string]bool{"TLS": true, "SSL": true, "I": true, "O": true, "OOM": true, "NAT": true, "AOF": true, "RDB": true, "ACL": true}

// redisArgs splits the raw argument text: when it is one quoted argument,
// the unquoted value and its quote character.
func redisArgs(raw string) (string, byte) {
	raw = strings.TrimSpace(raw)
	if len(raw) < 2 || raw[0] != '"' && raw[0] != '\'' {
		return raw, 0
	}
	q := raw[0]
	var b strings.Builder
	for i := 1; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c == '\\' && i+1 < len(raw) && (q == '"' || raw[i+1] == '\''):
			i++
			b.WriteByte(raw[i])
		case c == q:
			if i != len(raw)-1 {
				return raw, 0 // more arguments follow
			}
			return b.String(), q
		default:
			b.WriteByte(c)
		}
	}
	return raw, 0
}

func redisQuote(v string, q byte) string {
	if q == '\'' {
		return "'" + strings.ReplaceAll(v, "'", `\'`) + "'"
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
}

func redisType(v string, quoted bool) string {
	if quoted {
		return TypeString
	}
	_, typ := classifyValue(v)
	switch typ {
	case TypeInt, TypeBool:
		return typ
	}
	return TypeString
}

type redisLine struct {
	Setting
	quote  byte
	prefix string // leading whitespace, plus "# " when disabled
	name   string // directive as written
}

func (Redis) lines(content string) []redisLine {
	var out []redisLine
	count := map[string]int{}
	section := ""
	known := redisDirectives()
	for i, l := range strings.Split(content, "\n") {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		if m := redisHeaderRe.FindStringSubmatch(t); m != nil {
			section = RedisSection(m[1])
			continue
		}
		var rl redisLine
		if strings.HasPrefix(t, "#") {
			m := redisDisabledRe.FindStringSubmatch(l)
			if m == nil || !known[m[2]] {
				continue
			}
			args := redisTrailingNoteRe.ReplaceAllString(m[3], "")
			if redisProse(args) {
				continue
			}
			val, q := redisArgs(args)
			rl = redisLine{Setting: Setting{Kind: "redis", Section: section, Name: m[2], Value: val, Type: redisType(val, q != 0),
				Enabled: false, Line: i + 1}, quote: q, prefix: m[1], name: m[2]}
		} else {
			m := redisActiveRe.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			val, q := redisArgs(m[3])
			name := strings.ToLower(m[2])
			rl = redisLine{Setting: Setting{Kind: "redis", Section: section, Name: name, Value: val, Type: redisType(val, q != 0),
				Enabled: true, Line: i + 1}, quote: q, prefix: m[1], name: m[2]}
		}
		key := "redis:" + rl.Name
		if n := count[key]; n > 0 {
			rl.Key = fmt.Sprintf("%s#%d", key, n)
		} else {
			rl.Key = key
		}
		count[key]++
		out = append(out, rl)
	}
	return out
}

// Parse implements Format.
func (r Redis) Parse(content string) ([]Setting, error) {
	ls := r.lines(content)
	out := make([]Setting, len(ls))
	for i := range ls {
		out[i] = ls[i].Setting
	}
	return out, nil
}

func renderRedisValue(v string, q byte) string {
	if q != 0 {
		return redisQuote(v, q)
	}
	if v == "" {
		return `""`
	}
	return v
}

// Apply implements Format.
func (r Redis) Apply(content string, changes []Change) (string, error) {
	for _, ch := range changes {
		if strings.ContainsAny(ch.Value, "\n\r") {
			return "", fmt.Errorf("%s: value must be a single line", ch.Key)
		}
		ls := r.lines(content)
		var target *redisLine
		for i := range ls {
			if ls[i].Key == ch.Key {
				target = &ls[i]
				break
			}
		}
		lines := strings.Split(content, "\n")
		if target == nil {
			if !ch.Create {
				return "", fmt.Errorf("%s: %w", ch.Key, ErrUnknownSetting)
			}
			var err error
			if lines, err = r.insert(lines, ls, ch); err != nil {
				return "", fmt.Errorf("%s: %w", ch.Key, err)
			}
			content = strings.Join(lines, "\n")
			continue
		}
		prefix := target.prefix
		switch {
		case ch.Enabled && !target.Enabled:
			prefix = leadingSpace(target.prefix)
		case !ch.Enabled && target.Enabled:
			prefix += "# "
		}
		lines[target.Line-1] = prefix + target.name + " " + renderRedisValue(ch.Value, target.quote)
		content = strings.Join(lines, "\n")
	}
	return content, nil
}

// insert adds "name value": after the last line (set or commented out) of
// the same directive, else at the end of the section named by ch.Section
// (a redis.conf banner such as "Network"), else at the end of the file.
func (Redis) insert(lines []string, ls []redisLine, ch Change) ([]string, error) {
	name := ch.Name
	if name == "" {
		name = strings.TrimPrefix(ch.Key, "redis:")
		if i := strings.Index(name, "#"); i > 0 {
			name = name[:i]
		}
	}
	if !redisNameOK.MatchString(name) {
		return nil, fmt.Errorf("invalid directive name %q", name)
	}
	line := name + " " + renderRedisValue(ch.Value, 0)
	if !ch.Enabled {
		line = "# " + line
	}
	at := -1
	for _, l := range ls {
		if l.Name == strings.ToLower(name) {
			at = l.Line // insert after it (0-based index l.Line)
		}
	}
	gap := false
	if at < 0 && ch.Section != "" {
		in := false
		for i, l := range lines {
			if m := redisHeaderRe.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
				if in {
					break
				}
				in = RedisSection(m[1]) == ch.Section
				if in {
					at = i + 1
				}
				continue
			}
			if in && strings.TrimSpace(l) != "" {
				at = i + 1 // after the section's last line
			}
		}
		// Not right under the comment that ends the section: it documents
		// something else.
		gap = at > 0 && strings.HasPrefix(strings.TrimSpace(lines[at-1]), "#")
	}
	if at < 0 {
		at = len(lines)
		for at > 0 && strings.TrimSpace(lines[at-1]) == "" {
			at--
		}
	}
	out := make([]string, 0, len(lines)+2)
	out = append(out, lines[:at]...)
	if gap {
		out = append(out, "")
	}
	out = append(out, line)
	return append(out, lines[at:]...), nil
}
