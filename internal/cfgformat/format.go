// Package cfgformat defines format-preserving parsers and editors for the
// config file formats EasyIMS manages (ADR-0014). Each format exposes a
// file's settings as a flat list, and edits single values in place so that
// comments, ordering and unknown content survive.
package cfgformat

import (
	"errors"
	"path/filepath"
	"strings"
)

// Value types.
const (
	TypeString = "string"
	TypeInt    = "int"
	TypeBool   = "bool"
	TypeFlag   = "flag" // present/absent (e.g. #!define WITH_TCP)
	TypeRaw    = "raw"  // expression the GUI can't interpret
)

// Setting is one configurable value found in a file.
type Setting struct {
	// Key identifies the setting within the file, e.g. "define:WITH_IPSEC",
	// "modparam:tm:fr_timer", "core:children", "yaml:hss.MCC", "ini:rtpengine.interface",
	// "redis:maxmemory", "env:ARGS". A setting found more than once gets
	// "#1", "#2"... on its later occurrences.
	Key string `json:"key"`
	// Kind groups settings: define, substdef, subst, core, modparam, loadmodule, yaml, ini, redis, env.
	Kind string `json:"kind"`
	// Section is a display group (module name, YAML parent, INI section,
	// redis.conf section banner).
	Section string `json:"section,omitempty"`
	// Name is the setting's own name.
	Name    string `json:"name"`
	Value   string `json:"value"`
	Type    string `json:"type"`
	Enabled bool   `json:"enabled"`
	Line    int    `json:"line"`
	// Condition lists enclosing preprocessor conditions, e.g. ["WITH_RX"].
	Condition []string `json:"condition,omitempty"`
	// Secret marks values replaced by a secret placeholder.
	Secret bool `json:"secret,omitempty"`
	// Comment is an inline or preceding comment, if any.
	Comment string `json:"comment,omitempty"`
	// Changed marks settings whose draft value or state differs from the
	// live file (set by the config engine).
	Changed bool `json:"changed,omitempty"`
	// New marks settings that exist only in the draft.
	New bool `json:"new,omitempty"`
	// Doc is the settings-catalog key documenting this setting, if any
	// (set by the config engine).
	Doc string `json:"doc,omitempty"`
	// Managed marks values projected from the IMS setup wizard (set by the
	// config engine from the catalog overlay).
	Managed bool `json:"managed,omitempty"`
	// NoToggle explains why the setting can't be switched off (commented
	// out) or back on from the settings view; empty when it can.
	NoToggle string `json:"no_toggle,omitempty"`
}

// Change sets a setting's value or enabled state.
type Change struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Enabled bool   `json:"enabled"`
	// Create adds the setting when the file doesn't contain it yet.
	Create bool `json:"create,omitempty"`
	// Section/Name/Kind are needed only with Create.
	Kind    string `json:"kind,omitempty"`
	Section string `json:"section,omitempty"`
	Name    string `json:"name,omitempty"`
	Type    string `json:"type,omitempty"`
	// Secret marks Value as a new secret value typed in the settings view.
	// The config engine stores it in the secret store and hands the format
	// only its «secret:NAME» placeholder.
	Secret bool `json:"secret,omitempty"`
}

// Format parses and edits one file format.
type Format interface {
	Name() string
	Parse(content string) ([]Setting, error)
	Apply(content string, changes []Change) (string, error)
}

// ErrUnknownSetting is returned when a change names a key the file lacks.
var ErrUnknownSetting = errors.New("setting not found in file")

// ForPath picks a format from the file path, or nil for plain text
// (Advanced mode only).
func ForPath(p string) Format {
	slash := filepath.ToSlash(p)
	base := filepath.Base(p)
	switch {
	case strings.HasPrefix(slash, "/etc/bind/") || strings.HasPrefix(base, "named.conf"):
		return nil // BIND's own syntax: Advanced mode only
	case strings.HasPrefix(slash, "/etc/chrony/"):
		return nil // chrony's "directive arguments" lines, not INI: Advanced mode only
	case strings.HasPrefix(slash, "/etc/default/"):
		return Env{}
	case base == "redis.conf" || strings.HasPrefix(slash, "/etc/redis/") && strings.HasSuffix(base, ".conf"):
		return Redis{}
	case strings.HasPrefix(slash, "/etc/asterisk/"):
		// The dialplan is code, not settings: Advanced mode only.
		if base == "extensions.conf" || !strings.HasSuffix(base, ".conf") {
			return nil
		}
		return Asterisk{}
	}
	switch ext := strings.ToLower(filepath.Ext(base)); ext {
	case ".cfg":
		return KamailioCfg{}
	case ".yaml", ".yml":
		return YAML{}
	case ".conf", ".ini", ".cnf":
		return INI{}
	}
	return nil
}

// LanguageFor returns the Monaco language id for a file.
func LanguageFor(p string) string {
	base := filepath.Base(p)
	switch strings.ToLower(filepath.Ext(base)) {
	case ".cfg":
		return "kamailio"
	case ".yaml", ".yml":
		return "yaml"
	case ".xml", ".xsd":
		return "xml"
	case ".conf", ".ini", ".cnf":
		return "ini"
	case ".service", ".socket", ".timer", ".network", ".netdev", ".link":
		return "ini"
	case ".nft":
		return "nftables"
	case ".zone", ".db":
		return "dns"
	case ".list":
		return "plaintext"
	}
	if base == "hosts" {
		return "hosts"
	}
	if strings.HasPrefix(filepath.ToSlash(p), "/etc/default/") {
		return "ini" // KEY=value lines with # comments
	}
	return "plaintext"
}
