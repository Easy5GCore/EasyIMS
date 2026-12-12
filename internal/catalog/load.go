package catalog

import (
	"bytes"
	"compress/gzip"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/goccy/go-yaml"

	"github.com/paulmataruso/easyims/internal/secretkey"
)

//go:embed data/*.json.gz
var dataFS embed.FS

//go:embed overlay.yaml
var overlayYAML []byte

// Project names.
const (
	Kamailio  = "kamailio"
	PyHSS     = "pyhss"
	Rtpengine = "rtpengine"
	Redis     = "redis"
	MariaDB   = "mariadb"
)

// MariaDB option groups: the server reads [mysqld], [server], [mariadb],
// [mariadbd], [galera] and their "-<version>" variants alike; the client
// reads [client], [mysql], [mariadb-client], [client-mariadb]. The catalog
// keys server options under [mysqld] and client options under [client].
var (
	mariadbServerGroups = []string{"mysqld", "server", "mariadb", "mariadbd", "galera", "embedded"}
	mariadbClientGroups = []string{"client", "mysql", "mariadb-client", "client-mariadb", "client-server"}
)

// MariaDBGroup maps an option-file section to "mysqld", "client" or "".
func MariaDBGroup(section string) string {
	s := strings.ToLower(strings.TrimSpace(section))
	for _, g := range mariadbClientGroups {
		if s == g {
			return "client"
		}
	}
	for _, g := range mariadbServerGroups {
		if s == g || strings.HasPrefix(s, g+"-") && len(s) > len(g)+1 && s[len(g)+1] >= '0' && s[len(g)+1] <= '9' {
			return "mysqld"
		}
	}
	return ""
}

// canonical maps a setting key of a project's files to the form its catalog
// keys use: MariaDB accepts '-' and '_' alike and prefixes such as "loose-"
// or "skip-", and reads one option from several sections; Redis directives
// are case-insensitive.
func (p *Project) canonical(k string) []string {
	switch p.Name {
	case Redis:
		return []string{strings.ToLower(k)}
	case MariaDB:
		rest, ok := strings.CutPrefix(k, "ini:")
		if !ok {
			return []string{k}
		}
		dot := strings.Index(rest, ".")
		if dot < 0 {
			return []string{k}
		}
		group := MariaDBGroup(rest[:dot])
		if group == "" {
			return []string{k}
		}
		name := strings.ToLower(strings.ReplaceAll(rest[dot+1:], "_", "-"))
		out := []string{"ini:" + group + "." + name}
		for _, pre := range []string{"loose-", "skip-", "disable-", "enable-", "maximum-"} {
			if n, ok := strings.CutPrefix(name, pre); ok {
				out = append(out, "ini:"+group+"."+n)
			}
		}
		return out
	}
	return []string{k}
}

// Project is the catalog of one upstream project.
type Project struct {
	Name    string   `json:"name"`
	Title   string   `json:"title"`
	Version string   `json:"version"`
	Sources []string `json:"sources"`
	Entries []Entry  `json:"entries"`

	byKey    map[string]int            // entries without roles
	byRole   map[string]map[string]int // role -> key -> entry (overlay defines)
	alias    map[string]string
	byModule map[string][]int
}

// Catalog is the merged catalog of every project plus the overlay.
type Catalog struct {
	projects map[string]*Project
	// managed[component][key] marks keys projected by the IMS setup wizard.
	managed map[string]map[string]bool
}

var defaultCatalog struct {
	once sync.Once
	c    *Catalog
	err  error
}

// Default returns the embedded catalog.
func Default() (*Catalog, error) {
	defaultCatalog.once.Do(func() {
		data := map[string][]byte{}
		files, err := dataFS.ReadDir("data")
		if err != nil {
			defaultCatalog.err = err
			return
		}
		for _, f := range files {
			b, err := dataFS.ReadFile("data/" + f.Name())
			if err != nil {
				defaultCatalog.err = err
				return
			}
			data[strings.TrimSuffix(f.Name(), ".json.gz")] = b
		}
		defaultCatalog.c, defaultCatalog.err = New(data, overlayYAML)
	})
	return defaultCatalog.c, defaultCatalog.err
}

// overlay is the hand-maintained correction file.
type overlay struct {
	// Corrections replace fields of generated entries: project -> key -> fields.
	Corrections map[string]map[string]map[string]any `yaml:"corrections"`
	// Entries adds settings the upstream sources don't describe (the routing
	// scripts' #!define switches): project -> entries (Entry fields).
	Entries map[string][]map[string]any `yaml:"entries"`
	// Managed lists, per component, the keys the IMS setup wizard projects.
	Managed map[string][]string `yaml:"managed"`
}

