package cfgformat

import (
	"fmt"
	"regexp"
	"strings"
)

// Env handles shell-style variable files (/etc/default/*): KEY=value,
// KEY="value" or KEY='value' lines, '#' comments. A commented-out
// assignment ("# PIDFILE=/run/x.pid") is a disabled setting. An unquoted
// value ends at whitespace; what follows ("# comment") is kept as is.
type Env struct{}

// Name implements Format.
func (Env) Name() string { return "env" }

var (
	envLineRe   = regexp.MustCompile(`^(\s*)(#\s*)?(export\s+)?([A-Za-z_][A-Za-z0-9_]*)=(.*)$`)
	envNameOK   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	envNeedsQ   = regexp.MustCompile("[\\s#;&|<>()$`\"'\\\\*?\\[\\]{}~!]")
	envDQEscape = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`")
)

type envLine struct {
	Setting
	indent string
	export string
	quote  byte
	rest   string // after the value: whitespace and a comment
}

// envValue splits the text after '=' into the value, its quote and the rest.
func envValue(s string) (val string, q byte, rest string, ok bool) {
	if s == "" {
		return "", 0, "", true
	}
	switch s[0] {
	case '"':
		var b strings.Builder
		for i := 1; i < len(s); i++ {
			c := s[i]
			if c == '\\' && i+1 < len(s) && strings.IndexByte("\\\"$`", s[i+1]) >= 0 {
				i++
				b.WriteByte(s[i])
				continue
			}
			if c == '"' {
				return b.String(), '"', s[i+1:], true
			}
			b.WriteByte(c)
		}
		return "", 0, "", false
	case '\'':
		if j := strings.IndexByte(s[1:], '\''); j >= 0 {
			return s[1 : j+1], '\'', s[j+2:], true
		}
		return "", 0, "", false
	}
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i], 0, s[i:], true
	}
	return s, 0, "", true
}

func (Env) lines(content string) []envLine {
	var out []envLine
	count := map[string]int{}
	for i, l := range strings.Split(content, "\n") {
		m := envLineRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		val, q, rest, ok := envValue(m[5])
		if !ok {
			continue // a multi-line or broken value: Advanced mode
		}
		disabled := m[2] != ""
		if disabled && strings.TrimSpace(rest) != "" && !strings.HasPrefix(strings.TrimSpace(rest), "#") {
			continue // "# FOO=bar does something": prose
		}
		typ := TypeString
		if q == 0 {
			if _, t := classifyValue(val); t == TypeInt || t == TypeBool {
				typ = t
			}
		}
		el := envLine{Setting: Setting{Kind: "env", Name: m[4], Value: val, Type: typ, Enabled: !disabled, Line: i + 1,
			Comment: strings.TrimSpace(rest)}, indent: m[1], export: m[3], quote: q, rest: rest}
		key := "env:" + m[4]
		if n := count[key]; n > 0 {
			el.Key = fmt.Sprintf("%s#%d", key, n)
		} else {
			el.Key = key
		}
		count[key]++
		out = append(out, el)
	}
	return out
}

// Parse implements Format.
func (e Env) Parse(content string) ([]Setting, error) {
	ls := e.lines(content)
	out := make([]Setting, len(ls))
	for i := range ls {
		out[i] = ls[i].Setting
	}
	return out, nil
}

// renderEnvValue writes a value with the original quoting, or double quotes
// when the shell would otherwise read it differently. A secret placeholder
// is always quoted: the value put in its place may contain shell syntax.
func renderEnvValue(v string, q byte) string {
	switch {
	case q == '\'' && !strings.Contains(v, "'"):
		return "'" + v + "'"
	case q != 0 || envNeedsQ.MatchString(v) || strings.Contains(v, "«secret:"):
		return `"` + envDQEscape.Replace(v) + `"`
	}
	return v
}

// Apply implements Format.
func (e Env) Apply(content string, changes []Change) (string, error) {
	for _, ch := range changes {
		if strings.ContainsAny(ch.Value, "\n\r") {
			return "", fmt.Errorf("%s: value must be a single line", ch.Key)
		}
		ls := e.lines(content)
		var target *envLine
		for i := range ls {
			if ls[i].Key == ch.Key {
				target = &ls[i]
				break
			}
		}
		lines := strings.Split(content, "\n")
		prefix := ""
		if !ch.Enabled {
			prefix = "# "
		}
		if target == nil {
			if !ch.Create {
				return "", fmt.Errorf("%s: %w", ch.Key, ErrUnknownSetting)
			}
			name := ch.Name
			if name == "" {
				name = strings.TrimPrefix(ch.Key, "env:")
			}
			if !envNameOK.MatchString(name) {
				return "", fmt.Errorf("%s: invalid variable name", ch.Key)
			}
			line := prefix + name + "=" + renderEnvValue(ch.Value, 0)
			at := len(lines)
			for at > 0 && strings.TrimSpace(lines[at-1]) == "" {
				at--
			}
			out := append([]string{}, lines[:at]...)
			out = append(out, line)
			content = strings.Join(append(out, lines[at:]...), "\n")
			if at == len(lines) {
				content += "\n"
			}
			continue
		}
		lines[target.Line-1] = target.indent + prefix + target.export + target.Name + "=" + renderEnvValue(ch.Value, target.quote) + target.rest
		content = strings.Join(lines, "\n")
	}
	return content, nil
}
