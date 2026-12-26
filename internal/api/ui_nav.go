package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/version"
	"github.com/paulmataruso/easyims/web"
)

// GET /ui/nav: the navigation manifest EasyManager reads to draw this
// product's own sidebar in its console (architecture §10.1, §10.3). It is
// built from the SAME definition the web sidebar uses (web/src/lib/
// nav.shared.json, imported by AppShell.tsx and embedded here), plus the
// live component list grouped the way componentNav.ts groups it. The
// no-drift tests are TestNavManifest and web/src/lib/nav.test.ts.

// NavItem is one entry of the manifest.
type NavItem struct {
	Path       string    `json:"path" doc:"The app route: open it at <this node>/<path>" example:"/health"`
	Label      string    `json:"label" example:"Health"`
	Icon       string    `json:"icon" doc:"A lucide icon name" example:"HeartPulse"`
	Permission string    `json:"permission,omitempty" doc:"The permission a person needs to see the page" example:"services.read"`
	Scope      string    `json:"scope" enum:"pair,node" doc:"pair: the same on both nodes of an HA pair (open it on the active node); node: about this one node (Node A and B differ)"`
	Children   []NavItem `json:"children,omitempty"`
}

// NavSection is a titled group of entries.
type NavSection struct {
	ID    string    `json:"id"`
	Title string    `json:"title,omitempty"`
	Items []NavItem `json:"items"`
}

// NavManifest is GET /ui/nav.
type NavManifest struct {
	Product  string       `json:"product" example:"easyims"`
	Version  string       `json:"version"`
	Sections []NavSection `json:"sections"`
}

type navTab struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

type sharedNav struct {
	Sections []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Items []struct {
			Path       string `json:"path"`
			Label      string `json:"label"`
			Icon       string `json:"icon"`
			Permission string `json:"permission"`
			Scope      string `json:"scope"`
		} `json:"items"`
	} `json:"sections"`
	HiddenComponents   []string `json:"hiddenComponents"`
	ComponentSubgroups []struct {
		Key     string   `json:"key"`
		Title   string   `json:"title"`
		Members []string `json:"members"`
	} `json:"componentSubgroups"`
	TabbedPages []struct {
		Key   string   `json:"key"`
		Title string   `json:"title"`
		Tabs  []navTab `json:"tabs"`
	} `json:"tabbedPages"`
}

func loadSharedNav(b []byte) (*sharedNav, error) {
	var n sharedNav
	if err := json.Unmarshal(b, &n); err != nil {
		return nil, err
	}
	return &n, nil
}

type compRef struct{ Name, Title string }

// navEntry is one entry of the Components groups (componentNav.ts NavEntry).
type navEntry struct {
	Name, Title string
	Names       []string
}

type navGroup struct {
	Key, Title string
	Entries    []navEntry
}

// groupComponents is componentNav.ts's groupComponents: the sidebar's
// subgroups for the given components. Tabbed pages are one entry, hidden
// components are left out, empty subgroups are left out.
func (n *sharedNav) groupComponents(all []compRef) []navGroup {
	comps := make([]compRef, 0, len(all))
	for _, c := range all {
		if !slices.Contains(n.HiddenComponents, c.Name) {
			comps = append(comps, c)
		}
	}
	byName := map[string]compRef{}
	for _, c := range comps {
		byName[c.Name] = c
	}
	placed := map[string]bool{}
	var out []navGroup
	build := func(key, title string, members []string) {
		var entries []navEntry
		for _, name := range members {
			if _, ok := byName[name]; placed[name] || !ok {
				continue
			}
			tabbed := false
			for _, p := range n.TabbedPages {
				if !slices.ContainsFunc(p.Tabs, func(t navTab) bool { return t.Name == name }) {
					continue
				}
				var names []string
				for _, t := range p.Tabs {
					if _, ok := byName[t.Name]; ok {
						names = append(names, t.Name)
					}
				}
				for _, t := range names {
					placed[t] = true
				}
				t := byName[name].Title
				if len(names) > 1 {
					t = p.Title
				}
				entries = append(entries, navEntry{Name: names[0], Title: t, Names: names})
				tabbed = true
				break
			}
			if !tabbed {
				placed[name] = true
				entries = append(entries, navEntry{Name: name, Title: byName[name].Title, Names: []string{name}})
			}
		}
		if len(entries) > 0 {
			out = append(out, navGroup{Key: key, Title: title, Entries: entries})
		}
	}
	known := map[string]bool{}
	for _, g := range n.ComponentSubgroups {
		build(g.Key, g.Title, g.Members)
		for _, m := range g.Members {
			known[m] = true
		}
	}
	var extra []string
	for _, c := range comps {
		if !known[c.Name] {
			extra = append(extra, c.Name)
		}
	}
	build("other", "Other", extra)
	return out
}

