package cfgformat

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// Asterisk parses Asterisk's own .conf syntax (/etc/asterisk). It looks like
// INI, but ";" starts a comment anywhere on a line ("\;" is a literal
// semicolon), a setting is "name = value" or "name => value", a section
// header may carry template marks ("[name](!)", "[name](tpl1,tpl2)"),
// ";-- ... --;" is a block comment and "#include"/"#exec" are directives.
//
// A setting's comment, which is the comment block right above it plus the text
// after its value and the indented comment lines that continue it, becomes
// Setting.Comment, so Value is the value alone ("no", not "no ; This option,
// if enabled, will"). Settings inside a commented-out section (";[name]"
// followed by ";type=..." lines, as the stock sample files have) are sample
// text, not settings: enabling one would land it in the wrong section.
//
// Keys and Name() are the INI ones ("ini:section.name", "ini"), so secret
// masking, the catalog overlay and value checks treat both alike.
type Asterisk struct{}

// Name implements Format.
func (Asterisk) Name() string { return "ini" }

var (
	astSectionRe      = regexp.MustCompile(`^\s*\[([^\]]+)\]\s*(\([^)]*\))?\s*(;.*)?$`)
	astGhostSectionRe = regexp.MustCompile(`^\s*;+\s*\[([^\]]+)\]\s*(\([^)]*\))?\s*(;.*)?$`)
	astKVRe           = regexp.MustCompile(`^(\s*)(;+\s*)?([A-Za-z0-9_.\-]+)(\s*=>?\s*)(.*)$`)
)

// astSplit splits what follows "name =" into the raw value (escapes kept)
// and the tail: the whitespace before an unescaped ";" and everything after.
func astSplit(s string) (raw, tail string) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case ';':
			v := s[:i]
			trimmed := strings.TrimRightFunc(v, unicode.IsSpace)
			return trimmed, s[len(trimmed):]
		}
	}
	return strings.TrimRightFunc(s, unicode.IsSpace), ""
}

// astUnescape and astEscape convert between the file's "\;" and a plain ";".
func astUnescape(s string) string { return strings.ReplaceAll(s, `\;`, ";") }
func astEscape(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, `\;`, ";"), ";", `\;`)
}

// astCommentText is a comment line's text without its ";" marks, or "" for
// an empty comment line or a rule (";=====").
func astCommentText(s string) string {
	t := strings.TrimSpace(s)
	t = strings.TrimLeft(t, ";")
	t = strings.TrimSuffix(strings.TrimPrefix(t, "--"), "--")
	t = strings.TrimSpace(t)
	if strings.Trim(t, "=-*#~_+. ") == "" {
		return ""
	}
	return strings.Join(strings.Fields(t), " ")
}

func astCommentOnly(s string) bool {
	t := strings.TrimSpace(s)
	return strings.HasPrefix(t, ";") && !strings.HasPrefix(t, ";--")
}

// astIndent is a line's indentation width, a tab counting as 8.
func astIndent(s string) int {
	w := 0
	for _, r := range s {
		switch r {
		case ' ':
			w++
		case '\t':
			w += 8 - w%8
		default:
			return w
		}
	}
	return w
}

// astProse reports whether a commented "word = text" line is prose rather
// than a disabled setting: "; Defaults are 5000 and 31000" never matched,
// but "; Note = this is how you would do it" does.
func astProse(raw string) bool {
	v := strings.TrimSpace(raw)
	return strings.Contains(v, " ") && !strings.ContainsAny(v, ",|/\"<") && len(strings.Fields(v)) > 3
}

// astReflow joins comment lines into readable text: wrapped lines become one
// paragraph, empty comment lines separate paragraphs, and list items and
// examples keep their own line.
func astReflow(lines []string) string {
	var paras []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			paras = append(paras, cur.String())
			cur.Reset()
		}
	}
	listItem := regexp.MustCompile(`^([-*•]|\d+[.)]|[a-z][.)]|e\.g\.|Example|Ex:)\s`)
	for _, l := range lines {
		if l == "" {
			flush()
			continue
		}
		if cur.Len() > 0 {
			if listItem.MatchString(l) || strings.Contains(l, "=") && !strings.Contains(l, " ") {
				cur.WriteString("\n")
			} else {
				cur.WriteString(" ")
			}
		}
		cur.WriteString(l)
	}
	flush()
	return strings.Join(paras, "\n\n")
}

