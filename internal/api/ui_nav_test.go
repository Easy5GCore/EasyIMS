package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/web"
)

// TestNavManifest is the no-drift test of GET /ui/nav: the manifest is built
// from web/src/lib/nav.shared.json, which the web sidebar imports; the
// component groups must come out as web/src/lib/nav.fixture.json says (the
// web test nav.test.ts checks the TypeScript grouping against the same file);
// and every item is a page the router serves.
func TestNavManifest(t *testing.T) {
	shared, err := loadSharedNav(web.NavShared)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "lib", "nav.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Components []struct{ Name, Title string }
		Groups     []struct {
			Key, Title string
			Entries    []struct {
				Name, Title string
				Names       []string
			}
		}
	}
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	comps := make([]compRef, len(fx.Components))
	for i, c := range fx.Components {
		comps[i] = compRef{Name: c.Name, Title: c.Title}
	}
	got := shared.groupComponents(comps)
	if len(got) != len(fx.Groups) {
		t.Fatalf("groups: got %d, fixture %d", len(got), len(fx.Groups))
	}
	for i, g := range got {
		w := fx.Groups[i]
		if g.Key != w.Key || g.Title != w.Title || len(g.Entries) != len(w.Entries) {
			t.Fatalf("group %d: got %+v, fixture %+v", i, g, w)
		}
		for j, e := range g.Entries {
			we := w.Entries[j]
			if e.Name != we.Name || e.Title != we.Title || strings.Join(e.Names, ",") != strings.Join(we.Names, ",") {
				t.Errorf("group %s entry %d: got %+v, fixture %+v", g.Key, j, e, we)
			}
		}
	}

	// Every item is a route of the router.
	router, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "router.tsx"))
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string]bool{"/": true}
	for _, m := range regexp.MustCompile(`(?:path:|route\()\s*"(/[^"]*)"`).FindAllStringSubmatch(string(router), -1) {
		routes[m[1]] = true
	}
	m := shared.manifest(comps)
	seen := map[string]bool{}
	var walk func(items []NavItem)
	walk = func(items []NavItem) {
		for _, i := range items {
			if i.Scope != "pair" && i.Scope != "node" {
				t.Errorf("%s has scope %q", i.Path, i.Scope)
			}
			if i.Icon == "" || i.Label == "" {
				t.Errorf("%s has no icon or label", i.Path)
			}
			p := i.Path
			if p == "" {
				if len(i.Children) == 0 {
					t.Errorf("group %s has neither a path nor children", i.Label)
				}
				walk(i.Children)
				continue
			}
			if strings.HasPrefix(p, "/config/") {
				p = "/config/$component"
			}
			if !routes[p] {
				t.Errorf("nav item %s is not a route in web/src/router.tsx", i.Path)
			}
			walk(i.Children)
		}
	}
	for _, s := range m.Sections {
		if seen[s.ID] {
			t.Errorf("section %s twice", s.ID)
		}
		seen[s.ID] = true
		walk(s.Items)
	}
	// The pages of the web UI are all in the manifest (a new route must be listed or deliberately left out).
	left := map[string]bool{"/login": true, "/setup": true, "/restore": true, "/embed-auth": true, "/security-setup": true, "/profile": true,
		"/trace/$id": true, "/subscribers/$imsi": true, "/config": true, "/config/$component": true, "/jobs/$id": true,
		"/docs": true, "/docs/$section/$slug": true, "/docs/api": true, "/docs/api/$operationId": true}
	listed := map[string]bool{}
	for _, s := range shared.Sections {
		for _, i := range s.Items {
			listed[i.Path] = true
		}
	}
	for r := range routes {
		if !listed[r] && !left[r] {
			t.Errorf("route %s is neither in nav.shared.json nor deliberately left out of it", r)
		}
	}
	// Per-node pages.
	for _, s := range m.Sections {
		for _, i := range s.Items {
			want := map[string]string{"/health": "node", "/services": "node", "/logs": "node", "/system": "node", "/trace": "node", "/ha": "pair", "/wifi": "pair"}[i.Path]
			if want != "" && i.Scope != want {
				t.Errorf("%s scope %s, want %s", i.Path, i.Scope, want)
			}
		}
	}
}

func TestNavManifestFilter(t *testing.T) {
	shared, err := loadSharedNav(web.NavShared)
	if err != nil {
		t.Fatal(err)
	}
	m := shared.manifest([]compRef{{Name: "pcscf", Title: "P-CSCF"}})
	none := m.filter(func(string) bool { return false })
	for _, sec := range none.Sections {
		for _, i := range sec.Items {
			if i.Permission != "" {
				t.Errorf("%s shown without %s", i.Path, i.Permission)
			}
		}
	}
	all := m.filter(func(string) bool { return true })
	if len(all.Sections) != len(m.Sections) {
		t.Errorf("a caller with every permission lost sections: %d of %d", len(all.Sections), len(m.Sections))
	}
	for _, sec := range none.Sections {
		if sec.ID == "components" {
			t.Error("component groups shown without config.read")
		}
	}
}