// manifest builds GET /ui/nav for the given live components.
func (n *sharedNav) manifest(comps []compRef) NavManifest {
	m := NavManifest{Product: "easyims", Version: version.Version, Sections: []NavSection{}}
	for _, s := range n.Sections {
		sec := NavSection{ID: s.ID, Title: s.Title, Items: []NavItem{}}
		for _, i := range s.Items {
			sec.Items = append(sec.Items, NavItem{Path: i.Path, Label: i.Label, Icon: i.Icon, Permission: i.Permission, Scope: i.Scope})
		}
		m.Sections = append(m.Sections, sec)
	}
	if groups := n.groupComponents(comps); len(groups) > 0 {
		sec := NavSection{ID: "components", Title: "Components", Items: []NavItem{}}
		for _, g := range groups {
			item := NavItem{Path: "", Label: g.Title, Icon: "FileCog", Permission: "config.read", Scope: "pair"}
			for _, e := range g.Entries {
				item.Children = append(item.Children, NavItem{Path: "/config/" + e.Name, Label: e.Title, Icon: "FileCog", Permission: "config.read", Scope: "pair"})
			}
			sec.Items = append(sec.Items, item)
		}
		m.Sections = append(m.Sections, sec)
	}
	return m
}

// filter keeps the entries p may see: an entry with a permission needs it, a
// group (no page of its own) stays while any child does, a section stays
// while it has an entry.
func (m NavManifest) filter(can func(string) bool) NavManifest {
	var keep func(items []NavItem) []NavItem
	keep = func(items []NavItem) []NavItem {
		out := []NavItem{}
		for _, i := range items {
			if i.Permission != "" && !can(i.Permission) {
				continue
			}
			if len(i.Children) > 0 {
				i.Children = keep(i.Children)
				if len(i.Children) == 0 && i.Path == "" {
					continue
				}
			}
			out = append(out, i)
		}
		return out
	}
	res := m
	res.Sections = []NavSection{}
	for _, sec := range m.Sections {
		sec.Items = keep(sec.Items)
		if len(sec.Items) > 0 {
			res.Sections = append(res.Sections, sec)
		}
	}
	return res
}

func (s *Server) registerUINav() {
	huma.Register(s.api, huma.Operation{OperationID: "getUINav", Method: http.MethodGet, Path: "/ui/nav", Tags: []string{"ui"},
		Summary: "The web UI's navigation: sections, pages and component groups",
		Description: "What EasyManager draws as this product's own sidebar. Built from the same definition as the web UI's sidebar, so a new page " +
			"appears here with it. Each item has the permission a person needs and a scope: pair (one answer for the HA pair) or node (about " +
			"one node: Health, Services, Logs, System, SIP trace...). Any signed-in user; it lists only the entries the caller's permissions allow. A group with no page of its own has path \"\" and children."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body NavManifest }, error) {
			p, err := require(ctx, "")
			if err != nil {
				return nil, err
			}
			shared, err := loadSharedNav(web.NavShared)
			if err != nil {
				return nil, s.internal(err)
			}
			var comps []compRef
			if s.d.Config2 != nil {
				for _, c := range s.d.Config2.Components() {
					comps = append(comps, compRef{Name: c.Name, Title: c.Title})
				}
			}
			return &struct{ Body NavManifest }{Body: shared.manifest(comps).filter(func(perm string) bool { return p.Can(auth.Permission(perm)) })}, nil
		})
}
