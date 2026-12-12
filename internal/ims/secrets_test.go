package ims

import (
	"fmt"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/configengine"
)

// Every placeholder in a rendered file is named as the config engine names
// that secret when it reads the written file back. Otherwise the live file
// never matches its rendering: every deployment rewrites (and restarts) it,
// lines next to the secret conflict as if an admin had edited them, and a
// secret under a key the engine does not recognise stays in clear in the
// configuration history.
func TestPlaceholdersReadBack(t *testing.T) {
	for name, s := range map[string]Site{"base": testSite(), "pstn": pstnSite(), "conference": conferenceSite()} {
		files, err := Render(s)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, f := range files {
			if f.Delete || !strings.Contains(f.Content, "«secret:") {
				continue
			}
			vals := map[string]string{}
			live := placeholderRe.ReplaceAllStringFunc(f.Content, func(m string) string {
				n := strings.TrimSuffix(strings.TrimPrefix(m, "«secret:"), "»")
				if v, ok := vals[n]; ok {
					return v
				}
				v := fmt.Sprintf("Zq%02dvalue%016d", len(vals)+1, len(vals)+1)
				vals[n] = v
				return v
			})
			masked, _ := configengine.Mask(f.Component, f.Path, live)
			if masked == f.Content {
				continue
			}
			want, got := strings.Split(f.Content, "\n"), strings.Split(masked, "\n")
			for i := range min(len(want), len(got)) {
				if want[i] != got[i] {
					t.Errorf("%s: %s line %d reads back as %q, rendered %q", name, f.Path, i+1, got[i], want[i])
				}
			}
		}
	}
}
