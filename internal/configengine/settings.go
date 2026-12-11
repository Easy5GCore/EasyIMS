package configengine

import (
	"errors"
	"fmt"
	"strings"

	"github.com/paulmataruso/easyims/internal/catalog"
	"github.com/paulmataruso/easyims/internal/cfgformat"
)

// Secrets typed in the settings view. The value goes to the secret store;
// the draft gets only its «secret:NAME» placeholder, so plaintext never
// reaches the draft, revisions, diffs, logs or API responses. The agent puts
// the value in when it writes the live file.

// settingSecretName is the placeholder name for a secret set from the
// settings view: SecretName(component, path, key) with the setting key
// without its kind ("database.password", "requirepass"). When the live file
// already uses that name, the new value gets "<name>.new": every read of the
// live file stores the value it holds under its own names, which would
// otherwise overwrite the new value before it is applied.
func settingSecretName(component, path, key string, live []string) string {
	k := key
	if i := strings.Index(k, ":"); i >= 0 {
		k = k[i+1:]
	}
	if i := strings.LastIndex(k, "#"); i > 0 {
		k = k[:i]
	}
	n := SecretName(component, path, k)
	for _, p := range live {
		if p == n {
			return n + ".new"
		}
	}
	return n
}

// secretValueProblem rejects secret values that can't be written verbatim
// into the file's syntax, where the placeholder is replaced as plain text.
// The error never repeats the value.
func secretValueProblem(format, v string) error {
	if v == "" {
		return errors.New("type the secret's value")
	}
	if len(v) > 4096 {
		return errors.New("the secret is longer than 4096 characters")
	}
	bad := "\"'`\\«»"
	what := "quotes, backslashes, « », control characters"
	switch format {
	case "ini":
		bad += " \t#;"
		what += ", spaces, # or ;"
	case "redis":
		bad += " \t"
		what += " or spaces"
	case "env":
		bad += "$"
		what += " or $"
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(bad, r) {
			return fmt.Errorf("a secret in this file can't contain %s", what)
		}
	}
	return nil
}

// placeMariaDB puts a new MariaDB option, which the catalog keys under
// [mysqld] or [client], into the section of the same program the file
// already uses when it has no section of that name ([mariadbd], [mysql]...),
// rather than adding one.
func placeMariaDB(component, path string, ch cfgformat.Change, current []cfgformat.Setting) cfgformat.Change {
	if ch.Kind != "ini" || catalog.ProjectFor(component, path) != catalog.MariaDB {
		return ch
	}
	target := ""
	for _, s := range current {
		if s.Kind != "ini" {
			continue
		}
		if strings.EqualFold(s.Section, ch.Section) {
			return ch
		}
		sec := strings.ToLower(s.Section)
		if target == "" && catalog.MariaDBGroup(sec) == ch.Section && !strings.HasPrefix(sec, "galera") && !strings.HasPrefix(sec, "embedded") {
			target = s.Section
		}
	}
	if target != "" && ch.Key == "ini:"+ch.Section+"."+ch.Name {
		ch.Section = target
		ch.Key = "ini:" + target + "." + ch.Name
	}
	return ch
}

// settingsEdit applies settings-view changes to a file's draft content. It
// turns typed secrets into placeholders (returned in secrets, name -> value,
// for the caller to store), refuses edits of placeholders, and masks any
// secret value the edit would otherwise leave in plain text (for example a
// password typed into an ordinary field). live is the masked live content.
func settingsEdit(component, path string, f cfgformat.Format, content, live string, changes []cfgformat.Change) (string, map[string]string, error) {
	current, err := f.Parse(content)
	if err != nil {
		return "", nil, fmt.Errorf("the file can't be read as settings (%v); fix it in Advanced mode", err)
	}
	byKey := make(map[string]cfgformat.Setting, len(current))
	for _, s := range current {
		byKey[s.Key] = s
	}
	livePH := Placeholders(live)
	secrets := map[string]string{}
	out := make([]cfgformat.Change, len(changes))
	create := func(ch cfgformat.Change) (cfgformat.Change, error) {
		if _, exists := byKey[ch.Key]; !ch.Create || exists {
			return ch, nil
		}
		ch, err := completeCreate(component, path, ch)
		if err != nil {
			return ch, err
		}
		return placeMariaDB(component, path, ch, current), nil
	}
	for i, ch := range changes {
		if ch.Secret {
			if err := secretValueProblem(f.Name(), ch.Value); err != nil {
				return "", nil, fmt.Errorf("%s: %w", ch.Key, err)
			}
			plain := ch.Value
			ch.Value = "" // never handed to the format or echoed in errors
			if ch, err = create(ch); err != nil {
				return "", nil, err
			}
			name := settingSecretName(component, path, ch.Key, livePH)
			if ReservedSecret(name) {
				return "", nil, fmt.Errorf("%w: %s", ErrReservedSecret, name)
			}
			secrets[name] = plain
			ch.Value = "«secret:" + name + "»"
			ch.Secret = false
			if ch.Type == "" || ch.Type == cfgformat.TypeInt || ch.Type == cfgformat.TypeBool {
				ch.Type = cfgformat.TypeString
			}
			out[i] = ch
			continue
		}
		if strings.Contains(ch.Value, "«secret:") {
			// Only an unchanged placeholder may pass (switching a secret
			// setting on or off sends its current value).
			if cur, ok := byKey[ch.Key]; !ok || ch.Create || cur.Value != ch.Value {
				return "", nil, errors.New("secret placeholders can't be edited here; use the setting's Change button")
			}
		}
		if ch, err = create(ch); err != nil {
			return "", nil, err
		}
		out[i] = ch
	}
	next, err := f.Apply(content, out)
	if err != nil {
		return "", nil, err
	}
	taken := map[string]bool{}
	for _, p := range livePH {
		taken[p] = true
	}
	for n := range secrets {
		taken[n] = true
	}
	masked, found := mask(component, path, next, func(n string) bool { return taken[n] })
	for n, v := range found {
		secrets[n] = v
	}
	if err := checkPlaceholders(masked); err != nil {
		return "", nil, err
	}
	return masked, secrets, nil
}
