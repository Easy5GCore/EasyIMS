package cfgformat

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// KamailioCfg parses Kamailio configuration files at line level:
// preprocessor directives (#!define, #!substdef, #!subst), core parameters
// (name=value), loadmodule and modparam. Route blocks are opaque: they're
// edited only in Advanced mode.
type KamailioCfg struct{}

// Name implements Format.
func (KamailioCfg) Name() string { return "kamailio" }

var (
	// A disabled directive: "##!define X", "# #!define X", "#!#define X" is not used.
	kDefineRe   = regexp.MustCompile(`^(\s*)(#\s*)?#!(define|trydef|redefine)\s+([A-Za-z_][A-Za-z0-9_]*)(?:\s+(.*?))?\s*$`)
	kSubstRe    = regexp.MustCompile(`^(\s*)(#\s*)?#!(substdef|subst|substdefs)\s+"(.)(.*)"\s*$`)
	kCondRe     = regexp.MustCompile(`^\s*#!(ifdef|ifndef|ifexp|else|endif)\b\s*(.*)$`)
	kLoadRe     = regexp.MustCompile(`^(\s*)(#\s*)?loadmodule\s+"([^"]+)"\s*;?\s*$`)
	kModparamRe = regexp.MustCompile(`^(\s*)(#\s*)?modparam\s*\(\s*"([^"]+)"\s*,\s*"([^"]+)"\s*,\s*(.*?)\)\s*;?\s*(?://.*|#.*)?$`)
	kCoreRe     = regexp.MustCompile(`^(\s*)(#\s*)?([a-z_][a-z0-9_.]*)\s*=\s*(.*?)\s*;?\s*$`)
	kBlockRe    = regexp.MustCompile(`^\s*(request_route|reply_route|onreply_route|failure_route|branch_route|route|event_route|onsend_route)\b`)
)

// coreParams are Kamailio core parameter names accepted as "core:" settings
// (top-level name=value lines). Unknown top-level assignments are still
// reported, but only these are treated as core parameters when disabled
// (commented out), to avoid matching ordinary comment text.
var coreParams = map[string]bool{
	"debug": true, "log_stderror": true, "log_facility": true, "log_name": true, "log_prefix": true,
	"memdbg": true, "memlog": true, "children": true, "tcp_children": true, "sctp_children": true,
	"listen": true, "alias": true, "port": true, "auto_aliases": true, "disable_tcp": true, "enable_tls": true,
	"enable_sctp": true, "tcp_connection_lifetime": true, "tcp_max_connections": true, "tcp_accept_no_cl": true,
	"tcp_rd_buf_size": true, "tcp_keepalive": true, "tcp_keepidle": true, "tcp_keepintvl": true, "tcp_keepcnt": true,
	"tcp_connect_timeout": true, "tcp_send_timeout": true, "tcp_async": true, "dns": true, "rev_dns": true,
	"dns_cache_init": true, "use_dns_cache": true, "dns_try_ipv6": true, "dns_try_naptr": true, "dns_srv_lb": true,
	"server_header": true, "user_agent_header": true, "server_signature": true, "sip_warning": true,
	"mhomed": true, "mpath": true, "pv_buffer_size": true, "pv_buffer_slots": true, "max_while_loops": true,
	"udp_mtu": true, "udp_mtu_try_proto": true, "tos": true, "async_workers": true, "shm_mem_size": true,
	"pkg_mem_size": true, "latency_limit_action": true, "latency_limit_db": true, "latency_log": true,
	"corelog": true, "maxbuffer": true, "sql_buffer_size": true, "xavp_via_params": true, "received_route_mode": true,
	"socket_workers": true, "stun_allow_stun": true, "advertised_address": true, "advertised_port": true,
	"bind_ipv6_link_local": true, "ip_free_bind": true, "open_files_limit": true, "exit_timeout": true,
}

type kLine struct {
	text      string
	inBlock   bool
	condition []string
}

func splitLines(s string) []string { return strings.Split(s, "\n") }

