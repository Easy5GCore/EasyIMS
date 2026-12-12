package ims

import (
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/catalog"
	"github.com/paulmataruso/easyims/internal/cfgformat"
)

var (
	tmplIfElseRe  = regexp.MustCompile(`\[\[-?\s*if\b[^\]]*\]\](.*?)\[\[-?\s*else\s*-?\]\].*?\[\[-?\s*end\s*-?\]\]`)
	tmplControlRe = regexp.MustCompile(`\[\[-?\s*(?:if|else|end|range|with)\b[^\]]*\]\]`)
	tmplActionRe  = regexp.MustCompile(`\[\[.*?\]\]`)
)

// TestManagedKeysMatchTemplates keeps the catalog overlay's "managed" lists
// in step with the setup wizard's templates: a setting whose template line
// holds a [[...]] action is projected from the wizard and must be marked
// managed, and every managed key must still be projected.
func TestManagedKeysMatchTemplates(t *testing.T) {
	cat, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	projected := map[string]map[string]bool{}
	for _, m := range append(layout(), tasLayout()...) {
		if !strings.HasSuffix(m.src, ".tmpl") {
			continue
		}
		project := catalog.ProjectFor(m.component, m.dst)
		f := cfgformat.ForPath(m.dst)
		if project == "" || f == nil {
			continue
		}
		raw, err := templates.ReadFile("templates/" + m.src)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(raw), "\n")
		templated := map[int]bool{}
		for i, l := range lines {
			if strings.Contains(l, "[[") {
				templated[i+1] = true
			}
			l = tmplIfElseRe.ReplaceAllString(l, "$1")
			l = tmplControlRe.ReplaceAllString(l, "")
			lines[i] = tmplActionRe.ReplaceAllString(l, "X")
		}
		st, err := f.Parse(strings.Join(lines, "\n"))
		if err != nil {
			t.Fatalf("%s: %v", m.src, err)
		}
		p := cat.Project(project)
		if projected[m.component] == nil {
			projected[m.component] = map[string]bool{}
		}
		for _, s := range st {
			if !templated[s.Line] {
				continue
			}
			key := p.Resolve(m.component, s.Key)
			if key == "" {
				t.Errorf("%s: %s is projected by the wizard but not in the catalog", m.src, s.Key)
				continue
			}
			projected[m.component][key] = true
			if !cat.Managed(m.component, key) {
				t.Errorf("%s: %s is projected by the wizard; add it to managed.%s in internal/catalog/overlay.yaml", m.src, key, m.component)
			}
		}
	}
	for comp, keys := range projected {
		var stale []string
		for _, k := range allManaged(cat, comp) {
			if !keys[k] {
				stale = append(stale, k)
			}
		}
		sort.Strings(stale)
		if len(stale) > 0 {
			t.Errorf("managed.%s lists keys the templates no longer project: %v", comp, stale)
		}
	}
}

// allManaged lists the managed keys of a component by probing the catalog.
func allManaged(cat *catalog.Catalog, comp string) []string {
	var out []string
	for _, name := range cat.Projects() {
		for _, e := range cat.Project(name).For(comp) {
			if cat.Managed(comp, e.Key) {
				out = append(out, e.Key)
			}
		}
	}
	return out
}
