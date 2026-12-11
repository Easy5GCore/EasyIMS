package catalog

import (
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/paulmataruso/easyims/internal/cfgformat"
)

// FileSettings is one parsed file of a component.
type FileSettings struct {
	Path     string
	Settings []cfgformat.Setting
}

// MergeInput describes the file whose settings are merged with the catalog.
type MergeInput struct {
	Component string
	// Path is the file being shown.
	Path string
	// Entry is the component's main file (e.g. kamailio_pcscf.cfg), if any.
	Entry string
	// Files are all parsed files of the component documented by the same
	// project, including Path. A Kamailio instance spans several files: a
	// setting set in any of them is not "unset".
	Files []FileSettings
	// AllModules also lists the parameters of Kamailio modules the
	// component doesn't load (they can't be added until the module is).
	AllModules bool
}

// FileCatalog is the catalog view of one file.
type FileCatalog struct {
	Project string `json:"project"`
	Title   string `json:"title"`
	// Home is true when settings that are not set anywhere are listed in
	// this file (where they would be added).
	Home bool `json:"home"`
	// Modules lists Kamailio modules: the loaded ones, plus all documented
	// ones with AllModules.
	Modules []ModuleState `json:"modules,omitempty"`
	// Unset lists the catalog settings this file can show although it
	// doesn't set them.
	Unset []UnsetItem `json:"unset"`
}

// ModuleState is a Kamailio module and where it is loaded.
type ModuleState struct {
	Name   string `json:"name"`
	Loaded bool   `json:"loaded"`
	// File loads the module (empty when not loaded).
	File      string   `json:"file,omitempty"`
	Condition []string `json:"condition,omitempty"`
	// Here is true when this file loads the module (its parameters are
	// added here).
	Here   bool `json:"here,omitempty"`
	Params int  `json:"params"`
}

// UnsetItem is a catalog setting that the file doesn't set.
type UnsetItem struct {
	Key string `json:"key"`
	// SetIn names another file of the component that sets it.
	SetIn   string `json:"set_in,omitempty"`
	Managed bool   `json:"managed,omitempty"`
	// Addable is true when the GUI can add the setting to this file.
	Addable bool `json:"addable"`
	// Reason explains why it can't be added.
	Reason string `json:"reason,omitempty"`
}

// Merge annotates the file's settings with their catalog keys and managed
// flags, and lists the catalog settings that are not set. Settings that no
// file of the component sets are listed in their home file: a Kamailio
// modparam where its module is loaded, core parameters in the main file,
// the routing-script defines in the role's site file (<role>.cfg); for
// pyHSS and rtpengine the single config file.
func (c *Catalog) Merge(in MergeInput) (*FileCatalog, []cfgformat.Setting) {
	projName := ProjectFor(in.Component, in.Path)
	p := c.projects[projName]
	var own []cfgformat.Setting
	for _, f := range in.Files {
		if f.Path == in.Path {
			own = f.Settings
		}
	}
	if p == nil {
		return nil, own
	}
	out := make([]cfgformat.Setting, len(own))
	copy(out, own)
	for i := range out {
		if k := p.Resolve(in.Component, out[i].Key); k != "" {
			out[i].Doc = k
			out[i].Managed = c.Managed(in.Component, k)
		}
	}
	fc := &FileCatalog{Project: projName, Title: p.Title, Unset: []UnsetItem{}}

	// Where each catalog key is set in the component.
	setIn := map[string]string{}
	for _, f := range in.Files {
		for _, s := range f.Settings {
			if k := p.Resolve(in.Component, s.Key); k != "" {
				if cur, ok := setIn[k]; !ok || cur != in.Path && f.Path == in.Path {
					setIn[k] = f.Path
				}
			}
		}
	}
	item := func(e Entry, home bool, addable bool, reason string) {
		where, set := setIn[e.Key]
		if where == in.Path || !home || e.Pattern || e.Internal && !set {
			return
		}
		it := UnsetItem{Key: e.Key, Managed: c.Managed(in.Component, e.Key), Addable: addable && !set, Reason: reason}
		if set {
			it.SetIn = where
			it.Addable, it.Reason = false, ""
		}
		fc.Unset = append(fc.Unset, it)
	}

	if projName == MariaDB {
		// Server options are listed in the files with settings in a server
		// section ([mysqld], [mariadb], [server]...; not [galera] or
		// [embedded], which have files of their own), client options in
		// those with settings in a client section.
		has := map[string]bool{}
		for _, s := range own {
			sec := strings.ToLower(s.Section)
			if s.Kind == "ini" && !strings.HasPrefix(sec, "galera") && !strings.HasPrefix(sec, "embedded") {
				has[MariaDBGroup(sec)] = true
			}
		}
		for _, e := range p.For(in.Component) {
			home := has[e.Section]
			fc.Home = fc.Home || home
			item(e, home, home, "")
		}
		return fc, out
	}
	if projName != Kamailio {
		fc.Home = true
		for _, e := range p.For(in.Component) {
			item(e, true, true, "")
		}
		return fc, out
	}

	// Kamailio: find the main file, the site file and the loaded modules.
	coreHome := in.Entry
	if coreHome == "" {
		coreHome = in.Path
	}
	hasFile := func(p string) bool {
		for _, f := range in.Files {
			if f.Path == p {
				return true
			}
		}
		return false
	}
	if !hasFile(coreHome) {
		coreHome = in.Path
	}
	defineHome := coreHome
	for _, f := range in.Files {
		if path.Base(f.Path) == in.Component+".cfg" {
			defineHome = f.Path
		}
	}
	loaded := map[string]*ModuleState{}
	for _, f := range in.Files {
		for _, s := range f.Settings {
			if s.Kind != "loadmodule" || !s.Enabled {
				continue
			}
			name := path.Base(strings.TrimSuffix(s.Name, ".so"))
			if _, ok := loaded[name]; !ok {
				loaded[name] = &ModuleState{Name: name, Loaded: true, File: f.Path, Condition: s.Condition, Here: f.Path == in.Path}
			}
		}
	}
	fc.Home = in.Path == coreHome || in.Path == defineHome
	for _, m := range loaded {
		fc.Home = fc.Home || m.Here
	}

	for _, e := range p.For(in.Component) {
		switch e.Kind {
		case "core":
			item(e, in.Path == coreHome, in.Path == coreHome, "")
		case "define", "substdef", "subst":
			item(e, in.Path == defineHome, in.Path == defineHome, "")
		case "modparam":
			m := loaded[e.Section]
			switch {
			case m != nil:
				item(e, m.Here, m.Here, "")
			case in.AllModules && in.Path == coreHome:
				item(e, true, false, "Load the "+e.Section+" module first")
			}
		}
	}
	names := make([]string, 0, len(loaded))
	for n := range loaded {
		names = append(names, n)
	}
	if in.AllModules {
		for _, n := range p.Modules() {
			if loaded[n] == nil {
				names = append(names, n)
			}
		}
	}
	sort.Strings(names)
	names = slices.Compact(names)
	for _, n := range names {
		m := loaded[n]
		if m == nil {
			m = &ModuleState{Name: n}
		}
		m.Params = len(p.byModule[n])
		fc.Modules = append(fc.Modules, *m)
	}
	return fc, out
}