// scan walks the file and reports which lines are top-level (outside
// route blocks) and their enclosing #!ifdef conditions.
func scan(lines []string) []kLine {
	out := make([]kLine, len(lines))
	var conds []string
	depth := 0
	inComment := false
	for i, l := range lines {
		out[i] = kLine{text: l, inBlock: depth > 0, condition: append([]string(nil), conds...)}
		if m := kCondRe.FindStringSubmatch(l); m != nil && depth == 0 {
			switch m[1] {
			case "ifdef", "ifexp":
				conds = append(conds, strings.TrimSpace(m[2]))
			case "ifndef":
				conds = append(conds, "!"+strings.TrimSpace(m[2]))
			case "else":
				if n := len(conds); n > 0 {
					c := conds[n-1]
					if strings.HasPrefix(c, "!") {
						conds[n-1] = c[1:]
					} else {
						conds[n-1] = "!" + c
					}
				}
			case "endif":
				if n := len(conds); n > 0 {
					conds = conds[:n-1]
				}
			}
			continue
		}
		if depth == 0 && !kBlockRe.MatchString(l) {
			continue
		}
		// Count braces outside strings and comments to track block depth.
		inStr := false
		for j := 0; j < len(l); j++ {
			c := l[j]
			if inComment {
				if c == '*' && j+1 < len(l) && l[j+1] == '/' {
					inComment = false
					j++
				}
				continue
			}
			if inStr {
				if c == '\\' {
					j++
				} else if c == '"' {
					inStr = false
				}
				continue
			}
			switch {
			case c == '"':
				inStr = true
			case c == '#' || (c == '/' && j+1 < len(l) && l[j+1] == '/'):
				j = len(l)
			case c == '/' && j+1 < len(l) && l[j+1] == '*':
				inComment = true
				j++
			case c == '{':
				depth++
			case c == '}':
				if depth > 0 {
					depth--
				}
			}
		}
	}
	return out
}

func classifyValue(raw string) (string, string) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", TypeFlag
	}
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1], TypeString
	}
	if _, err := strconv.ParseInt(v, 0, 64); err == nil {
		return v, TypeInt
	}
	switch strings.ToLower(v) {
	case "yes", "no", "on", "off", "true", "false":
		return v, TypeBool
	}
	return v, TypeRaw
}

// stripTrailingComment removes a trailing // or # comment outside quotes.
func stripTrailingComment(s string) (string, string) {
	inStr := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if c == '\\' {
				i++
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			continue
		}
		if (c == '/' && i+1 < len(s) && s[i+1] == '/') || c == '#' {
			return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i:])
		}
	}
	return strings.TrimSpace(s), ""
}

// Parse implements Format.
func (KamailioCfg) Parse(content string) ([]Setting, error) {
	lines := splitLines(content)
	info := scan(lines)
	var out []Setting
	count := map[string]int{}
	add := func(s Setting) {
		base := s.Key
		if n := count[base]; n > 0 {
			s.Key = fmt.Sprintf("%s#%d", base, n)
		}
		count[base]++
		out = append(out, s)
	}
	for i, li := range info {
		if li.inBlock {
			continue
		}
		l := li.text
		if m := kDefineRe.FindStringSubmatch(l); m != nil {
			raw, comment := stripTrailingComment(m[5])
			val, typ := classifyValue(raw)
			add(Setting{Key: "define:" + m[4], Kind: "define", Section: "Defines", Name: m[4], Value: val, Type: typ,
				Enabled: m[2] == "", Line: i + 1, Condition: li.condition, Comment: comment})
			continue
		}
		if m := kSubstRe.FindStringSubmatch(l); m != nil {
			delim := m[4]
			parts := strings.Split(m[5], delim)
			if len(parts) >= 2 {
				add(Setting{Key: m[3] + ":" + parts[0], Kind: m[3], Section: "Substitutions", Name: parts[0], Value: parts[1],
					Type: TypeString, Enabled: m[2] == "", Line: i + 1, Condition: li.condition})
			}
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(l), "#!") {
			continue // other directives (ifdef, include, ...)
		}
		if m := kLoadRe.FindStringSubmatch(l); m != nil {
			mod := strings.TrimSuffix(m[3], ".so")
			add(Setting{Key: "loadmodule:" + mod, Kind: "loadmodule", Section: "Modules", Name: mod, Value: m[3], Type: TypeFlag,
				Enabled: m[2] == "", Line: i + 1, Condition: li.condition})
			continue
		}
		if m := kModparamRe.FindStringSubmatch(l); m != nil {
			val, typ := classifyValue(m[5])
			add(Setting{Key: "modparam:" + m[3] + ":" + m[4], Kind: "modparam", Section: m[3], Name: m[4], Value: val, Type: typ,
				Enabled: m[2] == "", Line: i + 1, Condition: li.condition})
			continue
		}
		if m := kCoreRe.FindStringSubmatch(l); m != nil {
			name := m[3]
			disabled := m[2] != ""
			if disabled && !coreParams[name] {
				continue
			}
			raw, comment := stripTrailingComment(m[4])
			val, typ := classifyValue(raw)
			add(Setting{Key: "core:" + name, Kind: "core", Section: "Core", Name: name, Value: val, Type: typ,
				Enabled: !disabled, Line: i + 1, Condition: li.condition, Comment: comment})
		}
	}
	return out, nil
}

