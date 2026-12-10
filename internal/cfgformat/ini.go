package cfgformat

import (
	"fmt"
	"regexp"
	"strings"
)

// INI handles "[section]" / "key = value" files (rtpengine.conf, MariaDB
// .cnf, systemd units, redis-style "key value" is not covered).
type INI struct{}

// Name implements Format.
func (INI) Name() string { return "ini" }

var (
	iniSectionRe = regexp.MustCompile(`^\s*\[([^\]]+)\]\s*$`)
	iniKVRe      = regexp.MustCompile(`^(\s*)([#;]\s*)?([A-Za-z0-9_.\-]+)(\s*=\s*)(.*?)\s*$`)
)

// Parse implements Format.
func (INI) Parse(content string) ([]Setting, error) {
	section := ""
	var out []Setting
	count := map[string]int{}
	for i, l := range strings.Split(content, "\n") {
		if m := iniSectionRe.FindStringSubmatch(l); m != nil {
			section = strings.TrimSpace(m[1])
			continue
		}
		m := iniKVRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		disabled := m[2] != ""
		if disabled && strings.Contains(m[5], " ") && !strings.Contains(m[5], ",") && len(strings.Fields(m[5])) > 3 {
			continue // probably prose in a comment
		}
		val, typ := classifyValue(m[5])
		if typ == TypeFlag {
			typ = TypeString
		}
		if typ == TypeRaw {
			typ = TypeString
		}
		key := "ini:" + section + "." + m[3]
		if n := count[key]; n > 0 {
			key = fmt.Sprintf("%s#%d", key, n)
		}
		count["ini:"+section+"."+m[3]]++
		out = append(out, Setting{Key: key, Kind: "ini", Section: section, Name: m[3], Value: val, Type: typ,
			Enabled: !disabled, Line: i + 1})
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
			content = n.insert(lines, ch)
			continue
		}
		idx := target.Line - 1
		m := iniKVRe.FindStringSubmatch(lines[idx])
		prefix := ""
		if !ch.Enabled {
			prefix = "# "
		}
		val := ch.Value
		if strings.HasPrefix(strings.TrimSpace(m[5]), `"`) {
			val = `"` + strings.ReplaceAll(val, `"`, `\"`) + `"`
		}
		lines[idx] = m[1] + prefix + m[3] + m[4] + val
		content = strings.Join(lines, "\n")
	}
	return content, nil
}

func (INI) insert(lines []string, ch Change) string {
	line := ch.Name + " = " + ch.Value
	if !ch.Enabled {
		line = "# " + line
	}
	section := ""
	last := -1
	sectionStart := -1
	for i, l := range lines {
		if m := iniSectionRe.FindStringSubmatch(l); m != nil {
			section = strings.TrimSpace(m[1])
			if section == ch.Section {
				sectionStart = i
			}
			continue
		}
		if section == ch.Section && iniKVRe.MatchString(l) && !strings.HasPrefix(strings.TrimSpace(l), "#") {
			last = i
		}
	}
	switch {
	case last >= 0:
	case sectionStart >= 0:
		last = sectionStart
	default:
		lines = append(lines, "", "["+ch.Section+"]", line)
		return strings.Join(lines, "\n")
	}
	out := append([]string{}, lines[:last+1]...)
	out = append(out, line)
	out = append(out, lines[last+1:]...)
	return strings.Join(out, "\n")
}