// New builds a catalog from gzipped DataFiles (project -> bytes) and an
// overlay document.
func New(data map[string][]byte, overlayDoc []byte) (*Catalog, error) {
	c := &Catalog{projects: map[string]*Project{}, managed: map[string]map[string]bool{}}
	for name, gz := range data {
		zr, err := gzip.NewReader(bytes.NewReader(gz))
		if err != nil {
			return nil, fmt.Errorf("catalog %s: %w", name, err)
		}
		raw, err := io.ReadAll(zr)
		if err != nil {
			return nil, fmt.Errorf("catalog %s: %w", name, err)
		}
		var df DataFile
		if err := json.Unmarshal(raw, &df); err != nil {
			return nil, fmt.Errorf("catalog %s: %w", name, err)
		}
		c.projects[name] = &Project{Name: name, Title: df.Project + " " + df.Version, Version: df.Version, Sources: df.Sources, Entries: df.Entries}
	}
	var ov overlay
	if len(overlayDoc) > 0 {
		if err := yaml.Unmarshal(overlayDoc, &ov); err != nil {
			return nil, fmt.Errorf("catalog overlay: %w", err)
		}
	}
	for proj, es := range ov.Entries {
		p := c.projects[proj]
		if p == nil {
			return nil, fmt.Errorf("catalog overlay: unknown project %q", proj)
		}
		for _, raw := range es {
			var e Entry
			b, err := json.Marshal(raw)
			if err == nil {
				err = json.Unmarshal(b, &e)
			}
			if err != nil || e.Key == "" {
				return nil, fmt.Errorf("catalog overlay: %s: bad entry %v", proj, raw)
			}
			if e.Kind == "" || e.Name == "" {
				kind, name, _ := strings.Cut(e.Key, ":")
				if e.Kind == "" {
					e.Kind = kind
				}
				if e.Name == "" {
					e.Name = name
				}
			}
			if e.Impact == "" {
				e.Impact = ImpactRestart
			}
			if e.Source == "" {
				e.Source = "EasyIMS overlay"
			}
			p.Entries = append(p.Entries, e)
		}
	}
	for _, p := range c.projects {
		p.index()
	}
	for proj, fixes := range ov.Corrections {
		p := c.projects[proj]
		if p == nil {
			return nil, fmt.Errorf("catalog overlay: unknown project %q", proj)
		}
		for key, fields := range fixes {
			i, ok := p.byKey[key]
			if !ok {
				return nil, fmt.Errorf("catalog overlay: %s: no entry %q to correct", proj, key)
			}
			if err := patch(&p.Entries[i], fields); err != nil {
				return nil, fmt.Errorf("catalog overlay: %s %s: %w", proj, key, err)
			}
		}
	}
	for comp, keys := range ov.Managed {
		m := map[string]bool{}
		for _, k := range keys {
			m[k] = true
		}
		c.managed[comp] = m
	}
	return c, nil
}