// Parse implements Format.
func (Asterisk) Parse(content string) ([]Setting, error) {
	lines := strings.Split(content, "\n")
	section, ghost, inBlock := "", false, false
	var out []Setting
	var above []string // the comment block right above the next setting
	count := map[string]int{}
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimSpace(l)
		switch {
		case inBlock:
			if strings.Contains(t, "--;") {
				inBlock = false
			}
			continue
		case strings.HasPrefix(t, ";--"):
			inBlock = !strings.Contains(t[3:], "--;")
			above = nil
			continue
		case t == "", strings.HasPrefix(t, "#"):
			above = nil
			continue
		}
		if m := astSectionRe.FindStringSubmatch(l); m != nil {
			section, ghost, above = strings.TrimSpace(m[1]), false, nil
			continue
		}
		if astGhostSectionRe.MatchString(l) {
			ghost, above = true, nil
			continue
		}
		m := astKVRe.FindStringSubmatch(l)
		disabled := m != nil && m[2] != ""
		var raw, tail string
		if m != nil {
			raw, tail = astSplit(m[5])
		}
		if m == nil || disabled && (ghost || astProse(raw)) {
			if astCommentOnly(l) {
				above = append(above, astCommentText(l))
			}
			continue
		}
		if ghost && !disabled {
			// A live line under a commented-out header still belongs to the
			// last real section, as Asterisk reads it.
			ghost = false
		}
		lineNo := i + 1
		comment := append([]string{}, above...)
		above = nil
		if c := astCommentText(tail); c != "" {
			comment = append(comment, "", c)
		}
		// Indented comment lines below continue the setting's comment.
		for indent := astIndent(l); i+1 < len(lines); i++ {
			n := lines[i+1]
			if !astCommentOnly(n) || astIndent(n) <= indent || astGhostSectionRe.MatchString(n) {
				break
			}
			if c := astCommentText(n); c != "" {
				comment = append(comment, c)
			}
		}
		val := astUnescape(raw)
		_, typ := classifyValue(raw)
		if typ == TypeFlag || typ == TypeRaw {
			typ = TypeString
		}
		base := "ini:" + section + "." + m[3]
		key := base
		if n := count[base]; n > 0 {
			key = fmt.Sprintf("%s#%d", base, n)
		}
		count[base]++
		out = append(out, Setting{Key: key, Kind: "ini", Section: section, Name: m[3], Value: val, Type: typ,
			Enabled: !disabled, Line: lineNo, Comment: strings.TrimSpace(astReflow(comment))})
	}
	return out, nil
}

// Apply implements Format. An edit changes the value (or the leading ";")
// and keeps the line's comment as it was.
func (a Asterisk) Apply(content string, changes []Change) (string, error) {
	for _, ch := range changes {
		if strings.ContainsAny(ch.Value, "\n\r") {
			return "", fmt.Errorf("%s: value must be a single line", ch.Key)
		}
		settings, err := a.Parse(content)
		if err != nil {
			return "", err
		}
		lines := strings.Split(content, "\n")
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
			if content, err = a.insert(lines, ch); err != nil {
				return "", fmt.Errorf("%s: %w", ch.Key, err)
			}
			continue
		}
		idx := target.Line - 1
		m := astKVRe.FindStringSubmatch(lines[idx])
		_, tail := astSplit(m[5])
		prefix := ""
		if !ch.Enabled {
			prefix = ";"
		}
		val := astEscape(ch.Value)
		if tail != "" && !strings.HasPrefix(tail, " ") && !strings.HasPrefix(tail, "\t") {
			tail = " " + tail
		}
		lines[idx] = m[1] + prefix + m[3] + m[4] + val + tail
		content = strings.Join(lines, "\n")
	}
	return content, nil
}

// insert adds "name = value" after the last setting of the section (its last
// occurrence, for a name pjsip.conf repeats per object type), or a new
// section at the end of the file.
func (Asterisk) insert(lines []string, ch Change) (string, error) {
	if !iniNameOK.MatchString(ch.Name) {
		return "", fmt.Errorf("invalid setting name %q", ch.Name)
	}
	if strings.ContainsAny(ch.Section, iniSectionBad+";") || strings.TrimSpace(ch.Section) != ch.Section {
		return "", fmt.Errorf("invalid section name %q", ch.Section)
	}
	line := ch.Name + " = " + astEscape(ch.Value)
	if !ch.Enabled {
		line = ";" + line
	}
	section, insertAt, firstSection := "", -1, -1
	for i, l := range lines {
		if m := astSectionRe.FindStringSubmatch(l); m != nil {
			section = strings.TrimSpace(m[1])
			if firstSection < 0 {
				firstSection = i
			}
			if section == ch.Section {
				insertAt = i + 1
			}
			continue
		}
		t := strings.TrimSpace(l)
		if section == ch.Section && t != "" && !strings.HasPrefix(t, ";") && !strings.HasPrefix(t, "#") && astKVRe.MatchString(l) {
			insertAt = i + 1
		}
	}
	switch {
	case insertAt >= 0 && (ch.Section != "" || firstSection < 0 || insertAt <= firstSection):
	case ch.Section == "" && firstSection >= 0:
		insertAt = firstSection
		line += "\n"
	case ch.Section == "":
		insertAt = 0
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
