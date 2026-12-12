package configengine

import (
	"strings"
	"sync"

	"github.com/paulmataruso/easyims/internal/catalog"
)

var declared struct {
	once       sync.Once
	components map[string]map[string]bool
	projects   map[string]map[string]bool
}

// declaredSecretKeys are the keys a component declares secret in path:
// its SecretKeys plus the secret settings of the catalog project that
// documents the file.
func declaredSecretKeys(component, path string) map[string]bool {
	declared.once.Do(func() {
		declared.components = map[string]map[string]bool{}
		for _, c := range DefaultComponents() {
			m := map[string]bool{}
			for _, k := range c.SecretKeys {
				m[strings.ToLower(k)] = true
			}
			declared.components[c.Name] = m
		}
		declared.projects = map[string]map[string]bool{}
		if cat, err := catalog.Default(); err == nil {
			for _, p := range cat.Projects() {
				m := map[string]bool{}
				for _, k := range cat.Project(p).SecretNames() {
					m[strings.ToLower(k)] = true
				}
				declared.projects[p] = m
			}
		}
	})
	c, p := declared.components[component], declared.projects[catalog.ProjectFor(component, path)]
	if len(p) == 0 {
		return c
	}
	if len(c) == 0 {
		return p
	}
	out := make(map[string]bool, len(c)+len(p))
	for k := range c {
		out[k] = true
	}
	for k := range p {
		out[k] = true
	}
	return out
}
