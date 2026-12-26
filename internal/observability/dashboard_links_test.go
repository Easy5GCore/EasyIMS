package observability

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestDashboardLinksAreSubPathRelative: a link in a provisioned dashboard
// must not hard-code /grafana/. Grafana's front-end prepends its own
// appSubUrl to a link that starts with "/" (locationUtil.assureBaseUrl) and
// strips appSubUrl first only if the link already starts with it
// (stripBaseFromUrl); under EasyManager appSubUrl is /p/<seg>/grafana, so
// "/grafana/d/x" would become /p/<seg>/grafana/grafana/d/x. "/d/<uid>"
// resolves right at any sub-path, and must name a dashboard that exists.
func TestDashboardLinksAreSubPathRelative(t *testing.T) {
	ds, err := Dashboards()
	if err != nil {
		t.Fatal(err)
	}
	uids := map[string]bool{}
	for _, d := range ds {
		uids[d.UID] = true
	}
	for _, d := range ds {
		var doc any
		if err := json.Unmarshal(d.JSON, &doc); err != nil {
			t.Fatal(err)
		}
		var walk func(path string, v any)
		walk = func(path string, v any) {
			switch x := v.(type) {
			case map[string]any:
				for k, e := range x {
					walk(path+"."+k, e)
				}
			case []any:
				for i, e := range x {
					walk(path+"[]"+string(rune('0'+i%10)), e)
				}
			case string:
				if strings.Contains(x, "/grafana/") || x == "/grafana" {
					t.Errorf("%s %s: %q links to /grafana/ absolutely; use /d/<uid>", d.File, path, x)
				}
				if strings.HasPrefix(path, ".links") && strings.HasPrefix(x, "/d/") {
					uid, _, _ := strings.Cut(strings.TrimPrefix(x, "/d/"), "?")
					if !uids[uid] {
						t.Errorf("%s %s: %q names no provisioned dashboard", d.File, path, x)
					}
				}
			}
		}
		walk("", doc)
	}
}
