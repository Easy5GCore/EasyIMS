package ims

import (
	"os"
	"testing"
)

// A site without rules, PBX trunks or rates renders exactly the gateway
// files it did before ADR-0035: an upgrade never changes what an existing
// site does. Regenerate with UPDATE_GOLDEN=1 only for an intended change.
func TestPSTNLegacyRenderUnchanged(t *testing.T) {
	s := pstnSite()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"extensions.conf", "pjsip_wizard.conf", "modules.conf", "pjsip.conf"} {
		var got string
		for _, f := range files {
			if f.Path == "/etc/asterisk/"+name {
				got = f.Content
			}
		}
		path := "testdata/legacy_" + name
		if os.Getenv("UPDATE_GOLDEN") != "" {
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Errorf("%s changed for a site that uses none of the new features", name)
		}
	}
}