func quoteIfNeeded(val, typ string) string {
	if typ == TypeString {
		return strconv.Quote(val)
	}
	return val
}

// Apply implements Format.
func (k KamailioCfg) Apply(content string, changes []Change) (string, error) {
	lines := splitLines(content)
	for _, ch := range changes {
		settings, err := k.Parse(strings.Join(lines, "\n"))
		if err != nil {
			return "", err
		}
		var target *Setting
		for i := range settings {
			if settings[i].Key == ch.Key {
				target = &settings[i]
				break
			}
		}
		if target == nil {
			if !ch.Create {
				return "", fmt.Errorf("%s: %w", ch.Key, ErrUnknownSetting)
			}
			if lines, err = k.insert(lines, settings, ch); err != nil {
				return "", fmt.Errorf("%s: %w", ch.Key, err)
			}
			continue
		}
		idx := target.Line - 1
		typ := target.Type
		if ch.Type != "" {
			typ = ch.Type
		}
		newLine, err := renderKamailio(lines[idx], *target, ch.Value, typ, ch.Enabled)
		if err != nil {
			return "", fmt.Errorf("%s: %w", ch.Key, err)
		}
		lines[idx] = newLine
	}
	return strings.Join(lines, "\n"), nil
}

func leadingSpace(l string) string {
	return l[:len(l)-len(strings.TrimLeft(l, " \t"))]
}

func renderKamailio(orig string, s Setting, value, typ string, enabled bool) (string, error) {
	indent := leadingSpace(orig)
	prefix := ""
	if !enabled {
		prefix = "#"
	}
	if strings.ContainsAny(value, "\n\r") {
		return "", fmt.Errorf("value must be a single line")
	}
	switch s.Kind {
	case "define":
		m := kDefineRe.FindStringSubmatch(orig)
		_, comment := stripTrailingComment(m[5])
		line := indent + prefix + "#!" + m[3] + " " + s.Name
		if typ != TypeFlag && value != "" {
			line += " " + quoteIfNeeded(value, typ)
		}
		if comment != "" {
			line += " " + comment
		}
		return line, nil
	case "substdef", "subst", "substdefs":
		m := kSubstRe.FindStringSubmatch(orig)
		delim := m[4]
		if strings.Contains(value, delim) {
			return "", fmt.Errorf("value must not contain the delimiter %q", delim)
		}
		parts := strings.Split(m[5], delim)
		parts[1] = value
		return indent + prefix + "#!" + m[3] + ` "` + delim + strings.Join(parts, delim) + `"`, nil
	case "loadmodule":
		return indent + prefix + `loadmodule "` + s.Value + `"`, nil
	case "modparam":
		return indent + prefix + fmt.Sprintf(`modparam("%s", "%s", %s)`, s.Section, s.Name, quoteIfNeeded(value, typ)), nil
	case "core":
		m := kCoreRe.FindStringSubmatch(orig)
		_, comment := stripTrailingComment(m[4])
		line := indent + prefix + s.Name + "=" + quoteIfNeeded(value, typ)
		if comment != "" {
			line += " " + comment
		}
		return line, nil
	}
	return "", fmt.Errorf("unsupported setting kind %q", s.Kind)
}

