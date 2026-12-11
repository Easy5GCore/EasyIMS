package cfgformat

import (
	"fmt"
	"regexp"
	"strings"
)

// INI handles "[section]" / "key = value" files (rtpengine.conf, MariaDB
// .cnf, Grafana, systemd-resolved drop-ins). A key without a value inside a
// section ("skip-name-resolve" in a MariaDB option file) is a flag setting.
type INI struct{}

// Name implements Format.
func (INI) Name() string { return "ini" }

var (
	iniSectionRe = regexp.MustCompile(`^\s*\[([^\]]+)\]\s*$`)
	iniKVRe      = regexp.MustCompile(`^(\s*)([#;]\s*)?([A-Za-z0-9_.\-]+)(\s*=\s*)(.*?)\s*$`)
	// A bare option name: "skip-name-resolve" or, disabled, "#skip-name-resolve".
	iniBareRe     = regexp.MustCompile(`^(\s*)([#;]\s*)?([A-Za-z0-9_.\-]+)\s*$`)
	iniNameOK     = regexp.MustCompile(`^[A-Za-z0-9_.\-]+$`)
	iniSectionBad = "[]\n\r"
)

// Parse implements Format.
func (INI) Parse(content string) ([]Setting, error) {
	section := ""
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
	for i, l := range strings.Split(content, "\n") {
		if m := iniSectionRe.FindStringSubmatch(l); m != nil {
			section = strings.TrimSpace(m[1])
			continue
		}
		if m := iniKVRe.FindStringSubmatch(l); m != nil {
			disabled := m[2] != ""
			if disabled && strings.Contains(m[5], " ") && !strings.Contains(m[5], ",") && len(strings.Fields(m[5])) > 3 {
				continue // probably prose in a comment
			}
			val, typ := classifyValue(m[5])
			if typ == TypeFlag || typ == TypeRaw {
				typ = TypeString
			}
			add(Setting{Key: "ini:" + section + "." + m[3], Kind: "ini", Section: section, Name: m[3], Value: val, Type: typ,
				Enabled: !disabled, Line: i + 1})
			continue
		}
		if m := iniBareRe.FindStringSubmatch(l); m != nil && section != "" {
			disabled := m[2] != ""
			// A commented single word is a disabled option only when it
			// looks like one ("#skip-name-resolve", not "# Logging").
			if disabled && !strings.ContainsAny(m[3], "-_") {
				continue
			}
			add(Setting{Key: "ini:" + section + "." + m[3], Kind: "ini", Section: section, Name: m[3], Type: TypeFlag,
				Enabled: !disabled, Line: i + 1})
		}
	}
	return out, nil
}

// Apply implements Format.
func (n INI) Apply(content string, changes []Change) (string, error) {
	for _, ch := range changes {
		settings, err := n.Parse(content)
		if err != nil {
			return "", err
		}
		lines := strings.Split(content, "\n")
		if strings.ContainsAny(ch.Value, "\n\r") {
			return "", fmt.Errorf("%s: value must be a single line", ch.Key)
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
			if content, err = n.insert(lines, ch); err != nil {
				return "", fmt.Errorf("%s: %w", ch.Key, err)
			}
			continue
		}
		idx := target.Line - 1
		prefix := ""
		if !ch.Enabled {
			prefix = "# "
		}
		if target.Type == TypeFlag {
			m := iniBareRe.FindStringSubmatch(lines[idx])
			line := m[1] + prefix + m[3]
			if ch.Value != "" {
				line += " = " + ch.Value
			}
			lines[idx] = line
			content = strings.Join(lines, "\n")
			continue
		}
		m := iniKVRe.FindStringSubmatch(lines[idx])
		val := ch.Value
		if strings.HasPrefix(strings.TrimSpace(m[5]), `"`) {
			val = `"` + strings.ReplaceAll(val, `"`, `\"`) + `"`
		}
		lines[idx] = m[1] + prefix + m[3] + m[4] + val
		content = strings.Join(lines, "\n")
	}
	return content, nil
}

// insert adds a new "name = value" line (a bare "name" for flags) after
// the last setting of its section, creating the section at the end of the
// file when it doesn't exist. Settings without a section go before the
// first section header.
func (INI) insert(lines []string, ch Change) (string, error) {
	if !iniNameOK.MatchString(ch.Name) {
		return "", fmt.Errorf("invalid setting name %q", ch.Name)
	}
	if strings.ContainsAny(ch.Section, iniSectionBad) || strings.TrimSpace(ch.Section) != ch.Section {
		return "", fmt.Errorf("invalid section name %q", ch.Section)
	}
	line := ch.Name + " = " + ch.Value
	if ch.Type == TypeFlag && ch.Value == "" {
		line = ch.Name
	}
	if !ch.Enabled {
		line = "# " + line
	}
	section := ""
	last := -1
	sectionStart := -1
	firstSection := -1
	for i, l := range lines {
		if m := iniSectionRe.FindStringSubmatch(l); m != nil {
			section = strings.TrimSpace(m[1])
			if firstSection < 0 {
				firstSection = i
			}
			if section == ch.Section && sectionStart < 0 {
				sectionStart = i
			}
			continue
		}
		t := strings.TrimSpace(l)
		if section == ch.Section && t != "" && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, ";") &&
			(iniKVRe.MatchString(l) || iniBareRe.MatchString(l)) {
			last = i
		}
	}
	insertAt := -1
	switch {
	case last >= 0:
		insertAt = last + 1
	case sectionStart >= 0:
		insertAt = sectionStart + 1
	case ch.Section == "" && firstSection >= 0:
		insertAt = firstSection
		line += "\n"
	case ch.Section == "":
		insertAt = len(lines)
		for insertAt > 0 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
	default:
		end := len(lines)
		for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
			end--
		}
		out := append([]string{}, lines[:end]...)
		if end > 0 {
			out = append(out, "")
		}
		out = append(out, "["+ch.Section+"]", line)
		out = append(out, lines[end:]...)
		if end == len(lines) {
			out = append(out, "")
		}
		return strings.Join(out, "\n"), nil
	}
	out := append([]string{}, lines[:insertAt]...)
	out = append(out, line)
	out = append(out, lines[insertAt:]...)
	return strings.Join(out, "\n"), nil
}