// patch overwrites the entry's fields named in the correction.
func patch(e *Entry, fields map[string]any) error {
	cur, err := json.Marshal(e)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal(cur, &m); err != nil {
		return err
	}
	for k, v := range fields {
		if v == nil {
			delete(m, k)
			continue
		}
		m[k] = v
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	var out Entry
	if err := json.Unmarshal(b, &out); err != nil {
		return err
	}
	if out.Key != e.Key {
		return fmt.Errorf("corrections can't change the key")
	}
	*e = out
	return nil
}

func (p *Project) index() {
	// A setting named after a secret but about one (a format, a length,
	// a lifetime: MariaDB's max-password-errors) is not a secret, however
	// the generator marked it.
	for i := range p.Entries {
		if p.Entries[i].Secret && secretkey.Excluded(p.Entries[i].Name) {
			p.Entries[i].Secret = false
		}
	}
	sort.SliceStable(p.Entries, func(i, j int) bool { return p.Entries[i].Key < p.Entries[j].Key })
	p.byKey = make(map[string]int, len(p.Entries))
	p.byRole = map[string]map[string]int{}
	p.alias = map[string]string{}
	p.byModule = map[string][]int{}
	for i, e := range p.Entries {
		if len(e.Roles) > 0 {
			for _, r := range e.Roles {
				if p.byRole[r] == nil {
					p.byRole[r] = map[string]int{}
				}
				p.byRole[r][e.Key] = i
			}
			continue
		}
		p.byKey[e.Key] = i
		switch e.Kind {
		case "modparam":
			p.byModule[e.Section] = append(p.byModule[e.Section], i)
		case "loadmodule":
			if _, ok := p.byModule[e.Name]; !ok {
				p.byModule[e.Name] = nil
			}
		}
	}
	for _, e := range p.Entries {
		for _, a := range e.Aliases {
			ak := e.Kind + ":" + a
			if _, taken := p.byKey[ak]; !taken {
				p.alias[ak] = e.Key
			}
		}
	}
}

// SecretNames lists the names of the project's secret settings.
func (p *Project) SecretNames() []string {
	var out []string
	for _, e := range p.Entries {
		if e.Secret {
			out = append(out, e.Name)
			out = append(out, e.Aliases...)
		}
	}
	return out
}

// Project returns a project's catalog, or nil.
func (c *Catalog) Project(name string) *Project { return c.projects[name] }

// Projects lists the project names.
func (c *Catalog) Projects() []string {
	out := make([]string, 0, len(c.projects))
	for n := range c.projects {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Lookup returns the entry documenting a setting key (as produced by
// cfgformat) for a component, resolving duplicates ("core:listen#1"), YAML
// list items ("yaml:hss.bind_ip[0]") and aliases ("core:mpath").
func (p *Project) Lookup(component, settingKey string) (Entry, bool) {
	i := p.resolve(component, settingKey)
	if i < 0 {
		return Entry{}, false
	}
	return p.Entries[i], true
}

// Resolve maps a setting key to its catalog key, or "".
func (p *Project) Resolve(component, settingKey string) string {
	if i := p.resolve(component, settingKey); i >= 0 {
		return p.Entries[i].Key
	}
	return ""
}

func (p *Project) resolve(component, settingKey string) int {
	k := settingKey
	if i := strings.LastIndex(k, "#"); i > 0 {
		k = k[:i]
	}
	if strings.HasPrefix(k, "yaml:") {
		if i := strings.Index(k, "["); i > 0 {
			k = k[:i]
		}
	}
	if i, ok := p.byRole[component][k]; ok {
		return i
	}
	for _, c := range p.canonical(k) {
		if i, ok := p.byKey[c]; ok {
			return i
		}
		if a, ok := p.alias[c]; ok {
			return p.byKey[a]
		}
	}
	// Kamailio custom global parameters: "core:group.variable".
	if strings.HasPrefix(k, "core:") && strings.Contains(k, ".") {
		if i, ok := p.byKey["core:group.variable"]; ok {
			return i
		}
	}
	return -1
}

// For returns the entries visible to a component: every upstream entry plus
// the overlay entries for that component's role.
func (p *Project) For(component string) []Entry {
	out := make([]Entry, 0, len(p.byKey)+len(p.byRole[component]))
	for _, e := range p.Entries {
		if len(e.Roles) == 0 || slices.Contains(e.Roles, component) {
			out = append(out, e)
		}
	}
	return out
}

// Module returns the modparam entries of a Kamailio module.
func (p *Project) Module(name string) []Entry {
	idx := p.byModule[name]
	out := make([]Entry, len(idx))
	for i, j := range idx {
		out[i] = p.Entries[j]
	}
	return out
}

// Modules lists the Kamailio modules (with or without parameters).
func (p *Project) Modules() []string {
	out := make([]string, 0, len(p.byModule))
	for m := range p.byModule {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// Search returns the component's entries whose name, module, aliases or
// description contain every word of the query (case-insensitive), best
// matches (name hits) first.
func (p *Project) Search(component, query string, limit int) []Entry {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return nil
	}
	type hit struct {
		i     int
		score int
	}
	var hits []hit
	for i, e := range p.Entries {
		if len(e.Roles) > 0 && !slices.Contains(e.Roles, component) {
			continue
		}
		name := strings.ToLower(e.Name + " " + e.Section + " " + strings.Join(e.Aliases, " "))
		desc := strings.ToLower(e.Description)
		score := 0
		ok := true
		for _, w := range words {
			switch {
			case strings.ToLower(e.Name) == w:
				score += 10
			case strings.Contains(name, w):
				score += 4
			case strings.Contains(desc, w):
				score++
			default:
				ok = false
			}
			if !ok {
				break
			}
		}
		if ok {
			hits = append(hits, hit{i, score})
		}
	}
	sort.SliceStable(hits, func(a, b int) bool { return hits[a].score > hits[b].score })
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]Entry, len(hits))
	for i, h := range hits {
		out[i] = p.Entries[h.i]
	}
	return out
}

// Managed reports whether the IMS setup wizard projects the key into the
// component's files.
func (c *Catalog) Managed(component, catalogKey string) bool {
	return c.managed[component][catalogKey]
}

// ProjectFor returns the catalog project documenting a managed file, or "".
func ProjectFor(component, filePath string) string {
	base := path.Base(filePath)
	switch {
	case strings.HasSuffix(base, ".cfg"):
		return Kamailio
	case base == "config.yaml" && (component == "pyhss" || strings.HasPrefix(filePath, "/etc/pyhss/")):
		return PyHSS
	case base == "rtpengine.conf":
		return Rtpengine
	case base == "redis.conf" && (component == "redis" || strings.HasPrefix(filePath, "/etc/redis/")):
		return Redis
	case strings.HasSuffix(base, ".cnf") && (component == "mariadb" || strings.HasPrefix(filePath, "/etc/mysql/")):
		return MariaDB
	}
	return ""
}