// insert adds a new setting. Core parameters and defines go after the last
// unconditional setting of the same kind (or after the file's leading
// comment). A modparam goes after its module's loadmodule line, or after the
// module's last modparam in the same #!ifdef context as that line: it is
// outside conditional blocks unless the module itself is loaded conditionally,
// and then it is inside the same condition.
func (KamailioCfg) insert(lines []string, settings []Setting, ch Change) ([]string, error) {
	typ := ch.Type
	if typ == "" {
		_, typ = classifyValue(ch.Value)
		if typ == TypeRaw {
			typ = TypeString
		}
	}
	if strings.ContainsAny(ch.Value, "\n\r") {
		return nil, fmt.Errorf("value must be a single line")
	}
	if ch.Name == "" || strings.ContainsAny(ch.Name, " \t\"(),") || ch.Kind == "modparam" && (ch.Section == "" || strings.ContainsAny(ch.Section, " \t\"(),")) {
		return nil, fmt.Errorf("invalid setting name")
	}
	prefix := ""
	if !ch.Enabled {
		prefix = "#"
	}
	var line string
	switch ch.Kind {
	case "define":
		line = prefix + "#!define " + ch.Name
		if typ != TypeFlag && ch.Value != "" {
			line += " " + quoteIfNeeded(ch.Value, typ)
		}
	case "modparam":
		line = prefix + fmt.Sprintf(`modparam("%s", "%s", %s)`, ch.Section, ch.Name, quoteIfNeeded(ch.Value, typ))
	case "core":
		line = prefix + ch.Name + "=" + quoteIfNeeded(ch.Value, typ)
	case "loadmodule":
		line = prefix + `loadmodule "` + ch.Name + `.so"`
	case "substdef", "substdefs", "subst":
		// #!substdef "!NAME!value!g": the first delimiter not in the value.
		delim := ""
		for _, d := range []string{"!", "/", "#", "|", "%", "@"} {
			if !strings.Contains(ch.Value, d) && !strings.Contains(ch.Name, d) {
				delim = d
				break
			}
		}
		if delim == "" || strings.Contains(ch.Value, `"`) {
			return nil, fmt.Errorf("value can't be written as a substitution; use Advanced mode")
		}
		flags := "g"
		if ch.Kind == "subst" {
			flags = ""
		}
		line = prefix + "#!" + ch.Kind + ` "` + delim + ch.Name + delim + ch.Value + delim + flags + `"`
	default:
		return nil, fmt.Errorf("adding %q settings is done in Advanced mode", ch.Kind)
	}
	after := -1
	if ch.Kind == "modparam" {
		var load *Setting
		for i := range settings {
			s := &settings[i]
			if s.Kind == "loadmodule" && s.Name == ch.Section && (load == nil || !load.Enabled && s.Enabled) {
				load = s
			}
		}
		if load == nil || !load.Enabled {
			return nil, fmt.Errorf("module %q is not loaded in this file; load it first", ch.Section)
		}
		after = load.Line - 1
		for _, s := range settings {
			if s.Kind == "modparam" && s.Section == ch.Section && s.Line > load.Line && slices.Equal(s.Condition, load.Condition) {
				after = s.Line - 1
			}
		}
	} else {
		for _, s := range settings {
			if s.Kind == ch.Kind && len(s.Condition) == 0 {
				after = s.Line - 1
			}
		}
	}
	out := make([]string, 0, len(lines)+1)
	if after < 0 {
		// After a leading comment header, if any.
		i := 0
		for i < len(lines) {
			t := strings.TrimSpace(lines[i])
			if !(strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "#!") || strings.HasPrefix(t, "//")) {
				break
			}
			i++
		}
		out = append(out, lines[:i]...)
		out = append(out, line)
		return append(out, lines[i:]...), nil
	}
	out = append(out, lines[:after+1]...)
	out = append(out, line)
	return append(out, lines[after+1:]...), nil
}
